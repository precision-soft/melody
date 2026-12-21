package security

import (
    nethttp "net/http"
    "testing"

    "github.com/precision-soft/melody/v2/.example/route"
)

func TestLoginRedirectEntryPointSendsABrowserToTheLoginPage(t *testing.T) {
    entryPoint := NewLoginRedirectEntryPoint(route.LoginPagePattern)

    response, err := entryPoint.Start(nil, requestAccepting(t, "text/html,application/xhtml+xml"))
    if nil != err {
        t.Fatalf("start the entry point: %v", err)
    }

    if nethttp.StatusFound != response.StatusCode() {
        t.Fatalf("expected a redirect, got %d", response.StatusCode())
    }

    if route.LoginPagePattern != response.Headers().Get("Location") {
        t.Fatalf("unexpected location: %q", response.Headers().Get("Location"))
    }
}

func TestLoginRedirectEntryPointRefusesAnApiClientWithoutRedirecting(t *testing.T) {
    entryPoint := NewLoginRedirectEntryPoint(route.LoginPagePattern)

    response, err := entryPoint.Start(nil, requestAccepting(t, "application/json"))
    if nil != err {
        t.Fatalf("start the entry point: %v", err)
    }

    if nethttp.StatusUnauthorized != response.StatusCode() {
        t.Fatalf("expected a refusal, got %d", response.StatusCode())
    }
}

func TestLoginRedirectEntryPointHonoursTheWeightTheClientGaveHtml(t *testing.T) {
    entryPoint := NewLoginRedirectEntryPoint(route.LoginPagePattern)

    response, err := entryPoint.Start(nil, requestAccepting(t, "application/json, text/html;q=0.1"))
    if nil != err {
        t.Fatalf("start the entry point: %v", err)
    }

    if nethttp.StatusUnauthorized != response.StatusCode() {
        t.Fatalf("expected a refusal for a client that down-weighted html, got %d", response.StatusCode())
    }
}

func TestLoginRedirectEntryPointHonoursAnExplicitHtmlRefusal(t *testing.T) {
    entryPoint := NewLoginRedirectEntryPoint(route.LoginPagePattern)

    response, err := entryPoint.Start(nil, requestAccepting(t, "text/html;q=0, application/json"))
    if nil != err {
        t.Fatalf("start the entry point: %v", err)
    }

    if nethttp.StatusUnauthorized != response.StatusCode() {
        t.Fatalf("expected a refusal for a client that refused html, got %d", response.StatusCode())
    }
}

func TestLoginRedirectEntryPointReadsEveryAcceptLine(t *testing.T) {
    entryPoint := NewLoginRedirectEntryPoint(route.LoginPagePattern)

    response, err := entryPoint.Start(nil, requestAcceptingLines(t, "application/json;q=0.2", "text/html"))
    if nil != err {
        t.Fatalf("start the entry point: %v", err)
    }

    if nethttp.StatusFound != response.StatusCode() {
        t.Fatalf("expected a redirect for a browser that spelled Accept over two lines, got %d", response.StatusCode())
    }
}

func TestLoginRedirectEntryPointRefusesARequestWithoutAnAcceptHeader(t *testing.T) {
    entryPoint := NewLoginRedirectEntryPoint(route.LoginPagePattern)

    response, err := entryPoint.Start(nil, requestAccepting(t, ""))
    if nil != err {
        t.Fatalf("start the entry point: %v", err)
    }

    if nethttp.StatusUnauthorized != response.StatusCode() {
        t.Fatalf("expected a refusal, got %d", response.StatusCode())
    }
}

func TestLoginRedirectEntryPointRefusesANilRequest(t *testing.T) {
    entryPoint := NewLoginRedirectEntryPoint(route.LoginPagePattern)

    response, err := entryPoint.Start(nil, nil)
    if nil != err {
        t.Fatalf("start the entry point: %v", err)
    }

    if nethttp.StatusUnauthorized != response.StatusCode() {
        t.Fatalf("expected a refusal, got %d", response.StatusCode())
    }
}

func TestLoginRedirectEntryPointVariesOnAcceptWhicheverAnswerItGives(t *testing.T) {
    for _, accept := range []string{"text/html", "application/json"} {
        response, startErr := NewLoginRedirectEntryPoint("/login").Start(nil, requestAccepting(t, accept))
        if nil != startErr {
            t.Fatalf("the entry point failed for %s: %v", accept, startErr)
        }

        if varyList := response.Headers().Values("Vary"); 1 != len(varyList) || "Accept" != varyList[0] {
            t.Fatalf("expected one Vary: Accept for %s, got %q", accept, varyList)
        }
    }
}
