package cors

import (
    nethttp "net/http"
    "net/http/httptest"
    "testing"

    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/http"
    httpcontract "github.com/precision-soft/melody/v4/http/contract"
    "github.com/precision-soft/melody/v4/internal/testhelper"
)

func TestMiddleware_PreflightOptions(t *testing.T) {
    middleware := Middleware(NewService(Config{AllowOrigins: []string{AllowOriginAll}}))

    next := func(
        runtimeInstance containercontract.Runtime,
        writer nethttp.ResponseWriter,
        request httpcontract.Request,
    ) (httpcontract.Response, error) {
        t.Fatalf("next should not be called for OPTIONS preflight")
        return nil, nil
    }

    handler := middleware(next)

    request := httptest.NewRequest(nethttp.MethodOptions, "/x", nil)
    request.Header.Set("Origin", "https://example.com")
    request.Header.Set("Access-Control-Request-Method", nethttp.MethodPost)

    response, err := handler(nil, httptest.NewRecorder(), testhelper.NewHttpTestRequestFromHttpRequest(request))
    if nil != err {
        t.Fatalf("unexpected error")
    }
    if nil == response {
        t.Fatalf("expected response")
    }

    if nethttp.StatusNoContent != response.StatusCode() {
        t.Fatalf("unexpected status")
    }

    if "" == response.Headers().Get("Access-Control-Allow-Origin") {
        t.Fatalf("expected Access-Control-Allow-Origin header")
    }

    if "" == response.Headers().Get("Access-Control-Allow-Methods") {
        t.Fatalf("expected Access-Control-Allow-Methods header")
    }

    if "Origin" != response.Headers().Get("Vary") {
        t.Fatalf("expected Vary: Origin, got: %q", response.Headers().Get("Vary"))
    }
}

func TestMiddleware_OptionsWithoutRequestMethodReachesNext(t *testing.T) {
    middleware := Middleware(NewService(Config{AllowOrigins: []string{AllowOriginAll}}))

    calledNext := false
    next := func(
        runtimeInstance containercontract.Runtime,
        writer nethttp.ResponseWriter,
        request httpcontract.Request,
    ) (httpcontract.Response, error) {
        calledNext = true
        return http.EmptyResponse(nethttp.StatusOK), nil
    }

    handler := middleware(next)

    request := httptest.NewRequest(nethttp.MethodOptions, "/x", nil)
    request.Header.Set("Origin", "https://example.com")

    response, err := handler(nil, httptest.NewRecorder(), testhelper.NewHttpTestRequestFromHttpRequest(request))
    if nil != err {
        t.Fatalf("unexpected error")
    }
    if false == calledNext {
        t.Fatalf("expected next to be invoked for an options request without Access-Control-Request-Method")
    }
    if nil == response {
        t.Fatalf("expected response")
    }

    if nethttp.StatusOK != response.StatusCode() {
        t.Fatalf("unexpected status")
    }

    if "" == response.Headers().Get("Access-Control-Allow-Origin") {
        t.Fatalf("expected Access-Control-Allow-Origin header")
    }

    if "" != response.Headers().Get("Access-Control-Allow-Methods") {
        t.Fatalf("expected no preflight headers for a non-preflight options request")
    }
}

func TestMiddleware_AddsVaryOriginForDisallowedOrigin(t *testing.T) {
    service := NewService(Config{AllowOrigins: []string{"https://allowed.example.com"}})
    middleware := Middleware(service)

    next := func(
        runtimeInstance containercontract.Runtime,
        writer nethttp.ResponseWriter,
        request httpcontract.Request,
    ) (httpcontract.Response, error) {
        return http.EmptyResponse(nethttp.StatusOK), nil
    }

    handler := middleware(next)

    request := httptest.NewRequest(nethttp.MethodGet, "/x", nil)
    request.Header.Set("Origin", "https://blocked.example.com")

    response, err := handler(nil, httptest.NewRecorder(), testhelper.NewHttpTestRequestFromHttpRequest(request))
    if nil != err {
        t.Fatalf("unexpected error")
    }

    if "Origin" != response.Headers().Get("Vary") {
        t.Fatalf("expected Vary: Origin for disallowed origin, got: %q", response.Headers().Get("Vary"))
    }
}

func TestMiddleware_AddsVaryOriginWhenOriginAbsent(t *testing.T) {
    middleware := Middleware(NewService(Config{AllowOrigins: []string{AllowOriginAll}}))

    next := func(
        runtimeInstance containercontract.Runtime,
        writer nethttp.ResponseWriter,
        request httpcontract.Request,
    ) (httpcontract.Response, error) {
        return http.EmptyResponse(nethttp.StatusOK), nil
    }

    handler := middleware(next)

    request := httptest.NewRequest(nethttp.MethodGet, "/x", nil)

    response, err := handler(nil, httptest.NewRecorder(), testhelper.NewHttpTestRequestFromHttpRequest(request))
    if nil != err {
        t.Fatalf("unexpected error")
    }

    if "Origin" != response.Headers().Get("Vary") {
        t.Fatalf("expected Vary: Origin when Origin absent, got: %q", response.Headers().Get("Vary"))
    }
}

func TestMiddleware_TheZeroConfigGrantsNoOrigin(t *testing.T) {
    middleware := Middleware(NewService(Config{}))

    nextCalled := false
    next := func(
        runtimeInstance containercontract.Runtime,
        writer nethttp.ResponseWriter,
        request httpcontract.Request,
    ) (httpcontract.Response, error) {
        nextCalled = true

        return http.EmptyResponse(200), nil
    }

    for _, method := range []string{nethttp.MethodGet, nethttp.MethodOptions} {
        nextCalled = false
        request := httptest.NewRequest(method, "/x", nil)
        request.Header.Set("Origin", "https://example.com")
        request.Header.Set("Access-Control-Request-Method", nethttp.MethodPost)

        response, err := middleware(next)(nil, httptest.NewRecorder(), testhelper.NewHttpTestRequestFromHttpRequest(request))
        if nil != err || nil == response || false == nextCalled {
            t.Fatalf("%s: expected the request handed on, got %v %v", method, response, err)
        }

        if "" != response.Headers().Get("Access-Control-Allow-Origin") {
            t.Fatalf("%s: expected no allow-origin header, got %q", method, response.Headers().Get("Access-Control-Allow-Origin"))
        }
    }
}

func TestMiddleware_NonPreflightAddsHeaders(t *testing.T) {
    middleware := Middleware(NewService(Config{AllowOrigins: []string{AllowOriginAll}}))

    next := func(
        runtimeInstance containercontract.Runtime,
        writer nethttp.ResponseWriter,
        request httpcontract.Request,
    ) (httpcontract.Response, error) {
        return http.EmptyResponse(200), nil
    }

    handler := middleware(next)

    request := httptest.NewRequest(nethttp.MethodGet, "/x", nil)
    request.Header.Set("Origin", "https://example.com")

    response, err := handler(nil, httptest.NewRecorder(), testhelper.NewHttpTestRequestFromHttpRequest(request))
    if nil != err {
        t.Fatalf("unexpected error")
    }
    if nil == response {
        t.Fatalf("expected response")
    }

    if "" == response.Headers().Get("Access-Control-Allow-Origin") {
        t.Fatalf("expected Access-Control-Allow-Origin header")
    }

    if 1 != len(response.Headers().Values("Vary")) {
        t.Fatalf("expected a single Vary header, got: %v", response.Headers().Values("Vary"))
    }
}

func TestMiddleware_AResponseWhoseHeadersAnswersACopyIsDecorated(t *testing.T) {
    response := &copyingHeadersResponse{}
    handler := Middleware(NewService(Config{AllowOrigins: []string{AllowOriginAll}}))(
        func(
            runtimeInstance containercontract.Runtime,
            writer nethttp.ResponseWriter,
            request httpcontract.Request,
        ) (httpcontract.Response, error) {
            return response, nil
        },
    )

    request := httptest.NewRequest(nethttp.MethodGet, "/x", nil)
    request.Header.Set("Origin", "https://example.com")

    if _, handlerErr := handler(nil, httptest.NewRecorder(), testhelper.NewHttpTestRequestFromHttpRequest(request)); nil != handlerErr {
        t.Fatalf("unexpected error: %v", handlerErr)
    }

    if "" == response.headers.Get("Access-Control-Allow-Origin") || "Origin" != response.headers.Get("Vary") {
        t.Fatalf("expected the cors headers written through SetHeaders, got %v", response.headers)
    }
}

func TestMiddleware_DisallowedOriginPassesThrough(t *testing.T) {
    service := NewService(Config{AllowOrigins: []string{"https://allowed.example.com"}})
    middleware := Middleware(service)

    calledNext := false
    next := func(
        runtimeInstance containercontract.Runtime,
        writer nethttp.ResponseWriter,
        request httpcontract.Request,
    ) (httpcontract.Response, error) {
        calledNext = true
        return http.EmptyResponse(200), nil
    }

    handler := middleware(next)

    request := httptest.NewRequest(nethttp.MethodGet, "/x", nil)
    request.Header.Set("Origin", "https://blocked.example.com")

    response, err := handler(nil, httptest.NewRecorder(), testhelper.NewHttpTestRequestFromHttpRequest(request))
    if nil != err {
        t.Fatalf("unexpected error")
    }
    if false == calledNext {
        t.Fatalf("expected next to be invoked for disallowed origin")
    }
    if "" != response.Headers().Get("Access-Control-Allow-Origin") {
        t.Fatalf("expected no CORS headers for disallowed origin")
    }
}

func TestMiddleware_NoOriginHeaderPassesThrough(t *testing.T) {
    middleware := Middleware(NewService(Config{AllowOrigins: []string{AllowOriginAll}}))

    next := func(
        runtimeInstance containercontract.Runtime,
        writer nethttp.ResponseWriter,
        request httpcontract.Request,
    ) (httpcontract.Response, error) {
        return http.EmptyResponse(200), nil
    }

    handler := middleware(next)

    request := httptest.NewRequest(nethttp.MethodGet, "/x", nil)

    response, err := handler(nil, httptest.NewRecorder(), testhelper.NewHttpTestRequestFromHttpRequest(request))
    if nil != err {
        t.Fatalf("unexpected error")
    }
    if "" != response.Headers().Get("Access-Control-Allow-Origin") {
        t.Fatalf("expected no CORS headers when Origin absent")
    }
}

func TestMiddleware_AppliesHeadersEvenWhenHandlerErrored(t *testing.T) {
    middleware := Middleware(NewService(Config{AllowOrigins: []string{AllowOriginAll}}))

    next := func(
        runtimeInstance containercontract.Runtime,
        writer nethttp.ResponseWriter,
        request httpcontract.Request,
    ) (httpcontract.Response, error) {
        return http.EmptyResponse(500), nethttp.ErrBodyNotAllowed
    }

    handler := middleware(next)

    request := httptest.NewRequest(nethttp.MethodGet, "/x", nil)
    request.Header.Set("Origin", "https://example.com")

    response, err := handler(nil, httptest.NewRecorder(), testhelper.NewHttpTestRequestFromHttpRequest(request))
    if nil == err {
        t.Fatalf("expected error to propagate")
    }
    if nil == response {
        t.Fatalf("expected response")
    }
    if "" == response.Headers().Get("Access-Control-Allow-Origin") {
        t.Fatalf("expected CORS headers applied even when next returned error")
    }
}

func TestRestrictiveService_MiddlewareCarriesTheRestrictivePolicyOntoTheResponse(t *testing.T) {
    middleware := Middleware(RestrictiveService([]string{"https://app.example.com"}))

    next := func(
        runtimeInstance containercontract.Runtime,
        writer nethttp.ResponseWriter,
        request httpcontract.Request,
    ) (httpcontract.Response, error) {
        return http.EmptyResponse(nethttp.StatusOK), nil
    }

    handler := middleware(next)

    request := httptest.NewRequest(nethttp.MethodGet, "/x", nil)
    request.Header.Set("Origin", "https://app.example.com")

    response, err := handler(nil, httptest.NewRecorder(), testhelper.NewHttpTestRequestFromHttpRequest(request))
    if nil != err {
        t.Fatalf("unexpected error: %v", err)
    }

    if "https://app.example.com" != response.Headers().Get("Access-Control-Allow-Origin") {
        t.Fatalf("expected the named origin to be echoed, got: %q", response.Headers().Get("Access-Control-Allow-Origin"))
    }

    if "true" != response.Headers().Get("Access-Control-Allow-Credentials") {
        t.Fatalf("expected the restrictive policy to allow credentials")
    }
}

func TestRestrictiveService_MiddlewareRefusesAnOriginTheCallerDidNotName(t *testing.T) {
    middleware := Middleware(RestrictiveService([]string{"https://app.example.com"}))

    next := func(
        runtimeInstance containercontract.Runtime,
        writer nethttp.ResponseWriter,
        request httpcontract.Request,
    ) (httpcontract.Response, error) {
        return http.EmptyResponse(nethttp.StatusOK), nil
    }

    handler := middleware(next)

    request := httptest.NewRequest(nethttp.MethodGet, "/x", nil)
    request.Header.Set("Origin", "https://attacker.example")

    response, err := handler(nil, httptest.NewRecorder(), testhelper.NewHttpTestRequestFromHttpRequest(request))
    if nil != err {
        t.Fatalf("unexpected error: %v", err)
    }

    if "" != response.Headers().Get("Access-Control-Allow-Origin") {
        t.Fatalf("expected no allow-origin header for an origin the caller did not name")
    }

    if "" != response.Headers().Get("Access-Control-Allow-Credentials") {
        t.Fatalf("expected no credentials header for an origin the caller did not name")
    }

    if "Origin" != response.Headers().Get("Vary") {
        t.Fatalf("expected Vary: Origin so a shared cache cannot serve this body to an allowed origin")
    }
}

func TestRestrictiveService_MiddlewarePreflightAdvertisesTheNarrowMethodList(t *testing.T) {
    middleware := Middleware(RestrictiveService([]string{"https://app.example.com"}))

    next := func(
        runtimeInstance containercontract.Runtime,
        writer nethttp.ResponseWriter,
        request httpcontract.Request,
    ) (httpcontract.Response, error) {
        t.Fatalf("next should not be called for a preflight")

        return nil, nil
    }

    handler := middleware(next)

    request := httptest.NewRequest(nethttp.MethodOptions, "/x", nil)
    request.Header.Set("Origin", "https://app.example.com")
    request.Header.Set("Access-Control-Request-Method", nethttp.MethodPatch)

    response, err := handler(nil, httptest.NewRecorder(), testhelper.NewHttpTestRequestFromHttpRequest(request))
    if nil != err {
        t.Fatalf("unexpected error: %v", err)
    }

    if nethttp.StatusNoContent != response.StatusCode() {
        t.Fatalf("unexpected preflight status: %d", response.StatusCode())
    }

    allowedMethods := response.Headers().Get("Access-Control-Allow-Methods")

    if "GET, POST, PUT, DELETE" != allowedMethods {
        t.Fatalf("unexpected advertised methods: %q", allowedMethods)
    }

    if "3600" != response.Headers().Get("Access-Control-Max-Age") {
        t.Fatalf("unexpected advertised max age: %q", response.Headers().Get("Access-Control-Max-Age"))
    }
}

func TestMiddleware_AppliesHeadersToTheWriterBeforeTheHandlerRuns(t *testing.T) {
    middleware := Middleware(NewService(Config{AllowOrigins: []string{AllowOriginAll}}))
    recorder := httptest.NewRecorder()

    originOnWriterWhenHandlerRan := ""
    varyOnWriterWhenHandlerRan := ""

    next := func(
        runtimeInstance containercontract.Runtime,
        writer nethttp.ResponseWriter,
        request httpcontract.Request,
    ) (httpcontract.Response, error) {
        originOnWriterWhenHandlerRan = writer.Header().Get("Access-Control-Allow-Origin")
        varyOnWriterWhenHandlerRan = writer.Header().Get("Vary")

        return nil, nil
    }

    handler := middleware(next)

    request := httptest.NewRequest(nethttp.MethodGet, "/stream", nil)
    request.Header.Set("Origin", "https://example.com")

    _, err := handler(nil, recorder, testhelper.NewHttpTestRequestFromHttpRequest(request))
    if nil != err {
        t.Fatalf("unexpected error: %v", err)
    }

    if "" == originOnWriterWhenHandlerRan {
        t.Fatalf("expected the allow-origin header on the writer before the streaming handler committed, got none")
    }
    if "Origin" != varyOnWriterWhenHandlerRan {
        t.Fatalf("expected Vary: Origin on the writer before the handler ran, got %q", varyOnWriterWhenHandlerRan)
    }
}

func TestMiddleware_RefusesANilService(t *testing.T) {
    assertPanicsWithContext(t, func() { Middleware(nil) }, "the cors service is nil", "door", "cors.Middleware")
}

func TestMiddleware_HandsATypedNilResponseOnAsNil(t *testing.T) {
    handler := Middleware(NewService(Config{AllowOrigins: []string{AllowOriginAll}}))(func(
        runtimeInstance containercontract.Runtime,
        writer nethttp.ResponseWriter,
        request httpcontract.Request,
    ) (httpcontract.Response, error) {
        var response *http.Response

        return response, nil
    })

    request := httptest.NewRequest(nethttp.MethodGet, "/x", nil)
    request.Header.Set("Origin", "https://example.com")

    response, err := handler(nil, httptest.NewRecorder(), testhelper.NewHttpTestRequestFromHttpRequest(request))
    if nil != err {
        t.Fatalf("unexpected error: %v", err)
    }

    if nil != response {
        t.Fatalf("expected the typed nil handed on as an untyped nil, got %#v", response)
    }
}
