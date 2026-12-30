package http

import (
    "context"
    "encoding/json"
    "errors"
    "io"
    nethttp "net/http"
    "net/http/httptest"
    "strings"
    "testing"
    "time"

    "github.com/precision-soft/melody/v4/bound"
    "github.com/precision-soft/melody/v4/config"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/container/runtime"
    "github.com/precision-soft/melody/v4/exception"
    httpcontract "github.com/precision-soft/melody/v4/http/contract"
    "github.com/precision-soft/melody/v4/internal"
    "github.com/precision-soft/melody/v4/session"
    "github.com/precision-soft/melody/v4/validation"
    validationcontract "github.com/precision-soft/melody/v4/validation/contract"
)

func TestRequest_BindJsonOversizedBodyReturns413(t *testing.T) {
    var bindErr error

    router := NewRouter()
    router.Handle(
        "/bind",
        func(runtimeInstance containercontract.Runtime, writer nethttp.ResponseWriter, request httpcontract.Request) (httpcontract.Response, error) {
            concreteRequest := request.(*Request)

            var target map[string]any
            bindErr = concreteRequest.BindJson(&target)

            return TextResponse(nethttp.StatusOK, "ok"), nil
        },
        RouteOptions{Methods: []string{nethttp.MethodPost}},
    )

    serviceContainer := newHttpTestContainer()
    handler := NewKernel(router, KernelConfig{}).ServeHttp(serviceContainer)

    oversizedBody := strings.Repeat("a", 2*1024*1024)
    request := newJsonPostRequest("/bind", strings.NewReader(oversizedBody))
    recorder := httptest.NewRecorder()

    handler.ServeHTTP(recorder, request)

    if nil == bindErr {
        t.Fatalf("expected BindJson to return an error for an oversized body")
    }

    httpException, ok := bindErr.(*exception.HttpException)
    if false == ok {
        t.Fatalf("expected an *exception.HttpException, got %T", bindErr)
    }

    if nethttp.StatusRequestEntityTooLarge != httpException.StatusCode() {
        t.Fatalf("expected status %d for an oversized body, got %d", nethttp.StatusRequestEntityTooLarge, httpException.StatusCode())
    }
}

func TestRequest_BindJsonMaxIntBodyLimitStillBinds(t *testing.T) {
    var bindErr error
    var target map[string]any

    router := NewRouter()
    router.Handle(
        "/bind",
        func(runtimeInstance containercontract.Runtime, writer nethttp.ResponseWriter, request httpcontract.Request) (httpcontract.Response, error) {
            concreteRequest := request.(*Request)

            bindErr = concreteRequest.BindJson(&target)

            return TextResponse(nethttp.StatusOK, "ok"), nil
        },
        RouteOptions{Methods: []string{nethttp.MethodPost}},
    )

    serviceContainer := newHttpTestContainerWithSessionStorageAndEnvironmentValues(
        session.NewInMemoryStorage(session.InMemoryStorageConfig{}),
        map[string]string{
            config.HttpMaxRequestBodyBytesKey: "9223372036854775807",
        },
    )
    handler := NewKernel(router, KernelConfig{}).ServeHttp(serviceContainer)

    request := newJsonPostRequest("/bind", strings.NewReader(`{"name":"melody"}`))
    recorder := httptest.NewRecorder()

    handler.ServeHTTP(recorder, request)

    if nil != bindErr {
        t.Fatalf("expected BindJson to succeed under a max-int body limit, got %v", bindErr)
    }

    if "melody" != target["name"] {
        t.Fatalf("expected the body to be bound, got %v", target)
    }
}

func TestRequest_BindJsonTwice_TheSecondReadBindsTheRestoredBody(t *testing.T) {
    var firstErr, secondErr, getBodyErr error
    var first, second map[string]any
    var replayed []byte

    router := NewRouter()
    router.Handle(
        "/bind",
        func(runtimeInstance containercontract.Runtime, writer nethttp.ResponseWriter, request httpcontract.Request) (httpcontract.Response, error) {
            concreteRequest := request.(*Request)

            firstErr = concreteRequest.BindJson(&first)
            secondErr = concreteRequest.BindJson(&second)

            if nil != concreteRequest.HttpRequest().GetBody {
                var replayBody io.ReadCloser
                replayBody, getBodyErr = concreteRequest.HttpRequest().GetBody()
                if nil == getBodyErr {
                    replayed, getBodyErr = io.ReadAll(replayBody)
                }
            }

            return TextResponse(nethttp.StatusOK, "ok"), nil
        },
        RouteOptions{Methods: []string{nethttp.MethodPost}},
    )

    handler := NewKernel(router, KernelConfig{}).ServeHttp(newHttpTestContainerWithSessionStorageAndEnvironmentValues(session.NewInMemoryStorage(session.InMemoryStorageConfig{}), nil))
    handler.ServeHTTP(httptest.NewRecorder(), newJsonPostRequest("/bind", strings.NewReader(`{"name":"melody"}`)))

    if nil != firstErr || nil != secondErr || "melody" != first["name"] || "melody" != second["name"] {
        t.Fatalf("expected both binds to read the body, got %v and %v with %v and %v", firstErr, secondErr, first, second)
    }

    if nil != getBodyErr || `{"name":"melody"}` != string(replayed) {
        t.Fatalf("expected GetBody to replay the body, got %q and %v", string(replayed), getBodyErr)
    }
}

func TestRequest_BindJsonInvalidJsonCarriesTheDecoderCause(t *testing.T) {
    var bindErr error

    router := NewRouter()
    router.Handle(
        "/bind",
        func(runtimeInstance containercontract.Runtime, writer nethttp.ResponseWriter, request httpcontract.Request) (httpcontract.Response, error) {
            concreteRequest := request.(*Request)

            var target map[string]any
            bindErr = concreteRequest.BindJson(&target)

            return TextResponse(nethttp.StatusOK, "ok"), nil
        },
        RouteOptions{Methods: []string{nethttp.MethodPost}},
    )

    serviceContainer := newHttpTestContainer()
    handler := NewKernel(router, KernelConfig{}).ServeHttp(serviceContainer)

    request := newJsonPostRequest("/bind", strings.NewReader("{not json"))
    recorder := httptest.NewRecorder()

    handler.ServeHTTP(recorder, request)

    if nil == bindErr {
        t.Fatalf("expected BindJson to refuse malformed json")
    }

    httpException, ok := bindErr.(*exception.HttpException)
    if false == ok {
        t.Fatalf("expected an *exception.HttpException, got %T", bindErr)
    }

    if nil == httpException.CauseErr() {
        t.Fatalf("expected the json decoder's error as the exception cause")
    }
}

type bindAndValidateSubject struct {
    Email string `json:"email" validate:"notBlank,email"`
    Name  string `json:"name" validate:"notBlank,min=3"`
}

func bindAndValidateOutcome(body string) (error, int, string) {
    var bindErr error

    router := NewRouter()

    router.Handle(
        "/articles",
        func(runtimeInstance containercontract.Runtime, writer nethttp.ResponseWriter, request httpcontract.Request) (httpcontract.Response, error) {
            subject := bindAndValidateSubject{}

            bindErr = request.(*Request).BindJsonAndValidate(&subject)
            if nil != bindErr {
                return nil, bindErr
            }

            return TextResponse(nethttp.StatusOK, "ok"), nil
        },
        RouteOptions{Methods: []string{nethttp.MethodPost}},
    )

    handler := NewKernel(router, KernelConfig{}).ServeHttp(newHttpTestContainerWithValidator())

    recorder := httptest.NewRecorder()
    handler.ServeHTTP(
        recorder,
        newJsonPostRequest("/articles", strings.NewReader(body)),
    )

    return bindErr, recorder.Code, recorder.Body.String()
}

func TestRequest_BindJsonAndValidateBindsAValidBody(t *testing.T) {
    var bound bindAndValidateSubject

    router := NewRouter()

    router.Handle(
        "/articles",
        func(runtimeInstance containercontract.Runtime, writer nethttp.ResponseWriter, request httpcontract.Request) (httpcontract.Response, error) {
            if bindErr := request.(*Request).BindJsonAndValidate(&bound); nil != bindErr {
                return nil, bindErr
            }

            return TextResponse(nethttp.StatusOK, "ok"), nil
        },
        RouteOptions{Methods: []string{nethttp.MethodPost}},
    )

    handler := NewKernel(router, KernelConfig{}).ServeHttp(newHttpTestContainerWithValidator())

    recorder := httptest.NewRecorder()
    handler.ServeHTTP(
        recorder,
        newJsonPostRequest("/articles", strings.NewReader(`{"email":"writer@example.com","name":"melody"}`)),
    )

    if nethttp.StatusOK != recorder.Code {
        t.Fatalf("expected a valid body to bind, got: %d — %s", recorder.Code, recorder.Body.String())
    }

    if "writer@example.com" != bound.Email || "melody" != bound.Name {
        t.Fatalf("expected the body to reach the target, got: %+v", bound)
    }
}

func TestRequest_BindJsonAndValidateCarriesTheValidationErrorsContextKey(t *testing.T) {
    bindErr, _, _ := bindAndValidateOutcome(`{"email":"not-an-email","name":"x"}`)

    if nil == bindErr {
        t.Fatalf("expected an invalid body to be refused")
    }

    httpException, isHttpException := bindErr.(*exception.HttpException)
    if false == isHttpException {
        t.Fatalf("expected an http exception, got: %T", bindErr)
    }

    if nethttp.StatusBadRequest != httpException.StatusCode() {
        t.Fatalf("expected 400, got: %d", httpException.StatusCode())
    }

    rawErrors, present := httpException.Context()["validationErrors"]
    if false == present {
        t.Fatalf("expected the violations under the validationErrors context key, got: %v", httpException.Context())
    }

    if _, oldKeyPresent := httpException.Context()["errors"]; true == oldKeyPresent {
        t.Fatalf("expected the retired errors context key to stay absent, got: %v", httpException.Context())
    }

    violations, isValidationErrors := rawErrors.(validation.ValidationErrors)
    if false == isValidationErrors {
        t.Fatalf("expected the violations to keep their type, got: %T", rawErrors)
    }

    if false == violations.HasErrors() {
        t.Fatalf("expected the reported violations not to be empty")
    }
}

func TestRequest_BindJsonAndValidateBoundsTheViolationsOfABodyOfManyFailingElements(t *testing.T) {
    type element struct {
        Name string `json:"name" validate:"notBlank"`
    }
    type subject struct {
        Items []element `json:"items"`
    }

    var bindErr error

    router := NewRouter()

    router.Handle(
        "/articles",
        func(runtimeInstance containercontract.Runtime, writer nethttp.ResponseWriter, request httpcontract.Request) (httpcontract.Response, error) {
            bindErr = request.(*Request).BindJsonAndValidate(&subject{})
            if nil != bindErr {
                return nil, bindErr
            }

            return TextResponse(nethttp.StatusOK, "ok"), nil
        },
        RouteOptions{Methods: []string{nethttp.MethodPost}},
    )

    handler := NewKernel(router, KernelConfig{}).ServeHttp(newHttpTestContainerWithValidator())

    recorder := httptest.NewRecorder()
    handler.ServeHTTP(
        recorder,
        newJsonPostRequest("/articles", strings.NewReader(`{"items":[{}`+strings.Repeat(`,{}`, 5000)+`]}`)),
    )

    if nethttp.StatusBadRequest != recorder.Code {
        t.Fatalf("expected 400, got: %d", recorder.Code)
    }

    httpException, isHttpException := bindErr.(*exception.HttpException)
    if false == isHttpException {
        t.Fatalf("expected an http exception, got: %T", bindErr)
    }

    violations, isValidationErrors := httpException.Context()["validationErrors"].(validation.ValidationErrors)
    if false == isValidationErrors {
        t.Fatalf("expected the violations under the validationErrors context key, got: %v", httpException.Context())
    }

    if 1001 != len(violations) || "errorLimitExceeded" != violations[1000].Code() {
        t.Fatalf("expected 1001 entries closed by the limit entry, got %d", len(violations))
    }
}

func TestRequest_BindJsonAndValidateReturnsTheBindingFailureBeforeValidating(t *testing.T) {
    bindErr, statusCode, _ := bindAndValidateOutcome(`{"email":`)

    if nil == bindErr {
        t.Fatalf("expected an unparseable body to be refused")
    }

    if nethttp.StatusBadRequest != statusCode {
        t.Fatalf("expected 400, got: %d", statusCode)
    }

    httpException, isHttpException := bindErr.(*exception.HttpException)
    if false == isHttpException {
        t.Fatalf("expected an http exception, got: %T", bindErr)
    }

    if false == strings.HasPrefix(httpException.Error(), "invalid json") {
        t.Fatalf("expected the binding failure rather than a validation one, got: %q", httpException.Error())
    }

    if true == strings.Contains(httpException.Error(), "validation failed") {
        t.Fatalf("expected the validator not to have been consulted, got: %q", httpException.Error())
    }

    if _, present := httpException.Context()["errors"]; true == present {
        t.Fatalf("expected no validation violations on a body that never parsed")
    }
}

func serveBindJsonAndValidateIntoAPointer(t *testing.T, body string) (error, int) {
    t.Helper()

    var bindErr error

    router := NewRouter()
    router.Handle(
        "/articles",
        func(runtimeInstance containercontract.Runtime, writer nethttp.ResponseWriter, request httpcontract.Request) (httpcontract.Response, error) {
            var subject *bindAndValidateSubject

            bindErr = request.(*Request).BindJsonAndValidate(&subject)
            if nil != bindErr {
                return nil, bindErr
            }

            return TextResponse(nethttp.StatusOK, "ok"), nil
        },
        RouteOptions{Methods: []string{nethttp.MethodPost}},
    )

    recorder := httptest.NewRecorder()
    NewKernel(router, KernelConfig{}).ServeHttp(newHttpTestContainerWithValidator()).ServeHTTP(
        recorder,
        newJsonPostRequest("/articles", strings.NewReader(body)),
    )

    return bindErr, recorder.Code
}

func TestRequest_BindJsonAndValidateRefusesANullBodyAsTheTypedHandlerDoes(t *testing.T) {
    bindErr, statusCode := serveBindJsonAndValidateIntoAPointer(t, `null`)

    httpException := exception.AsHttpException(bindErr)
    if nil == httpException || "empty request body" != httpException.Message() || nethttp.StatusBadRequest != statusCode {
        t.Fatalf("expected the null body refused with 400, got %v and %d", bindErr, statusCode)
    }
}

func TestRequest_BindJsonRefusesANullBodyOnEveryTargetKind(t *testing.T) {
    targets := map[string]func() any{
        "struct":  func() any { return &nullBodyProbe{} },
        "pointer": func() any { var target *nullBodyProbe; return &target },
        "slice":   func() any { var target []nullBodyProbe; return &target },
        "map":     func() any { var target map[string]any; return &target },
        "any":     func() any { var target any; return &target },
    }

    for kind, target := range targets {
        for _, body := range []string{`null`, " \r\n\tnull \n"} {
            request := NewRequest(newJsonPostRequest("/x", strings.NewReader(body)), newJsonHandlerRuntime(), RequestConfig{})

            httpException := exception.AsHttpException(request.BindJson(target()))
            if nil == httpException || nethttp.StatusBadRequest != httpException.StatusCode() || "empty request body" != httpException.Message() {
                t.Fatalf("%s %q: expected the null body refused with 400 empty request body, got %v", kind, body, httpException)
            }
        }

        request := NewRequest(newJsonPostRequest("/x", strings.NewReader(`{"name":"null"}`)), newJsonHandlerRuntime(), RequestConfig{})
        if "slice" != kind {
            if bindErr := request.BindJson(target()); nil != bindErr {
                t.Fatalf("%s: expected an object naming null bound, got %v", kind, bindErr)
            }
        }
    }
}

func TestRequest_BindJsonAndValidateValidatesAnEmptyObjectBoundThroughAPointer(t *testing.T) {
    bindErr, statusCode := serveBindJsonAndValidateIntoAPointer(t, `{}`)

    httpException := exception.AsHttpException(bindErr)
    if nil == httpException || "validation failed" != httpException.Message() {
        t.Fatalf("expected the empty object refused by validation, got %v and %d", bindErr, statusCode)
    }
}

func TestRequest_BindJsonReturnsOnACyclicChainFromTheBody(t *testing.T) {
    var bindErr error

    router := NewRouter()
    router.Handle(
        "/bind",
        func(runtimeInstance containercontract.Runtime, writer nethttp.ResponseWriter, request httpcontract.Request) (httpcontract.Response, error) {
            var target map[string]any
            bindErr = request.(*Request).BindJson(&target)

            return TextResponse(nethttp.StatusOK, "served"), nil
        },
        RouteOptions{Methods: []string{nethttp.MethodPost}},
    )

    handler := NewKernel(router, KernelConfig{}).ServeHttp(newHttpTestContainer())

    netRequest := newJsonPostRequest("/bind", &cyclicBodyReader{})

    assertReturnsOnACyclicChain(t, func() {
        handler.ServeHTTP(httptest.NewRecorder(), netRequest)
    })

    if nil == bindErr {
        t.Fatal("expected the refusal of a body that cannot be read")
    }
}

func TestRequest_BindJsonOverANilRuntimeIsRefusedNamingTheRuntime(t *testing.T) {
    for name, bind := range map[string]func(request *Request, target any) error{
        "BindJson":            func(request *Request, target any) error { return request.BindJson(target) },
        "BindJsonAndValidate": func(request *Request, target any) error { return request.BindJsonAndValidate(target) },
    } {
        t.Run(name, func(t *testing.T) {
            httpRequest := newJsonPostRequest("/bind", strings.NewReader(`{"name":"value"}`))
            request := NewRequest(httpRequest, nil, RequestConfig{})

            defer func() {
                recoveredErr, isError := recover().(error)
                if false == isError {
                    t.Fatalf("expected a panic carrying an error")
                }

                if false == strings.Contains(recoveredErr.Error(), "runtime may not be nil") {
                    t.Fatalf("expected the nil runtime refusal, got %v", recoveredErr)
                }
            }()

            var target map[string]any
            _ = bind(request, &target)
        })
    }
}

func TestRequest_ValidateBoundBodyOverANilRuntimeIsRefusedNamingTheRuntime(t *testing.T) {
    defer func() {
        recoveredErr, isError := recover().(error)
        if false == isError {
            t.Fatalf("expected a panic carrying an error")
        }

        if false == strings.Contains(recoveredErr.Error(), "runtime may not be nil") {
            t.Fatalf("expected the nil runtime refusal, got %v", recoveredErr)
        }
    }()

    target := map[string]any{"name": "value"}
    _ = validateBoundBody(nil, &target)
}

type runtimeRecordingConstraint struct {
    seen containercontract.Runtime
}

func (instance *runtimeRecordingConstraint) Validate(validationContext validationcontract.ValidationContext, value any) validationcontract.ValidationError {
    instance.seen = validationContext.Runtime

    return nil
}

func TestValidateBoundBody_HandsTheRequestsRuntimeToTheConstraints(t *testing.T) {
    recording := &runtimeRecordingConstraint{}
    serviceContainer := newHttpTestContainer()
    serviceContainer.MustRegister(
        validation.ServiceValidator,
        func(resolver containercontract.Resolver) (*validation.Validator, error) {
            validatorInstance := validation.NewValidator(validation.ValidatorConfig{})
            validatorInstance.RegisterConstraint("recording", recording)

            return validatorInstance, nil
        },
        containercontract.RegisterOptions{},
    )

    runtimeInstance := runtime.NewRequest(context.Background(), serviceContainer.NewScope())

    target := &struct {
        Name string `json:"name" validate:"recording"`
    }{Name: "a"}

    if validateErr := validateBoundBody(runtimeInstance, target); nil != validateErr {
        t.Fatalf("unexpected validation error: %v", validateErr)
    }

    if runtimeInstance != recording.seen {
        t.Fatalf("expected the request's runtime handed to the constraint, got %v", recording.seen)
    }
}

func TestBoundBodyValidationAnswer_AValidatorErrorThatIsNoValidationIsAServerFailure(t *testing.T) {
    validatorErr := errors.New("the runtime is nil or carries no context")

    answer := boundBodyValidationAnswer(validatorErr)
    if nil == answer || false == errors.Is(answer, validatorErr) {
        t.Fatalf("expected the validator's error carried as the cause, got %v", answer)
    }

    var httpException *exception.HttpException
    if true == errors.As(answer, &httpException) {
        t.Fatalf("expected a server failure, not the client's %d", httpException.StatusCode())
    }

    if nil != boundBodyValidationAnswer(nil) {
        t.Fatalf("expected no error for a valid body")
    }

    var validationException *exception.HttpException
    if false == errors.As(boundBodyValidationAnswer(validation.ValidationErrors{validation.NewValidationError("name", "is required", "required", nil)}), &validationException) || nethttp.StatusBadRequest != validationException.StatusCode() {
        t.Fatalf("expected validation errors answered as the client's 400")
    }
}

type readRecordingBody struct {
    reader io.Reader
    read   bool
}

func (instance *readRecordingBody) Read(buffer []byte) (int, error) {
    instance.read = true

    return instance.reader.Read(buffer)
}

func serveBindJson(t *testing.T, protection RouteProtectionConfig, contentType string, isContentTypeSet bool) (error, bool) {
    t.Helper()

    var bindErr error

    router := NewRouter()
    router.Handle(
        "/bind",
        func(runtimeInstance containercontract.Runtime, writer nethttp.ResponseWriter, request httpcontract.Request) (httpcontract.Response, error) {
            var target map[string]any
            bindErr = request.(*Request).BindJson(&target)

            return TextResponse(nethttp.StatusOK, "ok"), nil
        },
        RouteOptions{Methods: []string{nethttp.MethodPost}, Protection: protection},
    )

    handler := NewKernel(router, KernelConfig{}).ServeHttp(newHttpTestContainer())

    body := &readRecordingBody{reader: strings.NewReader(`{"name":"melody"}`)}
    httpRequest := httptest.NewRequest(nethttp.MethodPost, "/bind", body)
    if true == isContentTypeSet {
        httpRequest.Header.Set("Content-Type", contentType)
    }

    handler.ServeHTTP(httptest.NewRecorder(), httpRequest)

    return bindErr, body.read
}

func TestRequest_BindJsonRefusesABodyThatIsNotJsonWith415BeforeReadingIt(t *testing.T) {
    for name, contentType := range map[string]string{
        "text/plain":             "text/plain",
        "urlencoded form":        "application/x-www-form-urlencoded",
        "multipart":              "multipart/form-data; boundary=x",
        "malformed":              "application/json; charset",
        "empty":                  "",
        "bare +json subtype":     "application/+json",
        "json outside app tree":  "text/json",
        "json prefix only":       "application/jsonx",
        "another application":    "application/xml",
        "+json outside app tree": "text/vnd.x+json",
    } {
        t.Run(name, func(t *testing.T) {
            bindErr, bodyRead := serveBindJson(t, RouteProtectionConfig{}, contentType, true)

            httpException := exception.AsHttpException(bindErr)
            if nil == httpException || nethttp.StatusUnsupportedMediaType != httpException.StatusCode() || "unsupported media type" != httpException.Message() {
                t.Fatalf("expected the 415 refusal, got %v", bindErr)
            }

            if false == exception.ChainIs(bindErr, ErrUnsupportedMediaType) {
                t.Fatalf("expected ErrUnsupportedMediaType in the cause chain, got %v", bindErr)
            }

            if contentType != httpException.Context()["contentType"] {
                t.Fatalf("expected the stated Content-Type %q in the context, got %v", contentType, httpException.Context())
            }

            if true == bodyRead {
                t.Fatalf("expected the refused body to stay unread")
            }
        })
    }
}

func TestRequest_BindJsonRefusesABodyWithoutAContentTypeWith415(t *testing.T) {
    bindErr, bodyRead := serveBindJson(t, RouteProtectionConfig{}, "", false)

    httpException := exception.AsHttpException(bindErr)
    if nil == httpException || nethttp.StatusUnsupportedMediaType != httpException.StatusCode() {
        t.Fatalf("expected the 415 refusal of a body without a Content-Type, got %v", bindErr)
    }

    if true == bodyRead {
        t.Fatalf("expected the refused body to stay unread")
    }
}

func TestRequest_BindJsonReadsEveryJsonMediaType(t *testing.T) {
    for _, contentType := range []string{
        "application/json",
        "application/json; charset=utf-8",
        "APPLICATION/JSON",
        "Application/Json ; Charset=UTF-8",
        "application/problem+json",
        "application/vnd.api+json",
        "application/merge-patch+JSON",
    } {
        t.Run(contentType, func(t *testing.T) {
            bindErr, bodyRead := serveBindJson(t, RouteProtectionConfig{}, contentType, true)
            if nil != bindErr {
                t.Fatalf("expected %q to bind, got %v", contentType, bindErr)
            }

            if false == bodyRead {
                t.Fatalf("expected the body to be read")
            }
        })
    }
}

func TestRequest_BindJsonReadsAnyBodyOnARouteThatTurnsTheMediaTypeCheckOff(t *testing.T) {
    for _, contentType := range []string{"text/plain", ""} {
        bindErr, bodyRead := serveBindJson(t, RouteProtectionConfig{JsonMediaTypeUnchecked: true}, contentType, "" != contentType)
        if nil != bindErr {
            t.Fatalf("expected the route's door to bind %q, got %v", contentType, bindErr)
        }

        if false == bodyRead {
            t.Fatalf("expected the body to be read")
        }
    }
}

func TestRequest_BindJsonRefusesASecondContentTypeLine(t *testing.T) {
    router := NewRouter()
    var bindErr error
    router.Handle(
        "/bind",
        func(runtimeInstance containercontract.Runtime, writer nethttp.ResponseWriter, request httpcontract.Request) (httpcontract.Response, error) {
            var target map[string]any
            bindErr = request.(*Request).BindJson(&target)

            return TextResponse(nethttp.StatusOK, "ok"), nil
        },
        RouteOptions{Methods: []string{nethttp.MethodPost}},
    )

    handler := NewKernel(router, KernelConfig{}).ServeHttp(newHttpTestContainer())

    httpRequest := httptest.NewRequest(nethttp.MethodPost, "/bind", strings.NewReader(`{"name":"melody"}`))
    httpRequest.Header.Add("Content-Type", "application/json")
    httpRequest.Header.Add("Content-Type", "text/plain")

    handler.ServeHTTP(httptest.NewRecorder(), httpRequest)

    httpException := exception.AsHttpException(bindErr)
    if nil == httpException || nethttp.StatusUnsupportedMediaType != httpException.StatusCode() || "application/json, text/plain" != httpException.Context()["contentType"] {
        t.Fatalf("expected the 415 naming both lines, got %v", bindErr)
    }
}

func TestRequest_BindJsonBoundsTheStatedContentTypeInItsRefusal(t *testing.T) {
    contentType := "text/plain; x=" + strings.Repeat("a", 100000)

    bindErr, _ := serveBindJson(t, RouteProtectionConfig{}, contentType, true)

    httpException := exception.AsHttpException(bindErr)
    if nil == httpException {
        t.Fatalf("expected the 415 refusal, got %v", bindErr)
    }

    stated, isString := httpException.Context()["contentType"].(string)
    if false == isString || internal.BoundDiagnosticText(contentType) != stated || len(contentType) <= len(stated) {
        t.Fatalf("expected the bounded Content-Type in the context, got %d bytes", len(stated))
    }
}

func TestRequest_ABodyReadPastTheCapIsNeverHandedOnCut(t *testing.T) {
    for name, newHttpRequest := range map[string]func() *nethttp.Request{
        "json": func() *nethttp.Request {
            return newJsonPostRequest("/bind", strings.NewReader(`{"a":"`+strings.Repeat("a", 64)+`"}`))
        },
        "form": func() *nethttp.Request {
            httpRequest := httptest.NewRequest(nethttp.MethodPost, "/form", strings.NewReader("a="+strings.Repeat("a", 64)))
            httpRequest.Header.Set("Content-Type", "application/x-www-form-urlencoded")

            return httpRequest
        },
    } {
        httpRequest := newHttpRequest()
        request := NewRequest(httpRequest, nil, RequestConfig{MaxBodyBytes: bound.Of(16)})

        var readErr error
        if "json" == name {
            var target map[string]any
            readErr = request.BindJson(&target)
        } else {
            _, readErr = request.Input("a")
        }

        if false == errors.Is(readErr, ErrRequestBodyTooLarge) {
            t.Fatalf("%s: expected the read refused as too large, got %v", name, readErr)
        }

        if laterBytes, laterErr := io.ReadAll(httpRequest.Body); false == errors.Is(laterErr, ErrRequestBodyTooLarge) || 0 != len(laterBytes) {
            t.Fatalf("%s: expected a later read refused, got %d bytes and %v", name, len(laterBytes), laterErr)
        }

        if _, getBodyErr := httpRequest.GetBody(); false == errors.Is(getBodyErr, ErrRequestBodyTooLarge) {
            t.Fatalf("%s: expected GetBody refused, got %v", name, getBodyErr)
        }
    }
}

func TestRequest_ASecondFrameworkReaderOfABodyPastTheCapAnswers413(t *testing.T) {
    httpRequest := newJsonPostRequest("/bind", strings.NewReader(`{"a":"`+strings.Repeat("a", 64)+`"}`))
    request := NewRequest(httpRequest, nil, RequestConfig{MaxBodyBytes: bound.Of(16)})

    var target map[string]any
    _ = request.BindJson(&target)

    secondErr := request.BindJson(&target)

    var refusal *exception.HttpException
    if false == errors.Is(secondErr, ErrRequestBodyTooLarge) || false == errors.As(secondErr, &refusal) || nethttp.StatusRequestEntityTooLarge != refusal.StatusCode() {
        t.Fatalf("expected the second read refused 413, got %v", secondErr)
    }
}

type jsonTypeProbe struct {
    Price   int8 `json:"price"`
    Address struct {
        Zip string `json:"zip"`
    } `json:"address"`
    Tags []bool    `json:"tags"`
    At   time.Time `json:"at"`
}

func TestInvalidJsonError_NamesTheFieldOfAnotherJsonType(t *testing.T) {
    for body, expected := range map[string]string{
        `{"price":"ten"}`:       "price this field must be a whole number in range",
        `{"price":300}`:         "price this field must be a whole number in range",
        `{"price":1.5}`:         "price this field must be a whole number in range",
        `{"address":{"zip":7}}`: "address.zip this field must be a string",
        `{"address":[]}`:        "address this field must be an object",
        `{"tags":{}}`:           "tags this field must be a list",
        `{"at":"yesterday"}`:    "",
        `{"price":`:             "",
        `[]`:                    "",
    } {
        decodeErr := json.Unmarshal([]byte(body), &jsonTypeProbe{})
        if nil == decodeErr {
            t.Fatalf("%s: expected the decoder to refuse it", body)
        }

        httpException, isHttpException := invalidJsonError(decodeErr).(*exception.HttpException)
        if false == isHttpException || nethttp.StatusBadRequest != httpException.StatusCode() || "invalid json" != httpException.Message() || false == errors.Is(httpException, decodeErr) {
            t.Fatalf("%s: expected the 400 with the decoder's error behind it, got %v", body, httpException)
        }

        named := ""
        if violations, hasViolations := httpException.Context()[exception.ContextKeyValidationErrors].(validation.ValidationErrors); true == hasViolations {
            named = violations[0].Field() + " " + violations[0].Message()
        }
        if expected != named {
            t.Fatalf("%s: expected %q, got %q", body, expected, named)
        }
    }
}
