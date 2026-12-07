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

/* TokenTtlRule is the reading every token store gives the ttl of a Put: a value of at least 1s, or unlimited for a token kept until it is deleted or revoked. It has no default, since a stored token declares how long it is honoured, so ResolveTokenTtl refuses an absent ttl before the rule is consulted. */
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

/* RevocableTokenStore stores tokens that can be individually withdrawn. Every door takes the caller's runtime first and refuses a nil one; a store that could not answer returns an error carrying exception.MarkInfrastructureFailure, an argument the door refuses an unmarked one. Every door runs under the runtime's context and refuses one already done with an error carrying it, marked, so a compensation that must outlive the request, a revocation or the withdraw of a token just minted, is called on a runtime whose context is detached from the request's cancellation by context.WithoutCancel, through a security.BoundTokenStore bound to that runtime. Put and RevokeAll refuse a user or a device identifier that is not valid UTF-8 or is longer than the store's identifier bound, 255 bytes by default in the framework's stores; RevocationGeneration refuses neither identifier and answers, for one no write could have stored, the user's generation alone, since a read on the request path of every token must not fail where the write already refused. Put stores the claims under the ttl, read against TokenTtlRule: an absent ttl and one below the minimum are refused by every implementation, since a lapsed remaining lifetime must not become forever, and unlimited stores the token with no expiry. Put stamps the token with its account's current RevocationGeneration in the same atomic step as the write, so a RevokeAll lands either before the stamp, and the token carries the new generation, or after the write, and the token is revoked. DeleteByUser and PurgeExpired answer what they removed before a failure beside the error. */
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

/* RevocationGeneration is where a token stands against its account's revocations: the user's counter and the counter of the token's device, each raised by one by a RevokeAll of its scope and never lowered, and the incarnation of the state that holds them. A token carries the generation current when it was issued and is revoked once the current one differs from it, so a revocation reads no clock: a token issued right after a RevokeAll carries the new generation and is honoured, and one issued before it is revoked whatever instant its issuer's clock stamped. A carried generation ahead of the current one, a counter the store lost, is refused as well, failing closed. */
type RevocationGeneration struct {
    User uint64 `json:"user"`

    Device uint64 `json:"device"`

    /* Incarnation names the state the counters live in, drawn at random when the store creates it: a store that lost its counters, a flushed or evicted redis hash, a reset namespace or a restarted process's memory, answers another one, so a token stamped before the loss, a stateless one included, differs and is revoked rather than handed back by counters that started again from zero. A store answers a non-empty incarnation, the same one for as long as it keeps the counters. */
    Incarnation string `json:"incarnation"`
}

/* RevokedBy answers whether a token carrying this generation is revoked under the current one: any difference revokes it. */
func (instance RevocationGeneration) RevokedBy(current RevocationGeneration) bool {
    return instance != current
}

/* RevocationGenerationStore raises and reads the revocation generations; RevocationGeneration answers the user's counter and, under a DeviceIdentifier, the device's, with the incarnation of the state that holds them, and refuses no identifier Put and RevokeAll refuse. RevokeAll raises the user's counter, or the device's one alone under a DeviceIdentifier, atomically, and answers the generation it left current, so every token issued before it is revoked and every token issued after it is not. */
type RevocationGenerationStore interface {
    RevokeAll(runtimeInstance containercontract.Runtime, userIdentifier string, options RevocationOptions) (RevocationGeneration, error)
    RevocationGeneration(runtimeInstance containercontract.Runtime, userIdentifier string, options RevocationOptions) (RevocationGeneration, error)
}

/* GenerationRevocableTokenStore is the store a token door takes: it stores, resolves and deletes tokens and revokes them by generation, a stored token refused once its user's or its device's counter moved past the generations it was stamped with. */
type GenerationRevocableTokenStore interface {
    RevocableTokenStore
    RevocationGenerationStore
}
