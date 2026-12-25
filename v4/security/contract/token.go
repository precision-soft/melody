package contract

import (
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    httpcontract "github.com/precision-soft/melody/v4/http/contract"
)

type Token interface {
    IsAuthenticated() bool

    UserIdentifier() string

    Roles() []string

    Scope() map[string]any

    Attributes() map[string]any
}

/* AuthenticationUnavailable marks the token answered when a presented credential could not be checked. */
type AuthenticationUnavailable interface {
    AuthenticationUnavailableCause() error
}

/* CredentialRefused marks the token answered for a presented bearer credential its checks refused. */
type CredentialRefused interface {
    CredentialRefused() bool
}

/* TokenResolver answers the request's token through the runtime it is handed; an error is answered as a token source's, refused with its status, 500 for a plain one and the unavailable reading for one carrying exception.MarkInfrastructureFailure, and a typed nil error is no error. */
type TokenResolver func(runtimeInstance containercontract.Runtime, request httpcontract.Request) (Token, error)
