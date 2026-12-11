package contract

import (
    containercontract "github.com/precision-soft/melody/v4/container/contract"
)

/* Impersonating is implemented by a token whose visible principal is an impersonated user while the admin who initiated the switch is the one authenticated; consumers type-assert it to audit both identities. */
type Impersonating interface {
    Impersonator() (Token, bool)
}

/* ImpersonatedUserResolver resolves the token of the user an admin is switching to; see .documentation/package/SECURITY.md. */
type ImpersonatedUserResolver interface {
    ResolveImpersonatedUser(runtimeInstance containercontract.Runtime, identifier string) (Token, error)
}
