package opentelemetry

import (
    "errors"
    "fmt"
    "io"
    nethttp "net/http"
    "net/http/httptest"
    "strconv"
    "strings"
    "testing"
    "time"

    "github.com/prometheus/client_golang/prometheus"
    "go.opentelemetry.io/otel/codes"

    "github.com/precision-soft/melody/v3/exception"
    melodyhttp "github.com/precision-soft/melody/v3/http"
    httpcontract "github.com/precision-soft/melody/v3/http/contract"
    runtimecontract "github.com/precision-soft/melody/v3/runtime/contract"
    "github.com/precision-soft/melody/v3/security"
)

func TestNormalizedMethod(t *testing.T) {
    standard := []string{"GET", "HEAD", "POST", "PUT", "PATCH", "DELETE", "CONNECT", "OPTIONS", "TRACE"}
    for _, method := range standard {
        if normalized := normalizedMethod(method); method != normalized {
            t.Fatalf("expected standard method %q to be preserved, got %q", method, normalized)
        }
    }

    for _, method := range []string{"BREW", "XYZZY", "M0001", "get", ""} {
        if normalized := normalizedMethod(method); "_OTHER" != normalized {
            t.Fatalf("expected non-standard method %q to normalize to _OTHER, got %q", method, normalized)
        }
    }
}

func TestMetricsMiddleware_RequiresMeter(t *testing.T) {
    if _, middlewareErr := NewMetricsMiddleware(nil); nil == middlewareErr {
        t.Fatalf("expected a nil meter to be rejected")
    }
}

func TestMetricsMiddleware_RecordsRequestMetrics(t *testing.T) {
    meter, registry, meterErr := NewPrometheusMeter("melody-test")
    if nil != meterErr {
        t.Fatalf("meter: %v", meterErr)
    }

    middleware, middlewareErr := NewMetricsMiddleware(meter)
    if nil != middlewareErr {
        t.Fatalf("middleware: %v", middlewareErr)
    }

    request, runtimeInstance := testRequestAndRuntime()
    handler := middleware(okHandler())

    if _, handlerErr := handler(runtimeInstance, httptest.NewRecorder(), request); nil != handlerErr {
        t.Fatalf("handler: %v", handlerErr)
    }

    families, gatherErr := registry.Gather()
    if nil != gatherErr {
        t.Fatalf("gather: %v", gatherErr)
    }

    found := false
    for _, family := range families {
        if true == strings.Contains(family.GetName(), "http_server_request") {
            found = true
        }
    }

    if false == found {
        t.Fatalf("expected an http_server_request metric to be recorded")
    }
}

func TestMetricsMiddleware_RecordsServerErrorStatusWhenHandlerReturnsError(t *testing.T) {
    meter, registry, meterErr := NewPrometheusMeter("melody-test-error")
    if nil != meterErr {
        t.Fatalf("meter: %v", meterErr)
    }

    middleware, middlewareErr := NewMetricsMiddleware(meter)
    if nil != middlewareErr {
        t.Fatalf("middleware: %v", middlewareErr)
    }

    request, runtimeInstance := testRequestAndRuntime()
    handler := middleware(func(runtimeInstance runtimecontract.Runtime, writer nethttp.ResponseWriter, request httpcontract.Request) (httpcontract.Response, error) {
        return nil, errors.New("boom")
    })

    if _, handlerErr := handler(runtimeInstance, httptest.NewRecorder(), request); nil == handlerErr {
        t.Fatalf("expected the handler error to propagate")
    }

    families, gatherErr := registry.Gather()
    if nil != gatherErr {
        t.Fatalf("gather: %v", gatherErr)
    }

    statusFound := ""
    for _, family := range families {
        if false == strings.Contains(family.GetName(), "http_server_request") {
            continue
        }
        for _, metricInstance := range family.GetMetric() {
            for _, label := range metricInstance.GetLabel() {
                if "http_response_status_code" == label.GetName() {
                    statusFound = label.GetValue()
                }
            }
        }
    }

    if "500" != statusFound {
        t.Fatalf("expected the status_code label to be 500 for an errored request, got %q", statusFound)
    }
}

func TestMetricsMiddleware_ReadsTheStatusADirectWriterCommitted(t *testing.T) {
    meter, registry, meterErr := NewPrometheusMeter("melody-direct-writer-test")
    if nil != meterErr {
        t.Fatalf("meter: %v", meterErr)
    }

    middleware, middlewareErr := NewMetricsMiddleware(meter)
    if nil != middlewareErr {
        t.Fatalf("middleware: %v", middlewareErr)
    }

    directWriter := func(runtimeInstance runtimecontract.Runtime, writer nethttp.ResponseWriter, request httpcontract.Request) (httpcontract.Response, error) {
        writer.WriteHeader(nethttp.StatusServiceUnavailable)

        return nil, nil
    }

    request, runtimeInstance := testRequestAndRuntime()

    if _, handlerErr := middleware(directWriter)(runtimeInstance, httptest.NewRecorder(), request); nil != handlerErr {
        t.Fatalf("handler: %v", handlerErr)
    }

    if false == gatheredStatusLabels(t, registry)["503"] {
        t.Fatalf("expected the directly committed 503 to be recorded instead of the constructor's 200, got %v", gatheredStatusLabels(t, registry))
    }
}

func TestMetricsMiddleware_AnEarlyHintDoesNotHideTheFinalStatus(t *testing.T) {
    meter, registry, meterErr := NewPrometheusMeter("melody-early-hint-test")
    if nil != meterErr {
        t.Fatalf("meter: %v", meterErr)
    }

    middleware, middlewareErr := NewMetricsMiddleware(meter)
    if nil != middlewareErr {
        t.Fatalf("middleware: %v", middlewareErr)
    }

    directWriter := func(runtimeInstance runtimecontract.Runtime, writer nethttp.ResponseWriter, request httpcontract.Request) (httpcontract.Response, error) {
        writer.WriteHeader(nethttp.StatusEarlyHints)
        writer.WriteHeader(nethttp.StatusServiceUnavailable)

        return nil, nil
    }

    request, runtimeInstance := testRequestAndRuntime()

    if _, handlerErr := middleware(directWriter)(runtimeInstance, httptest.NewRecorder(), request); nil != handlerErr {
        t.Fatalf("handler: %v", handlerErr)
    }

    labels := gatheredStatusLabels(t, registry)
    if false == labels["503"] || true == labels["103"] {
        t.Fatalf("expected the final 503 and no 103, got %v", labels)
    }
}

/* typedNilProneResponse accessors dereference the receiver on purpose: a body ignoring it would run on a nil pointer */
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
    meter, registry, meterErr := NewPrometheusMeter("melody-typed-nil-test")
    if nil != meterErr {
        t.Fatalf("meter: %v", meterErr)
    }

    middleware, middlewareErr := NewMetricsMiddleware(meter)
    if nil != middlewareErr {
        t.Fatalf("middleware: %v", middlewareErr)
    }

    typedNilHandler := func(runtimeInstance runtimecontract.Runtime, writer nethttp.ResponseWriter, request httpcontract.Request) (httpcontract.Response, error) {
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

func gatheredStatusLabels(t *testing.T, registry *prometheus.Registry) map[string]bool {
    t.Helper()

    families, gatherErr := registry.Gather()
    if nil != gatherErr {
        t.Fatalf("gather: %v", gatherErr)
    }

    statuses := map[string]bool{}
    for _, family := range families {
        for _, metricInstance := range family.GetMetric() {
            for _, label := range metricInstance.GetLabel() {
                if "http_response_status_code" == label.GetName() {
                    statuses[label.GetValue()] = true
                }
            }
        }
    }

    return statuses
}

func TestMetricsMiddleware_RecordsTheClientStatusOfAnHttpExceptionError(t *testing.T) {
    meter, registry, meterErr := NewPrometheusMeter("melody-http-exception-test")
    if nil != meterErr {
        t.Fatalf("meter: %v", meterErr)
    }

    middleware, middlewareErr := NewMetricsMiddleware(meter)
    if nil != middlewareErr {
        t.Fatalf("middleware: %v", middlewareErr)
    }

    request, runtimeInstance := testRequestAndRuntime()
    handler := middleware(func(runtimeInstance runtimecontract.Runtime, writer nethttp.ResponseWriter, request httpcontract.Request) (httpcontract.Response, error) {
        return nil, exception.NewHttpException(nethttp.StatusNotFound, "not found")
    })

    if _, handlerErr := handler(runtimeInstance, httptest.NewRecorder(), request); nil == handlerErr {
        t.Fatalf("expected the handler error to propagate")
    }

    labels := gatheredStatusLabels(t, registry)
    if false == labels["404"] {
        t.Fatalf("expected a handled 404 to be recorded at its client-facing status, not folded into 5xx, got %v", labels)
    }
    if true == labels["500"] {
        t.Fatalf("expected the deliberate 404 not to be recorded as a server error, got %v", labels)
    }
}

func TestStatusCodeForError_MapsHttpExceptionsAtTheirOwnStatusABodyLimitTo413AndDefaultsToFiveHundred(t *testing.T) {
    if 404 != statusCodeForError(exception.NewHttpException(nethttp.StatusNotFound, "not found")) {
        t.Fatalf("expected a 404 http exception to map to 404")
    }
    if nethttp.StatusBadGateway != statusCodeForError(exception.NewHttpException(nethttp.StatusBadGateway, "upstream")) {
        t.Fatalf("expected a 502 http exception graphed at the 502 the kernel sends")
    }
    if nethttp.StatusRequestEntityTooLarge != statusCodeForError(fmt.Errorf("read body: %w", &nethttp.MaxBytesError{Limit: 16})) {
        t.Fatalf("expected a body past its limit graphed at the 413 the kernel sends")
    }
    if nethttp.StatusInternalServerError != statusCodeForError(errors.New("plain")) {
        t.Fatalf("expected a non-http error to be a server error")
    }
}

func TestCompletedStatusCode_ACommittedStatusDecidesThenTheErrorThenTheResponseThenTheWriter(t *testing.T) {
    uncommittedRecorder := &statusRecordingResponseWriter{statusCode: nethttp.StatusAccepted}

    cases := map[string]struct {
        handlerErr error
        response   httpcontract.Response
        recorder   *statusRecordingResponseWriter
        expected   int
    }{
        "committed status over error and response": {
            handlerErr: exception.NewHttpException(nethttp.StatusNotFound, "not found"),
            response:   &typedNilProneResponse{statusCode: nethttp.StatusCreated},
            recorder:   &statusRecordingResponseWriter{statusCode: nethttp.StatusAccepted, wroteHeader: true},
            expected:   nethttp.StatusAccepted,
        },
        "upgrade over error and response": {
            handlerErr: exception.NewHttpException(nethttp.StatusNotFound, "not found"),
            response:   &typedNilProneResponse{statusCode: nethttp.StatusCreated},
            recorder:   &statusRecordingResponseWriter{statusCode: nethttp.StatusOK, wroteHeader: true, hijacked: true},
            expected:   nethttp.StatusSwitchingProtocols,
        },
        "error over response": {
            handlerErr: exception.NewHttpException(nethttp.StatusNotFound, "not found"),
            response:   &typedNilProneResponse{statusCode: nethttp.StatusCreated},
            recorder:   uncommittedRecorder,
            expected:   nethttp.StatusNotFound,
        },
        "response over the writer": {response: &typedNilProneResponse{statusCode: nethttp.StatusCreated}, recorder: uncommittedRecorder, expected: nethttp.StatusCreated},
        "typed-nil response":       {response: (*typedNilProneResponse)(nil), recorder: uncommittedRecorder, expected: nethttp.StatusAccepted},
    }

    for name, testCase := range cases {
        t.Run(name, func(t *testing.T) {
            if statusCode := completedStatusCode(testCase.handlerErr, testCase.response, testCase.recorder); testCase.expected != statusCode {
                t.Fatalf("expected %d, got %d", testCase.expected, statusCode)
            }
        })
    }
}

func TestMetricsMiddleware_ACommittedStatusWinsOverWhatTheHandlerReturnsAfterIt(t *testing.T) {
    for name, returned := range map[string]func() (httpcontract.Response, error){
        "a returned response": func() (httpcontract.Response, error) {
            return melodyhttp.TextResponse(nethttp.StatusInternalServerError, "unused"), nil
        },
        "a returned error": func() (httpcontract.Response, error) {
            return nil, errors.New("failed after the commit")
        },
    } {
        t.Run(name, func(t *testing.T) {
            meter, registry, meterErr := NewPrometheusMeter("melody-committed-status-test")
            if nil != meterErr {
                t.Fatalf("meter: %v", meterErr)
            }

            middleware, middlewareErr := NewMetricsMiddleware(meter)
            if nil != middlewareErr {
                t.Fatalf("middleware: %v", middlewareErr)
            }

            committing := func(runtimeInstance runtimecontract.Runtime, writer nethttp.ResponseWriter, request httpcontract.Request) (httpcontract.Response, error) {
                writer.WriteHeader(nethttp.StatusAccepted)

                return returned()
            }

            request, runtimeInstance := testRequestAndRuntime()

            _, _ = middleware(committing)(runtimeInstance, httptest.NewRecorder(), request)

            labels := gatheredStatusLabels(t, registry)
            if false == labels["202"] || true == labels["500"] {
                t.Fatalf("expected the committed 202 and no 500, got %v", labels)
            }
        })
    }
}

type cyclicChainError struct {
    next error
}

func (instance *cyclicChainError) Error() string {
    return "cyclic link"
}

func (instance *cyclicChainError) Unwrap() error {
    return instance.next
}

func newCyclicChainError() *cyclicChainError {
    first := &cyclicChainError{}
    first.next = &cyclicChainError{next: first}

    return first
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

func TestStatusCodeForError_ReturnsOnACyclicChain(t *testing.T) {
    assertReturnsOnACyclicChain(t, func() {
        if 500 != statusCodeForError(newCyclicChainError()) {
            t.Error("expected a cyclic chain to read as a server failure")
        }
    })
}

func TestMiddlewares_APanicBeforeAnyHeaderCarriesTheStatusTheKernelAnswers(t *testing.T) {
    var typedNil *exception.HttpException

    for _, testCase := range []struct {
        name           string
        recovered      any
        expectedStatus int
        expectedCode   codes.Code
    }{
        {"an http exception", exception.NotFound("no order"), nethttp.StatusNotFound, codes.Unset},
        {"a wrapped http exception", exception.NewError("lookup failed", nil, exception.NewHttpException(nethttp.StatusConflict, "taken")), nethttp.StatusConflict, codes.Unset},
        {"a server http exception", exception.NewHttpException(nethttp.StatusBadGateway, "upstream"), nethttp.StatusBadGateway, codes.Error},
        {"a typed nil http exception", typedNil, nethttp.StatusInternalServerError, codes.Error},
        {"a marked outage", security.MarkInfrastructureFailure(errors.New("store down")), nethttp.StatusInternalServerError, codes.Error},
        {"a body past its limit", &nethttp.MaxBytesError{Limit: 1}, nethttp.StatusInternalServerError, codes.Error},
        {"a plain error", errors.New("broken"), nethttp.StatusInternalServerError, codes.Error},
        {"a string", "broken", nethttp.StatusInternalServerError, codes.Error},
    } {
        t.Run(testCase.name, func(t *testing.T) {
            meter, registry, meterErr := NewPrometheusMeter("panic")
            if nil != meterErr {
                t.Fatalf("meter: %v", meterErr)
            }

            metricsMiddleware, metricsErr := NewMetricsMiddleware(meter)
            if nil != metricsErr {
                t.Fatalf("metrics: %v", metricsErr)
            }

            tracer, spanRecorder := newDecoratorTestTracer(t)

            router := melodyhttp.NewRouter()
            router.Handle(nethttp.MethodGet, "/panics", func(runtimecontract.Runtime, nethttp.ResponseWriter, httpcontract.Request) (httpcontract.Response, error) {
                panic(testCase.recovered)
            })

            kernel := melodyhttp.NewKernel(router)
            kernel.Use(metricsMiddleware, NewTracingMiddleware(tracer, nil))

            recorder := httptest.NewRecorder()
            kernel.ServeHttp(newKernelTestContainer()).ServeHTTP(recorder, httptest.NewRequest(nethttp.MethodGet, "/panics", nil))

            if testCase.expectedStatus != recorder.Code {
                t.Fatalf("expected the client answered %d, got %d", testCase.expectedStatus, recorder.Code)
            }

            expectedLabel := strconv.Itoa(testCase.expectedStatus)
            if labels := gatheredStatusLabels(t, registry); 1 != len(labels) || false == labels[expectedLabel] {
                t.Errorf("expected the metric to carry %s, got %v", expectedLabel, labels)
            }

            span := spanRecorder.Ended()[0]
            status := ""
            for _, spanAttribute := range span.Attributes() {
                if "http.response.status_code" == string(spanAttribute.Key) {
                    status = spanAttribute.Value.Emit()
                }
            }

            if expectedLabel != status {
                t.Errorf("expected the span to carry %s, got %q", expectedLabel, status)
            }

            if testCase.expectedCode != span.Status().Code {
                t.Errorf("expected the span status %v, got %v", testCase.expectedCode, span.Status())
            }
        })
    }
}

func TestMiddlewares_APanicAfterACommittedHeaderIsAServerFailure(t *testing.T) {
    meter, registry, meterErr := NewPrometheusMeter("late-panic")
    if nil != meterErr {
        t.Fatalf("meter: %v", meterErr)
    }

    metricsMiddleware, metricsErr := NewMetricsMiddleware(meter)
    if nil != metricsErr {
        t.Fatalf("metrics: %v", metricsErr)
    }

    tracer, spanRecorder := newDecoratorTestTracer(t)
    request, runtimeInstance := testRequestAndRuntime()

    handler := metricsMiddleware(NewTracingMiddleware(tracer, nil)(func(_ runtimecontract.Runtime, writer nethttp.ResponseWriter, _ httpcontract.Request) (httpcontract.Response, error) {
        writer.WriteHeader(nethttp.StatusOK)
        panic(exception.NotFound("late"))
    }))

    func() {
        defer func() {
            if nil == recover() {
                t.Fatalf("expected the panic to travel on")
            }
        }()

        _, _ = handler(runtimeInstance, httptest.NewRecorder(), request)
    }()

    if labels := gatheredStatusLabels(t, registry); 1 != len(labels) || false == labels["500"] {
        t.Fatalf("expected the metric to carry 500, got %v", labels)
    }

    if span := spanRecorder.Ended()[0]; codes.Error != span.Status().Code {
        t.Fatalf("expected the span in error, got %v", span.Status())
    }
}
