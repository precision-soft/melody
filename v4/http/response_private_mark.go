package http

import (
    "github.com/precision-soft/melody/v4/exception"
    httpcontract "github.com/precision-soft/melody/v4/http/contract"
)

const requestAttributePrivateResponse = "_private_response"

/* MarkResponsePrivate records that the request's answer addresses the admitted client alone; see .documentation/package/HTTP.md. */
func MarkResponsePrivate(request httpcontract.Request) error {
    if true == exception.IsNil(request) || true == exception.IsNil(request.Attributes()) {
        return exception.NewError("request is nil in mark response private", nil, nil)
    }

    request.Attributes().Set(requestAttributePrivateResponse, true)

    return nil
}

/* ResponseMarkedPrivate answers whether MarkResponsePrivate marked the request; a nil request is unmarked. */
func ResponseMarkedPrivate(request httpcontract.Request) bool {
    if true == exception.IsNil(request) || true == exception.IsNil(request.Attributes()) {
        return false
    }

    value, exists := request.Attributes().Get(requestAttributePrivateResponse)
    if false == exists {
        return false
    }

    marked, _ := value.(bool)

    return marked
}
