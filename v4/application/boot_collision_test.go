package application

import (
    nethttp "net/http"
    "strings"
    "testing"

    configcontract "github.com/precision-soft/melody/v4/config/contract"
    "github.com/precision-soft/melody/v4/container"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/http"
    "github.com/precision-soft/melody/v4/internal/testhelper"
    loggingcontract "github.com/precision-soft/melody/v4/logging/contract"
)

func TestBootCollision_DuplicateServiceIdIsRecordedAndFirstWins(t *testing.T) {
    application := newCollisionTestApplication(t)

    application.RegisterService("service.test.value", stringProvider("first"), container.RegisterOptions{})
    application.RegisterService("service.test.value", stringProvider("second"), container.RegisterOptions{})

    if 1 != len(application.bootCollisions) {
        t.Fatalf("expected one recorded collision, got %d", len(application.bootCollisions))
    }

    if bootCollisionKindService != application.bootCollisions[0].kind || "service.test.value" != application.bootCollisions[0].name {
        t.Fatalf("unexpected collision: %+v", application.bootCollisions[0])
    }

    resolved := container.MustFromResolver[string](t.Context(), application.kernel.ServiceContainer(), "service.test.value")
    if "first" != resolved {
        t.Fatalf("expected the first registration to win, got: %s", resolved)
    }
}

func TestBootCollision_DuplicateServiceTypeIsRecordedUnderStrictDefault(t *testing.T) {
    application := newCollisionTestApplication(t)

    type marker struct{ value string }

    application.RegisterService("service.test.first", func(resolver containercontract.Resolver) (*marker, error) {
        return &marker{value: "first"}, nil
    }, container.RegisterOptions{})
    application.RegisterService("service.test.second", func(resolver containercontract.Resolver) (*marker, error) {
        return &marker{value: "second"}, nil
    }, container.RegisterOptions{})

    if 1 != len(application.bootCollisions) {
        t.Fatalf("expected one recorded collision, got %d", len(application.bootCollisions))
    }

    if bootCollisionKindServiceType != application.bootCollisions[0].kind {
        t.Fatalf("unexpected collision kind: %s", application.bootCollisions[0].kind)
    }
}

func TestBootCollision_NonStrictTypeRegistrationIsNotRecorded(t *testing.T) {
    application := newCollisionTestApplication(t)

    type marker struct{ value string }

    application.RegisterService("service.test.first", func(resolver containercontract.Resolver) (*marker, error) {
        return &marker{value: "first"}, nil
    }, container.RegisterOptions{})
    application.RegisterService(
        "service.test.second",
        func(resolver containercontract.Resolver) (*marker, error) {
            return &marker{value: "second"}, nil
        },
        container.RegisterOptions{TypeRegistrationRelaxed: true},
    )

    if 0 != len(application.bootCollisions) {
        t.Fatalf("expected no recorded collisions, got %d", len(application.bootCollisions))
    }
}

func TestBootCollision_ANameClaimedAtTheOtherLifetimeIsRecordedFromBothDirections(t *testing.T) {
    singletonFirst := newCollisionTestApplication(t)

    singletonFirst.RegisterService("test.scoped.value", stringProvider("first"), container.RegisterOptions{})
    singletonFirst.RegisterScopedService("test.scoped.value", stringProvider("second"), container.RegisterOptions{})

    if 1 != len(singletonFirst.bootCollisions) {
        t.Fatalf("expected one recorded collision, got %d", len(singletonFirst.bootCollisions))
    }
    if bootCollisionKindScopedService != singletonFirst.bootCollisions[0].kind {
        t.Fatalf("unexpected collision kind: %s", singletonFirst.bootCollisions[0].kind)
    }

    scopedFirst := newCollisionTestApplication(t)

    scopedFirst.RegisterScopedService("test.scoped.value", stringProvider("first"), container.RegisterOptions{})
    scopedFirst.RegisterService("test.scoped.value", stringProvider("second"), container.RegisterOptions{})

    if 1 != len(scopedFirst.bootCollisions) {
        t.Fatalf("expected one recorded collision, got %d", len(scopedFirst.bootCollisions))
    }
    if bootCollisionKindScopedService != scopedFirst.bootCollisions[0].kind {
        t.Fatalf("unexpected collision kind: %s", scopedFirst.bootCollisions[0].kind)
    }
}

func TestBootCollision_ATypeClaimedAtTheOtherLifetimeIsRecordedFromBothDirections(t *testing.T) {
    type marker struct{ value string }

    markerProvider := func(value string) func(resolver containercontract.Resolver) (*marker, error) {
        return func(resolver containercontract.Resolver) (*marker, error) {
            return &marker{value: value}, nil
        }
    }

    singletonFirst := newCollisionTestApplication(t)

    singletonFirst.RegisterService("test.scoped.first", markerProvider("first"), container.RegisterOptions{})
    singletonFirst.RegisterScopedService("test.scoped.second", markerProvider("second"), container.RegisterOptions{})

    if 1 != len(singletonFirst.bootCollisions) {
        t.Fatalf("expected one recorded collision, got %d", len(singletonFirst.bootCollisions))
    }
    if bootCollisionKindScopedServiceType != singletonFirst.bootCollisions[0].kind {
        t.Fatalf("unexpected collision kind: %s", singletonFirst.bootCollisions[0].kind)
    }

    scopedFirst := newCollisionTestApplication(t)

    scopedFirst.RegisterScopedService("test.scoped.first", markerProvider("first"), container.RegisterOptions{})
    scopedFirst.RegisterService("test.scoped.second", markerProvider("second"), container.RegisterOptions{})

    if 1 != len(scopedFirst.bootCollisions) {
        t.Fatalf("expected one recorded collision, got %d", len(scopedFirst.bootCollisions))
    }
    if bootCollisionKindScopedServiceType != scopedFirst.bootCollisions[0].kind {
        t.Fatalf("unexpected collision kind: %s", scopedFirst.bootCollisions[0].kind)
    }
}

func TestRegisterService_StaysFailFastForAFailureThatIsNotACollision(t *testing.T) {
    singletonApplication := newCollisionTestApplication(t)

    testhelper.AssertPanicsWithError(t, func() {
        singletonApplication.RegisterService("test.scoped.broken", "not a provider at all", container.RegisterOptions{})
    }, "provider must be a function")

    if 0 != len(singletonApplication.bootCollisions) {
        t.Fatalf("expected a non-collision failure to stay out of the aggregated report, got %+v", singletonApplication.bootCollisions)
    }

    scopedApplication := newCollisionTestApplication(t)

    testhelper.AssertPanicsWithError(t, func() {
        scopedApplication.RegisterScopedService("test.scoped.broken", "not a provider at all", container.RegisterOptions{})
    }, "provider must be a function")

    if 0 != len(scopedApplication.bootCollisions) {
        t.Fatalf("expected a non-collision failure to stay out of the aggregated report, got %+v", scopedApplication.bootCollisions)
    }
}

func TestRegisterScopedService_RefusesAfterBoot(t *testing.T) {
    applicationInstance := newCollisionTestApplication(t)
    applicationInstance.booted = true

    testhelper.AssertPanicsWithError(t, func() {
        applicationInstance.RegisterScopedService("test.scoped.value", stringProvider("late"), container.RegisterOptions{})
    }, "may not register scoped services after boot")
}

type getRecordingConfiguration struct {
    configcontract.Configuration
    askedNames []string
}

func (instance *getRecordingConfiguration) Get(name string) configcontract.Parameter {
    instance.askedNames = append(instance.askedNames, name)

    return instance.Configuration.Get(name)
}

/* Get warns on the name of a loaded key, and a parameter may be registered under its key's name */
func TestBootCollision_RegisteringAParameterDoesNotReadItsNameThroughGet(t *testing.T) {
    application := newCollisionTestApplication(t)
    configuration := &getRecordingConfiguration{Configuration: application.configuration}
    application.configuration = configuration

    application.RegisterParameter("APP_X", "value")

    if 0 != len(configuration.askedNames) {
        t.Fatalf("expected the registration to leave Get alone, got %v", configuration.askedNames)
    }

    if 0 != len(application.bootCollisions) || "value" != configuration.MustGet("APP_X").MustString() {
        t.Fatalf("expected the parameter to be registered without a collision")
    }
}

func TestBootCollision_DuplicateParameterIsRecorded(t *testing.T) {
    application := newCollisionTestApplication(t)

    application.RegisterParameter("app.test.parameter", "first")
    application.RegisterParameter("app.test.parameter", "second")

    if 1 != len(application.bootCollisions) {
        t.Fatalf("expected one recorded collision, got %d", len(application.bootCollisions))
    }

    if bootCollisionKindParameter != application.bootCollisions[0].kind {
        t.Fatalf("unexpected collision kind: %s", application.bootCollisions[0].kind)
    }

    if "first" != application.configuration.Get("app.test.parameter").MustString() {
        t.Fatalf("expected the first parameter registration to win")
    }
}

func TestBootCollision_DuplicateConfigurationIsRecorded(t *testing.T) {
    application := newCollisionTestApplication(t)

    application.RegisterConfiguration(loggingcontract.LoggingConfigurationName, "first")
    application.RegisterConfiguration(loggingcontract.LoggingConfigurationName, "second")

    if 1 != len(application.bootCollisions) {
        t.Fatalf("expected one recorded collision, got %d", len(application.bootCollisions))
    }

    if bootCollisionKindConfiguration != application.bootCollisions[0].kind {
        t.Fatalf("unexpected collision kind: %s", application.bootCollisions[0].kind)
    }

    if "first" != application.moduleConfigurations[loggingcontract.LoggingConfigurationName] {
        t.Fatalf("expected the first configuration registration to win")
    }
}

func TestBootCollision_DuplicateCliCommandIsRecorded(t *testing.T) {
    application := newCollisionTestApplication(t)

    application.RegisterCliCommand(&namedTestCommand{name: "app:work"})
    application.RegisterCliCommand(&namedTestCommand{name: "app:work"})

    if 1 != len(application.bootCollisions) {
        t.Fatalf("expected one recorded collision, got %d", len(application.bootCollisions))
    }

    if bootCollisionKindCliCommand != application.bootCollisions[0].kind {
        t.Fatalf("unexpected collision kind: %s", application.bootCollisions[0].kind)
    }

    if 1 != len(application.cliCommands) {
        t.Fatalf("expected the first command registration to win, got %d", len(application.cliCommands))
    }
}

func TestBootCollision_PanicReportsEveryCollisionAtOnce(t *testing.T) {
    application := newCollisionTestApplication(t)

    application.RegisterService("service.test.value", stringProvider("first"), container.RegisterOptions{})
    application.RegisterService("service.test.value", stringProvider("second"), container.RegisterOptions{})
    application.RegisterParameter("app.test.parameter", "first")
    application.RegisterParameter("app.test.parameter", "second")
    application.RegisterConfiguration(loggingcontract.LoggingConfigurationName, "first")
    application.RegisterConfiguration(loggingcontract.LoggingConfigurationName, "second")
    application.RegisterCliCommand(&namedTestCommand{name: "app:work"})
    application.RegisterCliCommand(&namedTestCommand{name: "app:work"})

    recovered := func() (recovered any) {
        defer func() {
            recovered = recover()
        }()

        application.panicOnBootCollisions()

        return nil
    }()

    if nil == recovered {
        t.Fatalf("expected the aggregated report to panic")
    }

    report, isError := recovered.(error)
    if false == isError {
        t.Fatalf("expected the panic payload to be an error, got %T", recovered)
    }

    message := report.Error()
    if false == strings.Contains(message, "duplicate registrations detected at boot") {
        t.Fatalf("unexpected report message: %s", message)
    }

    if 4 != len(application.bootCollisions) {
        t.Fatalf("expected four recorded collisions, got %d", len(application.bootCollisions))
    }
}

func TestBootCollision_NoCollisionsMeansNoPanic(t *testing.T) {
    application := newCollisionTestApplication(t)

    application.RegisterService("service.test.value", stringProvider("first"), container.RegisterOptions{})

    application.panicOnBootCollisions()
}

func TestBootCollision_OriginNamesTheCallerNotTheFrameworkPlumbing(t *testing.T) {
    application := newCollisionTestApplication(t)

    application.RegisterService("service.test.value", stringProvider("first"), container.RegisterOptions{})
    application.RegisterService("service.test.value", stringProvider("second"), container.RegisterOptions{})

    if 1 != len(application.bootCollisions) {
        t.Fatalf("expected one recorded collision, got %d", len(application.bootCollisions))
    }

    if false == strings.Contains(application.bootCollisions[0].origin, "boot_collision_test.go") {
        t.Fatalf("expected the origin to name the registration call site, got %q", application.bootCollisions[0].origin)
    }
}

func TestBootCollision_ADuplicateRouteJoinsTheAggregatedReportWhileTheRecorderIsArmed(t *testing.T) {
    routeRegistry := http.NewRouteRegistry()
    router := http.NewRouterWithRouteRegistry(routeRegistry)

    application := &Application{routeRegistry: routeRegistry}
    application.armRouteCollisionRecorder()

    router.Handle("/duplicate", bootCollisionTestHandler(), http.RouteOptions{Methods: []string{nethttp.MethodGet}})
    router.Handle("/duplicate", bootCollisionTestHandler(), http.RouteOptions{Methods: []string{nethttp.MethodGet}})

    if 1 != len(application.bootCollisions) {
        t.Fatalf("expected exactly one recorded collision, got %d", len(application.bootCollisions))
    }

    if http.BootCollisionKindHttpRoute != application.bootCollisions[0].kind {
        t.Fatalf("expected the http route kind, got %q", application.bootCollisions[0].kind)
    }

    if false == strings.Contains(application.bootCollisions[0].origin, "boot_collision_test.go") {
        t.Fatalf("expected the origin to name the registration call site, got %q", application.bootCollisions[0].origin)
    }

    if 1 != len(routeRegistry.RouteDefinitions()) {
        t.Fatalf("expected the first registration to win, got %d routes", len(routeRegistry.RouteDefinitions()))
    }

    testhelper.AssertPanicsWithError(t, func() {
        application.panicOnBootCollisions()
    }, "duplicate registrations detected at boot")

    application.disarmRouteCollisionRecorder()

    testhelper.AssertPanicsWithError(t, func() {
        router.Handle("/duplicate", bootCollisionTestHandler(), http.RouteOptions{Methods: []string{nethttp.MethodGet}})
    }, "route already registered")
}

func TestDescribeCollisions_NamesTheFirstThreeAndCountsTheRest(t *testing.T) {
    if described := describeCollisions([]string{"a", "b", "c"}); "a; b; c" != described {
        t.Fatalf("unexpected description %q", described)
    }

    if described := describeCollisions([]string{"a", "b", "c", "d", "e"}); "a; b; c; and 2 more" != described {
        t.Fatalf("unexpected description %q", described)
    }
}
