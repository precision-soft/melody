package otlp

import (
    "context"
    "fmt"
    nethttp "net/http"
    "net/http/httptest"
    "os"
    "reflect"
    "strings"
    "testing"
    "time"

    applicationcontract "github.com/precision-soft/melody/v4/application/contract"
    melodyconfig "github.com/precision-soft/melody/v4/config"
    "github.com/precision-soft/melody/v4/container"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/container/runtime"
    "github.com/precision-soft/melody/v4/exception"
    melodyhttp "github.com/precision-soft/melody/v4/http"
    httpcontract "github.com/precision-soft/melody/v4/http/contract"
    kernelcontract "github.com/precision-soft/melody/v4/kernel/contract"
    sdktrace "go.opentelemetry.io/otel/sdk/trace"
    "go.opentelemetry.io/otel/sdk/trace/tracetest"
)

type moduleSpyRegistrar struct {
    names     []string
    providers []any
}

func (instance *moduleSpyRegistrar) Environment() string {
    return melodyconfig.EnvironmentDevelopment
}

func (instance *moduleSpyRegistrar) RegisterService(serviceName string, provider any, options containercontract.RegisterOptions) {
    instance.names = append(instance.names, serviceName)
    instance.providers = append(instance.providers, provider)
}

func (instance *moduleSpyRegistrar) Register(serviceName string, provider any, options containercontract.RegisterOptions) error {
    instance.RegisterService(serviceName, provider, options)

    return nil
}

func (instance *moduleSpyRegistrar) MustRegister(serviceName string, provider any, options containercontract.RegisterOptions) {
    instance.RegisterService(serviceName, provider, options)
}

func TestServiceTracerProvider_IsTheNameTheModuleRegistersUnder(t *testing.T) {
    if "service.opentelemetry.otlp.tracer_provider" != ServiceTracerProvider {
        t.Fatalf("expected the registered service name, got %q", ServiceTracerProvider)
    }

    registrar := &moduleSpyRegistrar{}
    NewModule(ModuleConfig{}).RegisterServices(registrar)

    if 1 != len(registrar.names) || ServiceTracerProvider != registrar.names[0] {
        t.Fatalf("expected the provider to be registered under %q, got %v", ServiceTracerProvider, registrar.names)
    }
}

type spyBootWarningRegistrar struct {
    declared []string
    warnings []applicationcontract.BootWarning
}

func (instance *spyBootWarningRegistrar) DeclareBootWarning(name string, config applicationcontract.BootWarningConfig) {
    instance.declared = append(instance.declared, name)
}

func (instance *spyBootWarningRegistrar) AddBootWarning(warning applicationcontract.BootWarning) {
    instance.warnings = append(instance.warnings, warning)
}

func TestModule_RegisterBootWarningsDeclaresTheCodeAndAddsTheWarningForAnInsecureCollectorOffThisMachine(t *testing.T) {
    for _, testCase := range []struct {
        endpoint string
        insecure bool
        expected int
    }{
        {"otel-collector:4317", true, 1},
        {"otel-collector:4317", false, 0},
        {"localhost:4317", true, 0},
    } {
        registrar := &spyBootWarningRegistrar{}
        NewModule(ModuleConfig{Endpoint: testCase.endpoint, Config: Config{Insecure: testCase.insecure}}).RegisterBootWarnings(registrar)

        if 2 != len(registrar.declared) || BootWarningNameInsecureCollector != registrar.declared[0] || BootWarningNameIgnoredEnvironment != registrar.declared[1] {
            t.Fatalf("%q: expected the code declared, got %v", testCase.endpoint, registrar.declared)
        }

        if testCase.expected != len(registrar.warnings) {
            t.Fatalf("%q insecure=%v: expected %d warnings, got %v", testCase.endpoint, testCase.insecure, testCase.expected, registrar.warnings)
        }
    }
}

func TestModule_RegisterBootWarningsNamesTheIgnoredEnvironmentKeysWithoutTheirValues(t *testing.T) {
    t.Setenv("OTEL_EXPORTER_OTLP_HEADERS", "authorization=secret")
    t.Setenv("OTEL_EXPORTER_OTLP_TRACES_INSECURE", "true")

    registrar := &spyBootWarningRegistrar{}
    NewModule(ModuleConfig{Endpoint: "otel-collector:4317"}).RegisterBootWarnings(registrar)

    if 1 != len(registrar.warnings) || BootWarningNameIgnoredEnvironment != registrar.warnings[0].Name {
        t.Fatalf("expected the ignored environment warning, got %v", registrar.warnings)
    }

    rendered := fmt.Sprint(registrar.warnings[0].Context)
    if false == strings.Contains(rendered, "OTEL_EXPORTER_OTLP_HEADERS") || false == strings.Contains(rendered, "OTEL_EXPORTER_OTLP_TRACES_INSECURE") || true == strings.Contains(rendered, "secret") {
        t.Fatalf("expected the keys named without their values, got %s", rendered)
    }
}

func TestModule_RegisterBootWarningsLeavesOutAKeySetEmpty(t *testing.T) {
    t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "")
    t.Setenv("OTEL_SERVICE_NAME", " ")
    t.Setenv("OTEL_EXPORTER_OTLP_HEADERS", "authorization=secret")

    registrar := &spyBootWarningRegistrar{}
    NewModule(ModuleConfig{Endpoint: "otel-collector:4317"}).RegisterBootWarnings(registrar)

    if 1 != len(registrar.warnings) {
        t.Fatalf("expected the ignored environment warning, got %v", registrar.warnings)
    }

    rendered := fmt.Sprint(registrar.warnings[0].Context)
    if true == strings.Contains(rendered, "OTEL_EXPORTER_OTLP_ENDPOINT") || true == strings.Contains(rendered, "OTEL_SERVICE_NAME") || false == strings.Contains(rendered, "OTEL_EXPORTER_OTLP_HEADERS") {
        t.Fatalf("expected a key set empty, which the sdk reads as unset, left out, got %s", rendered)
    }
}

func TestModule_RegisterBootWarningsNamesTheProtocolKeysConfigOverrides(t *testing.T) {
    t.Setenv("OTEL_EXPORTER_OTLP_PROTOCOL", "http/protobuf")
    t.Setenv("OTEL_EXPORTER_OTLP_TRACES_PROTOCOL", "http/protobuf")

    registrar := &spyBootWarningRegistrar{}
    NewModule(ModuleConfig{Endpoint: "otel-collector:4317"}).RegisterBootWarnings(registrar)

    if 1 != len(registrar.warnings) || BootWarningNameIgnoredEnvironment != registrar.warnings[0].Name {
        t.Fatalf("expected the ignored environment warning, got %v", registrar.warnings)
    }

    rendered := fmt.Sprint(registrar.warnings[0].Context)
    for _, key := range []string{"OTEL_EXPORTER_OTLP_PROTOCOL", "OTEL_EXPORTER_OTLP_TRACES_PROTOCOL"} {
        if false == strings.Contains(rendered, key) {
            t.Fatalf("expected %s named, got %s", key, rendered)
        }
    }
}

func TestModule_RegisterBootWarningsNamesTheSamplerAndBatchDelayKeysConfigOverrides(t *testing.T) {
    t.Setenv("OTEL_TRACES_SAMPLER", "traceidratio")
    t.Setenv("OTEL_TRACES_SAMPLER_ARG", "0.1")
    t.Setenv("OTEL_BSP_SCHEDULE_DELAY", "10000")

    registrar := &spyBootWarningRegistrar{}
    NewModule(ModuleConfig{Endpoint: "otel-collector:4317"}).RegisterBootWarnings(registrar)

    if 1 != len(registrar.warnings) || BootWarningNameIgnoredEnvironment != registrar.warnings[0].Name {
        t.Fatalf("expected the ignored environment warning, got %v", registrar.warnings)
    }

    rendered := fmt.Sprint(registrar.warnings[0].Context)
    for _, key := range []string{"OTEL_TRACES_SAMPLER", "OTEL_TRACES_SAMPLER_ARG", "OTEL_BSP_SCHEDULE_DELAY"} {
        if false == strings.Contains(rendered, key) {
            t.Fatalf("expected %s named, got %s", key, rendered)
        }
    }
}

func TestModule_RegisterBootWarningsNamesTheServiceKeysConfigOverrides(t *testing.T) {
    t.Setenv("OTEL_SERVICE_NAME", "billing")
    t.Setenv("OTEL_RESOURCE_ATTRIBUTES", "deployment.environment=prod, service.version=1.2.3")

    registrar := &spyBootWarningRegistrar{}
    NewModule(ModuleConfig{Endpoint: "otel-collector:4317"}).RegisterBootWarnings(registrar)

    if 1 != len(registrar.warnings) || BootWarningNameIgnoredEnvironment != registrar.warnings[0].Name {
        t.Fatalf("expected the ignored environment warning, got %v", registrar.warnings)
    }

    rendered := fmt.Sprint(registrar.warnings[0].Context)
    if false == strings.Contains(rendered, "OTEL_SERVICE_NAME") || false == strings.Contains(rendered, "OTEL_RESOURCE_ATTRIBUTES") || true == strings.Contains(rendered, "billing") {
        t.Fatalf("expected both keys named without their values, got %s", rendered)
    }

    t.Setenv("OTEL_SERVICE_NAME", "")
    os.Unsetenv("OTEL_SERVICE_NAME")
    t.Setenv("OTEL_RESOURCE_ATTRIBUTES", "deployment.environment=prod")

    registrar = &spyBootWarningRegistrar{}
    NewModule(ModuleConfig{Endpoint: "otel-collector:4317"}).RegisterBootWarnings(registrar)
    if 0 != len(registrar.warnings) {
        t.Fatalf("expected no warning for resource attributes naming no service, got %v", registrar.warnings)
    }
}

func TestTracerProviderHandle_AnswersTheProviderItWraps(t *testing.T) {
    provider := sdktrace.NewTracerProvider()
    if handle := (&TracerProviderHandle{provider: provider}); provider != handle.TracerProvider() {
        t.Fatalf("expected the wrapped provider")
    }
}

func TestModule_NamesAndDescribesItself(t *testing.T) {
    moduleInstance := NewModule(ModuleConfig{})

    if "opentelemetry.otlp" != moduleInstance.Name() {
        t.Fatalf("expected the module name, got %q", moduleInstance.Name())
    }

    if false == strings.Contains(moduleInstance.Description(), "OTLP") {
        t.Fatalf("expected the description to name what it does, got %q", moduleInstance.Description())
    }
}

func TestModule_RegisterServicesDoesNotBuildTheExporter(t *testing.T) {
    registrar := &moduleSpyRegistrar{}

    NewModule(ModuleConfig{Endpoint: ""}).RegisterServices(registrar)

    if 1 != len(registrar.names) {
        t.Fatalf("expected the registration to be recorded without building anything, got %v", registrar.names)
    }
}

func TestProviderHandle_ClosesTheTracerProviderItWraps(t *testing.T) {
    provider := sdktrace.NewTracerProvider()

    handle := &TracerProviderHandle{provider: provider}

    if closeErr := handle.CloseWithContext(t.Context()); nil != closeErr {
        t.Fatalf("unexpected close error: %v", closeErr)
    }

    if closeErr := handle.CloseWithContext(t.Context()); nil != closeErr {
        t.Fatalf("unexpected error on a second close: %v", closeErr)
    }
}

type recordingSpanProcessor struct {
    shutdownCalls    int
    shutdownDeadline time.Time
    shutdownBounded  bool
}

func (instance *recordingSpanProcessor) OnStart(parentContext context.Context, span sdktrace.ReadWriteSpan) {
}

func (instance *recordingSpanProcessor) OnEnd(span sdktrace.ReadOnlySpan) {
}

func (instance *recordingSpanProcessor) Shutdown(shutdownContext context.Context) error {
    instance.shutdownCalls = instance.shutdownCalls + 1
    instance.shutdownDeadline, instance.shutdownBounded = shutdownContext.Deadline()

    return nil
}

func (instance *recordingSpanProcessor) ForceFlush(flushContext context.Context) error {
    return nil
}

func TestProviderHandle_ASpentDeadlineIsRefusedRatherThanLockingTheProviderShut(t *testing.T) {
    processor := &recordingSpanProcessor{}
    handle := &TracerProviderHandle{provider: sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(processor))}

    spentContext, cancelSpent := context.WithTimeout(context.Background(), time.Nanosecond)
    defer cancelSpent()

    time.Sleep(5 * time.Millisecond)

    closeErr := handle.CloseWithContext(spentContext)
    if nil == closeErr {
        t.Fatalf("a close reached with a spent deadline reported success")
    }

    if 0 != processor.shutdownCalls {
        t.Fatalf("the span processor was shut down %d times under a spent deadline, wanted none", processor.shutdownCalls)
    }

    if closeErr := handle.CloseWithContext(context.Background()); nil != closeErr {
        t.Fatalf("the provider was left unclosable by the refused close: %v", closeErr)
    }

    if 1 != processor.shutdownCalls {
        t.Fatalf("the second close reached the span processor %d times, wanted once: the refused close had locked the provider shut", processor.shutdownCalls)
    }

    if false == strings.Contains(closeErr.Error(), "was not shut down") {
        t.Fatalf("expected the refusal to say the provider was not shut down, got %q", closeErr.Error())
    }
}

func TestProviderHandle_ADeclaredDeadlineIsHandedOnUntouched(t *testing.T) {
    processor := &recordingSpanProcessor{}
    handle := &TracerProviderHandle{provider: sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(processor))}

    declaredContext, cancelDeclared := context.WithTimeout(context.Background(), 90*time.Millisecond)
    defer cancelDeclared()

    declaredDeadline, _ := declaredContext.Deadline()

    if closeErr := handle.CloseWithContext(declaredContext); nil != closeErr {
        t.Fatalf("unexpected close error: %v", closeErr)
    }

    if false == processor.shutdownDeadline.Equal(declaredDeadline) {
        t.Fatalf("the declared deadline %s reached the span processor as %s", declaredDeadline, processor.shutdownDeadline)
    }
}

var _ sdktrace.SpanProcessor = (*recordingSpanProcessor)(nil)

var _ applicationcontract.ServiceRegistrar = (*moduleSpyRegistrar)(nil)

type otlpSpyKernel struct {
    kernelcontract.Kernel
    serviceContainer containercontract.Container
    bootRuntime      containercontract.Runtime
}

func (instance *otlpSpyKernel) BootRuntime() containercontract.Runtime {
    if nil == instance.bootRuntime {
        instance.bootRuntime, _ = runtime.NewBoot(context.Background(), instance.serviceContainer)
    }

    return instance.bootRuntime
}

func (instance *otlpSpyKernel) ServiceContainer() containercontract.Container {
    return instance.serviceContainer
}

type otlpSpyMiddlewareRegistrar struct {
    registrations []applicationcontract.MiddlewareRegistration
}

func (instance *otlpSpyMiddlewareRegistrar) Use(registration applicationcontract.MiddlewareRegistration) {
    instance.registrations = append(instance.registrations, registration)
}

func TestModule_RegisterHttpMiddlewaresInstallsTheTracingMiddleware(t *testing.T) {
    serviceContainer := container.NewContainer(container.ContainerConfig{})
    serviceContainer.MustRegister(
        ServiceTracerProvider,
        func(resolver containercontract.Resolver) (*TracerProviderHandle, error) {
            return &TracerProviderHandle{provider: sdktrace.NewTracerProvider()}, nil
        },
        containercontract.RegisterOptions{},
    )

    registrar := &otlpSpyMiddlewareRegistrar{}
    NewModule(ModuleConfig{}).RegisterHttpMiddlewares(&otlpSpyKernel{serviceContainer: serviceContainer}, registrar)

    if 1 != len(registrar.registrations) || 1 != len(registrar.registrations[0].Middlewares) || nil == registrar.registrations[0].Middlewares[0] {
        t.Fatalf("expected one registration carrying the tracing middleware, got %+v", registrar.registrations)
    }

    if closeErr := serviceContainer.CloseWithContext(context.Background()); nil != closeErr {
        t.Fatalf("unexpected close error: %v", closeErr)
    }
}


func TestProviderHandle_ACloseWithoutADeadlineHandsShutdownNoDeadline(t *testing.T) {
    processor := &recordingSpanProcessor{}
    handle := &TracerProviderHandle{provider: sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(processor))}

    if closeErr := handle.CloseWithContext(context.Background()); nil != closeErr {
        t.Fatalf("unexpected close error: %v", closeErr)
    }

    if true == processor.shutdownBounded {
        t.Fatalf("expected a close with no deadline to hand the span processor none, got one at %s", processor.shutdownDeadline)
    }
}

func (instance *moduleSpyRegistrar) ReservePhaseService(serviceName string, kind containercontract.Kind) error {
    return nil
}

func (instance *moduleSpyRegistrar) ReservePhaseServiceType(serviceName string, serviceType reflect.Type) error {
    return nil
}

func TestModule_RegisterHttpMiddlewaresBuildsTheProviderUnderTheBootRuntime(t *testing.T) {
    serviceContainer := container.NewContainer(container.ContainerConfig{})
    seenKind := containercontract.KindUnspecified
    serviceContainer.MustRegister(
        ServiceTracerProvider,
        func(resolver containercontract.Resolver) (*TracerProviderHandle, error) {
            seenKind = resolver.Runtime().Kind()

            return &TracerProviderHandle{provider: sdktrace.NewTracerProvider()}, nil
        },
        containercontract.RegisterOptions{},
    )

    NewModule(ModuleConfig{}).RegisterHttpMiddlewares(&otlpSpyKernel{serviceContainer: serviceContainer}, &otlpSpyMiddlewareRegistrar{})

    if containercontract.KindBoot != seenKind {
        t.Fatalf("expected the tracer provider built under the boot runtime, got %s", seenKind)
    }

    _ = serviceContainer.CloseWithContext(context.Background())
}

func TestModule_TheModulesProviderBuildsUnderTheRuntimeItIsResolvedThrough(t *testing.T) {
    serviceContainer := container.NewContainer(container.ContainerConfig{})
    registrar := &containerServiceRegistrar{Container: serviceContainer}
    NewModule(ModuleConfig{Endpoint: "collector:4317"}).RegisterServices(registrar)

    doneContext, cancel := context.WithCancel(context.Background())
    cancel()

    bootRuntime, finish := runtime.NewBoot(doneContext, serviceContainer)
    defer func() {
        _ = finish()
    }()

    _, resolveErr := bootRuntime.Scope().Get(bootRuntime.Context(), ServiceTracerProvider)
    if nil == resolveErr || false == strings.Contains(strings.Join(exception.BuildCauseChain(resolveErr, 8), " "), "before the otlp exporter is dialled") {
        t.Fatalf("expected the module's provider to dial under the resolving runtime and refuse its done context, got %v", resolveErr)
    }
}

type containerServiceRegistrar struct {
    containercontract.Container
}

func (instance *containerServiceRegistrar) Environment() string {
    return melodyconfig.EnvironmentDevelopment
}

func (instance *containerServiceRegistrar) RegisterService(serviceName string, provider any, options containercontract.RegisterOptions) {
    instance.Container.MustRegister(serviceName, provider, options)
}

func TestModule_TheTracingMiddlewareTakesTheInboundTraceContextDoor(t *testing.T) {
    for _, trusted := range []bool{false, true} {
        recorder := tracetest.NewSpanRecorder()
        serviceContainer := container.NewContainer(container.ContainerConfig{})
        serviceContainer.MustRegister(
            ServiceTracerProvider,
            func(resolver containercontract.Resolver) (*TracerProviderHandle, error) {
                return &TracerProviderHandle{provider: sdktrace.NewTracerProvider(sdktrace.WithSampler(sdktrace.ParentBased(sdktrace.NeverSample())), sdktrace.WithSpanProcessor(recorder))}, nil
            },
            containercontract.RegisterOptions{},
        )

        registrar := &otlpSpyMiddlewareRegistrar{}
        NewModule(ModuleConfig{InboundTraceContextTrusted: trusted}).RegisterHttpMiddlewares(&otlpSpyKernel{serviceContainer: serviceContainer}, registrar)

        httpRequest := httptest.NewRequest(nethttp.MethodGet, "/orders/42", nil)
        httpRequest.Header.Set("traceparent", "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01")
        runtimeInstance := runtime.NewRequest(context.Background(), serviceContainer.NewScope())
        request := melodyhttp.NewRequest(httpRequest, runtimeInstance, melodyhttp.RequestConfig{})

        handler := registrar.registrations[0].Middlewares[0](func(_ containercontract.Runtime, _ nethttp.ResponseWriter, _ httpcontract.Request) (httpcontract.Response, error) {
            return melodyhttp.TextResponse(nethttp.StatusOK, "ok"), nil
        })
        if _, handlerErr := handler(runtimeInstance, httptest.NewRecorder(), request); nil != handlerErr {
            t.Fatalf("handler: %v", handlerErr)
        }

        if expected := map[bool]int{false: 0, true: 1}[trusted]; expected != len(recorder.Ended()) {
            t.Fatalf("door %v: expected %d sampled spans, got %d", trusted, expected, len(recorder.Ended()))
        }

        _ = serviceContainer.CloseWithContext(context.Background())
    }
}

func TestModule_NameIsTheExportedModuleName(t *testing.T) {
    if "opentelemetry.otlp" != ModuleName || ModuleName != (&Module{}).Name() {
        t.Fatalf("expected the module named by ModuleName, got %q", (&Module{}).Name())
    }
}

func TestTracerProviderHandle_ANilCloseContextClosesWithoutADeadline(t *testing.T) {
    handle := &TracerProviderHandle{provider: sdktrace.NewTracerProvider()}

    if closeErr := handle.CloseWithContext(nil); nil != closeErr {
        t.Fatalf("expected a nil close context read as one without a deadline, got %v", closeErr)
    }
}
