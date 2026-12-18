package outbox

import (
    "math"
    "strconv"
    "time"

    "github.com/precision-soft/melody/v4/bound"
    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
    lockcontract "github.com/precision-soft/melody/v4/lock/contract"
    messagebuscontract "github.com/precision-soft/melody/v4/messagebus/contract"
)

const defaultLockNameSuffix = ":outbox:relay"

const outboxMessageIdPrefix = "melody-outbox-"

/* bounds both batch-size doors, since a batch size sizes a slice pre-allocation */
const maximumBatchSize = 100000

/* head-room above the send-failure retries, so only a crash-poison row trips the cap */
const defaultMaxDeliveryAttemptsFactor = 2

var relayLockTtlRule = bound.Rule[time.Duration]{
    Name:    "RelayConfig.LockTtl",
    Default: 30 * time.Second,
    Minimum: bound.TtlMinimum,
}

var relayVisibilityTimeoutRule = bound.Rule[time.Duration]{
    Name:    "RelayConfig.VisibilityTimeout",
    Default: DefaultClaimVisibility,
    Minimum: bound.TtlMinimum,
}

var relayBatchSizeRule = bound.Rule[int]{
    Name:    "RelayConfig.BatchSize",
    Default: DefaultClaimLimit,
    Minimum: 1,
    Maximum: maximumBatchSize,
}

var claimLimitRule = bound.Rule[int]{
    Name:    "ClaimOptions.Limit",
    Default: DefaultClaimLimit,
    Minimum: 1,
    Maximum: maximumBatchSize,
}

/* below the relay's own floor, as the store door took any positive visibility before it was a bound value */
var claimVisibilityRule = bound.Rule[time.Duration]{
    Name:    "ClaimOptions.Visibility",
    Default: DefaultClaimVisibility,
    Minimum: bound.TimeoutMinimum,
}

var relayMaxAttemptsRule = bound.Rule[int]{
    Name:    "RelayConfig.MaxAttempts",
    Default: 12,
    Minimum: 1,
}

var relayMaxDeliveryAttemptsRule = bound.Rule[int]{
    Name:    "RelayConfig.MaxDeliveryAttempts",
    Minimum: 1,
}

var relayBackoffRule = bound.BackoffRule{
    Name:           "RelayConfig.Backoff",
    InitialDefault: 15 * time.Second,
    MaxDefault:     10 * time.Minute,
    FactorDefault:  2,
}

var relayUnavailableBackoffRule = bound.BackoffRule{
    Name:           "RelayConfig.UnavailableBackoff",
    InitialDefault: 15 * time.Second,
    MaxDefault:     time.Minute,
    FactorDefault:  2,
}

var relayResolutionTimeoutRule = bound.Rule[time.Duration]{
    Name:    "RelayConfig.ResolutionTimeout",
    Default: 5 * time.Second,
    Minimum: bound.TimeoutMinimum,
}

type resolvedRelay struct {
    Repository          Repository
    Transport           messagebuscontract.Transport
    Codec               MessageCodec
    Locker              lockcontract.Locker
    LockerFailureOpen   bool
    LockName            string
    TransportName       string
    LockTtl             time.Duration
    VisibilityTimeout   time.Duration
    BatchSize           int
    MaxAttempts         int
    MaxDeliveryAttempts int
    Backoff             bound.ResolvedBackoff
    ResolutionTimeout   time.Duration
    UnavailableBackoff  bound.ResolvedBackoff
}

func resolveRelayConfig(config RelayConfig) (resolvedRelay, error) {
    if transportErr := validateTransportName(config.TransportName, "RelayConfig.TransportName"); nil != transportErr {
        return resolvedRelay{}, transportErr
    }

    if true == config.LockerFailureOpen && nil == config.Locker {
        return resolvedRelay{}, exception.NewError(
            "the outbox relay is handed a locker failure mode and has no locker",
            exceptioncontract.Context{"field": "RelayConfig.LockerFailureOpen", "requires": "RelayConfig.Locker"},
            nil,
        )
    }

    resolved := resolvedRelay{
        Locker:            config.Locker,
        LockerFailureOpen: config.LockerFailureOpen,
        LockName:          config.LockName,
        TransportName:     config.TransportName,
    }

    durations := []struct {
        limit  bound.Duration
        rule   bound.Rule[time.Duration]
        target *time.Duration
    }{
        {limit: config.LockTtl, rule: relayLockTtlRule, target: &resolved.LockTtl},
        {limit: config.VisibilityTimeout, rule: relayVisibilityTimeoutRule, target: &resolved.VisibilityTimeout},
        {limit: config.ResolutionTimeout, rule: relayResolutionTimeoutRule, target: &resolved.ResolutionTimeout},
    }

    for _, duration := range durations {
        value, resolveErr := bound.Resolve(duration.limit, duration.rule)
        if nil != resolveErr {
            return resolvedRelay{}, resolveErr
        }

        *duration.target = value.Value
    }

    batchSize, batchSizeErr := bound.Resolve(config.BatchSize, relayBatchSizeRule)
    if nil != batchSizeErr {
        return resolvedRelay{}, batchSizeErr
    }

    resolved.BatchSize = batchSize.Value

    maxAttempts, maxAttemptsErr := bound.Resolve(config.MaxAttempts, relayMaxAttemptsRule)
    if nil != maxAttemptsErr {
        return resolvedRelay{}, maxAttemptsErr
    }

    resolved.MaxAttempts = maxAttempts.Value

    maxDeliveryAttempts, maxDeliveryAttemptsErr := resolveMaxDeliveryAttempts(config.MaxDeliveryAttempts, resolved.MaxAttempts)
    if nil != maxDeliveryAttemptsErr {
        return resolvedRelay{}, maxDeliveryAttemptsErr
    }

    resolved.MaxDeliveryAttempts = maxDeliveryAttempts

    backoff, backoffErr := bound.ResolveBackoff(config.Backoff, relayBackoffRule)
    if nil != backoffErr {
        return resolvedRelay{}, backoffErr
    }

    resolved.Backoff = backoff

    unavailableBackoff, unavailableBackoffErr := bound.ResolveBackoff(config.UnavailableBackoff, relayUnavailableBackoffRule)
    if nil != unavailableBackoffErr {
        return resolvedRelay{}, unavailableBackoffErr
    }

    resolved.UnavailableBackoff = unavailableBackoff

    return resolved, nil
}

/* every send-failure retry re-claims the row and counts toward the cap, so a cap at or below MaxAttempts would dead-letter a retrying row */
func resolveMaxDeliveryAttempts(limit bound.Count, maxAttempts int) (int, error) {
    if true == limit.IsAbsent() {
        /* saturated: a wrapped product would be negative and dead-letter every row */
        if maxAttempts > math.MaxInt/defaultMaxDeliveryAttemptsFactor {
            return math.MaxInt, nil
        }

        return defaultMaxDeliveryAttemptsFactor * maxAttempts, nil
    }

    resolved, resolveErr := bound.Resolve(limit, relayMaxDeliveryAttemptsRule)
    if nil != resolveErr {
        return 0, resolveErr
    }

    if math.MaxInt == maxAttempts {
        return 0, exception.NewError(
            "no max delivery attempts can exceed the max attempts",
            exceptioncontract.Context{
                "field":     "RelayConfig.MaxDeliveryAttempts",
                "value":     strconv.Itoa(resolved.Value),
                "flooredBy": "RelayConfig.MaxAttempts",
            },
            nil,
        )
    }

    if resolved.Value <= maxAttempts {
        return 0, exception.NewError(
            "the max delivery attempts do not exceed the max attempts",
            exceptioncontract.Context{
                "field":     "RelayConfig.MaxDeliveryAttempts",
                "value":     strconv.Itoa(resolved.Value),
                "minimum":   strconv.Itoa(maxAttempts + 1),
                "flooredBy": "RelayConfig.MaxAttempts",
            },
            nil,
        )
    }

    return resolved.Value, nil
}
