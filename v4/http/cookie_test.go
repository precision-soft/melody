package http

import (
    "io"
    nethttp "net/http"
    "strings"
    "testing"

    "github.com/precision-soft/melody/v4/internal/testhelper"
)

func TestSetCookie_AddsHeader(t *testing.T) {
    response := EmptyResponse(200)

    SetCookie(
        response,
        &nethttp.Cookie{
            Name:  "a",
            Value: "b",
            Path:  "/",
        },
    )

    if "" == response.Headers().Get("Set-Cookie") {
        t.Fatalf("expected set-cookie header")
    }
}

func TestSetCookie_PanicsWhenNameIsEmpty(t *testing.T) {
    defer func() {
        if nil == recover() {
            t.Fatalf("expected panic")
        }
    }()

    response := EmptyResponse(200)

    SetCookie(
        response,
        &nethttp.Cookie{
            Name:  "",
            Value: "b",
        },
    )
}

func TestSetCookie_PanicsWhenTheCookieIsNil(t *testing.T) {
    response := EmptyResponse(200)

    testhelper.AssertPanicsWithError(t, func() {
        SetCookie(response, nil)
    }, "the cookie is nil and can not be set")
}

func TestDeleteCookie_SetsDefaultPath(t *testing.T) {
    response := EmptyResponse(200)

    DeleteCookie(response, &nethttp.Cookie{Name: "sid"})

    value := response.Headers().Get("Set-Cookie")
    if "" == value {
        t.Fatalf("expected set-cookie header")
    }
    if false == containsString(value, "Path=/") {
        t.Fatalf("expected default path")
    }
    if false == containsString(value, "Max-Age=0") && false == containsString(value, "Max-Age=-1") {
        t.Fatalf("expected max-age delete semantics")
    }
}

func TestDeleteCookie_PanicsWhenNameIsEmpty(t *testing.T) {
    response := EmptyResponse(200)

    testhelper.AssertPanicsWithError(t, func() {
        DeleteCookie(response, &nethttp.Cookie{Name: "", Path: "/"})
    }, "the cookie name is empty and can not be deleted")
}

func TestDeleteCookie_PanicsWhenTheCookieIsNil(t *testing.T) {
    response := EmptyResponse(200)

    testhelper.AssertPanicsWithError(t, func() {
        DeleteCookie(response, nil)
    }, "the cookie is nil and can not be deleted")
}

func TestDeleteCookie_IgnoresTheValueAndTheLifetimeOfTheCookie(t *testing.T) {
    response := EmptyResponse(200)

    DeleteCookie(response, &nethttp.Cookie{Name: "sid", Value: "secret", Path: "/", MaxAge: 3600})

    header := response.Headers().Get("Set-Cookie")
    if true == containsString(header, "secret") || false == containsString(header, "Max-Age=0") {
        t.Fatalf("expected an expiring cookie with no value, got %q", header)
    }
}

func containsString(value string, needle string) bool {
    if "" == needle {
        return true
    }

    return -1 != indexOf(value, needle)
}

func indexOf(value string, needle string) int {
    for i := 0; i+len(needle) <= len(value); i++ {
        if value[i:i+len(needle)] == needle {
            return i
        }
    }

    return -1
}

func TestSetCookie_AllocatesTheHeaderMapWhenTheResponseHasNone(t *testing.T) {
    response := EmptyResponse(200)
    response.SetHeaders(nil)

    SetCookie(
        response,
        &nethttp.Cookie{
            Name:  "a",
            Value: "b",
        },
    )

    if "" == response.Headers().Get("Set-Cookie") {
        t.Fatalf("expected the cookie to be set on a response whose header map was nil")
    }
}

func TestDeleteCookie_HonoursThePrefixContractsSoTheDeletionCanLand(t *testing.T) {
    hostResponse := EmptyResponse(200)
    DeleteCookie(hostResponse, &nethttp.Cookie{Name: "__Host-session", Path: "/app"})

    hostHeader := hostResponse.Headers().Get("Set-Cookie")
    if false == strings.Contains(hostHeader, "__Host-session=") {
        t.Fatalf("expected the deletion header, got %q", hostHeader)
    }
    if false == strings.Contains(hostHeader, "Secure") {
        t.Fatalf("expected the __Host- deletion to carry Secure, got %q", hostHeader)
    }
    if true == strings.Contains(hostHeader, "Path=/app") {
        t.Fatalf("expected the caller's path to lose to the prefix contract, got %q", hostHeader)
    }
    if false == strings.Contains(hostHeader, "Path=/") {
        t.Fatalf("expected the __Host- deletion to carry the one path the browser accepts, got %q", hostHeader)
    }

    secureResponse := EmptyResponse(200)
    DeleteCookie(secureResponse, &nethttp.Cookie{Name: "__Secure-session", Path: "/app"})

    secureHeader := secureResponse.Headers().Get("Set-Cookie")
    if false == strings.Contains(secureHeader, "Secure") {
        t.Fatalf("expected the __Secure- deletion to carry Secure, got %q", secureHeader)
    }
    if false == strings.Contains(secureHeader, "Path=/app") {
        t.Fatalf("expected the __Secure- deletion to keep the caller's path, got %q", secureHeader)
    }

    plainResponse := EmptyResponse(200)
    DeleteCookie(plainResponse, &nethttp.Cookie{Name: "session", Path: "/app"})

    plainHeader := plainResponse.Headers().Get("Set-Cookie")
    if true == strings.Contains(plainHeader, "Secure") {
        t.Fatalf("expected the unprefixed deletion to stay as it was, got %q", plainHeader)
    }
}

func TestSetCookie_PanicsWhenTheNameIsInvalidAndWritesNoHeader(t *testing.T) {
    response := EmptyResponse(200)

    testhelper.AssertPanicsWithError(t, func() {
        SetCookie(response, &nethttp.Cookie{Name: "a b", Value: "v"})
    }, "the cookie name is invalid and can not be set")

    if 0 != len(response.Headers().Values("Set-Cookie")) {
        t.Fatalf("expected no Set-Cookie header, got %v", response.Headers().Values("Set-Cookie"))
    }
}

func TestSetCookie_AValueWithASpaceIsWritten(t *testing.T) {
    response := EmptyResponse(200)

    SetCookie(response, &nethttp.Cookie{Name: "a", Value: "b c"})

    if "" == response.Headers().Get("Set-Cookie") {
        t.Fatalf("expected the cookie written with its value quoted")
    }
}

func TestDeleteCookie_WritesTheDomainOnTheExpiringCookie(t *testing.T) {
    response := EmptyResponse(200)

    DeleteCookie(response, &nethttp.Cookie{Name: "sid", Path: "/", Domain: "example.com"})

    value := response.Headers().Get("Set-Cookie")
    if false == strings.Contains(value, "Domain=example.com") || false == strings.Contains(value, "Max-Age=0") {
        t.Fatalf("expected the expiring cookie on the domain, got %q", value)
    }
}

func TestDeleteCookie_AHostPrefixedNameDropsTheDomain(t *testing.T) {
    response := EmptyResponse(200)

    DeleteCookie(response, &nethttp.Cookie{Name: "__Host-sid", Path: "/admin", Domain: "example.com"})

    value := response.Headers().Get("Set-Cookie")
    if true == strings.Contains(value, "Domain=") || false == strings.Contains(value, "Path=/;") && false == strings.HasSuffix(value, "Path=/") {
        t.Fatalf("expected no domain and the root path, got %q", value)
    }
}

func TestDeleteCookie_WritesNoDomain(t *testing.T) {
    response := EmptyResponse(200)

    DeleteCookie(response, &nethttp.Cookie{Name: "sid", Path: "/"})

    if true == strings.Contains(response.Headers().Get("Set-Cookie"), "Domain=") {
        t.Fatalf("expected a host-only deletion, got %q", response.Headers().Get("Set-Cookie"))
    }
}

type copyingHeadersResponse struct {
    headers nethttp.Header
}

func (instance *copyingHeadersResponse) StatusCode() int { return nethttp.StatusOK }

func (instance *copyingHeadersResponse) SetStatusCode(statusCode int) {}

func (instance *copyingHeadersResponse) Headers() nethttp.Header { return instance.headers.Clone() }

func (instance *copyingHeadersResponse) SetHeaders(headers nethttp.Header) { instance.headers = headers }

func (instance *copyingHeadersResponse) BodyReader() io.Reader { return nil }

func (instance *copyingHeadersResponse) SetBodyReader(reader io.Reader) {}

func TestCookieAndPrivateMark_AResponseWhoseHeadersAnswersACopyKeepsWhatIsWritten(t *testing.T) {
    response := &copyingHeadersResponse{}

    SetCookie(response, &nethttp.Cookie{Name: "kept", Value: "1"})
    DeleteCookie(response, &nethttp.Cookie{Name: "gone"})
    setSessionCookie(response, &nethttp.Cookie{Name: "session", Value: "s-1"})

    if 3 != len(response.headers.Values("Set-Cookie")) {
        t.Fatalf("expected the three cookies written through SetHeaders, got %v", response.headers)
    }

    if "private" != response.headers.Get("Cache-Control") {
        t.Fatalf("expected the session cookie's private mark written through SetHeaders, got %v", response.headers)
    }
}

func TestDeleteCookie_APartitionedCookieIsDeletedPartitionedAndSecure(t *testing.T) {
    response := EmptyResponse(200)

    DeleteCookie(response, &nethttp.Cookie{Name: "embedded", Partitioned: true})

    deletion := response.Headers().Get("Set-Cookie")
    if false == strings.Contains(deletion, "Partitioned") || false == strings.Contains(deletion, "Secure") || false == strings.Contains(deletion, "Max-Age=0") {
        t.Fatalf("expected the deletion of a partitioned cookie partitioned and secure, got %q", deletion)
    }
}

func TestDeleteCookie_APartitionedCookieIsDeletedSameSiteNone(t *testing.T) {
    for _, sameSite := range []nethttp.SameSite{0, nethttp.SameSiteLaxMode, nethttp.SameSiteStrictMode, nethttp.SameSiteNoneMode} {
        response := EmptyResponse(200)

        DeleteCookie(response, &nethttp.Cookie{Name: "embedded", Partitioned: true, SameSite: sameSite})

        deletion := response.Headers().Get("Set-Cookie")
        if false == strings.Contains(deletion, "SameSite=None") || false == strings.Contains(deletion, "Partitioned") || false == strings.Contains(deletion, "Secure") {
            t.Fatalf("expected the deletion of a partitioned cookie set with SameSite %d to be SameSite=None, partitioned and secure, got %q", sameSite, deletion)
        }
    }
}

func TestDeleteCookie_AnUnpartitionedCookieIsDeletedWithoutSameSite(t *testing.T) {
    response := EmptyResponse(200)

    DeleteCookie(response, &nethttp.Cookie{Name: "plain", SameSite: nethttp.SameSiteNoneMode, Secure: true})

    deletion := response.Headers().Get("Set-Cookie")
    if true == strings.Contains(deletion, "SameSite") {
        t.Fatalf("expected the deletion of an unpartitioned cookie to carry no SameSite, got %q", deletion)
    }
}
