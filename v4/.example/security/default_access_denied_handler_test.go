package security

import (
    "errors"
    "io"
    nethttp "net/http"
    "net/http/httptest"
    "regexp"
    "strings"
    "testing"

    melodyhttp "github.com/precision-soft/melody/v4/http"
)

func TestDefaultAccessDeniedHandlerAnswersABrowserWithAnHtmlForbidden(t *testing.T) {
    httpRequest := httptest.NewRequest(nethttp.MethodGet, "/admin/", nil)
    httpRequest.Header.Set("Accept", "text/html")

    response, handleErr := NewDefaultAccessDeniedHandler("/catalogue/", "/logout/").Handle(nil, melodyhttp.NewRequest(httpRequest, nil, melodyhttp.RequestConfig{}), errors.New("denied"))
    if nil != handleErr {
        t.Fatalf("the handler failed: %v", handleErr)
    }

    if nethttp.StatusForbidden != response.StatusCode() {
        t.Fatalf("expected 403, got %d", response.StatusCode())
    }

    if "text/html; charset=utf-8" != response.Headers().Get("Content-Type") {
        t.Fatalf("expected an html body for a browser, got %q", response.Headers().Get("Content-Type"))
    }

    if false == strings.Contains(response.Headers().Get("Vary"), "Accept") {
        t.Fatalf("expected Vary: Accept, got %q", response.Headers().Get("Vary"))
    }

    body, readErr := io.ReadAll(response.BodyReader())
    if nil != readErr {
        t.Fatalf("the body could not be read: %v", readErr)
    }

    for _, expected := range []string{`href="javascript:history.back()">Back<`, `href="/catalogue/">Home<`, `action="/logout/" class="d-inline"><input name="_csrf_token" type="hidden" value=""/><button class="btn btn-primary" type="submit">Log out<`} {
        if false == strings.Contains(string(body), expected) {
            t.Fatalf("expected the refusal page to offer %s, got %q", expected, string(body))
        }
    }
}

func TestDefaultAccessDeniedHandlerSignsOutWithTheSessionsCsrfToken(t *testing.T) {
    request, _ := requestCarryingSession(t)
    request.HttpRequest().Header.Set("Accept", "text/html")

    response, handleErr := NewDefaultAccessDeniedHandler("/catalogue/", "/logout/").Handle(nil, request, errors.New("denied"))
    if nil != handleErr || nethttp.StatusForbidden != response.StatusCode() {
        t.Fatalf("expected an html 403, got %v, %v", response, handleErr)
    }

    body, readErr := io.ReadAll(response.BodyReader())
    if nil != readErr {
        t.Fatalf("the body could not be read: %v", readErr)
    }

    matched := regexp.MustCompile(`<form method="post" action="/logout/" class="d-inline"><input name="_csrf_token" type="hidden" value="([A-Za-z0-9_-]+)"/>`).FindSubmatch(body)
    if nil == matched {
        t.Fatalf("expected the logout form to carry the csrf field, got %q", string(body))
    }

    verified, verifyErr := melodyhttp.VerifyCsrfToken(request, string(matched[1]))
    if nil != verifyErr || false == verified {
        t.Fatalf("expected the field to hold a token of the session, got %v, %v", verified, verifyErr)
    }
}

func TestDefaultAccessDeniedHandlerAnswersAnApiClientWithAJsonForbidden(t *testing.T) {
    response, handleErr := NewDefaultAccessDeniedHandler("/", "/logout/").Handle(nil, plainRequest(t), errors.New("denied"))
    if nil != handleErr {
        t.Fatalf("the handler failed: %v", handleErr)
    }

    if nethttp.StatusForbidden != response.StatusCode() {
        t.Fatalf("expected 403, got %d", response.StatusCode())
    }

    if "application/json; charset=utf-8" != response.Headers().Get("Content-Type") {
        t.Fatalf("expected a json body for an api client, got %q", response.Headers().Get("Content-Type"))
    }

    if false == strings.Contains(response.Headers().Get("Vary"), "Accept") {
        t.Fatalf("expected Vary: Accept, got %q", response.Headers().Get("Vary"))
    }
}
