package application

import (
    "context"
    nethttp "net/http"
    "os"
    "os/exec"
    "strings"
    "testing"

    applicationcontract "github.com/precision-soft/melody/v4/application/contract"
    "github.com/precision-soft/melody/v4/container"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/exception"
    httpcontract "github.com/precision-soft/melody/v4/http/contract"
    "github.com/precision-soft/melody/v4/http/static"
    "github.com/precision-soft/melody/v4/internal"
    "github.com/precision-soft/melody/v4/internal/testhelper"
    kernelcontract "github.com/precision-soft/melody/v4/kernel/contract"
    "github.com/precision-soft/melody/v4/security"
    securityconfig "github.com/precision-soft/melody/v4/security/config"
    securitycontract "github.com/precision-soft/melody/v4/security/contract"
)

type payloadCarryingModule struct {
    fakeModule
    payload any
}

type fakeModuleProvider struct {
    fakeModule
    children []applicationcontract.Module
}

func (instance fakeModuleProvider) Modules() []applicationcontract.Module {
    return instance.children
}

type selfReferencingModuleProvider struct {
    fakeModule
}

func (instance selfReferencingModuleProvider) Modules() []applicationcontract.Module {
    return []applicationcontract.Module{instance}
}

type bareModuleProvider struct {
    children []applicationcontract.Module
}

func (instance bareModuleProvider) Modules() []applicationcontract.Module {
    return instance.children
}

type mintingModuleProvider struct {
    fakeModule
}

func (instance mintingModuleProvider) Modules() []applicationcontract.Module {
    return []applicationcontract.Module{mintingModuleProvider{fakeModule{name: instance.name + "+"}}}
}

type uncomparableModule struct {
    fakeModule
    tags []string
}

func assertModuleNames(t *testing.T, modules []applicationcontract.Module, expected []string) {
    t.Helper()

    if len(expected) != len(modules) {
        t.Fatalf("expected %d modules, got %d", len(expected), len(modules))
    }

    for index := range expected {
        if expected[index] != modules[index].Name() {
            t.Fatalf("expected module %d to be %q, got %q", index, expected[index], modules[index].Name())
        }
    }
}

func assertModuleCollisions(t *testing.T, instance *Application, expected []string) {
    t.Helper()

    if len(expected) != len(instance.bootCollisions) {
        t.Fatalf("expected %d recorded collisions, got %d: %+v", len(expected), len(instance.bootCollisions), instance.bootCollisions)
    }

    for index := range expected {
        collision := instance.bootCollisions[index]
        if bootCollisionKindModule != collision.kind || expected[index] != collision.name {
            t.Fatalf("expected collision %d to be module %q, got %+v", index, expected[index], collision)
        }

        if false == strings.Contains(collision.origin, "application_module_test.go") {
            t.Fatalf("expected collision %d to name the caller's file, got %q", index, collision.origin)
        }
    }
}

func TestRegisterModule_ExpandsModuleProvider(t *testing.T) {
    instance := &Application{}

    provider := fakeModuleProvider{
        fakeModule: fakeModule{name: "provider"},
        children:   []applicationcontract.Module{fakeModule{name: "child-a"}, fakeModule{name: "child-b"}},
    }

    instance.RegisterModule(provider)

    assertModuleNames(t, instance.modules, []string{"provider", "child-a", "child-b"})
}

func TestRegisterModule_PlainModuleIsNotExpanded(t *testing.T) {
    instance := &Application{}

    instance.RegisterModule(fakeModule{name: "plain"})

    assertModuleNames(t, instance.modules, []string{"plain"})
}

func TestRegisterModule_ExpandsNestedProviders(t *testing.T) {
    instance := &Application{}

    inner := fakeModuleProvider{
        fakeModule: fakeModule{name: "inner"},
        children:   []applicationcontract.Module{fakeModule{name: "leaf"}},
    }
    outer := fakeModuleProvider{
        fakeModule: fakeModule{name: "outer"},
        children:   []applicationcontract.Module{inner},
    }

    instance.RegisterModule(outer)

    assertModuleNames(t, instance.modules, []string{"outer", "inner", "leaf"})
}

func TestRegisterModule_ASelfReferencingProviderIsRecordedAsADuplicate(t *testing.T) {
    instance := &Application{}

    instance.RegisterModule(selfReferencingModuleProvider{fakeModule: fakeModule{name: "cyclic"}})

    assertModuleNames(t, instance.modules, []string{"cyclic"})
    assertModuleCollisions(t, instance, []string{"cyclic"})
}

func TestRegisterModule_PanicsOnProviderCycleOfDistinctInstances(t *testing.T) {
    instance := &Application{}

    testhelper.AssertPanicsWithError(t, func() {
        instance.RegisterModule(mintingModuleProvider{fakeModule{name: "minting"}})
    }, "module provider expansion exceeded maximum depth")
}

func TestRegisterModuleProvider_RegistersChildrenWithoutProvider(t *testing.T) {
    instance := &Application{}

    provider := bareModuleProvider{
        children: []applicationcontract.Module{fakeModule{name: "child-a"}, fakeModule{name: "child-b"}},
    }

    instance.RegisterModuleProvider(provider)

    assertModuleNames(t, instance.modules, []string{"child-a", "child-b"})
}

func TestRegisterModuleProvider_AProviderThatIsAModuleBootsAsThatModule(t *testing.T) {
    instance := &Application{}

    provider := fakeModuleProvider{
        fakeModule: fakeModule{name: "provider"},
        children:   []applicationcontract.Module{fakeModule{name: "child-a"}, fakeModule{name: "child-b"}},
    }

    instance.RegisterModuleProvider(provider)

    assertModuleNames(t, instance.modules, []string{"provider", "child-a", "child-b"})
}

func TestRegisterModule_TheSameInstanceThroughTwoProvidersIsRecordedAsADuplicate(t *testing.T) {
    instance := &Application{}

    sharedInstance := &hookRecordingModule{fakeModule: fakeModule{name: "shared"}}

    instance.RegisterModuleProvider(bareModuleProvider{children: []applicationcontract.Module{sharedInstance}})
    instance.RegisterModuleProvider(bareModuleProvider{children: []applicationcontract.Module{sharedInstance}})

    assertModuleNames(t, instance.modules, []string{"shared"})
    assertModuleCollisions(t, instance, []string{"shared"})
}

func TestRegisterModule_TwoDistinctInstancesSharingANameAreRecordedAsADuplicate(t *testing.T) {
    instance := &Application{}

    instance.RegisterModule(&hookRecordingModule{fakeModule: fakeModule{name: "twin"}})
    instance.RegisterModule(&hookRecordingModule{fakeModule: fakeModule{name: "twin"}})

    assertModuleNames(t, instance.modules, []string{"twin"})
    assertModuleCollisions(t, instance, []string{"twin"})
}

func TestRegisterModule_AnUncomparableModuleRegisteredTwiceIsRecordedAsADuplicate(t *testing.T) {
    instance := &Application{}

    moduleValue := uncomparableModule{fakeModule: fakeModule{name: "uncomparable"}, tags: []string{"tag"}}

    instance.RegisterModule(moduleValue)
    instance.RegisterModule(moduleValue)

    assertModuleNames(t, instance.modules, []string{"uncomparable"})
    assertModuleCollisions(t, instance, []string{"uncomparable"})
}

func TestRegisterModule_ADuplicateProviderDoesNotExpandItsChildren(t *testing.T) {
    instance := &Application{}

    instance.RegisterModule(fakeModuleProvider{
        fakeModule: fakeModule{name: "provider"},
        children:   []applicationcontract.Module{fakeModule{name: "child-a"}},
    })
    instance.RegisterModule(fakeModuleProvider{
        fakeModule: fakeModule{name: "provider"},
        children:   []applicationcontract.Module{fakeModule{name: "child-a"}, fakeModule{name: "child-b"}},
    })

    assertModuleNames(t, instance.modules, []string{"provider", "child-a"})
    assertModuleCollisions(t, instance, []string{"provider"})
}

func TestRegisterModule_ADuplicateRunsNoHook(t *testing.T) {
    instance := newCollisionTestApplication(t)

    first := &hookRecordingModule{fakeModule: fakeModule{name: "twin"}}
    second := &hookRecordingModule{fakeModule: fakeModule{name: "twin"}}

    instance.RegisterModule(first)
    instance.RegisterModule(second)

    instance.bootModulesPreConfigurationResolve()
    instance.bootModulesPostConfigurationResolve()

    if false == first.servicesRegistered || false == first.parametersRegistered {
        t.Fatalf("expected the first registration to boot")
    }

    if true == second.configurationsRegistered || true == second.parametersRegistered || true == second.servicesRegistered {
        t.Fatalf("expected the duplicate to run no hook")
    }

    assertModuleCollisions(t, instance, []string{"twin"})
}

func TestRegisterModule_RefusesAnEmptyName(t *testing.T) {
    testhelper.AssertPanicsWithError(t, func() {
        (&Application{}).RegisterModule(fakeModule{name: ""})
    }, "module name may not be empty")

    testhelper.AssertPanicsWithError(t, func() {
        (&Application{}).RegisterModuleProvider(bareModuleProvider{children: []applicationcontract.Module{fakeModule{name: ""}}})
    }, "module name may not be empty")
}

func TestRegisterModule_RefusesAReservedOwnerName(t *testing.T) {
    for _, reservedName := range []string{"the framework", "the application", "The Application"} {
        testhelper.AssertPanicsWithError(t, func() {
            (&Application{}).RegisterModule(fakeModule{name: reservedName})
        }, "module name may not be an owner name the framework reserves")

        testhelper.AssertPanicsWithError(t, func() {
            (&Application{}).RegisterModuleProvider(bareModuleProvider{children: []applicationcontract.Module{fakeModule{name: reservedName}}})
        }, "module name may not be an owner name the framework reserves")
    }
}

func TestRegisterModule_RefusesANamePaddedWithWhitespace(t *testing.T) {
    for _, paddedName := range []string{" twin", "twin ", "twin\t", "   "} {
        testhelper.AssertPanicsWithError(t, func() {
            (&Application{}).RegisterModule(fakeModule{name: paddedName})
        }, "module name may not begin or end with whitespace")

        testhelper.AssertPanicsWithError(t, func() {
            (&Application{}).RegisterModuleProvider(bareModuleProvider{children: []applicationcontract.Module{fakeModule{name: paddedName}}})
        }, "module name may not begin or end with whitespace")
    }
}

func TestRegisterModule_TwoNamesDifferingOnlyByCaseAreOneCollisionNamingBoth(t *testing.T) {
    instance := newCollisionTestApplication(t)

    first := &hookRecordingModule{fakeModule: fakeModule{name: "twin"}}
    second := &hookRecordingModule{fakeModule: fakeModule{name: "Twin"}}

    instance.RegisterModule(first)
    instance.RegisterModule(second)
    instance.RegisterModule(fakeModuleProvider{
        fakeModule: fakeModule{name: "TWIN"},
        children:   []applicationcontract.Module{fakeModule{name: "child-a"}},
    })

    assertModuleNames(t, instance.modules, []string{"twin"})

    if 2 != len(instance.bootCollisions) {
        t.Fatalf("expected 2 recorded collisions, got %+v", instance.bootCollisions)
    }

    for index, expectedSpelling := range []string{"Twin", "TWIN"} {
        collision := instance.bootCollisions[index]
        if bootCollisionKindModule != collision.kind || expectedSpelling != collision.name || "twin" != collision.registeredAs {
            t.Fatalf("expected collision %d to be module %q registered as \"twin\", got %+v", index, expectedSpelling, collision)
        }

        description := collision.describe()
        if false == strings.Contains(description, `"`+expectedSpelling+`"`) || false == strings.Contains(description, `already registered as "twin"`) {
            t.Fatalf("expected the report line to name both spellings, got %q", description)
        }
    }

    instance.bootModulesPreConfigurationResolve()
    instance.bootModulesPostConfigurationResolve()

    if false == first.servicesRegistered {
        t.Fatalf("expected the first registration to boot")
    }

    if true == second.configurationsRegistered || true == second.parametersRegistered || true == second.servicesRegistered {
        t.Fatalf("expected the case-different duplicate to run no hook")
    }
}

func TestModuleDoors_RefuseRegistrationDuringTheBootWindow(t *testing.T) {
    testhelper.AssertPanicsWithError(t, func() {
        (&Application{booting: true}).RegisterModule(fakeModule{name: "late"})
    }, "may not register a module from inside a module boot hook")

    testhelper.AssertPanicsWithError(t, func() {
        (&Application{booting: true}).RegisterModuleProvider(bareModuleProvider{})
    }, "may not register a module from inside a module boot hook")
}

func TestBoot_RefusesACallFromInsideTheBootWindow(t *testing.T) {
    testhelper.AssertPanicsWithError(t, func() {
        (&Application{booting: true}).Boot()
    }, "may not call Boot from inside a module boot hook")
}

func TestRegisterModule_RefusesAfterBootAndRefusesANilModule(t *testing.T) {
    bootedApplication := &Application{booted: true}

    testhelper.AssertPanicsWithError(t, func() {
        bootedApplication.RegisterModule(fakeModule{name: "late"})
    }, "may not register modules after boot")

    testhelper.AssertPanicsWithError(t, func() {
        (&Application{}).RegisterModule(nil)
    }, "module instance may not be nil")
}

func TestRegisterModuleProvider_RefusesAfterBootAndRefusesANilProvider(t *testing.T) {
    bootedApplication := &Application{booted: true}

    testhelper.AssertPanicsWithError(t, func() {
        bootedApplication.RegisterModuleProvider(fakeModuleProvider{fakeModule: fakeModule{name: "late"}})
    }, "may not register modules after boot")

    testhelper.AssertPanicsWithError(t, func() {
        (&Application{}).RegisterModuleProvider(nil)
    }, "module provider may not be nil")
}

type hookRecordingModule struct {
    fakeModule
    configurationsRegistered  bool
    parametersRegistered      bool
    servicesRegistered        bool
    eventSubscribersOnKernel  bool
    httpMiddlewaresRegistered bool
    httpRoutesRegistered      bool
    cliCommandsRegistered     bool
    securityRegistered        bool
}

func (instance *hookRecordingModule) RegisterConfigurations(registrar applicationcontract.ConfigRegistrar) {
    instance.configurationsRegistered = true
}

func (instance *hookRecordingModule) RegisterParameters(registrar applicationcontract.ParameterRegistrar) {
    instance.parametersRegistered = true

    registrar.RegisterParameter("module.parameter", "value")
}

func (instance *hookRecordingModule) RegisterServices(
    registrar applicationcontract.ServiceRegistrar,
) {
    instance.servicesRegistered = true
}

func (instance *hookRecordingModule) RegisterEventSubscribers(kernelInstance kernelcontract.Kernel) {
    instance.eventSubscribersOnKernel = true
}

func (instance *hookRecordingModule) RegisterHttpMiddlewares(
    kernelInstance kernelcontract.Kernel,
    registrar applicationcontract.HttpMiddlewareRegistrar,
) {
    instance.httpMiddlewaresRegistered = true
}

func (instance *hookRecordingModule) RegisterHttpRoutes(kernelInstance kernelcontract.Kernel) {
    instance.httpRoutesRegistered = true
}

func (instance *hookRecordingModule) RegisterCliCommands(kernelInstance kernelcontract.Kernel, registrar applicationcontract.CliCommandRegistrar) {
    instance.cliCommandsRegistered = true

    registrar.AddCliCommand(applicationcontract.CliCommandRegistration{Command: &namedTestCommand{name: "module:work"}})
}

func (instance *hookRecordingModule) RegisterSecurity(builder *securityconfig.Builder) {
    instance.securityRegistered = true
}

func TestBootModulesPreConfigurationResolve_RunsTheConfigurationAndParameterHooks(t *testing.T) {
    applicationInstance := newCollisionTestApplication(t)

    moduleInstance := &hookRecordingModule{fakeModule: fakeModule{name: "recording"}}
    applicationInstance.RegisterModule(moduleInstance)

    applicationInstance.bootModulesPreConfigurationResolve()

    if false == moduleInstance.configurationsRegistered {
        t.Fatalf("expected the configuration hook to run before the resolve")
    }

    if false == moduleInstance.parametersRegistered {
        t.Fatalf("expected the parameter hook to run before the resolve")
    }

    if nil == applicationInstance.configuration.Get("module.parameter") {
        t.Fatalf("expected the parameter the module registered to reach the configuration")
    }

    if true == moduleInstance.servicesRegistered || true == moduleInstance.httpRoutesRegistered {
        t.Fatalf("expected the post-resolve hooks to stay untouched by the pre-resolve phase")
    }
}

func TestBootModulesPostConfigurationResolve_RunsEveryLaterHook(t *testing.T) {
    applicationInstance := newCollisionTestApplication(t)
    applicationInstance.httpMiddlewares = newHttpMiddlewareRegistry(static.Config{})

    moduleInstance := &hookRecordingModule{fakeModule: fakeModule{name: "recording"}}
    applicationInstance.RegisterModule(moduleInstance)

    applicationInstance.bootModulesPostConfigurationResolve()

    if false == moduleInstance.servicesRegistered {
        t.Fatalf("expected the service hook to run")
    }
    if false == moduleInstance.securityRegistered {
        t.Fatalf("expected the security hook to run")
    }
    if false == moduleInstance.eventSubscribersOnKernel {
        t.Fatalf("expected the event subscriber hook to run")
    }
    if false == moduleInstance.httpMiddlewaresRegistered {
        t.Fatalf("expected the http middleware hook to run")
    }
    if false == moduleInstance.httpRoutesRegistered {
        t.Fatalf("expected the http route hook to run")
    }
    if false == moduleInstance.cliCommandsRegistered {
        t.Fatalf("expected the cli command hook to run")
    }

    if 1 != len(applicationInstance.cliCommands) {
        t.Fatalf("expected the command the module returned to be registered, got %d", len(applicationInstance.cliCommands))
    }
}

type orderRecordingModule struct {
    fakeModule
    log *[]string
}

func (instance orderRecordingModule) RegisterEventSubscribers(kernelInstance kernelcontract.Kernel) {
    *instance.log = append(*instance.log, instance.name+":events")
}

func (instance orderRecordingModule) RegisterHttpMiddlewares(
    kernelInstance kernelcontract.Kernel,
    registrar applicationcontract.HttpMiddlewareRegistrar,
) {
    *instance.log = append(*instance.log, instance.name+":middlewares")
}

func (instance orderRecordingModule) RegisterHttpRoutes(kernelInstance kernelcontract.Kernel) {
    *instance.log = append(*instance.log, instance.name+":routes")
}

func (instance orderRecordingModule) RegisterCliCommands(kernelInstance kernelcontract.Kernel, registrar applicationcontract.CliCommandRegistrar) {
    *instance.log = append(*instance.log, instance.name+":cli")
}

func TestBootModulesPostConfigurationResolve_RunsEachHookAcrossEveryModuleBeforeTheNextHook(t *testing.T) {
    applicationInstance := newCollisionTestApplication(t)

    log := make([]string, 0, 8)
    applicationInstance.RegisterModule(orderRecordingModule{fakeModule: fakeModule{name: "a"}, log: &log})
    applicationInstance.RegisterModule(orderRecordingModule{fakeModule: fakeModule{name: "b"}, log: &log})

    applicationInstance.bootModulesPostConfigurationResolve()

    expected := []string{"a:events", "b:events", "a:middlewares", "b:middlewares", "a:routes", "b:routes", "a:cli", "b:cli"}

    if len(expected) != len(log) {
        t.Fatalf("expected %d hook calls, got %d: %v", len(expected), len(log), log)
    }

    for index := range expected {
        if expected[index] != log[index] {
            t.Fatalf("expected hook call %d to be %q, got %q in %v", index, expected[index], log[index], log)
        }
    }
}

type typedNilProbeModule struct{}

func (instance *typedNilProbeModule) Name() string {
    return "typed-nil-probe"
}

func (instance *typedNilProbeModule) Description() string {
    return "typed nil probe"
}

func (instance *typedNilProbeModule) Modules() []applicationcontract.Module {
    return nil
}

func TestApplicationRegisterModule_RefusesATypedNilModule(t *testing.T) {
    applicationInstance := &Application{}

    testhelper.AssertPanicsWithError(
        t,
        func() {
            applicationInstance.RegisterModule((*typedNilProbeModule)(nil))
        },
        "module instance may not be nil",
    )
}

func TestApplicationRegisterModuleProvider_RefusesATypedNilProvider(t *testing.T) {
    applicationInstance := &Application{}

    testhelper.AssertPanicsWithError(
        t,
        func() {
            applicationInstance.RegisterModuleProvider((*typedNilProbeModule)(nil))
        },
        "module provider may not be nil",
    )
}

type scopedServiceFakeModule struct {
    fakeModule
    registered bool
}

func (instance *scopedServiceFakeModule) RegisterScopedServices(registrar applicationcontract.ScopedServiceRegistrar) {
    instance.registered = true

    container.MustRegisterScoped(
        registrar,
        "app.request.probe",
        func(resolver containercontract.Resolver) (*scopedRequestProbe, error) {
            return &scopedRequestProbe{value: "request"}, nil
        },
        container.RegisterOptions{},
    )
}
func TestApplication_RegisterScopedServicesHookRunsForScopedServiceModules(t *testing.T) {
    kernelInstance := newTestKernel()
    applicationInstance := newScopedServiceApplication(kernelInstance)

    moduleInstance := &scopedServiceFakeModule{fakeModule: fakeModule{name: "scoped"}}
    applicationInstance.RegisterModule(moduleInstance)

    applicationInstance.bootModulesPostConfigurationResolve()

    if false == moduleInstance.registered {
        t.Fatalf("expected the scoped registration hook to run")
    }

    scopeInstance := kernelInstance.ServiceContainer().NewScope()

    value, getErr := scopeInstance.Get(t.Context(), "app.request.probe")
    if nil != getErr {
        t.Fatalf("unexpected get error: %v", getErr)
    }

    if "request" != value.(*scopedRequestProbe).value {
        t.Fatalf("unexpected scoped service value: %#v", value)
    }

    if true == kernelInstance.ServiceContainer().Has("app.request.probe") {
        t.Fatalf("expected the container to stay blind to a scoped registration")
    }
}

func TestRegisterModule_AValueModuleCarryingAnUnhashableFieldIsRegisteredInsteadOfPanicking(t *testing.T) {
    instance := &Application{}

    instance.RegisterModule(payloadCarryingModule{
        fakeModule: fakeModule{name: "carrier"},
        payload:    map[string]any{"unhashable": 1},
    })

    assertModuleNames(t, instance.modules, []string{"carrier"})
    assertModuleCollisions(t, instance, []string{})
}

type doorReachUnknownModule struct {
    fakeModule
}

func (instance *doorReachUnknownModule) RegisterSecurity(builder *securityconfig.Builder) {
    anonymous := security.NewResolverTokenSource(func(runtimeInstance containercontract.Runtime, request httpcontract.Request) (securitycontract.Token, error) {
        return security.NewAnonymousToken(), nil
    }, security.ResolverTokenSourceConfig{})

    builder.SetGlobal(securityconfig.GlobalConfig{AccessControl: openAccessControl()})
    builder.AddFirewall("main", unclaimedDoorMatcher{}, anonymous, securityconfig.FirewallConfig{Login: securityconfig.LoginConfig{Path: "/login", Handler: answeringLoginHandler{}, LimiterDisabled: true}})
}

func TestBootModulesPostConfigurationResolve_CollectsTheSecurityBuildersBootWarnings(t *testing.T) {
    applicationInstance := newCollisionTestApplication(t)
    applicationInstance.RegisterModule(&doorReachUnknownModule{fakeModule: fakeModule{name: "doorReach"}})

    applicationInstance.bootModulesPostConfigurationResolve()

    named := 0
    for _, bootWarning := range applicationInstance.bootWarnings {
        if internal.BootWarningNameFirewallDoorReachUnknown == bootWarning.Name && "main" == bootWarning.Context["firewall"] {
            named++
        }
    }

    if 1 != named {
        t.Fatalf("expected the door reach warning collected once, got %v", applicationInstance.bootWarnings)
    }

    quietApplication := newCollisionTestApplication(t)
    quietApplication.RegisterModule(&hookRecordingModule{fakeModule: fakeModule{name: "quiet"}})

    quietApplication.bootModulesPostConfigurationResolve()

    if 0 != len(quietApplication.bootWarnings) {
        t.Fatalf("expected no boot warning for a declaration without a hazard, got %v", quietApplication.bootWarnings)
    }
}

func TestCollectModuleHttpHandlerDecorators_ANilDecoratorIsRefusedNamingTheModuleAndTheIndex(t *testing.T) {
    applicationInstance := &Application{
        modules: []applicationcontract.Module{
            decoratorContributingModule{
                fakeModule: fakeModule{name: "decorator.module"},
                decorators: []applicationcontract.HttpHandlerDecorator{
                    func(next nethttp.Handler) nethttp.Handler { return next },
                    nil,
                },
            },
        },
    }

    defer func() {
        recoveredErr, isError := recover().(error)
        if false == isError {
            t.Fatal("expected a nil handler decorator to be refused at boot")
        }

        logContext := exception.LogContext(recoveredErr, exception.LogContextOptions{})
        if "decorator.module" != logContext["module"] || 1 != logContext["index"] {
            t.Fatalf("expected the refusal to name the module and index 1, got %v: %v", logContext, recoveredErr)
        }
    }()

    applicationInstance.collectModuleHttpHandlerDecorators()
}

type keptRegistrarModule struct {
    fakeModule
    cliRegistrar       applicationcontract.CliCommandRegistrar
    decoratorRegistrar applicationcontract.HttpHandlerDecoratorRegistrar
}

func (instance *keptRegistrarModule) RegisterCliCommands(kernelInstance kernelcontract.Kernel, registrar applicationcontract.CliCommandRegistrar) {
    instance.cliRegistrar = registrar
}

func (instance *keptRegistrarModule) RegisterHttpHandlerDecorators(kernelInstance kernelcontract.Kernel, registrar applicationcontract.HttpHandlerDecoratorRegistrar) {
    instance.decoratorRegistrar = registrar
}

func TestModuleRegistrars_RefuseAnAdditionAfterTheirHookReturned(t *testing.T) {
    keptModule := &keptRegistrarModule{fakeModule: fakeModule{name: "kept.module"}}
    applicationInstance := newEnvironmentKeyBootApplication(t, nil)
    applicationInstance.modules = []applicationcontract.Module{keptModule}
    applicationInstance.bootModulesPostConfigurationResolve()
    decoratorsBefore := len(applicationInstance.httpHandlerDecorators)
    commandsBefore := len(applicationInstance.cliCommands)

    for door, add := range map[string]func(){
        "AddCliCommand": func() {
            keptModule.cliRegistrar.AddCliCommand(applicationcontract.CliCommandRegistration{Command: &namedTestCommand{name: "late:command"}})
        },
        "AddHttpHandlerDecorator": func() {
            keptModule.decoratorRegistrar.AddHttpHandlerDecorator(applicationcontract.HttpHandlerDecoratorRegistration{Decorator: func(next nethttp.Handler) nethttp.Handler { return next }})
        },
    } {
        recovered := func() (recovered any) {
            defer func() {
                recovered = recover()
            }()

            add()

            return nil
        }()

        recoveredErr, isError := recovered.(error)
        if false == isError || "kept.module" != exception.LogContext(recoveredErr, exception.LogContextOptions{})["module"] || door != exception.LogContext(recoveredErr, exception.LogContextOptions{})["door"] {
            t.Fatalf("%s: expected a late addition refused naming the module and the door, got %v", door, recovered)
        }
    }

    if decoratorsBefore != len(applicationInstance.httpHandlerDecorators) || commandsBefore != len(applicationInstance.cliCommands) {
        t.Fatalf("expected nothing installed by a late addition, got %d decorators and %d commands", len(applicationInstance.httpHandlerDecorators), len(applicationInstance.cliCommands))
    }
}

func TestRefuseDuplicateModules_RaisesTheReportNamingTheModuleAndItsCaller(t *testing.T) {
    instance := newCollisionTestApplication(t)

    instance.RegisterModule(fakeModule{name: "twin"})
    instance.RegisterModule(fakeModule{name: "twin"})

    recovered := func() (recovered any) {
        defer func() {
            recovered = recover()
        }()

        instance.refuseDuplicateModules()

        return nil
    }()

    report, isError := recovered.(error)
    if false == isError {
        t.Fatalf("expected the report to panic with an error, got %v", recovered)
    }

    collisions, _ := exception.LogContext(report, exception.LogContextOptions{})["collisions"].([]string)
    if 1 != len(collisions) || false == strings.HasPrefix(collisions[0], `module "twin" registered at `) || false == strings.Contains(collisions[0], "application_module_test.go") {
        t.Fatalf("expected one module line naming the caller, got %v", collisions)
    }

    if true == strings.Contains(collisions[0], "already registered as") {
        t.Fatalf("expected a duplicate of one spelling to name it once, got %v", collisions)
    }
}

func TestRefuseDuplicateModules_RaisesTheReportNamingBothSpellings(t *testing.T) {
    instance := newCollisionTestApplication(t)

    instance.RegisterModule(fakeModule{name: "twin"})
    instance.RegisterModule(fakeModule{name: "Twin"})

    recovered := func() (recovered any) {
        defer func() {
            recovered = recover()
        }()

        instance.refuseDuplicateModules()

        return nil
    }()

    report, isError := recovered.(error)
    if false == isError {
        t.Fatalf("expected the report to panic with an error, got %v", recovered)
    }

    collisions, _ := exception.LogContext(report, exception.LogContextOptions{})["collisions"].([]string)
    if 1 != len(collisions) || false == strings.HasPrefix(collisions[0], `module "Twin" registered at `) || false == strings.HasSuffix(collisions[0], `, already registered as "twin"`) {
        t.Fatalf("expected one module line naming both spellings, got %v", collisions)
    }
}

func TestRefuseDuplicateModules_LeavesOtherCollisionsToTheAggregatedReport(t *testing.T) {
    instance := newCollisionTestApplication(t)

    instance.RegisterService("service.test.value", stringProvider("first"), container.RegisterOptions{})
    instance.RegisterService("service.test.value", stringProvider("second"), container.RegisterOptions{})

    instance.refuseDuplicateModules()

    if 1 != len(instance.bootCollisions) || "service.test.value" != instance.bootCollisions[0].name {
        t.Fatalf("expected the service collision still queued for the aggregated report, got %+v", instance.bootCollisions)
    }
}

const duplicateModuleBootChildVariable = "MELODY_TEST_DUPLICATE_MODULE_BOOT_CHILD"

type panickingParameterModule struct {
    fakeModule
}

func (instance *panickingParameterModule) RegisterParameters(registrar applicationcontract.ParameterRegistrar) {
    exception.Panic(exception.NewError("the first boot phase failed over a missing wiring", nil, nil))
}

/* Boot reports a refusal and exits the process, so the boot runs in a child of the test binary */
func TestBoot_RefusesADuplicateModuleBeforeAnyPhaseRuns(t *testing.T) {
    if "1" == os.Getenv(duplicateModuleBootChildVariable) {
        application := NewApplication(context.Background(), ApplicationConfig{EnvironmentFiles: testhelper.NewEmbeddedEnvironmentFs(), PublicFiles: testhelper.NewEmbeddedStaticFs()})
        application.RegisterModule(fakeModule{name: "twin"})
        application.RegisterModule(fakeModule{name: "twin"})
        application.RegisterModule(&panickingParameterModule{fakeModule: fakeModule{name: "failing"}})
        application.Boot()

        return
    }

    command := exec.Command(os.Args[0], "-test.run=^TestBoot_RefusesADuplicateModuleBeforeAnyPhaseRuns$")
    command.Env = append(os.Environ(), duplicateModuleBootChildVariable+"=1")

    output, runErr := command.CombinedOutput()

    if nil == runErr || false == strings.Contains(string(output), "duplicate registrations detected at boot") || true == strings.Contains(string(output), "the first boot phase failed") {
        t.Fatalf("expected the boot refused in the collision report before the failing phase, got %v: %s", runErr, output[max(0, len(output)-400):])
    }
}

type nilCliCommandModule struct {
    fakeModule
}

func (instance *nilCliCommandModule) RegisterCliCommands(kernelInstance kernelcontract.Kernel, registrar applicationcontract.CliCommandRegistrar) {
    registrar.AddCliCommand(applicationcontract.CliCommandRegistration{Command: &namedTestCommand{name: "probe:first"}})
    registrar.AddCliCommand(applicationcontract.CliCommandRegistration{})
}

func TestBootModulesPostConfigurationResolve_ANilCliCommandIsRefusedNamingTheModuleAndTheIndex(t *testing.T) {
    applicationInstance := newEnvironmentKeyBootApplication(t, nil)
    applicationInstance.modules = []applicationcontract.Module{&nilCliCommandModule{fakeModule: fakeModule{name: "commands"}}}

    refusal := refusalOf(t, applicationInstance.bootModulesPostConfigurationResolve)
    if nil == refusal || "a module registered a nil cli command" != refusal.Message() || "commands" != refusal.Context()["module"] || 1 != refusal.Context()["index"] || "CliCommandRegistration.Command" != refusal.Context()["field"] {
        t.Fatalf("expected the nil command refused naming the module and the index, got %v", refusal)
    }
}
