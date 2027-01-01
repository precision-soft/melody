package wiring

import (
    "go/ast"
    "go/build"
    "go/parser"
    "go/token"
    "io/fs"
    "os"
    "path"
    "path/filepath"
    "sort"
    "strconv"
    "strings"
    "unicode"
    "unicode/utf8"

    "github.com/precision-soft/melody/v4/exception"
)

const (
    constructorPrefix = "New"
    directivePrefix   = "//melody:"
    bindDirective     = "//melody:bind"
    ignoreDirective   = "//melody:ignore"
    serviceDirective  = "//melody:service"
    scopedDirective   = "//melody:scoped"

    keepsContextDirective = "//melody:keeps-context"
)

/* scannedConstructor is one discovered provider function, described in the terms the generator emits: where it lives, what it returns and what it needs. */
type scannedConstructor struct {
    Name        string
    ImportPath  string
    PackageName string
    File        string
    Line        int
    ReturnType  *referencedType
    /* ServiceNameIdentifier is the exported constant a //melody:service directive names; empty registers by type alone. */
    ServiceNameIdentifier string
    /* IsScoped marks a constructor a //melody:scoped directive declares as request-lifetime. It is emitted into the scoped registration function instead of the container one, so the service is built once per scope and closed with it. */
    IsScoped bool
    /* KeepsContext marks a constructor a //melody:keeps-context directive admits to keep the context or the runtime of the resolution that built it in a field of the struct it returns. */
    KeepsContext   bool
    ReturnsError   bool
    Arguments      []*constructorArgument
    DirectiveBinds map[string]string
    /* ReturnFields are the fields of the returned struct, one level; nil for an interface or a struct of another package. */
    ReturnFields []*fieldReference
}

/* fieldReference is one field of a struct the scanned packages declare. */
type fieldReference struct {
    Name string
    Type *referencedType
}

/* constructorArgument is one constructor parameter: a bound scalar, the resolution's context or runtime, or a container service by type. */
type constructorArgument struct {
    Name      string
    Type      *referencedType
    IsScalar  bool
    IsContext bool
    IsRuntime bool
}

/* referencedType is a type as written at the constructor, together with the import path its qualifier resolves to, so the generated file can render it from a different package. */
type referencedType struct {
    Expression string
    Qualifier  string
    ImportPath string
    IsPointer  bool
}

var scalarTypeNames = map[string]bool{
    "string":  true,
    "bool":    true,
    "int":     true,
    "int8":    true,
    "int16":   true,
    "int32":   true,
    "int64":   true,
    "uint":    true,
    "uint8":   true,
    "uint16":  true,
    "uint32":  true,
    "uint64":  true,
    "float32": true,
    "float64": true,
    "byte":    true,
    "rune":    true,
}

/* scanOutcome carries what a scan found together with what it deliberately left out, so the generator can report the skipped constructors instead of silently narrowing its coverage. */
type scanOutcome struct {
    Constructors []*scannedConstructor
    Skipped      []*SkippedConstructor
    /* SkippedVendorDirectories names the vendor trees the walk stepped over; they cannot contribute services, so they are reported separately from the skipped constructors strict fails on. */
    SkippedVendorDirectories []string
    /* ExcludedFiles names the files a build constraint kept out of the scan although they hold constructor candidates. */
    ExcludedFiles []string

    structFields map[string][]*fieldReference
}

type SkippedConstructor struct {
    Name   string
    File   string
    Line   int
    Reason string
}

/* scanRequest names what a scan walks: the project directory a relative package directory is joined to, the package binding, and the build tags the target binary carries, nil for none. */
type scanRequest struct {
    ProjectDirectory string
    PackageBinding   *PackageBinding
    BuildTags        []string
}

/* scanBinding returns every constructor of a package binding a build carrying buildTags compiles; a subdirectory is its own package, and a symlinked one stays out as the go tool leaves it out. */
func scanBinding(request scanRequest) (*scanOutcome, error) {
    projectDirectory, packageBinding, buildTags := request.ProjectDirectory, request.PackageBinding, request.BuildTags
    if nil == packageBinding {
        return nil, exception.NewError("a package binding is required to scan", nil, nil)
    }

    rootDirectory := packageBinding.Directory()
    if false == filepath.IsAbs(rootDirectory) {
        rootDirectory = filepath.Join(projectDirectory, rootDirectory)
    }

    resolvedRootDirectory, resolveErr := filepath.EvalSymlinks(rootDirectory)
    if nil != resolveErr {
        return nil, exception.NewError(
            "could not resolve the package directory",
            map[string]any{
                "directory":  rootDirectory,
                "importPath": packageBinding.ImportPath(),
            },
            resolveErr,
        )
    }
    rootDirectory = resolvedRootDirectory

    result := &scanOutcome{
        Constructors: make([]*scannedConstructor, 0),
        Skipped:      make([]*SkippedConstructor, 0),
        structFields: make(map[string][]*fieldReference),
    }

    fileSet := token.NewFileSet()

    walkErr := filepath.WalkDir(rootDirectory, func(currentPath string, entry fs.DirEntry, walkErr error) error {
        if nil != walkErr {
            return walkErr
        }

        if true == entry.IsDir() {
            if currentPath == rootDirectory {
                return nil
            }

            /* a directory the go tool never compiles as part of the module cannot contribute services; a skipped vendor tree is recorded for the report */
            baseName := entry.Name()
            if "vendor" == baseName {
                result.SkippedVendorDirectories = append(result.SkippedVendorDirectories, currentPath)

                return filepath.SkipDir
            }

            if true == strings.HasPrefix(baseName, ".") || true == strings.HasPrefix(baseName, "_") || "testdata" == baseName {
                return filepath.SkipDir
            }

            /* a nested module is another import path root, and no part of the package tree being scanned */
            if _, statErr := os.Stat(filepath.Join(currentPath, "go.mod")); nil == statErr {
                return filepath.SkipDir
            }

            return nil
        }

        if false == strings.HasSuffix(currentPath, ".go") || true == strings.HasSuffix(currentPath, "_test.go") {
            return nil
        }

        return scanFile(fileSet, rootDirectory, currentPath, packageBinding, buildTags, result)
    })
    if nil != walkErr {
        return nil, exception.NewError(
            "could not scan the package directory",
            map[string]any{
                "directory":  rootDirectory,
                "importPath": packageBinding.ImportPath(),
            },
            walkErr,
        )
    }

    /* a returned struct may be declared in another file of its package, so the fields are attached once every file is read */
    for _, constructor := range result.Constructors {
        constructor.ReturnFields = result.structFields[structKey(constructor.ReturnType)]
    }

    sort.SliceStable(result.Constructors, func(first int, second int) bool {
        if result.Constructors[first].ImportPath != result.Constructors[second].ImportPath {
            return result.Constructors[first].ImportPath < result.Constructors[second].ImportPath
        }

        return result.Constructors[first].Name < result.Constructors[second].Name
    })

    return result, nil
}

func scanFile(
    fileSet *token.FileSet,
    rootDirectory string,
    currentPath string,
    packageBinding *PackageBinding,
    buildTags []string,
    result *scanOutcome,
) error {
    /* the go tool ignores a file named with a leading _ or ., which no build tag brings back, so it is neither scanned nor reported as excluded */
    if baseName := filepath.Base(currentPath); true == strings.HasPrefix(baseName, "_") || true == strings.HasPrefix(baseName, ".") {
        return nil
    }

    /* a file the build excludes adds no constructors, so the scan takes the binary's tags */
    buildContext := build.Default
    buildContext.BuildTags = buildTags
    isIncluded, matchErr := buildContext.MatchFile(filepath.Dir(currentPath), filepath.Base(currentPath))
    if nil != matchErr {
        return exception.NewError(
            "could not evaluate the build constraints of a source file",
            map[string]any{
                "file": currentPath,
            },
            matchErr,
        )
    }

    if false == isIncluded {
        /* an excluded file that holds a constructor candidate is named on request, without failing strict on a file legitimately excluded for another target */
        if true == fileHasConstructorCandidate(fileSet, currentPath) {
            result.ExcludedFiles = append(result.ExcludedFiles, currentPath)
        }

        return nil
    }

    fileNode, parseErr := parser.ParseFile(fileSet, currentPath, nil, parser.ParseComments)
    if nil != parseErr {
        return exception.NewError(
            "could not parse a source file",
            map[string]any{
                "file": currentPath,
            },
            parseErr,
        )
    }

    if detachedErr := refuseDetachedDirectives(fileSet, currentPath, fileNode); nil != detachedErr {
        return detachedErr
    }

    /* a main package is not importable, so its candidates are reported as skipped for --strict to surface and //melody:ignore to acknowledge */
    if "main" == fileNode.Name.Name {
        for _, declaration := range fileNode.Decls {
            functionDeclaration, isFunction := declaration.(*ast.FuncDecl)
            if false == isFunction {
                continue
            }

            if false == isConstructorCandidate(functionDeclaration) {
                if refusal := refuseDirectiveOnNonConstructor(fileSet, currentPath, functionDeclaration); nil != refusal {
                    return refusal
                }

                continue
            }

            directives, directivesErr := parseDirectives(fileSet, currentPath, functionDeclaration)
            if nil != directivesErr {
                return directivesErr
            }

            if true == directives.isIgnored {
                continue
            }

            position := fileSet.Position(functionDeclaration.Pos())

            result.Skipped = append(result.Skipped, &SkippedConstructor{
                Name:   functionDeclaration.Name.Name,
                File:   currentPath,
                Line:   position.Line,
                Reason: "declared in a main package the generated file cannot import",
            })
        }

        return nil
    }

    importPath, importPathErr := derivedImportPath(packageBinding.ImportPath(), rootDirectory, currentPath)
    if nil != importPathErr {
        return importPathErr
    }

    fileImports := collectImports(fileNode)

    collectStructFields(fileNode, importPath, fileImports, result.structFields)

    for _, declaration := range fileNode.Decls {
        functionDeclaration, isFunction := declaration.(*ast.FuncDecl)
        if false == isFunction {
            continue
        }

        if false == isConstructorCandidate(functionDeclaration) {
            if refusal := refuseDirectiveOnNonConstructor(fileSet, currentPath, functionDeclaration); nil != refusal {
                return refusal
            }

            continue
        }

        position := fileSet.Position(functionDeclaration.Pos())

        directives, directivesErr := parseDirectives(fileSet, currentPath, functionDeclaration)
        if nil != directivesErr {
            return directivesErr
        }

        if true == directives.isIgnored {
            continue
        }

        constructor, skipReason := describeConstructor(
            functionDeclaration,
            importPath,
            fileNode.Name.Name,
            fileImports,
            directives,
        )

        if "" != skipReason {
            result.Skipped = append(result.Skipped, &SkippedConstructor{
                Name:   functionDeclaration.Name.Name,
                File:   currentPath,
                Line:   position.Line,
                Reason: skipReason,
            })

            continue
        }

        constructor.File = currentPath
        constructor.Line = position.Line

        result.Constructors = append(result.Constructors, constructor)
    }

    return nil
}

/* refuseDetachedDirectives refuses a directive no function's doc comment holds, a blank line under it being enough to detach it: the scan reads directives from the doc comment alone, and a dropped one fails open as a typo does. */
func refuseDetachedDirectives(fileSet *token.FileSet, currentPath string, fileNode *ast.File) error {
    documentationGroups := make(map[*ast.CommentGroup]struct{})
    for _, declaration := range fileNode.Decls {
        functionDeclaration, isFunction := declaration.(*ast.FuncDecl)
        if true == isFunction && nil != functionDeclaration.Doc {
            documentationGroups[functionDeclaration.Doc] = struct{}{}
        }
    }

    for _, commentGroup := range fileNode.Comments {
        if _, isDocumentation := documentationGroups[commentGroup]; true == isDocumentation {
            continue
        }

        for _, comment := range commentGroup.List {
            if blockErr := refuseBlockCommentDirective(fileSet, currentPath, comment, ""); nil != blockErr {
                return blockErr
            }

            if spacedErr := refuseSpacedDirective(fileSet, currentPath, comment, ""); nil != spacedErr {
                return spacedErr
            }

            text := strings.TrimSpace(comment.Text)
            if false == strings.HasPrefix(text, directivePrefix) {
                continue
            }

            return exception.NewError(
                "a melody directive is attached to no function; write it in the doc comment directly above its constructor",
                map[string]any{
                    "directive": text,
                    "file":      currentPath,
                    "line":      fileSet.Position(comment.Pos()).Line,
                },
                nil,
            )
        }
    }

    return nil
}

/* refuseDirectiveOnNonConstructor refuses a directive in the doc comment of a function the scan does not take as a constructor, a method, an unexported or a non-New function: it would be neither applied nor reported. */
func refuseDirectiveOnNonConstructor(fileSet *token.FileSet, currentPath string, functionDeclaration *ast.FuncDecl) error {
    if nil == functionDeclaration.Doc {
        return nil
    }

    for _, comment := range functionDeclaration.Doc.List {
        if blockErr := refuseBlockCommentDirective(fileSet, currentPath, comment, ""); nil != blockErr {
            return blockErr
        }

        if spacedErr := refuseSpacedDirective(fileSet, currentPath, comment, ""); nil != spacedErr {
            return spacedErr
        }

        text := strings.TrimSpace(comment.Text)
        if false == strings.HasPrefix(text, directivePrefix) {
            continue
        }

        return exception.NewError(
            "a melody directive is written on a function the scan does not take as a constructor; a constructor is an exported function named New or New followed by an upper-case letter",
            map[string]any{
                "directive": text,
                "function":  functionDeclaration.Name.Name,
                "file":      currentPath,
                "line":      fileSet.Position(comment.Pos()).Line,
            },
            nil,
        )
    }

    return nil
}

/* fileHasConstructorCandidate reports whether a build-excluded file holds a function the scan would have taken as a provider; a parse failure or a main package answers false, since neither yields a constructor the report should point at. */
func fileHasConstructorCandidate(fileSet *token.FileSet, currentPath string) bool {
    fileNode, parseErr := parser.ParseFile(fileSet, currentPath, nil, parser.ParseComments)
    if nil != parseErr {
        return false
    }

    if "main" == fileNode.Name.Name {
        return false
    }

    for _, declaration := range fileNode.Decls {
        functionDeclaration, isFunction := declaration.(*ast.FuncDecl)
        if false == isFunction {
            continue
        }

        if true == isConstructorCandidate(functionDeclaration) {
            return true
        }
    }

    return false
}

func isConstructorCandidate(functionDeclaration *ast.FuncDecl) bool {
    if nil != functionDeclaration.Recv {
        return false
    }

    if false == functionDeclaration.Name.IsExported() {
        return false
    }

    return hasConstructorPrefix(functionDeclaration.Name.Name)
}

/* hasConstructorPrefix answers whether the name is New alone or New followed by an upper-case letter, so NewsFeed and NewestOrder are not constructors */
func hasConstructorPrefix(name string) bool {
    if false == strings.HasPrefix(name, constructorPrefix) {
        return false
    }

    rest := name[len(constructorPrefix):]
    if "" == rest {
        return true
    }

    following, _ := utf8.DecodeRuneInString(rest)

    return true == unicode.IsUpper(following)
}

type constructorDirectives struct {
    binds                 map[string]string
    serviceNameIdentifier string
    isIgnored             bool
    isScoped              bool
    keepsContext          bool
}

func parseDirectives(
    fileSet *token.FileSet,
    currentPath string,
    functionDeclaration *ast.FuncDecl,
) (*constructorDirectives, error) {
    directives := &constructorDirectives{
        binds: make(map[string]string),
    }

    if nil == functionDeclaration.Doc {
        return directives, nil
    }

    for _, comment := range functionDeclaration.Doc.List {
        text := strings.TrimSpace(comment.Text)

        /* the remainder of an ignore is its reason, which the directive does not read */
        if _, isIgnore := directiveRemainder(text, ignoreDirective); true == isIgnore {
            directives.isIgnored = true

            continue
        }

        if _, isScoped := directiveRemainder(text, scopedDirective); true == isScoped {
            directives.isScoped = true

            continue
        }

        if _, keepsContext := directiveRemainder(text, keepsContextDirective); true == keepsContext {
            directives.keepsContext = true

            continue
        }

        if remainder, isService := directiveRemainder(text, serviceDirective); true == isService {
            fields := strings.Fields(remainder)

            /* a service directive with no constant would fail open, registering by type alone and breaking every name-based lookup at boot, so it is refused where it was written */
            if 0 == len(fields) {
                return nil, exception.NewError(
                    "a service directive names the exported constant of the service name",
                    map[string]any{
                        "constructor": functionDeclaration.Name.Name,
                        "file":        currentPath,
                        "line":        fileSet.Position(comment.Pos()).Line,
                    },
                    nil,
                )
            }

            /* the constant lands verbatim in the generated source, so a selector, a second name or a non-identifier is refused rather than rendered or dropped */
            if 1 < len(fields) || false == token.IsIdentifier(fields[0]) {
                return nil, exception.NewError(
                    "a service directive names exactly one exported constant of the scanned package",
                    map[string]any{
                        "directive":   text,
                        "constructor": functionDeclaration.Name.Name,
                        "file":        currentPath,
                        "line":        fileSet.Position(comment.Pos()).Line,
                    },
                    nil,
                )
            }

            /* a second service directive would replace the first silently, so it is refused */
            if "" != directives.serviceNameIdentifier {
                return nil, exception.NewError(
                    "a constructor carries one service directive",
                    map[string]any{
                        "constructor": functionDeclaration.Name.Name,
                        "file":        currentPath,
                        "line":        fileSet.Position(comment.Pos()).Line,
                    },
                    nil,
                )
            }

            directives.serviceNameIdentifier = fields[0]

            continue
        }

        if remainder, isBind := directiveRemainder(text, bindDirective); true == isBind {
            assignments := strings.Fields(remainder)

            /* a bind directive with no assignment binds nothing, so the override written beside the constructor would silently not be in effect */
            if 0 == len(assignments) {
                return nil, exception.NewError(
                    "a bind directive carries at least one argument=parameter assignment",
                    map[string]any{
                        "constructor": functionDeclaration.Name.Name,
                        "file":        currentPath,
                        "line":        fileSet.Position(comment.Pos()).Line,
                    },
                    nil,
                )
            }

            for _, assignment := range assignments {
                separatorIndex := strings.Index(assignment, "=")

                /* a bind without the equals sign, or with an empty half, would fall back to a broader bind or to none, so it is refused */
                if 0 >= separatorIndex || len(assignment)-1 == separatorIndex {
                    return nil, exception.NewError(
                        "a bind directive assignment must be spelled argument=parameter",
                        map[string]any{
                            "assignment":  assignment,
                            "constructor": functionDeclaration.Name.Name,
                            "file":        currentPath,
                            "line":        fileSet.Position(comment.Pos()).Line,
                        },
                        nil,
                    )
                }

                /* a second bind of one argument would replace the first silently, as BindSet.Name refuses it */
                if _, bound := directives.binds[assignment[:separatorIndex]]; true == bound {
                    return nil, exception.NewError(
                        "a bind directive binds an argument once",
                        map[string]any{
                            "argument":    assignment[:separatorIndex],
                            "constructor": functionDeclaration.Name.Name,
                            "file":        currentPath,
                            "line":        fileSet.Position(comment.Pos()).Line,
                        },
                        nil,
                    )
                }

                directives.binds[assignment[:separatorIndex]] = assignment[separatorIndex+1:]
            }

            continue
        }

        if blockErr := refuseBlockCommentDirective(fileSet, currentPath, comment, functionDeclaration.Name.Name); nil != blockErr {
            return nil, blockErr
        }

        if spacedErr := refuseSpacedDirective(fileSet, currentPath, comment, functionDeclaration.Name.Name); nil != spacedErr {
            return nil, spacedErr
        }

        /* any other spelling under the prefix is a typo that would fail open when dropped */
        if true == strings.HasPrefix(text, directivePrefix) {
            return nil, exception.NewError(
                "an unknown melody directive is not one of bind, ignore, keeps-context, service or scoped",
                map[string]any{
                    "directive":   text,
                    "constructor": functionDeclaration.Name.Name,
                    "file":        currentPath,
                    "line":        fileSet.Position(comment.Pos()).Line,
                },
                nil,
            )
        }
    }

    return directives, nil
}

/* the scan reads line-comment directives alone, so a block-comment one would fail open as a typo does */
func refuseBlockCommentDirective(fileSet *token.FileSet, currentPath string, comment *ast.Comment, constructorName string) error {
    text := strings.TrimSpace(comment.Text)
    if false == strings.HasPrefix(text, "/*") {
        return nil
    }

    inner := strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(text, "/*"), "*/"))
    directive, isDirective := strings.CutPrefix(inner, strings.TrimPrefix(directivePrefix, "//"))
    if false == isDirective {
        return nil
    }

    /* no directive holds a second colon, but the name of a framework command does, melody:messagebus:consume */
    if words := strings.Fields(directive); 0 < len(words) && true == strings.Contains(strings.TrimSuffix(words[0], ":"), ":") {
        return nil
    }

    context := map[string]any{
        "directive": text,
        "expected":  "//" + strings.TrimSpace(strings.SplitN(inner, "\n", 2)[0]),
        "file":      currentPath,
        "line":      fileSet.Position(comment.Pos()).Line,
    }
    if "" != constructorName {
        context["constructor"] = constructorName
    }

    return exception.NewError(
        "a melody directive is written as a block comment; write it as a line comment with no blank after the slashes",
        context,
        nil,
    )
}

/* a directive written with a blank after the slashes reads as prose and fails open as a typo does, so the scan names the spelling it expected */
func refuseSpacedDirective(fileSet *token.FileSet, currentPath string, comment *ast.Comment, constructorName string) error {
    text := strings.TrimSpace(comment.Text)

    spelled, isSpaced := spacedDirective(text)
    if false == isSpaced {
        return nil
    }

    context := map[string]any{
        "directive": text,
        "expected":  spelled,
        "file":      currentPath,
        "line":      fileSet.Position(comment.Pos()).Line,
    }
    if "" != constructorName {
        context["constructor"] = constructorName
    }

    return exception.NewError("a melody directive is written with no blank after the slashes", context, nil)
}

/* spacedDirective answers the directive a line comment spells with blanks after its slashes, "// melody:ignore" for //melody:ignore, and whether it does */
func spacedDirective(text string) (string, bool) {
    if false == strings.HasPrefix(text, "//") || true == strings.HasPrefix(text, directivePrefix) {
        return "", false
    }

    unspaced := "//" + strings.TrimLeft(strings.TrimPrefix(text, "//"), " \t")
    if unspaced == text {
        return "", false
    }

    for _, directive := range []string{bindDirective, ignoreDirective, keepsContextDirective, serviceDirective, scopedDirective} {
        if _, matches := directiveRemainder(unspaced, directive); true == matches {
            return directive, true
        }
    }

    return "", false
}

/* directiveRemainder matches a directive exactly or followed by whitespace, so //melody:serviceFoo is not the service directive. */
func directiveRemainder(text string, directive string) (string, bool) {
    if text == directive {
        return "", true
    }

    if true == strings.HasPrefix(text, directive+" ") || true == strings.HasPrefix(text, directive+"\t") {
        return text[len(directive)+1:], true
    }

    return "", false
}

func describeConstructor(
    functionDeclaration *ast.FuncDecl,
    importPath string,
    packageName string,
    fileImports map[string]string,
    directives *constructorDirectives,
) (*scannedConstructor, string) {
    if nil != functionDeclaration.Type.TypeParams && 0 < len(functionDeclaration.Type.TypeParams.List) {
        return nil, "the constructor is generic, so the type arguments cannot be derived from the source"
    }

    results := functionDeclaration.Type.Results
    if nil == results || 0 == len(results.List) {
        return nil, "the constructor returns nothing"
    }

    returnCount := 0
    for _, result := range results.List {
        returnCount = returnCount + max(1, len(result.Names))
    }

    if 2 < returnCount {
        return nil, "the constructor returns more than a value and an error"
    }

    returnType := describeType(results.List[0].Type, importPath, packageName, fileImports)
    if nil == returnType {
        return nil, "the returned type is not a named type"
    }

    if "error" == returnType.Expression {
        return nil, "the returned value is an error rather than a service"
    }

    if "any" == returnType.Expression {
        return nil, "the returned type is any, which cannot identify a service"
    }

    if true == isScalarType(returnType) {
        return nil, "the returned type is a scalar, not a service"
    }

    if true == isPointerToScalarType(returnType) {
        return nil, "the returned type is a pointer to a scalar, not a service"
    }

    returnsError := false
    if 2 == returnCount {
        errorType := describeType(results.List[len(results.List)-1].Type, importPath, packageName, fileImports)
        if nil == errorType || "error" != errorType.Expression {
            return nil, "the second returned value is not an error"
        }

        returnsError = true
    }

    arguments := make([]*constructorArgument, 0)

    if nil != functionDeclaration.Type.Params {
        for _, parameter := range functionDeclaration.Type.Params.List {
            if _, isVariadic := parameter.Type.(*ast.Ellipsis); true == isVariadic {
                return nil, "the constructor is variadic"
            }

            if 0 == len(parameter.Names) {
                return nil, "a parameter has no name, so it cannot be bound"
            }

            argumentType := describeType(parameter.Type, importPath, packageName, fileImports)
            if nil == argumentType {
                return nil, "a parameter has a type that cannot be rendered from another package"
            }

            if "error" == argumentType.Expression || "any" == argumentType.Expression {
                return nil, "a parameter is typed " + argumentType.Expression + ", which the container cannot resolve"
            }

            /* no bind admits it and by type it would resolve a service nobody files, so it is refused here rather than at the first resolution */
            if true == isPointerToScalarType(argumentType) {
                return nil, "a parameter is a pointer to a scalar (" + argumentType.Expression + "), which the container neither binds nor resolves"
            }

            for _, name := range parameter.Names {
                if "_" == name.Name {
                    return nil, "a parameter is blank, so it cannot be bound"
                }

                arguments = append(arguments, &constructorArgument{
                    Name:      name.Name,
                    Type:      argumentType,
                    IsScalar:  isScalarType(argumentType),
                    IsContext: false == argumentType.IsPointer && true == isNamedType(argumentType, "context", "Context"),
                    IsRuntime: false == argumentType.IsPointer && true == isNamedType(argumentType, containerContractImportPath, "Runtime"),
                })
            }
        }
    }

    if "" != directives.serviceNameIdentifier && false == ast.IsExported(directives.serviceNameIdentifier) {
        return nil, "the service directive names an identifier the generated file cannot reference"
    }

    return &scannedConstructor{
        Name:                  functionDeclaration.Name.Name,
        ImportPath:            importPath,
        PackageName:           packageName,
        ReturnType:            returnType,
        ServiceNameIdentifier: directives.serviceNameIdentifier,
        IsScoped:              directives.isScoped,
        KeepsContext:          directives.keepsContext,
        ReturnsError:          returnsError,
        Arguments:             arguments,
        DirectiveBinds:        directives.binds,
    }, ""
}

/* a type the generator cannot address by name from another package is reported unrenderable rather than guessed at */
func describeType(
    expression ast.Expr,
    importPath string,
    packageName string,
    fileImports map[string]string,
) *referencedType {
    switch typedExpression := expression.(type) {
    case *ast.StarExpr:
        elementType := describeType(typedExpression.X, importPath, packageName, fileImports)
        if nil == elementType {
            return nil
        }

        return &referencedType{
            Expression: "*" + elementType.Expression,
            Qualifier:  elementType.Qualifier,
            ImportPath: elementType.ImportPath,
            IsPointer:  true,
        }
    case *ast.Ident:
        if true == scalarTypeNames[typedExpression.Name] || "error" == typedExpression.Name || "any" == typedExpression.Name {
            return &referencedType{
                Expression: typedExpression.Name,
            }
        }

        if false == ast.IsExported(typedExpression.Name) {
            return nil
        }

        /* a dot import makes an unqualified exported name ambiguous, so the type is unrenderable rather than misattributed */
        if _, hasDotImport := fileImports["."]; true == hasDotImport {
            return nil
        }

        return &referencedType{
            Expression: packageName + "." + typedExpression.Name,
            Qualifier:  packageName,
            ImportPath: importPath,
        }
    case *ast.SelectorExpr:
        qualifier, isIdentifier := typedExpression.X.(*ast.Ident)
        if false == isIdentifier {
            return nil
        }

        qualifiedImportPath, exists := fileImports[qualifier.Name]
        if false == exists {
            return nil
        }

        return &referencedType{
            Expression: qualifier.Name + "." + typedExpression.Sel.Name,
            Qualifier:  qualifier.Name,
            ImportPath: qualifiedImportPath,
        }
    default:
        return nil
    }
}

func isPointerToScalarType(typeReference *referencedType) bool {
    if false == typeReference.IsPointer {
        return false
    }

    return true == isScalarType(&referencedType{
        Expression: strings.TrimLeft(typeReference.Expression, "*"),
        Qualifier:  typeReference.Qualifier,
        ImportPath: typeReference.ImportPath,
    })
}

func isScalarType(typeReference *referencedType) bool {
    if true == typeReference.IsPointer {
        return false
    }

    if true == scalarTypeNames[typeReference.Expression] {
        return true
    }

    return isStandardDuration(typeReference)
}

/* isStandardDuration matches time.Duration by the resolved import path, so the spelled qualifier — an aliased stdlib import, a foreign package that happens to be called time — cannot mislead the classification. */
func isStandardDuration(typeReference *referencedType) bool {
    return false == typeReference.IsPointer && true == isNamedType(typeReference, "time", "Duration")
}

/* isNamedType matches a type by its resolved import path and its name, a pointer to it included, never by the spelled qualifier */
func isNamedType(typeReference *referencedType, importPath string, name string) bool {
    if nil == typeReference || importPath != typeReference.ImportPath {
        return false
    }

    separatorIndex := strings.LastIndex(typeReference.Expression, ".")

    return 0 <= separatorIndex && name == typeReference.Expression[separatorIndex+1:]
}

func structKey(typeReference *referencedType) string {
    if nil == typeReference {
        return ""
    }

    expression := typeReference.Expression

    return typeReference.ImportPath + "." + expression[strings.LastIndex(expression, ".")+1:]
}

/* collectStructFields records the fields of every struct a file declares, an embedded field under its type's name and a field of a type the generated file could not render left out */
func collectStructFields(fileNode *ast.File, importPath string, fileImports map[string]string, structFields map[string][]*fieldReference) {
    for _, declaration := range fileNode.Decls {
        generalDeclaration, isGeneral := declaration.(*ast.GenDecl)
        if false == isGeneral || token.TYPE != generalDeclaration.Tok {
            continue
        }

        for _, specification := range generalDeclaration.Specs {
            typeSpecification, isType := specification.(*ast.TypeSpec)
            if false == isType {
                continue
            }

            structType, isStruct := typeSpecification.Type.(*ast.StructType)
            if false == isStruct || nil == structType.Fields {
                continue
            }

            fields := make([]*fieldReference, 0, len(structType.Fields.List))
            for _, field := range structType.Fields.List {
                fieldType := describeType(field.Type, importPath, fileNode.Name.Name, fileImports)
                if nil == fieldType {
                    continue
                }

                if 0 == len(field.Names) {
                    expression := strings.TrimPrefix(fieldType.Expression, "*")
                    fields = append(fields, &fieldReference{Name: expression[strings.LastIndex(expression, ".")+1:], Type: fieldType})

                    continue
                }

                for _, name := range field.Names {
                    fields = append(fields, &fieldReference{Name: name.Name, Type: fieldType})
                }
            }

            structFields[importPath+"."+typeSpecification.Name.Name] = fields
        }
    }
}

func collectImports(fileNode *ast.File) map[string]string {
    fileImports := make(map[string]string)

    /* explicit aliases first: Go guarantees their uniqueness in a file */
    for _, importSpec := range fileNode.Imports {
        if nil == importSpec.Name {
            continue
        }

        importPath, unquoteErr := strconv.Unquote(importSpec.Path.Value)
        if nil != unquoteErr {
            continue
        }

        fileImports[importSpec.Name.Name] = importPath
    }

    /* a path base never overrides an alias, and a base two unnamed imports share identifies neither and is dropped for both */
    basePathByName := make(map[string]string)
    baseCountByName := make(map[string]int)

    for _, importSpec := range fileNode.Imports {
        if nil != importSpec.Name {
            continue
        }

        importPath, unquoteErr := strconv.Unquote(importSpec.Path.Value)
        if nil != unquoteErr {
            continue
        }

        base := path.Base(importPath)
        basePathByName[base] = importPath
        baseCountByName[base] = baseCountByName[base] + 1
    }

    for base, count := range baseCountByName {
        if 1 != count {
            continue
        }

        if _, exists := fileImports[base]; false == exists {
            fileImports[base] = basePathByName[base]
        }
    }

    /* the package name is not always the last path segment, so the conventional names are fallbacks */
    candidatePathByName := make(map[string]string)
    candidateCountByName := make(map[string]int)

    for _, importSpec := range fileNode.Imports {
        if nil != importSpec.Name {
            continue
        }

        importPath, unquoteErr := strconv.Unquote(importSpec.Path.Value)
        if nil != unquoteErr {
            continue
        }

        for _, candidate := range packageNameCandidates(importPath) {
            /* a name two unnamed bases contested is not claimed by a guess for a third import */
            if 1 < baseCountByName[candidate] {
                continue
            }

            candidatePathByName[candidate] = importPath
            candidateCountByName[candidate] = candidateCountByName[candidate] + 1
        }
    }

    for candidate, count := range candidateCountByName {
        if 1 != count {
            continue
        }

        if _, exists := fileImports[candidate]; false == exists {
            fileImports[candidate] = candidatePathByName[candidate]
        }
    }

    claimVersionedParentNames(fileNode, fileImports, func(name string) bool {
        return 0 < baseCountByName[name] || 0 < candidateCountByName[name]
    })

    return fileImports
}

/* claimVersionedParentNames reads "redis" in ".../go-redis/v9"; the weakest guess, it takes only a name no other rule named */
func claimVersionedParentNames(fileNode *ast.File, fileImports map[string]string, isNamed func(name string) bool) {
    pathByName := make(map[string]string)
    countByName := make(map[string]int)

    for _, importSpec := range fileNode.Imports {
        if nil != importSpec.Name {
            continue
        }

        importPath, unquoteErr := strconv.Unquote(importSpec.Path.Value)
        if nil != unquoteErr || false == isMajorVersionSegment(path.Base(importPath)) {
            continue
        }

        for _, candidate := range packageNameCandidates(path.Dir(importPath)) {
            pathByName[candidate] = importPath
            countByName[candidate] = countByName[candidate] + 1
        }
    }

    for candidate, count := range countByName {
        if _, exists := fileImports[candidate]; true == exists || 1 != count || true == isNamed(candidate) {
            continue
        }

        fileImports[candidate] = pathByName[candidate]
    }
}

func packageNameCandidates(importPath string) []string {
    base := path.Base(importPath)

    candidates := make([]string, 0, 2)

    if true == isMajorVersionSegment(base) {
        parent := path.Base(path.Dir(importPath))
        if "" != parent && "." != parent && "/" != parent {
            candidates = append(candidates, parent)
        }
    }

    if dotIndex := strings.Index(base, "."); 0 < dotIndex {
        candidates = append(candidates, base[:dotIndex])
    }

    if hyphenIndex := strings.LastIndex(base, "-"); 0 <= hyphenIndex && hyphenIndex+1 < len(base) {
        candidates = append(candidates, base[hyphenIndex+1:])
    }

    return candidates
}

func isMajorVersionSegment(value string) bool {
    if 2 > len(value) || 'v' != value[0] {
        return false
    }

    for _, character := range value[1:] {
        if '0' > character || '9' < character {
            return false
        }
    }

    return true
}

func derivedImportPath(rootImportPath string, rootDirectory string, filePath string) (string, error) {
    relativeDirectory, relativeErr := filepath.Rel(rootDirectory, filepath.Dir(filePath))
    if nil != relativeErr {
        return "", exception.NewError(
            "could not derive the import path of a scanned file",
            map[string]any{
                "file": filePath,
            },
            relativeErr,
        )
    }

    if "." == relativeDirectory {
        return rootImportPath, nil
    }

    return rootImportPath + "/" + filepath.ToSlash(relativeDirectory), nil
}
