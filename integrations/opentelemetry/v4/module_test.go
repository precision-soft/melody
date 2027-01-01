package opentelemetry

import (
    "context"
    "fmt"
    nethttp "net/http"
    "strings"
    "testing"

    melodyconfig "github.com/precision-soft/melody/v4/config"
    "github.com/precision-soft/melody/v4/container"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/container/runtime"

    applicationcontract "github.com/precision-soft/melody/v4/application/contract"
    "github.com/precision-soft/melody/v4/exception"
    httpcontract "github.com/precision-soft/melody/v4/http/contract"
    kernelcontract "github.com/precision-soft/melody/v4/kernel/contract"
    securitycontract "github.com/precision-soft/melody/v4/security/contract"
)

type spyHandlerDecoratorRegistrar struct {
    registrations []applicationcontract.HttpHandlerDecoratorRegistration
}

func (instance *spyHandlerDecoratorRegistrar) AddHttpHandlerDecorator(registration applicationcontract.HttpHandlerDecoratorRegistration) {
    instance.registrations = append(instance.registrations, registration)
}

type spyMiddlewareRegistrar struct {
    registrations []applicationcontract.MiddlewareRegistration
}

func (instance *spyMiddlewareRegistrar) Use(registration applicationcontract.MiddlewareRegistration) {
    instance.registrations = append(instance.registrations, registration)
}

type spyRouter struct {
    httpcontract.Router
    handled []string
}

func (instance *spyRouter) Handle(pattern string, handler httpcontract.Handler, options httpcontract.RouteOptions) {
    instance.handled = append(instance.handled, options.Name+" "+strings.Join(options.Methods, ",")+" "+pattern)
}

type spyKernel struct {
    kernelcontract.Kernel
    router           *spyRouter
    serviceContainer containercontract.Container
}

func (instance *spyKernel) BootRuntime() containercontract.Runtime {
    return runtime.NewRun(context.Background(), instance.serviceContainer.NewScope())
}

type containerServiceRegistrar struct {
    containercontract.Container
}

func (instance *containerServiceRegistrar) Environment() string {
    return melodyconfig.EnvironmentDevelopment
}

func (instance *containerServiceRegistrar) RegisterService(serviceName string, provider any, options containercontract.RegisterOptions) {
    instance.MustRegister(serviceName, provider, options)
}

func bootPrometheusModule(t *testing.T, config ModuleConfig) (*Module, *spyKernel) {
    t.Helper()

    serviceContainer := container.NewContainer(container.ContainerConfig{})
    module := NewModule(config)
    module.RegisterServices(&containerServiceRegistrar{Container: serviceContainer})

    return module, &spyKernel{router: &spyRouter{}, serviceContainer: serviceContainer}
}

func newTestPrometheusMetrics(t *testing.T) *PrometheusMetrics {
    t.Helper()

    prometheusMetrics, metricsErr := NewPrometheusMetrics(PrometheusConfig{})
    if nil != metricsErr {
        t.Fatalf("prometheus metrics: %v", metricsErr)
    }

    return prometheusMetrics
}

func (instance *spyKernel) HttpRouter() httpcontract.Router {
    return instance.router
}

func passthroughMiddleware(next httpcontract.Handler) httpcontract.Handler {
    return next
}

func TestModule_NameAndDescription(t *testing.T) {
    module := NewModule(ModuleConfig{})

    if "opentelemetry" != module.Name() {
        t.Fatalf("Name() = %q, want %q", module.Name(), "opentelemetry")
    }

    if "" == module.Description() {
        t.Fatal("Description() must not be empty")
    }
}

func TestModule_RegisterHttpMiddlewaresInstallsTheConfiguredMiddlewaresInOneRegistration(t *testing.T) {
    registrar := &spyMiddlewareRegistrar{}

    NewModule(ModuleConfig{
        Middlewares: []httpcontract.Middleware{passthroughMiddleware, passthroughMiddleware},
    }).RegisterHttpMiddlewares(nil, registrar)

    if 1 != len(registrar.registrations) || 2 != len(registrar.registrations[0].Middlewares) || 0 != registrar.registrations[0].Priority {
        t.Fatalf("expected one registration carrying the two configured middlewares at the default priority, got %+v", registrar.registrations)
    }
}

func TestModule_RegisterHttpMiddlewaresRefusesANilEntryAtBoot(t *testing.T) {
    registrar := &spyMiddlewareRegistrar{}

    defer func() {
        recoveredErr, isError := recover().(error)
        if false == isError || false == strings.Contains(recoveredErr.Error(), "opentelemetry module received a nil middleware") {
            t.Fatalf("expected a nil middleware entry to be refused at boot instead of silently disarming instrumentation, got %v", recoveredErr)
        }

        logContext := exception.LogContext(recoveredErr, exception.LogContextOptions{})
        if "ModuleConfig.Middlewares" != logContext["field"] || 1 != logContext["index"] {
            t.Fatalf("expected the refusal to name the field and the entry's index, got %v", logContext)
        }

        if 0 != len(registrar.registrations) {
            t.Fatalf("expected nothing registered before the refusal, got %+v", registrar.registrations)
        }
    }()

    NewModule(ModuleConfig{
        Middlewares: []httpcontract.Middleware{passthroughMiddleware, nil, passthroughMiddleware},
    }).RegisterHttpMiddlewares(nil, registrar)
}

func TestModule_RegisterHttpHandlerDecoratorsRefusesANilEntryAtBoot(t *testing.T) {
    defer func() {
        if nil == recover() {
            t.Fatal("expected a nil handler decorator entry to be refused at boot instead of silently disarming instrumentation")
        }
    }()

    registrar := &spyHandlerDecoratorRegistrar{}

    defer func() {
        if 0 != len(registrar.registrations) {
            t.Fatalf("expected no decorator registered before the nil entry was refused, got %d", len(registrar.registrations))
        }
    }()

    NewModule(ModuleConfig{
        HandlerDecorators: []applicationcontract.HttpHandlerDecorator{func(next nethttp.Handler) nethttp.Handler { return next }, nil},
    }).RegisterHttpHandlerDecorators(nil, registrar)
}

func TestModule_RegisterHttpHandlerDecoratorsAddsEachDecoratorInOrder(t *testing.T) {
    registrar := &spyHandlerDecoratorRegistrar{}
    order := make([]string, 0, 2)

    NewModule(ModuleConfig{
        HandlerDecorators: []applicationcontract.HttpHandlerDecorator{
            func(next nethttp.Handler) nethttp.Handler { order = append(order, "first"); return next },
            func(next nethttp.Handler) nethttp.Handler { order = append(order, "second"); return next },
        },
    }).RegisterHttpHandlerDecorators(nil, registrar)

    for _, registration := range registrar.registrations {
        registration.Decorator(nil)
    }

    if 2 != len(order) || "first" != order[0] || "second" != order[1] {
        t.Fatalf("expected both decorators added in order, got %v", order)
    }
}

func TestModule_RegisterHttpRoutesWithNeitherHandlerNorPathRegistersNothing(t *testing.T) {
    kernel := &spyKernel{router: &spyRouter{}}

    NewModule(ModuleConfig{}).RegisterHttpRoutes(kernel)
    if 0 != len(kernel.router.handled) {
        t.Fatalf("expected no route, got %v", kernel.router.handled)
    }
}

func TestModule_RegisterHttpRoutesRefusesAHalfDeclaredMetricsRouteNamingTheField(t *testing.T) {
    for _, testCase := range []struct {
        name   string
        config ModuleConfig
        field  string
    }{
        {"a path with no handler", ModuleConfig{MetricsPath: "/metrics"}, "ModuleConfig.MetricsPath"},
        {"prometheus metrics with no path", ModuleConfig{Prometheus: &PrometheusMetrics{}}, "ModuleConfig.Prometheus"},
        {"a route name with neither", ModuleConfig{MetricsRouteName: "metrics"}, "ModuleConfig.MetricsRouteName"},
    } {
        t.Run(testCase.name, func(t *testing.T) {
            kernel := &spyKernel{router: &spyRouter{}}

            defer func() {
                recoveredErr, isError := recover().(error)
                if false == isError {
                    t.Fatalf("expected %s to be refused at boot", testCase.name)
                }

                if testCase.field != exception.LogContext(recoveredErr, exception.LogContextOptions{})["field"] {
                    t.Fatalf("expected the refusal to name %s, got %v", testCase.field, exception.LogContext(recoveredErr, exception.LogContextOptions{}))
                }

                if 0 != len(kernel.router.handled) {
                    t.Fatalf("expected no route, got %v", kernel.router.handled)
                }
            }()

            NewModule(testCase.config).RegisterHttpRoutes(kernel)
        })
    }
}

func TestModule_RegisterHttpRoutesUsesDefaultName(t *testing.T) {
    module, kernel := bootPrometheusModule(t, ModuleConfig{
        Prometheus:  newTestPrometheusMetrics(t),
        MetricsPath: "/metrics",
    })
    module.RegisterHttpRoutes(kernel)

    if 1 != len(kernel.router.handled) {
        t.Fatalf("expected one route, got %v", kernel.router.handled)
    }
    if DefaultMetricsRouteName+" GET /metrics" != kernel.router.handled[0] {
        t.Fatalf("expected the default metrics route, got %q", kernel.router.handled[0])
    }
}

func TestModule_RegisterHttpRoutesHonoursCustomName(t *testing.T) {
    module, kernel := bootPrometheusModule(t, ModuleConfig{
        Prometheus:       newTestPrometheusMetrics(t),
        MetricsPath:      "/metrics",
        MetricsRouteName: "custom.metrics",
    })
    module.RegisterHttpRoutes(kernel)

    if 1 != len(kernel.router.handled) || "custom.metrics GET /metrics" != kernel.router.handled[0] {
        t.Fatalf("expected the custom metrics route, got %v", kernel.router.handled)
    }
}

func TestModule_PrometheusIsRegisteredAndTheContainersCloseClosesIt(t *testing.T) {
    prometheusMetrics := newTestPrometheusMetrics(t)
    module, kernel := bootPrometheusModule(t, ModuleConfig{Prometheus: prometheusMetrics, MetricsPath: "/metrics"})
    module.RegisterHttpRoutes(kernel)

    if closeErr := kernel.serviceContainer.CloseWithContext(context.Background()); nil != closeErr {
        t.Fatalf("container close: %v", closeErr)
    }

    if false == prometheusMetrics.closed {
        t.Fatal("expected the container's close to close the prometheus metrics")
    }
}

type spyBootWarningRegistrar struct {
    declared []string
}

func (instance *spyBootWarningRegistrar) DeclareBootWarning(name string, config applicationcontract.BootWarningConfig) {
    instance.declared = append(instance.declared, name)
}

func (instance *spyBootWarningRegistrar) AddBootWarning(warning applicationcontract.BootWarning) {
    panic("RegisterBootWarnings adds no warning")
}

type spyRouteBootWarningRegistrar struct {
    coverage securitycontract.PathCoverage
    asked    []string
    warnings []applicationcontract.BootWarning
}

func (instance *spyRouteBootWarningRegistrar) AddBootWarning(warning applicationcontract.BootWarning) {
    instance.warnings = append(instance.warnings, warning)
}

func (instance *spyRouteBootWarningRegistrar) PathCoverage(path string) securitycontract.PathCoverage {
    instance.asked = append(instance.asked, path)

    return instance.coverage
}

func TestModule_RegisterBootWarningsDeclaresTheUncoveredRouteCodeWithOrWithoutARoute(t *testing.T) {
    for _, config := range []ModuleConfig{{}, {Prometheus: newTestPrometheusMetrics(t), MetricsPath: "/metrics"}} {
        registrar := &spyBootWarningRegistrar{}
        NewModule(config).RegisterBootWarnings(registrar)

        if 1 != len(registrar.declared) || BootWarningNameMetricsRouteUncovered != registrar.declared[0] {
            t.Fatalf("expected the code %q declared once, got %v", BootWarningNameMetricsRouteUncovered, registrar.declared)
        }
    }
}

func TestModule_RegisterHttpRouteBootWarningsWarnsOnlyForARegisteredRouteNoConfigurationCovers(t *testing.T) {
    prometheusMetrics := newTestPrometheusMetrics(t)
    routed := ModuleConfig{Prometheus: prometheusMetrics, MetricsPath: "/internal/metrics", MetricsRouteName: "ops.metrics"}
    uncovered := securitycontract.PathCoverage{Verdict: securitycontract.PathUncovered}

    cases := []struct {
        name     string
        config   ModuleConfig
        coverage securitycontract.PathCoverage
        context  map[string]any
        message  string
    }{
        {"no route", ModuleConfig{}, uncovered, nil, ""},
        {"a covered route", routed, securitycontract.PathCoverage{Verdict: securitycontract.PathCovered, Firewall: "ops", RuleMatched: true}, nil, ""},
        {"an uncovered route", routed, uncovered, map[string]any{"path": "/internal/metrics", "route": "ops.metrics"}, metricsRouteUncoveredMessage},
        {"an uncovered route under the default name", ModuleConfig{Prometheus: prometheusMetrics, MetricsPath: "/metrics"}, uncovered, map[string]any{"path": "/metrics", "route": DefaultMetricsRouteName}, metricsRouteUncoveredMessage},
        {"a route behind a firewall's public fallback", routed, securitycontract.PathCoverage{Verdict: securitycontract.PathUncovered, Firewall: "main", RuleMatched: true, RulePublicAccess: true}, map[string]any{"path": "/internal/metrics", "route": "ops.metrics", "firewall": "main"}, metricsRouteUncoveredMessage},
        {"a route whose cover is unknown", routed, securitycontract.PathCoverage{Verdict: securitycontract.PathCoverageUnknown, Firewall: "hosts"}, map[string]any{"path": "/internal/metrics", "route": "ops.metrics", "reach": "unknown", "firewall": "hosts"}, metricsRouteCoverUnknownMessage},
    }

    for _, testCase := range cases {
        registrar := &spyRouteBootWarningRegistrar{coverage: testCase.coverage}
        NewModule(testCase.config).RegisterHttpRouteBootWarnings(registrar)

        if nil == testCase.context {
            if 0 != len(registrar.warnings) {
                t.Fatalf("%s: expected no warning, got %v", testCase.name, registrar.warnings)
            }

            continue
        }

        if 1 != len(registrar.asked) || testCase.config.MetricsPath != registrar.asked[0] {
            t.Fatalf("%s: expected the coverage of the metrics path asked once, got %v", testCase.name, registrar.asked)
        }

        if 1 != len(registrar.warnings) || BootWarningNameMetricsRouteUncovered != registrar.warnings[0].Name || testCase.message != registrar.warnings[0].Message {
            t.Fatalf("%s: expected one warning under %q saying %q, got %v", testCase.name, BootWarningNameMetricsRouteUncovered, testCase.message, registrar.warnings)
        }

        if fmt.Sprint(testCase.context) != fmt.Sprint(registrar.warnings[0].Context) {
            t.Fatalf("%s: expected context %v, got %v", testCase.name, testCase.context, registrar.warnings[0].Context)
        }
    }
}

func TestModule_NameIsTheExportedModuleName(t *testing.T) {
    if "opentelemetry" != ModuleName || ModuleName != (&Module{}).Name() {
        t.Fatalf("expected the module named by ModuleName, got %q", (&Module{}).Name())
    }
}
