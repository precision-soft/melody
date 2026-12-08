package otlp

import (
    "context"
    "fmt"
    "net/url"
    "strings"
    "time"

    "go.opentelemetry.io/otel/attribute"
    "go.opentelemetry.io/otel/exporters/otlp/otlptrace"
    "go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracegrpc"
    "go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
    "go.opentelemetry.io/otel/sdk/resource"
    sdktrace "go.opentelemetry.io/otel/sdk/trace"
    "google.golang.org/grpc"
    "google.golang.org/grpc/credentials/insecure"

    "github.com/precision-soft/melody/v4/bound"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
)

const (
    /* ProtocolGrpc and ProtocolHttp select the OTLP transport; grpc (default) talks to the collector's 4317 receiver, http/protobuf to 4318. */
    ProtocolGrpc = "grpc"
    ProtocolHttp = "http"
)

const defaultHttpTracesPath = "/v1/traces"

var batchTimeoutRule = bound.Rule[time.Duration]{
    Name:    "Config.BatchTimeout",
    Default: 5 * time.Second,
    Minimum: bound.TimeoutMinimum,
}

/* Config describes how to export spans to an OTLP collector; the collector's endpoint is NewTracerProvider's argument. Protocol is grpc when empty; ServiceName is melody when empty; Sampling samples every trace when left out; Headers are the only headers the exporter sends and Insecure alone chooses plain text over tls, the exporter's OTEL_EXPORTER_OTLP_* endpoint, insecure and headers keys, OTEL_TRACES_SAMPLER(_ARG) and OTEL_BSP_SCHEDULE_DELAY ignored under IgnoredEnvironmentBootWarningName. BatchTimeout is the batch span processor's flush interval: 5s by default, at least 1ms, unlimited refused, since an unflushed batch is never exported. */
type Config struct {
    Protocol       string
    ServiceName    string
    ServiceVersion string
    Sampling       Sampling
    Headers        map[string]string
    Insecure       bool
    BatchTimeout   bound.Duration
}

/* String and Format keep Headers out of every rendering fmt routes through this value's methods, Headers reduced to its count, since it is an exported field that carries the collector auth token. Format answers %#v and the numeric verbs too, and value receivers make a Config and a pointer to it redact alike. %p and %w never reach Format, and a Config held in an unexported field of another struct is walked by reflection with no method called. */
func (instance Config) String() string {
    return fmt.Sprintf(
        "otlp.Config{Protocol:%q, ServiceName:%q, ServiceVersion:%q, Sampling:%v, Insecure:%v, BatchTimeout:%v, Headers:[redacted %d]}",
        instance.Protocol,
        instance.ServiceName,
        instance.ServiceVersion,
        instance.Sampling.String(),
        instance.Insecure,
        instance.BatchTimeout.String(),
        len(instance.Headers),
    )
}

func (instance Config) Format(state fmt.State, verb rune) {
    _, _ = state.Write([]byte(instance.String()))
}

/* NewTracerProvider builds a batching TracerProvider wired to an OTLP exporter of endpoint, host:port without a scheme, for example "otel-collector:4317", under the runtime's context; a nil runtime, a runtime whose context is already done, an empty endpoint, a sampling or a batch timeout outside its rule is answered as the error, naming the field. The caller owns its lifecycle and runs Shutdown on exit to flush pending spans; the Module in this package does so by registering it as a container-managed service. An Insecure export to a collector off this machine is written in the runtime's journal under InsecureCollectorBootWarningName, an OTEL_EXPORTER_OTLP_* key it ignores under IgnoredEnvironmentBootWarningName, the Module writing them as boot warnings instead. */
func NewTracerProvider(runtimeInstance containercontract.Runtime, endpoint string, config Config) (*sdktrace.TracerProvider, error) {
    if runtimeErr := containercontract.RefuseNilRuntime(runtimeInstance, "otlp.NewTracerProvider"); nil != runtimeErr {
        return nil, runtimeErr
    }

    if warning, warns := insecureCollectorWarningOf(endpoint, config); true == warns {
        journalBootWarning(runtimeInstance, warning)
    }

    if warning, warns := ignoredEnvironmentWarningOf(); true == warns {
        journalBootWarning(runtimeInstance, warning)
    }

    return newTracerProvider(runtimeInstance, endpoint, config)
}

/* newTracerProvider is NewTracerProvider without the journal line, for the Module, which declares the warning at boot and hands the resolver's runtime, never nil */
func newTracerProvider(runtimeInstance containercontract.Runtime, endpoint string, config Config) (*sdktrace.TracerProvider, error) {
    ctx := runtimeInstance.Context()

    if "" == endpoint {
        return nil, exception.NewError("otlp tracer provider endpoint is required", exceptioncontract.Context{"argument": "endpoint"}, nil)
    }

    if true == strings.Contains(endpoint, "://") {
        return nil, exception.NewError("otlp tracer provider endpoint is host:port without a scheme, Config.Insecure choosing the transport", exceptioncontract.Context{"argument": "endpoint", "endpoint": endpoint}, nil)
    }

    /* an endpoint the exporter's url parse refuses leaves its configuration as the environment set it, so it is refused before any option is built */
    if _, parseErr := url.Parse("http://" + endpoint); nil != parseErr {
        return nil, exception.NewError("otlp tracer provider endpoint does not parse as a url authority", exceptioncontract.Context{"argument": "endpoint", "endpoint": endpoint}, parseErr)
    }

    sampler, samplerErr := resolveSampler(config.Sampling)
    if nil != samplerErr {
        return nil, samplerErr
    }

    batchTimeout, batchTimeoutErr := bound.Resolve(config.BatchTimeout, batchTimeoutRule)
    if nil != batchTimeoutErr {
        return nil, batchTimeoutErr
    }

    if contextErr := ctx.Err(); nil != contextErr {
        return nil, exception.NewError("the runtime's context is done before the otlp exporter is dialled", nil, context.Cause(ctx))
    }

    exporter, exporterErr := newExporter(ctx, endpoint, config)
    if nil != exporterErr {
        return nil, exporterErr
    }

    resourceInstance, resourceErr := resource.New(
        ctx,
        resource.WithAttributes(resourceAttributes(config)...),
    )
    if nil != resourceErr {
        return nil, exception.NewError("failed to build otlp resource", nil, resourceErr)
    }

    tracerProvider := sdktrace.NewTracerProvider(
        sdktrace.WithBatcher(exporter, sdktrace.WithBatchTimeout(batchTimeout.Value)),
        sdktrace.WithResource(resourceInstance),
        sdktrace.WithSampler(sdktrace.ParentBased(sampler)),
    )

    return tracerProvider, nil
}

/* resourceAttributes names the service, and its version only when one is set, so a trace carries no empty service.version */
func resourceAttributes(config Config) []attribute.KeyValue {
    attributes := []attribute.KeyValue{attribute.String("service.name", serviceNameOrDefault(config.ServiceName))}
    if "" != config.ServiceVersion {
        attributes = append(attributes, attribute.String("service.version", config.ServiceVersion))
    }

    return attributes
}

/* newExporter sets the transport and the headers from Config alone, so an OTEL_EXPORTER_OTLP_* insecure flag, scheme or header the exporter reads first never decides them */
func newExporter(ctx context.Context, endpoint string, config Config) (*otlptrace.Exporter, error) {
    protocol := config.Protocol
    if "" == protocol {
        protocol = ProtocolGrpc
    }

    scheme := "https://"
    if true == config.Insecure {
        scheme = "http://"
    }

    switch protocol {
    case ProtocolGrpc:
        /* without the service config lookup grpc asks no TXT record (_grpc_config.<host>), which a resolver such as docker's may never answer, holding the first export */
        dialOptions := []grpc.DialOption{grpc.WithDisableServiceConfig()}
        if true == config.Insecure {
            /* appended after the exporter's own, so it wins over the credentials an OTEL_EXPORTER_OTLP_CERTIFICATE would add */
            dialOptions = append(dialOptions, grpc.WithTransportCredentials(insecure.NewCredentials()))
        }

        /* one WithDialOption: each call replaces the options of the one before */
        options := []otlptracegrpc.Option{
            otlptracegrpc.WithEndpointURL(scheme + endpoint),
            otlptracegrpc.WithHeaders(config.Headers),
            otlptracegrpc.WithDialOption(dialOptions...),
        }

        return otlptracegrpc.New(ctx, options...)

    case ProtocolHttp:
        options := []otlptracehttp.Option{
            otlptracehttp.WithEndpointURL(scheme + endpoint + defaultHttpTracesPath),
            otlptracehttp.WithHeaders(config.Headers),
        }

        return otlptracehttp.New(ctx, options...)

    default:
        return nil, exception.NewError(
            "unsupported otlp protocol",
            map[string]any{"protocol": protocol},
            nil,
        )
    }
}

func serviceNameOrDefault(serviceName string) string {
    if "" == serviceName {
        return "melody"
    }

    return serviceName
}
