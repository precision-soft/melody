package security

import (
    "sync"
    "time"

    "github.com/precision-soft/melody/v4/bound"
    "github.com/precision-soft/melody/v4/clock"
    clockcontract "github.com/precision-soft/melody/v4/clock/contract"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
    securitycontract "github.com/precision-soft/melody/v4/security/contract"
)

/* InMemoryNonceGuardConfig is what the in-process guard declares at construction; the zero value is the default. */
type InMemoryNonceGuardConfig struct {
    /* MaxEntries bounds the nonces remembered at once, 100,000 by default; see .documentation/package/SECURITY.md. */
    MaxEntries bound.Count

    /* PurgeInterval is how often the lapsed entries are swept, so distinct nonces at volume do not pay an O(n) sweep on every Remember: 1s by default, at least 1ms, unlimited refused. Correctness never depends on the sweep, since every read checks the entry's expiry. */
    PurgeInterval bound.Duration

    /* Clock is where the expiries are stamped and read; nil is the system clock. */
    Clock clockcontract.Clock
}

var memoryNonceGuardMaxEntriesRule = bound.Rule[int]{
    Name:              "InMemoryNonceGuardConfig.MaxEntries",
    Default:           100_000,
    Minimum:           1,
    UnlimitedAdmitted: true,
}

var memoryNonceGuardPurgeIntervalRule = bound.Rule[time.Duration]{
    Name:    "InMemoryNonceGuardConfig.PurgeInterval",
    Default: time.Second,
    Minimum: bound.TimeoutMinimum,
}

/* NewInMemoryNonceGuard resolves the configuration, panicking on a field below its minimum by name, and builds the guard. */
func NewInMemoryNonceGuard(config InMemoryNonceGuardConfig) *InMemoryNonceGuard {
    maxEntries, maxEntriesErr := bound.Resolve(config.MaxEntries, memoryNonceGuardMaxEntriesRule)
    if nil != maxEntriesErr {
        exception.Panic(exception.FromError(maxEntriesErr))
    }

    purgeInterval, purgeIntervalErr := bound.Resolve(config.PurgeInterval, memoryNonceGuardPurgeIntervalRule)
    if nil != purgeIntervalErr {
        exception.Panic(exception.FromError(purgeIntervalErr))
    }

    clockInstance, clockErr := clock.ResolveOptionalClock(config.Clock, "memory nonce guard", "InMemoryNonceGuardConfig.Clock")
    if nil != clockErr {
        exception.Panic(exception.FromError(clockErr))
    }

    /* 0 is the unlimited ceiling */
    return &InMemoryNonceGuard{
        clock:         clockInstance,
        maxEntries:    maxEntries.Value,
        purgeInterval: purgeInterval.Value,
        expiryByNonce: map[string]time.Time{},
    }
}

/* InMemoryNonceGuard is an in-process NonceGuard, for single-instance deployments, tests and local development. */
type InMemoryNonceGuard struct {
    clock         clockcontract.Clock
    maxEntries    int
    purgeInterval time.Duration
    mutex         sync.Mutex
    expiryByNonce map[string]time.Time
    lastPurge     time.Time

    /* earliestExpiry is the soonest expiry among the remembered nonces, so a guard at its ceiling sweeps only once an entry can have lapsed rather than walking the whole map on every refused call */
    earliestExpiry time.Time
}

func (instance *InMemoryNonceGuard) Remember(
    runtimeInstance containercontract.Runtime,
    nonce string,
    ttl bound.Duration,
) (bool, error) {
    if refusal := containercontract.RefuseNilRuntime(runtimeInstance, "security.InMemoryNonceGuard.Remember"); nil != refusal {
        return false, refusal
    }

    resolvedTtl, err := securitycontract.ResolveNonceTtl(ttl)
    if nil != err {
        return false, err
    }

    now := instance.clock.Now()

    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    if now.Sub(instance.lastPurge) >= instance.purgeInterval {
        instance.purgeExpired(now)
        instance.lastPurge = now
    }

    if expiry, exists := instance.expiryByNonce[nonce]; true == exists && true == expiry.After(now) {
        return true, nil
    }

    if 0 < instance.maxEntries && len(instance.expiryByNonce) >= instance.maxEntries {
        if false == now.Before(instance.earliestExpiry) {
            instance.purgeExpired(now)
            instance.lastPurge = now
        }

        if len(instance.expiryByNonce) >= instance.maxEntries {
            return false, exception.NewError(
                "the nonce guard is full",
                exceptioncontract.Context{
                    "field":      memoryNonceGuardMaxEntriesRule.Name,
                    "maxEntries": instance.maxEntries,
                },
                nil,
            )
        }
    }

    expiry := now.Add(resolvedTtl)
    instance.expiryByNonce[nonce] = expiry

    if true == instance.earliestExpiry.IsZero() || true == expiry.Before(instance.earliestExpiry) {
        instance.earliestExpiry = expiry
    }

    return false, nil
}

func (instance *InMemoryNonceGuard) purgeExpired(now time.Time) {
    earliestExpiry := time.Time{}
    for nonce, expiry := range instance.expiryByNonce {
        if false == expiry.After(now) {
            delete(instance.expiryByNonce, nonce)

            continue
        }

        if true == earliestExpiry.IsZero() || true == expiry.Before(earliestExpiry) {
            earliestExpiry = expiry
        }
    }

    instance.earliestExpiry = earliestExpiry
}

var _ securitycontract.NonceGuard = (*InMemoryNonceGuard)(nil)
