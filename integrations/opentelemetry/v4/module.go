package opentelemetry

import (
    nethttp "net/http"

    applicationcontract "github.com/precision-soft/melody/v4/application/contract"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/container/runtime"
    "github.com/precision-soft/melody/v4/exception"
    httpcontract "github.com/precision-soft/melody/v4/http/contract"
    kernelcontract "github.com/precision-soft/melody/v4/kernel/contract"
    securitycontract "github.com/precision-soft/melody/v4/security/contract"
)

/* DefaultMetricsRouteName names the metrics route when ModuleConfig.MetricsRouteName is left out. */
const DefaultMetricsRouteName = "melody.metrics"

/* MetricsRouteUncoveredBootWarningName is the boot warning the module writes when it registers the metrics route on a path no firewall claims and no global access rule matches, or on a path whose cover a firewall matcher that is no prefix leaves unknown; MELODY_BOOT_WARNINGS_IGNORED may name it. */
const MetricsRouteUncoveredBootWarningName = "opentelemetry.metricsRouteUncovered"

const (
    metricsRouteUncoveredMessage    = "the metrics route is decided by no access rule that names it: every client that reaches the application's http listener reads every route and its traffic; cover the path with an access rule, PUBLIC_ACCESS to keep it open on purpose"
    metricsRouteCoverUnknownMessage = "the metrics route's cover is not known at boot: a firewall whose matcher is no prefix may select it, and its access control decides it"
)

/* ServicePrometheusMetrics is the container name ModuleConfig.Prometheus is registered under. */
const ServicePrometheusMetrics = "service.opentelemetry.prometheus_metrics"

type ModuleConfig struct {
    Middlewares []httpcontract.Middleware
    /* HandlerDecorators are registered as outermost wrappers around the kernel's nethttp.Handler (Application.RegisterHttpHandlerDecorator), so short-circuited requests — security denials, listener-written responses — are traced too, and counted when the decorator was built with HandlerDecoratorConfig.Meter; build one with NewHandlerDecorator. */
    HandlerDecorators []applicationcontract.HttpHandlerDecorator
    /* Prometheus is served on MetricsPath and registered under ServicePrometheusMetrics, so the container's teardown closes it; build it with NewPrometheusMetrics. */
    Prometheus       *PrometheusMetrics
    MetricsRouteName string
    MetricsPath      string
}

func NewModule(config ModuleConfig) *Module {
    return &Module{config: config}
}

/* ModuleName is the name the module registers under, the one a boot report and a module lookup carry */
const ModuleName = "opentelemetry"

type Module struct {
    config ModuleConfig
}

func (instance *Module) Name() string {
    return ModuleName
}

func (instance *Module) Description() string {
    return "registers the tracing and metrics middlewares plus the prometheus metrics route"
}

/* a nil entry, typically a discarded constructor error, is refused at boot: a skipped one would leave the application silently uninstrumented */
func (instance *Module) RegisterHttpMiddlewares(kernelInstance kernelcontract.Kernel, registrar applicationcontract.HttpMiddlewareRegistrar) {
    for index, middleware := range instance.config.Middlewares {
        if nil == middleware {
            exception.Panic(exception.NewError("opentelemetry module received a nil middleware - a discarded constructor error leaves the app silently uninstrumented", map[string]any{"field": "ModuleConfig.Middlewares", "index": index}, nil))
        }
    }

    registrar.Use(applicationcontract.MiddlewareRegistration{Middlewares: instance.config.Middlewares})
}

func (instance *Module) RegisterHttpHandlerDecorators(kernelInstance kernelcontract.Kernel) []applicationcontract.HttpHandlerDecorator {
    decorators := make([]applicationcontract.HttpHandlerDecorator, 0, len(instance.config.HandlerDecorators))
    for index, decorator := range instance.config.HandlerDecorators {
        if nil == decorator {
            exception.Panic(exception.NewError("opentelemetry module received a nil handler decorator - a discarded constructor error leaves the app silently uninstrumented", map[string]any{"field": "ModuleConfig.HandlerDecorators", "index": index}, nil))
        }

        decorators = append(decorators, decorator)
    }

    return decorators
}

/* RegisterServices registers ModuleConfig.Prometheus, built by the application, so the container's teardown reaches its CloseWithContext. */
func (instance *Module) RegisterServices(registrar applicationcontract.ServiceRegistrar) {
    if nil == instance.config.Prometheus {
        return
    }

    prometheusMetrics := instance.config.Prometheus
    registrar.RegisterService(
        ServicePrometheusMetrics,
        func(resolver containercontract.Resolver) (*PrometheusMetrics, error) {
            return prometheusMetrics, nil
        },
        containercontract.RegisterOptions{},
    )
}

/* the code is declared whether or not the route is registered, so MELODY_BOOT_WARNINGS_IGNORED may name it in every environment */
func (instance *Module) RegisterBootWarnings(registrar applicationcontract.BootWarningRegistrar) {
    registrar.DeclareBootWarning(MetricsRouteUncoveredBootWarningName, applicationcontract.BootWarningConfig{})
}

func (instance *Module) RegisterHttpRouteBootWarnings(registrar applicationcontract.HttpRouteBootWarningRegistrar) {
    if nil == instance.config.Prometheus || "" == instance.config.MetricsPath {
        return
    }

    coverage := registrar.PathCoverage(instance.config.MetricsPath)
    if securitycontract.PathCovered == coverage.Verdict {
        return
    }

    context := map[string]any{"path": instance.config.MetricsPath, "route": instance.metricsRouteName()}
    if "" != coverage.Firewall {
        context["firewall"] = coverage.Firewall
    }

    message := metricsRouteUncoveredMessage
    if securitycontract.PathCoverageUnknown == coverage.Verdict {
        context["reach"] = "unknown"
        message = metricsRouteCoverUnknownMessage
    }

    registrar.AddBootWarning(applicationcontract.BootWarning{
        Name:    MetricsRouteUncoveredBootWarningName,
        Message: message,
        Context: context,
    })
}

func (instance *Module) metricsRouteName() string {
    if "" == instance.config.MetricsRouteName {
        return DefaultMetricsRouteName
    }

    return instance.config.MetricsRouteName
}

func (instance *Module) RegisterHttpRoutes(kernelInstance kernelcontract.Kernel) {
    hasHandler := nil != instance.config.Prometheus
    hasPath := "" != instance.config.MetricsPath

    if false == hasHandler && false == hasPath {
        if "" != instance.config.MetricsRouteName {
            exception.Panic(exception.NewError(
                "the opentelemetry module is handed a metrics route name and no metrics route",
                map[string]any{"field": "ModuleConfig.MetricsRouteName", "requires": "ModuleConfig.Prometheus and ModuleConfig.MetricsPath"},
                nil,
            ))
        }

        return
    }

    if false == hasHandler {
        exception.Panic(exception.NewError(
            "the opentelemetry module is handed a metrics path and no prometheus metrics",
            map[string]any{"field": "ModuleConfig.MetricsPath", "requires": "ModuleConfig.Prometheus"},
            nil,
        ))
    }

    if false == hasPath {
        exception.Panic(exception.NewError(
            "the opentelemetry module is handed prometheus metrics and no metrics path",
            map[string]any{"field": "ModuleConfig.Prometheus", "requires": "ModuleConfig.MetricsPath"},
            nil,
        ))
    }

    routeName := instance.metricsRouteName()

    /* the resolution builds the service, so the container tracks it for its teardown */
    prometheusMetrics := runtime.MustFromRuntime[*PrometheusMetrics](kernelInstance.BootRuntime(), ServicePrometheusMetrics)

    kernelInstance.HttpRouter().Handle(
        instance.config.MetricsPath,
        MetricsRouteHandler(prometheusMetrics.Handler()),
        httpcontract.RouteOptions{Name: routeName, Methods: []string{"GET"}},
    )
}

func MetricsRouteHandler(handler nethttp.Handler) httpcontract.Handler {
    return func(runtimeInstance containercontract.Runtime, writer nethttp.ResponseWriter, request httpcontract.Request) (httpcontract.Response, error) {
        handler.ServeHTTP(writer, request.HttpRequest())

        return nil, nil
    }
}

var (
    _ applicationcontract.Module                     = (*Module)(nil)
    _ applicationcontract.ServiceModule              = (*Module)(nil)
    _ applicationcontract.HttpMiddlewareModule       = (*Module)(nil)
    _ applicationcontract.HttpModule                 = (*Module)(nil)
    _ applicationcontract.HttpHandlerDecoratorModule = (*Module)(nil)
    _ applicationcontract.HttpRouteBootWarningModule = (*Module)(nil)
)
