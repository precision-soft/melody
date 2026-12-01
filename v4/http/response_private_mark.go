package http

import (
    "github.com/precision-soft/melody/v4/exception"
    httpcontract "github.com/precision-soft/melody/v4/http/contract"
    "github.com/precision-soft/melody/v4/internal"
)

const requestAttributePrivateResponse = "_private_response"

/* MarkResponsePrivate records that the request's answer addresses the client admitted, not every client: a static file server writes Cache-Control private instead of public for it, so a shared cache keeps no copy to hand another client. The security listeners mark a request a firewall rule admitted, an access rule other than PUBLIC_ACCESS claims, or a firewall covers with no access rule claiming it; an application authenticating in a middleware of its own marks the requests it admits from outside the built-in file server. */
func MarkResponsePrivate(request httpcontract.Request) error {
    if true == internal.IsNilInterface(request) || true == internal.IsNilInterface(request.Attributes()) {
        return exception.NewError("request is nil in mark response private", nil, nil)
    }

    request.Attributes().Set(requestAttributePrivateResponse, true)

    return nil
}

/* ResponseMarkedPrivate answers whether MarkResponsePrivate marked the request; a nil request is unmarked. */
func ResponseMarkedPrivate(request httpcontract.Request) bool {
    if true == internal.IsNilInterface(request) || true == internal.IsNilInterface(request.Attributes()) {
        return false
    }

    value, exists := request.Attributes().Get(requestAttributePrivateResponse)
    if false == exists {
        return false
    }

    marked, _ := value.(bool)

    return marked
}
