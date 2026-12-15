package http

import (
    "context"
    "io"
    nethttp "net/http"
    "net/http/httptest"
    "strings"
    "testing"
    "time"

    "github.com/precision-soft/melody/v4/container"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/container/runtime"
    "github.com/precision-soft/melody/v4/exception"
    httpcontract "github.com/precision-soft/melody/v4/http/contract"
    "github.com/precision-soft/melody/v4/internal"
    "github.com/precision-soft/melody/v4/internal/testhelper"
    "github.com/precision-soft/melody/v4/logging"
    loggingcontract "github.com/precision-soft/melody/v4/logging/contract"
    "github.com/precision-soft/melody/v4/serializer"
    serializercontract "github.com/precision-soft/melody/v4/serializer/contract"
)

func TestNormalizeResultToResponse_TypedNilResponseBecomesNilInterface(t *testing.T) {
    var typedNil *Response

    response, err := NormalizeResultToResponse(nil, nil, typedNil)
    if nil != err {
        t.Fatalf("NormalizeResultToResponse returned an error: %v", err)
    }

    if nil != response {
        t.Fatalf("a typed-nil *Response must normalize to a nil httpcontract.Response interface so the kernel takes the no-content path; a non-nil interface wrapping a nil *Response panics on Headers()")
    }
}

func TestNormalizeResultToResponse_AByteSliceIsServedAsAnOctetStream(t *testing.T) {
    response, err := NormalizeResultToResponse(nil, nil, []byte{0x00, 0x01})
    if nil != err || ContentTypeOctetStream != response.Headers().Get("Content-Type") {
        t.Fatalf("expected application/octet-stream, got %v (%v)", response, err)
    }
}

func TestEmptyResponse_CarriesNoContentType(t *testing.T) {
    if contentType := EmptyResponse(nethttp.StatusNoContent).Headers().Get("Content-Type"); "" != contentType {
        t.Fatalf("expected no content type on an empty response, got %q", contentType)
    }
}

func TestNormalizeResultToResponse_JoinsRepeatedAcceptLines(t *testing.T) {
    serviceContainer := container.NewContainer(container.ContainerConfig{})

    registerErr := container.Register[*serializer.SerializerManager](
        serviceContainer,
        serializer.ServiceSerializerManager,
        func(resolver containercontract.Resolver) (*serializer.SerializerManager, error) {
            return serializer.NewSerializerManager(
                map[string]serializercontract.Serializer{
                    serializer.MimeApplicationJson: serializer.NewJsonSerializer(),
                    serializer.MimeTextPlain:       serializer.NewPlainTextSerializer(serializer.PlainTextSerializerConfig{}),
                },
                serializer.SerializerManagerConfig{},
            )
        },
        container.RegisterOptions{},
    )
    if nil != registerErr {
        t.Fatalf("unexpected register error: %v", registerErr)
    }

    runtimeInstance := runtime.NewRequest(context.Background(), serviceContainer.NewScope())

    httpRequest := httptest.NewRequest(nethttp.MethodGet, "/value", nil)
    httpRequest.Header.Add("Accept", "application/json;q=0")
    httpRequest.Header.Add("Accept", "text/plain")

    request := NewRequest(httpRequest, runtimeInstance, RequestConfig{RequestContext: NewRequestContext("test", time.Now())})

    response, err := NormalizeResultToResponse(runtimeInstance, request, map[string]any{"a": "b"})
    if nil != err {
        t.Fatalf("unexpected error: %v", err)
    }

    if nil == response {
        t.Fatalf("expected a response")
    }

    if nethttp.StatusOK != response.StatusCode() {
        t.Fatalf("expected the second accept line to be honoured with 200, got %d", response.StatusCode())
    }

    if false == strings.HasPrefix(response.Headers().Get("Content-Type"), serializer.MimeTextPlain) {
        t.Fatalf("expected the representation accepted on the second line, got %s", response.Headers().Get("Content-Type"))
    }
}

func TestWrapResultHandler_NormalizesAPlainStringResult(t *testing.T) {
    handler := WrapResultHandler(
        func(runtimeInstance containercontract.Runtime, writer nethttp.ResponseWriter, request httpcontract.Request) (any, error) {
            return "plain text", nil
        },
    )

    response, err := handler(newTestRuntime(), httptest.NewRecorder(), newResultHandlerRequest())
    if nil != err {
        t.Fatalf("unexpected error: %v", err)
    }

    if nethttp.StatusOK != response.StatusCode() {
        t.Fatalf("unexpected status: %d", response.StatusCode())
    }

    if "plain text" != readResponseBody(t, response) {
        t.Fatalf("unexpected body: %q", readResponseBody(t, response))
    }
}

func TestWrapResultHandler_ATextPlainClientReadsLines(t *testing.T) {
    serviceContainer := container.NewContainer(container.ContainerConfig{})
    container.MustRegister[*serializer.SerializerManager](
        serviceContainer,
        serializer.ServiceSerializerManager,
        func(resolver containercontract.Resolver) (*serializer.SerializerManager, error) {
            return serializer.NewSerializerManager(
                map[string]serializercontract.Serializer{
                    serializer.MimeApplicationJson: serializer.NewJsonSerializer(),
                    serializer.MimeTextPlain:       serializer.NewPlainTextSerializer(serializer.PlainTextSerializerConfig{}),
                },
                serializer.SerializerManagerConfig{},
            )
        },
        container.RegisterOptions{},
    )
    runtimeInstance := runtime.NewRequest(context.Background(), serviceContainer.NewScope())

    httpRequest := httptest.NewRequest(nethttp.MethodGet, "/order", nil)
    httpRequest.Header.Set("Accept", "text/plain")
    request := NewRequest(httpRequest, runtimeInstance, RequestConfig{RequestContext: NewRequestContext("test", time.Now())})

    handler := WrapResultHandler(
        func(runtimeInstance containercontract.Runtime, writer nethttp.ResponseWriter, request httpcontract.Request) (any, error) {
            return map[string]any{"orderId": 7, "lines": []any{map[string]any{"sku": "a-1", "quantity": 2}}}, nil
        },
    )

    response, err := handler(runtimeInstance, httptest.NewRecorder(), request)
    if nil != err {
        t.Fatalf("unexpected error: %v", err)
    }

    body := readResponseBody(t, response)
    if "lines:\n  -\n    quantity: 2\n    sku: a-1\norderId: 7\n" != body {
        t.Fatalf("expected the value written as lines under its own keys, got %q", body)
    }
}

func TestWrapResultHandler_ReturnsTheHandlerErrorWithoutAResponse(t *testing.T) {
    failure := exception.NewHttpException(nethttp.StatusTeapot, "short and stout")

    handler := WrapResultHandler(
        func(runtimeInstance containercontract.Runtime, writer nethttp.ResponseWriter, request httpcontract.Request) (any, error) {
            return "never rendered", failure
        },
    )

    response, err := handler(newTestRuntime(), httptest.NewRecorder(), newResultHandlerRequest())

    if failure != err {
        t.Fatalf("expected the handler's own error, got: %v", err)
    }

    if nil != response {
        t.Fatalf("expected no response beside the error, got: %v", response)
    }
}

func TestWrapResultHandler_ANilResultProducesNoResponse(t *testing.T) {
    handler := WrapResultHandler(
        func(runtimeInstance containercontract.Runtime, writer nethttp.ResponseWriter, request httpcontract.Request) (any, error) {
            return nil, nil
        },
    )

    response, err := handler(newTestRuntime(), httptest.NewRecorder(), newResultHandlerRequest())
    if nil != err {
        t.Fatalf("unexpected error: %v", err)
    }

    if nil != response {
        t.Fatalf("expected no response for a handler that returned nothing, got: %v", response)
    }
}

func TestWrapResultHandler_PassesAResponseThrough(t *testing.T) {
    built := NewResponse(nethttp.StatusCreated, []byte("created"))

    handler := WrapResultHandler(
        func(runtimeInstance containercontract.Runtime, writer nethttp.ResponseWriter, request httpcontract.Request) (any, error) {
            return built, nil
        },
    )

    response, err := handler(newTestRuntime(), httptest.NewRecorder(), newResultHandlerRequest())
    if nil != err {
        t.Fatalf("unexpected error: %v", err)
    }

    if built != response {
        t.Fatalf("expected the handler's own response to pass through untouched")
    }

    if nethttp.StatusCreated != response.StatusCode() {
        t.Fatalf("expected the status the handler chose to survive, got: %d", response.StatusCode())
    }
}

func newResultHandlerRequest() httpcontract.Request {
    return testhelper.NewHttpTestRequestFromHttpRequest(httptest.NewRequest(nethttp.MethodGet, "/articles", nil))
}

type contractOnlyResponse struct {
    statusCode int
    headers    nethttp.Header
    bodyReader io.Reader
}

func (instance *contractOnlyResponse) StatusCode() int {
    return instance.statusCode
}

func (instance *contractOnlyResponse) SetStatusCode(statusCode int) {
    instance.statusCode = statusCode
}

func (instance *contractOnlyResponse) Headers() nethttp.Header {
    return instance.headers
}

func (instance *contractOnlyResponse) SetHeaders(headers nethttp.Header) {
    instance.headers = headers
}

func (instance *contractOnlyResponse) BodyReader() io.Reader {
    return instance.bodyReader
}

func (instance *contractOnlyResponse) SetBodyReader(reader io.Reader) {
    instance.bodyReader = reader
}

var _ httpcontract.Response = (*contractOnlyResponse)(nil)

func TestNormalizeResultToResponse_ServesACallerResponseImplementation(t *testing.T) {
    custom := &contractOnlyResponse{
        statusCode: nethttp.StatusCreated,
        headers:    nethttp.Header{"X-Custom": []string{"yes"}},
        bodyReader: strings.NewReader("custom-body"),
    }

    normalized, err := NormalizeResultToResponse(nil, nil, custom)
    if nil != err {
        t.Fatalf("unexpected error: %v", err)
    }

    if httpcontract.Response(custom) != normalized {
        t.Fatalf("expected the caller's response implementation to be served by identity")
    }
}

func TestNormalizeResultToResponse_TypedNilContractResponseBecomesNilInterface(t *testing.T) {
    normalized, err := NormalizeResultToResponse(nil, nil, (*contractOnlyResponse)(nil))
    if nil != err {
        t.Fatalf("unexpected error: %v", err)
    }

    if nil != normalized {
        t.Fatalf("expected a typed nil contract response to normalize to the nil interface")
    }
}

func TestNormalizeResultToResponse_AFailedResolutionIsRecordedBeforeTheFallback(t *testing.T) {
    serviceContainer := container.NewContainer(container.ContainerConfig{})

    registerErr := container.Register[*serializer.SerializerManager](
        serviceContainer,
        serializer.ServiceSerializerManager,
        func(resolver containercontract.Resolver) (*serializer.SerializerManager, error) {
            return serializer.NewSerializerManager(
                map[string]serializercontract.Serializer{},
                serializer.SerializerManagerConfig{},
            )
        },
        container.RegisterOptions{},
    )
    if nil != registerErr {
        t.Fatalf("unexpected register error: %v", registerErr)
    }

    scope := serviceContainer.NewScope()
    capture := &exceptionListenerCaptureLogger{}
    scope.MustOverrideProtectedInstance(logging.ServiceLogger, capture, container.OverrideOptions{})

    runtimeInstance := runtime.NewRequest(context.Background(), scope)

    httpRequest := httptest.NewRequest(nethttp.MethodGet, "/value", nil)
    httpRequest.Header.Set("Accept", "application/"+strings.Repeat("a", 4*internal.DiagnosticTextMaxLength))

    request := NewRequest(httpRequest, runtimeInstance, RequestConfig{RequestContext: NewRequestContext("test", time.Now())})

    response, err := NormalizeResultToResponse(runtimeInstance, request, map[string]any{"a": "b"})
    if nil != err {
        t.Fatalf("unexpected error: %v", err)
    }

    if nil == response || nethttp.StatusOK != response.StatusCode() {
        t.Fatalf("expected the fallback representation to be served")
    }

    if 1 != capture.warningCalls {
        t.Fatalf("expected the refused resolution to be recorded at warning, got %d", capture.warningCalls)
    }

    if acceptHeader, _ := capture.lastWarningContext["acceptHeader"].(string); false == strings.Contains(acceptHeader, "...(truncated ") || internal.DiagnosticTextMaxLength+64 < len(acceptHeader) {
        t.Fatalf("expected the journaled Accept bounded, got %d bytes", len(acceptHeader))
    }
}

func TestNormalizeResultToResponse_AnUnresolvedSerializerFallsBackAndIsJournaled(t *testing.T) {
    serviceContainer := container.NewContainer(container.ContainerConfig{})
    logger := &errorContextRecordingLogger{}
    if registerErr := serviceContainer.Register(logging.ServiceLogger, func(resolver containercontract.Resolver) (loggingcontract.Logger, error) {
        return logger, nil
    }, container.RegisterOptions{}); nil != registerErr {
        t.Fatalf("unexpected register error: %v", registerErr)
    }

    runtimeInstance := runtime.NewRequest(context.Background(), serviceContainer.NewScope())
    request := NewRequest(httptest.NewRequest(nethttp.MethodGet, "/value", nil), runtimeInstance, RequestConfig{RequestContext: NewRequestContext("test", time.Now())})

    response, err := NormalizeResultToResponse(runtimeInstance, request, map[string]any{"a": "b"})
    if nil != err || nil == response || nethttp.StatusOK != response.StatusCode() {
        t.Fatalf("expected the default representation, got %v %v", response, err)
    }

    logger.mutex.Lock()
    defer logger.mutex.Unlock()

    if 2 != len(logger.errorMessages) || "failed to resolve the serializer manager" != logger.errorMessages[0] || "failed to resolve the serializer" != logger.errorMessages[1] {
        t.Fatalf("expected both resolution failures journaled, got %v", logger.errorMessages)
    }
}

func TestNormalizeResultToResponse_AResolvedSerializerJournalsNothing(t *testing.T) {
    serviceContainer := container.NewContainer(container.ContainerConfig{})
    logger := &errorContextRecordingLogger{}
    serviceContainer.MustRegister(logging.ServiceLogger, func(resolver containercontract.Resolver) (loggingcontract.Logger, error) {
        return logger, nil
    }, container.RegisterOptions{})
    serviceContainer.MustRegister(serializer.ServiceSerializer, func(resolver containercontract.Resolver) (serializercontract.Serializer, error) {
        return serializer.NewJsonSerializer(), nil
    }, container.RegisterOptions{})
    serviceContainer.MustRegister(serializer.ServiceSerializerManager, func(resolver containercontract.Resolver) (*serializer.SerializerManager, error) {
        return serializer.NewSerializerManager(map[string]serializercontract.Serializer{serializer.MimeApplicationJson: serializer.NewJsonSerializer()}, serializer.SerializerManagerConfig{})
    }, container.RegisterOptions{})

    runtimeInstance := runtime.NewRequest(context.Background(), serviceContainer.NewScope())
    request := NewRequest(httptest.NewRequest(nethttp.MethodGet, "/value", nil), runtimeInstance, RequestConfig{RequestContext: NewRequestContext("test", time.Now())})

    if response, err := NormalizeResultToResponse(runtimeInstance, request, map[string]any{"a": "b"}); nil != err || nil == response {
        t.Fatalf("expected a response, got %v %v", response, err)
    }

    logger.mutex.Lock()
    defer logger.mutex.Unlock()

    if 0 != len(logger.errorMessages) {
        t.Fatalf("expected nothing journaled, got %v", logger.errorMessages)
    }
}

func TestNormalizeResultToResponse_AnEmptyContainerWithoutALoggerFallsBack(t *testing.T) {
    runtimeInstance := runtime.NewRequest(context.Background(), container.NewContainer(container.ContainerConfig{}).NewScope())
    request := NewRequest(httptest.NewRequest(nethttp.MethodGet, "/value", nil), runtimeInstance, RequestConfig{RequestContext: NewRequestContext("test", time.Now())})

    if response, err := NormalizeResultToResponse(runtimeInstance, request, map[string]any{"a": "b"}); nil != err || nil == response || nethttp.StatusOK != response.StatusCode() {
        t.Fatalf("expected the default representation, got %v %v", response, err)
    }
}

func TestNormalizeResultToResponse_ANegotiatedValueVariesOnAccept(t *testing.T) {
    serviceContainer := container.NewContainer(container.ContainerConfig{})

    registerErr := container.Register[*serializer.SerializerManager](
        serviceContainer,
        serializer.ServiceSerializerManager,
        func(resolver containercontract.Resolver) (*serializer.SerializerManager, error) {
            return serializer.NewSerializerManager(
                map[string]serializercontract.Serializer{
                    serializer.MimeApplicationJson: serializer.NewJsonSerializer(),
                },
                serializer.SerializerManagerConfig{},
            )
        },
        container.RegisterOptions{},
    )
    if nil != registerErr {
        t.Fatalf("unexpected register error: %v", registerErr)
    }

    runtimeInstance := runtime.NewRequest(context.Background(), serviceContainer.NewScope())

    for name, accept := range map[string]string{"negotiated": "application/json", "not acceptable": "application/json;q=0", "matching nothing": "image/png"} {
        httpRequest := httptest.NewRequest(nethttp.MethodGet, "/value", nil)
        httpRequest.Header.Set("Accept", accept)
        request := NewRequest(httpRequest, runtimeInstance, RequestConfig{RequestContext: NewRequestContext("test", time.Now())})

        response, err := NormalizeResultToResponse(runtimeInstance, request, map[string]any{"a": "b"})
        if nil != err || nil == response {
            t.Fatalf("%s: unexpected answer %v %v", name, response, err)
        }

        if "Accept" != response.Headers().Get("Vary") {
            t.Fatalf("%s: expected Vary: Accept, got %q", name, response.Headers().Values("Vary"))
        }
    }

    plain, _ := NormalizeResultToResponse(runtimeInstance, nil, "text")
    if "" != plain.Headers().Get("Vary") {
        t.Fatalf("expected a string result, not negotiated, to carry no Vary, got %q", plain.Headers().Get("Vary"))
    }
}

func TestNormalizeResultToResponse_TheDefaultServedAfterAFailedNegotiationVariesOnAccept(t *testing.T) {
    serviceContainer := container.NewContainer(container.ContainerConfig{})

    registerErr := container.Register[*serializer.SerializerManager](
        serviceContainer,
        serializer.ServiceSerializerManager,
        func(resolver containercontract.Resolver) (*serializer.SerializerManager, error) {
            return serializer.NewSerializerManager(map[string]serializercontract.Serializer{}, serializer.SerializerManagerConfig{})
        },
        container.RegisterOptions{},
    )
    if nil != registerErr {
        t.Fatalf("unexpected register error: %v", registerErr)
    }

    runtimeInstance := runtime.NewRequest(context.Background(), serviceContainer.NewScope())
    request := NewRequest(httptest.NewRequest(nethttp.MethodGet, "/value", nil), runtimeInstance, RequestConfig{RequestContext: NewRequestContext("test", time.Now())})

    response, err := NormalizeResultToResponse(runtimeInstance, request, map[string]any{"a": "b"})
    if nil != err || nil == response || "Accept" != response.Headers().Get("Vary") {
        t.Fatalf("expected the default representation to carry Vary: Accept, got %v %v", response, err)
    }
}
