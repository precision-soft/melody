package http

import (
    "context"
    "crypto/tls"
    "errors"
    "io"
    nethttp "net/http"
    "net/http/httptest"
    "reflect"
    "regexp"
    "strings"
    "sync/atomic"
    "syscall"
    "testing"
    "time"

    "github.com/precision-soft/melody/v4/bound"
    "github.com/precision-soft/melody/v4/clock"

    "github.com/precision-soft/melody/v4/container"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/container/runtime"
    "github.com/precision-soft/melody/v4/exception"
    httpcontract "github.com/precision-soft/melody/v4/http/contract"
    "github.com/precision-soft/melody/v4/logging"
    loggingcontract "github.com/precision-soft/melody/v4/logging/contract"
    "github.com/precision-soft/melody/v4/session"
    "github.com/precision-soft/melody/v4/session/contract"
)

func TestIsRequestFromTrustedProxy_UnmapsIpv4MappedIpv6Peer(t *testing.T) {
    netRequest := httptest.NewRequest(nethttp.MethodGet, "http://example.com/", nil)
    netRequest.RemoteAddr = "[::ffff:172.18.0.2]:5555"

    if false == isRequestFromTrustedProxy(netRequest, []string{"172.18.0.0/16"}) {
        t.Fatalf("expected mapped peer to match the ipv4 cidr")
    }

    exactRequest := httptest.NewRequest(nethttp.MethodGet, "http://example.com/", nil)
    exactRequest.RemoteAddr = "10.0.0.5:5555"

    if false == isRequestFromTrustedProxy(exactRequest, []string{"::ffff:10.0.0.5"}) {
        t.Fatalf("expected unmapped peer to match the mapped trusted literal")
    }
}

func TestDetectSchemeWithForwardedHeadersPolicy_TrustsIpv4MappedIpv6Peer(t *testing.T) {
    netRequest := httptest.NewRequest(nethttp.MethodGet, "http://example.com/", nil)
    netRequest.RemoteAddr = "[::ffff:172.18.0.2]:5555"
    netRequest.Header.Set("X-Forwarded-Proto", "https")

    scheme := detectSchemeWithForwardedHeadersPolicy(
        netRequest,
        httpcontract.ForwardedHeadersPolicy{
            TrustForwardedHeaders: true,
            TrustedProxies:        []string{"172.18.0.0/16"},
        },
    )

    if "https" != scheme {
        t.Fatalf("expected https scheme for a mapped ipv4-in-ipv6 trusted proxy peer, got %q", scheme)
    }
}

func TestDetectSchemeWithForwardedHeadersPolicy_TrustsMappedFormCidr(t *testing.T) {
    netRequest := httptest.NewRequest(nethttp.MethodGet, "http://example.com/", nil)
    netRequest.RemoteAddr = "10.0.0.5:5555"
    netRequest.Header.Set("X-Forwarded-Proto", "https")

    scheme := detectSchemeWithForwardedHeadersPolicy(
        netRequest,
        httpcontract.ForwardedHeadersPolicy{
            TrustForwardedHeaders: true,
            TrustedProxies:        []string{"::ffff:10.0.0.0/104"},
        },
    )

    if "https" != scheme {
        t.Fatalf("expected https scheme when the trusted proxy list uses a mapped-form ipv4 cidr, got %q", scheme)
    }
}

func TestDetectSchemeWithForwardedHeadersPolicy_IgnoresForwardedProtoWhenUntrusted(t *testing.T) {
    netRequest := httptest.NewRequest(nethttp.MethodGet, "http://example.com/", nil)
    netRequest.RemoteAddr = "10.1.2.3:4567"
    netRequest.Header.Set("X-Forwarded-Proto", "https")

    scheme := detectSchemeWithForwardedHeadersPolicy(
        netRequest,
        httpcontract.ForwardedHeadersPolicy{
            TrustForwardedHeaders: false,
            TrustedProxies:        []string{"10.0.0.0/8"},
        },
    )

    if "http" != scheme {
        t.Fatalf("expected http scheme when forwarded headers are not trusted")
    }
}

func TestDetectSchemeWithForwardedHeadersPolicy_UsesForwardedProtoWhenTrustedProxy(t *testing.T) {
    netRequest := httptest.NewRequest(nethttp.MethodGet, "http://example.com/", nil)
    netRequest.RemoteAddr = "10.1.2.3:4567"
    netRequest.Header.Set("X-Forwarded-Proto", "https")

    scheme := detectSchemeWithForwardedHeadersPolicy(
        netRequest,
        httpcontract.ForwardedHeadersPolicy{
            TrustForwardedHeaders: true,
            TrustedProxies:        []string{"10.0.0.0/8"},
        },
    )

    if "https" != scheme {
        t.Fatalf("expected https scheme when forwarded headers are trusted and proxy matches")
    }
}

func TestDetectSchemeWithForwardedHeadersPolicy_AForwardedSchemeOtherThanHttpOrHttpsReadsAsHttp(t *testing.T) {
    for _, forwardedProto := range []string{"javascript", "ftp", strings.Repeat("x", 4096), " HTTPS "} {
        netRequest := httptest.NewRequest(nethttp.MethodGet, "http://example.com/", nil)
        netRequest.RemoteAddr = "10.1.2.3:4567"
        netRequest.Header.Set("X-Forwarded-Proto", forwardedProto)

        scheme := detectSchemeWithForwardedHeadersPolicy(
            netRequest,
            httpcontract.ForwardedHeadersPolicy{
                TrustForwardedHeaders: true,
                TrustedProxies:        []string{"10.0.0.0/8"},
            },
        )

        expected := "http"
        if " HTTPS " == forwardedProto {
            expected = "https"
        }

        if expected != scheme {
            t.Fatalf("expected %q for the forwarded scheme %q, got %q", expected, forwardedProto, scheme)
        }
    }
}

func TestDetectSchemeWithForwardedHeadersPolicy_TlsWinsOverForwarded(t *testing.T) {
    netRequest := httptest.NewRequest(nethttp.MethodGet, "http://example.com/", nil)
    netRequest.RemoteAddr = "10.1.2.3:4567"
    netRequest.Header.Set("X-Forwarded-Proto", "http")
    netRequest.TLS = &tls.ConnectionState{}

    scheme := detectSchemeWithForwardedHeadersPolicy(
        netRequest,
        httpcontract.ForwardedHeadersPolicy{
            TrustForwardedHeaders: true,
            TrustedProxies:        []string{"10.0.0.0/8"},
        },
    )

    if "https" != scheme {
        t.Fatalf("expected https scheme when tls is present")
    }
}

func TestWriteResponse_SetsSessionCookieWithSecureAndSameSite(t *testing.T) {
    netRequest := httptest.NewRequest(nethttp.MethodGet, "http://example.com/", nil)
    netRequest.RemoteAddr = "127.0.0.1:1234"
    netRequest.TLS = &tls.ConnectionState{}

    melodyRequest := NewRequest(netRequest, nil, RequestConfig{})

    response := EmptyResponse(nethttp.StatusOK)

    writer := httptest.NewRecorder()

    sessionManager := &stubSessionManager{}
    sessionInstance := &stubSession{
        id:         "session-123",
        isModified: true,
        isCleared:  false,
    }

    melodyRequest.Attributes().Set(requestAttributeSession, sessionInstance)

    writeResponse(
        sessionRuntime(),
        melodyRequest,
        writer,
        response,
        sessionManager,
        httpcontract.ForwardedHeadersPolicy{
            TrustForwardedHeaders: false,
            TrustedProxies:        []string{},
        },
        httpcontract.SessionCookiePolicy{
            Path:     "/",
            Domain:   "",
            SameSite: nethttp.SameSiteLaxMode,
        },
        0,
        nil,
    )

    if 1 != sessionManager.saveCalled {
        t.Fatalf("expected session to be saved once")
    }

    httpResponse := writer.Result()
    cookies := httpResponse.Cookies()

    if 1 != len(cookies) {
        t.Fatalf("expected one set-cookie")
    }

    cookie := cookies[0]

    if "session-123" != cookie.Value {
        t.Fatalf("expected cookie value to be session id")
    }

    if true != cookie.HttpOnly {
        t.Fatalf("expected cookie to be httpOnly")
    }

    if true != cookie.Secure {
        t.Fatalf("expected cookie to be secure when request is https")
    }

    if nethttp.SameSiteLaxMode != cookie.SameSite {
        t.Fatalf("expected cookie SameSite to be lax")
    }

    if "/" != cookie.Path {
        t.Fatalf("expected cookie path to be /")
    }
}

func TestWriteResponse_ClearsSessionCookieWithMaxAgeNegative(t *testing.T) {
    netRequest := httptest.NewRequest(nethttp.MethodGet, "http://example.com/", nil)
    netRequest.RemoteAddr = "127.0.0.1:1234"
    netRequest.AddCookie(&nethttp.Cookie{Name: session.DefaultSessionCookieName, Value: "session-123"})

    melodyRequest := NewRequest(netRequest, nil, RequestConfig{})

    response := EmptyResponse(nethttp.StatusOK)

    writer := httptest.NewRecorder()

    sessionManager := &stubSessionManager{}
    sessionInstance := &stubSession{
        id:         "session-123",
        isModified: false,
        isCleared:  true,
    }

    melodyRequest.Attributes().Set(requestAttributeSession, sessionInstance)

    writeResponse(
        sessionRuntime(),
        melodyRequest,
        writer,
        response,
        sessionManager,
        httpcontract.ForwardedHeadersPolicy{
            TrustForwardedHeaders: false,
            TrustedProxies:        []string{},
        },
        httpcontract.SessionCookiePolicy{
            Path:     "/",
            Domain:   "",
            SameSite: nethttp.SameSiteLaxMode,
        },
        0,
        nil,
    )

    if 1 != sessionManager.deleteCalled {
        t.Fatalf("expected session to be deleted once")
    }

    httpResponse := writer.Result()
    cookies := httpResponse.Cookies()

    if 1 != len(cookies) {
        t.Fatalf("expected one set-cookie")
    }

    cookie := cookies[0]

    if "" != cookie.Value {
        t.Fatalf("expected cleared cookie value to be empty")
    }

    if false == (0 >= cookie.MaxAge) {
        t.Fatalf("expected cleared cookie MaxAge to be non-positive")
    }
}

func TestWriteResponse_ForcesTheSecureSessionCookieWhenThePolicyDemandsIt(t *testing.T) {
    netRequest := httptest.NewRequest(nethttp.MethodGet, "http://example.com/", nil)
    netRequest.RemoteAddr = "127.0.0.1:1234"

    melodyRequest := NewRequest(netRequest, nil, RequestConfig{})

    writer := httptest.NewRecorder()

    sessionManager := &stubSessionManager{}
    sessionInstance := &stubSession{
        id:         "0123456789abcdef0123456789abcdef",
        isModified: true,
        isCleared:  false,
    }

    melodyRequest.Attributes().Set(requestAttributeSession, sessionInstance)

    writeResponse(
        newTestRuntime(),
        melodyRequest,
        writer,
        EmptyResponse(nethttp.StatusOK),
        sessionManager,
        httpcontract.ForwardedHeadersPolicy{
            TrustForwardedHeaders: false,
            TrustedProxies:        []string{},
        },
        httpcontract.SessionCookiePolicy{
            Path:     "/",
            Domain:   "",
            SameSite: nethttp.SameSiteLaxMode,
            Secure:   httpcontract.SessionCookieSecureAlways,
        },
        0,
        nil,
    )

    cookies := writer.Result().Cookies()
    if 1 != len(cookies) {
        t.Fatalf("expected one set-cookie, got %d", len(cookies))
    }

    if false == cookies[0].Secure {
        t.Fatalf("expected the session cookie to be secure when the policy forces it behind a plaintext hop")
    }
}

func TestWriteResponse_SessionCookieSecureNeverOverridesTheDetectedScheme(t *testing.T) {
    netRequest := httptest.NewRequest(nethttp.MethodGet, "http://example.com/", nil)
    netRequest.RemoteAddr = "127.0.0.1:1234"
    netRequest.TLS = &tls.ConnectionState{}

    melodyRequest := NewRequest(netRequest, nil, RequestConfig{})

    writer := httptest.NewRecorder()

    sessionManager := &stubSessionManager{}
    sessionInstance := &stubSession{
        id:         "0123456789abcdef0123456789abcdef",
        isModified: true,
        isCleared:  false,
    }

    melodyRequest.Attributes().Set(requestAttributeSession, sessionInstance)

    writeResponse(
        newTestRuntime(),
        melodyRequest,
        writer,
        EmptyResponse(nethttp.StatusOK),
        sessionManager,
        httpcontract.ForwardedHeadersPolicy{
            TrustForwardedHeaders: false,
            TrustedProxies:        []string{},
        },
        httpcontract.SessionCookiePolicy{
            Path:     "/",
            Domain:   "",
            SameSite: nethttp.SameSiteLaxMode,
            Secure:   httpcontract.SessionCookieSecureNever,
        },
        0,
        nil,
    )

    cookies := writer.Result().Cookies()
    if 1 != len(cookies) {
        t.Fatalf("expected one set-cookie, got %d", len(cookies))
    }

    if true == cookies[0].Secure {
        t.Fatalf("expected the policy to win over the detected https scheme")
    }
}

func TestWriteResponse_DoesNotStoreASessionTheDiscardedResponseCannotAdvertise(t *testing.T) {
    netRequest := httptest.NewRequest(nethttp.MethodGet, "http://example.com/events", nil)
    netRequest.RemoteAddr = "127.0.0.1:1234"

    melodyRequest := NewRequest(netRequest, nil, RequestConfig{})

    writer := newRecordingResponseWriter(httptest.NewRecorder())
    writer.WriteHeader(nethttp.StatusOK)

    sessionManager := &stubSessionManager{}
    sessionInstance := &stubSession{
        id:         "0123456789abcdef0123456789abcdef",
        isModified: true,
        isCleared:  false,
    }

    melodyRequest.Attributes().Set(requestAttributeSession, sessionInstance)

    writeResponse(
        newTestRuntime(),
        melodyRequest,
        writer,
        EmptyResponse(nethttp.StatusOK),
        sessionManager,
        httpcontract.ForwardedHeadersPolicy{
            TrustForwardedHeaders: false,
            TrustedProxies:        []string{},
        },
        httpcontract.SessionCookiePolicy{
            Path:     "/",
            Domain:   "",
            SameSite: nethttp.SameSiteLaxMode,
        },
        0,
        nil,
    )

    if 0 != sessionManager.saveCalled {
        t.Fatalf("expected no stored session for a response whose Set-Cookie can never reach the client, got %d saves", sessionManager.saveCalled)
    }

    if true == writer.SessionPersisted() {
        t.Fatalf("expected the session not to be marked persisted when it was never stored")
    }
}

func TestWriteResponse_StillStoresASessionTheClientAlreadyHoldsOnADiscardedResponse(t *testing.T) {
    netRequest := httptest.NewRequest(nethttp.MethodGet, "http://example.com/events", nil)
    netRequest.RemoteAddr = "127.0.0.1:1234"
    netRequest.AddCookie(
        &nethttp.Cookie{
            Name:  session.DefaultSessionCookieName,
            Value: "0123456789abcdef0123456789abcdef",
        },
    )

    melodyRequest := NewRequest(netRequest, nil, RequestConfig{})

    writer := newRecordingResponseWriter(httptest.NewRecorder())
    writer.WriteHeader(nethttp.StatusOK)

    sessionManager := &stubSessionManager{}
    sessionInstance := &stubSession{
        id:         "0123456789abcdef0123456789abcdef",
        isModified: true,
        isCleared:  false,
    }

    melodyRequest.Attributes().Set(requestAttributeSession, sessionInstance)

    writeResponse(
        newTestRuntime(),
        melodyRequest,
        writer,
        EmptyResponse(nethttp.StatusOK),
        sessionManager,
        httpcontract.ForwardedHeadersPolicy{
            TrustForwardedHeaders: false,
            TrustedProxies:        []string{},
        },
        httpcontract.SessionCookiePolicy{
            Path:     "/",
            Domain:   "",
            SameSite: nethttp.SameSiteLaxMode,
        },
        0,
        nil,
    )

    if 1 != sessionManager.saveCalled {
        t.Fatalf("expected the session the client already holds to be stored once, got %d saves", sessionManager.saveCalled)
    }
}

func TestWriteResponse_StillDeletesAClearedSessionOnADiscardedResponse(t *testing.T) {
    netRequest := httptest.NewRequest(nethttp.MethodPost, "http://example.com/logout", nil)
    netRequest.RemoteAddr = "127.0.0.1:1234"
    netRequest.AddCookie(&nethttp.Cookie{Name: session.DefaultSessionCookieName, Value: "0123456789abcdef0123456789abcdef"})

    melodyRequest := NewRequest(netRequest, nil, RequestConfig{})

    writer := newRecordingResponseWriter(httptest.NewRecorder())
    writer.WriteHeader(nethttp.StatusOK)

    sessionManager := &stubSessionManager{}
    sessionInstance := &stubSession{
        id:         "0123456789abcdef0123456789abcdef",
        isModified: false,
        isCleared:  true,
    }

    melodyRequest.Attributes().Set(requestAttributeSession, sessionInstance)

    writeResponse(
        newTestRuntime(),
        melodyRequest,
        writer,
        EmptyResponse(nethttp.StatusOK),
        sessionManager,
        httpcontract.ForwardedHeadersPolicy{
            TrustForwardedHeaders: false,
            TrustedProxies:        []string{},
        },
        httpcontract.SessionCookiePolicy{
            Path:     "/",
            Domain:   "",
            SameSite: nethttp.SameSiteLaxMode,
        },
        0,
        nil,
    )

    if 1 != sessionManager.deleteCalled {
        t.Fatalf("expected a cleared session to be destroyed even when the response is discarded, got %d deletes", sessionManager.deleteCalled)
    }
}

type dependencyA struct {
    Value string
}

type testScope struct {
    calledTypes []reflect.Type
    values      map[reflect.Type]any
    returnErr   error
}

func (instance *testScope) Get(ctx context.Context, serviceName string) (any, error) { return nil, nil }

func (instance *testScope) MustGet(ctx context.Context, serviceName string) any { return nil }

func (instance *testScope) GetByType(ctx context.Context, targetType reflect.Type) (any, error) {
    instance.calledTypes = append(instance.calledTypes, targetType)

    if nil != instance.returnErr {
        return nil, instance.returnErr
    }

    if nil == instance.values {
        return nil, nil
    }

    value, exists := instance.values[targetType]
    if false == exists {
        return nil, nil
    }

    return value, nil
}

func (instance *testScope) MustGetByType(ctx context.Context, targetType reflect.Type) any { return nil }

func (instance *testScope) Has(serviceName string) bool { return false }

func (instance *testScope) HasType(targetType reflect.Type) bool { return false }

func (instance *testScope) Runtime() containercontract.Runtime {
    return nil
}

func (instance *testScope) OverrideInstance(serviceName string, value any, options containercontract.OverrideOptions) error {
    return nil
}

func (instance *testScope) MustOverrideInstance(serviceName string, value any, options containercontract.OverrideOptions) {
}

func (instance *testScope) OverrideProtectedInstance(serviceName string, value any, options containercontract.OverrideOptions) error {
    return nil
}

func (instance *testScope) MustOverrideProtectedInstance(serviceName string, value any, options containercontract.OverrideOptions) {
}

func (instance *testScope) RegisterScoped(serviceName string, provider any, options containercontract.RegisterOptions) error {
    return nil
}

func (instance *testScope) MustRegisterScoped(serviceName string, provider any, options containercontract.RegisterOptions) {
}

func (instance *testScope) CloseWithContext(closeContext context.Context) error { return nil }

var _ containercontract.Scope = (*testScope)(nil)

type testRuntime struct {
    scope containercontract.Scope
}

func (instance *testRuntime) Context() context.Context { return context.Background() }

func (instance *testRuntime) Scope() containercontract.Scope { return instance.scope }

func (instance *testRuntime) Kind() containercontract.Kind { return containercontract.KindRequest }

var _ containercontract.Runtime = (*testRuntime)(nil)

func TestControllerHandler_ResolvesTheControllersArgumentsFromTheContainer(t *testing.T) {
    dependencyInstance := &dependencyA{Value: "ok"}

    scope := &testScope{
        values: map[reflect.Type]any{
            reflect.TypeOf((*dependencyA)(nil)): dependencyInstance,
        },
    }

    runtimeInstance := &testRuntime{scope: scope}

    var received *dependencyA

    controller := func(request httpcontract.Request, dep *dependencyA) (*Response, error) {
        received = dep
        return EmptyResponse(200), nil
    }

    handler := ControllerHandler(controller)

    netRequest := httptest.NewRequest("GET", "http://example.com/", nil)
    request := NewRequest(netRequest, runtimeInstance, RequestConfig{})

    response, err := handler(runtimeInstance, httptest.NewRecorder(), request)
    if nil != err {
        t.Fatalf("expected nil error, got %v", err)
    }

    if nil == response {
        t.Fatalf("expected non-nil response")
    }

    if dependencyInstance != received {
        t.Fatalf("expected dependency to be injected")
    }

    if 1 != len(scope.calledTypes) {
        t.Fatalf("expected GetByType to be called once, got %d", len(scope.calledTypes))
    }

    if reflect.TypeOf((*dependencyA)(nil)) != scope.calledTypes[0] {
        t.Fatalf("expected GetByType to be called with dependencyA type")
    }
}

func TestControllerHandler_InsertsRuntimeWhenControllerRequestsRuntimeParameter(t *testing.T) {
    dependencyInstance := &dependencyA{Value: "ok"}

    scope := &testScope{
        values: map[reflect.Type]any{
            reflect.TypeOf((*dependencyA)(nil)): dependencyInstance,
        },
    }

    runtimeInstance := &testRuntime{scope: scope}

    var receivedRuntime containercontract.Runtime
    var receivedDependency *dependencyA

    controller := func(request httpcontract.Request, runtimeInstance containercontract.Runtime, dep *dependencyA) (*Response, error) {
        receivedRuntime = runtimeInstance
        receivedDependency = dep

        return EmptyResponse(200), nil
    }

    handler := ControllerHandler(controller)

    netRequest := httptest.NewRequest("GET", "http://example.com/", nil)
    request := NewRequest(netRequest, runtimeInstance, RequestConfig{})

    response, err := handler(runtimeInstance, httptest.NewRecorder(), request)
    if nil != err {
        t.Fatalf("expected nil error, got %v", err)
    }

    if nil == response {
        t.Fatalf("expected non-nil response")
    }

    if runtimeInstance != receivedRuntime {
        t.Fatalf("expected runtime to be injected")
    }

    if dependencyInstance != receivedDependency {
        t.Fatalf("expected dependency to be injected")
    }

    if 1 != len(scope.calledTypes) {
        t.Fatalf("expected GetByType to be called once, got %d", len(scope.calledTypes))
    }

    if reflect.TypeOf((*dependencyA)(nil)) != scope.calledTypes[0] {
        t.Fatalf("expected GetByType to be called with dependencyA type")
    }
}

func TestControllerHandler_ReturnsErrorWhenRuntimeIsNil(t *testing.T) {
    controller := func(request httpcontract.Request) (*Response, error) {
        return EmptyResponse(200), nil
    }

    handler := ControllerHandler(controller)

    netRequest := httptest.NewRequest("GET", "http://example.com/", nil)
    request := NewRequest(netRequest, nil, RequestConfig{})

    _, err := handler(nil, httptest.NewRecorder(), request)
    if nil == err {
        t.Fatalf("expected non-nil error")
    }

    if "runtime instance is nil in controller handler" != err.Error() {
        t.Fatalf("unexpected error: %v", err)
    }
}

func TestControllerHandler_PropagatesScopeGetByTypeError(t *testing.T) {
    expectedErr := errors.New("scope error")

    scope := &testScope{
        returnErr: expectedErr,
    }

    runtimeInstance := &testRuntime{scope: scope}

    controller := func(request httpcontract.Request, dep *dependencyA) (*Response, error) {
        return EmptyResponse(200), nil
    }

    handler := ControllerHandler(controller)

    netRequest := httptest.NewRequest("GET", "http://example.com/", nil)
    request := NewRequest(netRequest, runtimeInstance, RequestConfig{})

    _, err := handler(runtimeInstance, httptest.NewRecorder(), request)
    if expectedErr != err {
        t.Fatalf("expected scope error to be returned")
    }

    if 1 != len(scope.calledTypes) {
        t.Fatalf("expected GetByType to be called once, got %d", len(scope.calledTypes))
    }
}

func TestControllerHandler_ReturnsControllerErrorAndNilResponse(t *testing.T) {
    expectedErr := errors.New("controller failed")

    controller := func(request httpcontract.Request) (*Response, error) {
        return nil, expectedErr
    }

    handler := ControllerHandler(controller)

    runtimeInstance := &testRuntime{scope: &testScope{}}

    netRequest := httptest.NewRequest("GET", "http://example.com/", nil)
    request := NewRequest(netRequest, runtimeInstance, RequestConfig{})

    response, err := handler(runtimeInstance, httptest.NewRecorder(), request)
    if expectedErr != err {
        t.Fatalf("expected controller error to be returned")
    }

    if nil != response {
        t.Fatalf("expected nil response")
    }
}

func TestControllerHandler_ReturnsNilResponseWhenControllerReturnsNilResponseAndNilError(t *testing.T) {
    controller := func(request httpcontract.Request) (*Response, error) {
        return nil, nil
    }

    handler := ControllerHandler(controller)

    runtimeInstance := &testRuntime{scope: &testScope{}}

    netRequest := httptest.NewRequest("GET", "http://example.com/", nil)
    request := NewRequest(netRequest, runtimeInstance, RequestConfig{})

    response, err := handler(runtimeInstance, httptest.NewRecorder(), request)
    if nil != err {
        t.Fatalf("expected nil error, got %v", err)
    }

    if nil != response {
        t.Fatalf("expected nil response")
    }
}

func TestControllerHandler_PanicsWhenControllerIsNotAFunction(t *testing.T) {
    assertPanicWithExceptionMessage(
        t,
        func() {
            _ = ControllerHandler(123)
        },
        "controller must be a function",
    )
}

func TestControllerHandler_PanicsWhenControllerIsNil(t *testing.T) {
    assertPanicWithExceptionMessage(
        t,
        func() {
            _ = ControllerHandler(nil)
        },
        "controller must be a function",
    )
}

func TestControllerHandler_PanicsWhenControllerIsANilFunction(t *testing.T) {
    var controller func(request httpcontract.Request) (*Response, error)

    assertPanicWithExceptionMessage(
        t,
        func() {
            _ = ControllerHandler(controller)
        },
        "controller is a nil function",
    )
}

func TestControllerHandler_PanicsWhenControllerHasNoArguments(t *testing.T) {
    assertPanicWithExceptionMessage(
        t,
        func() {
            _ = ControllerHandler(func() (*Response, error) { return EmptyResponse(200), nil })
        },
        "controller must have at least one argument",
    )
}

func TestControllerHandler_PanicsWhenFirstArgumentIsNotRequest(t *testing.T) {
    assertPanicWithExceptionMessage(
        t,
        func() {
            _ = ControllerHandler(func(value string) (*Response, error) { return EmptyResponse(200), nil })
        },
        "first controller argument must implement http request contract",
    )
}

func TestControllerHandler_PanicsWhenTheFirstArgumentIsAConcreteRequest(t *testing.T) {
    assertPanicWithExceptionMessage(
        t,
        func() {
            _ = ControllerHandler(func(request *Request) (*Response, error) { return EmptyResponse(200), nil })
        },
        "first controller argument must be the http request contract",
    )
}

func TestControllerHandler_PanicsWhenControllerDoesNotReturnTwoResults(t *testing.T) {
    assertPanicWithExceptionMessage(
        t,
        func() {
            _ = ControllerHandler(func(request httpcontract.Request) *Response { return EmptyResponse(200) })
        },
        "controller must return two results, a response and an error",
    )
}

func TestControllerHandler_PanicsWhenFirstResultIsNotResponsePointer(t *testing.T) {
    assertPanicWithExceptionMessage(
        t,
        func() {
            _ = ControllerHandler(func(request httpcontract.Request) (int, error) { return 1, nil })
        },
        "controller must return response contract as first result",
    )
}

func TestControllerHandler_PanicsWhenSecondResultIsNotError(t *testing.T) {
    assertPanicWithExceptionMessage(
        t,
        func() {
            _ = ControllerHandler(func(request httpcontract.Request) (*Response, string) { return EmptyResponse(200), "" })
        },
        "controller must return error as second result",
    )
}

func TestMatchPath_WildcardLocale_SetsLocaleParameter(t *testing.T) {
    routeDefinition := route{
        pattern:      "/*_locale...",
        parts:        splitPath("/*_locale..."),
        requirements: map[string]*regexp.Regexp{},
    }

    pathSegments := splitPath("/en")
    parameters, matched := matchPath(routeDefinition, pathSegments)

    if false == matched {
        t.Fatalf("expected path to match")
    }

    value, exists := parameters[RouteAttributeLocale]
    if false == exists {
        t.Fatalf("expected _locale param to exist")
    }

    if "en" != value {
        t.Fatalf("expected _locale param to be 'en', got: %s", value)
    }
}

func TestMatchPath_WildcardLocale_CatchAll_SetsLocaleParameter(t *testing.T) {
    routeDefinition := route{
        pattern:      "/prefix/*_locale...",
        parts:        splitPath("/prefix/*_locale..."),
        requirements: map[string]*regexp.Regexp{},
    }

    pathSegments := splitPath("/prefix/en/extra")
    parameters, matched := matchPath(routeDefinition, pathSegments)

    if false == matched {
        t.Fatalf("expected path to match")
    }

    if "en/extra" != parameters[RouteAttributeLocale] {
        t.Fatalf("expected _locale catch-all to be 'en/extra', got: %s", parameters[RouteAttributeLocale])
    }
}

func TestMatchPath_WildcardNonLocale_DoesNotSetLocaleParameter(t *testing.T) {
    routeDefinition := route{
        pattern:      "/*path...",
        parts:        splitPath("/*path..."),
        requirements: map[string]*regexp.Regexp{},
    }

    pathSegments := splitPath("/some/path")
    parameters, matched := matchPath(routeDefinition, pathSegments)

    if false == matched {
        t.Fatalf("expected path to match")
    }

    _, exists := parameters[RouteAttributeLocale]
    if true == exists {
        t.Fatalf("expected _locale param not to be set for non-locale wildcard")
    }

    if "some/path" != parameters["path"] {
        t.Fatalf("expected path param to be 'some/path', got: %s", parameters["path"])
    }
}

func TestMatchPath_ParameterLocale_SetsLocaleParameter(t *testing.T) {
    routeDefinition := route{
        pattern:      "/page/:_locale",
        parts:        splitPath("/page/:_locale"),
        requirements: map[string]*regexp.Regexp{},
    }

    pathSegments := splitPath("/page/fr")
    parameters, matched := matchPath(routeDefinition, pathSegments)

    if false == matched {
        t.Fatalf("expected path to match")
    }

    if "fr" != parameters[RouteAttributeLocale] {
        t.Fatalf("expected _locale param to be 'fr', got: %s", parameters[RouteAttributeLocale])
    }
}

func TestControllerHandler_PanicsWhenDependencyIsNilFromScope(t *testing.T) {
    scope := &testScope{
        values: map[reflect.Type]any{
            reflect.TypeOf((*dependencyA)(nil)): nil,
        },
    }

    runtimeInstance := &testRuntime{scope: scope}

    controller := func(request httpcontract.Request, dep *dependencyA) (*Response, error) {
        if nil == dep {
            return nil, errors.New("unexpected nil dependency")
        }

        return EmptyResponse(200), nil
    }

    handler := ControllerHandler(controller)

    netRequest := httptest.NewRequest("GET", "http://example.com/", nil)
    request := NewRequest(netRequest, runtimeInstance, RequestConfig{})

    defer func() {
        recoveredValue := recover()
        if nil == recoveredValue {
            t.Fatalf("expected panic when dependency is nil")
        }
    }()

    _, _ = handler(runtimeInstance, httptest.NewRecorder(), request)
}

func TestDetectSchemeWithForwardedHeadersPolicy_UsesTheClientFacingProtoOfAChain(t *testing.T) {
    for _, headerValue := range []string{"https, http", "https,http", " https , http "} {
        netRequest := httptest.NewRequest(nethttp.MethodGet, "http://example.com/", nil)
        netRequest.RemoteAddr = "10.1.2.3:4567"
        netRequest.Header.Set("X-Forwarded-Proto", headerValue)

        scheme := detectSchemeWithForwardedHeadersPolicy(
            netRequest,
            httpcontract.ForwardedHeadersPolicy{
                TrustForwardedHeaders: true,
                TrustedProxies:        []string{"10.0.0.0/8"},
            },
        )

        if "https" != scheme {
            t.Fatalf("expected https from %q, got %q", headerValue, scheme)
        }
    }
}

func TestWriteResponse_NilResponsePersistsSessionAndWritesNoContent(t *testing.T) {
    netRequest := httptest.NewRequest(nethttp.MethodPost, "http://example.com/logout", nil)
    netRequest.RemoteAddr = "127.0.0.1:1234"
    netRequest.AddCookie(&nethttp.Cookie{Name: session.DefaultSessionCookieName, Value: "session-123"})

    melodyRequest := NewRequest(netRequest, nil, RequestConfig{})

    writer := httptest.NewRecorder()

    sessionManager := &stubSessionManager{}
    sessionInstance := &stubSession{
        id:         "session-123",
        isModified: false,
        isCleared:  true,
    }

    melodyRequest.Attributes().Set(requestAttributeSession, sessionInstance)

    writeResponse(
        sessionRuntime(),
        melodyRequest,
        writer,
        nil,
        sessionManager,
        httpcontract.ForwardedHeadersPolicy{
            TrustForwardedHeaders: false,
            TrustedProxies:        []string{},
        },
        httpcontract.SessionCookiePolicy{
            Path:     "/",
            Domain:   "",
            SameSite: nethttp.SameSiteLaxMode,
        },
        0,
        nil,
    )

    if 1 != sessionManager.deleteCalled {
        t.Fatalf("nil response dropped the session: expected DeleteSession to be called once, got %d", sessionManager.deleteCalled)
    }

    httpResponse := writer.Result()

    if nethttp.StatusNoContent != httpResponse.StatusCode {
        t.Fatalf("expected 204 No Content for a nil response, got %d", httpResponse.StatusCode)
    }

    cookies := httpResponse.Cookies()
    if 1 != len(cookies) {
        t.Fatalf("nil response dropped the clearing Set-Cookie: expected one cookie, got %d", len(cookies))
    }

    if -1 != cookies[0].MaxAge {
        t.Fatalf("expected the session cookie to be cleared (MaxAge -1), got %d", cookies[0].MaxAge)
    }
}

func TestWriteResponse_SkipsPersistenceForATypedNilSession(t *testing.T) {
    netRequest := httptest.NewRequest(nethttp.MethodGet, "http://example.com/", nil)
    netRequest.RemoteAddr = "127.0.0.1:1234"

    melodyRequest := NewRequest(netRequest, nil, RequestConfig{})

    response := EmptyResponse(nethttp.StatusOK)
    writer := httptest.NewRecorder()

    sessionManager := &stubSessionManager{}

    var typedNilSession *stubSession

    defer func() {
        if recovered := recover(); nil != recovered {
            t.Fatalf("expected a typed nil session to be skipped, not dereferenced: %v", recovered)
        }
    }()

    melodyRequest.Attributes().Set(requestAttributeSession, typedNilSession)

    writeResponse(
        sessionRuntime(),
        melodyRequest,
        writer,
        response,
        sessionManager,
        httpcontract.ForwardedHeadersPolicy{},
        httpcontract.SessionCookiePolicy{Path: "/"},
        0,
        nil,
    )

    if 0 != sessionManager.saveCalled {
        t.Fatalf("expected no save for a typed nil session")
    }

    if 0 != len(writer.Result().Cookies()) {
        t.Fatalf("expected no session cookie for a typed nil session")
    }
}

func TestWriteResponse_SkipsPersistenceForATypedNilManager(t *testing.T) {
    netRequest := httptest.NewRequest(nethttp.MethodGet, "http://example.com/", nil)
    netRequest.RemoteAddr = "127.0.0.1:1234"

    melodyRequest := NewRequest(netRequest, nil, RequestConfig{})

    response := EmptyResponse(nethttp.StatusOK)
    writer := httptest.NewRecorder()

    var typedNilManager *stubSessionManager

    sessionInstance := &stubSession{id: "session-123", isModified: true}

    defer func() {
        if recovered := recover(); nil != recovered {
            t.Fatalf("expected a typed nil manager to be skipped, not called: %v", recovered)
        }
    }()

    melodyRequest.Attributes().Set(requestAttributeSession, sessionInstance)

    writeResponse(
        sessionRuntime(),
        melodyRequest,
        writer,
        response,
        typedNilManager,
        httpcontract.ForwardedHeadersPolicy{},
        httpcontract.SessionCookiePolicy{Path: "/"},
        0,
        nil,
    )

    if 0 != len(writer.Result().Cookies()) {
        t.Fatalf("expected no session cookie when there is no manager to persist through")
    }
}

func TestWriteResponse_ADeletedSessionExpiresTheCookieAndKeepsTheResponse(t *testing.T) {
    netRequest := httptest.NewRequest(nethttp.MethodGet, "http://example.com/", nil)
    netRequest.RemoteAddr = "127.0.0.1:1234"

    melodyRequest := NewRequest(netRequest, nil, RequestConfig{})

    response := TextResponse(nethttp.StatusOK, "handler body")
    writer := httptest.NewRecorder()

    sessionManager := &stubSessionManager{
        saveErr: exception.NewError("session was deleted and cannot be saved again", nil, session.ErrSessionDeleted),
    }
    sessionInstance := &stubSession{id: "session-123", isModified: true}

    melodyRequest.Attributes().Set(requestAttributeSession, sessionInstance)

    writeResponse(
        sessionRuntime(),
        melodyRequest,
        writer,
        response,
        sessionManager,
        httpcontract.ForwardedHeadersPolicy{},
        httpcontract.SessionCookiePolicy{Path: "/"},
        0,
        nil,
    )

    httpResponse := writer.Result()

    if nethttp.StatusOK != httpResponse.StatusCode {
        t.Fatalf("expected the handler's own response to be served, got %d", httpResponse.StatusCode)
    }

    cookies := httpResponse.Cookies()
    if 1 != len(cookies) {
        t.Fatalf("expected the clearing cookie, got %d cookies", len(cookies))
    }

    if "" != cookies[0].Value || 0 <= cookies[0].MaxAge {
        t.Fatalf("expected an expiring session cookie, got value %q maxAge %d", cookies[0].Value, cookies[0].MaxAge)
    }
}

func TestWriteResponse_AnExpiringSessionCookieMarksTheResponsePrivate(t *testing.T) {
    arms := []struct {
        name            string
        sessionManager  *stubSessionManager
        sessionInstance *stubSession
    }{
        {
            name:            "cleared",
            sessionManager:  &stubSessionManager{},
            sessionInstance: &stubSession{id: "session-123", isModified: false, isCleared: true},
        },
        {
            name:            "deleted while the request was in flight",
            sessionManager:  &stubSessionManager{saveErr: exception.NewError("session was deleted and cannot be saved again", nil, session.ErrSessionDeleted)},
            sessionInstance: &stubSession{id: "session-123", isModified: true},
        },
    }

    for _, arm := range arms {
        netRequest := httptest.NewRequest(nethttp.MethodGet, "http://example.com/", nil)
        netRequest.RemoteAddr = "127.0.0.1:1234"

        melodyRequest := NewRequest(netRequest, nil, RequestConfig{})

        response := TextResponse(nethttp.StatusOK, "handler body")
        response.Headers().Set("Cache-Control", "public, max-age=60")
        writer := httptest.NewRecorder()

        melodyRequest.Attributes().Set(requestAttributeSession, arm.sessionInstance)

        writeResponse(
            sessionRuntime(),
            melodyRequest,
            writer,
            response,
            arm.sessionManager,
            httpcontract.ForwardedHeadersPolicy{},
            httpcontract.SessionCookiePolicy{Path: "/"},
            0,
            nil,
        )

        httpResponse := writer.Result()

        cookies := httpResponse.Cookies()
        if 1 != len(cookies) || "" != cookies[0].Value || 0 <= cookies[0].MaxAge {
            t.Fatalf("%s: expected the expiring session cookie, got %+v", arm.name, cookies)
        }

        cacheControl := httpResponse.Header.Get("Cache-Control")
        if true == strings.Contains(strings.ToLower(cacheControl), "public") || false == strings.Contains(strings.ToLower(cacheControl), "private") {
            t.Fatalf("%s: expected the response carrying the expiring cookie to be marked private, got Cache-Control %q", arm.name, cacheControl)
        }
    }
}

func TestWriteResponse_ARotatedAwaySessionKeepsTheCookieAndTheResponse(t *testing.T) {
    netRequest := httptest.NewRequest(nethttp.MethodGet, "http://example.com/", nil)
    netRequest.RemoteAddr = "127.0.0.1:1234"

    melodyRequest := NewRequest(netRequest, nil, RequestConfig{})

    response := TextResponse(nethttp.StatusOK, "handler body")
    writer := httptest.NewRecorder()

    sessionManager := &stubSessionManager{
        saveErr: exception.NewError(
            "session was rotated away and cannot be saved again",
            nil,
            errors.Join(session.ErrSessionDeleted, session.ErrSessionRotated),
        ),
    }
    sessionInstance := &stubSession{id: "session-123", isModified: true}

    melodyRequest.Attributes().Set(requestAttributeSession, sessionInstance)

    writeResponse(
        sessionRuntime(),
        melodyRequest,
        writer,
        response,
        sessionManager,
        httpcontract.ForwardedHeadersPolicy{},
        httpcontract.SessionCookiePolicy{Path: "/"},
        0,
        nil,
    )

    httpResponse := writer.Result()

    if nethttp.StatusOK != httpResponse.StatusCode {
        t.Fatalf("expected the handler's own response to be served, got %d", httpResponse.StatusCode)
    }

    if 0 != len(httpResponse.Cookies()) {
        t.Fatalf("expected no cookie at all for a rotated-away session, got %d", len(httpResponse.Cookies()))
    }
}

func TestWriteResponse_ASaveRefusedAtTheAbsoluteLifetimeIsNotMarkedPersisted(t *testing.T) {
    netRequest := httptest.NewRequest(nethttp.MethodGet, "http://example.com/", nil)
    netRequest.RemoteAddr = "127.0.0.1:1234"

    melodyRequest := NewRequest(netRequest, nil, RequestConfig{})

    netRecorder := httptest.NewRecorder()
    writer := newRecordingResponseWriter(netRecorder)

    sessionManager := &stubSessionManager{
        saveErr: exception.NewError(
            "session reached its absolute lifetime and cannot be saved again",
            nil,
            errors.Join(session.ErrSessionDeleted, session.ErrSessionAbsoluteLifetimeReached),
        ),
    }
    sessionInstance := &stubSession{id: "session-123", isModified: true}

    melodyRequest.Attributes().Set(requestAttributeSession, sessionInstance)

    writeResponse(
        sessionRuntime(),
        melodyRequest,
        writer,
        TextResponse(nethttp.StatusOK, "handler body"),
        sessionManager,
        httpcontract.ForwardedHeadersPolicy{},
        httpcontract.SessionCookiePolicy{Path: "/"},
        0,
        nil,
    )

    if 1 != sessionManager.saveCalled || true == writer.SessionPersisted() {
        t.Fatalf("expected the refused save not marked persisted, got %d saves and persisted %t", sessionManager.saveCalled, writer.SessionPersisted())
    }

    httpResponse := netRecorder.Result()
    if nethttp.StatusOK != httpResponse.StatusCode || 0 != len(httpResponse.Cookies()) {
        t.Fatalf("expected the handler's response without a cookie, got %d %+v", httpResponse.StatusCode, httpResponse.Cookies())
    }
}

func TestWriteResponse_ASaveOutageAnswersServiceUnavailableWithoutACookie(t *testing.T) {
    netRequest := httptest.NewRequest(nethttp.MethodGet, "http://example.com/", nil)
    netRequest.RemoteAddr = "127.0.0.1:1234"

    melodyRequest := NewRequest(netRequest, nil, RequestConfig{})

    response := TextResponse(nethttp.StatusOK, "welcome")
    writer := httptest.NewRecorder()

    sessionManager := &stubSessionManager{
        saveErr: exception.NewError("storage is unreachable", nil, exception.MarkInfrastructureFailure(errors.New("connection refused"))),
    }
    sessionInstance := &stubSession{id: "session-123", isModified: true}

    melodyRequest.Attributes().Set(requestAttributeSession, sessionInstance)

    writeResponse(
        sessionRuntime(),
        melodyRequest,
        writer,
        response,
        sessionManager,
        httpcontract.ForwardedHeadersPolicy{},
        httpcontract.SessionCookiePolicy{Path: "/"},
        0,
        nil,
    )

    httpResponse := writer.Result()

    if nethttp.StatusServiceUnavailable != httpResponse.StatusCode || "5" != httpResponse.Header.Get("Retry-After") {
        t.Fatalf("expected a storage outage to answer 503 with the default Retry-After, got %d and %q", httpResponse.StatusCode, httpResponse.Header.Get("Retry-After"))
    }

    if 0 != len(httpResponse.Cookies()) {
        t.Fatalf("expected no session cookie when nothing was persisted")
    }
}

func TestCloseDiscardedResponseBody_ReadsATypedNilResponseAsAbsent(t *testing.T) {
    var unassignedResponse *Response

    logger := &errorContextRecordingLogger{}
    closeDiscardedResponseBody(unassignedResponse, logger)

    if 0 != len(logger.errorMessages) {
        t.Fatalf("expected a typed nil response read as absent and nothing logged, got %v", logger.errorMessages)
    }
}

func TestCloseDiscardedResponseBody_LogsAFailedCloseOnItsLogger(t *testing.T) {
    response := TextResponse(nethttp.StatusOK, "discarded")
    response.SetBodyReader(&failingCloser{Reader: strings.NewReader("discarded")})

    logger := &errorContextRecordingLogger{}
    CloseDiscardedResponseBody(response, DiscardedBodyOptions{Logger: logger})

    if _, logged := logger.errorContextFor("failed to close discarded response body"); false == logged {
        t.Fatalf("expected the failed close on the options' logger, got %v", logger.errorMessages)
    }
}

func TestCloseDiscardedResponseBody_WithoutALoggerReportsOnTheEmergencyLogger(t *testing.T) {
    response := TextResponse(nethttp.StatusOK, "discarded")
    response.SetBodyReader(&failingCloser{Reader: strings.NewReader("discarded")})

    written := captureEmergencyLogger(t, func() {
        CloseDiscardedResponseBody(response, DiscardedBodyOptions{})
    })

    if false == strings.Contains(written, "failed to close discarded response body") {
        t.Fatalf("expected the failed close on the emergency logger, got %q", written)
    }
}

func TestCloseDiscardedResponseBody_ATypedNilLoggerClosesTheBodyThenPanicsNamingTheField(t *testing.T) {
    var typedNil *errorContextRecordingLogger
    response, body := responseWithClosingBody(nethttp.StatusOK, "discarded")

    assertPanicsNamingField(
        t,
        func() {
            CloseDiscardedResponseBody(response, DiscardedBodyOptions{Logger: typedNil})
        },
        "discarded response body logger is a typed nil",
        "DiscardedBodyOptions.Logger",
    )

    if 1 != body.closed {
        t.Fatalf("expected the body closed before the refusal, got %d closes", body.closed)
    }
}

func TestWriteResponse_ReadsATypedNilResponseAsTheEmptyDefault(t *testing.T) {
    var unassignedResponse *Response

    recorder := httptest.NewRecorder()

    writeResponse(
        sessionRuntime(),
        nil,
        recorder,
        unassignedResponse,
        nil,
        httpcontract.ForwardedHeadersPolicy{},
        httpcontract.SessionCookiePolicy{},
        0,
        nil,
    )

    if nethttp.StatusNoContent != recorder.Code {
        t.Fatalf("expected %d, got %d", nethttp.StatusNoContent, recorder.Code)
    }
}

func TestWriteResponse_ReturnsTheReplacedServiceUnavailableOnASaveOutage(t *testing.T) {
    netRequest := httptest.NewRequest(nethttp.MethodGet, "http://example.com/", nil)
    netRequest.RemoteAddr = "127.0.0.1:1234"

    melodyRequest := NewRequest(netRequest, nil, RequestConfig{})

    response := TextResponse(nethttp.StatusOK, "welcome")
    writer := httptest.NewRecorder()

    sessionManager := &stubSessionManager{
        saveErr: exception.NewError("storage is unreachable", nil, exception.MarkInfrastructureFailure(errors.New("connection refused"))),
    }
    sessionInstance := &stubSession{id: "session-123", isModified: true}

    melodyRequest.Attributes().Set(requestAttributeSession, sessionInstance)

    writtenResponse := writeResponse(
        sessionRuntime(),
        melodyRequest,
        writer,
        response,
        sessionManager,
        httpcontract.ForwardedHeadersPolicy{},
        httpcontract.SessionCookiePolicy{Path: "/"},
        0,
        nil,
    )

    if nil == writtenResponse || nethttp.StatusServiceUnavailable != writtenResponse.StatusCode() {
        t.Fatalf("expected the returned response to be the replaced 503, got %#v", writtenResponse)
    }

    if response == writtenResponse {
        t.Fatalf("expected the returned response to differ from the replaced original")
    }
}

func TestWriteResponse_ReturnsTheCallersResponseWhenNothingReplacedIt(t *testing.T) {
    netRequest := httptest.NewRequest(nethttp.MethodGet, "http://example.com/", nil)
    netRequest.RemoteAddr = "127.0.0.1:1234"

    melodyRequest := NewRequest(netRequest, nil, RequestConfig{})

    response := TextResponse(nethttp.StatusOK, "welcome")
    writer := httptest.NewRecorder()

    writtenResponse := writeResponse(
        sessionRuntime(),
        melodyRequest,
        writer,
        response,
        nil,
        httpcontract.ForwardedHeadersPolicy{},
        httpcontract.SessionCookiePolicy{Path: "/"},
        0,
        nil,
    )

    if response != writtenResponse {
        t.Fatalf("expected the caller's response back, got %#v", writtenResponse)
    }
}

type snapshotDivergentSession struct {
    stubSession
}

func (instance *snapshotDivergentSession) Snapshot() (map[string]any, bool, bool) {
    return map[string]any{}, true, true
}

func TestWriteResponse_TheBranchDecisionFollowsTheSnapshotNotTheAccessors(t *testing.T) {
    netRequest := httptest.NewRequest(nethttp.MethodGet, "http://example.com/", nil)
    netRequest.RemoteAddr = "127.0.0.1:1234"
    netRequest.AddCookie(&nethttp.Cookie{Name: session.DefaultSessionCookieName, Value: "1234567890abcdef1234567890abcdef"})

    melodyRequest := NewRequest(netRequest, nil, RequestConfig{})

    writer := httptest.NewRecorder()

    sessionManager := &stubSessionManager{}
    sessionInstance := &snapshotDivergentSession{
        stubSession{
            id:         "1234567890abcdef1234567890abcdef",
            isModified: true,
            isCleared:  false,
        },
    }

    melodyRequest.Attributes().Set(requestAttributeSession, sessionInstance)

    writeResponse(
        sessionRuntime(),
        melodyRequest,
        writer,
        EmptyResponse(nethttp.StatusOK),
        sessionManager,
        httpcontract.ForwardedHeadersPolicy{
            TrustForwardedHeaders: false,
            TrustedProxies:        []string{},
        },
        httpcontract.SessionCookiePolicy{
            Path:     "/",
            Domain:   "",
            SameSite: nethttp.SameSiteLaxMode,
        },
        0,
        nil,
    )

    if 1 != sessionManager.deleteCalled || 0 != sessionManager.saveCalled {
        t.Fatalf("expected the snapshot's cleared flag to take the delete branch, got %d deletes and %d saves", sessionManager.deleteCalled, sessionManager.saveCalled)
    }
}

func TestWriteResponse_AnOutOfRangeStatusCodeAnswersTheRenderedServerError(t *testing.T) {
    router := NewRouter()
    router.Handle(
        "/bad",
        func(runtimeInstance containercontract.Runtime, writer nethttp.ResponseWriter, request httpcontract.Request) (httpcontract.Response, error) {
            return EmptyResponse(99), nil
        },
        RouteOptions{Methods: []string{nethttp.MethodGet}},
    )

    serviceContainer := newHttpTestContainer()
    handler := NewKernel(router, KernelConfig{}).ServeHttp(serviceContainer)

    server := httptest.NewServer(handler)
    defer server.Close()

    response, requestErr := nethttp.Get(server.URL + "/bad")
    if nil != requestErr {
        t.Fatalf("request failed: %v", requestErr)
    }
    defer func() { _ = response.Body.Close() }()

    if nethttp.StatusInternalServerError != response.StatusCode {
        t.Fatalf("expected the out-of-range status code to answer 500, got %d", response.StatusCode)
    }
}

func TestWriteResponse_RefusesTheOutOfRangeCodeBeforeTheDelegate(t *testing.T) {
    netRequest := httptest.NewRequest(nethttp.MethodGet, "http://example.com/", nil)
    melodyRequest := NewRequest(netRequest, nil, RequestConfig{})

    recorder := httptest.NewRecorder()

    written := writeResponse(
        sessionRuntime(),
        melodyRequest,
        recorder,
        EmptyResponse(99),
        nil,
        httpcontract.ForwardedHeadersPolicy{},
        httpcontract.SessionCookiePolicy{},
        0,
        nil,
    )

    if nethttp.StatusInternalServerError != recorder.Code {
        t.Fatalf("expected the refusal ahead of the delegate to write 500, got %d", recorder.Code)
    }

    if nethttp.StatusInternalServerError != written.StatusCode() {
        t.Fatalf("expected the returned response to be the rendered 500, got %d", written.StatusCode())
    }
}

func TestIsClientAbortWriteError_ClassifiesTheBrokenPipeAndTheCancelledRequest(t *testing.T) {
    liveRequest := NewRequest(httptest.NewRequest(nethttp.MethodGet, "/download", nil), nil, RequestConfig{})

    if false == isClientAbortWriteError(liveRequest, syscall.EPIPE) {
        t.Fatal("expected a broken pipe to classify as the client's abort")
    }

    if false == isClientAbortWriteError(liveRequest, syscall.ECONNRESET) {
        t.Fatal("expected a connection reset to classify as the client's abort")
    }

    if true == isClientAbortWriteError(liveRequest, errors.New("disk full")) {
        t.Fatal("expected a server-side failure to stay one")
    }

    cancelledContext, cancel := context.WithCancel(context.Background())
    cancel()
    cancelledRequest := NewRequest(httptest.NewRequest(nethttp.MethodGet, "/download", nil).WithContext(cancelledContext), nil, RequestConfig{})

    if false == isClientAbortWriteError(cancelledRequest, errors.New("any write failure")) {
        t.Fatal("expected a cancelled request context to classify the write failure as the client's abort")
    }
}

func TestIsClientAbortWriteError_KeepsAFailureUnderAnApplicationDeadlineOrCauseServerSide(t *testing.T) {
    expiredContext, cancelExpired := context.WithDeadline(context.Background(), time.Unix(0, 0))
    defer cancelExpired()
    expiredRequest := NewRequest(httptest.NewRequest(nethttp.MethodGet, "/download", nil).WithContext(expiredContext), nil, RequestConfig{})

    if true == isClientAbortWriteError(expiredRequest, errors.New("disk full")) {
        t.Fatal("expected a write failure under an expired application deadline to stay a server-side failure")
    }

    if false == isClientAbortWriteError(expiredRequest, syscall.EPIPE) {
        t.Fatal("expected a broken pipe to classify as the client's abort whatever the context carries")
    }

    causedContext, cancelCaused := context.WithCancelCause(context.Background())
    cancelCaused(errors.New("request budget spent"))
    causedRequest := NewRequest(httptest.NewRequest(nethttp.MethodGet, "/download", nil).WithContext(causedContext), nil, RequestConfig{})

    if true == isClientAbortWriteError(causedRequest, errors.New("disk full")) {
        t.Fatal("expected a write failure under an application cancellation with a cause to stay a server-side failure")
    }
}

func TestCloseResponseBodySafely_ContainsAPanickingClose(t *testing.T) {
    closeErr := closeResponseBodySafely(&panickingCloser{})
    if nil == closeErr {
        t.Fatal("expected the contained panic to answer as an error")
    }

    if false == strings.Contains(closeErr.Error(), "close panicked") {
        t.Fatalf("expected the error to name the contained panic, got %q", closeErr.Error())
    }
}

type panickingCloser struct{}

func (instance *panickingCloser) Close() error {
    panic("close died on the state the panic invalidated")
}

func TestWriteResponse_ADiscardedResponseReportsTheCommittedStatus(t *testing.T) {
    netRequest := httptest.NewRequest(nethttp.MethodGet, "http://example.com/stream", nil)
    melodyRequest := NewRequest(netRequest, nil, RequestConfig{})

    writer := newRecordingResponseWriter(httptest.NewRecorder())
    writer.WriteHeader(nethttp.StatusOK)
    _, _ = writer.Write([]byte("data: hello\n\n"))

    reported := writeResponse(
        sessionRuntime(),
        melodyRequest,
        writer,
        EmptyResponse(nethttp.StatusNoContent),
        nil,
        httpcontract.ForwardedHeadersPolicy{},
        httpcontract.SessionCookiePolicy{},
        0,
        nil,
    )

    if nethttp.StatusOK != reported.StatusCode() {
        t.Fatalf("expected the committed 200 reported to the access log, got %d", reported.StatusCode())
    }
}

func TestWriteResponse_AHijackedConnectionKeepsTheSubstituteStatus(t *testing.T) {
    netRequest := httptest.NewRequest(nethttp.MethodGet, "http://example.com/upgrade", nil)
    melodyRequest := NewRequest(netRequest, nil, RequestConfig{})

    writer := newRecordingResponseWriter(&hijackableResponseWriter{ResponseWriter: httptest.NewRecorder()})
    _, _, hijackErr := writer.Hijack()
    if nil != hijackErr {
        t.Fatalf("expected the hijack to succeed, got %v", hijackErr)
    }

    reported := writeResponse(
        sessionRuntime(),
        melodyRequest,
        writer,
        EmptyResponse(nethttp.StatusNoContent),
        nil,
        httpcontract.ForwardedHeadersPolicy{},
        httpcontract.SessionCookiePolicy{},
        0,
        nil,
    )

    if nethttp.StatusNoContent != reported.StatusCode() {
        t.Fatalf("expected the substitute kept for the statusless hijack, got %d", reported.StatusCode())
    }
}

type sessionPersistenceCaptureRecord struct {
    level   loggingcontract.Level
    message string
    context map[string]any
}

type sessionPersistenceCaptureLogger struct {
    entries []sessionPersistenceCaptureRecord
}

func (instance *sessionPersistenceCaptureLogger) Log(level loggingcontract.Level, message string, context loggingcontract.Context) {
    instance.entries = append(instance.entries, sessionPersistenceCaptureRecord{level: level, message: message, context: context})
}

func (instance *sessionPersistenceCaptureLogger) Debug(message string, context loggingcontract.Context) {
    instance.Log(loggingcontract.LevelDebug, message, context)
}

func (instance *sessionPersistenceCaptureLogger) Info(message string, context loggingcontract.Context) {
    instance.Log(loggingcontract.LevelInfo, message, context)
}

func (instance *sessionPersistenceCaptureLogger) Warning(message string, context loggingcontract.Context) {
    instance.Log(loggingcontract.LevelWarning, message, context)
}

func (instance *sessionPersistenceCaptureLogger) Error(message string, context loggingcontract.Context) {
    instance.Log(loggingcontract.LevelError, message, context)
}

func (instance *sessionPersistenceCaptureLogger) Emergency(message string, context loggingcontract.Context) {
    instance.Log(loggingcontract.LevelEmergency, message, context)
}

func (instance *sessionPersistenceCaptureLogger) Enabled(level loggingcontract.Level) bool {
    return true
}

func (instance *sessionPersistenceCaptureLogger) CauseChainDepth() int {
    return 8
}

var _ loggingcontract.Logger = (*sessionPersistenceCaptureLogger)(nil)

func writeResponseWithSessionOutcome(
    t *testing.T,
    logger loggingcontract.Logger,
    sessionManager contract.Manager,
    sessionInstance contract.Session,
) {
    t.Helper()

    serviceContainer := container.NewContainer(container.ContainerConfig{})
    scope := serviceContainer.NewScope()
    scope.MustOverrideProtectedInstance(logging.ServiceLogger, logger, container.OverrideOptions{})
    runtimeInstance := runtime.NewRequest(context.Background(), scope)

    netRequest := httptest.NewRequest(nethttp.MethodPost, "http://example.com/account/settings", nil)
    netRequest.RemoteAddr = "127.0.0.1:1234"
    netRequest.AddCookie(&nethttp.Cookie{Name: session.DefaultSessionCookieName, Value: sessionInstance.Id()})

    sessionRequest := NewRequest(netRequest, nil, RequestConfig{})
    sessionRequest.Attributes().Set(requestAttributeSession, sessionInstance)

    writeResponse(
        runtimeInstance,
        sessionRequest,
        httptest.NewRecorder(),
        TextResponse(nethttp.StatusOK, "handler body"),
        sessionManager,
        httpcontract.ForwardedHeadersPolicy{},
        httpcontract.SessionCookiePolicy{Path: "/"},
        0,
        nil,
    )
}

func TestWriteResponse_ADeletedSessionIsRecordedAtWarningWithTheRequestCoordinates(t *testing.T) {
    capture := &sessionPersistenceCaptureLogger{}

    writeResponseWithSessionOutcome(
        t,
        capture,
        &stubSessionManager{
            saveErr: exception.NewError(
                "session was deleted and cannot be saved again",
                map[string]any{"sessionReference": sessionIdLogReference("session-123")},
                session.ErrSessionDeleted,
            ),
        },
        &stubSession{id: "session-123", isModified: true},
    )

    if 1 != len(capture.entries) {
        t.Fatalf("expected exactly one record, got %d: %v", len(capture.entries), capture.entries)
    }

    record := capture.entries[0]

    if loggingcontract.LevelWarning != record.level {
        t.Fatalf("expected the session ending at warning, got %v", record.level)
    }

    if "session was deleted while the request was in flight" != record.message {
        t.Fatalf("unexpected message: %q", record.message)
    }

    if nil != record.context["sessionId"] {
        t.Fatalf("the raw session id must not reach the log, got %v", record.context["sessionId"])
    }

    for key, expected := range map[string]any{"sessionReference": sessionIdLogReference("session-123"), "method": nethttp.MethodPost, "path": "/account/settings"} {
        if expected != record.context[key] {
            t.Fatalf("expected %q to be %v, got %v in %v", key, expected, record.context[key], record.context)
        }
    }

    if _, hasRetiredKey := record.context["sessionRef"]; true == hasRetiredKey {
        t.Fatalf("expected the reference under sessionReference only, got %v", record.context)
    }
}

func TestWriteResponse_ASaveOutageStaysAtErrorAndNamesTheSessionAndTheRoute(t *testing.T) {
    capture := &sessionPersistenceCaptureLogger{}

    writeResponseWithSessionOutcome(
        t,
        capture,
        &stubSessionManager{saveErr: errors.New("redis: connection refused")},
        &stubSession{id: "session-456", isModified: true},
    )

    if 1 != len(capture.entries) {
        t.Fatalf("expected exactly one record, got %d: %v", len(capture.entries), capture.entries)
    }

    record := capture.entries[0]

    if loggingcontract.LevelError != record.level {
        t.Fatalf("expected a storage outage at error, got %v", record.level)
    }

    if "failed to save session" != record.message {
        t.Fatalf("unexpected message: %q", record.message)
    }

    if nil != record.context["sessionId"] {
        t.Fatalf("the raw session id must not reach the log, got %v", record.context["sessionId"])
    }

    for key, expected := range map[string]any{"sessionReference": sessionIdLogReference("session-456"), "method": nethttp.MethodPost, "path": "/account/settings"} {
        if expected != record.context[key] {
            t.Fatalf("expected %q to be %v, got %v in %v", key, expected, record.context[key], record.context)
        }
    }
}

func TestWriteResponse_ADeleteOutageStaysAtErrorAndNamesTheSessionAndTheRoute(t *testing.T) {
    capture := &sessionPersistenceCaptureLogger{}

    writeResponseWithSessionOutcome(
        t,
        capture,
        &stubSessionManager{deleteErr: errors.New("redis: connection refused")},
        &stubSession{id: "session-789", isCleared: true},
    )

    if 1 != len(capture.entries) {
        t.Fatalf("expected exactly one record, got %d: %v", len(capture.entries), capture.entries)
    }

    record := capture.entries[0]

    if loggingcontract.LevelError != record.level {
        t.Fatalf("expected a storage outage at error, got %v", record.level)
    }

    if "failed to delete session" != record.message {
        t.Fatalf("unexpected message: %q", record.message)
    }

    if nil != record.context["sessionId"] {
        t.Fatalf("the raw session id must not reach the log, got %v", record.context["sessionId"])
    }

    for key, expected := range map[string]any{"sessionReference": sessionIdLogReference("session-789"), "method": nethttp.MethodPost, "path": "/account/settings"} {
        if expected != record.context[key] {
            t.Fatalf("expected %q to be %v, got %v in %v", key, expected, record.context[key], record.context)
        }
    }
}

func TestRequestPathIsCanonical_RefusesFoldsAndAllowsTrailingSlash(t *testing.T) {
    canonicalPaths := []string{
        "/",
        "/login",
        "/admin",
        "/admin/",
        "/admin/secret",
        "/admin/secret/",
        "/admin//",
        "/.well-known/acme-challenge/token",
        "/assets/app.css",
        "/public /",
        "/a b/c",
    }

    for _, canonicalPath := range canonicalPaths {
        if false == requestPathIsCanonical(canonicalPath) {
            t.Fatalf("expected %q to be accepted as canonical", canonicalPath)
        }
    }

    foldedPaths := []string{
        "/admin/x/../../login",
        "/admin/..",
        "/admin/../login",
        "//admin/secret",
        "/a//b",
        "/admin/./x",
        "/./login",
        "/admin/.",
        "/../etc/passwd",
        "/public ",
        "/public\t",
        "/public\u00a0",
        "/ ",
        " /public",
        "\t/public",
        "\u00a0/public",
        " ",
    }

    for _, foldedPath := range foldedPaths {
        if true == requestPathIsCanonical(foldedPath) {
            t.Fatalf("expected %q to be refused as non-canonical", foldedPath)
        }
    }
}

func TestRequestPathIsCanonical_LeavesNonPathTargetsToTheRouter(t *testing.T) {
    for _, target := range []string{"*", "example.com:443", ""} {
        if false == requestPathIsCanonical(target) {
            t.Fatalf("expected non-path target %q to be left to the router", target)
        }
    }
}

func TestRequestPathIsCanonical_JudgesASlashLessPathAsTheMatchersReadIt(t *testing.T) {
    for _, foldedPath := range []string{"admin/../public", "admin/./x", "admin//x", "./admin", "admin ", "..", "../public"} {
        if true == requestPathIsCanonical(foldedPath) {
            t.Fatalf("expected slash-less path %q that folds to be refused", foldedPath)
        }
    }

    for _, canonicalPath := range []string{"admin", "admin/x", "admin/x/"} {
        if false == requestPathIsCanonical(canonicalPath) {
            t.Fatalf("expected slash-less canonical path %q to pass", canonicalPath)
        }
    }
}

func TestRequestPathAsRouted_KeepsAnEncodedSeparatorInsideItsSegmentAndDecodesTheRest(t *testing.T) {
    for escapedPath, routed := range map[string]string{
        "/":               "/",
        "/public":         "/public",
        "/public/":        "/public/",
        "/caf%C3%A9":      "/café",
        "/a%20b/c":        "/a b/c",
        "/a%25b":          "/a%b",
        "/public%2F":      "/public%2F",
        "/public%2f":      "/public%2F",
        "/admin%2Fusers":  "/admin%2Fusers",
        "/files/a%2Fb/c":  "/files/a%2Fb/c",
        "/public%252F":    "/public%2F",
        "/admin/users":    "/admin/users",
        "/a+b":            "/a+b",
        "/a%zz/b":         "/a%zz/b",
        "/a%2/b":          "/a%2/b",
        "*":               "*",
        "example.com:443": "example.com:443",
        "":                "",
    } {
        if routed != RequestPathAsRouted(escapedPath) {
            t.Fatalf("expected %q to be read as %q, got %q", escapedPath, routed, RequestPathAsRouted(escapedPath))
        }
    }
}

func TestRequestPathAsRouted_AgreesWithTheRoutersOwnSegments(t *testing.T) {
    for _, escapedPath := range []string{"/caf%C3%A9", "/a%20b/c", "/a+b", "/a%zz/b", "/files/a%2Fb/c", "/public%252F", "/x/%2E%2E/y", "/a%00b"} {
        routedSegments := strings.Split(RequestPathAsRouted(escapedPath), "/")
        routerSegments := splitRequestPath(escapedPath)

        if len(routedSegments) != len(routerSegments) {
            t.Fatalf("expected %q to have the router's %d segments, got %d: %q", escapedPath, len(routerSegments), len(routedSegments), routedSegments)
        }

        for index, routerSegment := range routerSegments {
            if strings.ReplaceAll(routerSegment, "/", "%2F") != routedSegments[index] {
                t.Fatalf("expected segment %d of %q to read %q as the router does, got %q", index, escapedPath, routerSegment, routedSegments[index])
            }
        }
    }
}

func TestMarkResponsePrivateForSessionCookie(t *testing.T) {
    for _, testCase := range []struct {
        name     string
        existing string
        expected string
    }{
        {"public becomes private keeping max-age", "public, max-age=3600", "max-age=3600, private"},
        {"absent becomes private", "", "private"},
        {"already private is left", "private, max-age=60", "private, max-age=60"},
        {"no-store is left, public dropped", "public, no-store", "no-store"},
    } {
        t.Run(testCase.name, func(t *testing.T) {
            response := NewResponse(nethttp.StatusOK, nil)
            if "" != testCase.existing {
                response.Headers().Set("Cache-Control", testCase.existing)
            }

            markResponsePrivateForSessionCookie(response)

            got := response.Headers().Get("Cache-Control")
            if testCase.expected != got {
                t.Fatalf("expected Cache-Control %q, got %q", testCase.expected, got)
            }

            lower := strings.ToLower(got)
            if true == strings.Contains(lower, "public") {
                t.Fatalf("a session-cookie response must never stay publicly cacheable, got %q", got)
            }
        })
    }
}

func TestMatchesHost_FoldsCase(t *testing.T) {
    if false == matchesHost("api.example.com", "API.Example.COM") {
        t.Fatalf("expected the host comparison to fold case, as the header definition requires")
    }
}

func TestMatchesHost_IgnoresThePortWhenTheRouteDeclaredNone(t *testing.T) {
    if false == matchesHost("api.example.com", "api.example.com:8443") {
        t.Fatalf("expected a route bound to a host to be reachable behind a non-default port")
    }
}

func TestMatchesHost_ComparesThePortWhenTheRouteDeclaredOne(t *testing.T) {
    if false == matchesHost("api.example.com:8443", "api.example.com:8443") {
        t.Fatalf("expected the declared port to match itself")
    }

    if true == matchesHost("api.example.com:8443", "api.example.com:9999") {
        t.Fatalf("expected a route that declares a port to discriminate on it")
    }

    if true == matchesHost("api.example.com:8443", "api.example.com") {
        t.Fatalf("expected a route that declares a port not to match a request without one")
    }
}

func TestMatchesHost_ReachesABracketedIpv6RouteBehindAPort(t *testing.T) {
    if false == matchesHost("[::1]", "[::1]:8080") {
        t.Fatalf("expected a route bound to a bracketed ipv6 literal to be reachable behind a port")
    }

    if false == matchesHost("[2001:db8::1]", "[2001:DB8::1]:8443") {
        t.Fatalf("expected the bracketed literal to fold case the way every other host does")
    }
}

func TestMatchesHost_ComparesThePortWhenTheBracketedRouteDeclaredOne(t *testing.T) {
    if false == matchesHost("[::1]:8080", "[::1]:8080") {
        t.Fatalf("expected the declared port of a bracketed route to match itself")
    }

    if true == matchesHost("[::1]:8080", "[::1]:9999") {
        t.Fatalf("expected a bracketed route that declares a port to discriminate on it")
    }

    if true == matchesHost("[::1]:8080", "[::1]") {
        t.Fatalf("expected a bracketed route that declares a port not to match a request without one")
    }
}

func TestMatchesHost_StillRefusesADifferentIpv6Host(t *testing.T) {
    if true == matchesHost("[::1]", "[::2]:8080") {
        t.Fatalf("expected a different ipv6 host to be refused")
    }

    if true == matchesHost("[::1]", "api.example.com:8080") {
        t.Fatalf("expected a name host to be refused by a route bound to an ipv6 literal")
    }
}

func TestMatchesHost_StillRefusesADifferentHost(t *testing.T) {
    if true == matchesHost("api.example.com", "evil.example.com") {
        t.Fatalf("expected a different host to be refused")
    }

    if true == matchesHost("api.example.com", "api.example.com.evil.test") {
        t.Fatalf("expected a suffix-extended host to be refused")
    }
}

func TestRequestPathIsRoutable_RefusesTheAsteriskForm(t *testing.T) {
    if true == requestPathIsRoutable("*") {
        t.Fatalf("expected the asterisk-form target not to be path-routed")
    }

    if false == requestPathIsRoutable("/admin") {
        t.Fatalf("expected an origin-form target to be path-routed")
    }

    if false == requestPathIsRoutable("") {
        t.Fatalf("expected an empty target to be path-routed as the root")
    }
}

func TestSplitRequestPath_KeepsAnEncodedSeparatorInsideItsSegment(t *testing.T) {
    segments := splitRequestPath("/admin%2Fusers")

    if 2 != len(segments) {
        t.Fatalf("expected the encoded separator not to split the path, got %v", segments)
    }

    if "admin/users" != segments[1] {
        t.Fatalf("expected the segment to be unescaped in place, got %q", segments[1])
    }
}

func TestSplitRequestPath_ReadsAnEmptyPathAsTheRoot(t *testing.T) {
    if false == slicesEqualForTest(splitRequestPath(""), splitRequestPath("/")) {
        t.Fatalf("expected an empty path to split exactly as the root does")
    }
}

func slicesEqualForTest(left []string, right []string) bool {
    if len(left) != len(right) {
        return false
    }

    for index := range left {
        if left[index] != right[index] {
            return false
        }
    }

    return true
}

type closeTrackingResponseBodyReader struct {
    reader *strings.Reader
    closed bool
}

func (instance *closeTrackingResponseBodyReader) Read(destination []byte) (int, error) {
    return instance.reader.Read(destination)
}

func (instance *closeTrackingResponseBodyReader) Close() error {
    instance.closed = true

    return nil
}

func TestWriteResponse_ClosesTheBodyItDiscardsForAnOutOfRangeStatus(t *testing.T) {
    bodyReader := &closeTrackingResponseBodyReader{reader: strings.NewReader("file bytes")}

    response := NewResponse(nethttp.StatusOK, nil)
    response.SetBodyReader(bodyReader)
    response.SetStatusCode(1200)

    request := NewRequest(httptest.NewRequest(nethttp.MethodGet, "/download", nil), nil, RequestConfig{})

    written := writeResponse(nil, request, httptest.NewRecorder(), response, nil, httpcontract.ForwardedHeadersPolicy{}, httpcontract.SessionCookiePolicy{}, 0, nil)

    if nethttp.StatusInternalServerError != written.StatusCode() {
        t.Fatalf("expected the rendered 500, got %d", written.StatusCode())
    }

    if false == bodyReader.closed {
        t.Fatal("expected the discarded response body to be closed")
    }
}

func TestMarkResponsePrivateForSessionCookie_KeepsEveryFieldLineAndQuotedList(t *testing.T) {
    t.Run("directives on a second field line survive", func(t *testing.T) {
        response := NewResponse(nethttp.StatusOK, nil)
        response.Headers().Add("Cache-Control", "public")
        response.Headers().Add("Cache-Control", "max-age=60")

        markResponsePrivateForSessionCookie(response)

        got := response.Headers().Get("Cache-Control")
        if false == strings.Contains(got, "max-age=60") {
            t.Fatalf("expected the second field line's directive to survive, got %q", got)
        }

        if true == strings.Contains(strings.ToLower(got), "public") {
            t.Fatalf("a session-cookie response must never stay publicly cacheable, got %q", got)
        }

        if false == strings.Contains(got, "private") {
            t.Fatalf("expected the response to be marked private, got %q", got)
        }
    })

    t.Run("a quoted field-name list is not cut", func(t *testing.T) {
        response := NewResponse(nethttp.StatusOK, nil)
        response.Headers().Set("Cache-Control", `no-cache="X-One, Public, X-Two", max-age=60`)

        markResponsePrivateForSessionCookie(response)

        got := response.Headers().Get("Cache-Control")
        if false == strings.Contains(got, `no-cache="X-One, Public, X-Two"`) {
            t.Fatalf("expected the quoted field-name list to survive whole, got %q", got)
        }
    })
}

func TestWriteResponse_AnEarlyHintLeavesTheReturnedResponseToBeWritten(t *testing.T) {
    server := httptest.NewServer(nethttp.HandlerFunc(func(rawWriter nethttp.ResponseWriter, rawRequest *nethttp.Request) {
        writer := newRecordingResponseWriter(rawWriter)
        writer.WriteHeader(nethttp.StatusEarlyHints)

        writeResponse(
            newTestRuntime(),
            NewRequest(rawRequest, nil, RequestConfig{}),
            writer,
            EmptyResponse(nethttp.StatusCreated),
            nil,
            httpcontract.ForwardedHeadersPolicy{
                TrustForwardedHeaders: false,
                TrustedProxies:        []string{},
            },
            httpcontract.SessionCookiePolicy{
                Path:     "/",
                Domain:   "",
                SameSite: nethttp.SameSiteLaxMode,
            },
            0,
            nil,
        )
    }))
    defer server.Close()

    response, getErr := nethttp.Get(server.URL)
    if nil != getErr {
        t.Fatalf("expected the request to succeed, got %v", getErr)
    }
    _ = response.Body.Close()

    if nethttp.StatusCreated != response.StatusCode {
        t.Fatalf("expected the returned 201 after the early hint, got %d", response.StatusCode)
    }
}

func TestWriteResponse_AClearedSessionTheRequestDoesNotNameIsHandedToTheManagersSave(t *testing.T) {
    netRequest := httptest.NewRequest(nethttp.MethodPost, "http://example.com/logout", nil)
    netRequest.AddCookie(&nethttp.Cookie{Name: session.DefaultSessionCookieName, Value: "fedcba9876543210fedcba9876543210"})

    sessionManager := &stubSessionManager{}
    writer := httptest.NewRecorder()

    sessionRequest := NewRequest(netRequest, nil, RequestConfig{})
    sessionRequest.Attributes().Set(requestAttributeSession, &stubSession{id: "0123456789abcdef0123456789abcdef", isCleared: true})

    writeResponse(
        sessionRuntime(),
        sessionRequest,
        writer,
        EmptyResponse(nethttp.StatusOK),
        sessionManager,
        httpcontract.ForwardedHeadersPolicy{},
        httpcontract.SessionCookiePolicy{Path: "/"},
        0,
        nil,
    )

    if 0 != sessionManager.deleteCalled || 1 != sessionManager.saveCalled {
        t.Fatalf("expected the manager's save to decide the removal, got %d deletes and %d saves", sessionManager.deleteCalled, sessionManager.saveCalled)
    }

    cookies := writer.Result().Cookies()
    if 1 != len(cookies) || -1 != cookies[0].MaxAge {
        t.Fatalf("expected the session cookie expired all the same, got %v", cookies)
    }
}

func TestWriteResponse_AClearedSessionTheManagerMintedAndNeverStoredOpensNoPersistence(t *testing.T) {
    mintingManager := session.NewManager(session.NewInMemoryStorage(session.InMemoryStorageConfig{}), session.ManagerConfig{Ttl: bound.Of(30 * time.Minute)})
    mintedSession, newErr := mintingManager.NewSession(sessionRuntime())
    if nil != newErr {
        t.Fatalf("new session: %v", newErr)
    }

    mintedSession.Clear()

    sessionManager := &stubSessionManager{}
    sessionRequest := NewRequest(httptest.NewRequest(nethttp.MethodPost, "http://example.com/logout", nil), nil, RequestConfig{})
    sessionRequest.Attributes().Set(requestAttributeSession, mintedSession)

    writeResponse(
        sessionRuntime(),
        sessionRequest,
        httptest.NewRecorder(),
        EmptyResponse(nethttp.StatusOK),
        sessionManager,
        httpcontract.ForwardedHeadersPolicy{},
        httpcontract.SessionCookiePolicy{Path: "/"},
        0,
        nil,
    )

    if 0 != sessionManager.saveCalled || 0 != sessionManager.deleteCalled || 0 != sessionManager.timeoutAsked {
        t.Fatalf("expected no storage call and no persistence bound for a session never stored, got %d saves, %d deletes and %d bound reads", sessionManager.saveCalled, sessionManager.deleteCalled, sessionManager.timeoutAsked)
    }
}

func TestWriteResponse_AFailedRemovalOfAClearedSessionTheRequestDoesNotNameAnswersTheFailure(t *testing.T) {
    for name, testCase := range map[string]struct {
        saveErr error
        status  int
    }{
        "failure": {saveErr: errors.New("delete refused"), status: nethttp.StatusInternalServerError},
        "outage":  {saveErr: exception.MarkInfrastructureFailure(errors.New("connection refused")), status: nethttp.StatusServiceUnavailable},
    } {
        netRequest := httptest.NewRequest(nethttp.MethodPost, "http://example.com/logout", nil)
        netRequest.AddCookie(&nethttp.Cookie{Name: session.DefaultSessionCookieName, Value: "fedcba9876543210fedcba9876543210"})

        sessionRequest := NewRequest(netRequest, nil, RequestConfig{})
        sessionRequest.Attributes().Set(requestAttributeSession, &stubSession{id: "0123456789abcdef0123456789abcdef", isCleared: true})

        var persistErr error
        if registerErr := OnSessionPersisted(sessionRequest, func(err error) error {
            persistErr = err

            return nil
        }); nil != registerErr {
            t.Fatalf("%s: register: %v", name, registerErr)
        }

        writer := httptest.NewRecorder()
        writeResponse(
            sessionRuntime(),
            sessionRequest,
            writer,
            EmptyResponse(nethttp.StatusOK),
            &stubSessionManager{saveErr: testCase.saveErr},
            httpcontract.ForwardedHeadersPolicy{},
            httpcontract.SessionCookiePolicy{Path: "/"},
            0,
            nil,
        )

        if testCase.status != writer.Code || false == errors.Is(persistErr, testCase.saveErr) {
            t.Fatalf("%s: expected %d and the removal's failure handed to the callback, got %d and %v", name, testCase.status, writer.Code, persistErr)
        }

        cookies := writer.Result().Cookies()
        if 1 != len(cookies) || -1 != cookies[0].MaxAge {
            t.Fatalf("%s: expected the session cookie expired all the same, got %v", name, cookies)
        }
    }
}

type deleteCountingSessionStorage struct {
    inner   *session.InMemoryStorage
    deletes int
}

func (instance *deleteCountingSessionStorage) Load(runtimeInstance containercontract.Runtime, sessionId string, options contract.LoadOptions) (contract.LoadResult, error) {
    return instance.inner.Load(runtimeInstance, sessionId, options)
}

func (instance *deleteCountingSessionStorage) Save(runtimeInstance containercontract.Runtime, sessionId string, data map[string]any, ttl bound.Duration, options contract.SaveOptions) error {
    return instance.inner.Save(runtimeInstance, sessionId, data, ttl, options)
}

func (instance *deleteCountingSessionStorage) Delete(runtimeInstance containercontract.Runtime, sessionId string, options contract.DeleteOptions) error {
    instance.deletes++

    return instance.inner.Delete(runtimeInstance, sessionId, options)
}

func (instance *deleteCountingSessionStorage) CloseWithContext(closeContext context.Context) error {
    return instance.inner.CloseWithContext(context.Background())
}

func serveALogout(t *testing.T, storage *deleteCountingSessionStorage, cookieValue string) *httptest.ResponseRecorder {
    t.Helper()

    serviceContainer := newHttpTestContainerWithSessionStorage(storage)

    router := NewRouter()
    router.Handle(
        "/logout",
        func(runtimeInstance containercontract.Runtime, writer nethttp.ResponseWriter, request httpcontract.Request) (httpcontract.Response, error) {
            sessionInstance, _ := RequestSession(request)
            sessionInstance.Clear()

            return EmptyResponse(nethttp.StatusNoContent), nil
        },
        RouteOptions{Methods: []string{nethttp.MethodPost}},
    )

    request := httptest.NewRequest(nethttp.MethodPost, "/logout", nil)
    request.AddCookie(&nethttp.Cookie{Name: session.DefaultSessionCookieName, Value: cookieValue})

    recorder := httptest.NewRecorder()
    NewKernel(router, KernelConfig{}).ServeHttp(serviceContainer).ServeHTTP(recorder, request)

    return recorder
}

func TestKernel_ALogoutWhoseCookieNamesNoStoredSessionDeletesNothing(t *testing.T) {
    storage := &deleteCountingSessionStorage{inner: session.NewInMemoryStorage(session.InMemoryStorageConfig{})}

    recorder := serveALogout(t, storage, "0123456789abcdef0123456789abcdef")

    if 0 != storage.deletes {
        t.Fatalf("expected no removal for an invented cookie, got %d", storage.deletes)
    }

    cookies := recorder.Result().Cookies()
    if 1 != len(cookies) || -1 != cookies[0].MaxAge {
        t.Fatalf("expected the cookie expired, got %v", cookies)
    }
}

func TestKernel_ALogoutWhoseCookieNamesAStoredSessionDeletesIt(t *testing.T) {
    storage := &deleteCountingSessionStorage{inner: session.NewInMemoryStorage(session.InMemoryStorageConfig{})}

    storedId := "0123456789abcdef0123456789abcdef"
    if saveErr := storage.inner.Save(sessionRuntime(), storedId, map[string]any{"userId": "u-1"}, bound.Of(time.Minute), contract.SaveOptions{}); nil != saveErr {
        t.Fatalf("unexpected error seeding the session: %v", saveErr)
    }

    serveALogout(t, storage, storedId)

    if 1 != storage.deletes {
        t.Fatalf("expected the stored session removed once, got %d", storage.deletes)
    }

    if loadResult, _ := storage.inner.Load(sessionRuntime(), storedId, contract.LoadOptions{}); true == loadResult.Found {
        t.Fatalf("expected the stored session gone")
    }
}

func sessionCookieWrittenOverPlainHttp(t *testing.T, sameSite nethttp.SameSite, secure httpcontract.SessionCookieSecurePolicy) *nethttp.Cookie {
    t.Helper()

    netRequest := httptest.NewRequest(nethttp.MethodGet, "http://example.com/", nil)
    netRequest.RemoteAddr = "127.0.0.1:1234"

    writer := httptest.NewRecorder()

    sessionRequest := NewRequest(netRequest, nil, RequestConfig{})
    sessionRequest.Attributes().Set(requestAttributeSession, &stubSession{id: "0123456789abcdef0123456789abcdef", isModified: true})

    writeResponse(
        newTestRuntime(),
        sessionRequest,
        writer,
        EmptyResponse(nethttp.StatusOK),
        &stubSessionManager{},
        httpcontract.ForwardedHeadersPolicy{TrustedProxies: []string{}},
        httpcontract.SessionCookiePolicy{Path: "/", SameSite: sameSite, Secure: secure},
        0,
        nil,
    )

    cookies := writer.Result().Cookies()
    if 1 != len(cookies) {
        t.Fatalf("expected one set-cookie, got %d", len(cookies))
    }

    return cookies[0]
}

func TestWriteResponse_ASameSiteNoneSessionCookieIsSecureOverPlainHttpUnderFromScheme(t *testing.T) {
    if cookie := sessionCookieWrittenOverPlainHttp(t, nethttp.SameSiteNoneMode, httpcontract.SessionCookieSecureFromScheme); false == cookie.Secure {
        t.Fatalf("expected a SameSite=None session cookie written Secure, got %+v", cookie)
    }
}

func TestWriteResponse_ALaxSessionCookieOverPlainHttpIsNotSecure(t *testing.T) {
    if cookie := sessionCookieWrittenOverPlainHttp(t, nethttp.SameSiteLaxMode, httpcontract.SessionCookieSecureFromScheme); true == cookie.Secure {
        t.Fatalf("expected a Lax session cookie over plain http not Secure, got %+v", cookie)
    }
}

func TestMarkResponsePrivateForSessionCookie_AnUnbalancedQuoteInCacheControlIsReplacedByNoStorePrivate(t *testing.T) {
    for _, cacheControl := range []string{`no-cache="set-cookie`, `no-store, x="open`, `max-age=60, x="open`} {
        response := EmptyResponse(nethttp.StatusOK)
        response.Headers().Set("Cache-Control", cacheControl)

        markResponsePrivateForSessionCookie(response)

        if "no-store, private" != response.Headers().Get("Cache-Control") {
            t.Fatalf("expected %q replaced by no-store, private, got %q", cacheControl, response.Headers().Get("Cache-Control"))
        }
    }
}

func TestMarkResponsePrivateForSessionCookie_ABalancedQuoteKeepsItsMembers(t *testing.T) {
    response := EmptyResponse(nethttp.StatusOK)
    response.Headers().Set("Cache-Control", `no-cache="set-cookie, a\"b", max-age=0`)

    markResponsePrivateForSessionCookie(response)

    if `no-cache="set-cookie, a\"b", max-age=0, private` != response.Headers().Get("Cache-Control") {
        t.Fatalf("expected the members kept and private appended, got %q", response.Headers().Get("Cache-Control"))
    }
}

func TestControllerHandler_SignatureRefusalsCarryTheSignature(t *testing.T) {
    t.Run("first argument", func(t *testing.T) {
        defer func() {
            panicErr, isPanicErr := recover().(*exception.Error)
            if false == isPanicErr {
                t.Fatalf("expected an exception error")
            }

            if "func(string) (*http.Response, error)" != panicErr.Context()["type"] {
                t.Fatalf("expected the refusal to carry the signature, got %v", panicErr.Context())
            }
        }()

        _ = ControllerHandler(func(value string) (*Response, error) { return EmptyResponse(200), nil })
    })

    t.Run("result count", func(t *testing.T) {
        defer func() {
            panicErr, isPanicErr := recover().(*exception.Error)
            if false == isPanicErr {
                t.Fatalf("expected an exception error")
            }

            if "func(contract.Request) *http.Response" != panicErr.Context()["type"] || 1 != panicErr.Context()["resultCount"] {
                t.Fatalf("expected the refusal to carry the signature and the count, got %v", panicErr.Context())
            }
        }()

        _ = ControllerHandler(func(request httpcontract.Request) *Response { return EmptyResponse(200) })
    })

    signatureCases := map[string]struct {
        controller any
        signature  string
        countKey   string
        count      int
    }{
        "argument count": {controller: func() (*Response, error) { return EmptyResponse(200), nil }, signature: "func() (*http.Response, error)", countKey: "argumentCount", count: 0},
        "first result":   {controller: func(request httpcontract.Request) (string, error) { return "", nil }, signature: "func(contract.Request) (string, error)"},
        "second result":  {controller: func(request httpcontract.Request) (*Response, string) { return EmptyResponse(200), "" }, signature: "func(contract.Request) (*http.Response, string)"},
    }

    for name, signatureCase := range signatureCases {
        t.Run(name, func(t *testing.T) {
            defer func() {
                panicErr, isPanicErr := recover().(*exception.Error)
                if false == isPanicErr {
                    t.Fatalf("expected an exception error")
                }

                if signatureCase.signature != panicErr.Context()["type"] {
                    t.Fatalf("expected the refusal to carry the signature, got %v", panicErr.Context())
                }

                if "" != signatureCase.countKey && signatureCase.count != panicErr.Context()[signatureCase.countKey] {
                    t.Fatalf("expected the refusal to count under %s, got %v", signatureCase.countKey, panicErr.Context())
                }
            }()

            _ = ControllerHandler(signatureCase.controller)
        })
    }
}

type cyclicClosingBody struct{}

func (instance *cyclicClosingBody) Read(buffer []byte) (int, error) {
    return 0, io.EOF
}

func (instance *cyclicClosingBody) Close() error {
    return newCyclicChainError()
}

func TestIsClientAbortWriteError_ReturnsOnACyclicChain(t *testing.T) {
    request := NewRequest(httptest.NewRequest(nethttp.MethodGet, "/download", nil), nil, RequestConfig{})

    assertReturnsOnACyclicChain(t, func() {
        if true == isClientAbortWriteError(request, newCyclicChainError()) {
            t.Error("expected a cyclic chain not to read as a client abort")
        }
    })
}

func TestCloseDiscardedResponseBody_ReturnsOnACyclicChain(t *testing.T) {
    response := TextResponse(nethttp.StatusOK, "discarded")
    response.SetBodyReader(&cyclicClosingBody{})

    assertReturnsOnACyclicChain(t, func() {
        closeDiscardedResponseBody(response, logging.NewNopLogger())
    })
}

func TestWriteResponse_AnUnmarkedCyclicChainFromTheSessionSaveIsAnsweredWithAnInternalServerError(t *testing.T) {
    netRequest := httptest.NewRequest(nethttp.MethodGet, "http://example.com/", nil)
    netRequest.RemoteAddr = "127.0.0.1:1234"

    melodyRequest := NewRequest(netRequest, nil, RequestConfig{})
    writer := httptest.NewRecorder()

    assertReturnsOnACyclicChain(t, func() {
        melodyRequest.Attributes().Set(requestAttributeSession, &stubSession{id: "session-123", isModified: true})

        writeResponse(
            sessionRuntime(),
            melodyRequest,
            writer,
            TextResponse(nethttp.StatusOK, "welcome"),
            &stubSessionManager{saveErr: newCyclicChainError()},
            httpcontract.ForwardedHeadersPolicy{},
            httpcontract.SessionCookiePolicy{Path: "/"},
            0,
            nil,
        )
    })

    if nethttp.StatusInternalServerError != writer.Result().StatusCode {
        t.Fatalf("expected 500, got %d", writer.Result().StatusCode)
    }
}

func TestWriteResponse_AnInformationalStatusIsAnsweredAsTheRenderedInternalServerError(t *testing.T) {
    melodyRequest := NewRequest(httptest.NewRequest(nethttp.MethodGet, "http://example.com/", nil), nil, RequestConfig{})

    body := &closeTrackingReader{}
    response := &Response{statusCode: nethttp.StatusEarlyHints, headers: make(nethttp.Header), bodyReader: body}
    response.Headers().Add("Set-Cookie", "leaked=1")

    writer := httptest.NewRecorder()
    written := writeResponse(nil, melodyRequest, writer, response, nil, httpcontract.ForwardedHeadersPolicy{}, httpcontract.SessionCookiePolicy{}, 0, nil)

    if nethttp.StatusInternalServerError != writer.Code || nethttp.StatusInternalServerError != written.StatusCode() {
        t.Fatalf("expected the rendered 500 written and answered, got %d and %d", writer.Code, written.StatusCode())
    }

    if "" != writer.Header().Get("Set-Cookie") || false == body.closed.Load() {
        t.Fatalf("expected the refused response's cookie dropped and its body closed, got %v, closed %v", writer.Header(), body.closed.Load())
    }
}

func TestKernel_AResponseObjectWithSwitchingProtocolsIsAnsweredAsTheRendered500(t *testing.T) {
    melodyRequest := NewRequest(httptest.NewRequest(nethttp.MethodGet, "http://example.com/", nil), nil, RequestConfig{})

    recordingLogger := &recordsCaptureLogger{}
    serviceContainer := container.NewContainer(container.ContainerConfig{})
    scope := serviceContainer.NewScope()
    scope.MustOverrideProtectedInstance(logging.ServiceLogger, recordingLogger, container.OverrideOptions{})
    runtimeInstance := runtime.NewRequest(context.Background(), scope)

    body := &closeTrackingReader{}
    response := &Response{statusCode: nethttp.StatusSwitchingProtocols, headers: make(nethttp.Header), bodyReader: body}

    writer := httptest.NewRecorder()
    written := writeResponse(runtimeInstance, melodyRequest, writer, response, nil, httpcontract.ForwardedHeadersPolicy{}, httpcontract.SessionCookiePolicy{}, 0, nil)

    if nethttp.StatusInternalServerError != writer.Code || nethttp.StatusInternalServerError != written.StatusCode() {
        t.Fatalf("expected the rendered 500 written and answered, got %d and %d", writer.Code, written.StatusCode())
    }

    if false == body.closed.Load() {
        t.Fatal("expected the refused response's body closed")
    }

    for _, record := range recordingLogger.failureRecords() {
        if loggingcontract.LevelError == record.level && true == strings.Contains(record.message, "not a final status") && nethttp.StatusSwitchingProtocols == record.context["statusCode"] {
            return
        }
    }

    t.Fatalf("expected an error record naming status 101, got %+v", recordingLogger.failureRecords())
}

type persistencePlantedKey struct{}

func writeResponseUnderRequestContext(
    t *testing.T,
    requestContext context.Context,
    sessionManager contract.Manager,
    sessionInstance contract.Session,
    writer nethttp.ResponseWriter,
) httpcontract.Response {
    t.Helper()

    serviceContainer := container.NewContainer(container.ContainerConfig{})
    scope := serviceContainer.NewScope()
    scope.MustOverrideProtectedInstance(logging.ServiceLogger, logging.NewNopLogger(), container.OverrideOptions{})
    runtimeInstance := runtime.NewRequest(requestContext, scope)

    netRequest := httptest.NewRequest(nethttp.MethodPost, "http://example.com/account", nil).WithContext(requestContext)
    netRequest.AddCookie(&nethttp.Cookie{Name: session.DefaultSessionCookieName, Value: sessionInstance.Id()})

    sessionRequest := NewRequest(netRequest, nil, RequestConfig{})
    sessionRequest.Attributes().Set(requestAttributeSession, sessionInstance)

    return writeResponse(
        runtimeInstance,
        sessionRequest,
        writer,
        TextResponse(nethttp.StatusOK, "handler body"),
        sessionManager,
        httpcontract.ForwardedHeadersPolicy{},
        httpcontract.SessionCookiePolicy{Path: "/"},
        0,
        nil,
    )
}

func cancelledRequestContext() context.Context {
    requestContext, cancel := context.WithCancel(context.WithValue(context.Background(), persistencePlantedKey{}, "planted"))
    cancel()

    return requestContext
}

func TestWriteResponse_PersistsUnderAContextTheRequestsCancellationDoesNotReach(t *testing.T) {
    sessionManager := &stubSessionManager{}

    writeResponseUnderRequestContext(t, cancelledRequestContext(), sessionManager, &stubSession{id: "session-1", isModified: true}, httptest.NewRecorder())

    if 1 != sessionManager.saveCalled || nil == sessionManager.saveContext {
        t.Fatalf("expected one save, got %d", sessionManager.saveCalled)
    }

    if "planted" != sessionManager.saveContext.Value(persistencePlantedKey{}) {
        t.Fatalf("expected the persistence context to keep the request's values")
    }

    if 0 >= sessionManager.saveDeadline || 5*time.Second < sessionManager.saveDeadline {
        t.Fatalf("expected a deadline within 5s, got %s", sessionManager.saveDeadline)
    }
}

func TestWriteResponse_PersistsUnderTheRuntimesContextOverTheNetRequests(t *testing.T) {
    sessionManager := &stubSessionManager{}
    sessionInstance := &stubSession{id: "session-1", isModified: true}

    serviceContainer := container.NewContainer(container.ContainerConfig{})
    scope := serviceContainer.NewScope()
    scope.MustOverrideProtectedInstance(logging.ServiceLogger, logging.NewNopLogger(), container.OverrideOptions{})
    runtimeInstance := runtime.NewRequest(context.WithValue(context.Background(), persistencePlantedKey{}, "planted"), scope)

    netRequest := httptest.NewRequest(nethttp.MethodPost, "http://example.com/account", nil)
    netRequest.AddCookie(&nethttp.Cookie{Name: session.DefaultSessionCookieName, Value: sessionInstance.Id()})

    sessionRequest := NewRequest(netRequest, nil, RequestConfig{})
    sessionRequest.Attributes().Set(requestAttributeSession, sessionInstance)

    writeResponse(runtimeInstance, sessionRequest, httptest.NewRecorder(), TextResponse(nethttp.StatusOK, "handler body"), sessionManager, httpcontract.ForwardedHeadersPolicy{}, httpcontract.SessionCookiePolicy{Path: "/"}, 0, nil)

    if 1 != sessionManager.saveCalled || "planted" != sessionManager.saveContext.Value(persistencePlantedKey{}) {
        t.Fatalf("expected one save under the runtime's context, got %d", sessionManager.saveCalled)
    }
}

func TestWriteResponse_DeletesUnderAContextTheRequestsCancellationDoesNotReach(t *testing.T) {
    sessionManager := &stubSessionManager{}

    writeResponseUnderRequestContext(t, cancelledRequestContext(), sessionManager, &stubSession{id: "session-1", isCleared: true}, httptest.NewRecorder())

    if 1 != sessionManager.deleteCalled || nil == sessionManager.deleteContext {
        t.Fatalf("expected one delete, got %d", sessionManager.deleteCalled)
    }

    if "planted" != sessionManager.deleteContext.Value(persistencePlantedKey{}) {
        t.Fatalf("expected the persistence context to keep the request's values")
    }

    if _, hasDeadline := sessionManager.deleteContext.Deadline(); false == hasDeadline {
        t.Fatalf("expected the delete bounded by the storage timeout")
    }
}

type errorAtCallContextManager struct {
    stubSessionManager
    errAtCall error
}

func (instance *errorAtCallContextManager) SaveSession(runtimeInstance containercontract.Runtime, sessionInstance contract.Session) error {
    ctx := runtimeInstance.Context()
    instance.errAtCall = ctx.Err()

    return instance.stubSessionManager.SaveSession(runtimeInstance, sessionInstance)
}

func TestWriteResponse_ThePersistenceContextIsLiveAtTheCall(t *testing.T) {
    sessionManager := &errorAtCallContextManager{}

    writeResponseUnderRequestContext(t, cancelledRequestContext(), sessionManager, &stubSession{id: "session-1", isModified: true}, httptest.NewRecorder())

    if 1 != sessionManager.saveCalled || nil != sessionManager.errAtCall {
        t.Fatalf("expected the save called under a live context, got %d calls and %v", sessionManager.saveCalled, sessionManager.errAtCall)
    }
}

func TestWriteResponse_AnUnlimitedStorageTimeoutSetsNoDeadline(t *testing.T) {
    sessionManager := &stubSessionManager{storageTimeout: bound.UnlimitedDuration()}

    writeResponseUnderRequestContext(t, context.Background(), sessionManager, &stubSession{id: "session-1", isModified: true}, httptest.NewRecorder())

    if _, hasDeadline := sessionManager.saveContext.Deadline(); true == hasDeadline || nil != sessionManager.saveContext.Err() {
        t.Fatalf("expected no deadline and a live context under an unlimited bound")
    }
}

func TestWriteResponse_AnAbsentBoundPersistsUnderTheDefault(t *testing.T) {
    sessionManager := &stubSessionManager{}

    writeResponseUnderRequestContext(t, context.Background(), sessionManager, &stubSession{id: "session-1", isModified: true}, httptest.NewRecorder())

    if 4*time.Second > sessionManager.saveDeadline || 5*time.Second < sessionManager.saveDeadline {
        t.Fatalf("expected the deadline about 5s away, got %s", sessionManager.saveDeadline)
    }
}

func TestWriteResponse_ADeclaredBoundIsTheDeadline(t *testing.T) {
    sessionManager := &stubSessionManager{storageTimeout: bound.Of(2 * time.Second)}

    writeResponseUnderRequestContext(t, context.Background(), sessionManager, &stubSession{id: "session-1", isModified: true}, httptest.NewRecorder())

    if time.Second > sessionManager.saveDeadline || 2*time.Second < sessionManager.saveDeadline {
        t.Fatalf("expected the deadline about 2s away, got %s", sessionManager.saveDeadline)
    }
}

func TestWriteResponse_ABoundTheRuleRefusesFailsThePersistence(t *testing.T) {
    sessionManager := &stubSessionManager{storageTimeout: bound.Of(time.Microsecond)}
    writer := httptest.NewRecorder()

    writeResponseUnderRequestContext(t, context.Background(), sessionManager, &stubSession{id: "session-1", isModified: true}, writer)

    if 0 != sessionManager.saveCalled {
        t.Fatalf("expected a refused bound never to reach the manager's save")
    }

    if nethttp.StatusInternalServerError != writer.Code || "" != writer.Header().Get("Retry-After") || 0 != len(writer.Result().Cookies()) {
        t.Fatalf("expected the failed persistence answered 500 without Retry-After or a cookie, got %d", writer.Code)
    }

    deleteManager := &stubSessionManager{storageTimeout: bound.Of(time.Microsecond)}
    deleteWriter := httptest.NewRecorder()
    writeResponseUnderRequestContext(t, context.Background(), deleteManager, &stubSession{id: "session-1", isCleared: true}, deleteWriter)

    if 0 != deleteManager.deleteCalled {
        t.Fatalf("expected a refused bound never to reach the manager's delete")
    }

    if cookies := deleteWriter.Result().Cookies(); nethttp.StatusInternalServerError != deleteWriter.Code || 1 != len(cookies) || 0 <= cookies[0].MaxAge {
        t.Fatalf("expected the failed delete answered 500 with the expiring cookie, got %d %v", deleteWriter.Code, cookies)
    }
}

type bodyObservingWriter struct {
    *httptest.ResponseRecorder
    sessionManager *stubSessionManager
    observed       bool
    errAtWrite     error
}

func (instance *bodyObservingWriter) Write(body []byte) (int, error) {
    if false == instance.observed && nil != instance.sessionManager.saveContext {
        instance.observed = true
        instance.errAtWrite = instance.sessionManager.saveContext.Err()
    }

    return instance.ResponseRecorder.Write(body)
}

func TestWriteResponse_ThePersistenceTimerIsReleasedBeforeTheBodyIsWritten(t *testing.T) {
    sessionManager := &stubSessionManager{}
    writer := &bodyObservingWriter{ResponseRecorder: httptest.NewRecorder(), sessionManager: sessionManager}

    writeResponseUnderRequestContext(t, context.Background(), sessionManager, &stubSession{id: "session-1", isModified: true}, writer)

    if false == writer.observed || false == errors.Is(writer.errAtWrite, context.Canceled) {
        t.Fatalf("expected the persistence context released before the body write, got %v", writer.errAtWrite)
    }
}

func TestWriteResponse_APanickingDoorLeavesNoPersistenceTimerArmed(t *testing.T) {
    for _, row := range []struct {
        name            string
        sessionManager  *stubSessionManager
        sessionInstance *stubSession
    }{
        {"save", &stubSessionManager{storageTimeout: bound.Of(time.Hour), savePanic: "save panicked"}, &stubSession{id: "session-1", isModified: true}},
        {"delete", &stubSessionManager{storageTimeout: bound.Of(time.Hour), deletePanic: "delete panicked"}, &stubSession{id: "session-1", isCleared: true}},
    } {
        t.Run(row.name, func(t *testing.T) {
            func() {
                defer func() { _ = recover() }()

                writeResponseUnderRequestContext(t, context.Background(), row.sessionManager, row.sessionInstance, httptest.NewRecorder())
            }()

            persistenceContext := row.sessionManager.saveContext
            if nil == persistenceContext {
                persistenceContext = row.sessionManager.deleteContext
            }

            if nil == persistenceContext || false == errors.Is(persistenceContext.Err(), context.Canceled) {
                t.Fatalf("expected the persistence context released through the panic, got %v", persistenceContext)
            }
        })
    }
}

func TestWriteResponse_AnUnmodifiedSessionBuildsNoPersistenceContext(t *testing.T) {
    sessionManager := &stubSessionManager{}

    writeResponseUnderRequestContext(t, context.Background(), sessionManager, &stubSession{id: "session-1"}, httptest.NewRecorder())

    if 0 != sessionManager.timeoutAsked || 0 != sessionManager.saveCalled || 0 != sessionManager.deleteCalled {
        t.Fatalf("expected an unmodified session never to ask for the persistence bound, asked %d times", sessionManager.timeoutAsked)
    }

    writeResponseUnderRequestContext(t, context.Background(), sessionManager, &stubSession{id: "session-1", isModified: true}, httptest.NewRecorder())

    if 1 != sessionManager.timeoutAsked {
        t.Fatalf("expected a modified session to ask for the persistence bound once, asked %d times", sessionManager.timeoutAsked)
    }
}

func TestWriteResponse_ASaveOutageAnswersTheKernelsRetryAfter(t *testing.T) {
    sessionRequest := NewRequest(httptest.NewRequest(nethttp.MethodGet, "http://example.com/", nil), nil, RequestConfig{})
    sessionRequest.Attributes().Set(requestAttributeSession, &stubSession{id: "session-1", isModified: true})

    writer := httptest.NewRecorder()
    writeResponse(
        sessionRuntime(),
        sessionRequest,
        writer,
        TextResponse(nethttp.StatusOK, "welcome"),
        &stubSessionManager{saveErr: exception.MarkInfrastructureFailure(errors.New("storage outage"))},
        httpcontract.ForwardedHeadersPolicy{},
        httpcontract.SessionCookiePolicy{Path: "/"},
        42*time.Second,
        nil,
    )

    if nethttp.StatusServiceUnavailable != writer.Code || "42" != writer.Header().Get("Retry-After") {
        t.Fatalf("expected 503 with the kernel's Retry-After, got %d and %q", writer.Code, writer.Header().Get("Retry-After"))
    }
}

func writeResponseRecorded(
    t *testing.T,
    sessionManager contract.Manager,
    sessionInstance contract.Session,
    writer nethttp.ResponseWriter,
) (httpcontract.Response, *errorContextRecordingLogger) {
    t.Helper()

    recordingLogger := &errorContextRecordingLogger{}
    serviceContainer := container.NewContainer(container.ContainerConfig{})
    scope := serviceContainer.NewScope()
    scope.MustOverrideProtectedInstance(logging.ServiceLogger, recordingLogger, container.OverrideOptions{})
    runtimeInstance := runtime.NewRequest(context.Background(), scope)

    netRequest := httptest.NewRequest(nethttp.MethodPost, "http://example.com/account", nil)
    netRequest.AddCookie(&nethttp.Cookie{Name: session.DefaultSessionCookieName, Value: sessionInstance.Id()})

    sessionRequest := NewRequest(netRequest, nil, RequestConfig{})
    sessionRequest.Attributes().Set(requestAttributeSession, sessionInstance)

    response := writeResponse(
        runtimeInstance,
        sessionRequest,
        writer,
        TextResponse(nethttp.StatusOK, "handler body"),
        sessionManager,
        httpcontract.ForwardedHeadersPolicy{},
        httpcontract.SessionCookiePolicy{Path: "/"},
        7*time.Second,
        nil,
    )

    return response, recordingLogger
}

func TestWriteResponse_AFailedSaveFreesTheReservedPlaceUnderTheSameBudgetAndReleasesIt(t *testing.T) {
    sessionScope := container.NewContainer(container.ContainerConfig{}).NewScope()
    sessionRuntime := runtime.NewRequest(context.Background(), sessionScope)
    realManager := session.NewManager(session.NewInMemoryStorage(session.InMemoryStorageConfig{}), session.ManagerConfig{Ttl: bound.Of(30 * time.Minute)})

    storedSession, newErr := realManager.NewSession(sessionRuntime)
    if nil != newErr {
        t.Fatalf("new session: %v", newErr)
    }

    storedSession.Set("account", "a")
    if saveErr := realManager.SaveSession(sessionRuntime, storedSession); nil != saveErr {
        t.Fatalf("save session: %v", saveErr)
    }

    rotatedSession, rotateErr := realManager.RegenerateSession(sessionRuntime, storedSession)
    if nil != rotateErr || false == session.HoldsReservedPlace(rotatedSession) {
        t.Fatalf("expected a rotated session holding a reserved place, got %v", rotateErr)
    }

    sessionManager := &stubSessionManager{saveErr: errors.New("session id is invalid in save session"), storageTimeout: bound.Of(time.Minute)}
    writeResponseRecorded(t, sessionManager, rotatedSession, httptest.NewRecorder())

    if 1 != sessionManager.deleteCalled || sessionManager.saveContext != sessionManager.deleteContext {
        t.Fatalf("expected the delete under the save's context, got %d deletes", sessionManager.deleteCalled)
    }

    if nil == sessionManager.saveContext.Err() {
        t.Fatalf("expected the persistence context released once the response was written")
    }
}

func TestWriteResponse_ASaveRefusedForAReasonThatIsNoOutageAnswers500WithoutRetryAfter(t *testing.T) {
    writer := httptest.NewRecorder()
    _, recordingLogger := writeResponseRecorded(t, &stubSessionManager{saveErr: errors.New("session id is invalid in save session")}, &stubSession{id: "session-1", isModified: true}, writer)

    if nethttp.StatusInternalServerError != writer.Code || "" != writer.Header().Get("Retry-After") || 0 != len(writer.Result().Cookies()) {
        t.Fatalf("expected 500 without Retry-After or a cookie, got %d %q %v", writer.Code, writer.Header().Get("Retry-After"), writer.Result().Cookies())
    }

    if _, recorded := recordingLogger.errorContextFor("failed to save session"); false == recorded {
        t.Fatalf("expected the failed save recorded at error")
    }
}

func TestWriteResponse_ASessionPersistenceFailureAnswersTheNegotiatedErrorEnvelope(t *testing.T) {
    for name, testCase := range map[string]struct {
        sessionManager  *stubSessionManager
        sessionInstance *stubSession
        status          int
    }{
        "save failure":   {sessionManager: &stubSessionManager{saveErr: errors.New("session id is invalid in save session")}, sessionInstance: &stubSession{id: "session-1", isModified: true}, status: nethttp.StatusInternalServerError},
        "save outage":    {sessionManager: &stubSessionManager{saveErr: exception.MarkInfrastructureFailure(errors.New("connection refused"))}, sessionInstance: &stubSession{id: "session-1", isModified: true}, status: nethttp.StatusServiceUnavailable},
        "delete failure": {sessionManager: &stubSessionManager{deleteErr: errors.New("delete refused")}, sessionInstance: &stubSession{id: "session-1", isCleared: true}, status: nethttp.StatusInternalServerError},
        "delete outage":  {sessionManager: &stubSessionManager{deleteErr: exception.MarkInfrastructureFailure(errors.New("connection refused"))}, sessionInstance: &stubSession{id: "session-1", isCleared: true}, status: nethttp.StatusServiceUnavailable},
    } {
        netRequest := httptest.NewRequest(nethttp.MethodPost, "http://example.com/account", nil)
        netRequest.Header.Set("Accept", "application/json")
        netRequest.AddCookie(&nethttp.Cookie{Name: session.DefaultSessionCookieName, Value: testCase.sessionInstance.Id()})

        sessionRequest := NewRequest(netRequest, nil, RequestConfig{})
        sessionRequest.Attributes().Set(requestAttributeSession, testCase.sessionInstance)

        writer := httptest.NewRecorder()
        writeResponse(
            sessionRuntime(),
            sessionRequest,
            writer,
            TextResponse(nethttp.StatusOK, "handler body"),
            testCase.sessionManager,
            httpcontract.ForwardedHeadersPolicy{},
            httpcontract.SessionCookiePolicy{Path: "/"},
            7*time.Second,
            nil,
        )

        if testCase.status != writer.Code || false == strings.Contains(writer.Header().Get("Content-Type"), "json") || false == strings.Contains(writer.Body.String(), "\"error\"") {
            t.Fatalf("%s: expected the negotiated %d envelope, got %d %q %q", name, testCase.status, writer.Code, writer.Header().Get("Content-Type"), writer.Body.String())
        }
    }
}

func TestWriteResponse_ASaveCutByTheStorageBoundIs503EvenUnmarked(t *testing.T) {
    sessionManager := &hangingSessionManager{stubSessionManager: stubSessionManager{storageTimeout: bound.Of(20 * time.Millisecond)}}
    writer := httptest.NewRecorder()

    _, recordingLogger := writeResponseRecorded(t, sessionManager, &stubSession{id: "session-1", isModified: true}, writer)

    if nethttp.StatusServiceUnavailable != writer.Code || "7" != writer.Header().Get("Retry-After") {
        t.Fatalf("expected the cut save answered 503 with the kernel's Retry-After, got %d %q", writer.Code, writer.Header().Get("Retry-After"))
    }

    recordContext, recorded := recordingLogger.errorContextFor("failed to save session")
    if false == recorded || session.StorageTimeoutRule().Name != recordContext["bound"] {
        t.Fatalf("expected the record to name the bound, got %v", recordContext)
    }
}

func TestWriteResponse_ADeleteOutageAnswers503WithRetryAfter(t *testing.T) {
    writer := httptest.NewRecorder()
    sessionManager := &stubSessionManager{deleteErr: exception.MarkInfrastructureFailure(errors.New("connection refused"))}

    _, recordingLogger := writeResponseRecorded(t, sessionManager, &stubSession{id: "session-1", isCleared: true}, writer)

    if nethttp.StatusServiceUnavailable != writer.Code || "7" != writer.Header().Get("Retry-After") {
        t.Fatalf("expected the delete outage answered 503 with Retry-After, got %d %q", writer.Code, writer.Header().Get("Retry-After"))
    }

    if cookies := writer.Result().Cookies(); 0 != len(cookies) {
        t.Fatalf("expected the cookie kept on the 503, got %v", cookies)
    }

    if "handler body" == writer.Body.String() {
        t.Fatalf("expected the handler's response replaced")
    }

    if _, recorded := recordingLogger.errorContextFor("failed to delete session"); false == recorded {
        t.Fatalf("expected the failed delete recorded at error")
    }
}

func TestWriteResponse_ADeleteCutByTheStorageBoundIs503EvenUnmarkedAndNamesTheBound(t *testing.T) {
    sessionManager := &hangingSessionManager{stubSessionManager: stubSessionManager{storageTimeout: bound.Of(20 * time.Millisecond)}}
    writer := httptest.NewRecorder()

    _, recordingLogger := writeResponseRecorded(t, sessionManager, &stubSession{id: "session-1", isCleared: true}, writer)

    if nethttp.StatusServiceUnavailable != writer.Code || 0 != len(writer.Result().Cookies()) {
        t.Fatalf("expected the cut delete answered 503 keeping the cookie, got %d %v", writer.Code, writer.Result().Cookies())
    }

    recordContext, recorded := recordingLogger.errorContextFor("failed to delete session")
    if false == recorded || session.StorageTimeoutRule().Name != recordContext["bound"] {
        t.Fatalf("expected the record to name the bound, got %v", recordContext)
    }
}

func TestWriteResponse_ADeleteFailureThatIsNoOutageAnswers500AndExpiresTheCookie(t *testing.T) {
    writer := httptest.NewRecorder()
    _, _ = writeResponseRecorded(t, &stubSessionManager{deleteErr: errors.New("session id is invalid")}, &stubSession{id: "session-1", isCleared: true}, writer)

    cookies := writer.Result().Cookies()
    if nethttp.StatusInternalServerError != writer.Code || "" != writer.Header().Get("Retry-After") || 1 != len(cookies) || 0 <= cookies[0].MaxAge {
        t.Fatalf("expected 500 with the expiring cookie and no Retry-After, got %d %q %v", writer.Code, writer.Header().Get("Retry-After"), cookies)
    }
}

func TestWriteResponse_ADeleteOutageOnACommittedResponseKeepsItsStatus(t *testing.T) {
    committed := newRecordingResponseWriter(httptest.NewRecorder())
    committed.WriteHeader(nethttp.StatusOK)

    response, recordingLogger := writeResponseRecorded(t, &stubSessionManager{deleteErr: exception.MarkInfrastructureFailure(errors.New("connection refused"))}, &stubSession{id: "session-1", isCleared: true}, committed)

    if nethttp.StatusOK != response.StatusCode() {
        t.Fatalf("expected the committed response kept, got %d", response.StatusCode())
    }

    if _, recorded := recordingLogger.errorContextFor("failed to delete session"); false == recorded {
        t.Fatalf("expected the failed delete still recorded")
    }
}

func TestWriteResponse_ADeleteOutageOnAHijackedConnectionKeepsTheHandlersResponse(t *testing.T) {
    response, _ := writeResponseRecorded(t, &stubSessionManager{deleteErr: exception.MarkInfrastructureFailure(errors.New("connection refused"))}, &stubSession{id: "session-1", isCleared: true}, &hijackedHeadersWriter{ResponseRecorder: httptest.NewRecorder()})

    if nethttp.StatusOK != response.StatusCode() {
        t.Fatalf("expected the handler's response kept on a committed connection, got %d", response.StatusCode())
    }
}

func TestWriteResponse_ThePersistenceRuntimeKeepsTheRequestsScopeAndKind(t *testing.T) {
    netRequest := httptest.NewRequest(nethttp.MethodGet, "http://example.com/", nil)
    netRequest.RemoteAddr = "127.0.0.1:1234"
    melodyRequest := NewRequest(netRequest, nil, RequestConfig{})
    melodyRequest.Attributes().Set(requestAttributeSession, &stubSession{id: "session-123", isModified: true})

    requestScope := container.NewContainer(container.ContainerConfig{}).NewScope()
    requestRuntime := runtime.NewRequest(netRequest.Context(), requestScope)
    sessionManager := &stubSessionManager{}

    writeResponse(
        requestRuntime,
        melodyRequest,
        httptest.NewRecorder(),
        TextResponse(nethttp.StatusOK, "body"),
        sessionManager,
        httpcontract.ForwardedHeadersPolicy{},
        httpcontract.SessionCookiePolicy{Path: "/"},
        0,
        nil,
    )

    if 1 != sessionManager.saveCalled || nil == sessionManager.saveRuntime {
        t.Fatalf("expected the session saved once")
    }

    if containercontract.KindRequest != sessionManager.saveRuntime.Kind() || requestScope != sessionManager.saveRuntime.Scope() {
        t.Fatalf("expected the save under the request's scope and kind, got %s", sessionManager.saveRuntime.Kind())
    }
}

func TestWriteResponse_AnAbsentRuntimeRefusesThePersistenceWithoutAPanic(t *testing.T) {
    netRequest := httptest.NewRequest(nethttp.MethodGet, "http://example.com/", nil)
    netRequest.RemoteAddr = "127.0.0.1:1234"
    melodyRequest := NewRequest(netRequest, nil, RequestConfig{})
    melodyRequest.Attributes().Set(requestAttributeSession, &stubSession{id: "session-123", isModified: true})

    sessionManager := &stubSessionManager{}
    writer := httptest.NewRecorder()

    writeResponse(nil, melodyRequest, writer, TextResponse(nethttp.StatusOK, "body"), sessionManager, httpcontract.ForwardedHeadersPolicy{}, httpcontract.SessionCookiePolicy{Path: "/"}, 0, nil)

    if 0 != sessionManager.saveCalled || nethttp.StatusInternalServerError != writer.Result().StatusCode {
        t.Fatalf("expected no save and a 500 under an absent runtime, got %d saves and %d", sessionManager.saveCalled, writer.Result().StatusCode)
    }
}

func TestWriteResponse_ARefusedStorageTimeoutIsNotNamedTheBoundUnderAnExpiredRequest(t *testing.T) {
    netRequest := httptest.NewRequest(nethttp.MethodGet, "http://example.com/", nil)
    netRequest.RemoteAddr = "127.0.0.1:1234"
    melodyRequest := NewRequest(netRequest, nil, RequestConfig{})
    melodyRequest.Attributes().Set(requestAttributeSession, &stubSession{id: "session-123", isModified: true})

    expiredContext, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
    defer cancel()

    sessionManager := &stubSessionManager{storageTimeout: bound.Of(time.Microsecond)}
    writer := httptest.NewRecorder()

    writeResponse(runtime.NewRequest(expiredContext, container.NewContainer(container.ContainerConfig{}).NewScope()), melodyRequest, writer, TextResponse(nethttp.StatusOK, "body"), sessionManager, httpcontract.ForwardedHeadersPolicy{}, httpcontract.SessionCookiePolicy{Path: "/"}, 0, nil)

    if 0 != sessionManager.saveCalled || nethttp.StatusInternalServerError != writer.Result().StatusCode {
        t.Fatalf("expected the refused bound answered 500 with no save, got %d saves and %d", sessionManager.saveCalled, writer.Result().StatusCode)
    }
}

func (instance *deleteCountingSessionStorage) Touch(runtimeInstance containercontract.Runtime, sessionId string, ttl bound.Duration, options contract.TouchOptions) (bool, error) {
    return instance.inner.Touch(runtimeInstance, sessionId, ttl, options)
}

func (instance *deleteCountingSessionStorage) Shorten(runtimeInstance containercontract.Runtime, sessionId string, ttl bound.Duration, options contract.ShortenOptions) (bool, error) {
    return instance.inner.Shorten(runtimeInstance, sessionId, ttl, options)
}

func (instance *deleteCountingSessionStorage) Admit(runtimeInstance containercontract.Runtime, sessionId string, account string, options contract.AdmitOptions) (contract.AdmitResult, error) {
    return instance.inner.Admit(runtimeInstance, sessionId, account, options)
}

type touchCallCountingSessionManager struct {
    contract.Manager
    touchCalls int64
}

func (instance *touchCallCountingSessionManager) TouchSession(runtimeInstance containercontract.Runtime, sessionInstance contract.Session) (bool, error) {
    atomic.AddInt64(&instance.touchCalls, 1)

    return instance.Manager.TouchSession(runtimeInstance, sessionInstance)
}

func TestKernel_ARequestWithoutTheCookieNeverAsksTheManagerToTouch(t *testing.T) {
    sessionManager, _ := newTouchCountingSessionManager(t, nil)
    countingManager := &touchCallCountingSessionManager{Manager: sessionManager}

    serveOverSessionManager(t, countingManager, "/page", false)

    if 0 != atomic.LoadInt64(&countingManager.touchCalls) {
        t.Fatalf("expected no touch asked for a session no cookie named, got %d", countingManager.touchCalls)
    }
}

func writeResponseOverSessionManager(t *testing.T, sessionManager contract.Manager, sessionInstance contract.Session, cookieNamesSession bool) *nethttp.Cookie {
    t.Helper()

    netRequest := httptest.NewRequest(nethttp.MethodGet, "http://example.com/", nil)
    if true == cookieNamesSession {
        netRequest.AddCookie(&nethttp.Cookie{Name: resolveSessionCookieName(httpcontract.SessionCookiePolicy{}), Value: sessionInstance.Id()})
    }

    melodyRequest := NewRequest(netRequest, nil, RequestConfig{})
    melodyRequest.Attributes().Set(requestAttributeSession, sessionInstance)

    writer := httptest.NewRecorder()

    writeResponse(sessionRuntime(), melodyRequest, writer, EmptyResponse(nethttp.StatusOK), sessionManager, httpcontract.ForwardedHeadersPolicy{}, httpcontract.SessionCookiePolicy{}, 0, nil)

    cookies := writer.Result().Cookies()
    if 1 != len(cookies) {
        return nil
    }

    return cookies[0]
}

func newSessionTtlManager(sliding bool) *session.Manager {
    return session.NewManager(session.NewInMemoryStorage(session.InMemoryStorageConfig{}), session.ManagerConfig{
        Ttl:           bound.Of(time.Hour),
        MaxSessionTtl: bound.UnlimitedDuration(),
        SlidingExpiry: sliding,
    })
}

func TestWriteResponse_ASessionWithItsOwnTtlCarriesItAsTheCookiesMaxAge(t *testing.T) {
    sessionManager := newSessionTtlManager(false)

    sessionInstance, _ := sessionManager.NewSession(sessionRuntime())
    if setErr := sessionManager.SetSessionTtl(sessionInstance, bound.Of(48*time.Hour)); nil != setErr {
        t.Fatalf("unexpected set error: %v", setErr)
    }

    cookie := writeResponseOverSessionManager(t, sessionManager, sessionInstance, false)
    if nil == cookie || 48*3600 != cookie.MaxAge {
        t.Fatalf("expected the cookie's Max-Age at 172800, got %+v", cookie)
    }
}

func TestWriteResponse_ASessionOnTheManagersTtlCarriesNoMaxAge(t *testing.T) {
    sessionManager := newSessionTtlManager(false)

    sessionInstance, _ := sessionManager.NewSession(sessionRuntime())
    sessionInstance.Set("userId", "u-1")

    cookie := writeResponseOverSessionManager(t, sessionManager, sessionInstance, false)
    if nil == cookie || 0 != cookie.MaxAge {
        t.Fatalf("expected a browser-session cookie without Max-Age, got %+v", cookie)
    }
}

func TestWriteResponse_AnUnlimitedOwnTtlCarriesTheCookieCeiling(t *testing.T) {
    sessionManager := newSessionTtlManager(false)

    sessionInstance, _ := sessionManager.NewSession(sessionRuntime())
    _ = sessionManager.SetSessionTtl(sessionInstance, bound.UnlimitedDuration())

    cookie := writeResponseOverSessionManager(t, sessionManager, sessionInstance, false)
    if nil == cookie || int(SessionCookieMaxAgeCeiling/time.Second) != cookie.MaxAge {
        t.Fatalf("expected the cookie's Max-Age at the ceiling, got %+v", cookie)
    }
}

func newClockedSessionTtlManager(frozenClock *clock.FrozenClock) *session.Manager {
    return session.NewManager(session.NewInMemoryStorage(session.InMemoryStorageConfig{Clock: frozenClock}), session.ManagerConfig{
        Ttl:           bound.Of(time.Hour),
        Clock:         frozenClock,
        MaxSessionTtl: bound.UnlimitedDuration(),
        SlidingExpiry: true,
    })
}

func TestWriteResponse_ATouchedSessionWithItsOwnTtlRenewsTheCookiesMaxAge(t *testing.T) {
    frozenClock := clock.NewFrozenClock(time.Date(2026, time.March, 1, 12, 0, 0, 0, time.UTC))
    sessionManager := newClockedSessionTtlManager(frozenClock)

    minted, _ := sessionManager.NewSession(sessionRuntime())
    _ = sessionManager.SetSessionTtl(minted, bound.Of(48*time.Hour))
    if saveErr := sessionManager.SaveSession(sessionRuntime(), minted); nil != saveErr {
        t.Fatalf("unexpected save error: %v", saveErr)
    }

    frozenClock.Advance(time.Hour)
    loaded, _ := sessionManager.Session(sessionRuntime(), minted.Id())

    cookie := writeResponseOverSessionManager(t, sessionManager, loaded, true)
    if nil == cookie || minted.Id() != cookie.Value || 48*3600 != cookie.MaxAge {
        t.Fatalf("expected the touched session's cookie renewed at 172800, got %+v", cookie)
    }

    onTheManagers, _ := sessionManager.NewSession(sessionRuntime())
    onTheManagers.Set("userId", "u-1")
    _ = sessionManager.SaveSession(sessionRuntime(), onTheManagers)
    frozenClock.Advance(40 * time.Minute)
    reloaded, _ := sessionManager.Session(sessionRuntime(), onTheManagers.Id())

    if renewed := writeResponseOverSessionManager(t, sessionManager, reloaded, true); nil != renewed {
        t.Fatalf("expected no cookie renewed for a session on the manager's ttl, got %+v", renewed)
    }
}

func TestWriteResponse_ATouchThatWroteNothingRenewsNoCookieAndKeepsTheResponseCacheable(t *testing.T) {
    frozenClock := clock.NewFrozenClock(time.Date(2026, time.March, 1, 12, 0, 0, 0, time.UTC))
    sessionManager := newClockedSessionTtlManager(frozenClock)

    minted, _ := sessionManager.NewSession(sessionRuntime())
    _ = sessionManager.SetSessionTtl(minted, bound.Of(48*time.Hour))
    if saveErr := sessionManager.SaveSession(sessionRuntime(), minted); nil != saveErr {
        t.Fatalf("unexpected save error: %v", saveErr)
    }

    frozenClock.Advance(time.Minute)
    loaded, _ := sessionManager.Session(sessionRuntime(), minted.Id())

    netRequest := httptest.NewRequest(nethttp.MethodGet, "http://example.com/", nil)
    netRequest.AddCookie(&nethttp.Cookie{Name: resolveSessionCookieName(httpcontract.SessionCookiePolicy{}), Value: loaded.Id()})
    melodyRequest := NewRequest(netRequest, nil, RequestConfig{})
    melodyRequest.Attributes().Set(requestAttributeSession, loaded)
    writer := httptest.NewRecorder()

    writeResponse(sessionRuntime(), melodyRequest, writer, EmptyResponse(nethttp.StatusOK), sessionManager, httpcontract.ForwardedHeadersPolicy{}, httpcontract.SessionCookiePolicy{}, 0, nil)

    if cookies := writer.Result().Cookies(); 0 != len(cookies) {
        t.Fatalf("expected no cookie when the touch moved nothing, got %+v", cookies)
    }

    if cacheControl := writer.Result().Header.Get("Cache-Control"); "" != cacheControl {
        t.Fatalf("expected the response left cacheable when the touch moved nothing, got %q", cacheControl)
    }
}

func TestWriteResponse_ATouchOnACommittedResponseSetsNoCookieOnIt(t *testing.T) {
    frozenClock := clock.NewFrozenClock(time.Date(2026, time.March, 1, 12, 0, 0, 0, time.UTC))
    sessionManager := newClockedSessionTtlManager(frozenClock)

    minted, _ := sessionManager.NewSession(sessionRuntime())
    _ = sessionManager.SetSessionTtl(minted, bound.Of(48*time.Hour))
    if saveErr := sessionManager.SaveSession(sessionRuntime(), minted); nil != saveErr {
        t.Fatalf("unexpected save error: %v", saveErr)
    }

    frozenClock.Advance(time.Hour)
    loaded, _ := sessionManager.Session(sessionRuntime(), minted.Id())

    netRequest := httptest.NewRequest(nethttp.MethodGet, "http://example.com/", nil)
    netRequest.AddCookie(&nethttp.Cookie{Name: resolveSessionCookieName(httpcontract.SessionCookiePolicy{}), Value: loaded.Id()})
    melodyRequest := NewRequest(netRequest, nil, RequestConfig{})
    melodyRequest.Attributes().Set(requestAttributeSession, loaded)

    response := writeResponse(sessionRuntime(), melodyRequest, &hijackedHeadersWriter{ResponseRecorder: httptest.NewRecorder()}, EmptyResponse(nethttp.StatusOK), sessionManager, httpcontract.ForwardedHeadersPolicy{}, httpcontract.SessionCookiePolicy{}, 0, nil)

    if setCookie := response.Headers().Values("Set-Cookie"); 0 != len(setCookie) {
        t.Fatalf("expected no cookie set on a response already committed, got %v", setCookie)
    }
}

func TestWriteResponse_AShortOwnTtlKeepsItsCookieAliveUnderARequestEveryMinuteAndAStreamEnd(t *testing.T) {
    frozenClock := clock.NewFrozenClock(time.Date(2026, time.March, 1, 12, 0, 0, 0, time.UTC))
    sessionManager := session.NewManager(session.NewInMemoryStorage(session.InMemoryStorageConfig{Clock: frozenClock}), session.ManagerConfig{
        Ttl:           bound.Of(time.Hour),
        Clock:         frozenClock,
        MaxSessionTtl: bound.UnlimitedDuration(),
        SlidingExpiry: true,
        TouchInterval: bound.Of(30 * time.Minute),
    })

    minted, _ := sessionManager.NewSession(sessionRuntime())
    _ = sessionManager.SetSessionTtl(minted, bound.Of(20*time.Minute))
    if saveErr := sessionManager.SaveSession(sessionRuntime(), minted); nil != saveErr {
        t.Fatalf("unexpected save error: %v", saveErr)
    }

    cookieExpiry := frozenClock.Now().Add(20 * time.Minute)

    for minute := 1; minute <= 40; minute++ {
        frozenClock.Advance(time.Minute)

        if false == frozenClock.Now().Before(cookieExpiry) {
            t.Fatalf("expected the cookie alive at minute %d, it lapsed at %s", minute, cookieExpiry.Format(time.TimeOnly))
        }

        loaded, loadErr := sessionManager.Session(sessionRuntime(), minted.Id())
        if nil != loadErr || nil == loaded {
            t.Fatalf("expected the entry stored at minute %d, got %v", minute, loadErr)
        }

        netRequest := httptest.NewRequest(nethttp.MethodGet, "http://example.com/", nil)
        netRequest.AddCookie(&nethttp.Cookie{Name: resolveSessionCookieName(httpcontract.SessionCookiePolicy{}), Value: loaded.Id()})
        melodyRequest := NewRequest(netRequest, nil, RequestConfig{})
        melodyRequest.Attributes().Set(requestAttributeSession, loaded)

        if 11 == minute {
            writeResponse(sessionRuntime(), melodyRequest, &hijackedHeadersWriter{ResponseRecorder: httptest.NewRecorder()}, EmptyResponse(nethttp.StatusOK), sessionManager, httpcontract.ForwardedHeadersPolicy{}, httpcontract.SessionCookiePolicy{}, 0, nil)

            continue
        }

        writer := httptest.NewRecorder()
        writeResponse(sessionRuntime(), melodyRequest, writer, EmptyResponse(nethttp.StatusOK), sessionManager, httpcontract.ForwardedHeadersPolicy{}, httpcontract.SessionCookiePolicy{}, 0, nil)

        for _, cookie := range writer.Result().Cookies() {
            if loaded.Id() == cookie.Value && 0 < cookie.MaxAge {
                cookieExpiry = frozenClock.Now().Add(time.Duration(cookie.MaxAge) * time.Second)
            }
        }
    }
}

func TestWriteResponse_AnOwnTtlPastTheCeilingCarriesTheCeiling(t *testing.T) {
    sessionManager := newSessionTtlManager(false)

    sessionInstance, _ := sessionManager.NewSession(sessionRuntime())
    _ = sessionManager.SetSessionTtl(sessionInstance, bound.Of(SessionCookieMaxAgeCeiling+24*time.Hour))

    cookie := writeResponseOverSessionManager(t, sessionManager, sessionInstance, false)
    if nil == cookie || int(SessionCookieMaxAgeCeiling/time.Second) != cookie.MaxAge {
        t.Fatalf("expected the cookie's Max-Age capped at the ceiling, got %+v", cookie)
    }
}

func TestWriteResponse_AnOwnTtlCookieCarriesWhatIsLeftOfTheAbsoluteLifetime(t *testing.T) {
    frozenClock := clock.NewFrozenClock(time.Date(2026, time.March, 1, 12, 0, 0, 0, time.UTC))
    storage := session.NewInMemoryStorage(session.InMemoryStorageConfig{Clock: frozenClock})
    sessionManager := session.NewManager(storage, session.ManagerConfig{Ttl: bound.Of(time.Hour), Clock: frozenClock, MaxSessionTtl: bound.Of(720 * time.Hour), AbsoluteLifetime: bound.Of(720 * time.Hour)})

    signedIn, mintErr := sessionManager.NewSession(newTestRuntime())
    if nil != mintErr {
        t.Fatalf("unexpected mint error: %v", mintErr)
    }

    if ttlErr := sessionManager.SetSessionTtl(signedIn, bound.Of(720*time.Hour)); nil != ttlErr {
        t.Fatalf("unexpected ttl error: %v", ttlErr)
    }

    if admitErr := sessionManager.AdmitSession(newTestRuntime(), signedIn, "account-1"); nil != admitErr {
        t.Fatalf("unexpected admit error: %v", admitErr)
    }

    frozenClock.Advance(29 * 24 * time.Hour)

    router := NewRouter()
    router.Handle(
        "/page",
        func(runtimeInstance containercontract.Runtime, writer nethttp.ResponseWriter, request httpcontract.Request) (httpcontract.Response, error) {
            sessionInstance, sessionReadErr := RequestSession(request)
            if nil != sessionReadErr {
                return nil, sessionReadErr
            }

            sessionInstance.Set("cart", "one line")

            return TextResponse(nethttp.StatusOK, "ok"), nil
        },
        RouteOptions{Methods: []string{nethttp.MethodGet}},
    )

    handler := NewKernel(router, KernelConfig{}).ServeHttp(newHttpTestContainerWithSessionManager(sessionManager))

    request := httptest.NewRequest(nethttp.MethodGet, "/page", nil)
    request.AddCookie(&nethttp.Cookie{Name: session.DefaultSessionCookieName, Value: signedIn.Id()})

    recorder := httptest.NewRecorder()
    handler.ServeHTTP(recorder, request)

    cookies := recorder.Result().Cookies()
    if 1 != len(cookies) || signedIn.Id() != cookies[0].Value || 86400 != cookies[0].MaxAge {
        t.Fatalf("expected the cookie to carry the day left of the absolute lifetime, got %+v", cookies)
    }
}

func rotatedSessionOfACappedStorage(t *testing.T) (*session.Manager, contract.Session) {
    t.Helper()

    manager := session.NewManager(session.NewInMemoryStorage(session.InMemoryStorageConfig{MaxSessions: bound.Of(1)}), session.ManagerConfig{OwnsStorage: true})

    stored, newErr := manager.NewSession(sessionRuntime())
    if nil != newErr {
        t.Fatalf("unexpected new session error: %v", newErr)
    }

    stored.Set("user", "signed-in")
    if saveErr := manager.SaveSession(sessionRuntime(), stored); nil != saveErr {
        t.Fatalf("unexpected save error: %v", saveErr)
    }

    rotated, rotateErr := manager.RegenerateSession(sessionRuntime(), stored)
    if nil != rotateErr {
        t.Fatalf("unexpected rotation error: %v", rotateErr)
    }

    return manager, rotated
}

func requireVisitorAdmitted(t *testing.T, manager *session.Manager) {
    t.Helper()

    visitor, newErr := manager.NewSession(sessionRuntime())
    if nil != newErr {
        t.Fatalf("unexpected new session error: %v", newErr)
    }

    visitor.Set("visit", true)
    if saveErr := manager.SaveSession(sessionRuntime(), visitor); nil != saveErr {
        t.Fatalf("expected the visitor admitted once the reserved place was freed, got %v", saveErr)
    }
}

func TestWriteResponse_AClearedRotationTheRequestDoesNotNameFreesThePlaceReservedForIt(t *testing.T) {
    manager, rotated := rotatedSessionOfACappedStorage(t)
    rotated.Clear()

    sessionRequest := NewRequest(httptest.NewRequest(nethttp.MethodPost, "http://example.com/login", nil), nil, RequestConfig{})
    sessionRequest.Attributes().Set(requestAttributeSession, rotated)

    writeResponse(sessionRuntime(), sessionRequest, httptest.NewRecorder(), EmptyResponse(nethttp.StatusOK), manager, httpcontract.ForwardedHeadersPolicy{}, httpcontract.SessionCookiePolicy{Path: "/"}, 0, nil)

    requireVisitorAdmitted(t, manager)
}

func TestWriteResponse_ARotationTheDiscardedResponseCannotAdvertiseFreesThePlaceReservedForIt(t *testing.T) {
    manager, rotated := rotatedSessionOfACappedStorage(t)

    sessionRequest := NewRequest(httptest.NewRequest(nethttp.MethodGet, "http://example.com/events", nil), nil, RequestConfig{})
    sessionRequest.Attributes().Set(requestAttributeSession, rotated)

    writer := newRecordingResponseWriter(httptest.NewRecorder())
    writer.WriteHeader(nethttp.StatusOK)

    writeResponse(sessionRuntime(), sessionRequest, writer, EmptyResponse(nethttp.StatusOK), manager, httpcontract.ForwardedHeadersPolicy{}, httpcontract.SessionCookiePolicy{Path: "/"}, 0, nil)

    requireVisitorAdmitted(t, manager)
}

type saveFailingSessionStorage struct {
    *session.InMemoryStorage
    failSave bool
}

func (instance *saveFailingSessionStorage) Save(runtimeInstance containercontract.Runtime, sessionId string, data map[string]any, ttl bound.Duration, options contract.SaveOptions) error {
    if true == instance.failSave {
        return errors.New("save refused")
    }

    return instance.InMemoryStorage.Save(runtimeInstance, sessionId, data, ttl, options)
}

func TestWriteResponse_ARotationWhoseSaveFailsFreesThePlaceReservedForIt(t *testing.T) {
    storage := &saveFailingSessionStorage{InMemoryStorage: session.NewInMemoryStorage(session.InMemoryStorageConfig{MaxSessions: bound.Of(1)})}
    manager := session.NewManager(storage, session.ManagerConfig{OwnsStorage: true})

    stored, newErr := manager.NewSession(sessionRuntime())
    if nil != newErr {
        t.Fatalf("unexpected new session error: %v", newErr)
    }

    stored.Set("user", "signed-in")
    if saveErr := manager.SaveSession(sessionRuntime(), stored); nil != saveErr {
        t.Fatalf("unexpected save error: %v", saveErr)
    }

    rotated, rotateErr := manager.RegenerateSession(sessionRuntime(), stored)
    if nil != rotateErr {
        t.Fatalf("unexpected rotation error: %v", rotateErr)
    }

    sessionRequest := NewRequest(httptest.NewRequest(nethttp.MethodPost, "http://example.com/login", nil), nil, RequestConfig{})
    sessionRequest.Attributes().Set(requestAttributeSession, rotated)

    storage.failSave = true
    recorder := httptest.NewRecorder()
    writeResponse(sessionRuntime(), sessionRequest, recorder, EmptyResponse(nethttp.StatusOK), manager, httpcontract.ForwardedHeadersPolicy{}, httpcontract.SessionCookiePolicy{Path: "/"}, 0, nil)
    storage.failSave = false

    if nethttp.StatusInternalServerError != recorder.Code {
        t.Fatalf("expected the failed save answered 500, got %d", recorder.Code)
    }

    requireVisitorAdmitted(t, manager)
}

type failingAfterPrefixReader struct {
    prefix []byte
    read   bool
}

func (instance *failingAfterPrefixReader) Read(buffer []byte) (int, error) {
    if false == instance.read {
        instance.read = true

        return copy(buffer, instance.prefix), nil
    }

    return 0, errors.New("disk read failed")
}

func TestWriteResponse_ABodySourceFailingAfterTheHeaderAbortsTheConnection(t *testing.T) {
    router := NewRouter()
    router.Handle(
        "/cut",
        func(runtimeInstance containercontract.Runtime, writer nethttp.ResponseWriter, request httpcontract.Request) (httpcontract.Response, error) {
            response := NewResponse(nethttp.StatusOK, nil)
            response.SetBodyReader(&failingAfterPrefixReader{prefix: []byte("partial")})

            return response, nil
        },
        RouteOptions{Methods: []string{nethttp.MethodGet}},
    )

    handler := NewKernel(router, KernelConfig{}).ServeHttp(newHttpTestContainer())

    server := httptest.NewServer(handler)
    defer server.Close()

    /* a short body fits net/http's buffer, so the abort may arrive before the status line */
    response, requestErr := nethttp.Get(server.URL + "/cut")
    if nil != requestErr {
        return
    }
    defer func() { _ = response.Body.Close() }()

    body, readErr := io.ReadAll(response.Body)
    if nil == readErr {
        t.Fatalf("expected the cut body to end in a read error, got a clean %q", string(body))
    }
}

func TestWriteResponse_AClearedSessionTheRequestMintedAndStoredIsDeleted(t *testing.T) {
    storage := session.NewInMemoryStorage(session.InMemoryStorageConfig{})
    sessionManager := session.NewManager(storage, session.ManagerConfig{Ttl: bound.Of(30 * time.Minute)})
    runtimeInstance := sessionRuntime()

    previousSession, newErr := sessionManager.NewSession(runtimeInstance)
    if nil != newErr {
        t.Fatalf("new session: %v", newErr)
    }

    previousSession.Set("cart", "1")
    if saveErr := sessionManager.SaveSession(runtimeInstance, previousSession); nil != saveErr {
        t.Fatalf("save session: %v", saveErr)
    }

    rotatedSession, rotateErr := sessionManager.RegenerateSession(runtimeInstance, previousSession)
    if nil != rotateErr {
        t.Fatalf("regenerate session: %v", rotateErr)
    }

    if admitErr := sessionManager.AdmitSession(runtimeInstance, rotatedSession, "account-1"); nil != admitErr {
        t.Fatalf("admit session: %v", admitErr)
    }

    if loadResult, _ := storage.Load(runtimeInstance, rotatedSession.Id(), contract.LoadOptions{}); false == loadResult.Found {
        t.Fatalf("expected the admitted session stored before the clear")
    }

    rotatedSession.Clear()

    netRequest := httptest.NewRequest(nethttp.MethodPost, "http://example.com/login", nil)
    netRequest.AddCookie(&nethttp.Cookie{Name: session.DefaultSessionCookieName, Value: previousSession.Id()})

    sessionRequest := NewRequest(netRequest, nil, RequestConfig{})
    sessionRequest.Attributes().Set(requestAttributeSession, rotatedSession)

    writer := httptest.NewRecorder()
    writeResponse(
        runtimeInstance,
        sessionRequest,
        writer,
        EmptyResponse(nethttp.StatusUnauthorized),
        sessionManager,
        httpcontract.ForwardedHeadersPolicy{},
        httpcontract.SessionCookiePolicy{Path: "/"},
        0,
        nil,
    )

    if loadResult, _ := storage.Load(runtimeInstance, rotatedSession.Id(), contract.LoadOptions{}); true == loadResult.Found {
        t.Fatalf("expected the cleared session this request stored removed from the storage")
    }

    cookies := writer.Result().Cookies()
    if 1 != len(cookies) || -1 != cookies[0].MaxAge {
        t.Fatalf("expected the session cookie expired, got %v", cookies)
    }
}

func TestWriteResponse_AClearedSessionTheRequestMintedAndNeverStoredTouchesNoStorage(t *testing.T) {
    storage := &deleteCountingSessionStorage{inner: session.NewInMemoryStorage(session.InMemoryStorageConfig{})}
    sessionManager := session.NewManager(storage, session.ManagerConfig{Ttl: bound.Of(30 * time.Minute)})
    runtimeInstance := sessionRuntime()

    mintedSession, newErr := sessionManager.NewSession(runtimeInstance)
    if nil != newErr {
        t.Fatalf("new session: %v", newErr)
    }

    mintedSession.Set("cart", "1")
    mintedSession.Clear()

    sessionRequest := NewRequest(httptest.NewRequest(nethttp.MethodPost, "http://example.com/logout", nil), nil, RequestConfig{})
    sessionRequest.Attributes().Set(requestAttributeSession, mintedSession)

    writeResponse(
        runtimeInstance,
        sessionRequest,
        httptest.NewRecorder(),
        EmptyResponse(nethttp.StatusOK),
        sessionManager,
        httpcontract.ForwardedHeadersPolicy{},
        httpcontract.SessionCookiePolicy{Path: "/"},
        0,
        nil,
    )

    if 0 != storage.deletes {
        t.Fatalf("expected no delete for a session never stored, got %d", storage.deletes)
    }
}
