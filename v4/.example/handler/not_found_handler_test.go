package handler

import (
    "context"
    nethttp "net/http"
    "net/http/httptest"
    "strings"
    "testing"
    "time"

    melodycontainer "github.com/precision-soft/melody/v4/container"
    melodyruntime "github.com/precision-soft/melody/v4/container/runtime"
    melodyhttp "github.com/precision-soft/melody/v4/http"
)

func TestNotFoundHandler_VariesOnAcceptForABrowserAndAnApiClient(t *testing.T) {
    containerInstance := melodycontainer.NewContainer(melodycontainer.ContainerConfig{})
    t.Cleanup(func() { _ = containerInstance.CloseWithContext(context.Background()) })
    runtimeInstance := melodyruntime.NewRequest(context.Background(), containerInstance.NewScope())

    for _, accept := range []string{"text/html", "application/json"} {
        httpRequest := httptest.NewRequest(nethttp.MethodGet, "/nowhere/", nil)
        httpRequest.Header.Set("Accept", accept)

        response, handlerErr := NotFoundHandler()(runtimeInstance, httptest.NewRecorder(), melodyhttp.NewRequest(httpRequest, runtimeInstance, melodyhttp.RequestConfig{RequestContext: melodyhttp.NewRequestContext("not-found-test", time.Unix(0, 0).UTC())}))
        if nil != handlerErr || nethttp.StatusNotFound != response.StatusCode() {
            t.Fatalf("expected 404 for %s, got %v (%v)", accept, response, handlerErr)
        }

        if false == strings.Contains(response.Headers().Get("Vary"), "Accept") {
            t.Fatalf("expected Vary: Accept for %s, got %q", accept, response.Headers().Get("Vary"))
        }
    }
}
