package contract

import (
    nethttp "net/http"

    containercontract "github.com/precision-soft/melody/v4/container/contract"
)

/* RequestSigner signs a request the client is about to send, over the exact bytes it sends: the method, the host, the path with its query, the headers and the body after it was encoded. Every answered header is written on the request; a request that already carries a header of one of those names is refused. */
type RequestSigner interface {
    SignRequest(runtimeInstance containercontract.Runtime, request SignableRequest) (SignedRequest, error)
}

/* SignableRequest is what a RequestSigner signs. Host is the authority the request is sent to, its port included when the url names one; Path is the request target the request line carries, the escaped path and its query as net/http's URL.RequestURI writes them: "/" for no path, a "?" kept when the query is empty; Headers is a copy of the headers set before signing; Body is the body as sent, nil for none. */
type SignableRequest struct {
    Method  string
    Host    string
    Path    string
    Headers nethttp.Header
    Body    []byte
}

/* SignedRequest is what a RequestSigner answers: the headers to write on the request, at least one. */
type SignedRequest struct {
    Headers nethttp.Header
}
