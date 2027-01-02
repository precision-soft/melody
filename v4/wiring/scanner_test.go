package wiring

import (
    "errors"
    "go/parser"
    "go/token"
    "os"
    "path/filepath"
    "strings"
    "testing"

    "github.com/precision-soft/melody/v4/exception"
)

func scanFixture(t *testing.T) *scanOutcome {
    t.Helper()

    bindSet := NewBindSet()

    packageBinding := bindSet.Package(fixtureImportPath, fixtureDirectory)

    scanResult, scanErr := scanBinding(scanRequest{ProjectDirectory: fixtureProjectDirectory, PackageBinding: packageBinding})
    if nil != scanErr {
        t.Fatalf("expected the fixture to scan, got %v", scanErr)
    }

    return scanResult
}

func constructorByName(scanResult *scanOutcome, name string) *scannedConstructor {
    for _, constructor := range scanResult.Constructors {
        if name == constructor.Name {
            return constructor
        }
    }

    return nil
}

func TestScan_ClassifiesArgumentsAsScalarsOrServices(t *testing.T) {
    constructor := constructorByName(scanFixture(t), "NewUserService")
    if nil == constructor {
        t.Fatalf("expected the constructor to be found")
    }

    expectations := map[string]bool{
        "repository": false,
        "logger":     false,
        "sessionTtl": true,
        "stageEnv":   true,
    }

    if len(expectations) != len(constructor.Arguments) {
        t.Fatalf("expected %d arguments, got %d", len(expectations), len(constructor.Arguments))
    }

    for _, argument := range constructor.Arguments {
        expected, exists := expectations[argument.Name]
        if false == exists {
            t.Fatalf("unexpected argument %q", argument.Name)
        }

        if expected != argument.IsScalar {
            t.Fatalf("expected %q scalar classification to be %t", argument.Name, expected)
        }
    }
}

func TestScan_TreatsDurationAsAScalar(t *testing.T) {
    constructor := constructorByName(scanFixture(t), "NewUserService")

    for _, argument := range constructor.Arguments {
        if "sessionTtl" != argument.Name {
            continue
        }

        if false == argument.IsScalar {
            t.Fatalf("expected a duration argument to be treated as a scalar")
        }

        if "time.Duration" != argument.Type.Expression {
            t.Fatalf("unexpected type expression %q", argument.Type.Expression)
        }

        return
    }

    t.Fatalf("expected the duration argument to be found")
}

func TestScan_RecordsWhetherTheConstructorReturnsAnError(t *testing.T) {
    scanResult := scanFixture(t)

    if false == constructorByName(scanResult, "NewUserService").ReturnsError {
        t.Fatalf("expected the error return to be recorded")
    }

    if true == constructorByName(scanResult, "NewInvoiceService").ReturnsError {
        t.Fatalf("expected the single-value return to be recorded")
    }
}

func TestScan_DerivesTheImportPathOfANestedPackage(t *testing.T) {
    constructor := constructorByName(scanFixture(t), "NewUserService")

    for _, argument := range constructor.Arguments {
        if "logger" != argument.Name {
            continue
        }

        if fixtureImportPath+"/contract" != argument.Type.ImportPath {
            t.Fatalf("unexpected import path %q", argument.Type.ImportPath)
        }

        return
    }

    t.Fatalf("expected the logger argument to be found")
}

func TestScan_ReadsTheBindDirective(t *testing.T) {
    constructor := constructorByName(scanFixture(t), "NewReportingService")
    if nil == constructor {
        t.Fatalf("expected the constructor to be found")
    }

    if "fixture.reporting_url" != constructor.DirectiveBinds["reportingUrl"] {
        t.Fatalf("unexpected directive binds %v", constructor.DirectiveBinds)
    }
}

func TestScan_SkipsTheIgnoreDirective(t *testing.T) {
    scanResult := scanFixture(t)

    if nil != constructorByName(scanResult, "NewExcludedByDirective") {
        t.Fatalf("expected the ignored constructor to be absent")
    }

    for _, skipped := range scanResult.Skipped {
        if "NewExcludedByDirective" == skipped.Name {
            t.Fatalf("expected the ignored constructor to be absent from the skip report as well")
        }
    }
}

func TestScan_ReportsUnwireableShapesWithTheirLocation(t *testing.T) {
    scanResult := scanFixture(t)

    for _, name := range []string{"NewGenericHolder", "NewVariadicService"} {
        found := false

        for _, skipped := range scanResult.Skipped {
            if name != skipped.Name {
                continue
            }

            found = true

            if "" == skipped.File || 0 == skipped.Line {
                t.Fatalf("expected %s to be reported with a location", name)
            }

            if "" == skipped.Reason {
                t.Fatalf("expected %s to be reported with a reason", name)
            }
        }

        if false == found {
            t.Fatalf("expected %s to be reported as skipped", name)
        }
    }
}

func TestScan_ReportsAMissingDirectory(t *testing.T) {
    bindSet := NewBindSet()

    _, scanErr := scanBinding(scanRequest{ProjectDirectory: fixtureProjectDirectory, PackageBinding: bindSet.Package("github.com/acme/missing", "wiring/internal/fixture/missing")})
    if nil == scanErr {
        t.Fatalf("expected a missing directory to be reported")
    }

    if false == strings.Contains(scanErr.Error(), "could not resolve the package directory") {
        t.Fatalf("unexpected error: %v", scanErr)
    }
}

func TestDirectiveRemainder_MatchesTheDirectiveExactly(t *testing.T) {
    cases := []struct {
        text      string
        directive string
        remainder string
        matches   bool
    }{
        {"//melody:service ServiceName", serviceDirective, "ServiceName", true},
        {"//melody:service", serviceDirective, "", true},
        {"//melody:serviceFoo", serviceDirective, "", false},
        {"//melody:bind url=app.url", bindDirective, "url=app.url", true},
        {"//melody:bindx=y", bindDirective, "", false},
    }

    for _, currentCase := range cases {
        remainder, matches := directiveRemainder(currentCase.text, currentCase.directive)

        if currentCase.matches != matches || currentCase.remainder != remainder {
            t.Fatalf(
                "unexpected directive match for %q: got (%q, %v), want (%q, %v)",
                currentCase.text,
                remainder,
                matches,
                currentCase.remainder,
                currentCase.matches,
            )
        }
    }
}

func TestPackageNameCandidates_CoverTheConventionalShapes(t *testing.T) {
    cases := []struct {
        importPath string
        candidates []string
    }{
        {"github.com/precision-soft/melody/v4", []string{"melody"}},
        {"gopkg.in/yaml.v3", []string{"yaml"}},
        {"github.com/redis/go-redis", []string{"redis"}},
        {"example.com/plain", []string{}},
    }

    for _, currentCase := range cases {
        candidates := packageNameCandidates(currentCase.importPath)

        if len(currentCase.candidates) != len(candidates) {
            t.Fatalf("unexpected candidates for %q: got %v, want %v", currentCase.importPath, candidates, currentCase.candidates)
        }

        for index, candidate := range candidates {
            if currentCase.candidates[index] != candidate {
                t.Fatalf("unexpected candidates for %q: got %v, want %v", currentCase.importPath, candidates, currentCase.candidates)
            }
        }
    }
}

func TestCollectImports_ResolvesAQualifierThePathBaseDoesNotSpell(t *testing.T) {
    source := `package sample

import (
    "gopkg.in/yaml.v3"
    "github.com/precision-soft/melody/v4"
    redis "github.com/other/custom-alias"
)
`

    fileNode, parseErr := parser.ParseFile(token.NewFileSet(), "sample.go", source, parser.ParseComments)
    if nil != parseErr {
        t.Fatalf("could not parse the sample source: %v", parseErr)
    }

    fileImports := collectImports(fileNode)

    if "gopkg.in/yaml.v3" != fileImports["yaml"] {
        t.Fatalf("expected the yaml qualifier to resolve, got %q", fileImports["yaml"])
    }

    if "github.com/precision-soft/melody/v4" != fileImports["melody"] {
        t.Fatalf("expected the melody qualifier to resolve, got %q", fileImports["melody"])
    }

    if "github.com/other/custom-alias" != fileImports["redis"] {
        t.Fatalf("expected the explicit alias to win, got %q", fileImports["redis"])
    }
}

func TestScan_SkipsVendorDirectoriesAndMainPackages(t *testing.T) {
    projectDirectory := t.TempDir()

    writeScanFile := func(relativePath string, content string) {
        t.Helper()

        fullPath := filepath.Join(projectDirectory, relativePath)
        if mkdirErr := os.MkdirAll(filepath.Dir(fullPath), 0o755); nil != mkdirErr {
            t.Fatalf("mkdir: %v", mkdirErr)
        }

        if writeErr := os.WriteFile(fullPath, []byte(content), 0o644); nil != writeErr {
            t.Fatalf("write: %v", writeErr)
        }
    }

    writeScanFile("app/service.go", "package app\n\ntype Thing struct{}\n\nfunc NewThing() *Thing {\n    return &Thing{}\n}\n")
    writeScanFile("app/vendor/dep/dep.go", "package dep\n\ntype Vendored struct{}\n\nfunc NewVendored() *Vendored {\n    return &Vendored{}\n}\n")
    writeScanFile("app/cmd/main.go", "package main\n\ntype Program struct{}\n\nfunc NewProgram() *Program {\n    return &Program{}\n}\n\n//melody:ignore\nfunc NewAcknowledged() *Program {\n    return &Program{}\n}\n\nfunc main() {}\n")

    bindSet := NewBindSet()
    binding := bindSet.Package("example.com/proj/app", "app")

    scanResult, scanErr := scanBinding(scanRequest{ProjectDirectory: projectDirectory, PackageBinding: binding})
    if nil != scanErr {
        t.Fatalf("scan: %v", scanErr)
    }

    if nil == constructorByName(scanResult, "NewThing") {
        t.Fatalf("expected the regular constructor to be found")
    }

    if nil != constructorByName(scanResult, "NewVendored") {
        t.Fatalf("expected the vendored constructor to be skipped")
    }

    if nil != constructorByName(scanResult, "NewProgram") {
        t.Fatalf("expected the main-package constructor to be skipped")
    }

    var mainSkip *SkippedConstructor
    for _, skipped := range scanResult.Skipped {
        if "NewAcknowledged" == skipped.Name {
            t.Fatalf("expected the ignore directive to acknowledge the main-package constructor, got %+v", skipped)
        }

        if "NewProgram" == skipped.Name {
            mainSkip = skipped
        }
    }

    if nil == mainSkip || false == strings.Contains(mainSkip.Reason, "main package") {
        t.Fatalf("expected the main-package constructor reported as skipped with its reason, got %+v", scanResult.Skipped)
    }

    if 1 != len(scanResult.SkippedVendorDirectories) || false == strings.HasSuffix(scanResult.SkippedVendorDirectories[0], filepath.Join("app", "vendor")) {
        t.Fatalf("expected the vendor directory recorded, got %v", scanResult.SkippedVendorDirectories)
    }
}

func TestScan_BuildTaggedConstructorIsExcludedUntilTagIsPassed(t *testing.T) {
    projectDirectory := t.TempDir()

    writeScanFile := func(relativePath string, content string) {
        t.Helper()

        fullPath := filepath.Join(projectDirectory, relativePath)
        if mkdirErr := os.MkdirAll(filepath.Dir(fullPath), 0o755); nil != mkdirErr {
            t.Fatalf("mkdir: %v", mkdirErr)
        }

        if writeErr := os.WriteFile(fullPath, []byte(content), 0o644); nil != writeErr {
            t.Fatalf("write: %v", writeErr)
        }
    }

    writeScanFile("app/service.go", "package app\n\ntype Thing struct{}\n\nfunc NewThing() *Thing {\n    return &Thing{}\n}\n")
    writeScanFile("app/postgres.go", "//go:build with_postgres\n\npackage app\n\ntype Postgres struct{}\n\nfunc NewPostgres() *Postgres {\n    return &Postgres{}\n}\n")

    bindSet := NewBindSet()
    binding := bindSet.Package("example.com/proj/app", "app")

    withoutTag, scanErr := scanBinding(scanRequest{ProjectDirectory: projectDirectory, PackageBinding: binding})
    if nil != scanErr {
        t.Fatalf("scan without tag: %v", scanErr)
    }

    if nil != constructorByName(withoutTag, "NewPostgres") {
        t.Fatalf("expected the tagged constructor to be excluded without the build tag")
    }

    if 1 != len(withoutTag.ExcludedFiles) || false == strings.HasSuffix(withoutTag.ExcludedFiles[0], filepath.Join("app", "postgres.go")) {
        t.Fatalf("expected the tagged file named as excluded, got %v", withoutTag.ExcludedFiles)
    }

    withTag, scanErr := scanBinding(scanRequest{ProjectDirectory: projectDirectory, PackageBinding: binding, BuildTags: []string{"with_postgres"}})
    if nil != scanErr {
        t.Fatalf("scan with tag: %v", scanErr)
    }

    if nil == constructorByName(withTag, "NewPostgres") {
        t.Fatalf("expected the tagged constructor to be scanned once its build tag is passed")
    }

    if 0 != len(withTag.ExcludedFiles) {
        t.Fatalf("expected no excluded files once the tag is passed, got %v", withTag.ExcludedFiles)
    }

    withoutTags, scanErr := scanBinding(scanRequest{ProjectDirectory: projectDirectory, PackageBinding: binding, BuildTags: []string{}})
    if nil != scanErr {
        t.Fatalf("scan with no tags: %v", scanErr)
    }

    if nil != constructorByName(withoutTags, "NewPostgres") || len(withoutTag.ExcludedFiles) != len(withoutTags.ExcludedFiles) || len(withoutTag.Constructors) != len(withoutTags.Constructors) {
        t.Fatalf("expected an empty tag list to answer what no tags answer, got %+v and %+v", withoutTag, withoutTags)
    }
}

func TestScan_AFileTheGoToolIgnoresIsNotReportedAsExcluded(t *testing.T) {
    projectDirectory := t.TempDir()

    writeFixtureFile(t, projectDirectory, "app/service.go", "package app\n\ntype Thing struct{}\n\nfunc NewThing() *Thing {\n    return &Thing{}\n}\n")
    writeFixtureFile(t, projectDirectory, "app/_draft.go", "package app\n\ntype Draft struct{}\n\nfunc NewDraft() *Draft {\n    return &Draft{}\n}\n")
    writeFixtureFile(t, projectDirectory, "app/.hidden.go", "package app\n\ntype Hidden struct{}\n\nfunc NewHidden() *Hidden {\n    return &Hidden{}\n}\n")

    scanResult, scanErr := scanBinding(scanRequest{ProjectDirectory: projectDirectory, PackageBinding: NewBindSet().Package("example.com/proj/app", "app"), BuildTags: []string{"draft"}})
    if nil != scanErr {
        t.Fatalf("scan: %v", scanErr)
    }

    if 0 != len(scanResult.ExcludedFiles) || nil != constructorByName(scanResult, "NewDraft") || nil != constructorByName(scanResult, "NewHidden") {
        t.Fatalf("expected the files the go tool ignores neither scanned nor reported, got %v", scanResult.ExcludedFiles)
    }
}

const scopedScanFixtureDirectory = "wiring/internal/fixture/scoped"

func scanScopedFixture(t *testing.T) *scanOutcome {
    t.Helper()

    scanResult, scanErr := scanBinding(scanRequest{ProjectDirectory: fixtureProjectDirectory, PackageBinding: NewBindSet().Package(scopedFixtureImportPath, scopedScanFixtureDirectory)})
    if nil != scanErr {
        t.Fatalf("expected the scoped fixture to scan, got %v", scanErr)
    }

    return scanResult
}

func TestScan_RecordsTheScopedDirective(t *testing.T) {
    scanResult := scanScopedFixture(t)

    trail := constructorByName(scanResult, "NewRequestTrail")
    if nil == trail {
        t.Fatalf("expected the scoped constructor to be found")
    }

    if false == trail.IsScoped {
        t.Fatalf("expected the constructor to be marked scoped")
    }

    if "ServiceRequestTrail" != trail.ServiceNameIdentifier {
        t.Fatalf("expected the scoped directive to leave the service directive alone, got %q", trail.ServiceNameIdentifier)
    }

    writer := constructorByName(scanResult, "NewProcessWriter")
    if nil == writer {
        t.Fatalf("expected the container constructor to be found")
    }

    if true == writer.IsScoped {
        t.Fatalf("expected a constructor without the directive to stay container-owned")
    }
}

func TestScan_ScopedDirectiveDoesNotMatchALongerWordAndRefusesIt(t *testing.T) {
    projectDirectory := t.TempDir()

    writeFixtureFile(t, projectDirectory, "domain/service.go", `package domain

//melody:scopedLater
func NewNearlyScoped() *NearlyScoped {
    return &NearlyScoped{}
}

type NearlyScoped struct {
}
`)

    _, scanErr := scanBinding(scanRequest{ProjectDirectory: projectDirectory, PackageBinding: NewBindSet().Package("github.com/acme/app/domain", "domain")})
    if nil == scanErr {
        t.Fatalf("expected the unknown directive to be refused")
    }

    directiveErr := errors.Unwrap(scanErr)
    if nil == directiveErr || false == strings.Contains(directiveErr.Error(), "an unknown melody directive is not one of bind, ignore, keeps-context, service or scoped") {
        t.Fatalf("unexpected error: %v (cause %v)", scanErr, directiveErr)
    }
}

func TestScan_RefusesAMalformedBindDirective(t *testing.T) {
    for _, malformed := range []string{"//melody:bind dsn app.dsn", "//melody:bind dsn="} {
        projectDirectory := t.TempDir()

        writeFixtureFile(t, projectDirectory, "domain/service.go", `package domain

`+malformed+`
func NewRepository(dsn string) *Repository {
    return &Repository{}
}

type Repository struct {
}
`)

        _, scanErr := scanBinding(scanRequest{ProjectDirectory: projectDirectory, PackageBinding: NewBindSet().Package("github.com/acme/app/domain", "domain")})
        if nil == scanErr {
            t.Fatalf("expected the malformed bind %q to be refused", malformed)
        }

        bindErr := errors.Unwrap(scanErr)
        if nil == bindErr || false == strings.Contains(bindErr.Error(), "a bind directive assignment must be spelled argument=parameter") {
            t.Fatalf("unexpected error for %q: %v (cause %v)", malformed, scanErr, bindErr)
        }
    }
}

func TestScan_IgnoreDirectiveAcceptsAReason(t *testing.T) {
    projectDirectory := t.TempDir()

    writeFixtureFile(t, projectDirectory, "domain/service.go", `package domain

//melody:ignore kept as a test double
func NewDouble() *Double {
    return &Double{}
}

type Double struct {
}
`)

    scanResult, scanErr := scanBinding(scanRequest{ProjectDirectory: projectDirectory, PackageBinding: NewBindSet().Package("github.com/acme/app/domain", "domain")})
    if nil != scanErr {
        t.Fatalf("scan: %v", scanErr)
    }

    if nil != constructorByName(scanResult, "NewDouble") {
        t.Fatalf("expected the acknowledged constructor to be left out")
    }

    if 0 != len(scanResult.Skipped) {
        t.Fatalf("expected an ignored constructor not to be reported as skipped, got %v", scanResult.Skipped)
    }
}

func TestScan_ResolvesASymlinkedRootDirectory(t *testing.T) {
    projectDirectory := t.TempDir()

    writeFixtureFile(t, projectDirectory, "real/service.go", `package real

func NewThing() *Thing {
    return &Thing{}
}

type Thing struct {
}
`)

    if symlinkErr := os.Symlink(filepath.Join(projectDirectory, "real"), filepath.Join(projectDirectory, "domain")); nil != symlinkErr {
        t.Fatalf("symlink: %v", symlinkErr)
    }

    scanResult, scanErr := scanBinding(scanRequest{ProjectDirectory: projectDirectory, PackageBinding: NewBindSet().Package("github.com/acme/app/real", "domain")})
    if nil != scanErr {
        t.Fatalf("scan: %v", scanErr)
    }

    if nil == constructorByName(scanResult, "NewThing") {
        t.Fatalf("expected the constructor behind the symlinked root to be scanned")
    }
}

func TestScan_RefusesAnEmptyServiceOrBindDirective(t *testing.T) {
    for directive, refusal := range map[string]string{
        "//melody:service": "a service directive names the exported constant of the service name",
        "//melody:bind":    "a bind directive carries at least one argument=parameter assignment",
    } {
        projectDirectory := t.TempDir()

        writeFixtureFile(t, projectDirectory, "domain/service.go", `package domain

`+directive+`
func NewRepository(dsn string) *Repository {
    return &Repository{}
}

type Repository struct {
}
`)

        _, scanErr := scanBinding(scanRequest{ProjectDirectory: projectDirectory, PackageBinding: NewBindSet().Package("github.com/acme/app/domain", "domain")})
        if nil == scanErr {
            t.Fatalf("expected the empty directive %q to be refused", directive)
        }

        cause := errors.Unwrap(scanErr)
        if nil == cause || false == strings.Contains(cause.Error(), refusal) {
            t.Fatalf("unexpected error for %q: %v (cause %v)", directive, scanErr, cause)
        }

        if "NewRepository" != exception.LogContext(cause, exception.LogContextOptions{})["constructor"] {
            t.Fatalf("expected the refusal to name the constructor, got %v", exception.LogContext(cause, exception.LogContextOptions{}))
        }
    }
}

func TestScan_RefusesADirectiveWrittenWithABlankAfterTheSlashes(t *testing.T) {
    for spelling, expected := range map[string]string{
        "// melody:ignore":               "//melody:ignore",
        "//  melody:scoped":              "//melody:scoped",
        "//\tmelody:service app.service": "//melody:service",
    } {
        projectDirectory := t.TempDir()

        writeFixtureFile(t, projectDirectory, "domain/service.go", "package domain\n\n"+spelling+"\nfunc NewSpaced() *Spaced {\n    return &Spaced{}\n}\n\ntype Spaced struct {\n}\n")

        _, scanErr := scanBinding(scanRequest{ProjectDirectory: projectDirectory, PackageBinding: NewBindSet().Package("github.com/acme/app/domain", "domain")})

        var directiveErr *exception.Error
        if false == errors.As(errors.Unwrap(scanErr), &directiveErr) || false == strings.Contains(directiveErr.Error(), "no blank after the slashes") || expected != directiveErr.Context()["expected"] {
            t.Fatalf("expected %q refused naming %q, got %v", spelling, expected, scanErr)
        }
    }

    projectDirectory := t.TempDir()
    writeFixtureFile(t, projectDirectory, "domain/service.go", "package domain\n\n//melody:ignore not a service\nfunc NewIgnored() *Ignored {\n    return &Ignored{}\n}\n\ntype Ignored struct {\n}\n")

    if _, scanErr := scanBinding(scanRequest{ProjectDirectory: projectDirectory, PackageBinding: NewBindSet().Package("github.com/acme/app/domain", "domain")}); nil != scanErr {
        t.Fatalf("expected the directive written without a blank accepted, got %v", scanErr)
    }
}

func TestScan_RefusesANilPackageBinding(t *testing.T) {
    scanResult, scanErr := scanBinding(scanRequest{ProjectDirectory: fixtureProjectDirectory})
    if nil == scanErr || nil != scanResult {
        t.Fatalf("expected a nil package binding refused, got %v (%v)", scanResult, scanErr)
    }

    if "a package binding is required to scan" != scanErr.Error() {
        t.Fatalf("expected the refusal to name the missing binding, got %q", scanErr.Error())
    }
}

func TestScan_RefusesADirectiveDetachedFromItsConstructor(t *testing.T) {
    for name, source := range map[string]string{
        "a blank line under the directive":  "package domain\n\n//melody:scoped\n\nfunc NewDetached() *Detached {\n    return &Detached{}\n}\n\ntype Detached struct {\n}\n",
        "a directive above the doc comment": "package domain\n\n//melody:ignore\n\n/* NewDetached builds one. */\nfunc NewDetached() *Detached {\n    return &Detached{}\n}\n\ntype Detached struct {\n}\n",
        "a directive inside the body":       "package domain\n\nfunc NewDetached() *Detached {\n    //melody:service ServiceDetached\n    return &Detached{}\n}\n\ntype Detached struct {\n}\n",
    } {
        projectDirectory := t.TempDir()

        writeFixtureFile(t, projectDirectory, "domain/service.go", source)

        _, scanErr := scanBinding(scanRequest{ProjectDirectory: projectDirectory, PackageBinding: NewBindSet().Package("github.com/acme/app/domain", "domain")})

        var directiveErr *exception.Error
        if false == errors.As(errors.Unwrap(scanErr), &directiveErr) || false == strings.Contains(directiveErr.Error(), "attached to no function") {
            t.Fatalf("expected %s refused, got %v", name, scanErr)
        }
    }
}

func TestScan_RefusesAMisspelledDirectiveNoConstructorHolds(t *testing.T) {
    constructor := "\nfunc NewNamed() *Named {\n    return &Named{}\n}\n\ntype Named struct {\n}\n"
    helper := "\nfunc Newnamed() *Named {\n    return &Named{}\n}\n"

    for source, expected := range map[string]string{
        "// melody:scoped\n" + constructor:          "no blank after the slashes",
        "// melody:scoped" + helper + constructor:   "no blank after the slashes",
        "/* melody:scoped */" + helper + constructor: "written as a block comment",
        "/* melody:scoped */\n" + constructor:        "written as a block comment",
    } {
        projectDirectory := t.TempDir()

        writeFixtureFile(t, projectDirectory, "domain/service.go", "package domain\n\n"+source)

        _, scanErr := scanBinding(scanRequest{ProjectDirectory: projectDirectory, PackageBinding: NewBindSet().Package("github.com/acme/app/domain", "domain")})

        var directiveErr *exception.Error
        if false == errors.As(errors.Unwrap(scanErr), &directiveErr) || false == strings.Contains(directiveErr.Error(), expected) || 3 != directiveErr.Context()["line"] {
            t.Errorf("expected %q refused with %q at line 3, got %v", source, expected, scanErr)
        }
    }
}

func TestScan_ABlockCommentNamingACommandIsProse(t *testing.T) {
    projectDirectory := t.TempDir()

    writeFixtureFile(t, projectDirectory, "domain/service.go", "package domain\n\ntype Named struct {\n}\n\n/* melody:messagebus:consume calls it for each message */\nfunc (instance *Named) Handle() {\n}\n")

    if _, scanErr := scanBinding(scanRequest{ProjectDirectory: projectDirectory, PackageBinding: NewBindSet().Package("github.com/acme/app/domain", "domain")}); nil != scanErr {
        t.Fatalf("expected the comment read as prose, got %v", scanErr)
    }
}

func TestScan_SkipsANestedModule(t *testing.T) {
    projectDirectory := t.TempDir()

    writeFixtureFile(t, projectDirectory, "domain/service.go", "package domain\n\nfunc NewKept() *Kept {\n    return &Kept{}\n}\n\ntype Kept struct {\n}\n")
    writeFixtureFile(t, projectDirectory, "domain/tool/go.mod", "module github.com/acme/tool\n")
    writeFixtureFile(t, projectDirectory, "domain/tool/service.go", "package tool\n\nfunc NewForeign() *Foreign {\n    return &Foreign{}\n}\n\ntype Foreign struct {\n}\n")

    scanResult, scanErr := scanBinding(scanRequest{ProjectDirectory: projectDirectory, PackageBinding: NewBindSet().Package("github.com/acme/app/domain", "domain")})
    if nil != scanErr {
        t.Fatalf("unexpected scan error: %v", scanErr)
    }

    if nil == constructorByName(scanResult, "NewKept") || nil != constructorByName(scanResult, "NewForeign") {
        t.Fatalf("expected the nested module left out, got %v", scanResult.Constructors)
    }
}

func TestScan_RefusesAServiceDirectiveThatIsNotOneIdentifier(t *testing.T) {
    for _, directive := range []string{"//melody:service ServiceA.Other", "//melody:service ServiceA ServiceB", "//melody:service Service-A"} {
        projectDirectory := t.TempDir()

        writeFixtureFile(t, projectDirectory, "domain/service.go", "package domain\n\n"+directive+"\nfunc NewNamed() *Named {\n    return &Named{}\n}\n\ntype Named struct {\n}\n")

        _, scanErr := scanBinding(scanRequest{ProjectDirectory: projectDirectory, PackageBinding: NewBindSet().Package("github.com/acme/app/domain", "domain")})

        var directiveErr *exception.Error
        if false == errors.As(errors.Unwrap(scanErr), &directiveErr) || false == strings.Contains(directiveErr.Error(), "names exactly one exported constant") || "NewNamed" != directiveErr.Context()["constructor"] {
            t.Fatalf("expected %q refused naming the constructor, got %v", directive, scanErr)
        }
    }
}

func TestScan_RefusesADirectiveWrittenAsABlockComment(t *testing.T) {
    for spelling, expected := range map[string]string{
        "/* melody:scoped */":                           "//melody:scoped",
        "/*melody:ignore*/":                             "//melody:ignore",
        "/* melody:service ServiceNamed */":             "//melody:service ServiceNamed",
        "/* NewNamed builds one. */\n/*melody:scoped*/": "//melody:scoped",
    } {
        projectDirectory := t.TempDir()

        writeFixtureFile(t, projectDirectory, "domain/service.go", "package domain\n\n"+spelling+"\nfunc NewNamed() *Named {\n    return &Named{}\n}\n\ntype Named struct {\n}\n")

        _, scanErr := scanBinding(scanRequest{ProjectDirectory: projectDirectory, PackageBinding: NewBindSet().Package("github.com/acme/app/domain", "domain")})

        var directiveErr *exception.Error
        if false == errors.As(errors.Unwrap(scanErr), &directiveErr) || false == strings.Contains(directiveErr.Error(), "written as a block comment") || expected != directiveErr.Context()["expected"] {
            t.Fatalf("expected %q refused naming %q, got %v", spelling, expected, scanErr)
        }
    }

    projectDirectory := t.TempDir()
    writeFixtureFile(t, projectDirectory, "domain/service.go", "package domain\n\n/* melody:scoped */\n\nfunc NewNamed() *Named {\n    return &Named{}\n}\n\ntype Named struct {\n}\n")

    _, scanErr := scanBinding(scanRequest{ProjectDirectory: projectDirectory, PackageBinding: NewBindSet().Package("github.com/acme/app/domain", "domain")})

    var directiveErr *exception.Error
    if false == errors.As(errors.Unwrap(scanErr), &directiveErr) || false == strings.Contains(directiveErr.Error(), "written as a block comment") {
        t.Fatalf("expected a detached block-comment directive refused, got %v", scanErr)
    }
}

func TestScan_MarksAContextParameterByItsImportPath(t *testing.T) {
    scanResult := scanSource(t, map[string]string{
        "domain/service.go": `package domain

import (
    stdcontext "context"

    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/acme/app/context"
)

func NewAliased(ctx stdcontext.Context, runtimeInstance melodycontainercontract.Runtime) *Aliased {
    return &Aliased{}
}

type Aliased struct{}

func NewForeign(ctx context.Context) *Foreign {
    return &Foreign{}
}

type Foreign struct{}
`,
    })

    aliased := constructorByName(scanResult, "NewAliased")
    if nil == aliased || false == aliased.Arguments[0].IsContext || true == aliased.Arguments[0].IsRuntime || false == aliased.Arguments[1].IsRuntime || true == aliased.Arguments[1].IsContext {
        t.Fatalf("expected the aliased stdlib context and the aliased runtime marked by import path, got %+v", aliased)
    }

    foreign := constructorByName(scanResult, "NewForeign")
    if nil == foreign || true == foreign.Arguments[0].IsContext {
        t.Fatalf("expected a foreign package called context not taken for the standard one, got %+v", foreign)
    }
}

func TestScan_CollectsTheFieldsOfAReturnedStructOfTheScannedPackage(t *testing.T) {
    scanResult := scanSource(t, map[string]string{
        "domain/worker.go": `package domain

import "context"

func NewWorker(ctx context.Context) *Worker {
    return &Worker{}
}

func NewHandle() Handle {
    return nil
}

type Handle interface{}
`,
        "domain/worker_type.go": `package domain

import (
    "context"

    containercontract "github.com/precision-soft/melody/v4/container/contract"
)

type Worker struct {
    context.Context
    cancel  *context.CancelFunc
    runtime containercontract.Runtime
    name    string
}
`,
    })

    worker := constructorByName(scanResult, "NewWorker")
    if nil == worker || 4 != len(worker.ReturnFields) {
        t.Fatalf("expected the four fields of a struct declared in another file, got %+v", worker)
    }

    names := make([]string, 0, len(worker.ReturnFields))
    for _, field := range worker.ReturnFields {
        names = append(names, field.Name+" "+field.Type.Expression)
    }

    if "Context context.Context|cancel *context.CancelFunc|runtime containercontract.Runtime|name string" != strings.Join(names, "|") {
        t.Fatalf("expected the embedded, pointer and plain fields by name and type, got %v", names)
    }

    if handle := constructorByName(scanResult, "NewHandle"); nil == handle || nil != handle.ReturnFields {
        t.Fatalf("expected an interface return to carry no fields, got %+v", handle)
    }
}

func TestScan_ReadsTheKeepsContextDirective(t *testing.T) {
    scanResult := scanSource(t, map[string]string{
        "domain/worker.go": `package domain

import "context"

//melody:keeps-context
func NewWorker(ctx context.Context) *Worker {
    return &Worker{ctx: ctx}
}

type Worker struct {
    ctx context.Context
}
`,
    })

    if worker := constructorByName(scanResult, "NewWorker"); nil == worker || false == worker.KeepsContext {
        t.Fatalf("expected the directive read, got %+v", worker)
    }
}

func TestHasConstructorPrefix_ReadsNewAsAWord(t *testing.T) {
    for _, name := range []string{"New", "NewService", "NewHTTPClient", "NewÉtat"} {
        if false == hasConstructorPrefix(name) {
            t.Fatalf("expected %q read as a constructor", name)
        }
    }

    for _, name := range []string{"NewsFeed", "NewestOrder", "New2", "New_service", "Renew", "Newline"} {
        if true == hasConstructorPrefix(name) {
            t.Fatalf("expected %q not read as a constructor", name)
        }
    }
}

func TestScan_RefusesADirectiveOnAFunctionTheScanDoesNotTakeAsAConstructor(t *testing.T) {
    for name, source := range map[string]string{
        "a method":               "package domain\n\ntype Named struct {\n}\n\n//melody:scoped\nfunc (instance *Named) NewCopy() *Named {\n    return instance\n}\n",
        "an unexported function": "package domain\n\ntype Named struct {\n}\n\n//melody:scoped\nfunc newNamed() *Named {\n    return &Named{}\n}\n",
        "a function without New": "package domain\n\ntype Named struct {\n}\n\n//melody:service ServiceNamed\nfunc BuildNamed() *Named {\n    return &Named{}\n}\n",
    } {
        projectDirectory := t.TempDir()

        writeFixtureFile(t, projectDirectory, "domain/service.go", source)

        _, scanErr := scanBinding(scanRequest{ProjectDirectory: projectDirectory, PackageBinding: NewBindSet().Package("github.com/acme/app/domain", "domain")})

        var directiveErr *exception.Error
        if false == errors.As(errors.Unwrap(scanErr), &directiveErr) || false == strings.Contains(directiveErr.Error(), "does not take as a constructor") {
            t.Fatalf("expected %s refused, got %v", name, scanErr)
        }
    }
}

func TestScan_RefusesADirectiveOnANonConstructorOfAMainPackage(t *testing.T) {
    projectDirectory := t.TempDir()

    writeFixtureFile(t, projectDirectory, "domain/service.go", "package domain\n\ntype Named struct {\n}\n")
    writeFixtureFile(t, projectDirectory, "domain/cmd/main.go", "package main\n\ntype Program struct {\n}\n\n//melody:scoped\nfunc buildProgram() *Program {\n    return &Program{}\n}\n\nfunc main() {\n}\n")

    _, scanErr := scanBinding(scanRequest{ProjectDirectory: projectDirectory, PackageBinding: NewBindSet().Package("github.com/acme/app/domain", "domain")})

    var directiveErr *exception.Error
    if false == errors.As(errors.Unwrap(scanErr), &directiveErr) || false == strings.Contains(directiveErr.Error(), "does not take as a constructor") {
        t.Fatalf("expected the directive on a main package's non-constructor refused, got %v", scanErr)
    }
}

func TestScan_RefusesASecondServiceDirectiveAndASecondBindOfOneArgument(t *testing.T) {
    for directives, expected := range map[string]string{
        "//melody:service ServiceA\n//melody:service ServiceB": "one service directive",
        "//melody:bind name=a.one\n//melody:bind name=a.two":   "binds an argument once",
        "//melody:bind name=a.one name=a.two":                  "binds an argument once",
    } {
        projectDirectory := t.TempDir()

        writeFixtureFile(t, projectDirectory, "domain/service.go", "package domain\n\n"+directives+"\nfunc NewNamed(name string) *Named {\n    return &Named{}\n}\n\ntype Named struct {\n}\n")

        _, scanErr := scanBinding(scanRequest{ProjectDirectory: projectDirectory, PackageBinding: NewBindSet().Package("github.com/acme/app/domain", "domain")})

        var directiveErr *exception.Error
        if false == errors.As(errors.Unwrap(scanErr), &directiveErr) || false == strings.Contains(directiveErr.Error(), expected) || "NewNamed" != directiveErr.Context()["constructor"] {
            t.Fatalf("expected %q refused with %q, got %v", directives, expected, scanErr)
        }
    }
}

func TestScan_SkipsAConstructorTakingOrReturningAPointerToAScalar(t *testing.T) {
    scanResult := scanSource(t, map[string]string{
        "domain/service.go": `package domain

import (
    "time"
)

func NewWithPointerToString(name *string) *Named {
    return &Named{}
}

func NewWithPointerToDuration(timeout *time.Duration) *Named {
    return &Named{}
}

func NewWithPointerToPointerToInt(count **int) *Named {
    return &Named{}
}

func NewPointerToString() *string {
    return nil
}

type Named struct{}
`,
    })

    for _, name := range []string{"NewWithPointerToString", "NewWithPointerToDuration", "NewWithPointerToPointerToInt", "NewPointerToString"} {
        if nil != constructorByName(scanResult, name) {
            t.Fatalf("expected %s skipped, the container neither binds nor resolves a pointer to a scalar", name)
        }

        reported := false
        for _, skipped := range scanResult.Skipped {
            if name == skipped.Name && true == strings.Contains(skipped.Reason, "pointer to a scalar") {
                reported = true
            }
        }

        if false == reported {
            t.Fatalf("expected %s reported as skipped naming the pointer to a scalar, got %+v", name, scanResult.Skipped)
        }
    }
}

func TestCollectImports_AVersionedParentNamesWhatNoOtherImportDoes(t *testing.T) {
    for name, testCase := range map[string]struct {
        imports  string
        name     string
        expected string
    }{
        "alone":                        {`"github.com/redis/go-redis/v9"`, "redis", "github.com/redis/go-redis/v9"},
        "beside an unversioned hyphen": {`"github.com/acme/my-client"; "github.com/other/api-client/v2"`, "client", "github.com/acme/my-client"},
        "beside the name itself":       {`"github.com/acme/redis"; "github.com/redis/go-redis/v9"`, "redis", "github.com/acme/redis"},
        "two versioned parents":        {`"github.com/acme/my-client/v2"; "github.com/other/api-client/v2"`, "client", ""},
    } {
        fileNode, parseErr := parser.ParseFile(token.NewFileSet(), "sample.go", "package sample\nimport ("+testCase.imports+")\n", parser.ImportsOnly)
        if nil != parseErr {
            t.Fatal(parseErr)
        }

        if resolved := collectImports(fileNode)[testCase.name]; testCase.expected != resolved {
            t.Fatalf("%s: expected %q resolved to %q, got %q", name, testCase.name, testCase.expected, resolved)
        }
    }
}
