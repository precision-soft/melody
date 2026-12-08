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

/* DeleteCookie writes the expiring counterpart of the cookie, read by its Name, Path and Domain, as SetCookie writes the cookie itself: an empty Path reads as "/", and a cookie set with a Domain is matched by the browser on that domain alone, so the deletion must name it. The __Secure- and __Host- prefixes are honoured from the name, Secure for both and path "/" with no domain for __Host-, since the browser rejects a deletion without them, and a Partitioned cookie is deleted Partitioned, Secure and SameSite=None, the browser keeping it in its partition otherwise and ignoring a cross-site deletion that is not SameSite=None; Secure is kept as set. A nil cookie and an empty name are refused. The deletion carries no value, MaxAge -1 and HttpOnly, and reads no other field of the cookie. */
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

    isSecurePrefixed := strings.HasPrefix(name, "__Secure-")
    isHostPrefixed := strings.HasPrefix(name, "__Host-")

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
        Secure:      cookie.Secure || cookie.Partitioned || isSecurePrefixed || isHostPrefixed,
        Partitioned: cookie.Partitioned,
    }

    if true == cookie.Partitioned {
        expiring.SameSite = nethttp.SameSiteNoneMode
    }

    SetCookie(response, expiring)
}
