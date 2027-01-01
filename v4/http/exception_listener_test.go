package http

import (
    "context"
    "encoding/json"
    "errors"
    "fmt"
    nethttp "net/http"
    "net/http/httptest"
    "reflect"
    "strings"
    "testing"
    "time"

    "github.com/precision-soft/melody/v4/bound"
    "github.com/precision-soft/melody/v4/clock"
    "github.com/precision-soft/melody/v4/config"
    "github.com/precision-soft/melody/v4/container"
    "github.com/precision-soft/melody/v4/container/runtime"
    "github.com/precision-soft/melody/v4/event"
    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
    "github.com/precision-soft/melody/v4/internal/testhelper"
    loggingcontract "github.com/precision-soft/melody/v4/logging/contract"
    kernelcontract "github.com/precision-soft/melody/v4/kernel/contract"
    "github.com/precision-soft/melody/v4/logging"
    "github.com/precision-soft/melody/v4/session"
    "github.com/precision-soft/melody/v4/validation"
)

func TestExceptionListener_HtmlResponse_EscapesXss(t *testing.T) {
    clockInstance := clock.NewSystemClock()
    dispatcher := event.NewEventDispatcher(event.EventDispatcherConfig{Clock: clockInstance})
    runtimeInstance := newTestRuntime()

    installBuiltInExceptionListener(dispatcher)

    xssPayload := "<script>alert(1)</script>"
    httpErr := exception.NewHttpException(500, xssPayload)

    request := httptest.NewRequest("GET", "/test", nil)
    request.Header.Set("Accept", "text/html")

    melodyRequest := testhelper.NewHttpTestRequestFromHttpRequest(request)

    exceptionEvent := NewKernelExceptionEvent(runtimeInstance, melodyRequest, httpErr, KernelExceptionEventConfig{})

    _, dispatchErr := dispatcher.DispatchName(runtimeInstance, kernelcontract.EventKernelException, exceptionEvent)
    if nil != dispatchErr {
        t.Fatalf("unexpected dispatch error: %v", dispatchErr)
    }

    response := exceptionEvent.Response()
    if nil == response {
        t.Fatalf("expected response to be set")
    }

    body := readResponseBody(t, response)

    if true == strings.Contains(body, "<script>") {
        t.Fatalf("XSS payload was not escaped in HTML response: %s", body)
    }
    if false == strings.Contains(body, "&lt;script&gt;") {
        t.Fatalf("expected escaped XSS payload in HTML response: %s", body)
    }
}

func TestExceptionListener_JsonResponse_ContainsMessage(t *testing.T) {
    clockInstance := clock.NewSystemClock()
    dispatcher := event.NewEventDispatcher(event.EventDispatcherConfig{Clock: clockInstance})
    runtimeInstance := newTestRuntime()

    installBuiltInExceptionListener(dispatcher)

    httpErr := exception.NewHttpException(400, "bad request input")

    request := httptest.NewRequest("GET", "/api/test", nil)
    request.Header.Set("Accept", "application/json")

    melodyRequest := testhelper.NewHttpTestRequestFromHttpRequest(request)

    exceptionEvent := NewKernelExceptionEvent(runtimeInstance, melodyRequest, httpErr, KernelExceptionEventConfig{})

    _, dispatchErr := dispatcher.DispatchName(runtimeInstance, kernelcontract.EventKernelException, exceptionEvent)
    if nil != dispatchErr {
        t.Fatalf("unexpected dispatch error: %v", dispatchErr)
    }

    response := exceptionEvent.Response()
    if nil == response {
        t.Fatalf("expected response to be set")
    }

    if 400 != response.StatusCode() {
        t.Fatalf("expected status 400, got: %d", response.StatusCode())
    }

    body := readResponseBody(t, response)
    if false == strings.Contains(body, "bad request input") {
        t.Fatalf("expected error message in JSON body: %s", body)
    }
}

func TestExceptionListener_DebugModeOff_GenericMessage(t *testing.T) {
    clockInstance := clock.NewSystemClock()
    dispatcher := event.NewEventDispatcher(event.EventDispatcherConfig{Clock: clockInstance})
    runtimeInstance := newTestRuntime()

    installBuiltInExceptionListener(dispatcher)

    genericErr := errors.New("sensitive internal details")

    request := httptest.NewRequest("GET", "/api/test", nil)
    request.Header.Set("Accept", "application/json")

    melodyRequest := testhelper.NewHttpTestRequestFromHttpRequest(request)

    exceptionEvent := NewKernelExceptionEvent(runtimeInstance, melodyRequest, genericErr, KernelExceptionEventConfig{})

    _, dispatchErr := dispatcher.DispatchName(runtimeInstance, kernelcontract.EventKernelException, exceptionEvent)
    if nil != dispatchErr {
        t.Fatalf("unexpected dispatch error: %v", dispatchErr)
    }

    response := exceptionEvent.Response()
    if nil == response {
        t.Fatalf("expected response to be set")
    }

    if 500 != response.StatusCode() {
        t.Fatalf("expected status 500, got: %d", response.StatusCode())
    }

    body := readResponseBody(t, response)
    if true == strings.Contains(body, "sensitive internal details") {
        t.Fatalf("debug info should not be exposed when debug mode is off: %s", body)
    }
    if false == strings.Contains(body, "internal server error") {
        t.Fatalf("expected generic error message: %s", body)
    }
}

func TestExceptionListener_DebugModeOn_ShowsErrorMessage(t *testing.T) {
    clockInstance := clock.NewSystemClock()
    dispatcher := event.NewEventDispatcher(event.EventDispatcherConfig{Clock: clockInstance})
    runtimeInstance := newDebugTestRuntime()

    installBuiltInExceptionListener(dispatcher)

    genericErr := errors.New("detailed debug info here")

    request := httptest.NewRequest("GET", "/api/test", nil)
    request.Header.Set("Accept", "application/json")

    melodyRequest := testhelper.NewHttpTestRequestFromHttpRequest(request)

    exceptionEvent := NewKernelExceptionEvent(runtimeInstance, melodyRequest, genericErr, KernelExceptionEventConfig{})

    _, dispatchErr := dispatcher.DispatchName(runtimeInstance, kernelcontract.EventKernelException, exceptionEvent)
    if nil != dispatchErr {
        t.Fatalf("unexpected dispatch error: %v", dispatchErr)
    }

    response := exceptionEvent.Response()
    if nil == response {
        t.Fatalf("expected response to be set")
    }

    body := readResponseBody(t, response)
    if false == strings.Contains(body, "detailed debug info here") {
        t.Fatalf("expected debug error message when debug mode is on: %s", body)
    }
}

func TestExceptionListener_DebugModeOn_HtmlEscapesMessage(t *testing.T) {
    clockInstance := clock.NewSystemClock()
    dispatcher := event.NewEventDispatcher(event.EventDispatcherConfig{Clock: clockInstance})
    runtimeInstance := newDebugTestRuntime()

    installBuiltInExceptionListener(dispatcher)

    genericErr := errors.New("<img src=x onerror=alert(1)>")

    request := httptest.NewRequest("GET", "/test", nil)
    request.Header.Set("Accept", "text/html")

    melodyRequest := testhelper.NewHttpTestRequestFromHttpRequest(request)

    exceptionEvent := NewKernelExceptionEvent(runtimeInstance, melodyRequest, genericErr, KernelExceptionEventConfig{})

    _, dispatchErr := dispatcher.DispatchName(runtimeInstance, kernelcontract.EventKernelException, exceptionEvent)
    if nil != dispatchErr {
        t.Fatalf("unexpected dispatch error: %v", dispatchErr)
    }

    response := exceptionEvent.Response()
    if nil == response {
        t.Fatalf("expected response to be set")
    }

    body := readResponseBody(t, response)
    if true == strings.Contains(body, "<img") {
        t.Fatalf("XSS payload was not escaped in debug HTML response: %s", body)
    }
    if false == strings.Contains(body, "&lt;img") {
        t.Fatalf("expected escaped XSS payload in debug HTML response: %s", body)
    }
}

func TestExceptionListener_NilErr_NoResponse(t *testing.T) {
    clockInstance := clock.NewSystemClock()
    dispatcher := event.NewEventDispatcher(event.EventDispatcherConfig{Clock: clockInstance})
    runtimeInstance := newTestRuntime()

    installBuiltInExceptionListener(dispatcher)

    request := httptest.NewRequest("GET", "/test", nil)
    melodyRequest := testhelper.NewHttpTestRequestFromHttpRequest(request)

    exceptionEvent := NewKernelExceptionEvent(runtimeInstance, melodyRequest, nil, KernelExceptionEventConfig{})

    _, dispatchErr := dispatcher.DispatchName(runtimeInstance, kernelcontract.EventKernelException, exceptionEvent)
    if nil != dispatchErr {
        t.Fatalf("unexpected dispatch error: %v", dispatchErr)
    }

    response := exceptionEvent.Response()
    if nil != response {
        t.Fatalf("expected no response when err is nil")
    }
}

func TestExceptionListener_ResponseAlreadySet_Skips(t *testing.T) {
    clockInstance := clock.NewSystemClock()
    dispatcher := event.NewEventDispatcher(event.EventDispatcherConfig{Clock: clockInstance})
    runtimeInstance := newTestRuntime()

    installBuiltInExceptionListener(dispatcher)

    request := httptest.NewRequest("GET", "/test", nil)
    melodyRequest := testhelper.NewHttpTestRequestFromHttpRequest(request)

    existingResponse := TextResponse(200, "already handled")
    exceptionEvent := NewKernelExceptionEvent(runtimeInstance, melodyRequest, errors.New("some error"), KernelExceptionEventConfig{})
    exceptionEvent.SetResponse(existingResponse)

    _, dispatchErr := dispatcher.DispatchName(runtimeInstance, kernelcontract.EventKernelException, exceptionEvent)
    if nil != dispatchErr {
        t.Fatalf("unexpected dispatch error: %v", dispatchErr)
    }

    response := exceptionEvent.Response()
    if response != existingResponse {
        t.Fatalf("expected existing response to be preserved")
    }
}

func TestExceptionListener_SetsRequestIdHeader(t *testing.T) {
    clockInstance := clock.NewSystemClock()
    dispatcher := event.NewEventDispatcher(event.EventDispatcherConfig{Clock: clockInstance})
    runtimeInstance := newTestRuntime()

    installBuiltInExceptionListener(dispatcher)

    httpErr := exception.NewHttpException(404, "not found")

    request := httptest.NewRequest("GET", "/api/test", nil)
    request.Header.Set("Accept", "application/json")

    melodyRequest := testhelper.NewHttpTestRequestFromHttpRequest(request)

    exceptionEvent := NewKernelExceptionEvent(runtimeInstance, melodyRequest, httpErr, KernelExceptionEventConfig{})

    _, dispatchErr := dispatcher.DispatchName(runtimeInstance, kernelcontract.EventKernelException, exceptionEvent)
    if nil != dispatchErr {
        t.Fatalf("unexpected dispatch error: %v", dispatchErr)
    }

    response := exceptionEvent.Response()
    if nil == response {
        t.Fatalf("expected response to be set")
    }

    requestIdHeader := response.Headers().Get(HeaderRequestId)
    if "" == requestIdHeader {
        t.Fatalf("expected request-id header to be set")
    }
}

func TestExceptionListener_HttpExceptionStatusCode(t *testing.T) {
    clockInstance := clock.NewSystemClock()
    dispatcher := event.NewEventDispatcher(event.EventDispatcherConfig{Clock: clockInstance})
    runtimeInstance := newTestRuntime()

    installBuiltInExceptionListener(dispatcher)

    httpErr := exception.NewHttpException(403, "forbidden")

    request := httptest.NewRequest("GET", "/api/resource", nil)
    request.Header.Set("Accept", "application/json")

    melodyRequest := testhelper.NewHttpTestRequestFromHttpRequest(request)

    exceptionEvent := NewKernelExceptionEvent(runtimeInstance, melodyRequest, httpErr, KernelExceptionEventConfig{})

    _, dispatchErr := dispatcher.DispatchName(runtimeInstance, kernelcontract.EventKernelException, exceptionEvent)
    if nil != dispatchErr {
        t.Fatalf("unexpected dispatch error: %v", dispatchErr)
    }

    response := exceptionEvent.Response()
    if nil == response {
        t.Fatalf("expected response to be set")
    }

    if 403 != response.StatusCode() {
        t.Fatalf("expected status 403, got: %d", response.StatusCode())
    }
}

func TestExceptionListener_ValidationErrorsContextReachesTheJsonBody(t *testing.T) {
    clockInstance := clock.NewSystemClock()
    dispatcher := event.NewEventDispatcher(event.EventDispatcherConfig{Clock: clockInstance})
    runtimeInstance := newTestRuntime()

    installBuiltInExceptionListener(dispatcher)

    httpErr := exception.BadRequest("validation failed")
    httpErr.SetContext(map[string]any{
        "validationErrors": []map[string]any{
            {"field": "name", "message": "this field is required", "code": "isBlank"},
        },
    })

    request := httptest.NewRequest("POST", "/test", nil)
    melodyRequest := testhelper.NewHttpTestRequestFromHttpRequest(request)

    exceptionEvent := NewKernelExceptionEvent(runtimeInstance, melodyRequest, httpErr, KernelExceptionEventConfig{})

    _, dispatchErr := dispatcher.DispatchName(runtimeInstance, kernelcontract.EventKernelException, exceptionEvent)
    if nil != dispatchErr {
        t.Fatalf("unexpected dispatch error: %v", dispatchErr)
    }

    response := exceptionEvent.Response()
    if nil == response {
        t.Fatalf("expected response to be set")
    }

    body := readResponseBody(t, response)

    if false == strings.Contains(body, "\"validationErrors\"") || false == strings.Contains(body, "isBlank") {
        t.Fatalf("expected the validationErrors context in the json body, got %s", body)
    }

    if false == strings.Contains(body, "validation failed") {
        t.Fatalf("expected the flat message to remain, got %s", body)
    }
}

func TestExceptionListener_ContextWithoutValidationErrorsKeyStaysPrivate(t *testing.T) {
    clockInstance := clock.NewSystemClock()
    dispatcher := event.NewEventDispatcher(event.EventDispatcherConfig{Clock: clockInstance})
    runtimeInstance := newTestRuntime()

    installBuiltInExceptionListener(dispatcher)

    httpErr := exception.BadRequest("bad request")
    httpErr.SetContext(map[string]any{
        "internalDetail": "must not leak",
    })

    request := httptest.NewRequest("POST", "/test", nil)
    melodyRequest := testhelper.NewHttpTestRequestFromHttpRequest(request)

    exceptionEvent := NewKernelExceptionEvent(runtimeInstance, melodyRequest, httpErr, KernelExceptionEventConfig{})

    _, dispatchErr := dispatcher.DispatchName(runtimeInstance, kernelcontract.EventKernelException, exceptionEvent)
    if nil != dispatchErr {
        t.Fatalf("unexpected dispatch error: %v", dispatchErr)
    }

    response := exceptionEvent.Response()
    if nil == response {
        t.Fatalf("expected response to be set")
    }

    body := readResponseBody(t, response)

    if false == strings.Contains(body, "bad request") {
        t.Fatalf("expected the flat message to be rendered, got %s", body)
    }

    if true == strings.Contains(body, "must not leak") {
        t.Fatalf("expected non-validationErrors context to stay out of the body, got %s", body)
    }
}

func TestExceptionListener_WritesTheEnvelopeWithTheRequestId(t *testing.T) {
    clockInstance := clock.NewSystemClock()
    dispatcher := event.NewEventDispatcher(event.EventDispatcherConfig{Clock: clockInstance})
    runtimeInstance := newTestRuntime()

    installBuiltInExceptionListener(dispatcher)

    request := httptest.NewRequest("GET", "/orders/7", nil)
    melodyRequest := testhelper.NewHttpTestRequestFromHttpRequest(request)

    exceptionEvent := NewKernelExceptionEvent(runtimeInstance, melodyRequest, exception.NewHttpException(404, "order not found"), KernelExceptionEventConfig{})

    _, dispatchErr := dispatcher.DispatchName(runtimeInstance, kernelcontract.EventKernelException, exceptionEvent)
    if nil != dispatchErr {
        t.Fatalf("unexpected dispatch error: %v", dispatchErr)
    }

    body := readResponseBody(t, exceptionEvent.Response())
    payload := map[string]any{}
    if unmarshalErr := json.Unmarshal([]byte(body), &payload); nil != unmarshalErr {
        t.Fatalf("expected a json body, got %s (%v)", body, unmarshalErr)
    }

    errorObject, isMap := payload["error"].(map[string]any)
    if false == isMap || "order not found" != errorObject["message"] || 1 != len(errorObject) {
        t.Fatalf("expected an error object carrying the message alone, got %v in %s", payload["error"], body)
    }

    if float64(404) != payload["status"] {
        t.Fatalf("expected the body to carry the status, got %v in %s", payload["status"], body)
    }

    if "test" != payload["requestId"] {
        t.Fatalf("expected the body to carry the request id, got %v in %s", payload["requestId"], body)
    }

    if time, isString := payload["time"].(string); false == isString || "" == time {
        t.Fatalf("expected the body to date the answer, got %s", body)
    }

    if 4 != len(payload) {
        t.Fatalf("expected status, error, time and requestId only, got %s", body)
    }
}

func TestExceptionListener_CarriesTheClientFacingIdentityInsideTheErrorObject(t *testing.T) {
    clockInstance := clock.NewSystemClock()
    dispatcher := event.NewEventDispatcher(event.EventDispatcherConfig{Clock: clockInstance})
    runtimeInstance := newTestRuntime()

    installBuiltInExceptionListener(dispatcher)

    request := httptest.NewRequest("GET", "/orders/7", nil)
    melodyRequest := testhelper.NewHttpTestRequestFromHttpRequest(request)

    failure := fmt.Errorf("lookup: %w", exception.NewHttpError(404, exception.HttpErrorConfig{Code: "order.notFound", Key: "error.order.not_found", Message: "order not found", Parameters: map[string]any{"id": 7}, Cause: errors.New("no row")}))
    exceptionEvent := NewKernelExceptionEvent(runtimeInstance, melodyRequest, failure, KernelExceptionEventConfig{})

    _, dispatchErr := dispatcher.DispatchName(runtimeInstance, kernelcontract.EventKernelException, exceptionEvent)
    if nil != dispatchErr {
        t.Fatalf("unexpected dispatch error: %v", dispatchErr)
    }

    body := readResponseBody(t, exceptionEvent.Response())
    payload := map[string]any{}
    if unmarshalErr := json.Unmarshal([]byte(body), &payload); nil != unmarshalErr {
        t.Fatalf("expected a json body, got %s (%v)", body, unmarshalErr)
    }

    errorObject, isMap := payload["error"].(map[string]any)
    if false == isMap {
        t.Fatalf("expected an error object, got %s", body)
    }

    if "order not found" != errorObject["message"] || "order.notFound" != errorObject["code"] || "error.order.not_found" != errorObject["key"] {
        t.Fatalf("expected the message, the code and the key inside the error object, got %s", body)
    }

    parameters, isMap := errorObject["parameters"].(map[string]any)
    if false == isMap || float64(7) != parameters["id"] {
        t.Fatalf("expected the parameters inside the error object, got %s", body)
    }

    if _, exists := errorObject["cause"]; true == exists {
        t.Fatalf("expected the cause to stay out of the body outside debug mode, got %s", body)
    }

    if float64(404) != payload["status"] {
        t.Fatalf("expected the exception's status, got %s", body)
    }
}

func TestExceptionListener_DebugContextAndCauseAreInsideTheErrorObject(t *testing.T) {
    clockInstance := clock.NewSystemClock()
    dispatcher := event.NewEventDispatcher(event.EventDispatcherConfig{Clock: clockInstance})
    runtimeInstance := newDebugTestRuntime()

    installBuiltInExceptionListener(dispatcher)

    request := httptest.NewRequest("GET", "/orders/7", nil)
    request.Header.Set("Accept", "application/json")
    melodyRequest := testhelper.NewHttpTestRequestFromHttpRequest(request)

    failure := exception.NewError("order lookup failed", exceptioncontract.Context{"orderId": "7"}, errors.New("connection refused"))
    exceptionEvent := NewKernelExceptionEvent(runtimeInstance, melodyRequest, failure, KernelExceptionEventConfig{})

    _, dispatchErr := dispatcher.DispatchName(runtimeInstance, kernelcontract.EventKernelException, exceptionEvent)
    if nil != dispatchErr {
        t.Fatalf("unexpected dispatch error: %v", dispatchErr)
    }

    body := readResponseBody(t, exceptionEvent.Response())
    payload := map[string]any{}
    if unmarshalErr := json.Unmarshal([]byte(body), &payload); nil != unmarshalErr {
        t.Fatalf("expected a json body, got %s (%v)", body, unmarshalErr)
    }

    errorObject, isMap := payload["error"].(map[string]any)
    if false == isMap || "order lookup failed" != errorObject["message"] {
        t.Fatalf("expected an error object carrying the message, got %s", body)
    }

    context, isMap := errorObject["context"].(map[string]any)
    if false == isMap || "7" != context["orderId"] {
        t.Fatalf("expected the debug context inside the error object, got %s", body)
    }

    if "connection refused" != errorObject["cause"] {
        t.Fatalf("expected the debug cause inside the error object, got %s", body)
    }

    if _, exists := payload["context"]; true == exists {
        t.Fatalf("expected no context at the top level, got %s", body)
    }
}

func TestExceptionListener_AnswersATypedNilHttpExceptionWithoutDereferencingIt(t *testing.T) {
    clockInstance := clock.NewSystemClock()
    dispatcher := event.NewEventDispatcher(event.EventDispatcherConfig{Clock: clockInstance})
    runtimeInstance := newTestRuntime()

    installBuiltInExceptionListener(dispatcher)

    var unassignedHttpException *exception.HttpException

    request := httptest.NewRequest("GET", "/test", nil)
    melodyRequest := testhelper.NewHttpTestRequestFromHttpRequest(request)

    exceptionEvent := NewKernelExceptionEvent(runtimeInstance, melodyRequest, unassignedHttpException, KernelExceptionEventConfig{})

    _, dispatchErr := dispatcher.DispatchName(runtimeInstance, kernelcontract.EventKernelException, exceptionEvent)
    if nil != dispatchErr {
        t.Fatalf("unexpected dispatch error: %v", dispatchErr)
    }

    response := exceptionEvent.Response()
    if nil == response {
        t.Fatalf("expected a response to be set")
    }

    if 500 != response.StatusCode() {
        t.Fatalf("expected the generic 500 a typed nil carries no status for, got %d", response.StatusCode())
    }
}

func TestExceptionListener_UnmarkedError_LogsOneRecordAndMarksIt(t *testing.T) {
    clockInstance := clock.NewSystemClock()
    dispatcher := event.NewEventDispatcher(event.EventDispatcherConfig{Clock: clockInstance})
    capture := &exceptionListenerCaptureLogger{}
    runtimeInstance := newExceptionListenerTestRuntimeWithLogger(capture)

    installBuiltInExceptionListener(dispatcher)

    err := exception.NewError("first failure", nil, nil)

    request := httptest.NewRequest("GET", "/orders/7", nil)
    melodyRequest := testhelper.NewHttpTestRequestFromHttpRequest(request)

    exceptionEvent := NewKernelExceptionEvent(runtimeInstance, melodyRequest, err, KernelExceptionEventConfig{})

    _, dispatchErr := dispatcher.DispatchName(runtimeInstance, kernelcontract.EventKernelException, exceptionEvent)
    if nil != dispatchErr {
        t.Fatalf("unexpected dispatch error: %v", dispatchErr)
    }

    if 1 != capture.errorCalls {
        t.Fatalf("expected exactly one record for an unmarked error, got %d", capture.errorCalls)
    }

    if false == exception.IsAlreadyLogged(exceptionEvent.Err()) {
        t.Fatalf("expected the listener to mark the occurrence it logged")
    }

    if true == exception.IsAlreadyLogged(err) {
        t.Fatalf("expected the error value itself to stay unmarked")
    }

    if false == errors.Is(exceptionEvent.Err(), err) {
        t.Fatalf("expected the marked occurrence to carry the error")
    }

    if nil == exceptionEvent.Response() {
        t.Fatalf("expected a response to be set")
    }
}

func TestExceptionListener_AlreadyLoggedError_WritesNoSecondRecord(t *testing.T) {
    clockInstance := clock.NewSystemClock()
    dispatcher := event.NewEventDispatcher(event.EventDispatcherConfig{Clock: clockInstance})
    capture := &exceptionListenerCaptureLogger{}
    runtimeInstance := newExceptionListenerTestRuntimeWithLogger(capture)

    installBuiltInExceptionListener(dispatcher)

    err := exception.NewError("logged upstream", nil, nil)
    _ = exception.MarkLogged(err)

    request := httptest.NewRequest("GET", "/orders/7", nil)
    melodyRequest := testhelper.NewHttpTestRequestFromHttpRequest(request)

    exceptionEvent := NewKernelExceptionEvent(runtimeInstance, melodyRequest, err, KernelExceptionEventConfig{})

    _, dispatchErr := dispatcher.DispatchName(runtimeInstance, kernelcontract.EventKernelException, exceptionEvent)
    if nil != dispatchErr {
        t.Fatalf("unexpected dispatch error: %v", dispatchErr)
    }

    if 0 != capture.errorCalls {
        t.Fatalf("expected no second record for an already-logged error, got %d", capture.errorCalls)
    }

    if nil == exceptionEvent.Response() {
        t.Fatalf("expected the response to be built even when the record is suppressed")
    }
}

func TestExceptionListener_AlreadyLoggedError_AttachesRequestCoordinatesWithoutOverwriting(t *testing.T) {
    clockInstance := clock.NewSystemClock()
    dispatcher := event.NewEventDispatcher(event.EventDispatcherConfig{Clock: clockInstance})
    capture := &exceptionListenerCaptureLogger{}
    runtimeInstance := newExceptionListenerTestRuntimeWithLogger(capture)

    installBuiltInExceptionListener(dispatcher)

    err := exception.NewError(
        "logged upstream",
        map[string]any{
            "method": "UPSTREAM",
        },
        nil,
    )
    _ = exception.MarkLogged(err)

    request := httptest.NewRequest("DELETE", "/orders/7", nil)
    melodyRequest := testhelper.NewHttpTestRequestFromHttpRequest(request)

    exceptionEvent := NewKernelExceptionEvent(runtimeInstance, melodyRequest, err, KernelExceptionEventConfig{})

    _, dispatchErr := dispatcher.DispatchName(runtimeInstance, kernelcontract.EventKernelException, exceptionEvent)
    if nil != dispatchErr {
        t.Fatalf("unexpected dispatch error: %v", dispatchErr)
    }

    attachedContext := err.Context()

    if "/orders/7" != attachedContext["path"] {
        t.Fatalf("expected the path to be attached to the already-logged error, got %v", attachedContext["path"])
    }

    if "test" != attachedContext["requestId"] {
        t.Fatalf("expected the request id to be attached to the already-logged error, got %v", attachedContext["requestId"])
    }

    if "UPSTREAM" != attachedContext["method"] {
        t.Fatalf("expected the caller's own method value to be kept, got %v", attachedContext["method"])
    }
}

func TestExceptionListener_AlreadyLoggedErrorWithoutARequest_AttachesNoEmptyCoordinates(t *testing.T) {
    clockInstance := clock.NewSystemClock()
    dispatcher := event.NewEventDispatcher(event.EventDispatcherConfig{Clock: clockInstance})
    capture := &exceptionListenerCaptureLogger{}
    runtimeInstance := newExceptionListenerTestRuntimeWithLogger(capture)

    installBuiltInExceptionListener(dispatcher)

    err := exception.NewError("logged upstream", nil, nil)
    _ = exception.MarkLogged(err)

    exceptionEvent := NewKernelExceptionEvent(runtimeInstance, nil, err, KernelExceptionEventConfig{})

    _, dispatchErr := dispatcher.DispatchName(runtimeInstance, kernelcontract.EventKernelException, exceptionEvent)
    if nil != dispatchErr {
        t.Fatalf("unexpected dispatch error: %v", dispatchErr)
    }

    attachedContext := err.Context()

    for _, key := range []string{"requestId", "method", "path"} {
        if _, exists := attachedContext[key]; true == exists {
            t.Fatalf("expected no empty %s coordinate to be attached, got %v", key, attachedContext[key])
        }
    }
}

func TestExceptionListener_ADeliberate4xxIsRecordedAtWarning(t *testing.T) {
    clockInstance := clock.NewSystemClock()
    dispatcher := event.NewEventDispatcher(event.EventDispatcherConfig{Clock: clockInstance})
    capture := &exceptionListenerCaptureLogger{}
    runtimeInstance := newExceptionListenerTestRuntimeWithLogger(capture)

    installBuiltInExceptionListener(dispatcher)

    request := httptest.NewRequest("GET", "/orders/7", nil)
    melodyRequest := testhelper.NewHttpTestRequestFromHttpRequest(request)

    exceptionEvent := NewKernelExceptionEvent(runtimeInstance, melodyRequest, exception.NewHttpException(404, "order not found"), KernelExceptionEventConfig{})

    _, dispatchErr := dispatcher.DispatchName(runtimeInstance, kernelcontract.EventKernelException, exceptionEvent)
    if nil != dispatchErr {
        t.Fatalf("unexpected dispatch error: %v", dispatchErr)
    }

    if 1 != capture.warningCalls || 0 != capture.errorCalls {
        t.Fatalf("expected one warning record and no error record for a 4xx, got %d warning / %d error", capture.warningCalls, capture.errorCalls)
    }
}

func TestExceptionListener_A5xxKeepsTheErrorLevel(t *testing.T) {
    clockInstance := clock.NewSystemClock()
    dispatcher := event.NewEventDispatcher(event.EventDispatcherConfig{Clock: clockInstance})
    capture := &exceptionListenerCaptureLogger{}
    runtimeInstance := newExceptionListenerTestRuntimeWithLogger(capture)

    installBuiltInExceptionListener(dispatcher)

    request := httptest.NewRequest("GET", "/orders/7", nil)
    melodyRequest := testhelper.NewHttpTestRequestFromHttpRequest(request)

    exceptionEvent := NewKernelExceptionEvent(runtimeInstance, melodyRequest, exception.NewHttpException(502, "upstream failed"), KernelExceptionEventConfig{})

    _, dispatchErr := dispatcher.DispatchName(runtimeInstance, kernelcontract.EventKernelException, exceptionEvent)
    if nil != dispatchErr {
        t.Fatalf("unexpected dispatch error: %v", dispatchErr)
    }

    if 1 != capture.errorCalls || 0 != capture.warningCalls {
        t.Fatalf("expected one error record and no warning record for a 5xx, got %d error / %d warning", capture.errorCalls, capture.warningCalls)
    }
}

func TestExceptionListener_AValidationWiringFaultIsRecordedAtErrorRatherThanAsARoutineFourHundred(t *testing.T) {
    dispatcher := event.NewEventDispatcher(event.EventDispatcherConfig{Clock: clock.NewSystemClock()})
    capture := &exceptionListenerCaptureLogger{}
    runtimeInstance := newExceptionListenerTestRuntimeWithLogger(capture)

    installBuiltInExceptionListener(dispatcher)

    httpException := exception.BadRequest("validation failed")
    httpException.SetContext(map[string]any{
        "validationErrors": validation.ValidationErrors{
            validation.NewValidationError("email", "unknown validation rule", validation.ErrorUnknownRule, map[string]any{"rule": "reqiured"}),
        },
    })

    request := httptest.NewRequest("POST", "/api/subscribe", nil)
    exceptionEvent := NewKernelExceptionEvent(runtimeInstance, testhelper.NewHttpTestRequestFromHttpRequest(request), httpException, KernelExceptionEventConfig{})

    _, dispatchErr := dispatcher.DispatchName(runtimeInstance, kernelcontract.EventKernelException, exceptionEvent)
    if nil != dispatchErr {
        t.Fatalf("unexpected dispatch error: %v", dispatchErr)
    }

    if 1 != capture.errorCalls || 0 != capture.warningCalls {
        t.Fatalf("expected one error and no warning for the wiring fault, got %d errors %d warnings", capture.errorCalls, capture.warningCalls)
    }
}

func TestExceptionListener_AGenuineFieldRefusalStaysAWarning(t *testing.T) {
    dispatcher := event.NewEventDispatcher(event.EventDispatcherConfig{Clock: clock.NewSystemClock()})
    capture := &exceptionListenerCaptureLogger{}
    runtimeInstance := newExceptionListenerTestRuntimeWithLogger(capture)

    installBuiltInExceptionListener(dispatcher)

    httpException := exception.BadRequest("validation failed")
    httpException.SetContext(map[string]any{
        "validationErrors": validation.ValidationErrors{
            validation.NewValidationError("email", "this field is required", validation.ConstraintNotBlankErrorIsBlank, nil),
        },
    })

    request := httptest.NewRequest("POST", "/api/subscribe", nil)
    exceptionEvent := NewKernelExceptionEvent(runtimeInstance, testhelper.NewHttpTestRequestFromHttpRequest(request), httpException, KernelExceptionEventConfig{})

    _, dispatchErr := dispatcher.DispatchName(runtimeInstance, kernelcontract.EventKernelException, exceptionEvent)
    if nil != dispatchErr {
        t.Fatalf("unexpected dispatch error: %v", dispatchErr)
    }

    if 1 != capture.warningCalls || 0 != capture.errorCalls {
        t.Fatalf("expected one warning and no error for a genuine field refusal, got %d warnings %d errors", capture.warningCalls, capture.errorCalls)
    }
}

func TestExceptionListener_AWiringFaultKeepsItsContextInTheRecordAndOutOfTheResponse(t *testing.T) {
    dispatcher := event.NewEventDispatcher(event.EventDispatcherConfig{Clock: clock.NewSystemClock()})
    capture := &exceptionListenerCaptureLogger{}
    runtimeInstance := newExceptionListenerTestRuntimeWithLogger(capture)

    installBuiltInExceptionListener(dispatcher)

    httpException := exception.BadRequest("validation failed")
    httpException.SetContext(map[string]any{
        "validationErrors": validation.ValidationErrors{
            validation.NewValidationError("email", "unknown validation rule", validation.ErrorUnknownRule, map[string]any{"rule": "reqiured"}),
            validation.NewValidationError("age", "value is too small", validation.ConstraintGreaterThanErrorSmallerThan, map[string]any{"bound": 18}),
        },
    })

    request := httptest.NewRequest("POST", "/api/subscribe", nil)
    exceptionEvent := NewKernelExceptionEvent(runtimeInstance, testhelper.NewHttpTestRequestFromHttpRequest(request), httpException, KernelExceptionEventConfig{})

    _, dispatchErr := dispatcher.DispatchName(runtimeInstance, kernelcontract.EventKernelException, exceptionEvent)
    if nil != dispatchErr {
        t.Fatalf("unexpected dispatch error: %v", dispatchErr)
    }

    body := readResponseBody(t, exceptionEvent.Response())

    if true == strings.Contains(body, "reqiured") {
        t.Fatalf("expected the developer's own typo to stay out of the client's body, got %s", body)
    }

    if false == strings.Contains(body, "unknownRule") {
        t.Fatalf("expected the code to still name the refusal, got %s", body)
    }

    if false == strings.Contains(body, "bound") {
        t.Fatalf("expected an ordinary validation error to keep its context, got %s", body)
    }

    recordErrors, hasErrors := capture.lastErrorContext["validationErrors"]
    if false == hasErrors {
        t.Fatalf("expected the record to carry the per-field errors, got %v", capture.lastErrorContext)
    }

    recordBytes, marshalErr := json.Marshal(recordErrors)
    if nil != marshalErr {
        t.Fatalf("unexpected marshal error: %v", marshalErr)
    }

    if false == strings.Contains(string(recordBytes), "reqiured") {
        t.Fatalf("expected the record to keep the rule that was misspelled, got %s", recordBytes)
    }
}

func TestExceptionListener_AForeignValidationErrorsPayloadIsHandedBackUntouched(t *testing.T) {
    foreign := []map[string]string{{"field": "email", "detail": "custom"}}

    if projected := clientVisibleValidationErrors(foreign); false == reflect.DeepEqual(foreign, projected) {
        t.Fatalf("expected a foreign payload to travel unchanged, got %#v", projected)
    }
}

func TestExceptionListener_DebugModeOn_APanickingErrorTextIsContained(t *testing.T) {
    clockInstance := clock.NewSystemClock()
    dispatcher := event.NewEventDispatcher(event.EventDispatcherConfig{Clock: clockInstance})
    runtimeInstance := newDebugTestRuntime()

    installBuiltInExceptionListener(dispatcher)

    request := httptest.NewRequest("GET", "/api/test", nil)
    request.Header.Set("Accept", "application/json")

    melodyRequest := testhelper.NewHttpTestRequestFromHttpRequest(request)

    exceptionEvent := NewKernelExceptionEvent(runtimeInstance, melodyRequest, &nilMapPanickingError{}, KernelExceptionEventConfig{})

    _, dispatchErr := dispatcher.DispatchName(runtimeInstance, kernelcontract.EventKernelException, exceptionEvent)
    if nil != dispatchErr {
        t.Fatalf("expected the listener to complete rather than panic, got %v", dispatchErr)
    }

    response := exceptionEvent.Response()
    if nil == response {
        t.Fatalf("expected the listener to serve a response instead of dying of the failure it was rendering")
    }

    body := readResponseBody(t, response)
    if false == strings.Contains(body, "error message panicked") {
        t.Fatalf("expected the contained rendering failure to be named in the body, got %s", body)
    }
}

func TestExceptionListener_DebugModeOn_APanickingCauseTextIsContained(t *testing.T) {
    clockInstance := clock.NewSystemClock()
    dispatcher := event.NewEventDispatcher(event.EventDispatcherConfig{Clock: clockInstance})
    runtimeInstance := newDebugTestRuntime()

    installBuiltInExceptionListener(dispatcher)

    wrapped := exception.NewError("the outer failure", nil, &nilMapPanickingError{})

    request := httptest.NewRequest("GET", "/api/test", nil)
    request.Header.Set("Accept", "application/json")

    melodyRequest := testhelper.NewHttpTestRequestFromHttpRequest(request)

    exceptionEvent := NewKernelExceptionEvent(runtimeInstance, melodyRequest, wrapped, KernelExceptionEventConfig{})

    _, dispatchErr := dispatcher.DispatchName(runtimeInstance, kernelcontract.EventKernelException, exceptionEvent)
    if nil != dispatchErr {
        t.Fatalf("expected the listener to complete rather than panic, got %v", dispatchErr)
    }

    response := exceptionEvent.Response()
    if nil == response {
        t.Fatalf("expected the listener to serve a response instead of dying of the cause it was rendering")
    }

    body := readResponseBody(t, response)
    if false == strings.Contains(body, "the outer failure") {
        t.Fatalf("expected the outer message to be served, got %s", body)
    }

    if false == strings.Contains(body, "error message panicked") {
        t.Fatalf("expected the contained cause rendering to be named in the body, got %s", body)
    }
}

type nilMapPanickingError struct {
    values map[string]string
}

func (instance *nilMapPanickingError) Error() string {
    instance.values["key"] = "value"

    return "unreachable"
}

func TestBuiltInExceptionListener_ABareRuntimeRendersTheProductionBody(t *testing.T) {
    dispatcher := event.NewEventDispatcher(event.EventDispatcherConfig{Clock: clock.NewSystemClock()})
    runtimeInstance := newTestRuntime()

    installBuiltInExceptionListener(dispatcher)

    request := httptest.NewRequest("GET", "/api/test", nil)
    request.Header.Set("Accept", "application/json")

    exceptionEvent := NewKernelExceptionEvent(runtimeInstance, testhelper.NewHttpTestRequestFromHttpRequest(request), errors.New("detailed debug info here"), KernelExceptionEventConfig{})

    if _, dispatchErr := dispatcher.DispatchName(runtimeInstance, kernelcontract.EventKernelException, exceptionEvent); nil != dispatchErr {
        t.Fatalf("unexpected dispatch error: %v", dispatchErr)
    }

    if body := readResponseBody(t, exceptionEvent.Response()); true == strings.Contains(body, "detailed debug info here") {
        t.Fatalf("expected the production body on a bare runtime: %s", body)
    }
}

func TestBuiltInExceptionListener_AProductionConfigurationRendersTheProductionBody(t *testing.T) {
    dispatcher := event.NewEventDispatcher(event.EventDispatcherConfig{Clock: clock.NewSystemClock()})

    serviceContainer := newHttpTestContainerWithSessionStorageAndEnvironmentValues(session.NewInMemoryStorage(session.InMemoryStorageConfig{}), map[string]string{config.EnvironmentNameKey: config.EnvironmentProduction})
    scope := serviceContainer.NewScope()
    scope.MustOverrideProtectedInstance(logging.ServiceLogger, logging.NewNopLogger(), container.OverrideOptions{})
    runtimeInstance := runtime.NewRequest(context.Background(), scope)

    installBuiltInExceptionListener(dispatcher)

    request := httptest.NewRequest("GET", "/api/test", nil)
    request.Header.Set("Accept", "application/json")

    exceptionEvent := NewKernelExceptionEvent(runtimeInstance, testhelper.NewHttpTestRequestFromHttpRequest(request), errors.New("detailed debug info here"), KernelExceptionEventConfig{})

    if _, dispatchErr := dispatcher.DispatchName(runtimeInstance, kernelcontract.EventKernelException, exceptionEvent); nil != dispatchErr {
        t.Fatalf("unexpected dispatch error: %v", dispatchErr)
    }

    if body := readResponseBody(t, exceptionEvent.Response()); true == strings.Contains(body, "detailed debug info here") {
        t.Fatalf("expected the production body under a production configuration: %s", body)
    }
}

func TestExceptionListener_TheOccurrenceDoorsReturnOnACyclicChain(t *testing.T) {
    assertReturnsOnACyclicChain(t, func() {
        attachRequestContextToError(newCyclicChainError(), "request-id", "GET", "/cycle")

        if nil == withOccurrenceCoordinates(map[string]any{"key": "value"}, newCyclicChainError()) {
            t.Error("expected the context back")
        }
    })
}

func TestRenderExceptionResponse_ServesTheRetryAfterHeader(t *testing.T) {
    runtimeInstance := newErrorRendererTextAndJsonRuntime()
    unavailable := exception.NewHttpError(503, exception.HttpErrorConfig{Message: "down", RetryAfter: 7 * time.Second})

    for accept, contentType := range map[string]string{"application/json": ContentTypeJson, "text/html": ContentTypeTextHtml, "text/plain": ContentTypeTextPlain} {
        request := httptest.NewRequest("GET", "/api/test", nil)
        request.Header.Set("Accept", accept)

        response := RenderExceptionResponse(runtimeInstance, testhelper.NewHttpTestRequestFromHttpRequest(request), unavailable, ExceptionRenderOptions{})

        if 503 != response.StatusCode() || "7" != response.Headers().Get("Retry-After") {
            t.Fatalf("expected 503 with Retry-After 7 for %s, got %d %q", accept, response.StatusCode(), response.Headers().Get("Retry-After"))
        }

        if contentType != response.Headers().Get("Content-Type") {
            t.Fatalf("expected the %s body for %s, got %q", contentType, accept, response.Headers().Get("Content-Type"))
        }

        plain := RenderExceptionResponse(runtimeInstance, testhelper.NewHttpTestRequestFromHttpRequest(request), exception.ServiceUnavailable("down"), ExceptionRenderOptions{})
        if _, exists := plain.Headers()["Retry-After"]; true == exists {
            t.Fatalf("expected no Retry-After without a delay for %s", accept)
        }
    }
}

func TestRenderExceptionResponse_AnswersAMarkedErrorAsUnavailable(t *testing.T) {
    runtimeInstance := newErrorRendererTextAndJsonRuntime()
    marked := exception.MarkInfrastructureFailure(errors.New("session storage is down"))

    for accept, contentType := range map[string]string{"application/json": ContentTypeJson, "text/html": ContentTypeTextHtml, "text/plain": ContentTypeTextPlain} {
        request := testhelper.NewHttpTestRequestWithAccept(nethttp.MethodGet, "http://example.com/page", accept)

        response := RenderExceptionResponse(runtimeInstance, request, marked, ExceptionRenderOptions{})
        if nethttp.StatusServiceUnavailable != response.StatusCode() || "5" != response.Headers().Get("Retry-After") {
            t.Fatalf("expected 503 with Retry-After 5 for %s, got %d %q", accept, response.StatusCode(), response.Headers().Get("Retry-After"))
        }

        if contentType != response.Headers().Get("Content-Type") {
            t.Fatalf("expected the %s body for %s, got %q", contentType, accept, response.Headers().Get("Content-Type"))
        }

        if false == strings.Contains(readResponseBody(t, response), "service unavailable") || true == strings.Contains(readResponseBody(t, response), "session storage") {
            t.Fatalf("expected the generic unavailable message without the cause for %s", accept)
        }

        unmarked := RenderExceptionResponse(runtimeInstance, request, errors.New("session storage is down"), ExceptionRenderOptions{})
        if nethttp.StatusInternalServerError != unmarked.StatusCode() {
            t.Fatalf("expected 500 for an unmarked error for %s, got %d", accept, unmarked.StatusCode())
        }

        if _, exists := unmarked.Headers()["Retry-After"]; true == exists {
            t.Fatalf("expected no Retry-After on an unmarked error for %s", accept)
        }
    }
}

func TestRenderExceptionResponse_AStatusOutsideTheMarkIsKept(t *testing.T) {
    runtimeInstance := newErrorRendererTextAndJsonRuntime()
    request := testhelper.NewHttpTestRequestWithAccept(nethttp.MethodGet, "http://example.com/page", "application/json")

    answered := exception.NewHttpError(nethttp.StatusBadRequest, exception.HttpErrorConfig{Message: "bad request", Cause: exception.MarkInfrastructureFailure(errors.New("down"))})
    response := RenderExceptionResponse(runtimeInstance, request, answered, ExceptionRenderOptions{})
    if nethttp.StatusBadRequest != response.StatusCode() {
        t.Fatalf("expected the application's 400 around the marked cause, got %d", response.StatusCode())
    }

    if _, exists := response.Headers()["Retry-After"]; true == exists {
        t.Fatal("expected no Retry-After on the application's own answer")
    }

    beneath := exception.MarkInfrastructureFailure(exception.NewHttpError(nethttp.StatusNotFound, exception.HttpErrorConfig{Message: "no such row", Code: "row.missing"}))
    response = RenderExceptionResponse(runtimeInstance, request, beneath, ExceptionRenderOptions{})
    if nethttp.StatusServiceUnavailable != response.StatusCode() || "5" != response.Headers().Get("Retry-After") {
        t.Fatalf("expected a store's 404 beneath the mark to answer 503, got %d %q", response.StatusCode(), response.Headers().Get("Retry-After"))
    }

    if body := readResponseBody(t, response); true == strings.Contains(body, "row.missing") || true == strings.Contains(body, "no such row") {
        t.Fatalf("expected nothing of the store's answer in the body, got %s", body)
    }
}

func TestRenderExceptionResponse_ServesTheConfiguredUnavailableDelay(t *testing.T) {
    request := testhelper.NewHttpTestRequestWithAccept(nethttp.MethodGet, "http://example.com/page", "application/json")
    marked := exception.MarkInfrastructureFailure(errors.New("down"))

    response := RenderExceptionResponse(newErrorRendererTextAndJsonRuntime(), request, marked, ExceptionRenderOptions{UnavailableRetryAfter: bound.Of(7 * time.Second)})
    if "7" != response.Headers().Get("Retry-After") {
        t.Fatalf("expected Retry-After 7, got %q", response.Headers().Get("Retry-After"))
    }

    assertPanicsNamingField(
        t,
        func() {
            RenderExceptionResponse(newErrorRendererTextAndJsonRuntime(), request, marked, ExceptionRenderOptions{UnavailableRetryAfter: bound.Of(1500 * time.Millisecond)})
        },
        "the limit is not a whole number of seconds, and Retry-After is served in whole seconds",
        "ExceptionRenderOptions.UnavailableRetryAfter",
    )
}

func TestBuiltInExceptionListener_ServesTheDelayTheEventCarries(t *testing.T) {
    dispatcher := event.NewEventDispatcher(event.EventDispatcherConfig{Clock: clock.NewSystemClock()})
    runtimeInstance := newTestRuntime()

    installBuiltInExceptionListener(dispatcher)

    request := testhelper.NewHttpTestRequestWithAccept(nethttp.MethodGet, "http://example.com/page", "application/json")
    exceptionEvent := NewKernelExceptionEvent(runtimeInstance, request, exception.MarkInfrastructureFailure(errors.New("down")), KernelExceptionEventConfig{UnavailableRetryAfter: bound.Of(9 * time.Second)})

    if _, dispatchErr := dispatcher.DispatchName(runtimeInstance, kernelcontract.EventKernelException, exceptionEvent); nil != dispatchErr {
        t.Fatalf("unexpected dispatch error: %v", dispatchErr)
    }

    if nil == exceptionEvent.Response() || nethttp.StatusServiceUnavailable != exceptionEvent.Response().StatusCode() || "9" != exceptionEvent.Response().Headers().Get("Retry-After") {
        t.Fatalf("expected 503 with the event's Retry-After 9, got %v", exceptionEvent.Response())
    }

    if config.DefaultUnavailableRetryAfter != NewKernelExceptionEvent(runtimeInstance, request, errors.New("x"), KernelExceptionEventConfig{}).UnavailableRetryAfter() {
        t.Fatal("expected an event built without a delay to carry the default")
    }

    assertPanicsNamingField(
        t,
        func() {
            NewKernelExceptionEvent(runtimeInstance, request, errors.New("x"), KernelExceptionEventConfig{UnavailableRetryAfter: bound.UnlimitedDuration()})
        },
        "the limit does not admit unlimited",
        "KernelExceptionEventConfig.UnavailableRetryAfter",
    )
}

func TestExceptionListener_AStoreStatusBeneathTheMarkIsRecordedAtError(t *testing.T) {
    dispatcher := event.NewEventDispatcher(event.EventDispatcherConfig{Clock: clock.NewSystemClock()})
    capture := &exceptionListenerCaptureLogger{}
    runtimeInstance := newExceptionListenerTestRuntimeWithLogger(capture)

    installBuiltInExceptionListener(dispatcher)

    exceptionEvent := NewKernelExceptionEvent(runtimeInstance, testhelper.NewHttpTestRequestFromHttpRequest(httptest.NewRequest("GET", "/orders/7", nil)), exception.MarkInfrastructureFailure(exception.NotFound("no such row")), KernelExceptionEventConfig{})

    if _, dispatchErr := dispatcher.DispatchName(runtimeInstance, kernelcontract.EventKernelException, exceptionEvent); nil != dispatchErr {
        t.Fatalf("unexpected dispatch error: %v", dispatchErr)
    }

    if 1 != capture.errorCalls || 0 != capture.warningCalls {
        t.Fatalf("expected one error record for an outage answered 503, got %d error / %d warning", capture.errorCalls, capture.warningCalls)
    }
}

func TestRenderExceptionResponse_RefusesABadDelayOnAnyError(t *testing.T) {
    request := testhelper.NewHttpTestRequestWithAccept(nethttp.MethodGet, "http://example.com/page", "application/json")

    assertPanicsNamingField(
        t,
        func() {
            RenderExceptionResponse(newErrorRendererTextAndJsonRuntime(), request, errors.New("plain"), ExceptionRenderOptions{UnavailableRetryAfter: bound.UnlimitedDuration()})
        },
        "the limit does not admit unlimited",
        "ExceptionRenderOptions.UnavailableRetryAfter",
    )
}

func TestRenderExceptionResponse_DebugModeShowsAPlainMarkedErrorsText(t *testing.T) {
    request := testhelper.NewHttpTestRequestWithAccept(nethttp.MethodGet, "http://example.com/page", "application/json")

    response := RenderExceptionResponse(newErrorRendererTextAndJsonRuntime(), request, exception.MarkInfrastructureFailure(errors.New("redis is down at 10.0.0.5")), ExceptionRenderOptions{DebugMode: true})
    body := readResponseBody(t, response)

    if nethttp.StatusServiceUnavailable != response.StatusCode() || false == strings.Contains(body, "redis is down at 10.0.0.5") || false == strings.Contains(body, "service unavailable") {
        t.Fatalf("expected the generic message with the cause in debug mode, got %d %s", response.StatusCode(), body)
    }

    production := readResponseBody(t, RenderExceptionResponse(newErrorRendererTextAndJsonRuntime(), request, exception.MarkInfrastructureFailure(errors.New("redis is down at 10.0.0.5")), ExceptionRenderOptions{}))
    if true == strings.Contains(production, "redis is down") {
        t.Fatalf("expected the cause kept out of the production body, got %s", production)
    }
}

func TestExceptionListener_A401WithAChallengeWritesWwwAuthenticate(t *testing.T) {
    runtimeInstance := newErrorRendererTextAndJsonRuntime()
    unauthorized := exception.NewHttpError(401, exception.HttpErrorConfig{Message: "unauthorized", Challenge: `Bearer realm="api"`})

    for _, accept := range []string{"application/json", "text/html", "text/plain"} {
        request := httptest.NewRequest("GET", "/api/test", nil)
        request.Header.Set("Accept", accept)

        response := RenderExceptionResponse(runtimeInstance, testhelper.NewHttpTestRequestFromHttpRequest(request), unauthorized, ExceptionRenderOptions{})
        if 401 != response.StatusCode() || `Bearer realm="api"` != response.Headers().Get("WWW-Authenticate") {
            t.Fatalf("expected 401 with the challenge for %s, got %d %q", accept, response.StatusCode(), response.Headers().Get("WWW-Authenticate"))
        }
    }
}

func TestExceptionListener_A401WithoutOneWritesNone(t *testing.T) {
    runtimeInstance := newErrorRendererTextAndJsonRuntime()
    request := httptest.NewRequest("GET", "/api/test", nil)

    for _, err := range []error{exception.Unauthorized(""), exception.Forbidden(""), exception.MarkInfrastructureFailure(exception.NewHttpError(401, exception.HttpErrorConfig{Challenge: "Bearer"}))} {
        response := RenderExceptionResponse(runtimeInstance, testhelper.NewHttpTestRequestFromHttpRequest(request), err, ExceptionRenderOptions{})
        if _, exists := response.Headers()["Www-Authenticate"]; true == exists {
            t.Fatalf("expected no challenge for %v, got %q", err, response.Headers().Get("WWW-Authenticate"))
        }
    }
}

func TestExceptionListener_ADeliberateRefusalBesideACancellationKeepsItsOwnMessage(t *testing.T) {
    requestContext, hangup := context.WithCancel(context.Background())
    hangup()

    for name, row := range map[string]struct {
        err     error
        message string
    }{
        "a refusal":      {exception.NewHttpError(403, exception.HttpErrorConfig{Message: "forbidden", Cause: context.Canceled}), "unhandled exception"},
        "a cancellation": {exception.NewError("the read was cut", nil, context.Canceled), "request cancelled by client"},
    } {
        logger := &recordsCaptureLogger{}
        recordExceptionOccurrence(logger, testhelper.NewHttpTestRequestFromHttpRequest(httptest.NewRequest("GET", "/", nil).WithContext(requestContext)), row.err)

        if 1 != len(logger.records) || row.message != logger.records[0].message || loggingcontract.LevelWarning != logger.records[0].level {
            t.Fatalf("expected %s filed at warning as %q, got %+v", name, row.message, logger.records)
        }
    }
}
