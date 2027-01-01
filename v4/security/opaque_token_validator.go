package security

import (
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/exception"
    securitycontract "github.com/precision-soft/melody/v4/security/contract"
)

/* OpaqueTokenValidatorConfig is empty; it keeps the constructor open to a later option. */
type OpaqueTokenValidatorConfig struct{}

func NewOpaqueTokenValidator(store securitycontract.TokenStore, config OpaqueTokenValidatorConfig) *OpaqueTokenValidator {
    if true == exception.IsNil(store) {
        exception.Panic(exception.NewError("token store is nil", nil, nil))
    }

    return &OpaqueTokenValidator{
        store: store,
    }
}

type OpaqueTokenValidator struct {
    store securitycontract.TokenStore
}

func (instance *OpaqueTokenValidator) Validate(
    runtimeInstance containercontract.Runtime,
    tokenString string,
) (securitycontract.Claims, error) {
    claims, found, lookupErr := instance.store.Lookup(runtimeInstance, tokenString)
    if nil != lookupErr {
        /* a store that cannot answer is the platform's failure, marked so the bearer source logs it as an incident */
        return securitycontract.Claims{}, exception.NewError(
            "opaque token lookup failed",
            nil,
            exception.MarkInfrastructureFailure(lookupErr),
        )
    }

    if false == found {
        return securitycontract.Claims{}, exception.NewError("opaque token was not found", nil, nil)
    }

    if "" == claims.UserIdentifier {
        return securitycontract.Claims{}, exception.NewError("opaque token has an empty subject", nil, nil)
    }

    return claims, nil
}

var _ securitycontract.TokenValidator = (*OpaqueTokenValidator)(nil)
