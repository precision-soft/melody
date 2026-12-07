package otlp

import (
    "context"

    "go.opentelemetry.io/otel/propagation"
    sdktrace "go.opentelemetry.io/otel/sdk/trace"

    opentelemetry "github.com/precision-soft/melody/integrations/opentelemetry/v4"
    applicationcontract "github.com/precision-soft/melody/v4/application/contract"
    "github.com/precision-soft/melody/v4/container"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/container/runtime"
    "github.com/precision-soft/melody/v4/exception"
    httpcontract "github.com/precision-soft/melody/v4/http/contract"
    kernelcontract "github.com/precision-soft/melody/v4/kernel/contract"
)

/* ServiceTracerProvider is the container name the OTLP tracer provider is registered under. It is registered wrapped in a closeable handle so the application's container shutdown flushes pending spans. */
const ServiceTracerProvider = "service.opentelemetry.otlp.tracer_provider"

const defaultTracerName = "melody"

/* ModuleConfig is the plug-and-play wiring for OTLP tracing: given the collector's Endpoint, host:port without a scheme, and the exporter Config, the Module builds the TracerProvider, adds the tracing middleware and flushes on shutdown. TracerName is melody when empty and Propagator W3C TraceContext when nil, extracting from a direct peer the kernel's ForwardedHeadersPolicy trusts only. */
type ModuleConfig struct {
    Endpoint   string
    Config     Config
    TracerName string
    Propagator propagation.TextMapPropagator

    /* InboundTraceContextTrusted is the tracing middleware's TracingMiddlewareConfig.InboundTraceContextTrusted; behind a handler decorator, whose span the middleware takes as its parent, the decorator's HandlerDecoratorConfig.InboundTraceContextTrusted must be set too. */
    InboundTraceContextTrusted bool
}

func NewModule(config ModuleConfig) *Module {
    return &Module{config: config}
}

/* ModuleName is the name the module registers under, the one a boot report and a module lookup carry */
const ModuleName = "opentelemetry-otlp"

type Module struct {
    config ModuleConfig
}

func (instance *Module) Name() string {
    return ModuleName
}

func (instance *Module) Description() string {
    return "exports traces to an OTLP collector and registers the tracing middleware"
}

/* RegisterServices registers the tracer provider as a container service, built once and closed by the container's shutdown, which flushes the batch span processor. The container reaches the handle through CloseWithContext, so the flush runs under the teardown's deadline. */
func (instance *Module) RegisterServices(registrar applicationcontract.ServiceRegistrar) {
    registrar.RegisterService(
        ServiceTracerProvider,
        func(resolver containercontract.Resolver) (*TracerProviderHandle, error) {
            provider, providerErr := newTracerProvider(resolver.Runtime(), instance.config.Endpoint, instance.config.Config)
            if nil != providerErr {
                return nil, providerErr
            }

            return &TracerProviderHandle{provider: provider}, nil
        },
        container.RegisterOptions{},
    )
}

/* RegisterHttpMiddlewares resolves the tracer provider, which instantiates it so the container tracks it for shutdown, and installs the tracing middleware; the boot calls every module's RegisterServices before any module's RegisterHttpMiddlewares, so the service is registered here. */
func (instance *Module) RegisterHttpMiddlewares(kernelInstance kernelcontract.Kernel, registrar applicationcontract.HttpMiddlewareRegistrar) {
    handle := runtime.MustFromRuntime[*TracerProviderHandle](kernelInstance.BootRuntime(), ServiceTracerProvider)

    tracerName := instance.config.TracerName
    if "" == tracerName {
        tracerName = defaultTracerName
    }

    tracingMiddleware, middlewareErr := opentelemetry.NewTracingMiddleware(handle.provider.Tracer(tracerName), opentelemetry.TracingMiddlewareConfig{Propagator: instance.config.Propagator, InboundTraceContextTrusted: instance.config.InboundTraceContextTrusted})
    if nil != middlewareErr {
        exception.Panic(exception.FromError(middlewareErr))
    }

    registrar.Use(applicationcontract.MiddlewareRegistration{
        Middlewares: []httpcontract.Middleware{tracingMiddleware},
    })
}

/* TracerProviderHandle is what ServiceTracerProvider resolves to: TracerProvider answers the provider, for instrumentation outside the http middleware, and CloseWithContext is the door the container's teardown flushes it through. */
type TracerProviderHandle struct {
    provider *sdktrace.TracerProvider
}

func (instance *TracerProviderHandle) TracerProvider() *sdktrace.TracerProvider {
    return instance.provider
}

/* CloseWithContext hands the teardown's own context to the provider's Shutdown, deadline or none: a declared unlimited teardown stays unlimited. A context already spent is not handed on: the sdk's Shutdown (go.opentelemetry.io/otel/sdk trace/provider.go) latches isShutdown by compare-and-swap before its loop, returns at the loop's first ctx.Done() read with the span processors still registered, and answers nil to every later Shutdown, which would leave the provider unclosable with its batch goroutine, ticker and exporter connection running. Refusing the call keeps it closable by whatever comes next, and the container's failure map names this service either way. A remainder too small for one processor to shut down inside still latches. */
func (instance *TracerProviderHandle) CloseWithContext(closeContext context.Context) error {
    if nil != closeContext.Err() {
        return exception.NewError(
            "otlp tracer provider was not shut down: its close was reached with the deadline already spent, and a shutdown driven under one is answered by locking the provider shut with every span processor still running",
            map[string]any{"service": ServiceTracerProvider},
            closeContext.Err(),
        )
    }

    return instance.provider.Shutdown(closeContext)
}

/* the codes are declared whether or not they are written, so MELODY_BOOT_WARNINGS_IGNORED may name it in every environment the module is registered in */
func (instance *Module) RegisterBootWarnings(registrar applicationcontract.BootWarningRegistrar) {
    registrar.DeclareBootWarning(InsecureCollectorBootWarningName, applicationcontract.BootWarningConfig{})
    registrar.DeclareBootWarning(IgnoredEnvironmentBootWarningName, applicationcontract.BootWarningConfig{})

    if warning, warns := insecureCollectorWarningOf(instance.config.Endpoint, instance.config.Config); true == warns {
        registrar.AddBootWarning(warning)
    }

    if warning, warns := ignoredEnvironmentWarningOf(); true == warns {
        registrar.AddBootWarning(warning)
    }
}

var (
    _ applicationcontract.Module               = (*Module)(nil)
    _ applicationcontract.ServiceModule        = (*Module)(nil)
    _ applicationcontract.HttpMiddlewareModule = (*Module)(nil)
    _ applicationcontract.BootWarningModule    = (*Module)(nil)
)
