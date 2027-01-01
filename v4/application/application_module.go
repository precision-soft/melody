package application

import (
    "fmt"
    "strings"

    applicationcontract "github.com/precision-soft/melody/v4/application/contract"
    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
    "github.com/precision-soft/melody/v4/internal"
    securityconfig "github.com/precision-soft/melody/v4/security/config"
)

const maxModuleProviderDepth = 100

func (instance *Application) RegisterModule(moduleInstance applicationcontract.Module) {
    instance.registerModuleAtDepth(moduleInstance, 0)
}

func (instance *Application) registerModuleAtDepth(moduleInstance applicationcontract.Module, depth int) {
    if true == instance.registrationClosed() {
        exception.Panic(exception.NewError("may not register modules after boot", nil, nil))
    }

    instance.refuseModuleRegistrationDuringBoot()

    /* read through the interface: a typed nil passes a plain comparison and would fail later inside the module's own hook */
    if true == exception.IsNil(moduleInstance) {
        exception.Panic(
            exception.NewError("module instance may not be nil", nil, nil),
        )
    }

    if depth > maxModuleProviderDepth {
        exception.Panic(
            exception.NewError("module provider expansion exceeded maximum depth, possible provider cycle", nil, nil),
        )
    }

    moduleName := moduleInstance.Name()
    if "" == moduleName {
        exception.Panic(
            exception.NewError("module name may not be empty; a module's name is its identity in the application", nil, nil),
        )
    }

    if strings.TrimSpace(moduleName) != moduleName {
        exception.Panic(
            exception.NewError(
                fmt.Sprintf("module name may not begin or end with whitespace; %T answers %q", moduleInstance, moduleName),
                exceptioncontract.Context{"moduleType": fmt.Sprintf("%T", moduleInstance), "moduleName": moduleName},
                nil,
            ),
        )
    }

    if true == strings.EqualFold(internal.EnvironmentKeyOwnerFramework, moduleName) || true == strings.EqualFold(internal.EnvironmentKeyOwnerApplication, moduleName) {
        exception.Panic(
            exception.NewError(
                "module name may not be an owner name the framework reserves",
                exceptioncontract.Context{"moduleType": fmt.Sprintf("%T", moduleInstance), "moduleName": moduleName},
                nil,
            ),
        )
    }

    refuseMismatchedModuleHook(moduleInstance, moduleName)

    /* a module's identity is its name folded to lower case: a second registration under a name already registered in any case, the same instance reached again included, is a duplicate recorded for the aggregated boot report naming both spellings, and neither it nor the modules it provides boots */
    if nil == instance.registeredModuleNames {
        instance.registeredModuleNames = make(map[string]string)
    }

    moduleIdentity := strings.ToLower(moduleName)
    if registeredName, exists := instance.registeredModuleNames[moduleIdentity]; true == exists {
        instance.recordModuleCollision(moduleName, registeredName)

        return
    }

    instance.registeredModuleNames[moduleIdentity] = moduleName

    instance.appendModule(moduleInstance, depth)
}

func (instance *Application) appendModule(moduleInstance applicationcontract.Module, depth int) {
    instance.modules = append(instance.modules, moduleInstance)

    if moduleProvider, isModuleProvider := moduleInstance.(applicationcontract.ModuleProvider); true == isModuleProvider {
        for _, providedModule := range moduleProvider.Modules() {
            instance.registerModuleAtDepth(providedModule, depth+1)
        }
    }
}

func (instance *Application) RegisterModuleProvider(provider applicationcontract.ModuleProvider) {
    if true == instance.registrationClosed() {
        exception.Panic(exception.NewError("may not register modules after boot", nil, nil))
    }

    instance.refuseModuleRegistrationDuringBoot()

    /* read through the interface: a typed nil reaches the type assertion on the next line */
    if true == exception.IsNil(provider) {
        exception.Panic(
            exception.NewError("module provider may not be nil", nil, nil),
        )
    }

    /* a provider that is itself a module is delegated whole, so its own hooks boot exactly as through RegisterModule */
    if moduleInstance, isModule := provider.(applicationcontract.Module); true == isModule {
        instance.registerModuleAtDepth(moduleInstance, 0)

        return
    }

    for _, providedModule := range provider.Modules() {
        instance.registerModuleAtDepth(providedModule, 1)
    }
}

/* refuseModuleRegistrationDuringBoot closes both module doors for the boot window: the phase loops iterate a snapshot of the module list, so a module registered from a boot hook would receive only the hooks of the phases still ahead. */
func (instance *Application) refuseModuleRegistrationDuringBoot() {
    if false == instance.booting {
        return
    }

    exception.Panic(
        exception.NewError(
            "may not register a module from inside a module boot hook; a module that carries other modules implements ModuleProvider",
            nil,
            nil,
        ),
    )
}

func (instance *Application) bootModulesPreConfigurationResolve() {
    for _, moduleInstance := range instance.modules {
        if configModule, isConfigModule := moduleInstance.(applicationcontract.ConfigModule); true == isConfigModule {
            configModule.RegisterConfigurations(instance)
        }
    }

    for _, moduleInstance := range instance.modules {
        if parameterModule, isParameterModule := moduleInstance.(applicationcontract.ParameterModule); true == isParameterModule {
            parameterModule.RegisterParameters(instance)
        }
    }
}

func (instance *Application) bootModulesPostConfigurationResolve() {
    instance.bootHookPhase = "RegisterServices"
    for _, moduleInstance := range instance.modules {
        if serviceModule, isServiceModule := moduleInstance.(applicationcontract.ServiceModule); true == isServiceModule {
            serviceModule.RegisterServices(instance)
        }
    }

    /* the scoped registrations come after the process-lifetime ones and before the framework's own, so a module scoping a name the framework registers later lands in the aggregated boot report */
    instance.bootHookPhase = "RegisterScopedServices"
    for _, moduleInstance := range instance.modules {
        if scopedServiceModule, isScopedServiceModule := moduleInstance.(applicationcontract.ScopedServiceModule); true == isScopedServiceModule {
            scopedServiceModule.RegisterScopedServices(instance)
        }
    }

    securityBuilder := securityconfig.NewBuilder()
    instance.bootHookPhase = "RegisterSecurity"
    for _, moduleInstance := range instance.modules {
        if securityModule, isSecurityModule := moduleInstance.(SecurityModule); true == isSecurityModule {
            securityModule.RegisterSecurity(securityBuilder)
        }
    }
    compiledConfiguration := securityBuilder.MustBuild()
    if nil != compiledConfiguration {
        instance.securityConfiguration = compiledConfiguration
    }
    instance.bootWarnings = append(instance.bootWarnings, securityBuilder.BootWarnings()...)

    instance.declareFirewallDoorRoutes()

    /* one loop per hook: each hook runs across every module before the next begins, the granularity the contracts document, so a module may rely on every sibling's listeners before any middleware registers */
    instance.bootHookPhase = "RegisterEventSubscribers"
    for _, moduleInstance := range instance.modules {
        if eventsModule, isEventsModule := moduleInstance.(applicationcontract.EventModule); true == isEventsModule {
            eventsModule.RegisterEventSubscribers(instance.kernel)
        }
    }

    instance.bootHookPhase = "RegisterHttpMiddlewares"
    for _, moduleInstance := range instance.modules {
        if httpMiddlewareModule, isHttpMiddlewareModule := moduleInstance.(applicationcontract.HttpMiddlewareModule); true == isHttpMiddlewareModule {
            middlewareRegistrar := instance.httpMiddlewares.forModule(moduleInstance.Name())
            httpMiddlewareModule.RegisterHttpMiddlewares(instance.kernel, middlewareRegistrar)
            middlewareRegistrar.sealed = true
        }
    }

    instance.collectModuleHttpHandlerDecorators()

    instance.bootHookPhase = "RegisterHttpRoutes"
    for _, moduleInstance := range instance.modules {
        if httpModule, isHttpModule := moduleInstance.(applicationcontract.HttpModule); true == isHttpModule {
            httpModule.RegisterHttpRoutes(instance.kernel)
        }
    }

    instance.bootHookPhase = "RegisterHttpRouteBootWarnings"
    instance.bootModuleHttpRouteBootWarnings()

    instance.bootHookPhase = "RegisterCliCommands"
    for _, moduleInstance := range instance.modules {
        if cliModule, isCliModule := moduleInstance.(applicationcontract.CliModule); true == isCliModule {
            registrar := &moduleCliCommandRegistrar{application: instance, moduleName: moduleInstance.Name()}
            cliModule.RegisterCliCommands(instance.kernel, registrar)
            registrar.sealed = true
        }
    }
}

func (instance *Application) collectModuleHttpHandlerDecorators() {
    instance.bootHookPhase = "RegisterHttpHandlerDecorators"
    for _, moduleInstance := range instance.modules {
        if decoratorModule, isDecoratorModule := moduleInstance.(applicationcontract.HttpHandlerDecoratorModule); true == isDecoratorModule {
            registrar := &moduleHttpHandlerDecoratorRegistrar{application: instance, moduleName: moduleInstance.Name()}
            decoratorModule.RegisterHttpHandlerDecorators(instance.kernel, registrar)
            registrar.sealed = true
        }
    }
}

type moduleCliCommandRegistrar struct {
    application *Application
    moduleName  string
    added       int
    sealed      bool
}

/* AddCliCommand refuses a registrar a module kept past RegisterCliCommands: a command added then is never registered */
func (instance *moduleCliCommandRegistrar) AddCliCommand(registration applicationcontract.CliCommandRegistration) {
    if true == instance.sealed {
        exception.Panic(exception.NewError(
            "a module used its cli command registrar after RegisterCliCommands returned",
            exceptioncontract.Context{"module": instance.moduleName, "door": "AddCliCommand"},
            nil,
        ))
    }

    index := instance.added
    instance.added = instance.added + 1

    if true == exception.IsNil(registration.Command) {
        exception.Panic(exception.NewError(
            "a module registered a nil cli command",
            exceptioncontract.Context{"module": instance.moduleName, "index": index, "field": "CliCommandRegistration.Command"},
            nil,
        ))
    }

    instance.application.RegisterCliCommand(registration.Command)
}

type moduleHttpHandlerDecoratorRegistrar struct {
    application *Application
    moduleName  string
    added       int
    sealed      bool
}

/* AddHttpHandlerDecorator refuses a registrar a module kept past RegisterHttpHandlerDecorators: a decorator added then is never installed */
func (instance *moduleHttpHandlerDecoratorRegistrar) AddHttpHandlerDecorator(registration applicationcontract.HttpHandlerDecoratorRegistration) {
    if true == instance.sealed {
        exception.Panic(exception.NewError(
            "a module used its http handler decorator registrar after RegisterHttpHandlerDecorators returned",
            exceptioncontract.Context{"module": instance.moduleName, "door": "AddHttpHandlerDecorator"},
            nil,
        ))
    }

    index := instance.added
    instance.added = instance.added + 1

    if nil == registration.Decorator {
        exception.Panic(exception.NewError(
            "a module registered a nil http handler decorator",
            exceptioncontract.Context{"module": instance.moduleName, "index": index, "field": "HttpHandlerDecoratorRegistration.Decorator"},
            nil,
        ))
    }

    instance.application.httpHandlerDecorators = append(instance.application.httpHandlerDecorators, registration.Decorator)
}

var _ applicationcontract.CliCommandRegistrar = (*moduleCliCommandRegistrar)(nil)
var _ applicationcontract.HttpHandlerDecoratorRegistrar = (*moduleHttpHandlerDecoratorRegistrar)(nil)
