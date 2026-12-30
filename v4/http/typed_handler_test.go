package http

import (
    "context"
    "errors"
    nethttp "net/http"
    "net/http/httptest"
    "reflect"
    "strconv"
    "strings"
    "testing"

    "github.com/precision-soft/melody/v4/config"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/container/runtime"
    "github.com/precision-soft/melody/v4/exception"
    httpcontract "github.com/precision-soft/melody/v4/http/contract"
    "github.com/precision-soft/melody/v4/internal/testhelper"
    "github.com/precision-soft/melody/v4/logging"
    loggingcontract "github.com/precision-soft/melody/v4/logging/contract"
    "github.com/precision-soft/melody/v4/session"
    "github.com/precision-soft/melody/v4/validation"
)

type jsonHandlerTestRequest struct {
    Name string `json:"name" validate:"notBlank"`
}

func newJsonHandlerRuntimeWithBodyLimit(maxRequestBodyBytes int) containercontract.Runtime {
    serviceContainer := newHttpTestContainerWithSessionStorageAndEnvironmentValues(
        session.NewInMemoryStorage(session.InMemoryStorageConfig{}),
        map[string]string{
            config.HttpMaxRequestBodyBytesKey: strconv.Itoa(maxRequestBodyBytes),
        },
    )

    serviceContainer.MustRegister(
        validation.ServiceValidator,
        func(resolver containercontract.Resolver) (*validation.Validator, error) {
            return validation.NewValidator(validation.ValidatorConfig{}), nil
        },
        containercontract.RegisterOptions{},
    )

    return runtime.NewRequest(context.Background(), serviceContainer.NewScope())
}

func newJsonHandlerRuntimeWithLogger(logger loggingcontract.Logger) containercontract.Runtime {
    serviceContainer := newHttpTestContainer()
    serviceContainer.MustOverrideProtectedInstance(logging.ServiceLogger, logger, containercontract.OverrideOptions{})

    serviceContainer.MustRegister(
        validation.ServiceValidator,
        func(resolver containercontract.Resolver) (*validation.Validator, error) {
            return validation.NewValidator(validation.ValidatorConfig{}), nil
        },
        containercontract.RegisterOptions{},
    )

    return runtime.NewRequest(context.Background(), serviceContainer.NewScope())
}

func requireJsonHandlerBadRequest(t *testing.T, handleErr error) {
    t.Helper()

    if nil == handleErr {
        t.Fatalf("expected a rejection")
    }

    httpException := exception.AsHttpException(handleErr)
    if nil == httpException {
        t.Fatalf("expected an http exception, got %T: %v", handleErr, handleErr)
    }

    if nethttp.StatusBadRequest != httpException.StatusCode() {
        t.Fatalf("expected the rejection to carry status %d, got %d", nethttp.StatusBadRequest, httpException.StatusCode())
    }
}

func TestJsonHandler_DecodesValidBodyAndCallsHandle(t *testing.T) {
    runtimeInstance := newJsonHandlerRuntime()

    var captured jsonHandlerTestRequest
    handler := JsonHandler(func(currentRuntime containercontract.Runtime, request httpcontract.Request, body jsonHandlerTestRequest) (httpcontract.Response, error) {
        captured = body

        return TextResponse(nethttp.StatusOK, "ok"), nil
    }, JsonHandlerConfig{})

    httpRequest := newJsonPostRequest("/x", strings.NewReader(`{"name":"abc"}`))
    request := NewRequest(httpRequest, runtimeInstance, RequestConfig{})

    response, handleErr := handler(runtimeInstance, httptest.NewRecorder(), request)
    if nil != handleErr {
        t.Fatalf("unexpected error: %v", handleErr)
    }

    if nil == response {
        t.Fatalf("expected a response")
    }

    if "abc" != captured.Name {
        t.Fatalf("expected decoded body name 'abc', got %q", captured.Name)
    }
}

func TestJsonHandler_RejectsInvalidBody(t *testing.T) {
    runtimeInstance := newJsonHandlerRuntime()

    handler := JsonHandler(func(currentRuntime containercontract.Runtime, request httpcontract.Request, body jsonHandlerTestRequest) (httpcontract.Response, error) {
        return TextResponse(nethttp.StatusOK, "ok"), nil
    }, JsonHandlerConfig{})

    httpRequest := newJsonPostRequest("/x", strings.NewReader(`{"name":""}`))
    request := NewRequest(httpRequest, runtimeInstance, RequestConfig{})

    _, handleErr := handler(runtimeInstance, httptest.NewRecorder(), request)
    if nil == handleErr {
        t.Fatalf("expected a validation error for a blank name")
    }

    requireJsonHandlerBadRequest(t, handleErr)
}

func TestJsonHandler_RejectsTrailingData(t *testing.T) {
    runtimeInstance := newJsonHandlerRuntime()

    handled := false
    handler := JsonHandler(func(currentRuntime containercontract.Runtime, request httpcontract.Request, body jsonHandlerTestRequest) (httpcontract.Response, error) {
        handled = true

        return TextResponse(nethttp.StatusOK, "ok"), nil
    }, JsonHandlerConfig{})

    httpRequest := newJsonPostRequest("/x", strings.NewReader(`{"name":"abc"} garbage`))
    request := NewRequest(httpRequest, runtimeInstance, RequestConfig{})

    _, handleErr := handler(runtimeInstance, httptest.NewRecorder(), request)
    if nil == handleErr {
        t.Fatalf("expected an error for trailing data after the first json value")
    }
    if true == handled {
        t.Fatalf("handler must not run when the body carries trailing data")
    }

    requireJsonHandlerBadRequest(t, handleErr)
}

func TestJsonHandler_RejectsANullBodyForAPointerRequest(t *testing.T) {
    runtimeInstance := newJsonHandlerRuntime()

    handled := false
    receivedNil := false
    handler := JsonHandler(func(currentRuntime containercontract.Runtime, request httpcontract.Request, body *jsonHandlerTestRequest) (httpcontract.Response, error) {
        handled = true
        receivedNil = nil == body

        return TextResponse(nethttp.StatusOK, "ok"), nil
    }, JsonHandlerConfig{})

    httpRequest := newJsonPostRequest("/x", strings.NewReader(`null`))
    request := NewRequest(httpRequest, runtimeInstance, RequestConfig{})

    _, handleErr := handler(runtimeInstance, httptest.NewRecorder(), request)
    if nil == handleErr {
        t.Fatalf("expected a null body to be rejected, handler ran: %v, received a nil body: %v", handled, receivedNil)
    }

    if true == handled {
        t.Fatalf("handler must not run for a null body")
    }

    requireJsonHandlerBadRequest(t, handleErr)
}

func TestJsonHandler_AcceptsAPointerRequestBody(t *testing.T) {
    runtimeInstance := newJsonHandlerRuntime()

    var captured *jsonHandlerTestRequest
    handler := JsonHandler(func(currentRuntime containercontract.Runtime, request httpcontract.Request, body *jsonHandlerTestRequest) (httpcontract.Response, error) {
        captured = body

        return TextResponse(nethttp.StatusOK, "ok"), nil
    }, JsonHandlerConfig{})

    httpRequest := newJsonPostRequest("/x", strings.NewReader(`{"name":"abc"}`))
    request := NewRequest(httpRequest, runtimeInstance, RequestConfig{})

    _, handleErr := handler(runtimeInstance, httptest.NewRecorder(), request)
    if nil != handleErr {
        t.Fatalf("unexpected error: %v", handleErr)
    }

    if nil == captured || "abc" != captured.Name {
        t.Fatalf("expected the pointer body to be decoded, got %v", captured)
    }
}

func TestJsonHandler_RejectsAnEmptyObjectThatFailsValidation(t *testing.T) {
    runtimeInstance := newJsonHandlerRuntime()

    handled := false
    handler := JsonHandler(func(currentRuntime containercontract.Runtime, request httpcontract.Request, body *jsonHandlerTestRequest) (httpcontract.Response, error) {
        handled = true

        return TextResponse(nethttp.StatusOK, "ok"), nil
    }, JsonHandlerConfig{})

    httpRequest := newJsonPostRequest("/x", strings.NewReader(`{}`))
    request := NewRequest(httpRequest, runtimeInstance, RequestConfig{})

    _, handleErr := handler(runtimeInstance, httptest.NewRecorder(), request)
    if nil == handleErr {
        t.Fatalf("expected a blank name to be rejected")
    }

    if true == handled {
        t.Fatalf("handler must not run when validation fails")
    }

    requireJsonHandlerBadRequest(t, handleErr)
}

func TestJsonHandler_AnswersAnOversizedBodyWith413RatherThanInvalidJson(t *testing.T) {
    runtimeInstance := newJsonHandlerRuntimeWithBodyLimit(8)

    handler := JsonHandler(func(currentRuntime containercontract.Runtime, request httpcontract.Request, body jsonHandlerTestRequest) (httpcontract.Response, error) {
        return TextResponse(nethttp.StatusOK, "ok"), nil
    }, JsonHandlerConfig{})

    httpRequest := newJsonPostRequest("/x", strings.NewReader(`{"name":"a much longer name than the limit"}`))
    request := NewRequest(httpRequest, runtimeInstance, RequestConfig{})

    _, handleErr := handler(runtimeInstance, httptest.NewRecorder(), request)

    httpException := exception.AsHttpException(handleErr)
    if nil == httpException {
        t.Fatalf("expected an http exception, got %T: %v", handleErr, handleErr)
    }

    if nethttp.StatusRequestEntityTooLarge != httpException.StatusCode() {
        t.Fatalf("expected status %d, got %d", nethttp.StatusRequestEntityTooLarge, httpException.StatusCode())
    }
}

func TestJsonHandler_CarriesTheDecoderDiagnosisAsTheRefusalCause(t *testing.T) {
    runtimeInstance := newJsonHandlerRuntime()

    handler := JsonHandler(func(currentRuntime containercontract.Runtime, request httpcontract.Request, body jsonHandlerTestRequest) (httpcontract.Response, error) {
        return TextResponse(nethttp.StatusOK, "ok"), nil
    }, JsonHandlerConfig{})

    httpRequest := newJsonPostRequest("/x", strings.NewReader(`{"name": 42}`))
    request := NewRequest(httpRequest, runtimeInstance, RequestConfig{})

    _, handleErr := handler(runtimeInstance, httptest.NewRecorder(), request)

    httpException := exception.AsHttpException(handleErr)
    if nil == httpException {
        t.Fatalf("expected an http exception, got %T: %v", handleErr, handleErr)
    }

    if nil == httpException.CauseErr() {
        t.Fatalf("expected the decoder cause to travel with the refusal")
    }
}

func TestJsonHandler_ServesValidationDetailUnderTheValidationErrorsKey(t *testing.T) {
    runtimeInstance := newJsonHandlerRuntime()

    handler := JsonHandler(func(currentRuntime containercontract.Runtime, request httpcontract.Request, body jsonHandlerTestRequest) (httpcontract.Response, error) {
        return TextResponse(nethttp.StatusOK, "ok"), nil
    }, JsonHandlerConfig{})

    httpRequest := newJsonPostRequest("/x", strings.NewReader(`{"name":""}`))
    request := NewRequest(httpRequest, runtimeInstance, RequestConfig{})

    _, handleErr := handler(runtimeInstance, httptest.NewRecorder(), request)

    httpException := exception.AsHttpException(handleErr)
    if nil == httpException {
        t.Fatalf("expected an http exception, got %T: %v", handleErr, handleErr)
    }

    if _, exists := httpException.Context()["validationErrors"]; false == exists {
        t.Fatalf("expected the validation detail under validationErrors, got context %v", httpException.Context())
    }
}

func TestJsonHandler_RefusesANullBodyBoundToASlice(t *testing.T) {
    runtimeInstance := newJsonHandlerRuntime()

    handled := false
    handler := JsonHandler(func(currentRuntime containercontract.Runtime, request httpcontract.Request, body []jsonHandlerTestRequest) (httpcontract.Response, error) {
        handled = true

        return TextResponse(nethttp.StatusOK, "ok"), nil
    }, JsonHandlerConfig{})

    httpRequest := newJsonPostRequest("/x", strings.NewReader(`null`))
    request := NewRequest(httpRequest, runtimeInstance, RequestConfig{})

    _, handleErr := handler(runtimeInstance, httptest.NewRecorder(), request)

    if nil == handleErr {
        t.Fatalf("expected a null body to be refused")
    }

    if true == handled {
        t.Fatalf("handler must not run for a null body")
    }
}

func jsonHandlerOutcome[T any](t *testing.T, body string) (bool, error) {
    t.Helper()

    runtimeInstance := newJsonHandlerRuntime()

    handled := false
    handler := JsonHandler(func(currentRuntime containercontract.Runtime, request httpcontract.Request, bound T) (httpcontract.Response, error) {
        handled = true

        return TextResponse(nethttp.StatusOK, "ok"), nil
    }, JsonHandlerConfig{})

    request := NewRequest(newJsonPostRequest("/x", strings.NewReader(body)), runtimeInstance, RequestConfig{})

    _, handleErr := handler(runtimeInstance, httptest.NewRecorder(), request)

    return handled, handleErr
}

func TestJsonHandler_RefusesANullBodyForEveryKind(t *testing.T) {
    outcomes := map[string]func(body string) (bool, error){
        "pointer": func(body string) (bool, error) { return jsonHandlerOutcome[*nullBodyProbe](t, body) },
        "slice":   func(body string) (bool, error) { return jsonHandlerOutcome[[]nullBodyProbe](t, body) },
        "map":     func(body string) (bool, error) { return jsonHandlerOutcome[map[string]any](t, body) },
        "any":     func(body string) (bool, error) { return jsonHandlerOutcome[any](t, body) },
        "struct":  func(body string) (bool, error) { return jsonHandlerOutcome[nullBodyProbe](t, body) },
    }

    controls := map[string]string{"pointer": `{}`, "slice": `[]`, "map": `{}`, "any": `{}`, "struct": `{}`}

    for kind, outcome := range outcomes {
        handled, handleErr := outcome(" \r\n\tnull \n")
        if nil == handleErr || true == handled {
            t.Fatalf("%s: expected a null body refused before the handler, handled %v error %v", kind, handled, handleErr)
        }

        if httpException := exception.AsHttpException(handleErr); nil == httpException || nethttp.StatusBadRequest != httpException.StatusCode() {
            t.Fatalf("%s: expected the refusal answered 400, got %v", kind, handleErr)
        }

        handled, handleErr = outcome(controls[kind])
        if nil != handleErr || false == handled {
            t.Fatalf("%s: expected %s handled, handled %v error %v", kind, controls[kind], handled, handleErr)
        }
    }
}

func TestJsonHandler_RefusesANilHandleAtConstruction(t *testing.T) {
    testhelper.AssertPanicsWithError(
        t,
        func() {
            JsonHandler[jsonHandlerTestRequest](nil, JsonHandlerConfig{})
        },
        "json handler may not be nil",
    )
}

func TestJsonHandler_KeepsTheRefusalWhenTheResponderAnswersNothing(t *testing.T) {
    runtimeInstance := newJsonHandlerRuntime()

    handler := JsonHandler(
        func(currentRuntime containercontract.Runtime, request httpcontract.Request, body jsonHandlerTestRequest) (httpcontract.Response, error) {
            return TextResponse(nethttp.StatusOK, "ok"), nil
        },
        JsonHandlerConfig{ErrorResponder: func(
            currentRuntime containercontract.Runtime,
            request httpcontract.Request,
            refusal JsonHandlerRefusal,
        ) (httpcontract.Response, error) {
            return nil, nil
        }},
    )

    httpRequest := newJsonPostRequest("/x", strings.NewReader(`{`))
    request := NewRequest(httpRequest, runtimeInstance, RequestConfig{})

    response, handleErr := handler(runtimeInstance, httptest.NewRecorder(), request)

    if nil != response {
        t.Fatalf("expected no response, got %v", response)
    }

    if nil == handleErr {
        t.Fatalf("expected the refusal to stand when the responder answers nothing")
    }
}

func TestJsonHandler_ContainsAPanickingResponder(t *testing.T) {
    recordingLogger := &errorContextRecordingLogger{}
    runtimeInstance := newJsonHandlerRuntimeWithLogger(recordingLogger)

    handler := JsonHandler(
        func(currentRuntime containercontract.Runtime, request httpcontract.Request, body jsonHandlerTestRequest) (httpcontract.Response, error) {
            return TextResponse(nethttp.StatusOK, "ok"), nil
        },
        JsonHandlerConfig{ErrorResponder: func(
            currentRuntime containercontract.Runtime,
            request httpcontract.Request,
            refusal JsonHandlerRefusal,
        ) (httpcontract.Response, error) {
            panic("responder exploded")
        }},
    )

    httpRequest := newJsonPostRequest("/x", strings.NewReader(`{`))
    request := NewRequest(httpRequest, runtimeInstance, RequestConfig{})

    response, handleErr := handler(runtimeInstance, httptest.NewRecorder(), request)
    if nil != response {
        t.Fatalf("expected no response from a responder that panicked, got %v", response)
    }

    requireJsonHandlerBadRequest(t, handleErr)

    logContext, logged := recordingLogger.errorContextFor("json handler error responder panicked")
    if false == logged {
        t.Fatalf("expected the contained panic to be recorded where it was caught; nothing downstream can still produce it")
    }

    errorText, hasErrorText := logContext["error"].(string)
    if false == hasErrorText || false == strings.Contains(errorText, "responder exploded") {
        t.Fatalf("expected the record to name the panic, got context %v", logContext)
    }

    panicStack, hasStack := logContext["panicStack"].(string)
    if false == hasStack || "" == panicStack {
        t.Fatalf("expected the record to carry the panic-site stack, got context %v", logContext)
    }

    if false == strings.Contains(panicStack, "goroutine") {
        t.Fatalf("expected a goroutine stack in the panicStack field, got %q", panicStack)
    }
}

func TestJsonHandler_HandsTheResponderTheCauseItNeedsToRenderTheDetail(t *testing.T) {
    runtimeInstance := newJsonHandlerRuntime()

    var receivedCause error
    var receivedRefusal JsonHandlerRefusal
    handler := JsonHandler(
        func(currentRuntime containercontract.Runtime, request httpcontract.Request, body jsonHandlerTestRequest) (httpcontract.Response, error) {
            return TextResponse(nethttp.StatusOK, "ok"), nil
        },
        JsonHandlerConfig{ErrorResponder: func(
            currentRuntime containercontract.Runtime,
            request httpcontract.Request,
            refusal JsonHandlerRefusal,
        ) (httpcontract.Response, error) {
            receivedCause = refusal.Cause
            receivedRefusal = refusal

            return TextResponse(refusal.Status, refusal.Message), nil
        }},
    )

    httpRequest := newJsonPostRequest("/x", strings.NewReader(`{"name":""}`))
    request := NewRequest(httpRequest, runtimeInstance, RequestConfig{})

    if _, handleErr := handler(runtimeInstance, httptest.NewRecorder(), request); nil != handleErr {
        t.Fatalf("expected the responder's response to be served, got %v", handleErr)
    }

    if 0 == receivedRefusal.Status || "" == receivedRefusal.Message {
        t.Fatalf("expected the responder to be handed the status and the message, got %+v", receivedRefusal)
    }

    if nil == receivedCause {
        t.Fatalf("expected the responder to be handed the refusal itself")
    }

    if nil == exception.AsHttpException(receivedCause) {
        t.Fatalf("expected the cause to carry the http exception, got %T", receivedCause)
    }
}

func TestHandleJson_DeclaresTheRequestTypeOnTheRoute(t *testing.T) {
    router := NewRouter()

    HandleJson(router, "/items", handleJsonTestHandle, RouteOptions{Name: "items"}, JsonHandlerConfig{})

    definition, exists := router.RouteDefinition("items")
    if false == exists || reflect.TypeFor[jsonHandlerTestRequest]() != definition.RequestType() {
        t.Fatalf("expected the bound type declared on the route, got %v", definition)
    }
}

func TestHandleJson_ServesThroughJsonHandler(t *testing.T) {
    router := NewRouter()

    HandleJson(router, "/items", handleJsonTestHandle, RouteOptions{Methods: []string{nethttp.MethodPost}}, JsonHandlerConfig{})

    matchResult, matched := router.Match(nethttp.MethodPost, "/items", "", "")
    if false == matched {
        t.Fatalf("expected the route to match")
    }

    runtimeInstance := newJsonHandlerRuntime()

    response, handleErr := matchResult.Handler(runtimeInstance, httptest.NewRecorder(), NewRequest(newJsonPostRequest("/items", strings.NewReader(`{"name":"abc"}`)), runtimeInstance, RequestConfig{}))
    if nil != handleErr || nil == response || nethttp.StatusOK != response.StatusCode() {
        t.Fatalf("expected the handle to answer, got %v %v", response, handleErr)
    }

    _, refusedErr := matchResult.Handler(runtimeInstance, httptest.NewRecorder(), NewRequest(newJsonPostRequest("/items", strings.NewReader(`{"name":""}`)), runtimeInstance, RequestConfig{}))
    requireJsonHandlerBadRequest(t, refusedErr)
}

func TestHandleJson_OptionsDeclaringAnotherType_Refused(t *testing.T) {
    router := NewRouter()

    defer func() {
        recoveredErr, _ := recover().(*exception.Error)
        if nil == recoveredErr || "the route options declare another request type than the handler binds" != recoveredErr.Message() || "/items" != recoveredErr.Context()["pattern"] || "string" != recoveredErr.Context()["declared"] || "http.jsonHandlerTestRequest" != recoveredErr.Context()["bound"] {
            t.Fatalf("expected the conflicting type refused naming both, got %v", recoveredErr)
        }

        if 0 != len(router.RouteDefinitions()) {
            t.Fatalf("expected no route registered")
        }
    }()

    HandleJson(router, "/items", handleJsonTestHandle, RouteOptions{RequestType: reflect.TypeFor[string]()}, JsonHandlerConfig{})
}

func TestHandleJson_OptionsDeclaringTheSameType_Admitted(t *testing.T) {
    router := NewRouter()

    HandleJson(router, "/items", handleJsonTestHandle, RouteOptions{Name: "items", RequestType: reflect.TypeFor[jsonHandlerTestRequest]()}, JsonHandlerConfig{})

    if _, exists := router.RouteDefinition("items"); false == exists {
        t.Fatalf("expected the route registered")
    }
}

func TestHandleJson_OnAGroup_KeepsTheTypeAndThePrefix(t *testing.T) {
    router := NewRouter()
    group := router.Group(GroupConfig{PathPrefix: "/api", NamePrefix: "api."})

    HandleJson(group, "/items", handleJsonTestHandle, RouteOptions{Name: "items", Protection: RouteProtectionConfig{CsrfDisabled: true}, Methods: []string{nethttp.MethodPost}}, JsonHandlerConfig{})

    definition, exists := router.RouteDefinition("api.items")
    if false == exists || "/api/items" != definition.Pattern() || reflect.TypeFor[jsonHandlerTestRequest]() != definition.RequestType() {
        t.Fatalf("expected the grouped route under its prefix with its type, got %v", definition)
    }

    protection, _ := definition.Attributes()[RouteAttributeProtection].(RouteProtectionConfig)
    if false == protection.CsrfDisabled {
        t.Fatalf("expected the grouped route to keep its protection")
    }
}

func TestJsonHandler_RefusesABodyThatIsNotJsonWith415ThroughTheResponder(t *testing.T) {
    runtimeInstance := newJsonHandlerRuntime()

    handled := false
    var receivedRefusal JsonHandlerRefusal
    handler := JsonHandler(
        func(currentRuntime containercontract.Runtime, request httpcontract.Request, body jsonHandlerTestRequest) (httpcontract.Response, error) {
            handled = true

            return TextResponse(nethttp.StatusOK, "ok"), nil
        },
        JsonHandlerConfig{ErrorResponder: func(
            currentRuntime containercontract.Runtime,
            request httpcontract.Request,
            refusal JsonHandlerRefusal,
        ) (httpcontract.Response, error) {
            receivedRefusal = refusal

            return TextResponse(refusal.Status, refusal.Message), nil
        }},
    )

    httpRequest := httptest.NewRequest(nethttp.MethodPost, "/x", strings.NewReader(`{"name":"abc"}`))
    httpRequest.Header.Set("Content-Type", "text/plain")

    response, handleErr := handler(runtimeInstance, httptest.NewRecorder(), NewRequest(httpRequest, runtimeInstance, RequestConfig{}))
    if nil != handleErr || nil == response || nethttp.StatusUnsupportedMediaType != response.StatusCode() {
        t.Fatalf("expected the responder's 415, got %v %v", response, handleErr)
    }

    if nethttp.StatusUnsupportedMediaType != receivedRefusal.Status || "unsupported media type" != receivedRefusal.Message || false == exception.ChainIs(receivedRefusal.Cause, ErrUnsupportedMediaType) {
        t.Fatalf("expected the 415 refusal handed to the responder, got %+v", receivedRefusal)
    }

    if true == handled {
        t.Fatalf("expected the handle not to run")
    }
}

func TestJsonHandler_ReadsAnyBodyThroughItsMediaTypeDoor(t *testing.T) {
    runtimeInstance := newJsonHandlerRuntime()

    for name, config := range map[string]JsonHandlerConfig{
        "checked":   {},
        "unchecked": {MediaTypeUnchecked: true},
    } {
        t.Run(name, func(t *testing.T) {
            var captured jsonHandlerTestRequest
            handler := JsonHandler(func(currentRuntime containercontract.Runtime, request httpcontract.Request, body jsonHandlerTestRequest) (httpcontract.Response, error) {
                captured = body

                return TextResponse(nethttp.StatusOK, "ok"), nil
            }, config)

            httpRequest := httptest.NewRequest(nethttp.MethodPost, "/x", strings.NewReader(`{"name":"abc"}`))

            _, handleErr := handler(runtimeInstance, httptest.NewRecorder(), NewRequest(httpRequest, runtimeInstance, RequestConfig{}))

            if true == config.MediaTypeUnchecked {
                if nil != handleErr || "abc" != captured.Name {
                    t.Fatalf("expected the door to bind a body without a Content-Type, got %v %+v", handleErr, captured)
                }

                return
            }

            if httpException := exception.AsHttpException(handleErr); nil == httpException || nethttp.StatusUnsupportedMediaType != httpException.StatusCode() {
                t.Fatalf("expected the 415 refusal of a body without a Content-Type, got %v", handleErr)
            }
        })
    }
}

func TestHandleJson_ReadsAnyBodyOnARouteThatTurnsTheMediaTypeCheckOff(t *testing.T) {
    router := NewRouter()

    HandleJson(router, "/items", handleJsonTestHandle, RouteOptions{Methods: []string{nethttp.MethodPost}, Protection: RouteProtectionConfig{JsonMediaTypeUnchecked: true}}, JsonHandlerConfig{})

    handler := NewKernel(router, KernelConfig{}).ServeHttp(newHttpTestContainerWithValidator())

    recorder := httptest.NewRecorder()
    httpRequest := httptest.NewRequest(nethttp.MethodPost, "/items", strings.NewReader(`{"name":"abc"}`))
    httpRequest.Header.Set("Content-Type", "text/plain")

    handler.ServeHTTP(recorder, httpRequest)

    if nethttp.StatusOK != recorder.Code {
        t.Fatalf("expected the route's door to serve a text/plain json body, got %d %s", recorder.Code, recorder.Body.String())
    }
}

func TestHandleJson_AnswersTheClient415ForABodyThatIsNotJson(t *testing.T) {
    router := NewRouter()

    HandleJson(router, "/items", handleJsonTestHandle, RouteOptions{Methods: []string{nethttp.MethodPost}}, JsonHandlerConfig{})

    handler := NewKernel(router, KernelConfig{}).ServeHttp(newHttpTestContainerWithValidator())

    recorder := httptest.NewRecorder()
    httpRequest := httptest.NewRequest(nethttp.MethodPost, "/items", strings.NewReader(`{"name":"abc"}`))
    httpRequest.Header.Set("Content-Type", "text/plain")
    httpRequest.Header.Set("Accept", "application/json")

    handler.ServeHTTP(recorder, httpRequest)

    if nethttp.StatusUnsupportedMediaType != recorder.Code || false == strings.Contains(recorder.Body.String(), "unsupported media type") {
        t.Fatalf("expected the client to be answered 415, got %d %s", recorder.Code, recorder.Body.String())
    }
}

func TestJsonHandler_HandsTheResponderTheStatusTheFrameworkWouldAnswerForAServerFailure(t *testing.T) {
    for name, scenario := range map[string]struct {
        refusal error
        status  int
        message string
    }{
        "a validator failure":   {exception.NewError("the request body could not be validated", nil, errors.New("no context")), nethttp.StatusInternalServerError, "internal server error"},
        "an unavailable outage": {exception.MarkInfrastructureFailure(errors.New("store down")), nethttp.StatusServiceUnavailable, "service unavailable"},
        "a client refusal":      {exception.BadRequest("validation failed"), nethttp.StatusBadRequest, "validation failed"},
    } {
        recordingLogger := &errorContextRecordingLogger{}
        runtimeInstance := newJsonHandlerRuntimeWithLogger(recordingLogger)

        var receivedRefusal JsonHandlerRefusal
        config := JsonHandlerConfig{ErrorResponder: func(
            currentRuntime containercontract.Runtime,
            request httpcontract.Request,
            refusal JsonHandlerRefusal,
        ) (httpcontract.Response, error) {
            receivedRefusal = refusal

            return TextResponse(refusal.Status, refusal.Message), nil
        }}

        request := NewRequest(newJsonPostRequest("/x", strings.NewReader(`{}`)), runtimeInstance, RequestConfig{})

        response, handleErr := jsonHandlerError(config, runtimeInstance, request, scenario.refusal)
        if nil != handleErr || nil == response {
            t.Fatalf("%s: expected the responder's response, got %v %v", name, response, handleErr)
        }

        if scenario.status != receivedRefusal.Status || scenario.message != receivedRefusal.Message {
            t.Fatalf("%s: expected %d %q handed to the responder, got %+v", name, scenario.status, scenario.message, receivedRefusal)
        }

        _, filed := recordingLogger.errorContextFor("json handler error responder answered a server failure")
        if (nethttp.StatusInternalServerError <= scenario.status) != filed {
            t.Fatalf("%s: expected a server failure, and only one, filed when the responder answers it, filed %v", name, filed)
        }
    }
}

func TestJsonHandler_APanickingResponderOverAServerFailureLeavesTheRefusalToTheKernelsRecord(t *testing.T) {
    recordingLogger := &errorContextRecordingLogger{}
    runtimeInstance := newJsonHandlerRuntimeWithLogger(recordingLogger)

    refusal := exception.NewError("the request body could not be validated", nil, errors.New("no context"))
    config := JsonHandlerConfig{ErrorResponder: func(
        currentRuntime containercontract.Runtime,
        request httpcontract.Request,
        refusal JsonHandlerRefusal,
    ) (httpcontract.Response, error) {
        panic("responder exploded")
    }}

    request := NewRequest(newJsonPostRequest("/x", strings.NewReader(`{}`)), runtimeInstance, RequestConfig{})

    if _, handleErr := jsonHandlerError(config, runtimeInstance, request, refusal); false == errors.Is(handleErr, refusal) {
        t.Fatalf("expected the refusal handed back for the kernel to file, got %v", handleErr)
    }

    if _, filed := recordingLogger.errorContextFor("json handler error responder answered a server failure"); true == filed {
        t.Fatal("expected no second record of the refusal the kernel files")
    }
}

func TestJsonHandler_FilesTheServerFailureAResponderErrorWouldHide(t *testing.T) {
    for name, scenario := range map[string]struct {
        refusal error
        filed   bool
    }{
        "a validator failure": {exception.NewError("the request body could not be validated", nil, errors.New("no context")), true},
        "a client refusal":    {exception.BadRequest("validation failed"), false},
    } {
        recordingLogger := &errorContextRecordingLogger{}
        runtimeInstance := newJsonHandlerRuntimeWithLogger(recordingLogger)

        responderFailure := errors.New("responder failed")
        config := JsonHandlerConfig{ErrorResponder: func(
            currentRuntime containercontract.Runtime,
            request httpcontract.Request,
            refusal JsonHandlerRefusal,
        ) (httpcontract.Response, error) {
            return nil, responderFailure
        }}

        request := NewRequest(newJsonPostRequest("/x", strings.NewReader(`{}`)), runtimeInstance, RequestConfig{})

        _, handleErr := jsonHandlerError(config, runtimeInstance, request, scenario.refusal)
        if false == errors.Is(handleErr, responderFailure) {
            t.Fatalf("%s: expected the responder's error, got %v", name, handleErr)
        }

        _, filed := recordingLogger.errorContextFor("json handler error responder answered a server failure")
        if scenario.filed != filed {
            t.Fatalf("%s: expected the server failure filed %v, got %v", name, scenario.filed, filed)
        }
    }
}

func TestJsonHandler_AResponderThatAnswersAResponseAndAnErrorHasTheResponseClosed(t *testing.T) {
    body := &closeCountingBody{Reader: strings.NewReader("lost")}
    responderErr := errors.New("the responder failed")
    runtimeInstance := newJsonHandlerRuntime()

    handler := JsonHandler(
        func(currentRuntime containercontract.Runtime, request httpcontract.Request, body jsonHandlerTestRequest) (httpcontract.Response, error) {
            return TextResponse(nethttp.StatusOK, "ok"), nil
        },
        JsonHandlerConfig{ErrorResponder: func(containercontract.Runtime, httpcontract.Request, JsonHandlerRefusal) (httpcontract.Response, error) {
            response := EmptyResponse(nethttp.StatusOK)
            response.SetBodyReader(body)

            return response, responderErr
        }},
    )

    response, handleErr := handler(runtimeInstance, httptest.NewRecorder(), NewRequest(newJsonPostRequest("/x", strings.NewReader(`{`)), runtimeInstance, RequestConfig{}))
    if nil != response || responderErr != handleErr || 1 != body.closes {
        t.Fatalf("expected the error alone and the body closed once, got %v %v and %d closes", response, handleErr, body.closes)
    }
}
