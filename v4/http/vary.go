package http

import (
    nethttp "net/http"

    "github.com/precision-soft/melody/v4/exception"
    httpcontract "github.com/precision-soft/melody/v4/http/contract"
    "github.com/precision-soft/melody/v4/internal"
)

/* AddVary names field in the response's Vary, once whatever the case, beside the values it holds; a response whose body depends on a request field calls it, so a shared cache does not serve one client's representation to another. A nil response is left alone. */
func AddVary(response httpcontract.Response, field string) {
    if true == exception.IsNil(response) {
        return
    }

    headers := response.Headers()
    if nil == headers {
        headers = make(nethttp.Header)
    }

    internal.AddVaryField(headers, field)
    response.SetHeaders(headers)
}
