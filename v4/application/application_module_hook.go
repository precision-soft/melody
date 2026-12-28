package application

import (
    "fmt"
    "reflect"

    applicationcontract "github.com/precision-soft/melody/v4/application/contract"
    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
)

var moduleHookContracts = []reflect.Type{
    reflect.TypeFor[applicationcontract.ModuleProvider](),
    reflect.TypeFor[applicationcontract.BootWarningModule](),
    reflect.TypeFor[applicationcontract.CliModule](),
    reflect.TypeFor[applicationcontract.ConfigModule](),
    reflect.TypeFor[applicationcontract.EnvironmentKeyModule](),
    reflect.TypeFor[applicationcontract.EventModule](),
    reflect.TypeFor[applicationcontract.HttpHandlerDecoratorModule](),
    reflect.TypeFor[applicationcontract.HttpMiddlewareModule](),
    reflect.TypeFor[applicationcontract.HttpModule](),
    reflect.TypeFor[applicationcontract.HttpRouteBootWarningModule](),
    reflect.TypeFor[applicationcontract.ParameterModule](),
    reflect.TypeFor[applicationcontract.ScopedServiceModule](),
    reflect.TypeFor[applicationcontract.ServiceModule](),
    reflect.TypeFor[SecurityModule](),
}

var moduleContract = reflect.TypeFor[applicationcontract.Module]()

/* refuseMismatchedModuleHook refuses a module that has a hook's method in another signature or out of the boot's reach: the type assertion that finds the hooks would pass over it, and what the method registers would be missing without a word */
func refuseMismatchedModuleHook(moduleInstance applicationcontract.Module, moduleName string) {
    moduleType := reflect.TypeOf(moduleInstance)

    methodSetType := moduleType
    if reflect.Pointer != moduleType.Kind() {
        methodSetType = reflect.PointerTo(moduleType)
    }

    for _, hookContract := range moduleHookContracts {
        for index := range hookContract.NumMethod() {
            hook := hookContract.Method(index)
            if _, isIdentity := moduleContract.MethodByName(hook.Name); true == isIdentity {
                continue
            }

            declared, isDeclared := methodSetType.MethodByName(hook.Name)
            if false == isDeclared {
                continue
            }

            reason := ""
            if false == hasSignature(declared.Type, hook.Type) {
                reason = "its signature is not " + hook.Type.String()
            } else if _, isCallable := moduleType.MethodByName(hook.Name); false == isCallable {
                reason = "it is declared on the pointer and the module is registered by value"
            } else {
                continue
            }

            exception.Panic(
                exception.NewError(
                    fmt.Sprintf("the module %q has a method %s the boot would not call: %s", moduleName, hook.Name, reason),
                    exceptioncontract.Context{
                        "moduleName": moduleName,
                        "moduleType": moduleType.String(),
                        "method":     hook.Name,
                        "contract":   hookContract.String(),
                    },
                    nil,
                ),
            )
        }
    }
}

/* hasSignature compares a method read from a type, whose first parameter is its receiver, with one read from an interface, which has none */
func hasSignature(declaredType reflect.Type, hookType reflect.Type) bool {
    if declaredType.NumIn()-1 != hookType.NumIn() || declaredType.NumOut() != hookType.NumOut() || declaredType.IsVariadic() != hookType.IsVariadic() {
        return false
    }

    for index := range hookType.NumIn() {
        if declaredType.In(index+1) != hookType.In(index) {
            return false
        }
    }

    for index := range hookType.NumOut() {
        if declaredType.Out(index) != hookType.Out(index) {
            return false
        }
    }

    return true
}
