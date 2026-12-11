package opentelemetry

import (
    "bufio"
    "context"
    "io"
    "net"
    nethttp "net/http"
    "net/http/httptest"
    "testing"
    "time"

    "github.com/precision-soft/melody/v4/container"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/container/runtime"
    melodyhttp "github.com/precision-soft/melody/v4/http"
    httpcontract "github.com/precision-soft/melody/v4/http/contract"
    sdkmetric "go.opentelemetry.io/otel/sdk/metric"
    "go.opentelemetry.io/otel/sdk/metric/metricdata"
    sdktrace "go.opentelemetry.io/otel/sdk/trace"
    "go.opentelemetry.io/otel/sdk/trace/tracetest"
    "go.opentelemetry.io/otel/trace"
)

var conventionDurationBoundaries = []float64{0.005, 0.01, 0.025, 0.05, 0.075, 0.1, 0.25, 0.5, 0.75, 1, 2.5, 5, 7.5, 10}

func testRequestAndRuntime() (httpcontract.Request, containercontract.Runtime) {
    serviceContainer := container.NewContainer(container.ContainerConfig{})
    runtimeInstance := runtime.NewRun(context.Background(), serviceContainer.NewScope())

    httpRequest := httptest.NewRequest(nethttp.MethodGet, "/orders/42", nil)
    request := melodyhttp.NewRequest(httpRequest, runtimeInstance, melodyhttp.RequestConfig{})

    return request, runtimeInstance
}

func okHandler() httpcontract.Handler {
    return func(runtimeInstance containercontract.Runtime, writer nethttp.ResponseWriter, request httpcontract.Request) (httpcontract.Response, error) {
        return melodyhttp.JsonResponse(nethttp.StatusOK, map[string]any{"ok": true})
    }
}

type streamingTestWriter struct {
    *httptest.ResponseRecorder
    deadlineSet bool
    hijacked    bool
}

func (instance *streamingTestWriter) SetWriteDeadline(deadline time.Time) error {
    instance.deadlineSet = true

    return nil
}

func (instance *streamingTestWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
    instance.hijacked = true

    return nil, nil, nil
}

func collectHistogram(t *testing.T, reader *sdkmetric.ManualReader, name string) (metricdata.Metrics, metricdata.HistogramDataPoint[float64]) {
    t.Helper()

    var collected metricdata.ResourceMetrics
    if collectErr := reader.Collect(context.Background(), &collected); nil != collectErr {
        t.Fatalf("collect: %v", collectErr)
    }

    for _, scope := range collected.ScopeMetrics {
        for _, instrument := range scope.Metrics {
            if name != instrument.Name {
                continue
            }

            histogram, isHistogram := instrument.Data.(metricdata.Histogram[float64])
            if false == isHistogram || 1 != len(histogram.DataPoints) {
                t.Fatalf("expected one histogram point under %s, got %#v", name, instrument.Data)
            }

            return instrument, histogram.DataPoints[0]
        }
    }

    t.Fatalf("expected an instrument named %s", name)

    return metricdata.Metrics{}, metricdata.HistogramDataPoint[float64]{}
}

func instrumentNames(t *testing.T, reader *sdkmetric.ManualReader) []string {
    t.Helper()

    var collected metricdata.ResourceMetrics
    if collectErr := reader.Collect(context.Background(), &collected); nil != collectErr {
        t.Fatalf("collect: %v", collectErr)
    }

    names := make([]string, 0)
    for _, scope := range collected.ScopeMetrics {
        for _, instrument := range scope.Metrics {
            names = append(names, instrument.Name)
        }
    }

    return names
}

const clientTraceparent = "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"

const clientTraceId = "4bf92f3577b34da6a3ce929d0e0e4736"

/* the peer of httptest.NewRequest is 192.0.2.1 */
const httptestPeerRange = "192.0.2.0/24"

func inboundTraceKernel(trustedProxyList []string) *melodyhttp.Kernel {
    return melodyhttp.NewKernel(melodyhttp.NewRouter(), melodyhttp.KernelConfig{
        ForwardedHeadersPolicy: httpcontract.ForwardedHeadersPolicy{TrustForwardedHeaders: true, TrustedProxyList: trustedProxyList},
    })
}

/* a nil trustedProxyList hands the request on as no kernel served it */
func clientTraceRequest(trustedProxyList []string) *nethttp.Request {
    request := httptest.NewRequest(nethttp.MethodGet, "/orders/42", nil)
    request.Header.Set("traceparent", clientTraceparent)

    if nil == trustedProxyList {
        return request
    }

    var published *nethttp.Request
    inboundTraceKernel(trustedProxyList).PublishForwardedHeadersPolicy(nethttp.HandlerFunc(func(_ nethttp.ResponseWriter, inner *nethttp.Request) {
        published = inner
    })).ServeHTTP(httptest.NewRecorder(), request)

    return published
}

/* samplerTracer records only what its sampler keeps: ParentBased(NeverSample) records a span under a sampled remote parent and none else */
func samplerTracer(sampler sdktrace.Sampler) (trace.Tracer, *tracetest.SpanRecorder) {
    recorder := tracetest.NewSpanRecorder()

    return sdktrace.NewTracerProvider(sdktrace.WithSampler(sampler), sdktrace.WithSpanProcessor(recorder)).Tracer("melody-test"), recorder
}

func assertReturnsOnACyclicChain(t *testing.T, callback func()) {
    t.Helper()

    done := make(chan struct{})
    go func() {
        defer close(done)
        callback()
    }()

    select {
    case <-done:
    case <-time.After(5 * time.Second):
        t.Fatal("expected the call to return on an error chain that reaches itself")
    }
}

func newCyclicChainError() *cyclicChainError {
    first := &cyclicChainError{}
    first.next = &cyclicChainError{next: first}

    return first
}

func newDecoratorTestTracer(t *testing.T) (trace.Tracer, *tracetest.SpanRecorder) {
    t.Helper()

    recorder := tracetest.NewSpanRecorder()
    provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))

    return provider.Tracer("melody-test"), recorder
}

type typedNilProneResponse struct {
    statusCode int
    headers    nethttp.Header
    body       io.Reader
}

func (instance *typedNilProneResponse) StatusCode() int                   { return instance.statusCode }
func (instance *typedNilProneResponse) SetStatusCode(statusCode int)      { instance.statusCode = statusCode }
func (instance *typedNilProneResponse) Headers() nethttp.Header           { return instance.headers }
func (instance *typedNilProneResponse) SetHeaders(headers nethttp.Header) { instance.headers = headers }
func (instance *typedNilProneResponse) BodyReader() io.Reader             { return instance.body }
func (instance *typedNilProneResponse) SetBodyReader(reader io.Reader)    { instance.body = reader }

func TestMetricsMiddleware_ATypedNilResponseIsReadAsAbsentInsteadOfPanicking(t *testing.T) {
    prometheusMetrics, meterErr := NewPrometheusMetrics(PrometheusConfig{MeterName: "melody-typed-nil-test"})
    if nil != meterErr {
        t.Fatalf("meter: %v", meterErr)
    }
    meter, registry := prometheusMetrics.Meter(), prometheusMetrics.registry

    middleware, middlewareErr := NewMetricsMiddleware(meter, MetricsMiddlewareConfig{})
    if nil != middlewareErr {
        t.Fatalf("middleware: %v", middlewareErr)
    }

    typedNilHandler := func(runtimeInstance containercontract.Runtime, writer nethttp.ResponseWriter, request httpcontract.Request) (httpcontract.Response, error) {
        var response *typedNilProneResponse

        return response, nil
    }

    request, runtimeInstance := testRequestAndRuntime()

    if _, handlerErr := middleware(typedNilHandler)(runtimeInstance, httptest.NewRecorder(), request); nil != handlerErr {
        t.Fatalf("handler: %v", handlerErr)
    }

    if false == gatheredStatusLabels(t, registry)["200"] {
        t.Fatalf("expected the typed-nil response to be read as absent and the committed 200 recorded, got %v", gatheredStatusLabels(t, registry))
    }
}
