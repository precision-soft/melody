package application

import (
    "context"
    "errors"
    "net/url"
    "os"
    "os/exec"
    "path/filepath"
    "strings"
    "testing"

    applicationcontract "github.com/precision-soft/melody/v4/application/contract"
    "github.com/precision-soft/melody/v4/config"
    "github.com/precision-soft/melody/v4/container"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/container/runtime"
    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
    httpcontract "github.com/precision-soft/melody/v4/http/contract"
    middlewarepipeline "github.com/precision-soft/melody/v4/http/middleware/pipeline"
    "github.com/precision-soft/melody/v4/internal"
    "github.com/precision-soft/melody/v4/internal/testhelper"
    kernelcontract "github.com/precision-soft/melody/v4/kernel/contract"
)

type builtAtBootRecord struct {
    names []string
    kinds []containercontract.Kind
    live  []bool
}

type firstBuiltAtBootProbe struct{}

type secondBuiltAtBootProbe struct{}

func (instance *builtAtBootRecord) record(serviceName string, resolver containercontract.Resolver) {
    runtimeInstance := resolver.Runtime()
    instance.names = append(instance.names, serviceName)
    instance.kinds = append(instance.kinds, runtimeInstance.Kind())
    instance.live = append(instance.live, nil == runtimeInstance.Context().Err())
}

func TestBoot_BuildsTheServicesRegisteredBuiltAtBootUnderTheBootRuntimeInRegistrationOrder(t *testing.T) {
    applicationInstance := newEnvironmentKeyBootApplication(t, nil)
    record := &builtAtBootRecord{}

    applicationInstance.RegisterService("app.built.second", func(resolver containercontract.Resolver) (*secondBuiltAtBootProbe, error) {
        record.record("app.built.second", resolver)

        return &secondBuiltAtBootProbe{}, nil
    }, containercontract.RegisterOptions{BuiltAtBoot: true, BootFailure: containercontract.BootFailureFailsBoot})
    applicationInstance.RegisterService("app.built.first", func(resolver containercontract.Resolver) (*firstBuiltAtBootProbe, error) {
        record.record("app.built.first", resolver)

        return &firstBuiltAtBootProbe{}, nil
    }, containercontract.RegisterOptions{BuiltAtBoot: true, BootFailure: containercontract.BootFailureFailsBoot})

    applicationInstance.Boot()

    if 2 != len(record.names) || "app.built.second" != record.names[0] || "app.built.first" != record.names[1] {
        t.Fatalf("expected both services built inside Boot in registration order, got %v", record.names)
    }

    for index, kind := range record.kinds {
        if containercontract.KindBoot != kind || false == record.live[index] {
            t.Fatalf("expected %s built under a live boot runtime, got kind %s live %v", record.names[index], kind, record.live[index])
        }
    }
}

func TestRegisterScoped_RefusesBuiltAtBoot(t *testing.T) {
    applicationInstance := newEnvironmentKeyBootApplication(t, nil)

    registerErr := applicationInstance.kernel.ServiceContainer().RegisterScoped("app.scoped.built", func(resolver containercontract.Resolver) (*firstBuiltAtBootProbe, error) {
        return &firstBuiltAtBootProbe{}, nil
    }, containercontract.RegisterOptions{BuiltAtBoot: true})
    if nil == registerErr || false == strings.Contains(registerErr.Error(), "a scoped service is not built at boot") {
        t.Fatalf("expected a scoped registration built at boot to be refused, got %v", registerErr)
    }
}

const builtAtBootFailureProbeMarker = "MELODY_TEST_BUILT_AT_BOOT_FAILURE_PROBE"

func TestBoot_AFailingServiceBuiltAtBootFailsTheBootNamingIt(t *testing.T) {
    if "" != os.Getenv(builtAtBootFailureProbeMarker) {
        applicationInstance := newEnvironmentKeyBootApplication(t, nil)
        applicationInstance.RegisterService("app.built.failing", func(resolver containercontract.Resolver) (*firstBuiltAtBootProbe, error) {
            return nil, errors.New("the provider refused")
        }, containercontract.RegisterOptions{BuiltAtBoot: true, BootFailure: containercontract.BootFailureFailsBoot})

        applicationInstance.Boot()

        os.Exit(93)
    }

    child := exec.Command(os.Args[0], "-test.run=^TestBoot_AFailingServiceBuiltAtBootFailsTheBootNamingIt$")
    child.Env = append(os.Environ(), builtAtBootFailureProbeMarker+"=1")

    output, runErr := child.CombinedOutput()

    exitError, isExitError := runErr.(*exec.ExitError)
    if false == isExitError || 1 != exitError.ExitCode() {
        t.Fatalf("expected the boot to exit 1, got err %v with output: %s", runErr, string(output))
    }

    if false == strings.Contains(string(output), "a service built at boot cannot be built") || false == strings.Contains(string(output), "the provider refused") {
        t.Fatalf("expected the boot refused over the service, got: %s", string(output))
    }
}

const builtAtBootDsnFailureProbeMarker = "MELODY_TEST_BUILT_AT_BOOT_DSN_FAILURE_PROBE"

func TestBoot_AFailingServiceBuiltAtBootOverADsnWithARawPercentInItsPasswordJournalsNoPassword(t *testing.T) {
    if "" != os.Getenv(builtAtBootDsnFailureProbeMarker) {
        applicationInstance := newEnvironmentKeyBootApplication(t, nil)
        applicationInstance.RegisterService("app.built.database", func(resolver containercontract.Resolver) (*firstBuiltAtBootProbe, error) {
            _, parseErr := url.Parse("postgres://app:50%off@db:5432/app")

            return nil, exception.NewError("the database connection cannot be opened", exceptioncontract.Context{"dsn": "postgres://app:50%off@db:5432/app"}, parseErr)
        }, containercontract.RegisterOptions{BuiltAtBoot: true, BootFailure: containercontract.BootFailureFailsBoot})

        applicationInstance.Boot()

        os.Exit(93)
    }

    child := exec.Command(os.Args[0], "-test.run=^TestBoot_AFailingServiceBuiltAtBootOverADsnWithARawPercentInItsPasswordJournalsNoPassword$")
    child.Env = append(os.Environ(), builtAtBootDsnFailureProbeMarker+"=1")

    output, runErr := child.CombinedOutput()

    exitError, isExitError := runErr.(*exec.ExitError)
    if false == isExitError || 1 != exitError.ExitCode() {
        t.Fatalf("expected the boot to exit 1, got err %v with output: %s", runErr, string(output))
    }

    if false == strings.Contains(string(output), "a service built at boot cannot be built") || false == strings.Contains(string(output), "postgres://xxxxx@db:5432/app") {
        t.Fatalf("expected the boot refused over the service with the dsn redacted, got: %s", string(output))
    }

    if true == strings.Contains(string(output), "50%off") || true == strings.Contains(string(output), "app:50") {
        t.Fatalf("expected no journal record or exit line to quote the password, got: %s", string(output))
    }
}

func TestBuildServicesBuiltAtBoot_TheRefusalNamesTheService(t *testing.T) {
    applicationInstance := newEnvironmentKeyBootApplication(t, nil)
    applicationInstance.RegisterService("app.built.failing", func(resolver containercontract.Resolver) (*firstBuiltAtBootProbe, error) {
        return nil, errors.New("the provider refused")
    }, containercontract.RegisterOptions{BuiltAtBoot: true, BootFailure: containercontract.BootFailureFailsBoot})

    openBootRuntime(t, applicationInstance)

    var recovered any
    func() {
        defer func() {
            recovered = recover()
        }()

        applicationInstance.buildServicesBuiltAtBoot(applicationInstance.kernel.BootRuntime())
    }()

    refusal, isRefusal := recovered.(*exception.Error)
    if false == isRefusal || "app.built.failing" != refusal.Context()["serviceName"] {
        t.Fatalf("expected the refusal to name the service, got %v", recovered)
    }
}

type factoryCountingModule struct {
    fakeModule
    built *int
}

func (instance *factoryCountingModule) RegisterHttpMiddlewares(kernelInstance kernelcontract.Kernel, registrar applicationcontract.HttpMiddlewareRegistrar) {
    registrar.Use(applicationcontract.MiddlewareRegistration{
        Factories: []middlewarepipeline.MiddlewareFactory{
            func(kernelInstance kernelcontract.Kernel) (httpcontract.Middleware, error) {
                *instance.built++

                return func(next httpcontract.Handler) httpcontract.Handler {
                    return next
                }, nil
            },
        },
    })
}

func TestBoot_AnHttpBootBuildsThePipelineOnceAndACliBootBuildsNone(t *testing.T) {
    for _, testCase := range []struct {
        mode     string
        expected int
    }{
        {config.ModeHttp, 1},
        {config.ModeCli, 0},
    } {
        applicationInstance := newEnvironmentKeyBootApplication(t, map[string]string{config.HttpAddressKey: freeLoopbackAddress(t)})
        applicationInstance.runtimeFlags = NewRuntimeFlags(RuntimeFlagsConfig{Mode: testCase.mode})
        applicationInstance.httpMiddlewares = newHttpMiddlewareRegistry(newStaticFileServerConfig(testhelper.NewEmbeddedStaticFs(), applicationInstance.configuration))

        built := 0
        applicationInstance.RegisterModule(&factoryCountingModule{fakeModule: fakeModule{name: "factory-counting"}, built: &built})

        applicationInstance.Boot()

        if testCase.expected != built {
            t.Fatalf("%s: expected the factory run %d time(s) inside Boot, got %d", testCase.mode, testCase.expected, built)
        }

        if config.ModeHttp == testCase.mode {
            servingContext, cancel := context.WithCancel(context.Background())
            cancel()

            _ = applicationInstance.runHttp(servingContext)

            if 1 != built {
                t.Fatalf("expected the http run to build no second pipeline, the factory ran %d times", built)
            }
        }
    }
}

func TestBoot_TheRegistrationDoorsAreSealedBeforeTheBootBuildsAndTheFactoriesRun(t *testing.T) {
    applicationInstance := newEnvironmentKeyBootApplication(t, nil)
    applicationInstance.registrationsSealed = true

    testhelper.AssertPanicsWithError(t, func() {
        applicationInstance.RegisterService("app.late", func(resolver containercontract.Resolver) (*firstBuiltAtBootProbe, error) {
            return &firstBuiltAtBootProbe{}, nil
        }, containercontract.RegisterOptions{BuiltAtBoot: true, BootFailure: containercontract.BootFailureFailsBoot})
    }, "may not register services after boot")

    testhelper.AssertPanicsWithError(t, func() {
        applicationInstance.RegisterHttpMiddlewareFactories(nil)
    }, "after boot")
}

func TestBoot_AServiceBuiltAtBootCannotDeclareAnotherForTheBootThroughTheContainer(t *testing.T) {
    applicationInstance := newEnvironmentKeyBootApplication(t, nil)
    applicationInstance.runtimeFlags = NewRuntimeFlags(RuntimeFlagsConfig{Mode: config.ModeCli})
    serviceContainer := applicationInstance.kernel.ServiceContainer()

    lateProvider := func(resolver containercontract.Resolver) (*firstBuiltAtBootProbe, error) {
        return &firstBuiltAtBootProbe{}, nil
    }

    var builtAtBootErr, teardownErr, plainErr error
    applicationInstance.RegisterService("app.built.registering", func(resolver containercontract.Resolver) (*lazyHoldingProbe, error) {
        builtAtBootErr = serviceContainer.Register("app.late.built", lateProvider, containercontract.RegisterOptions{BuiltAtBoot: true, BootFailure: containercontract.BootFailureFailsBoot})
        teardownErr = serviceContainer.Register("app.late.ordered", lateProvider, containercontract.RegisterOptions{TeardownDependencyNames: []string{"app.never.registered"}})
        plainErr = serviceContainer.Register("app.late.plain", lateProvider, containercontract.RegisterOptions{TypeRegistrationDisabled: true})

        return &lazyHoldingProbe{}, nil
    }, containercontract.RegisterOptions{BuiltAtBoot: true, BootFailure: containercontract.BootFailureFailsBoot})

    applicationInstance.Boot()

    if false == errors.Is(builtAtBootErr, container.ErrBootDeclarationsSealed) || false == errors.Is(teardownErr, container.ErrBootDeclarationsSealed) {
        t.Fatalf("expected the boot declarations refused once the boot read them, got %v and %v", builtAtBootErr, teardownErr)
    }

    if nil != plainErr || true == serviceContainer.Has("app.late.built") || true == serviceContainer.Has("app.late.ordered") {
        t.Fatalf("expected a plain registration admitted and the refused ones absent, got %v", plainErr)
    }
}

const builtAtBootLazyProbeMarker = "MELODY_TEST_BUILT_AT_BOOT_LAZY_PROBE"

type lazyHoldingProbe struct {
    missing *container.LazyService[*firstBuiltAtBootProbe]
}

func TestBoot_ALazyHandleABootBuiltServiceCreatesIsVerified(t *testing.T) {
    if "" != os.Getenv(builtAtBootLazyProbeMarker) {
        applicationInstance := newEnvironmentKeyBootApplication(t, nil)
        applicationInstance.RegisterService("app.built.lazy", func(resolver containercontract.Resolver) (*lazyHoldingProbe, error) {
            return &lazyHoldingProbe{missing: container.Lazy[*firstBuiltAtBootProbe](resolver, "app.never.registered")}, nil
        }, containercontract.RegisterOptions{BuiltAtBoot: true, BootFailure: containercontract.BootFailureFailsBoot})

        applicationInstance.Boot()

        os.Exit(93)
    }

    child := exec.Command(os.Args[0], "-test.run=^TestBoot_ALazyHandleABootBuiltServiceCreatesIsVerified$")
    child.Env = append(os.Environ(), builtAtBootLazyProbeMarker+"=1")

    output, runErr := child.CombinedOutput()

    exitError, isExitError := runErr.(*exec.ExitError)
    if false == isExitError || 1 != exitError.ExitCode() || false == strings.Contains(string(output), "a container.Lazy handle names no container service") {
        t.Fatalf("expected the boot refused over the lazy handle, got err %v with output: %s", runErr, string(output))
    }
}

func TestBuildServicesBuiltAtBoot_AServiceAScopedOneReplacesIsRefused(t *testing.T) {
    applicationInstance := newEnvironmentKeyBootApplication(t, nil)
    applicationInstance.RegisterService("app.built.replaced", func(resolver containercontract.Resolver) (*firstBuiltAtBootProbe, error) {
        return &firstBuiltAtBootProbe{}, nil
    }, containercontract.RegisterOptions{BuiltAtBoot: true, BootFailure: containercontract.BootFailureFailsBoot})
    applicationInstance.kernel.ServiceContainer().MustRegisterScoped("app.built.replaced", func(resolver containercontract.Resolver) (*firstBuiltAtBootProbe, error) {
        return &firstBuiltAtBootProbe{}, nil
    }, containercontract.RegisterOptions{ReplacesContainerService: true})

    openBootRuntime(t, applicationInstance)

    testhelper.AssertPanicsWithError(t, func() {
        applicationInstance.buildServicesBuiltAtBoot(applicationInstance.kernel.BootRuntime())
    }, "a service built at boot cannot be built")
}

const sealedDoorProbeMarker = "MELODY_TEST_SEALED_DOOR_PROBE"

func TestBoot_AServiceBuiltAtBootThatRegistersAnotherFailsTheBoot(t *testing.T) {
    if "" != os.Getenv(sealedDoorProbeMarker) {
        applicationInstance := newEnvironmentKeyBootApplication(t, nil)
        applicationInstance.RegisterService("app.built.registering", func(resolver containercontract.Resolver) (*firstBuiltAtBootProbe, error) {
            applicationInstance.RegisterService("app.built.late", func(resolver containercontract.Resolver) (*secondBuiltAtBootProbe, error) {
                return &secondBuiltAtBootProbe{}, nil
            }, containercontract.RegisterOptions{BuiltAtBoot: true, BootFailure: containercontract.BootFailureFailsBoot})

            return &firstBuiltAtBootProbe{}, nil
        }, containercontract.RegisterOptions{BuiltAtBoot: true, BootFailure: containercontract.BootFailureFailsBoot})

        applicationInstance.Boot()

        os.Exit(93)
    }

    child := exec.Command(os.Args[0], "-test.run=^TestBoot_AServiceBuiltAtBootThatRegistersAnotherFailsTheBoot$")
    child.Env = append(os.Environ(), sealedDoorProbeMarker+"=1")

    output, runErr := child.CombinedOutput()

    exitError, isExitError := runErr.(*exec.ExitError)
    if false == isExitError || 1 != exitError.ExitCode() || false == strings.Contains(string(output), "may not register services after boot") {
        t.Fatalf("expected the boot refused over the late registration, got err %v with output: %s", runErr, string(output))
    }
}

type warnedBootProbe struct{}

type dependentBootProbe struct{}

type thirdBootProbe struct{}

type bootAmbiguousProbe interface {
    probe()
}

func (instance *thirdBootProbe) probe() {}

type plainClosingBootProbe struct{}

func (instance *plainClosingBootProbe) probe() {}

func (instance *plainClosingBootProbe) Close() error {
    return nil
}

func newHttpBootFailureApplication(t *testing.T) *Application {
    t.Helper()

    applicationInstance := newEnvironmentKeyBootApplication(t, nil)
    applicationInstance.runtimeFlags = NewRuntimeFlags(RuntimeFlagsConfig{Mode: config.ModeHttp})

    return applicationInstance
}

func builtAtBootFailureWarnings(applicationInstance *Application) []internal.BootWarning {
    warnings := make([]internal.BootWarning, 0)
    for _, bootWarning := range applicationInstance.bootWarnings {
        if internal.BootWarningNameServiceBuiltAtBootFailed == bootWarning.Name {
            warnings = append(warnings, bootWarning)
        }
    }

    return warnings
}

func runBuiltAtBootLoop(t *testing.T, applicationInstance *Application) (recovered any) {
    t.Helper()

    openBootRuntime(t, applicationInstance)

    defer func() {
        recovered = recover()
    }()

    applicationInstance.buildServicesBuiltAtBoot(applicationInstance.kernel.BootRuntime())

    return nil
}

func TestBuildServicesBuiltAtBoot_TheDefaultModeWarnsNamingTheServiceAndTheCause(t *testing.T) {
    applicationInstance := newHttpBootFailureApplication(t)
    applicationInstance.RegisterService("app.built.warned", func(resolver containercontract.Resolver) (*warnedBootProbe, error) {
        return nil, errors.New("the database did not answer")
    }, containercontract.RegisterOptions{BuiltAtBoot: true})

    if recovered := runBuiltAtBootLoop(t, applicationInstance); nil != recovered {
        t.Fatalf("expected the boot to go on, got %v", recovered)
    }

    warnings := builtAtBootFailureWarnings(applicationInstance)
    if 1 != len(warnings) {
        t.Fatalf("expected exactly one boot warning, got %v", applicationInstance.bootWarnings)
    }

    if "app.built.warned" != warnings[0].Context["serviceName"] {
        t.Fatalf("expected the warning to name the service, got %v", warnings[0].Context)
    }

    cause, isText := warnings[0].Context["cause"].(string)
    if false == isText || false == strings.Contains(cause, "the database did not answer") || true == strings.HasPrefix(cause, ":") {
        t.Fatalf("expected the provider's reason as the cause, got %q", cause)
    }
}

func TestBuildServicesBuiltAtBoot_AWarnedServiceIsBuiltByTheFirstResolutionUnderItsCallersRuntime(t *testing.T) {
    applicationInstance := newHttpBootFailureApplication(t)

    runs := 0
    kinds := make([]containercontract.Kind, 0)
    applicationInstance.RegisterService("app.built.heals", func(resolver containercontract.Resolver) (*warnedBootProbe, error) {
        runs = runs + 1
        kinds = append(kinds, resolver.Runtime().Kind())
        if 1 == runs {
            return nil, errors.New("not yet")
        }

        return &warnedBootProbe{}, nil
    }, containercontract.RegisterOptions{BuiltAtBoot: true})

    if recovered := runBuiltAtBootLoop(t, applicationInstance); nil != recovered {
        t.Fatalf("expected the boot to go on, got %v", recovered)
    }

    requestRuntime := runtime.NewRequest(t.Context(), applicationInstance.kernel.ServiceContainer().NewScope())
    for index := 0; index < 2; index++ {
        if _, resolveErr := runtime.FromRuntime[*warnedBootProbe](requestRuntime, "app.built.heals"); nil != resolveErr {
            t.Fatalf("expected the first resolution to build the service, got %v", resolveErr)
        }
    }

    if 2 != runs || containercontract.KindBoot != kinds[0] || containercontract.KindRequest != kinds[1] {
        t.Fatalf("expected one run at boot and one under the request, got %d runs with kinds %v", runs, kinds)
    }
}

func TestBuildServicesBuiltAtBoot_AServiceStillFailingIsBuiltAgainByEveryResolution(t *testing.T) {
    applicationInstance := newHttpBootFailureApplication(t)

    runs := 0
    applicationInstance.RegisterService("app.built.down", func(resolver containercontract.Resolver) (*warnedBootProbe, error) {
        runs = runs + 1

        return nil, errors.New("still down")
    }, containercontract.RegisterOptions{BuiltAtBoot: true})

    if recovered := runBuiltAtBootLoop(t, applicationInstance); nil != recovered {
        t.Fatalf("expected the boot to go on, got %v", recovered)
    }

    requestRuntime := runtime.NewRequest(t.Context(), applicationInstance.kernel.ServiceContainer().NewScope())
    for index := 0; index < 3; index++ {
        if _, resolveErr := runtime.FromRuntime[*warnedBootProbe](requestRuntime, "app.built.down"); nil == resolveErr || false == strings.Contains(strings.Join(exception.BuildCauseChain(resolveErr, 16), " | "), "still down") {
            t.Fatalf("expected the failure answered, got %v", resolveErr)
        }
    }

    if 4 != runs {
        t.Fatalf("expected the boot run and three more, got %d", runs)
    }
}

func TestBuildServicesBuiltAtBoot_TheLoopGoesOnPastAWarningInRegistrationOrder(t *testing.T) {
    applicationInstance := newHttpBootFailureApplication(t)

    order := make([]string, 0)
    applicationInstance.RegisterService("app.built.first", func(resolver containercontract.Resolver) (*firstBuiltAtBootProbe, error) {
        order = append(order, "first")

        return &firstBuiltAtBootProbe{}, nil
    }, containercontract.RegisterOptions{BuiltAtBoot: true})
    applicationInstance.RegisterService("app.built.middle", func(resolver containercontract.Resolver) (*warnedBootProbe, error) {
        order = append(order, "middle")

        return nil, errors.New("middle down")
    }, containercontract.RegisterOptions{BuiltAtBoot: true})
    applicationInstance.RegisterService("app.built.third", func(resolver containercontract.Resolver) (*thirdBootProbe, error) {
        order = append(order, "third")

        return &thirdBootProbe{}, nil
    }, containercontract.RegisterOptions{BuiltAtBoot: true, BootFailure: containercontract.BootFailureFailsBoot})

    if recovered := runBuiltAtBootLoop(t, applicationInstance); nil != recovered {
        t.Fatalf("expected the boot to go on, got %v", recovered)
    }

    if "first,middle,third" != strings.Join(order, ",") {
        t.Fatalf("expected every service attempted in registration order, got %v", order)
    }
}

func TestBuildServicesBuiltAtBoot_AFailsBootServiceOverAWarnedOneFailsTheBootNamingBoth(t *testing.T) {
    applicationInstance := newHttpBootFailureApplication(t)
    applicationInstance.RegisterService("app.built.warned", func(resolver containercontract.Resolver) (*warnedBootProbe, error) {
        return nil, errors.New("the warned dependency is down")
    }, containercontract.RegisterOptions{BuiltAtBoot: true})
    applicationInstance.RegisterService("app.built.dependent", func(resolver containercontract.Resolver) (*dependentBootProbe, error) {
        if _, resolveErr := runtime.FromRuntime[*warnedBootProbe](resolver.Runtime(), "app.built.warned"); nil != resolveErr {
            return nil, resolveErr
        }

        return &dependentBootProbe{}, nil
    }, containercontract.RegisterOptions{BuiltAtBoot: true, BootFailure: containercontract.BootFailureFailsBoot})

    recovered := runBuiltAtBootLoop(t, applicationInstance)

    refusal, isRefusal := recovered.(*exception.Error)
    if false == isRefusal || "app.built.dependent" != refusal.Context()["serviceName"] || false == strings.Contains(strings.Join(exception.BuildCauseChain(refusal, 16), " | "), "the warned dependency is down") {
        t.Fatalf("expected the dependent's refusal carrying the warned failure, got %v", recovered)
    }

    if 1 != len(builtAtBootFailureWarnings(applicationInstance)) {
        t.Fatalf("expected the warned service's warning recorded before the refusal, got %v", applicationInstance.bootWarnings)
    }
}

func TestBuildServicesBuiltAtBoot_AWiringRefusalFailsTheBootUnderTheDefaultMode(t *testing.T) {
    for _, testCase := range []struct {
        name     string
        register func(applicationInstance *Application)
    }{
        {
            name: "an unregistered name",
            register: func(applicationInstance *Application) {
                applicationInstance.RegisterService("app.built.wiring", func(resolver containercontract.Resolver) (*warnedBootProbe, error) {
                    _, resolveErr := runtime.FromRuntime[any](resolver.Runtime(), "app.never.registered")

                    return nil, resolveErr
                }, containercontract.RegisterOptions{BuiltAtBoot: true})
            },
        },
        {
            name: "a cycle",
            register: func(applicationInstance *Application) {
                applicationInstance.RegisterService("app.built.wiring", func(resolver containercontract.Resolver) (*warnedBootProbe, error) {
                    _, resolveErr := runtime.FromRuntime[any](resolver.Runtime(), "app.built.wiring")

                    return nil, resolveErr
                }, containercontract.RegisterOptions{BuiltAtBoot: true})
            },
        },
        {
            name: "a scoped service",
            register: func(applicationInstance *Application) {
                applicationInstance.kernel.ServiceContainer().MustRegisterScoped("app.scoped.wiring", func(resolver containercontract.Resolver) (*thirdBootProbe, error) {
                    return &thirdBootProbe{}, nil
                }, containercontract.RegisterOptions{})
                applicationInstance.RegisterService("app.built.wiring", func(resolver containercontract.Resolver) (*warnedBootProbe, error) {
                    _, resolveErr := runtime.FromRuntime[any](resolver.Runtime(), "app.scoped.wiring")

                    return nil, resolveErr
                }, containercontract.RegisterOptions{BuiltAtBoot: true})
            },
        },
        {
            name: "a name of another phase",
            register: func(applicationInstance *Application) {
                applicationInstance.reservePhaseServices()
                applicationInstance.RegisterService("app.built.wiring", func(resolver containercontract.Resolver) (*warnedBootProbe, error) {
                    _, resolveErr := runtime.FromRuntime[any](resolver.Runtime(), ServiceProcessContext)

                    return nil, resolveErr
                }, containercontract.RegisterOptions{BuiltAtBoot: true})
            },
        },
        {
            name: "an ambiguous type",
            register: func(applicationInstance *Application) {
                for _, serviceName := range []string{"app.ambiguous.first", "app.ambiguous.second"} {
                    applicationInstance.RegisterService(serviceName, func(resolver containercontract.Resolver) (bootAmbiguousProbe, error) {
                        return &thirdBootProbe{}, nil
                    }, containercontract.RegisterOptions{TypeRegistrationRelaxed: true})
                }
                applicationInstance.RegisterService("app.built.wiring", func(resolver containercontract.Resolver) (*warnedBootProbe, error) {
                    _, resolveErr := runtime.FromRuntimeByType[bootAmbiguousProbe](resolver.Runtime())

                    return nil, resolveErr
                }, containercontract.RegisterOptions{BuiltAtBoot: true})
            },
        },
        {
            name: "a dependency of another type",
            register: func(applicationInstance *Application) {
                applicationInstance.RegisterService("app.other.type", func(resolver containercontract.Resolver) (*thirdBootProbe, error) {
                    return &thirdBootProbe{}, nil
                }, containercontract.RegisterOptions{})
                applicationInstance.RegisterService("app.built.wiring", func(resolver containercontract.Resolver) (*warnedBootProbe, error) {
                    _, resolveErr := runtime.FromRuntime[*firstBuiltAtBootProbe](resolver.Runtime(), "app.other.type")

                    return nil, resolveErr
                }, containercontract.RegisterOptions{BuiltAtBoot: true})
            },
        },
        {
            name: "a provider answering nothing",
            register: func(applicationInstance *Application) {
                applicationInstance.RegisterService("app.built.wiring", func(resolver containercontract.Resolver) (*warnedBootProbe, error) {
                    return nil, nil
                }, containercontract.RegisterOptions{BuiltAtBoot: true})
            },
        },
        {
            name: "a value that closes without the teardown's context",
            register: func(applicationInstance *Application) {
                applicationInstance.RegisterService("app.built.wiring", func(resolver containercontract.Resolver) (bootAmbiguousProbe, error) {
                    return &plainClosingBootProbe{}, nil
                }, containercontract.RegisterOptions{BuiltAtBoot: true})
            },
        },
    } {
        applicationInstance := newHttpBootFailureApplication(t)
        testCase.register(applicationInstance)

        recovered := runBuiltAtBootLoop(t, applicationInstance)

        refusal, isRefusal := recovered.(*exception.Error)
        if false == isRefusal || "a service built at boot cannot be built" != refusal.Message() || "warns" != refusal.Context()["bootFailure"] {
            t.Fatalf("%s: expected the boot to fail naming the mode, got %v", testCase.name, recovered)
        }

        if 0 != len(builtAtBootFailureWarnings(applicationInstance)) {
            t.Fatalf("%s: expected no warning for a wiring refusal, got %v", testCase.name, applicationInstance.bootWarnings)
        }
    }
}

func TestBuildServicesBuiltAtBoot_ACliBootBuildsOnlyTheServicesThatFailTheBoot(t *testing.T) {
    applicationInstance := newEnvironmentKeyBootApplication(t, nil)

    built := make([]string, 0)
    applicationInstance.RegisterService("app.built.warns", func(resolver containercontract.Resolver) (*warnedBootProbe, error) {
        built = append(built, "warns")

        return nil, errors.New("down")
    }, containercontract.RegisterOptions{BuiltAtBoot: true})
    applicationInstance.RegisterService("app.built.fails", func(resolver containercontract.Resolver) (*firstBuiltAtBootProbe, error) {
        built = append(built, "fails")

        return &firstBuiltAtBootProbe{}, nil
    }, containercontract.RegisterOptions{BuiltAtBoot: true, BootFailure: containercontract.BootFailureFailsBoot})

    if recovered := runBuiltAtBootLoop(t, applicationInstance); nil != recovered {
        t.Fatalf("expected the cli boot to go on, got %v", recovered)
    }

    if "fails" != strings.Join(built, ",") || 0 != len(builtAtBootFailureWarnings(applicationInstance)) {
        t.Fatalf("expected only the fails-boot service built and no warning, got %v and %v", built, applicationInstance.bootWarnings)
    }
}

func TestBuildServicesBuiltAtBoot_APanickingProviderIsJudgedByItsMode(t *testing.T) {
    for _, testCase := range []struct {
        mode         containercontract.BootFailureMode
        failsTheBoot bool
    }{
        {containercontract.BootFailureWarns, false},
        {containercontract.BootFailureFailsBoot, true},
    } {
        applicationInstance := newHttpBootFailureApplication(t)
        applicationInstance.RegisterService("app.built.panics", func(resolver containercontract.Resolver) (*warnedBootProbe, error) {
            panic("the provider panicked")
        }, containercontract.RegisterOptions{BuiltAtBoot: true, BootFailure: testCase.mode})

        recovered := runBuiltAtBootLoop(t, applicationInstance)

        if testCase.failsTheBoot != (nil != recovered) {
            t.Fatalf("%s: expected the boot to fail %v, got %v", testCase.mode, testCase.failsTheBoot, recovered)
        }

        if false == testCase.failsTheBoot && 1 != len(builtAtBootFailureWarnings(applicationInstance)) {
            t.Fatalf("%s: expected one warning, got %v", testCase.mode, applicationInstance.bootWarnings)
        }
    }
}

func TestBuildServicesBuiltAtBoot_ABootWhoseContextEndedFailsWhateverTheMode(t *testing.T) {
    applicationInstance := newHttpBootFailureApplication(t)

    bootContext, cancel := context.WithCancel(t.Context())
    applicationInstance.RegisterService("app.built.stopping", func(resolver containercontract.Resolver) (*warnedBootProbe, error) {
        cancel()

        return nil, errors.New("the dial was interrupted")
    }, containercontract.RegisterOptions{BuiltAtBoot: true})

    bootRuntime, finish := runtime.NewBoot(bootContext, applicationInstance.kernel.ServiceContainer())
    defer func() {
        _ = finish()
    }()

    testhelper.AssertPanicsWithError(t, func() {
        applicationInstance.buildServicesBuiltAtBoot(bootRuntime)
    }, "a service built at boot cannot be built")
}

const builtAtBootFactoryProbeMarker = "MELODY_TEST_BUILT_AT_BOOT_FACTORY_PROBE"

type warnedServiceFactoryModule struct {
    fakeModule
}

func (instance *warnedServiceFactoryModule) RegisterHttpMiddlewares(kernelInstance kernelcontract.Kernel, registrar applicationcontract.HttpMiddlewareRegistrar) {
    registrar.Use(applicationcontract.MiddlewareRegistration{
        Factories: []middlewarepipeline.MiddlewareFactory{
            func(kernelInstance kernelcontract.Kernel) (httpcontract.Middleware, error) {
                if _, resolveErr := runtime.FromRuntime[*warnedBootProbe](kernelInstance.BootRuntime(), "app.built.factory"); nil != resolveErr {
                    return nil, resolveErr
                }

                return func(next httpcontract.Handler) httpcontract.Handler {
                    return next
                }, nil
            },
        },
    })
}

func TestBoot_AMiddlewareFactoryOverAWarnedServiceFailsTheBootAfterTheWarningIsWritten(t *testing.T) {
    if projectDirectory := os.Getenv(builtAtBootFactoryProbeMarker); "" != projectDirectory {
        applicationInstance := newEnvironmentKeyBootApplicationIn(t, map[string]string{config.HttpAddressKey: freeLoopbackAddress(t)}, projectDirectory)
        applicationInstance.runtimeFlags = NewRuntimeFlags(RuntimeFlagsConfig{Mode: config.ModeHttp})
        applicationInstance.httpMiddlewares = newHttpMiddlewareRegistry(newStaticFileServerConfig(testhelper.NewEmbeddedStaticFs(), applicationInstance.configuration))
        applicationInstance.RegisterService("app.built.factory", func(resolver containercontract.Resolver) (*warnedBootProbe, error) {
            return nil, errors.New("the factory's service is down")
        }, containercontract.RegisterOptions{BuiltAtBoot: true})
        applicationInstance.RegisterModule(&warnedServiceFactoryModule{fakeModule: fakeModule{name: "warned-factory"}})

        applicationInstance.Boot()

        os.Exit(93)
    }

    childProjectDirectory := t.TempDir()
    child := exec.Command(os.Args[0], "-test.run=^TestBoot_AMiddlewareFactoryOverAWarnedServiceFailsTheBootAfterTheWarningIsWritten$")
    child.Env = append(os.Environ(), builtAtBootFactoryProbeMarker+"="+childProjectDirectory)

    output, runErr := child.CombinedOutput()

    exitError, isExitError := runErr.(*exec.ExitError)
    if false == isExitError || 1 != exitError.ExitCode() || false == strings.Contains(string(output), "failed to build middleware pipeline") {
        t.Fatalf("expected the boot to exit 1 through the factory, got err %v with output: %s", runErr, string(output))
    }

    journal, readErr := os.ReadFile(filepath.Join(childProjectDirectory, "var", "log", "dev.log"))
    if nil != readErr {
        t.Fatalf("expected the child's journal: %v", readErr)
    }

    warningAt := strings.Index(string(journal), internal.BootWarningNameServiceBuiltAtBootFailed)
    refusalAt := strings.Index(string(journal), "failed to build middleware pipeline")
    if 0 > warningAt || 0 > refusalAt || warningAt > refusalAt {
        t.Fatalf("expected the warning written before the factory's refusal, got: %s", string(journal))
    }
}

func TestBootWarningRegistry_TheBuiltAtBootCodeIsKnown(t *testing.T) {
    if false == internal.NewBootWarningRegistry().Known(internal.BootWarningNameServiceBuiltAtBootFailed) {
        t.Fatalf("expected the code known")
    }
}

func TestBuildServicesBuiltAtBoot_TheWarningsCauseNumbersEveryLinkAfterTheFirst(t *testing.T) {
    applicationInstance := newHttpBootFailureApplication(t)
    applicationInstance.RegisterService("app.built.chained", func(resolver containercontract.Resolver) (*warnedBootProbe, error) {
        return nil, exception.NewError("the catalogue could not be opened", nil, errors.New("connection refused"))
    }, containercontract.RegisterOptions{BuiltAtBoot: true})

    if recovered := runBuiltAtBootLoop(t, applicationInstance); nil != recovered {
        t.Fatalf("expected the boot to go on, got %v", recovered)
    }

    cause, _ := builtAtBootFailureWarnings(applicationInstance)[0].Context["cause"].(string)
    if "the catalogue could not be opened: cause 1: connection refused" != cause {
        t.Fatalf("expected the first link unnumbered and the next ones numbered from 1, got %q", cause)
    }
}

func TestBuiltAtBootCauseOf_RedactsACredentialTheFirstLinkCutWouldSplit(t *testing.T) {
    password := "s3cr3tpassw0rd"
    prefix := strings.Repeat("a", 512-len("postgres://app:")-6)
    buildErr := errors.New(prefix + "postgres://app:" + password + "@db/app")

    cause := builtAtBootCauseOf(buildErr)
    if true == strings.Contains(cause, password[:6]) {
        t.Fatalf("expected no part of the password written, got %q", cause)
    }
}
