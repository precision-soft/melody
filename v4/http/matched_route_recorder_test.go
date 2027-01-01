package http

import (
    "context"
    nethttp "net/http"
    "net/http/httptest"
    "testing"

    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/event"
    eventcontract "github.com/precision-soft/melody/v4/event/contract"
    "github.com/precision-soft/melody/v4/exception"
    httpcontract "github.com/precision-soft/melody/v4/http/contract"
    kernelcontract "github.com/precision-soft/melody/v4/kernel/contract"
)

func serveWithMatchedRouteRecorder(t *testing.T, method string, target string, refuseInKernelRequest bool) (*MatchedRouteRecorder, int) {
    t.Helper()

    router := NewRouter()
    router.Handle("/reset/:token", func(runtimeInstance containercontract.Runtime, writer nethttp.ResponseWriter, request httpcontract.Request) (httpcontract.Response, error) {
        return TextResponse(nethttp.StatusOK, "handler"), nil
    }, RouteOptions{Methods: []string{nethttp.MethodGet}})

    serviceContainer := newHttpTestContainer()

    if true == refuseInKernelRequest {
        dispatcher := event.EventDispatcherMustFromResolver(t.Context(), serviceContainer)
        dispatcher.AddListener(kernelcontract.EventKernelRequest, func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
            eventValue.Payload().(*KernelRequestEvent).Refuse(exception.Forbidden("refused"))

            return nil
        }, eventcontract.ListenerConfig{})
    }

    request := httptest.NewRequest(method, target, nil)
    recorderContext, routeRecorder := WithMatchedRouteRecorder(request.Context())

    responseRecorder := httptest.NewRecorder()
    NewKernel(router, KernelConfig{}).ServeHttp(serviceContainer).ServeHTTP(responseRecorder, request.WithContext(recorderContext))

    return routeRecorder, responseRecorder.Code
}

func TestMatchedRouteRecorder_TheKernelRecordsTheMatchedPatternNotThePath(t *testing.T) {
    routeRecorder, statusCode := serveWithMatchedRouteRecorder(t, nethttp.MethodGet, "/reset/SECRET-TOKEN", false)

    if nethttp.StatusOK != statusCode || "/reset/:token" != routeRecorder.Pattern() {
        t.Fatalf("expected 200 with the pattern /reset/:token, got %d with %q", statusCode, routeRecorder.Pattern())
    }
}

func TestMatchedRouteRecorder_AHeadServedByTheGetRouteRecordsItsPattern(t *testing.T) {
    routeRecorder, statusCode := serveWithMatchedRouteRecorder(t, nethttp.MethodHead, "/reset/SECRET-TOKEN", false)

    if nethttp.StatusOK != statusCode || "/reset/:token" != routeRecorder.Pattern() {
        t.Fatalf("expected 200 with the pattern /reset/:token, got %d with %q", statusCode, routeRecorder.Pattern())
    }
}

func TestMatchedRouteRecorder_ARequestAKernelRequestListenerRefusesStillCarriesThePattern(t *testing.T) {
    routeRecorder, statusCode := serveWithMatchedRouteRecorder(t, nethttp.MethodGet, "/reset/SECRET-TOKEN", true)

    if nethttp.StatusForbidden != statusCode || "/reset/:token" != routeRecorder.Pattern() {
        t.Fatalf("expected 403 with the pattern /reset/:token, got %d with %q", statusCode, routeRecorder.Pattern())
    }
}

func TestMatchedRouteRecorder_APathNoRouteClaimsLeavesThePatternEmpty(t *testing.T) {
    routeRecorder, statusCode := serveWithMatchedRouteRecorder(t, nethttp.MethodGet, "/elsewhere", false)

    if nethttp.StatusNotFound != statusCode || "" != routeRecorder.Pattern() {
        t.Fatalf("expected 404 with an empty pattern, got %d with %q", statusCode, routeRecorder.Pattern())
    }
}

func TestMatchedRouteRecorder_AContextWithoutARecorderIsServedAsBefore(t *testing.T) {
    router := NewRouter()
    router.Handle("/reset/:token", func(runtimeInstance containercontract.Runtime, writer nethttp.ResponseWriter, request httpcontract.Request) (httpcontract.Response, error) {
        return TextResponse(nethttp.StatusOK, "handler"), nil
    }, RouteOptions{Methods: []string{nethttp.MethodGet}})

    responseRecorder := httptest.NewRecorder()
    NewKernel(router, KernelConfig{}).ServeHttp(newHttpTestContainer()).ServeHTTP(responseRecorder, httptest.NewRequest(nethttp.MethodGet, "/reset/SECRET-TOKEN", nil))

    if nethttp.StatusOK != responseRecorder.Code {
        t.Fatalf("expected 200, got %d", responseRecorder.Code)
    }
}

func TestMatchedRouteRecorder_AMethodNoRouteAnswersLeavesThePatternEmpty(t *testing.T) {
    for _, method := range []string{nethttp.MethodPost, nethttp.MethodOptions} {
        routeRecorder, statusCode := serveWithMatchedRouteRecorder(t, method, "/reset/SECRET-TOKEN", false)

        if (nethttp.StatusMethodNotAllowed != statusCode && nethttp.StatusNoContent != statusCode) || "" != routeRecorder.Pattern() {
            t.Fatalf("%s: expected 405 or 204 with an empty pattern, got %d with %q", method, statusCode, routeRecorder.Pattern())
        }
    }
}

func TestMatchedRouteRecorder_ARefusedPathLeavesThePatternEmpty(t *testing.T) {
    for _, method := range []string{nethttp.MethodGet, nethttp.MethodHead} {
        for _, target := range []string{"/reset/SECRET%20", "/reset/%2e%2e", "/reset/.", "/reset/x%0a"} {
            routeRecorder, statusCode := serveWithMatchedRouteRecorder(t, method, target, false)

            if nethttp.StatusBadRequest != statusCode || "" != routeRecorder.Pattern() {
                t.Fatalf("%s %s: expected 400 with an empty pattern, got %d with %q", method, target, statusCode, routeRecorder.Pattern())
            }
        }
    }
}

func TestMatchedRouteRecorder_AnInnerWrapperReadsTheRecorderTheOuterInstalled(t *testing.T) {
    outerContext, outerRecorder := WithMatchedRouteRecorder(context.Background())
    innerContext, innerRecorder := WithMatchedRouteRecorder(outerContext)

    recordMatchedRoutePattern(innerContext, "/reset/:token")

    if outerRecorder != innerRecorder || "/reset/:token" != outerRecorder.Pattern() {
        t.Fatalf("expected one shared recorder holding /reset/:token, got %q (shared %v)", outerRecorder.Pattern(), outerRecorder == innerRecorder)
    }
}

func TestMatchedRouteRecorder_TheFirstPatternWinsAndAnEmptyOneWritesNothing(t *testing.T) {
    recorderContext, routeRecorder := WithMatchedRouteRecorder(context.Background())

    recordMatchedRoutePattern(recorderContext, "")
    recordMatchedRoutePattern(recorderContext, "/outer")
    recordMatchedRoutePattern(recorderContext, "/inner")
    recordMatchedRoutePattern(recorderContext, "")

    if "/outer" != routeRecorder.Pattern() {
        t.Fatalf("expected /outer, got %q", routeRecorder.Pattern())
    }
}

func TestMatchedRouteRecorder_SeparateRequestsGetSeparateRecorders(t *testing.T) {
    firstContext, firstRecorder := WithMatchedRouteRecorder(context.Background())
    _, secondRecorder := WithMatchedRouteRecorder(context.Background())

    recordMatchedRoutePattern(firstContext, "/first")

    if "/first" != firstRecorder.Pattern() || "" != secondRecorder.Pattern() {
        t.Fatalf("expected only the first recorder written, got %q and %q", firstRecorder.Pattern(), secondRecorder.Pattern())
    }
}
