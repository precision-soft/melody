package otlp

import (
    "bytes"
    "context"
    "crypto/ecdsa"
    "crypto/elliptic"
    "crypto/rand"
    "crypto/x509"
    "crypto/x509/pkix"
    "encoding/json"
    "encoding/pem"
    "errors"
    "fmt"
    "io"
    "math"
    "math/big"
    "net"
    "net/http"
    "net/http/httptest"
    "os"
    "path/filepath"
    "reflect"
    "strings"
    "sync"
    "testing"
    "time"

    "go.opentelemetry.io/otel/attribute"
    "go.opentelemetry.io/otel/trace"
    "google.golang.org/grpc"
    "google.golang.org/grpc/metadata"

    "github.com/precision-soft/melody/v4/bound"
    "github.com/precision-soft/melody/v4/container"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/container/runtime"
    "github.com/precision-soft/melody/v4/exception"
    "github.com/precision-soft/melody/v4/logging"
    loggingcontract "github.com/precision-soft/melody/v4/logging/contract"
)

func TestNewTracerProvider_RequiresEndpoint(t *testing.T) {
    provider, err := NewTracerProvider(tracerTestRuntime(), "", Config{})
    if nil == err {
        t.Fatalf("expected an error for an empty endpoint")
    }
    if nil != provider {
        t.Fatalf("expected no provider when the endpoint is missing")
    }
}

func TestNewTracerProvider_RejectsUnsupportedProtocol(t *testing.T) {
    provider, err := NewTracerProvider(tracerTestRuntime(), "collector:4317", Config{Protocol: "carrier-pigeon"})
    if nil == err {
        t.Fatalf("expected an error for an unsupported protocol")
    }
    if nil != provider {
        t.Fatalf("expected no provider for an unsupported protocol")
    }
}

func TestNewTracerProvider_BuildsWithDefaultProtocol(t *testing.T) {
    provider, err := NewTracerProvider(tracerTestRuntime(), "collector:4317", Config{Insecure: true})
    if nil != err {
        t.Fatalf("unexpected error building the provider: %v", err)
    }
    if nil == provider {
        t.Fatalf("expected a provider")
    }

    _ = provider.Shutdown(context.Background())
}

func TestNewTracerProvider_RefusesAValueOutsideItsRuleNamingTheField(t *testing.T) {
    cases := []struct {
        name     string
        endpoint string
        config   Config
        key      string
        field    string
    }{
        {name: "empty endpoint", endpoint: "", config: Config{}, key: "argument", field: "endpoint"},
        {name: "zero ratio", endpoint: "collector:4317", config: Config{Sampling: SampleRatio(0)}, key: "field", field: "Config.Sampling"},
        {name: "negative ratio", endpoint: "collector:4317", config: Config{Sampling: SampleRatio(-1)}, key: "field", field: "Config.Sampling"},
        {name: "ratio above one", endpoint: "collector:4317", config: Config{Sampling: SampleRatio(1.5)}, key: "field", field: "Config.Sampling"},
        {name: "NaN ratio", endpoint: "collector:4317", config: Config{Sampling: SampleRatio(math.NaN())}, key: "field", field: "Config.Sampling"},
        {name: "zero batch timeout", endpoint: "collector:4317", config: Config{BatchTimeout: bound.Of(time.Duration(0))}, key: "field", field: "Config.BatchTimeout"},
        {name: "unlimited batch timeout", endpoint: "collector:4317", config: Config{BatchTimeout: bound.UnlimitedDuration()}, key: "field", field: "Config.BatchTimeout"},
    }

    for _, testCase := range cases {
        provider, providerErr := NewTracerProvider(tracerTestRuntime(), testCase.endpoint, testCase.config)
        if nil != provider {
            t.Fatalf("%s: expected no provider", testCase.name)
        }

        var refusal *exception.Error
        if false == errors.As(providerErr, &refusal) || testCase.field != refusal.Context()[testCase.key] {
            t.Fatalf("%s: expected a refusal naming %s, got %v", testCase.name, testCase.field, providerErr)
        }
    }
}

func TestNewTracerProvider_SampleNoneSamplesNoRootSpan(t *testing.T) {
    provider, providerErr := NewTracerProvider(tracerTestRuntime(), "collector:4317", Config{Insecure: true, Sampling: SampleNone()})
    if nil != providerErr {
        t.Fatalf("unexpected error: %v", providerErr)
    }
    defer func() { _ = provider.Shutdown(context.Background()) }()

    _, span := provider.Tracer("test").Start(context.Background(), "root")
    defer span.End()

    if true == span.SpanContext().IsSampled() {
        t.Fatal("expected SampleNone to leave the root span unsampled")
    }

    parent := trace.NewSpanContext(trace.SpanContextConfig{
        TraceID:    trace.TraceID{1},
        SpanID:     trace.SpanID{1},
        TraceFlags: trace.FlagsSampled,
        Remote:     true,
    })

    _, childSpan := provider.Tracer("test").Start(trace.ContextWithRemoteSpanContext(context.Background(), parent), "child")
    defer childSpan.End()

    if false == childSpan.SpanContext().IsSampled() {
        t.Fatal("expected a sampled inbound parent to keep deciding for its trace under SampleNone")
    }

    everyProvider, everyErr := NewTracerProvider(tracerTestRuntime(), "collector:4317", Config{Insecure: true})
    if nil != everyErr {
        t.Fatalf("unexpected error: %v", everyErr)
    }
    defer func() {
        shutdownContext, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
        defer cancel()

        _ = everyProvider.Shutdown(shutdownContext)
    }()

    _, everySpan := everyProvider.Tracer("test").Start(context.Background(), "root")
    defer everySpan.End()

    if false == everySpan.SpanContext().IsSampled() {
        t.Fatal("expected the zero sampling to sample the root span")
    }
}

func TestConfig_RedactsHeadersOnEveryFmtVerb(t *testing.T) {
    config := Config{
        Protocol: ProtocolGrpc,
        Headers:  map[string]string{"authorization": "Bearer super-secret-token"},
    }

    for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%d"} {
        rendered := fmt.Sprintf(verb, config)
        if true == strings.Contains(rendered, "super-secret-token") {
            t.Fatalf("verb %s leaked the header credential: %s", verb, rendered)
        }
        if false == strings.Contains(rendered, ProtocolGrpc) {
            t.Fatalf("verb %s dropped the safe Protocol field: %s", verb, rendered)
        }
        if false == strings.Contains(rendered, "redacted") {
            t.Fatalf("verb %s did not mark the headers redacted: %s", verb, rendered)
        }
    }

    pointerRendered := fmt.Sprintf("%v", &config)
    if true == strings.Contains(pointerRendered, "super-secret-token") {
        t.Fatalf("a *Config leaked the header credential: %s", pointerRendered)
    }
}

func TestConfig_JsonNeverCarriesTheHeaders(t *testing.T) {
    config := Config{
        Protocol:    ProtocolGrpc,
        ServiceName: "orders",
        Headers:     map[string]string{"authorization": "Bearer super-secret-token"},
        Insecure:    true,
    }

    for name, value := range map[string]any{"value": config, "pointer": &config, "module config": ModuleConfig{Config: config}} {
        document, marshalErr := json.Marshal(value)
        if nil != marshalErr {
            t.Fatalf("%s: %v", name, marshalErr)
        }

        var output bytes.Buffer
        logging.NewJsonLogger(&output, logging.JsonLoggerConfig{}).Error("boot", loggingcontract.Context{"config": value})

        for _, rendered := range []string{string(document), output.String()} {
            if true == strings.Contains(rendered, "super-secret-token") || true == strings.Contains(rendered, "authorization") {
                t.Fatalf("%s: the json carries a header: %s", name, rendered)
            }

            for _, expected := range []string{`"Protocol":"grpc"`, `"ServiceName":"orders"`, `"Headers":"[redacted 1]"`, `"Insecure":true`} {
                if false == strings.Contains(rendered, expected) {
                    t.Fatalf("%s: expected %s in %s", name, expected, rendered)
                }
            }
        }
    }

    if fields := reflect.TypeOf(config).NumField(); 7 != fields {
        t.Fatalf("Config holds %d fields and MarshalJSON writes 7: add the new one there", fields)
    }
}

func tracerTestRuntime() containercontract.Runtime {
    return runtime.NewRun(context.Background(), container.NewContainer(container.ContainerConfig{}).NewScope())
}

func TestNewTracerProvider_RefusesANilRuntimeAndADoneContextBeforeTheDial(t *testing.T) {
    if _, nilErr := NewTracerProvider(nil, "collector:4317", Config{}); nil == nilErr {
        t.Fatalf("expected a nil runtime to be refused")
    }

    doneContext, cancel := context.WithCancel(context.Background())
    cancel()

    doneRuntime := runtime.NewRun(doneContext, container.NewContainer(container.ContainerConfig{}).NewScope())
    if _, doneErr := NewTracerProvider(doneRuntime, "collector:4317", Config{}); nil == doneErr || false == strings.Contains(doneErr.Error(), "before the otlp exporter is dialled") {
        t.Fatalf("expected a done runtime context to be refused before the dial, got %v", doneErr)
    }
}

func TestNewTracerProvider_RefusesAnEndpointWithAScheme(t *testing.T) {
    for _, endpoint := range []string{"http://collector:4318", "https://collector:4317"} {
        provider, providerErr := NewTracerProvider(tracerTestRuntime(), endpoint, Config{Protocol: ProtocolHttp})
        if nil != provider || nil == providerErr || false == strings.Contains(providerErr.Error(), "without a scheme") {
            t.Fatalf("%s: expected the scheme refused, got %v", endpoint, providerErr)
        }
    }
}

func TestNewTracerProvider_RefusesAnEndpointTheUrlParseRefuses(t *testing.T) {
    for _, protocol := range []string{ProtocolGrpc, ProtocolHttp} {
        for _, endpoint := range []string{"collector:43a7", "collector:4317/%zz"} {
            provider, providerErr := NewTracerProvider(tracerTestRuntime(), endpoint, Config{Protocol: protocol, Insecure: true})
            if nil != provider || nil == providerErr || false == strings.Contains(providerErr.Error(), "does not parse") {
                t.Fatalf("%s %s: expected the endpoint refused, got %v", protocol, endpoint, providerErr)
            }
        }
    }
}

func TestNewTracerProvider_ARefusedEndpointSpellsNoCredentialInItsCauses(t *testing.T) {
    provider, providerErr := NewTracerProvider(tracerTestRuntime(), "user:s3cr3t-token@collector:43x18", Config{Protocol: ProtocolHttp, Insecure: true})
    if nil != provider || nil == providerErr || false == strings.Contains(providerErr.Error(), "does not parse") {
        t.Fatalf("expected the endpoint refused, got %v", providerErr)
    }

    for link := error(providerErr); nil != link; link = errors.Unwrap(link) {
        if true == strings.Contains(link.Error(), "s3cr3t-token") {
            t.Fatalf("expected no link of the chain to spell the credential, got %q", link.Error())
        }
    }

    if true == strings.Contains(fmt.Sprint(exception.LogContext(providerErr, exception.LogContextOptions{CauseChainDepth: 8})), "s3cr3t-token") {
        t.Fatalf("expected the log context to spell no credential")
    }
}

func TestNewTracerProvider_ATokenHoldingASlashReachesNoWarningNorRefusal(t *testing.T) {
    endpoint := "user:to/ken-s3cr3t@collector.example.com:4317"

    if warning, warned := insecureCollectorWarningOf(endpoint, Config{Insecure: true}); false == warned || true == strings.Contains(fmt.Sprint(warning.Context), "s3cr3t") || true == strings.Contains(fmt.Sprint(warning.Context), ":to") {
        t.Fatalf("expected the warning to name the endpoint without its token, got %v", warning.Context)
    }

    provider, providerErr := NewTracerProvider(tracerTestRuntime(), endpoint, Config{Protocol: ProtocolHttp, Insecure: true})
    if nil != provider || nil == providerErr {
        t.Fatalf("expected the endpoint refused, got %v", providerErr)
    }

    for link := error(providerErr); nil != link; link = errors.Unwrap(link) {
        if true == strings.Contains(link.Error(), "s3cr3t") || true == strings.Contains(link.Error(), ":to") {
            t.Fatalf("expected no link of the chain to spell the token, got %q", link.Error())
        }
    }

    logContext := fmt.Sprint(exception.LogContext(providerErr, exception.LogContextOptions{CauseChainDepth: 8}))
    if true == strings.Contains(logContext, "s3cr3t") || true == strings.Contains(logContext, ":to") {
        t.Fatalf("expected the log context to spell no token, got %s", logContext)
    }
}

func exportOneSpan(t *testing.T, endpoint string, config Config) {
    t.Helper()

    provider, providerErr := NewTracerProvider(tracerTestRuntime(), endpoint, config)
    if nil != providerErr {
        t.Fatalf("build: %v", providerErr)
    }

    _, span := provider.Tracer("test").Start(context.Background(), "span")
    span.End()

    flushContext, cancel := context.WithTimeout(context.Background(), 2*time.Second)
    defer cancel()

    _ = provider.ForceFlush(flushContext)
    _ = provider.Shutdown(flushContext)
}

func TestNewTracerProvider_TheTransportAndTheHeadersComeFromConfigWhateverTheEnvironmentSays(t *testing.T) {
    var mutex sync.Mutex
    received := make([]http.Header, 0)

    collector := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
        mutex.Lock()
        received = append(received, request.Header.Clone())
        mutex.Unlock()
    }))
    defer collector.Close()

    endpoint := strings.TrimPrefix(collector.URL, "http://")

    t.Setenv("OTEL_EXPORTER_OTLP_INSECURE", "true")
    t.Setenv("OTEL_EXPORTER_OTLP_HEADERS", "authorization=leaked")

    exportOneSpan(t, endpoint, Config{Protocol: ProtocolHttp})

    mutex.Lock()
    clearExports := len(received)
    mutex.Unlock()

    if 0 != clearExports {
        t.Fatalf("expected no export in clear while Config.Insecure is unset, got %d", clearExports)
    }

    exportOneSpan(t, endpoint, Config{Protocol: ProtocolHttp, Insecure: true})

    mutex.Lock()
    defer mutex.Unlock()

    if 0 == len(received) || "" != received[0].Get("Authorization") {
        t.Fatalf("expected the export without the environment's header, got %v", received)
    }
}

func TestNewTracerProvider_TheGrpcTransportAndHeadersComeFromConfigWhateverTheEnvironmentSays(t *testing.T) {
    var mutex sync.Mutex
    received := make([]metadata.MD, 0)

    listener, listenErr := net.Listen("tcp", "127.0.0.1:0")
    if nil != listenErr {
        t.Fatalf("listen: %v", listenErr)
    }

    collector := grpc.NewServer(grpc.UnknownServiceHandler(func(server any, stream grpc.ServerStream) error {
        incoming, _ := metadata.FromIncomingContext(stream.Context())

        mutex.Lock()
        received = append(received, incoming)
        mutex.Unlock()

        return nil
    }))
    go func() { _ = collector.Serve(listener) }()
    defer collector.Stop()

    t.Setenv("OTEL_EXPORTER_OTLP_INSECURE", "true")
    t.Setenv("OTEL_EXPORTER_OTLP_HEADERS", "authorization=leaked")

    exportOneSpan(t, listener.Addr().String(), Config{Protocol: ProtocolGrpc})

    mutex.Lock()
    clearExports := len(received)
    mutex.Unlock()

    if 0 != clearExports {
        t.Fatalf("expected no export in clear while Config.Insecure is unset, got %d", clearExports)
    }

    exportOneSpan(t, listener.Addr().String(), Config{Protocol: ProtocolGrpc, Insecure: true})

    mutex.Lock()
    defer mutex.Unlock()

    if 0 == len(received) || 0 != len(received[0].Get("authorization")) {
        t.Fatalf("expected the plaintext export without the environment's header, got %v", received)
    }
}

func writeSelfSignedCertificate(t *testing.T) string {
    t.Helper()

    key, keyErr := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
    if nil != keyErr {
        t.Fatalf("key: %v", keyErr)
    }

    template := &x509.Certificate{
        SerialNumber: big.NewInt(1),
        Subject:      pkix.Name{CommonName: "collector.test"},
        NotBefore:    time.Now().Add(-time.Hour),
        NotAfter:     time.Now().Add(time.Hour),
    }

    certificate, certificateErr := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
    if nil != certificateErr {
        t.Fatalf("certificate: %v", certificateErr)
    }

    path := filepath.Join(t.TempDir(), "collector.pem")
    if writeErr := os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: certificate}), 0o600); nil != writeErr {
        t.Fatalf("write: %v", writeErr)
    }

    return path
}

func TestNewTracerProvider_AnInsecureGrpcExportStaysPlainTextBesideAnEnvironmentCertificate(t *testing.T) {
    var mutex sync.Mutex
    received := 0

    listener, listenErr := net.Listen("tcp", "127.0.0.1:0")
    if nil != listenErr {
        t.Fatalf("listen: %v", listenErr)
    }

    collector := grpc.NewServer(grpc.UnknownServiceHandler(func(server any, stream grpc.ServerStream) error {
        mutex.Lock()
        received++
        mutex.Unlock()

        return nil
    }))
    go func() { _ = collector.Serve(listener) }()
    defer collector.Stop()

    t.Setenv("OTEL_EXPORTER_OTLP_CERTIFICATE", writeSelfSignedCertificate(t))

    exportOneSpan(t, listener.Addr().String(), Config{Protocol: ProtocolGrpc, Insecure: true})

    mutex.Lock()
    defer mutex.Unlock()

    if 0 == received {
        t.Fatal("expected the insecure export to reach the plain-text collector though the environment names a certificate")
    }
}

func TestResourceAttributes_NamesTheVersionOnlyWhenOneIsSet(t *testing.T) {
    for _, attributeValue := range resourceAttributes(Config{ServiceName: "shop"}) {
        if "service.version" == string(attributeValue.Key) {
            t.Fatalf("expected no service.version without a version, got %v", attributeValue)
        }
    }

    versioned := resourceAttributes(Config{ServiceName: "shop", ServiceVersion: "1.2.3"})
    if 2 != len(versioned) || "service.version" != string(versioned[1].Key) || "1.2.3" != versioned[1].Value.AsString() {
        t.Fatalf("expected the version named when set, got %v", versioned)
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

    provider, providerErr := NewTracerProvider(tracerTestRuntime(), strings.TrimPrefix(collector.URL, "http://"), Config{Protocol: ProtocolHttp, Insecure: true})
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
