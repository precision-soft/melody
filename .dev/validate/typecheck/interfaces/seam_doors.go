package main

import (
    "fmt"
    "go/types"
    "path/filepath"
    "slices"
    "sort"
    "strings"

    "golang.org/x/tools/go/packages"
)

/* listSeamDoors returns every exported function, and every exported method of an exported named type, whose first parameter is a seam token: a type named Token declared in a package under the module's internal/ directory whose last segment ends in "seam". Such a door is called by the framework alone, since no importer outside the module can build its first argument, so the apidiff band leaves it out of the measured surface. Each door is spelled as apidiff spells the object: `./<package>.<Name>`, `./<package>.<Type>.<Method>` or `./<package>.(*<Type>).<Method>`, without the prefix in the root package. */
func listSeamDoors(moduleDirectory string, environment []string) ([]string, error) {
    absoluteModuleDirectory, absoluteErr := filepath.Abs(moduleDirectory)
    if nil != absoluteErr {
        return nil, fmt.Errorf("resolve the module directory %s: %w", moduleDirectory, absoluteErr)
    }

    configuration := &packages.Config{
        Mode: packages.NeedName | packages.NeedFiles | packages.NeedTypes | packages.NeedModule,
        Dir:  absoluteModuleDirectory,
        Env:  environment,
    }

    loadedPackageList, loadErr := packages.Load(configuration, "./...")
    if nil != loadErr {
        return nil, fmt.Errorf("load the module's packages: %w", loadErr)
    }

    var modulePath string
    for _, loadedPackage := range loadedPackageList {
        if nil != loadedPackage.Module && absoluteModuleDirectory == filepath.Clean(loadedPackage.Module.Dir) {
            modulePath = loadedPackage.Module.Path

            break
        }
    }
    if "" == modulePath {
        return nil, fmt.Errorf("no package of %s belongs to the module rooted there", absoluteModuleDirectory)
    }

    errorList := []string{}
    doorList := []string{}
    for _, loadedPackage := range loadedPackageList {
        if nil == loadedPackage.Module || modulePath != loadedPackage.Module.Path {
            continue
        }

        for _, packageError := range loadedPackage.Errors {
            errorList = append(errorList, fmt.Sprintf("%s: %s", loadedPackage.PkgPath, packageError.Error()))
        }

        relativePackagePath := strings.TrimPrefix(strings.TrimPrefix(loadedPackage.PkgPath, modulePath), "/")
        if true == isInternalPath(relativePackagePath) || "main" == loadedPackage.Name || nil == loadedPackage.Types {
            continue
        }

        packagePrefix := ""
        if "" != relativePackagePath {
            packagePrefix = "./" + relativePackagePath + "."
        }

        scope := loadedPackage.Types.Scope()
        for _, objectName := range scope.Names() {
            object := scope.Lookup(objectName)
            if false == object.Exported() {
                continue
            }

            if function, isFunction := object.(*types.Func); true == isFunction {
                if true == takesSeamToken(function, modulePath) {
                    doorList = append(doorList, packagePrefix+function.Name())
                }

                continue
            }

            typeName, isTypeName := object.(*types.TypeName)
            if false == isTypeName || true == typeName.IsAlias() {
                continue
            }

            namedType, isNamed := typeName.Type().(*types.Named)
            if false == isNamed {
                continue
            }

            /* the pointer method set holds the promoted methods too, spelled both under the type and under the receiver that declares them */
            methodSet := types.NewMethodSet(types.NewPointer(namedType))
            for selectionIndex := 0; selectionIndex < methodSet.Len(); selectionIndex = selectionIndex + 1 {
                method, isMethod := methodSet.At(selectionIndex).Obj().(*types.Func)
                if false == isMethod || false == method.Exported() || false == takesSeamToken(method, modulePath) {
                    continue
                }

                receiverName := types.TypeString(method.Type().(*types.Signature).Recv().Type(), types.RelativeTo(method.Pkg()))
                if strings.HasPrefix(receiverName, "*") {
                    receiverName = "(" + receiverName + ")"
                }

                doorList = append(doorList, packagePrefix+receiverName+"."+method.Name(), packagePrefix+typeName.Name()+"."+method.Name(), packagePrefix+"(*"+typeName.Name()+")."+method.Name())
            }
        }
    }

    if 0 < len(errorList) {
        return nil, fmt.Errorf("the module does not type-check, so its seam doors cannot be read whole:\n%s", strings.Join(errorList, "\n"))
    }

    sort.Strings(doorList)

    return slices.Compact(doorList), nil
}

/* takesSeamToken answers whether the function's first parameter is a Token of one of the module's internal seam packages. */
func takesSeamToken(function *types.Func, modulePath string) bool {
    signature := function.Type().(*types.Signature)
    if 0 == signature.Params().Len() {
        return false
    }

    namedType, isNamed := types.Unalias(signature.Params().At(0).Type()).(*types.Named)
    if false == isNamed || "Token" != namedType.Obj().Name() || nil == namedType.Obj().Pkg() {
        return false
    }

    packagePath := namedType.Obj().Pkg().Path()
    if modulePath != packagePath && false == strings.HasPrefix(packagePath, modulePath+"/") {
        return false
    }

    relativePackagePath := strings.TrimPrefix(strings.TrimPrefix(packagePath, modulePath), "/")
    segmentList := strings.Split(relativePackagePath, "/")

    return true == isInternalPath(relativePackagePath) && strings.HasSuffix(segmentList[len(segmentList)-1], "seam")
}
