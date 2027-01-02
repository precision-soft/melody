package otlp

import (
    "bytes"
    "context"
    "encoding/json"
    "fmt"
    "io"
    "math"
    "net/http"
    "net/http/httptest"
    "reflect"
    "strings"
    "sync"
    "testing"

    "go.opentelemetry.io/otel/attribute"
    sdktrace "go.opentelemetry.io/otel/sdk/trace"
    "go.opentelemetry.io/otel/trace"
)

/* a missing endpoint is a configuration error, not a silent no-op exporter. */
func TestNewTracerProvider_RequiresEndpoint(t *testing.T) {
    provider, err := NewTracerProvider(context.Background(), Config{})
    if nil == err {
        t.Fatalf("expected an error for an empty endpoint")
    }
    if nil != provider {
        t.Fatalf("expected no provider when the endpoint is missing")
    }
}

/* an unknown protocol is rejected rather than defaulting silently to the wrong transport. */
func TestNewTracerProvider_RejectsUnsupportedProtocol(t *testing.T) {
    provider, err := NewTracerProvider(context.Background(), Config{Endpoint: "collector:4317", Protocol: "carrier-pigeon"})
    if nil == err {
        t.Fatalf("expected an error for an unsupported protocol")
    }
    if nil != provider {
        t.Fatalf("expected no provider for an unsupported protocol")
    }
}

/* grpc (default when unset) builds a provider without dialing — otlptracegrpc connects lazily. */
func TestNewTracerProvider_BuildsWithDefaultProtocol(t *testing.T) {
    provider, err := NewTracerProvider(context.Background(), Config{Endpoint: "collector:4317", Insecure: true})
    if nil != err {
        t.Fatalf("unexpected error building the provider: %v", err)
    }
    if nil == provider {
        t.Fatalf("expected a provider")
    }

    _ = provider.Shutdown(context.Background())
}

/* a ratio in (0,1) yields a ratio sampler; 0 and >=1 sample everything. */
func TestSamplerFor(t *testing.T) {
    cases := []struct {
        ratio    float64
        expected string
    }{
        {ratio: 0.25, expected: "TraceIDRatioBased{0.25}"},
        {ratio: 0, expected: "AlwaysOnSampler"},
        {ratio: 1, expected: "AlwaysOnSampler"},
        {ratio: 2, expected: "AlwaysOnSampler"},
    }

    for _, testCase := range cases {
        sampler := samplerFor(testCase.ratio)

        var _ sdktrace.Sampler = sampler

        if testCase.expected != sampler.Description() {
            t.Fatalf("ratio %v: wanted sampler %q, got %q", testCase.ratio, testCase.expected, sampler.Description())
        }
    }
}

func TestNewTracerProvider_RefusesANegativeSampleRatio(t *testing.T) {
    _, providerErr := NewTracerProvider(context.Background(), Config{Endpoint: "collector:4317", SampleRatio: -1})

    if nil == providerErr {
        t.Fatal("expected a negative sample ratio - the natural tracing-off sentinel - to be refused instead of inverting to AlwaysSample")
    }
}

func TestNewTracerProvider_RefusesANaNSampleRatio(t *testing.T) {
    _, providerErr := NewTracerProvider(context.Background(), Config{Endpoint: "collector:4317", SampleRatio: math.NaN()})

    if nil == providerErr {
        t.Fatal("expected a NaN sample ratio - the shape of a failed parse - to be refused instead of inverting to AlwaysSample")
    }
}

func TestConfig_RedactsHeadersOnEveryFmtVerb(t *testing.T) {
    config := Config{
        Endpoint: "otel-collector:4317",
        Protocol: ProtocolGrpc,
        Headers:  map[string]string{"authorization": "Bearer super-secret-token"},
    }

    for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%d"} {
        rendered := fmt.Sprintf(verb, config)
        if true == strings.Contains(rendered, "super-secret-token") {
            t.Fatalf("verb %s leaked the header credential: %s", verb, rendered)
        }
        if false == strings.Contains(rendered, "otel-collector:4317") {
            t.Fatalf("verb %s dropped the safe Endpoint field: %s", verb, rendered)
        }
        if false == strings.Contains(rendered, "redacted") {
            t.Fatalf("verb %s did not mark the headers redacted: %s", verb, rendered)
        }
    }

    /* a pointer to the config redacts too, since the value receiver is promoted */
    pointerRendered := fmt.Sprintf("%v", &config)
    if true == strings.Contains(pointerRendered, "super-secret-token") {
        t.Fatalf("a *Config leaked the header credential: %s", pointerRendered)
    }
}

func TestNewTracerProvider_AnAttributeThatIsNotUtf8LosesNoSpanOfItsBatch(t *testing.T) {
    var mutex sync.Mutex
    var received []byte
    collector := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
        body, _ := io.ReadAll(request.Body)
        mutex.Lock()
        received = append(received, body...)
        mutex.Unlock()
    }))
    defer collector.Close()

    provider, providerErr := NewTracerProvider(context.Background(), Config{Endpoint: strings.TrimPrefix(collector.URL, "http://"), Protocol: ProtocolHttp, SampleRatio: 1, Insecure: true})
    if nil != providerErr {
        t.Fatalf("build the provider: %v", providerErr)
    }

    tracer := provider.Tracer("test")
    _, malformed := tracer.Start(context.Background(), "malformed", trace.WithAttributes(attribute.String("url.path", "/\xff")))
    malformed.End()
    _, neighbour := tracer.Start(context.Background(), "neighbour")
    neighbour.End()

    if shutdownErr := provider.Shutdown(context.Background()); nil != shutdownErr {
        t.Fatalf("export the batch: %v", shutdownErr)
    }

    mutex.Lock()
    defer mutex.Unlock()
    for _, name := range []string{"malformed", "neighbour"} {
        if false == bytes.Contains(received, []byte(name)) {
            t.Fatalf("expected the span %q in the export", name)
        }
    }
}

func TestConfig_JsonCarriesNoHeader(t *testing.T) {
    if 8 != reflect.TypeOf(Config{}).NumField() {
        t.Fatalf("a field was added to Config: add it to MarshalJSON too")
    }

    config := Config{Endpoint: "collector:4317", Headers: map[string]string{"authorization": "Bearer token-value"}}

    for _, value := range []any{config, &config, map[string]any{"config": config}} {
        encoded, encodeErr := json.Marshal(value)
        if nil != encodeErr {
            t.Fatalf("unexpected error: %v", encodeErr)
        }

        rendered := string(encoded)
        if true == strings.Contains(rendered, "token-value") {
            t.Fatalf("expected no header value in %s", rendered)
        }

        if false == strings.Contains(rendered, `"Endpoint":"collector:4317"`) || false == strings.Contains(rendered, `"Headers":"[redacted 1]"`) {
            t.Fatalf("expected the safe fields and the header count, got %s", rendered)
        }
    }
}
