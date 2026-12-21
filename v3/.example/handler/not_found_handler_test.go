package handler

import (
    nethttp "net/http"
    "net/http/httptest"
    "testing"

    melodyhttp "github.com/precision-soft/melody/v3/http"
)

func TestNotFoundHandlerVariesOnAcceptWhicheverAnswerItGives(t *testing.T) {
    for accept, contentType := range map[string]string{
        "text/html":        "text/html; charset=utf-8",
        "application/json": "application/json; charset=utf-8",
    } {
        httpRequest := httptest.NewRequest(nethttp.MethodGet, "/missing/", nil)
        httpRequest.Header.Set("Accept", accept)

        response, handleErr := NotFoundHandler()(nil, httptest.NewRecorder(), melodyhttp.NewRequest(httpRequest, nil, nil, nil))
        if nil != handleErr {
            t.Fatalf("the handler failed for %s: %v", accept, handleErr)
        }

        if nethttp.StatusNotFound != response.StatusCode() {
            t.Fatalf("expected 404 for %s, got %d", accept, response.StatusCode())
        }

        if contentType != response.Headers().Get("Content-Type") {
            t.Fatalf("expected %q for %s, got %q", contentType, accept, response.Headers().Get("Content-Type"))
        }

        if varyList := response.Headers().Values("Vary"); 1 != len(varyList) || "Accept" != varyList[0] {
            t.Fatalf("expected one Vary: Accept for %s, got %q", accept, varyList)
        }
    }
}
