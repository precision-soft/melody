package http

import (
    nethttp "net/http"
    "strings"

    httpcontract "github.com/precision-soft/melody/v3/http/contract"
    "github.com/precision-soft/melody/v3/internal"
)

/* addVary names field in the response's Vary once whatever the case, beside the values it holds, so a shared cache does not serve one client's representation to another; a Vary of "*" already names every field */
func addVary(response httpcontract.Response, field string) {
    if true == internal.IsNilInterface(response) {
        return
    }

    headers := response.Headers()
    if nil == headers {
        headers = make(nethttp.Header)
    }

    addVaryField(headers, field)
    response.SetHeaders(headers)
}

func addVaryField(headers nethttp.Header, field string) {
    for _, existing := range headers.Values("Vary") {
        for _, token := range strings.Split(existing, ",") {
            trimmedToken := strings.TrimSpace(token)
            if "*" == trimmedToken || true == strings.EqualFold(trimmedToken, field) {
                return
            }
        }
    }

    headers.Add("Vary", field)
}
