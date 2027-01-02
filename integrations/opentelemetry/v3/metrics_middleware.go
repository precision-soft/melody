package opentelemetry

import (
    nethttp "net/http"
    "reflect"
    "strconv"
    "time"

    "go.opentelemetry.io/otel/attribute"
    "go.opentelemetry.io/otel/metric"

    "github.com/precision-soft/melody/v3/exception"
    httpcontract "github.com/precision-soft/melody/v3/http/contract"
    runtimecontract "github.com/precision-soft/melody/v3/runtime/contract"
)

func NewMetricsMiddleware(meter metric.Meter) (httpcontract.Middleware, error) {
    if nil == meter {
        return nil, exception.NewError("metrics middleware meter is nil", nil, nil)
    }

    requestCount, counterErr := meter.Int64Counter(
        "http.server.request.count",
        metric.WithDescription("number of handled http requests"),
    )
    if nil != counterErr {
        return nil, exception.NewError("could not create the request counter", nil, counterErr)
    }

    requestDuration, histogramErr := meter.Float64Histogram(
        "http.server.request.duration",
        metric.WithDescription("duration of handled http requests in milliseconds"),
        metric.WithUnit("ms"),
    )
    if nil != histogramErr {
        return nil, exception.NewError("could not create the duration histogram", nil, histogramErr)
    }

    return func(next httpcontract.Handler) httpcontract.Handler {
        return func(runtimeInstance runtimecontract.Runtime, writer nethttp.ResponseWriter, request httpcontract.Request) (httpcontract.Response, error) {
            startedAt := time.Now()

            recorder := &statusRecordingResponseWriter{ResponseWriter: writer, statusCode: nethttp.StatusOK}

            var response httpcontract.Response
            var handlerErr error
            completed := false

            defer func() {
                /* recovered only to read the status, and raised again below */
                recovered := recover()

                statusCode := nethttp.StatusInternalServerError
                if true == completed {
                    statusCode = completedStatusCode(handlerErr, response, recorder)
                } else if false == recorder.wroteHeader {
                    statusCode = statusCodeForPanic(recovered)
                }

                attributes := metric.WithAttributes(
                    attribute.String("http.request.method", normalizedMethod(request.HttpRequest().Method)),
                    attribute.String("http.route", routeLabel(request)),
                    attribute.String("http.response.status_code", strconv.Itoa(statusCode)),
                )

                requestCount.Add(runtimeInstance.Context(), 1, attributes)
                requestDuration.Record(runtimeInstance.Context(), float64(time.Since(startedAt).Microseconds())/1000.0, attributes)

                if nil != recovered {
                    panic(recovered)
                }
            }()

            handlerResponse, nextErr := next(runtimeInstance, recorder, request)
            response = handlerResponse
            handlerErr = nextErr
            completed = true

            return handlerResponse, nextErr
        }
    }, nil
}

/* completedStatusCode: a committed status wins; then the handler's error, then its response, in the kernel's order */
func completedStatusCode(handlerErr error, response httpcontract.Response, recorder *statusRecordingResponseWriter) int {
    if true == recorder.wroteHeader {
        return recorder.observedStatusCode()
    }

    if nil != handlerErr {
        return statusCodeForError(handlerErr)
    }

    if false == isNilResponse(response) {
        return response.StatusCode()
    }

    return recorder.observedStatusCode()
}

func statusCodeForError(handlerErr error) int {
    httpException := exception.AsHttpException(handlerErr)
    if nil != httpException && 100 <= httpException.StatusCode() && 599 >= httpException.StatusCode() {
        return httpException.StatusCode()
    }

    var maxBytesError *nethttp.MaxBytesError
    if true == exception.ChainAs(handlerErr, &maxBytesError) {
        return nethttp.StatusRequestEntityTooLarge
    }

    return nethttp.StatusInternalServerError
}

/* statusCodeForPanic maps a panic raised before any header to the status the kernel answers it with; the kernel turns a body past its limit into a 413 only when the handler returns it, so a panicked one is a server error */
func statusCodeForPanic(recovered any) int {
    recoveredErr, isError := recovered.(error)
    if false == isError {
        return nethttp.StatusInternalServerError
    }

    httpException := exception.AsHttpException(recoveredErr)
    if nil != httpException && 100 <= httpException.StatusCode() && 599 >= httpException.StatusCode() {
        return httpException.StatusCode()
    }

    return nethttp.StatusInternalServerError
}

/* isNilResponse also answers true for a typed nil, on which the StatusCode() dereference would panic */
func isNilResponse(response httpcontract.Response) bool {
    if nil == response {
        return true
    }

    value := reflect.ValueOf(response)
    switch value.Kind() {
    case reflect.Pointer, reflect.Map, reflect.Slice, reflect.Func, reflect.Chan, reflect.Interface:
        return value.IsNil()
    }

    return false
}

func routeLabel(request httpcontract.Request) string {
    route := request.RoutePattern()
    if "" == route {
        return "unmatched"
    }

    return route
}

var standardHttpMethods = map[string]bool{
    nethttp.MethodGet:     true,
    nethttp.MethodHead:    true,
    nethttp.MethodPost:    true,
    nethttp.MethodPut:     true,
    nethttp.MethodPatch:   true,
    nethttp.MethodDelete:  true,
    nethttp.MethodConnect: true,
    nethttp.MethodOptions: true,
    nethttp.MethodTrace:   true,
}

func normalizedMethod(method string) string {
    if true == standardHttpMethods[method] {
        return method
    }

    return "_OTHER"
}
