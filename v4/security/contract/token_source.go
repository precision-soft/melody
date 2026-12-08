package contract

import (
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    httpcontract "github.com/precision-soft/melody/v4/http/contract"
)

/* TokenSource reads the caller of a request; see .documentation/package/SECURITY.md. */
type TokenSource interface {
    Name() string

    /* Stateless reports that the source reads only a credential the caller presents on every request. */
    Stateless() bool

    Resolve(runtimeInstance containercontract.Runtime, request httpcontract.Request) (Token, error)
}
