package contract

import (
    "time"

    "github.com/precision-soft/melody/v4/bound"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
)

type TokenStore interface {
    Lookup(runtimeInstance containercontract.Runtime, tokenString string) (Claims, bool, error)
}

/* TokenTtlRule is the reading every token store gives the ttl of a Put, at least 1s or unlimited. */
func TokenTtlRule() bound.Rule[time.Duration] {
    return bound.Rule[time.Duration]{
        Name:              "RevocableTokenStore.Put.ttl",
        Minimum:           bound.TtlMinimum,
        UnlimitedAdmitted: true,
    }
}

/* ResolveTokenTtl decides the ttl of a Put against TokenTtlRule and answers the expiry to apply, 0 for a token with none; an absent ttl and a value below the minimum are refused, naming the ttl. */
func ResolveTokenTtl(ttl bound.Duration) (time.Duration, error) {
    if true == ttl.IsAbsent() {
        return 0, exception.NewError(
            "the token ttl is required",
            exceptioncontract.Context{
                "field": TokenTtlRule().Name,
            },
            nil,
        )
    }

    resolved, err := bound.Resolve(ttl, TokenTtlRule())
    if nil != err {
        return 0, err
    }

    if true == resolved.Unlimited {
        return 0, nil
    }

    return resolved.Value, nil
}

/* RevocableTokenStore stores tokens that can be withdrawn one by one or per account; see .documentation/package/SECURITY.md. */
type RevocableTokenStore interface {
    TokenStore
    Put(runtimeInstance containercontract.Runtime, tokenString string, claims Claims, ttl bound.Duration) error
    Delete(runtimeInstance containercontract.Runtime, tokenString string) error
    DeleteByUser(runtimeInstance containercontract.Runtime, userIdentifier string) (int, error)
    PurgeExpired(runtimeInstance containercontract.Runtime) (int, error)
}

/* RevocationOptions scopes a revocation beside its user. */
type RevocationOptions struct {
    /* DeviceIdentifier names one device of the user, valid UTF-8 as the user is; left out, the revocation is the whole user's. */
    DeviceIdentifier string
}

/* RevocationGeneration is where a token stands against its account's revocations. */
type RevocationGeneration struct {
    User uint64 `json:"user"`

    Device uint64 `json:"device"`

    /* Incarnation names the state the revocation counters live in; see .documentation/package/SECURITY.md. */
    Incarnation string `json:"incarnation"`
}

/* RevokedBy answers whether a token carrying this generation is revoked under the current one: any difference revokes it. */
func (instance RevocationGeneration) RevokedBy(current RevocationGeneration) bool {
    return instance != current
}

/* RevocationGenerationStore raises and reads the revocation generations; see .documentation/package/SECURITY.md. */
type RevocationGenerationStore interface {
    RevokeAll(runtimeInstance containercontract.Runtime, userIdentifier string, options RevocationOptions) (RevocationGeneration, error)
    RevocationGeneration(runtimeInstance containercontract.Runtime, userIdentifier string, options RevocationOptions) (RevocationGeneration, error)
}

/* GenerationRevocableTokenStore is the store a token door takes: it stores, resolves and deletes tokens and revokes them by generation, a stored token refused once its user's or its device's counter moved past the generations it was stamped with. */
type GenerationRevocableTokenStore interface {
    RevocableTokenStore
    RevocationGenerationStore
}
