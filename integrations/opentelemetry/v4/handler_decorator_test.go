package opentelemetry

import (
    "bufio"
    "context"
    "errors"
    "io"
    "net"
    nethttp "net/http"
    "net/http/httptest"
    "reflect"
    "strings"
    "sync"
    "testing"
    "time"

    "go.opentelemetry.io/otel/attribute"
    sdkmetric "go.opentelemetry.io/otel/sdk/metric"
    sdktrace "go.opentelemetry.io/otel/sdk/trace"
    "go.opentelemetry.io/otel/sdk/trace/tracetest"
    "go.opentelemetry.io/otel/trace"
    tracenoop "go.opentelemetry.io/otel/trace/noop"

    "github.com/precision-soft/melody/v4/bound"
    "github.com/precision-soft/melody/v4/clock"
    "github.com/precision-soft/melody/v4/config"
    configcontract "github.com/precision-soft/melody/v4/config/contract"
    "github.com/precision-soft/melody/v4/container"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/event"
    eventcontract "github.com/precision-soft/melody/v4/event/contract"
    "github.com/precision-soft/melody/v4/exception"
    melodyhttp "github.com/precision-soft/melody/v4/http"
    httpcontract "github.com/precision-soft/melody/v4/http/contract"
    kernelcontract "github.com/precision-soft/melody/v4/kernel/contract"
    "github.com/precision-soft/melody/v4/logging"
    loggingcontract "github.com/precision-soft/melody/v4/logging/contract"
    "github.com/precision-soft/melody/v4/session"
    sessioncontract "github.com/precision-soft/melody/v4/session/contract"
)

func TestHandlerDecorator_TracesShortCircuitedRequest(t *testing.T) {
    tracer, recorder := newDecoratorTestTracer(t)

    decorator, decoratorErr := NewHandlerDecorator(tracer, HandlerDecoratorConfig{})
    if nil != decoratorErr {
        t.Fatalf("unexpected decorator error: %v", decoratorErr)
    }

    denied := nethttp.HandlerFunc(func(writer nethttp.ResponseWriter, request *nethttp.Request) {
        writer.WriteHeader(nethttp.StatusUnauthorized)
        _, _ = writer.Write([]byte(`{"error":"unauthorized"}`))
    })

    request := httptest.NewRequest(nethttp.MethodGet, "/secure/me", nil)
    responseRecorder := httptest.NewRecorder()

    decorator(denied).ServeHTTP(responseRecorder, request)

    spans := recorder.Ended()
    if 1 != len(spans) {
        t.Fatalf("expected exactly one lifecycle span for the denied request, got %d", len(spans))
    }

    statusFound := false
    for _, spanAttribute := range spans[0].Attributes() {
        if "http.response.status_code" == string(spanAttribute.Key) && nethttp.StatusUnauthorized == int(spanAttribute.Value.AsInt64()) {
            statusFound = true
        }
    }

    if false == statusFound {
        t.Fatalf("expected the lifecycle span to carry the 401 status attribute")
    }
}

func TestHandlerDecorator_InnerSpanParentsToLifecycleSpan(t *testing.T) {
    tracer, recorder := newDecoratorTestTracer(t)

    decorator, decoratorErr := NewHandlerDecorator(tracer, HandlerDecoratorConfig{})
    if nil != decoratorErr {
        t.Fatalf("unexpected decorator error: %v", decoratorErr)
    }

    routed := nethttp.HandlerFunc(func(writer nethttp.ResponseWriter, request *nethttp.Request) {
        _, span := tracer.Start(request.Context(), "GET /hello")
        span.End()

        writer.WriteHeader(nethttp.StatusOK)
    })

    request := httptest.NewRequest(nethttp.MethodGet, "/hello", nil)

    decorator(routed).ServeHTTP(httptest.NewRecorder(), request)

    spans := recorder.Ended()
    if 2 != len(spans) {
        t.Fatalf("expected the lifecycle span plus the routed child span, got %d", len(spans))
    }

    child := spans[0]
    lifecycle := spans[1]

    if child.Parent().SpanID() != lifecycle.SpanContext().SpanID() {
        t.Fatalf("expected the routed span to be a child of the lifecycle span")
    }
}

func TestHandlerDecorator_MarksServerErrorStatus(t *testing.T) {
    tracer, recorder := newDecoratorTestTracer(t)

    decorator, decoratorErr := NewHandlerDecorator(tracer, HandlerDecoratorConfig{})
    if nil != decoratorErr {
        t.Fatalf("unexpected decorator error: %v", decoratorErr)
    }

    failing := nethttp.HandlerFunc(func(writer nethttp.ResponseWriter, request *nethttp.Request) {
        writer.WriteHeader(nethttp.StatusInternalServerError)
    })

    request := httptest.NewRequest(nethttp.MethodGet, "/boom", nil)

    decorator(failing).ServeHTTP(httptest.NewRecorder(), request)

    spans := recorder.Ended()
    if 1 != len(spans) {
        t.Fatalf("expected exactly one span, got %d", len(spans))
    }

    if "Error" != spans[0].Status().Code.String() {
        t.Fatalf("expected the 500 to mark the span status Error, got %s", spans[0].Status().Code.String())
    }
}

func TestHandlerDecorator_AnAbortAfterACommittedHeaderKeepsTheCommittedStatus(t *testing.T) {
    tracer, recorder := newDecoratorTestTracer(t)

    decorator, decoratorErr := NewHandlerDecorator(tracer, HandlerDecoratorConfig{})
    if nil != decoratorErr {
        t.Fatalf("unexpected decorator error: %v", decoratorErr)
    }

    aborting := nethttp.HandlerFunc(func(writer nethttp.ResponseWriter, request *nethttp.Request) {
        writer.WriteHeader(nethttp.StatusOK)
        panic(nethttp.ErrAbortHandler)
    })

    func() {
        defer func() {
            if nethttp.ErrAbortHandler != recover() {
                t.Fatalf("expected the abort to travel on")
            }
        }()

        decorator(aborting).ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(nethttp.MethodGet, "/stream", nil))
    }()

    spans := recorder.Ended()
    if 1 != len(spans) {
        t.Fatalf("expected exactly one span, got %d", len(spans))
    }

    for _, attributeValue := range spans[0].Attributes() {
        if "http.response.status_code" == string(attributeValue.Key) && int64(nethttp.StatusOK) != attributeValue.Value.AsInt64() {
            t.Fatalf("expected the committed 200 recorded, got %d", attributeValue.Value.AsInt64())
        }
    }
}

func TestHandlerDecorator_RequiresTracer(t *testing.T) {
    if _, decoratorErr := NewHandlerDecorator(nil, HandlerDecoratorConfig{}); nil == decoratorErr {
        t.Fatalf("expected a nil tracer to be rejected")
    }
}

type unwrapOnlyResponseWriter struct {
    nethttp.ResponseWriter
}

func (instance *unwrapOnlyResponseWriter) Unwrap() nethttp.ResponseWriter {
    return instance.ResponseWriter
}

type hijackableResponseWriter struct {
    *httptest.ResponseRecorder
    hijacked bool
}

func (instance *hijackableResponseWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
    instance.hijacked = true

    return nil, nil, nil
}

func TestStatusRecordingResponseWriter_FlushReachesThroughAWrapperThatForwardsUnwrapAlone(t *testing.T) {
    inner := httptest.NewRecorder()
    recorder := &statusRecordingResponseWriter{ResponseWriter: &unwrapOnlyResponseWriter{ResponseWriter: inner}, statusCode: nethttp.StatusOK}

    recorder.Flush()

    if false == inner.Flushed {
        t.Fatalf("expected the flush to reach the writer behind the wrapper")
    }
}

type failingFlushResponseWriter struct {
    *httptest.ResponseRecorder
}

func (instance *failingFlushResponseWriter) FlushError() error {
    return errors.New("write: broken pipe")
}

func TestStatusRecordingResponseWriter_AFailedFlushKeepsTheStatusTheConnectionCarried(t *testing.T) {
    recorder := &statusRecordingResponseWriter{ResponseWriter: &failingFlushResponseWriter{ResponseRecorder: httptest.NewRecorder()}, statusCode: nethttp.StatusOK}

    recorder.Flush()
    recorder.WriteHeader(nethttp.StatusInternalServerError)

    if nethttp.StatusOK != recorder.statusCode {
        t.Fatalf("expected the status committed by the failed flush, got %d", recorder.statusCode)
    }
}

func TestStatusRecordingResponseWriter_AResponseControllerAboveItReadsTheFlushError(t *testing.T) {
    recorder := &statusRecordingResponseWriter{ResponseWriter: &failingFlushResponseWriter{ResponseRecorder: httptest.NewRecorder()}, statusCode: nethttp.StatusOK}

    if flushErr := nethttp.NewResponseController(recorder).Flush(); nil == flushErr {
        t.Fatalf("expected the connection's flush error answered through the decorator's writer")
    }

    if false == recorder.wroteHeader {
        t.Fatalf("expected the failed flush to record the commit")
    }
}

type plainResponseWriter struct {
    header nethttp.Header
}

func (instance *plainResponseWriter) Header() nethttp.Header {
    return instance.header
}

func (instance *plainResponseWriter) Write(payload []byte) (int, error) {
    return len(payload), nil
}

func (instance *plainResponseWriter) WriteHeader(statusCode int) {
}

func TestStatusRecordingResponseWriter_AFlushWithNoFlusherLeavesTheHeaderUnwritten(t *testing.T) {
    recorder := &statusRecordingResponseWriter{ResponseWriter: &plainResponseWriter{header: nethttp.Header{}}, statusCode: nethttp.StatusOK}

    recorder.Flush()
    recorder.WriteHeader(nethttp.StatusNotFound)

    if nethttp.StatusNotFound != recorder.statusCode {
        t.Fatalf("expected the status the handler wrote after a flush that committed nothing, got %d", recorder.statusCode)
    }
}

func TestStatusRecordingResponseWriter_HijackReachesThroughAWrapperThatForwardsUnwrapAlone(t *testing.T) {
    inner := &hijackableResponseWriter{ResponseRecorder: httptest.NewRecorder()}
    recorder := &statusRecordingResponseWriter{ResponseWriter: &unwrapOnlyResponseWriter{ResponseWriter: inner}, statusCode: nethttp.StatusOK}

    if _, _, hijackErr := recorder.Hijack(); nil != hijackErr || false == inner.hijacked || false == recorder.hijacked {
        t.Fatalf("expected the hijack to reach the writer behind the wrapper, got %v", hijackErr)
    }
}

func TestStatusRecordingResponseWriter_AnUpgradeIsObservedAsSwitchingProtocolsWhateverWasWritten(t *testing.T) {
    if statusCode := (&statusRecordingResponseWriter{statusCode: nethttp.StatusInternalServerError, hijacked: true}).observedStatusCode(); nethttp.StatusSwitchingProtocols != statusCode {
        t.Fatalf("expected %d for a hijacked connection, got %d", nethttp.StatusSwitchingProtocols, statusCode)
    }

    if statusCode := (&statusRecordingResponseWriter{statusCode: nethttp.StatusInternalServerError}).observedStatusCode(); nethttp.StatusInternalServerError != statusCode {
        t.Fatalf("expected the written %d, got %d", nethttp.StatusInternalServerError, statusCode)
    }
}

func TestHandlerDecorator_AnUpgradedConnectionIsTracedAsSwitchingProtocols(t *testing.T) {
    tracer, recorder := newDecoratorTestTracer(t)

    decorator, decoratorErr := NewHandlerDecorator(tracer, HandlerDecoratorConfig{})
    if nil != decoratorErr {
        t.Fatalf("unexpected decorator error: %v", decoratorErr)
    }

    upgrading := nethttp.HandlerFunc(func(writer nethttp.ResponseWriter, request *nethttp.Request) {
        if _, _, hijackErr := nethttp.NewResponseController(writer).Hijack(); nil != hijackErr {
            t.Errorf("unexpected hijack error: %v", hijackErr)
        }
    })

    decorator(upgrading).ServeHTTP(&hijackableResponseWriter{ResponseRecorder: httptest.NewRecorder()}, httptest.NewRequest(nethttp.MethodGet, "/socket", nil))

    spans := recorder.Ended()
    if 1 != len(spans) {
        t.Fatalf("expected exactly one lifecycle span, got %d", len(spans))
    }

    for _, spanAttribute := range spans[0].Attributes() {
        if "http.response.status_code" == string(spanAttribute.Key) {
            if nethttp.StatusSwitchingProtocols != int(spanAttribute.Value.AsInt64()) {
                t.Fatalf("expected the upgraded connection traced as %d, got %d", nethttp.StatusSwitchingProtocols, spanAttribute.Value.AsInt64())
            }

            return
        }
    }

    t.Fatal("expected the lifecycle span to carry a status attribute")
}

func TestStatusRecordingResponseWriter_AnEarlyHintIsNotRecordedAsTheFinalStatus(t *testing.T) {
    recorder := &statusRecordingResponseWriter{ResponseWriter: httptest.NewRecorder(), statusCode: nethttp.StatusOK}

    recorder.WriteHeader(nethttp.StatusEarlyHints)
    recorder.WriteHeader(nethttp.StatusServiceUnavailable)

    if nethttp.StatusServiceUnavailable != recorder.observedStatusCode() {
        t.Fatalf("expected the final %d after an early hint, got %d", nethttp.StatusServiceUnavailable, recorder.observedStatusCode())
    }
}

/* a real server, because httptest.ResponseRecorder takes a 1xx as the final status and refuses the body written after it */
func TestStatusRecordingResponseWriter_AWriteAfterALoneEarlyHintRecordsTheImplicitOk(t *testing.T) {
    recorded := make(chan *statusRecordingResponseWriter, 1)
    server := httptest.NewServer(nethttp.HandlerFunc(func(writer nethttp.ResponseWriter, request *nethttp.Request) {
        recorder := &statusRecordingResponseWriter{ResponseWriter: writer, statusCode: nethttp.StatusOK}

        recorder.WriteHeader(nethttp.StatusEarlyHints)
        if _, writeErr := recorder.Write([]byte("body")); nil != writeErr {
            t.Errorf("write: %v", writeErr)
        }

        recorded <- recorder
    }))
    defer server.Close()

    response, getErr := server.Client().Get(server.URL)
    if nil != getErr {
        t.Fatalf("get: %v", getErr)
    }
    defer response.Body.Close()

    body, readErr := io.ReadAll(response.Body)
    if nil != readErr {
        t.Fatalf("read: %v", readErr)
    }
    if nethttp.StatusOK != response.StatusCode || "body" != string(body) {
        t.Fatalf("expected the client to receive %d with the body, got %d %q", nethttp.StatusOK, response.StatusCode, body)
    }

    recorder := <-recorded
    if nethttp.StatusOK != recorder.observedStatusCode() || false == recorder.wroteHeader {
        t.Fatalf("expected the implicit %d committed by the write, got %d (committed %v)", nethttp.StatusOK, recorder.observedStatusCode(), recorder.wroteHeader)
    }
}

func TestStatusRecordingResponseWriter_SwitchingProtocolsIsRecordedAsTheFinalStatus(t *testing.T) {
    recorder := &statusRecordingResponseWriter{ResponseWriter: httptest.NewRecorder(), statusCode: nethttp.StatusOK}

    recorder.WriteHeader(nethttp.StatusSwitchingProtocols)
    recorder.WriteHeader(nethttp.StatusInternalServerError)

    if nethttp.StatusSwitchingProtocols != recorder.observedStatusCode() {
        t.Fatalf("expected %d to be recorded, got %d", nethttp.StatusSwitchingProtocols, recorder.observedStatusCode())
    }
}

type cyclicControlWriter struct {
    nethttp.ResponseWriter
}

func (instance *cyclicControlWriter) FlushError() error {
    return newCyclicChainError()
}

func (instance *cyclicControlWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
    return nil, nil, newCyclicChainError()
}

func TestStatusRecordingResponseWriter_ReturnsOnACyclicChain(t *testing.T) {
    writer := &statusRecordingResponseWriter{ResponseWriter: &cyclicControlWriter{ResponseWriter: httptest.NewRecorder()}}

    assertReturnsOnACyclicChain(t, func() {
        writer.Flush()

        if _, _, hijackErr := writer.Hijack(); nil == hijackErr {
            t.Error("expected the hijack's failure")
        }
    })
}

func TestHandlerDecorator_TheLifecycleSeamRecordsOneHistogramInSecondsOutsideTheReservedNamespace(t *testing.T) {
    reader := sdkmetric.NewManualReader()
    meter := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("lifecycle")

    decorator, decoratorErr := NewHandlerDecorator(tracenoop.NewTracerProvider().Tracer("lifecycle"), HandlerDecoratorConfig{Meter: meter})
    if nil != decoratorErr {
        t.Fatalf("decorator: %v", decoratorErr)
    }

    handler := decorator(nethttp.HandlerFunc(func(writer nethttp.ResponseWriter, request *nethttp.Request) {
        writer.WriteHeader(nethttp.StatusNoContent)
    }))
    handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(nethttp.MethodGet, "/x", nil))

    instrument, point := collectHistogram(t, reader, "melody.http.server.lifecycle.duration")
    if "s" != instrument.Unit || false == reflect.DeepEqual(conventionDurationBoundaries, point.Bounds) {
        t.Fatalf("expected seconds and the conventions' boundaries, got %q %v", instrument.Unit, point.Bounds)
    }

    if status, hasStatus := point.Attributes.Value(attribute.Key("http.response.status_code")); false == hasStatus || attribute.INT64 != status.Type() || 204 != status.AsInt64() {
        t.Fatalf("expected an integer status 204, got %v", status)
    }

    names := instrumentNames(t, reader)
    if 1 != len(names) {
        t.Fatalf("expected the one lifecycle histogram, got %v", names)
    }
}

func TestHandlerDecorator_TheHistogramExemplarCarriesTheDecoratorsSpan(t *testing.T) {
    reader := sdkmetric.NewManualReader()
    meter := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("lifecycle")
    tracer, recorder := newDecoratorTestTracer(t)

    decorator, decoratorErr := NewHandlerDecorator(tracer, HandlerDecoratorConfig{Meter: meter})
    if nil != decoratorErr {
        t.Fatalf("decorator: %v", decoratorErr)
    }

    decorator(nethttp.HandlerFunc(func(writer nethttp.ResponseWriter, request *nethttp.Request) {
        writer.WriteHeader(nethttp.StatusNoContent)
    })).ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(nethttp.MethodGet, "/x", nil))

    _, point := collectHistogram(t, reader, "melody.http.server.lifecycle.duration")
    ended := recorder.Ended()
    if 1 != len(ended) || 1 != len(point.Exemplars) {
        t.Fatalf("expected one span and one exemplar, got %d and %v", len(ended), point.Exemplars)
    }

    spanId := ended[0].SpanContext().SpanID()
    if false == reflect.DeepEqual(spanId[:], point.Exemplars[0].SpanID) {
        t.Fatalf("expected the exemplar on the decorator's span %s, got %x", spanId, point.Exemplars[0].SpanID)
    }
}

func TestNewHandlerDecorator_DurationBoundariesWithoutAMeterAreRefused(t *testing.T) {
    _, decoratorErr := NewHandlerDecorator(tracenoop.NewTracerProvider().Tracer("boundaries"), HandlerDecoratorConfig{DurationBoundaries: []float64{1, 2}})
    if nil == decoratorErr || false == strings.Contains(decoratorErr.Error(), "HandlerDecoratorConfig.DurationBoundaries is set without HandlerDecoratorConfig.Meter") {
        t.Fatalf("expected DurationBoundaries without a Meter refused naming both, got %v", decoratorErr)
    }
}

func TestNewHandlerDecorator_AnEmptyDurationBoundariesListIsRefused(t *testing.T) {
    meter := sdkmetric.NewMeterProvider(sdkmetric.WithReader(sdkmetric.NewManualReader())).Meter("empty")

    _, decoratorErr := NewHandlerDecorator(tracenoop.NewTracerProvider().Tracer("boundaries"), HandlerDecoratorConfig{Meter: meter, DurationBoundaries: []float64{}})
    if nil == decoratorErr || false == strings.Contains(decoratorErr.Error(), "HandlerDecoratorConfig.DurationBoundaries is empty") {
        t.Fatalf("expected an empty DurationBoundaries refused naming the field, got %v", decoratorErr)
    }
}

/* the kernel publishes its policy ahead of the decorator, as the application does; nil serves it under no kernel */
func tracedThroughDecorator(t *testing.T, tracer trace.Tracer, config HandlerDecoratorConfig, trustedProxyList []string) {
    t.Helper()

    decorator, decoratorErr := NewHandlerDecorator(tracer, config)
    if nil != decoratorErr {
        t.Fatalf("unexpected decorator error: %v", decoratorErr)
    }

    request := httptest.NewRequest(nethttp.MethodGet, "/orders/42", nil)
    request.Header.Set("traceparent", clientTraceparent)

    handler := decorator(nethttp.HandlerFunc(func(writer nethttp.ResponseWriter, _ *nethttp.Request) {
        writer.WriteHeader(nethttp.StatusOK)
    }))
    if nil != trustedProxyList {
        handler = inboundTraceKernel(trustedProxyList).PublishForwardedHeadersPolicy(handler)
    }

    handler.ServeHTTP(httptest.NewRecorder(), request)
}

func TestHandlerDecorator_AnUntrustedPeerStartsANewTraceTheSamplerDecides(t *testing.T) {
    for name, trustedProxyList := range map[string][]string{"no kernel": nil, "a kernel trusting another range": {"10.0.0.0/8"}} {
        neverTracer, neverRecorder := samplerTracer(sdktrace.ParentBased(sdktrace.NeverSample()))
        tracedThroughDecorator(t, neverTracer, HandlerDecoratorConfig{}, trustedProxyList)

        if 0 != len(neverRecorder.Ended()) {
            t.Fatalf("%s: expected the sampler to decide over the client's sampled flag, got %d spans", name, len(neverRecorder.Ended()))
        }

        alwaysTracer, alwaysRecorder := samplerTracer(sdktrace.AlwaysSample())
        tracedThroughDecorator(t, alwaysTracer, HandlerDecoratorConfig{}, trustedProxyList)

        spans := alwaysRecorder.Ended()
        if 1 != len(spans) || clientTraceId == spans[0].SpanContext().TraceID().String() || true == spans[0].Parent().IsValid() {
            t.Fatalf("%s: expected a new root span under a trace id of its own, got %v", name, spans)
        }
    }
}

func TestHandlerDecorator_ATrustedPeerKeepsTheClientsTrace(t *testing.T) {
    tracer, recorder := samplerTracer(sdktrace.ParentBased(sdktrace.NeverSample()))
    tracedThroughDecorator(t, tracer, HandlerDecoratorConfig{}, []string{httptestPeerRange})

    spans := recorder.Ended()
    if 1 != len(spans) || clientTraceId != spans[0].SpanContext().TraceID().String() || "00f067aa0ba902b7" != spans[0].Parent().SpanID().String() {
        t.Fatalf("expected the remote span as the parent of a sampled span, got %v", spans)
    }
}

func TestHandlerDecorator_TheDoorBelievesEveryPeer(t *testing.T) {
    tracer, recorder := samplerTracer(sdktrace.ParentBased(sdktrace.NeverSample()))
    tracedThroughDecorator(t, tracer, HandlerDecoratorConfig{InboundTraceContextTrusted: true}, nil)

    spans := recorder.Ended()
    if 1 != len(spans) || clientTraceId != spans[0].SpanContext().TraceID().String() {
        t.Fatalf("expected the door to keep the client's trace, got %v", spans)
    }
}

type mapEnvironmentSource struct {
    values map[string]string
}

func (instance *mapEnvironmentSource) Load(ctx context.Context) (map[string]string, error) {
    copied := make(map[string]string, len(instance.values))
    for key, value := range instance.values {
        copied[key] = value
    }

    return copied, nil
}

func newKernelTestContainer() containercontract.Container {
    serviceContainer := container.NewContainer(container.ContainerConfig{})

    serviceContainer.MustRegister(logging.ServiceLogger, func(resolver containercontract.Resolver) (loggingcontract.Logger, error) {
        return logging.NewNopLogger(), nil
    }, container.RegisterOptions{})

    serviceContainer.MustRegister(config.ServiceConfig, func(resolver containercontract.Resolver) (configcontract.Configuration, error) {
        environment, environmentErr := config.NewEnvironment(context.Background(), &mapEnvironmentSource{values: map[string]string{config.EnvironmentNameKey: config.EnvironmentDevelopment}})
        if nil != environmentErr {
            return nil, environmentErr
        }

        return config.NewConfiguration(environment, "/tmp/melody", config.ConfigurationConfig{})
    }, container.RegisterOptions{})

    serviceContainer.MustRegister(session.ServiceSessionManager, func(resolver containercontract.Resolver) (sessioncontract.Manager, error) {
        return session.NewManager(session.NewInMemoryStorage(session.InMemoryStorageConfig{}), session.ManagerConfig{Ttl: bound.Of(30 * time.Minute)}), nil
    }, container.RegisterOptions{})

    serviceContainer.MustRegister(event.ServiceEventDispatcher, func(resolver containercontract.Resolver) (eventcontract.EventDispatcher, error) {
        return event.NewEventDispatcher(event.EventDispatcherConfig{Clock: clock.NewSystemClock()}), nil
    }, container.RegisterOptions{})

    return serviceContainer
}

type routeSpanCase struct {
    method                string
    target                string
    config                HandlerDecoratorConfig
    refuseInKernelRequest bool
    panicAfterKernel        bool
}

func serveThroughDecoratedKernel(t *testing.T, testCase routeSpanCase) tracetest.SpanStubs {
    t.Helper()

    tracer, recorder := newDecoratorTestTracer(t)

    decorator, decoratorErr := NewHandlerDecorator(tracer, testCase.config)
    if nil != decoratorErr {
        t.Fatalf("unexpected decorator error: %v", decoratorErr)
    }

    router := melodyhttp.NewRouter()
    router.Handle("/reset/:token", func(runtimeInstance containercontract.Runtime, writer nethttp.ResponseWriter, request httpcontract.Request) (httpcontract.Response, error) {
        return melodyhttp.TextResponse(nethttp.StatusOK, "handler"), nil
    }, melodyhttp.RouteOptions{Methods: []string{nethttp.MethodGet}})

    serviceContainer := newKernelTestContainer()

    if true == testCase.refuseInKernelRequest {
        dispatcher := event.EventDispatcherMustFromResolver(t.Context(), serviceContainer)
        dispatcher.AddListener(kernelcontract.EventKernelRequest, func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
            eventValue.Payload().(*melodyhttp.KernelRequestEvent).Refuse(exception.Forbidden("refused"))

            return nil
        }, eventcontract.ListenerConfig{})
    }

    var inner nethttp.Handler = melodyhttp.NewKernel(router, melodyhttp.KernelConfig{}).ServeHttp(serviceContainer)
    if true == testCase.panicAfterKernel {
        kernelHandler := inner
        inner = nethttp.HandlerFunc(func(writer nethttp.ResponseWriter, request *nethttp.Request) {
            kernelHandler.ServeHTTP(writer, request)
            panic("after the kernel")
        })
    }

    func() {
        defer func() {
            recoveredValue := recover()
            if true == testCase.panicAfterKernel && nil == recoveredValue {
                t.Fatalf("expected the decorator to re-raise the panic")
            }
        }()

        decorator(inner).ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(testCase.method, testCase.target, nil))
    }()

    spans := tracetest.SpanStubsFromReadOnlySpans(recorder.Ended())
    if 1 != len(spans) {
        t.Fatalf("expected one lifecycle span, got %d", len(spans))
    }

    return spans
}

func spanAttributeValue(attributes []attribute.KeyValue, key string) (string, bool) {
    for _, spanAttribute := range attributes {
        if key == string(spanAttribute.Key) {
            return spanAttribute.Value.Emit(), true
        }
    }

    return "", false
}

func assertRouteSpan(t *testing.T, name string, span tracetest.SpanStub, expectedName string, expectedRoute string, expectedPath string) {
    t.Helper()

    if expectedName != span.Name {
        t.Fatalf("%s: expected the span name %q, got %q", name, expectedName, span.Name)
    }

    route, hasRoute := spanAttributeValue(span.Attributes, "http.route")
    if ("" != expectedRoute) != hasRoute || expectedRoute != route {
        t.Fatalf("%s: expected http.route %q, got %q (present %v)", name, expectedRoute, route, hasRoute)
    }

    path, hasPath := spanAttributeValue(span.Attributes, "url.path")
    if ("" != expectedPath) != hasPath || expectedPath != path {
        t.Fatalf("%s: expected url.path %q, got %q (present %v)", name, expectedPath, path, hasPath)
    }

    if "" != expectedPath {
        return
    }

    if true == strings.Contains(span.Name, "SECRET-TOKEN") {
        t.Fatalf("%s: the span name %q carries the secret segment", name, span.Name)
    }

    for _, spanAttribute := range span.Attributes {
        if true == strings.Contains(spanAttribute.Value.Emit(), "SECRET-TOKEN") {
            t.Fatalf("%s: the attribute %s carries the secret segment", name, spanAttribute.Key)
        }
    }
}

func TestHandlerDecorator_TheLifecycleSpanCarriesTheRoutePatternAndNotTheRawPath(t *testing.T) {
    for _, testCase := range []struct {
        name          string
        routeSpanCase routeSpanCase
        expectedName  string
        expectedRoute string
        expectedPath  string
    }{
        {"a matched route", routeSpanCase{method: nethttp.MethodGet, target: "/reset/SECRET-TOKEN"}, "GET /reset/:token", "/reset/:token", ""},
        {"a head served by the get route", routeSpanCase{method: nethttp.MethodHead, target: "/reset/SECRET-TOKEN"}, "HEAD /reset/:token", "/reset/:token", ""},
        {"a request a kernel.request listener refuses", routeSpanCase{method: nethttp.MethodGet, target: "/reset/SECRET-TOKEN", refuseInKernelRequest: true}, "GET /reset/:token", "/reset/:token", ""},
        {"a path no route claims", routeSpanCase{method: nethttp.MethodGet, target: "/elsewhere/SECRET-TOKEN"}, "GET", "", ""},
        {"a panic after the kernel returned", routeSpanCase{method: nethttp.MethodGet, target: "/reset/SECRET-TOKEN", panicAfterKernel: true}, "GET /reset/:token", "/reset/:token", ""},
        {"a method the route does not answer", routeSpanCase{method: nethttp.MethodPost, target: "/reset/SECRET-TOKEN"}, "POST", "", ""},
        {"an automatically answered options", routeSpanCase{method: nethttp.MethodOptions, target: "/reset/SECRET-TOKEN"}, "OPTIONS", "", ""},
        {"a query stays out", routeSpanCase{method: nethttp.MethodGet, target: "/reset/SECRET-TOKEN?signature=SECRET-TOKEN"}, "GET /reset/:token", "/reset/:token", ""},
        {"the raw path door on a path no route claims", routeSpanCase{method: nethttp.MethodGet, target: "/elsewhere/SECRET-TOKEN", config: HandlerDecoratorConfig{RawPathRecorded: true}}, "GET", "", "/elsewhere/SECRET-TOKEN"},
        {"the raw path door", routeSpanCase{method: nethttp.MethodGet, target: "/reset/SECRET-TOKEN", config: HandlerDecoratorConfig{RawPathRecorded: true}}, "GET /reset/:token", "/reset/:token", "/reset/SECRET-TOKEN"},
    } {
        spans := serveThroughDecoratedKernel(t, testCase.routeSpanCase)

        assertRouteSpan(t, testCase.name, spans[0], testCase.expectedName, testCase.expectedRoute, testCase.expectedPath)
    }
}

func newRouteTestKernel() nethttp.Handler {
    router := melodyhttp.NewRouter()
    router.Handle("/reset/:token", func(runtimeInstance containercontract.Runtime, writer nethttp.ResponseWriter, request httpcontract.Request) (httpcontract.Response, error) {
        return melodyhttp.TextResponse(nethttp.StatusOK, "handler"), nil
    }, melodyhttp.RouteOptions{Methods: []string{nethttp.MethodGet}})

    return melodyhttp.NewKernel(router, melodyhttp.KernelConfig{}).ServeHttp(newKernelTestContainer())
}

func TestHandlerDecorator_NestedDecoratorsBothNameTheirSpanByTheRoute(t *testing.T) {
    tracer, recorder := newDecoratorTestTracer(t)

    decorator, decoratorErr := NewHandlerDecorator(tracer, HandlerDecoratorConfig{})
    if nil != decoratorErr {
        t.Fatalf("unexpected decorator error: %v", decoratorErr)
    }

    decorator(decorator(newRouteTestKernel())).ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(nethttp.MethodGet, "/reset/SECRET-TOKEN", nil))

    spans := tracetest.SpanStubsFromReadOnlySpans(recorder.Ended())
    if 2 != len(spans) {
        t.Fatalf("expected two lifecycle spans, got %d", len(spans))
    }

    for _, span := range spans {
        assertRouteSpan(t, "nested", span, "GET /reset/:token", "/reset/:token", "")
    }
}

func TestHandlerDecorator_AKernelServedOnAnotherGoroutineIsReadWithoutARace(t *testing.T) {
    tracer, _ := newDecoratorTestTracer(t)

    decorator, decoratorErr := NewHandlerDecorator(tracer, HandlerDecoratorConfig{})
    if nil != decoratorErr {
        t.Fatalf("unexpected decorator error: %v", decoratorErr)
    }

    handler := decorator(nethttp.TimeoutHandler(newRouteTestKernel(), time.Nanosecond, "timeout"))

    var waitGroup sync.WaitGroup
    for range 50 {
        waitGroup.Add(1)
        go func() {
            defer waitGroup.Done()
            handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(nethttp.MethodGet, "/reset/SECRET-TOKEN", nil))
        }()
    }
    waitGroup.Wait()
}
