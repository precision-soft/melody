package contract

import (
    containercontract "github.com/precision-soft/melody/v4/container/contract"
)

/* RequestSigner signs a request the client is about to send, over the exact bytes it sends: the method, the path with its query, and the body after it was encoded. The answered header is written on the request; a request that already carries a header of that name is refused. */
type RequestSigner interface {
    SignRequest(runtimeInstance containercontract.Runtime, request SignableRequest) (SignedHeader, error)
}

/* SignableRequest is what a RequestSigner signs. Path is the request target the request line carries, the escaped path and its query as net/http's URL.RequestURI writes them: "/" for no path, a "?" kept when the query is empty; Body is the body as sent, nil for none. */
type SignableRequest struct {
    Method string
    Path   string
    Body   []byte
}

/* SignedHeader is the header a RequestSigner answers. */
type SignedHeader struct {
    Name  string
    Value string
}
