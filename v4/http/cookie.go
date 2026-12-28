package http

import (
    nethttp "net/http"
    "strings"

    "github.com/precision-soft/melody/v4/exception"
    httpcontract "github.com/precision-soft/melody/v4/http/contract"
)

/* SetCookie adds the cookie to the response and leaves Cache-Control alone: whether a response addresses one client is the caller's decision. The session path marks the session cookie's response private itself. A nil cookie and an empty or invalid name are refused. */
func SetCookie(response httpcontract.Response, cookie *nethttp.Cookie) {
    if nil == cookie {
        exception.Panic(
            exception.NewError("the cookie is nil and can not be set", nil, nil),
        )
    }

    if "" == cookie.Name {
        exception.Panic(
            exception.NewError("the cookie name is empty and can not be set", nil, nil),
        )
    }

    /* the standard library serializes a cookie whose name is not a valid token as the empty string, which would be written as an empty Set-Cookie header */
    serialized := cookie.String()
    if "" == serialized {
        exception.Panic(
            exception.NewError("the cookie name is invalid and can not be set", map[string]any{"name": cookie.Name}, nil),
        )
    }

    /* a response of the application's own may answer a copy from Headers */
    headers := response.Headers().Clone()
    if nil == headers {
        headers = make(nethttp.Header)
    }

    headers.Add("Set-Cookie", serialized)
    response.SetHeaders(headers)
}

/* DeleteCookie writes the expiring counterpart of the cookie its Name, Path and Domain name; the contract is in .documentation/package/HTTP.md. */
func DeleteCookie(response httpcontract.Response, cookie *nethttp.Cookie) {
    if nil == cookie {
        exception.Panic(
            exception.NewError("the cookie is nil and can not be deleted", nil, nil),
        )
    }

    name := cookie.Name
    path := cookie.Path
    domain := cookie.Domain

    if "" == name {
        exception.Panic(
            exception.NewError("the cookie name is empty and can not be deleted", nil, nil),
        )
    }

    if "" == path {
        path = "/"
    }

    isHostPrefixed := hasCookiePrefix(name, cookiePrefixHost)

    if true == isHostPrefixed {
        path = "/"
        domain = ""
    }

    expiring := &nethttp.Cookie{
        Name:        name,
        Value:       "",
        Path:        path,
        Domain:      domain,
        MaxAge:      -1,
        HttpOnly:    true,
        Secure:      cookie.Secure || cookie.Partitioned || isSecureCookieName(name),
        Partitioned: cookie.Partitioned,
    }

    if true == cookie.Partitioned {
        expiring.SameSite = nethttp.SameSiteNoneMode
    }

    SetCookie(response, expiring)
}

const (
    cookiePrefixHost   = "__Host-"
    cookiePrefixSecure = "__Secure-"
)

/* browsers read the prefix whatever its letter case */
func hasCookiePrefix(name string, prefix string) bool {
    return len(prefix) <= len(name) && true == strings.EqualFold(prefix, name[:len(prefix)])
}

func isSecureCookieName(name string) bool {
    return true == hasCookiePrefix(name, cookiePrefixHost) || true == hasCookiePrefix(name, cookiePrefixSecure)
}
