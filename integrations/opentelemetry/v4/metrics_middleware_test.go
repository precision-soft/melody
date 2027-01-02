package opentelemetry

import (
    "crypto/tls"
    "errors"
    "fmt"
    nethttp "net/http"
    "net/http/httptest"
    "reflect"
    "strconv"
    "strings"
    "testing"
    "time"

    "github.com/prometheus/client_golang/prometheus"
    "go.opentelemetry.io/otel/attribute"
    "go.opentelemetry.io/otel/codes"
    sdkmetric "go.opentelemetry.io/otel/sdk/metric"

    "github.com/precision-soft/melody/v4/bound"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/exception"
    melodyhttp "github.com/precision-soft/melody/v4/http"
    httpcontract "github.com/precision-soft/melody/v4/http/contract"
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
    if _, middlewareErr := NewMetricsMiddleware(nil, MetricsMiddlewareConfig{}); nil == middlewareErr {
        t.Fatalf("expected a nil meter to be rejected")
    }
}

func TestMetricsMiddleware_RecordsRequestMetrics(t *testing.T) {
    prometheusMetrics, meterErr := NewPrometheusMetrics(PrometheusConfig{MeterName: "melody-test"})
    if nil != meterErr {
        t.Fatalf("meter: %v", meterErr)
    }
    meter, registry := prometheusMetrics.Meter(), prometheusMetrics.registry

    middleware, middlewareErr := NewMetricsMiddleware(meter, MetricsMiddlewareConfig{})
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
    prometheusMetrics, meterErr := NewPrometheusMetrics(PrometheusConfig{MeterName: "melody-test-error"})
    if nil != meterErr {
        t.Fatalf("meter: %v", meterErr)
    }
    meter, registry := prometheusMetrics.Meter(), prometheusMetrics.registry

    middleware, middlewareErr := NewMetricsMiddleware(meter, MetricsMiddlewareConfig{})
    if nil != middlewareErr {
        t.Fatalf("middleware: %v", middlewareErr)
    }

    request, runtimeInstance := testRequestAndRuntime()
    handler := middleware(func(runtimeInstance containercontract.Runtime, writer nethttp.ResponseWriter, request httpcontract.Request) (httpcontract.Response, error) {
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
    prometheusMetrics, meterErr := NewPrometheusMetrics(PrometheusConfig{MeterName: "melody-direct-writer-test"})
    if nil != meterErr {
        t.Fatalf("meter: %v", meterErr)
    }
    meter, registry := prometheusMetrics.Meter(), prometheusMetrics.registry

    middleware, middlewareErr := NewMetricsMiddleware(meter, MetricsMiddlewareConfig{})
    if nil != middlewareErr {
        t.Fatalf("middleware: %v", middlewareErr)
    }

    directWriter := func(runtimeInstance containercontract.Runtime, writer nethttp.ResponseWriter, request httpcontract.Request) (httpcontract.Response, error) {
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
    prometheusMetrics, meterErr := NewPrometheusMetrics(PrometheusConfig{MeterName: "melody-early-hint-test"})
    if nil != meterErr {
        t.Fatalf("meter: %v", meterErr)
    }
    meter, registry := prometheusMetrics.Meter(), prometheusMetrics.registry

    middleware, middlewareErr := NewMetricsMiddleware(meter, MetricsMiddlewareConfig{})
    if nil != middlewareErr {
        t.Fatalf("middleware: %v", middlewareErr)
    }

    directWriter := func(runtimeInstance containercontract.Runtime, writer nethttp.ResponseWriter, request httpcontract.Request) (httpcontract.Response, error) {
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
    prometheusMetrics, meterErr := NewPrometheusMetrics(PrometheusConfig{MeterName: "melody-http-exception-test"})
    if nil != meterErr {
        t.Fatalf("meter: %v", meterErr)
    }
    meter, registry := prometheusMetrics.Meter(), prometheusMetrics.registry

    middleware, middlewareErr := NewMetricsMiddleware(meter, MetricsMiddlewareConfig{})
    if nil != middlewareErr {
        t.Fatalf("middleware: %v", middlewareErr)
    }

    request, runtimeInstance := testRequestAndRuntime()
    handler := middleware(func(runtimeInstance containercontract.Runtime, writer nethttp.ResponseWriter, request httpcontract.Request) (httpcontract.Response, error) {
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
    if nethttp.StatusServiceUnavailable != statusCodeForError(exception.MarkInfrastructureFailure(errors.New("redis is down"))) {
        t.Fatal("expected a marked error labelled 503, the status the renderer answers")
    }

    if nethttp.StatusServiceUnavailable != statusCodeForError(exception.MarkInfrastructureFailure(exception.NewHttpException(nethttp.StatusNotFound, "no such row"))) {
        t.Fatal("expected a store's status beneath the mark labelled 503")
    }

    if nethttp.StatusBadRequest != statusCodeForError(exception.NewHttpError(nethttp.StatusBadRequest, exception.HttpErrorConfig{Message: "bad", Cause: exception.MarkInfrastructureFailure(errors.New("down"))})) {
        t.Fatal("expected an http status around the marked cause kept")
    }

    if nethttp.StatusInternalServerError != statusCodeForError(errors.New("plain")) {
        t.Fatalf("expected a non-http error to be a server error")
    }
}

func TestCompletedStatusCode_ACommittedStatusDecidesThenTheErrorThenTheResponseThenNoContent(t *testing.T) {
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
        "typed-nil response":       {response: (*typedNilProneResponse)(nil), recorder: uncommittedRecorder, expected: nethttp.StatusNoContent},
        "nothing at all":           {recorder: uncommittedRecorder, expected: nethttp.StatusNoContent},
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
            prometheusMetrics, meterErr := NewPrometheusMetrics(PrometheusConfig{MeterName: "melody-committed-status-test"})
            if nil != meterErr {
                t.Fatalf("meter: %v", meterErr)
            }
            meter, registry := prometheusMetrics.Meter(), prometheusMetrics.registry

            middleware, middlewareErr := NewMetricsMiddleware(meter, MetricsMiddlewareConfig{})
            if nil != middlewareErr {
                t.Fatalf("middleware: %v", middlewareErr)
            }

            committing := func(runtimeInstance containercontract.Runtime, writer nethttp.ResponseWriter, request httpcontract.Request) (httpcontract.Response, error) {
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

func TestStatusCodeForError_ReturnsOnACyclicChain(t *testing.T) {
    assertReturnsOnACyclicChain(t, func() {
        if 500 != statusCodeForError(newCyclicChainError()) {
            t.Error("expected a cyclic chain to read as a server failure")
        }
    })
}

func TestMetricsMiddleware_RecordsTheConventionsDurationInSecondsWithAnIntegerStatus(t *testing.T) {
    reader := sdkmetric.NewManualReader()
    meter := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("conventions")

    middleware, middlewareErr := NewMetricsMiddleware(meter, MetricsMiddlewareConfig{})
    if nil != middlewareErr {
        t.Fatalf("middleware: %v", middlewareErr)
    }

    request, runtimeInstance := testRequestAndRuntime()
    held := func(runtimeInstance containercontract.Runtime, writer nethttp.ResponseWriter, request httpcontract.Request) (httpcontract.Response, error) {
        time.Sleep(20 * time.Millisecond)

        return nil, errors.New("handler failed")
    }

    _, _ = middleware(held)(runtimeInstance, httptest.NewRecorder(), request)

    instrument, point := collectHistogram(t, reader, "http.server.request.duration")
    if "s" != instrument.Unit {
        t.Fatalf("expected the unit s, got %q", instrument.Unit)
    }

    if false == reflect.DeepEqual(conventionDurationBoundaries, point.Bounds) {
        t.Fatalf("expected the conventions' boundaries, got %v", point.Bounds)
    }

    if 0.02 > point.Sum || 1 <= point.Sum {
        t.Fatalf("expected a sum in seconds for a 20ms handler, got %v", point.Sum)
    }

    status, hasStatus := point.Attributes.Value(attribute.Key("http.response.status_code"))
    if false == hasStatus || attribute.INT64 != status.Type() || 500 != status.AsInt64() {
        t.Fatalf("expected an integer status 500, got %v", status)
    }

    if scheme, hasScheme := point.Attributes.Value(attribute.Key("url.scheme")); false == hasScheme || "http" != scheme.AsString() {
        t.Fatalf("expected url.scheme http, got %v", scheme)
    }

    for _, name := range instrumentNames(t, reader) {
        if "http.server.request.count" == name {
            t.Fatal("expected no request counter beside the histogram")
        }
    }
}

func TestMetricsMiddleware_UrlSchemeFollowsTheKernelsResolvedScheme(t *testing.T) {
    for _, scenario := range []struct {
        name           string
        resolvedScheme string
        overTls        bool
        expected       string
    }{
        {name: "resolved https over a plain connection", resolvedScheme: "https", overTls: false, expected: "https"},
        {name: "resolved http over a tls connection", resolvedScheme: "http", overTls: true, expected: "http"},
        {name: "no resolved scheme over a tls connection", resolvedScheme: "", overTls: true, expected: "https"},
        {name: "no resolved scheme over a plain connection", resolvedScheme: "", overTls: false, expected: "http"},
    } {
        t.Run(scenario.name, func(t *testing.T) {
            reader := sdkmetric.NewManualReader()
            meter := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("scheme")

            middleware, middlewareErr := NewMetricsMiddleware(meter, MetricsMiddlewareConfig{})
            if nil != middlewareErr {
                t.Fatalf("middleware: %v", middlewareErr)
            }

            request, runtimeInstance := testRequestAndRuntime()
            if true == scenario.overTls {
                request.HttpRequest().TLS = &tls.ConnectionState{}
            }
            if "" != scenario.resolvedScheme {
                request.Attributes().Set(melodyhttp.RequestAttributeScheme, scenario.resolvedScheme)
            }

            _, _ = middleware(okHandler())(runtimeInstance, httptest.NewRecorder(), request)

            _, point := collectHistogram(t, reader, "http.server.request.duration")
            if scheme, hasScheme := point.Attributes.Value(attribute.Key("url.scheme")); false == hasScheme || scenario.expected != scheme.AsString() {
                t.Fatalf("expected url.scheme %s, got %v", scenario.expected, scheme)
            }
        })
    }
}

func TestMetricsMiddleware_TheExpositionFamilyIsInSecondsAndSetBoundariesReplaceTheDefault(t *testing.T) {
    prometheusMetrics, metricsErr := NewPrometheusMetrics(PrometheusConfig{})
    if nil != metricsErr {
        t.Fatalf("metrics: %v", metricsErr)
    }

    middleware, middlewareErr := NewMetricsMiddleware(prometheusMetrics.Meter(), MetricsMiddlewareConfig{DurationBoundaries: []float64{0.5, 3}})
    if nil != middlewareErr {
        t.Fatalf("middleware: %v", middlewareErr)
    }

    request, runtimeInstance := testRequestAndRuntime()
    _, _ = middleware(okHandler())(runtimeInstance, httptest.NewRecorder(), request)

    recorder := httptest.NewRecorder()
    prometheusMetrics.Handler().ServeHTTP(recorder, httptest.NewRequest(nethttp.MethodGet, "/metrics", nil))
    body := recorder.Body.String()

    if false == strings.Contains(body, "http_server_request_duration_seconds_bucket") || false == strings.Contains(body, `le="3"`) || true == strings.Contains(body, `le="0.005"`) {
        t.Fatalf("expected the seconds family with the set boundaries only, got %s", body)
    }
}

func TestDefaultDurationBoundaries_AnswersAFreshCopyOfTheConventionsList(t *testing.T) {
    first := DefaultDurationBoundaries()
    if false == reflect.DeepEqual(conventionDurationBoundaries, first) {
        t.Fatalf("expected the conventions' boundaries, got %v", first)
    }

    first[0] = 42

    if second := DefaultDurationBoundaries(); false == reflect.DeepEqual(conventionDurationBoundaries, second) {
        t.Fatalf("expected a caller's edit to leave the default unchanged, got %v", second)
    }
}

func TestNewMetricsMiddleware_AnEmptyDurationBoundariesListIsRefused(t *testing.T) {
    meter := sdkmetric.NewMeterProvider(sdkmetric.WithReader(sdkmetric.NewManualReader())).Meter("empty")

    _, middlewareErr := NewMetricsMiddleware(meter, MetricsMiddlewareConfig{DurationBoundaries: []float64{}})
    if nil == middlewareErr || false == strings.Contains(middlewareErr.Error(), "MetricsMiddlewareConfig.DurationBoundaries is empty") {
        t.Fatalf("expected an empty DurationBoundaries refused naming the field, got %v", middlewareErr)
    }
}

func TestMetricsMiddleware_FormOverTheCap_CountedAs413(t *testing.T) {
    netRequest := httptest.NewRequest(nethttp.MethodPost, "/form", strings.NewReader("value="+strings.Repeat("a", 64)))
    netRequest.Header.Set("Content-Type", "application/x-www-form-urlencoded")
    netRequest.Body = nethttp.MaxBytesReader(httptest.NewRecorder(), netRequest.Body, 16)
    request := melodyhttp.NewRequest(netRequest, nil, melodyhttp.RequestConfig{MaxBodyBytes: bound.Of(16)})

    _, formErr := request.Post()

    var maxBytesError *nethttp.MaxBytesError
    if nethttp.StatusRequestEntityTooLarge != statusCodeForError(formErr) || false == exception.ChainAs(formErr, &maxBytesError) {
        t.Fatalf("expected the form read's 413 counted as 413 with the max-bytes error in its chain, got %v", formErr)
    }
}

func TestMetricsMiddleware_AnAbortAfterACommittedHeaderRecordsTheCommittedStatus(t *testing.T) {
    prometheusMetrics, meterErr := NewPrometheusMetrics(PrometheusConfig{MeterName: "melody-committed-abort-test"})
    if nil != meterErr {
        t.Fatalf("meter: %v", meterErr)
    }
    meter, registry := prometheusMetrics.Meter(), prometheusMetrics.registry

    middleware, middlewareErr := NewMetricsMiddleware(meter, MetricsMiddlewareConfig{})
    if nil != middlewareErr {
        t.Fatalf("middleware: %v", middlewareErr)
    }

    aborting := func(runtimeInstance containercontract.Runtime, writer nethttp.ResponseWriter, request httpcontract.Request) (httpcontract.Response, error) {
        writer.WriteHeader(nethttp.StatusOK)
        panic(nethttp.ErrAbortHandler)
    }

    request, runtimeInstance := testRequestAndRuntime()

    func() {
        defer func() {
            if nethttp.ErrAbortHandler != recover() {
                t.Fatalf("expected the abort to travel on")
            }
        }()

        _, _ = middleware(aborting)(runtimeInstance, httptest.NewRecorder(), request)
    }()

    labels := gatheredStatusLabels(t, registry)
    if false == labels["200"] || true == labels["500"] {
        t.Fatalf("expected the committed 200 recorded and no 500, got %v", labels)
    }
}

func TestMetricsMiddleware_LabelsTheRouteByItsMatchedPatternOrUnmatched(t *testing.T) {
    prometheusMetrics, meterErr := NewPrometheusMetrics(PrometheusConfig{MeterName: "melody-test-route"})
    if nil != meterErr {
        t.Fatalf("meter: %v", meterErr)
    }

    middleware, middlewareErr := NewMetricsMiddleware(prometheusMetrics.Meter(), MetricsMiddlewareConfig{})
    if nil != middlewareErr {
        t.Fatalf("middleware: %v", middlewareErr)
    }

    matchedRequest, runtimeInstance := testRequestAndRuntime()
    matchedRequest.Attributes().Set(melodyhttp.RouteAttributePattern, "/orders/:id")
    unmatchedRequest, _ := testRequestAndRuntime()

    for _, request := range []httpcontract.Request{matchedRequest, unmatchedRequest} {
        if _, handlerErr := middleware(okHandler())(runtimeInstance, httptest.NewRecorder(), request); nil != handlerErr {
            t.Fatalf("handler: %v", handlerErr)
        }
    }

    families, gatherErr := prometheusMetrics.registry.Gather()
    if nil != gatherErr {
        t.Fatalf("gather: %v", gatherErr)
    }

    routes := map[string]bool{}
    for _, family := range families {
        if false == strings.Contains(family.GetName(), "http_server_request") {
            continue
        }

        for _, metric := range family.GetMetric() {
            for _, label := range metric.GetLabel() {
                if "http_route" == label.GetName() {
                    routes[label.GetValue()] = true
                }
            }
        }
    }

    if 2 != len(routes) || false == routes["/orders/:id"] || false == routes["unmatched"] {
        t.Fatalf("expected the routes labelled by the matched pattern and unmatched, never the raw path, got %v", routes)
    }
}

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

    if false == gatheredStatusLabels(t, registry)["204"] {
        t.Fatalf("expected the typed-nil response to be read as absent, which the kernel answers 204, got %v", gatheredStatusLabels(t, registry))
    }
}

func TestMetricsMiddleware_ATypedNilErrorIsASuccess(t *testing.T) {
    prometheusMetrics, meterErr := NewPrometheusMetrics(PrometheusConfig{MeterName: "melody-typed-nil-error-test"})
    if nil != meterErr {
        t.Fatalf("meter: %v", meterErr)
    }
    meter, registry := prometheusMetrics.Meter(), prometheusMetrics.registry

    middleware, middlewareErr := NewMetricsMiddleware(meter, MetricsMiddlewareConfig{})
    if nil != middlewareErr {
        t.Fatalf("middleware: %v", middlewareErr)
    }

    typedNilHandler := func(runtimeInstance containercontract.Runtime, writer nethttp.ResponseWriter, request httpcontract.Request) (httpcontract.Response, error) {
        var failure *tracingTypedNilError

        return nil, failure
    }

    request, runtimeInstance := testRequestAndRuntime()

    if _, handlerErr := middleware(typedNilHandler)(runtimeInstance, httptest.NewRecorder(), request); nil != handlerErr {
        t.Fatalf("handler: %v", handlerErr)
    }

    if false == gatheredStatusLabels(t, registry)["204"] {
        t.Fatalf("expected the 204 the kernel answers, got %v", gatheredStatusLabels(t, registry))
    }
}

func TestMiddlewares_APanicBeforeAnyHeaderCarriesTheStatusTheKernelAnswers(t *testing.T) {
    for _, testCase := range []struct {
        name           string
        recovered      any
        expectedStatus int
        expectedCode   codes.Code
    }{
        {"an http exception", exception.NotFound("no order"), nethttp.StatusNotFound, codes.Unset},
        {"a wrapped http exception", exception.NewError("lookup failed", nil, exception.Conflict("taken")), nethttp.StatusConflict, codes.Unset},
        {"a server http exception", exception.NewHttpException(nethttp.StatusBadGateway, "upstream"), nethttp.StatusBadGateway, codes.Error},
        {"a marked outage", exception.MarkInfrastructureFailure(errors.New("store down")), nethttp.StatusServiceUnavailable, codes.Error},
        {"a body past its limit", &nethttp.MaxBytesError{Limit: 1}, nethttp.StatusInternalServerError, codes.Error},
        {"a plain error", errors.New("broken"), nethttp.StatusInternalServerError, codes.Error},
        {"a string", "broken", nethttp.StatusInternalServerError, codes.Error},
    } {
        t.Run(testCase.name, func(t *testing.T) {
            reader := sdkmetric.NewManualReader()
            metricsMiddleware, metricsErr := NewMetricsMiddleware(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("panic"), MetricsMiddlewareConfig{})
            if nil != metricsErr {
                t.Fatalf("metrics: %v", metricsErr)
            }

            tracer, spanRecorder := newDecoratorTestTracer(t)

            router := melodyhttp.NewRouter()
            router.Handle("/panics", func(containercontract.Runtime, nethttp.ResponseWriter, httpcontract.Request) (httpcontract.Response, error) {
                panic(testCase.recovered)
            }, melodyhttp.RouteOptions{Methods: []string{nethttp.MethodGet}})

            recorder := httptest.NewRecorder()
            melodyhttp.NewKernel(router, melodyhttp.KernelConfig{Middlewares: []httpcontract.Middleware{metricsMiddleware, mustTracingMiddleware(tracer)}}).
                ServeHttp(newKernelTestContainer()).
                ServeHTTP(recorder, httptest.NewRequest(nethttp.MethodGet, "/panics", nil))

            if testCase.expectedStatus != recorder.Code {
                t.Fatalf("expected the client answered %d, got %d", testCase.expectedStatus, recorder.Code)
            }

            _, point := collectHistogram(t, reader, RequestDurationMetricName)
            if status, _ := point.Attributes.Value("http.response.status_code"); int64(testCase.expectedStatus) != status.AsInt64() {
                t.Fatalf("expected the metric to carry %d, got %d", testCase.expectedStatus, status.AsInt64())
            }

            span := spanRecorder.Ended()[0]
            if status, _ := spanAttributeValue(span.Attributes(), "http.response.status_code"); strconv.Itoa(testCase.expectedStatus) != status {
                t.Fatalf("expected the span to carry %d, got %q", testCase.expectedStatus, status)
            }

            if testCase.expectedCode != span.Status().Code {
                t.Fatalf("expected the span status %v, got %v", testCase.expectedCode, span.Status())
            }
        })
    }
}

func TestMiddlewares_APanicAfterACommittedHeaderIsAServerFailure(t *testing.T) {
    reader := sdkmetric.NewManualReader()
    metricsMiddleware, metricsErr := NewMetricsMiddleware(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("late-panic"), MetricsMiddlewareConfig{})
    if nil != metricsErr {
        t.Fatalf("metrics: %v", metricsErr)
    }

    tracer, spanRecorder := newDecoratorTestTracer(t)
    request, runtimeInstance := testRequestAndRuntime()

    handler := metricsMiddleware(mustTracingMiddleware(tracer)(func(_ containercontract.Runtime, writer nethttp.ResponseWriter, _ httpcontract.Request) (httpcontract.Response, error) {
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

    _, point := collectHistogram(t, reader, RequestDurationMetricName)
    if status, _ := point.Attributes.Value("http.response.status_code"); int64(nethttp.StatusInternalServerError) != status.AsInt64() {
        t.Fatalf("expected the cut answer counted as 500, got %d", status.AsInt64())
    }

    if span := spanRecorder.Ended()[0]; codes.Error != span.Status().Code {
        t.Fatalf("expected the span in error, got %v", span.Status())
    }
}
