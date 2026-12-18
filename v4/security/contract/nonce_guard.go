package contract

import (
    "time"

    "github.com/precision-soft/melody/v4/bound"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
)

/* NonceTtlRule is the reading every guard gives the ttl of a Remember, at least 1ms, no default, no unlimited. */
func NonceTtlRule() bound.Rule[time.Duration] {
    return bound.Rule[time.Duration]{
        Name:    "NonceGuard.Remember.ttl",
        Minimum: bound.TimeoutMinimum,
    }
}

/* ResolveNonceTtl decides the ttl of a Remember against NonceTtlRule; an absent ttl, a value below the minimum and unlimited are refused, naming the ttl. */
func ResolveNonceTtl(ttl bound.Duration) (time.Duration, error) {
    if true == ttl.IsAbsent() {
        return 0, exception.NewError(
            "the nonce ttl is required",
            exceptioncontract.Context{
                "field": NonceTtlRule().Name,
            },
            nil,
        )
    }

    resolved, err := bound.Resolve(ttl, NonceTtlRule())
    if nil != err {
        return 0, err
    }

    return resolved.Value, nil
}

/* NonceGuard remembers single-use values and reports a replay; see .documentation/package/SECURITY.md. */
type NonceGuard interface {
    Remember(runtimeInstance containercontract.Runtime, nonce string, ttl bound.Duration) (bool, error)
}
