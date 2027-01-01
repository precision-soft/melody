package contract

import (
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    httpcontract "github.com/precision-soft/melody/v4/http/contract"
)

/* Authenticator reads the credentials of a request it Supports; see .documentation/package/SECURITY.md. */
type Authenticator interface {
    Supports(request httpcontract.Request) bool

    /* Authenticate reads its stores and services through the runtime it is handed, the request's. */
    Authenticate(runtimeInstance containercontract.Runtime, request httpcontract.Request) (Token, error)
}
