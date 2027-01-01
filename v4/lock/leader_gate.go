package lock

import (
    "context"
    "fmt"
    "math"
    "runtime/debug"
    "sync"
    "sync/atomic"
    "time"

    "github.com/precision-soft/melody/v4/bound"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/container/runtime"
    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
    lockcontract "github.com/precision-soft/melody/v4/lock/contract"
    "github.com/precision-soft/melody/v4/logging"
    loggingcontract "github.com/precision-soft/melody/v4/logging/contract"
)

/* leaderRetryFloor floors the derived RetryInterval, so a short lease does not campaign many times a second while another instance leads. */
const leaderRetryFloor = 1 * time.Second

/* LeaderGateConfig is what a gate declares beyond its locker and its lock name; every zero value is the default, the intervals derived from the ttl. */
type LeaderGateConfig struct {
    /* Ttl is the lease a term holds and renews: 30s by default, at least 2ms, unlimited selecting a session-style lock (MySQL GET_LOCK, PostgreSQL advisory), which has no lease to extend and is probed instead, and refused at construction by a locker whose CreateLock refuses it. */
    Ttl bound.Duration

    /* RetryInterval is the pause between failed campaigns while another instance leads: half the ttl, at least 1s, by default, 1s under a session-style lock; at least 1ms when set; unlimited refused. */
    RetryInterval bound.Duration

    /* RefreshInterval is the renewal cadence while leading: half the ttl by default, 15s under a session-style lock; at least 1ms, and at most half the ttl, since a slower cadence lets the lease lapse before its first renewal; unlimited refused. */
    RefreshInterval bound.Duration

    /* MaxConsecutiveRefreshFailures is how many renewals in a row may fail before the gate leaves its term, 3 by default. */
    MaxConsecutiveRefreshFailures bound.Count

    /* MaxCampaignBackoff caps the doubling pause between campaigns that could not ask the store who leads, so a persistent outage neither tight-loops the gate nor pushes re-election out indefinitely: 1m by default, never below RetryInterval, at least 1ms, unlimited refused. */
    MaxCampaignBackoff bound.Duration

    /* StopRenewalLimit is how long after the stop the lease is still renewed while OnElected winds down, so no peer is elected meanwhile: 30s by default, never below RefreshInterval, unlimited renewing until the hook returns. */
    StopRenewalLimit bound.Duration

    /* OnElected runs once the gate leads, the renewal already running, under a context cancelled when the lease is lost; a panic ends the term and reaches OnLost as the cause. */
    OnElected func(runtimeInstance containercontract.Runtime)

    /* OnLost runs once leadership is lost to a failed renewal or a panic of OnElected, never on a clean shutdown; left nil, the gate logs the lost term. */
    OnLost func(runtimeInstance containercontract.Runtime, cause error)

    /* OnCampaignError runs on the Run goroutine for every campaign that could not ask the store, a log when nil. */
    OnCampaignError func(runtimeInstance containercontract.Runtime, cause error)
}

var leaderGateTtlRule = bound.Rule[time.Duration]{
    Name:              "LeaderGateConfig.Ttl",
    Default:           lockcontract.LockTtlRule().Default,
    Minimum:           minimumLeaseTtl,
    UnlimitedAdmitted: true,
}

var leaderGateMaxConsecutiveRefreshFailuresRule = bound.Rule[int]{
    Name:              "LeaderGateConfig.MaxConsecutiveRefreshFailures",
    Default:           3,
    Minimum:           1,
    UnlimitedAdmitted: true,
}

var leaderGateMaxCampaignBackoffRule = bound.Rule[time.Duration]{
    Name:    "LeaderGateConfig.MaxCampaignBackoff",
    Default: 1 * time.Minute,
    Minimum: bound.TimeoutMinimum,
}

type leaderGateSettings struct {
    ttl                           time.Duration
    sessionMode                   bool
    retryInterval                 time.Duration
    refreshInterval               time.Duration
    maxConsecutiveRefreshFailures int
    refreshFailuresUnlimited      bool
    maxCampaignBackoff            time.Duration
    stopRenewalLimit              bound.Resolved[time.Duration]
    onElected                     func(runtimeInstance containercontract.Runtime)
    onLost                        func(runtimeInstance containercontract.Runtime, cause error)
    onCampaignError               func(runtimeInstance containercontract.Runtime, cause error)
}

/* NewLeaderGate builds a gate campaigning for the named lock. The configuration is resolved here, and a refusal panics naming the field, an unlimited ttl a lease locker's CreateLock refuses included. */
func NewLeaderGate(locker lockcontract.Locker, name string, config LeaderGateConfig) *LeaderGate {
    if true == exception.IsNil(locker) {
        exception.Panic(exception.NewError("leader gate locker is nil", nil, nil))
    }

    if "" == name {
        exception.Panic(exception.NewError("leader gate lock name is empty", nil, nil))
    }

    settings, err := resolveLeaderGateConfig(config)
    if nil != err {
        exception.Panic(exception.FromError(err))
    }

    gate := &LeaderGate{
        locker:     locker,
        name:       name,
        settings:   settings,
        timeAnchor: time.Now(),
    }

    /* the lock is created once here to read the locker's refusal at construction, a decorated locker's included; a campaign creates its own, each minting a new fencing token */
    if _, createErr := CreateLock(locker, name, lockcontract.CreateLockOptions{Ttl: gate.lockTtl()}); nil != createErr {
        message := "the leader gate locker refused its lock"
        if true == exception.ChainIs(createErr, lockcontract.ErrUnlimitedTtlRefused) {
            message = "an unlimited leader gate ttl needs a session-style locker"
        }

        refusalContext := constructionRefusalContext(createErr, leaderGateTtlRule.Name)
        refusalContext["name"] = name

        exception.Panic(
            exception.NewError(
                message,
                refusalContext,
                createErr,
            ),
        )
    }

    return gate
}

const leaderGateStopRenewalLimitField = "LeaderGateConfig.StopRenewalLimit"

func resolveLeaderGateConfig(config LeaderGateConfig) (leaderGateSettings, error) {
    ttl, ttlErr := bound.Resolve(config.Ttl, leaderGateTtlRule)
    if nil != ttlErr {
        return leaderGateSettings{}, ttlErr
    }

    derivedRetryInterval := leaderRetryFloor
    derivedRefreshInterval := defaultSessionProbeInterval
    if false == ttl.Unlimited {
        derivedRetryInterval = max(ttl.Value/2, leaderRetryFloor)
        derivedRefreshInterval = max(ttl.Value/2, minimumRefreshInterval)
    }

    retryInterval, retryIntervalErr := bound.Resolve(
        config.RetryInterval,
        bound.Rule[time.Duration]{Name: "LeaderGateConfig.RetryInterval", Default: derivedRetryInterval, Minimum: bound.TimeoutMinimum},
    )
    if nil != retryIntervalErr {
        return leaderGateSettings{}, retryIntervalErr
    }

    refreshInterval, refreshIntervalErr := bound.Resolve(
        config.RefreshInterval,
        bound.Rule[time.Duration]{Name: "LeaderGateConfig.RefreshInterval", Default: derivedRefreshInterval, Minimum: minimumRefreshInterval},
    )
    if nil != refreshIntervalErr {
        return leaderGateSettings{}, refreshIntervalErr
    }

    /* a cadence slower than half the lease lets the lease lapse before the first renewal, so a second instance could lead too; the derived cadence is the ceiling, floored like it */
    if false == ttl.Unlimited && refreshInterval.Value > derivedRefreshInterval {
        return leaderGateSettings{}, exception.NewError(
            "the refresh interval exceeds half the lease",
            exceptioncontract.Context{
                "field":   "LeaderGateConfig.RefreshInterval",
                "value":   refreshInterval.Value.String(),
                "maximum": derivedRefreshInterval.String(),
            },
            nil,
        )
    }

    maxConsecutiveRefreshFailures, maxConsecutiveRefreshFailuresErr := bound.Resolve(config.MaxConsecutiveRefreshFailures, leaderGateMaxConsecutiveRefreshFailuresRule)
    if nil != maxConsecutiveRefreshFailuresErr {
        return leaderGateSettings{}, maxConsecutiveRefreshFailuresErr
    }

    if true == ttl.Unlimited && true == maxConsecutiveRefreshFailures.Unlimited {
        return leaderGateSettings{}, exception.NewError(
            "an unlimited refresh failure threshold leaves a session-style lock no signal to end a term",
            exceptioncontract.Context{
                "field":       leaderGateMaxConsecutiveRefreshFailuresRule.Name,
                "besideField": leaderGateTtlRule.Name,
            },
            nil,
        )
    }

    maxCampaignBackoff, maxCampaignBackoffErr := bound.Resolve(config.MaxCampaignBackoff, leaderGateMaxCampaignBackoffRule)
    if nil != maxCampaignBackoffErr {
        return leaderGateSettings{}, maxCampaignBackoffErr
    }

    stopRenewalLimit, stopRenewalLimitErr := resolveStopRenewalLimit(leaderGateStopRenewalLimitField, config.StopRenewalLimit, refreshInterval.Value, ttl.Unlimited)
    if nil != stopRenewalLimitErr {
        return leaderGateSettings{}, stopRenewalLimitErr
    }

    return leaderGateSettings{
        ttl:                           ttl.Value,
        sessionMode:                   ttl.Unlimited,
        retryInterval:                 retryInterval.Value,
        refreshInterval:               refreshInterval.Value,
        maxConsecutiveRefreshFailures: maxConsecutiveRefreshFailures.Value,
        refreshFailuresUnlimited:      maxConsecutiveRefreshFailures.Unlimited,
        maxCampaignBackoff:            maxCampaignBackoff.Value,
        stopRenewalLimit:              stopRenewalLimit,
        onElected:                     config.OnElected,
        onLost:                        config.OnLost,
        onCampaignError:               config.OnCampaignError,
    }, nil
}

/* LeaderGate campaigns for the named lock, renews it while leading, re-campaigns when a renewal fails and releases it on shutdown; an unlimited ttl selects a session-style lock, whose renewal is a liveness probe. */
type LeaderGate struct {
    locker   lockcontract.Locker
    name     string
    settings leaderGateSettings

    /* the lease deadline is stored as an offset from this monotonic instant, so a backwards wall-clock step cannot extend perceived leadership past the real lease */
    timeAnchor time.Time

    /* inTerm marks a term entered and not yet left; leaseExpiry is the instant the held lease lapses, as nanoseconds since timeAnchor, and zero outside a term. The flag alone cannot expire, and the deadline alone cannot tell an untaken lock from a lease still running out. */
    inTerm      atomic.Bool
    leaseExpiry atomic.Int64
}

/* saturated, since the ttl has no maximum and a wrapped sum is a lease already lapsed */
func (instance *LeaderGate) leaseExpiryOffset(issuedAt time.Time, ttl time.Duration) int64 {
    return int64(min(issuedAt.Sub(instance.timeAnchor), math.MaxInt64-ttl) + ttl)
}

/* IsLeader answers from the lease: the gate leads while it is inside a term and the lease it took or last renewed is still in the future, so a renewal that never answers cannot keep it leading. In session mode (an unlimited ttl) there is no lease, and the term is the whole answer. */
func (instance *LeaderGate) IsLeader() bool {
    if false == instance.inTerm.Load() {
        return false
    }

    if true == instance.settings.sessionMode {
        return true
    }

    expiry := instance.leaseExpiry.Load()

    return 0 != expiry && int64(time.Since(instance.timeAnchor)) < expiry
}

/* enterTerm publishes the lease before the term, so no reader sees leadership backed by an ended term's deadline. The lease is dated from the instant the acquire was issued, since the store started it somewhere inside the call; in session mode the offset stays zero. */
func (instance *LeaderGate) enterTerm(acquireIssuedAt time.Time) {
    if false == instance.settings.sessionMode {
        instance.leaseExpiry.Store(instance.leaseExpiryOffset(acquireIssuedAt, instance.settings.ttl))
    }
    instance.inTerm.Store(true)
}

func (instance *LeaderGate) lockTtl() bound.Duration {
    if true == instance.settings.sessionMode {
        return bound.UnlimitedDuration()
    }

    return bound.Of(instance.settings.ttl)
}

func (instance *LeaderGate) leaveTerm() {
    instance.inTerm.Store(false)
    instance.leaseExpiry.Store(0)
}

/* Run blocks until the runtime context is cancelled, nil on a clean shutdown; an acquire error never aborts it but backs off, logged unless OnCampaignError is wired; a refused unlimited ttl ends it with ErrUnlimitedTtlRefused. */
func (instance *LeaderGate) Run(runtimeInstance containercontract.Runtime) error {
    if true == exception.IsNil(runtimeInstance) {
        exception.Panic(exception.NewError("leader gate runtime is nil", nil, nil))
    }

    refuseARuntimeThatCannotBeRewrapped(runtimeInstance, "leader gate")

    runContext := runtimeInstance.Context()
    campaignBackoff := instance.settings.retryInterval

    for {
        if nil != runContext.Err() {
            return nil
        }

        /* a fresh lock per campaign: every CreateLock mints a new fencing token, and a lock reused after losing it would alias the tokens of the holder that took it over */
        lock, acquireErr := CreateLock(instance.locker, instance.name, lockcontract.CreateLockOptions{Ttl: instance.lockTtl()})

        acquireIssuedAt := time.Now()
        acquired := false
        if nil == acquireErr {
            acquired, acquireErr = lock.Acquire(runtimeInstance)
            acquireErr = nilUnlessError(acquireErr)
            if nil != acquireErr {
                releaseAfterFailedAcquire(runtimeInstance, lock)
            }
        }
        if nil != acquireErr {
            /* a shutdown cancels the context the backend is called with, so a campaign failing with the cancellation is the stop itself, not a store outage */
            if nil != runContext.Err() {
                return nil
            }

            /* only a lazy locker gets here, its inner locker refusing at its first use; no retry cures a configuration */
            if true == exception.ChainIs(acquireErr, lockcontract.ErrUnlimitedTtlRefused) {
                instance.reportTtlRefusal(runtimeInstance, acquireErr)

                return acquireErr
            }

            instance.reportCampaignError(runtimeInstance, acquireErr)

            if false == sleepUnlessDone(runContext, campaignBackoff) {
                return nil
            }

            campaignBackoff = nextCampaignBackoff(campaignBackoff, instance.settings.retryInterval, instance.settings.maxCampaignBackoff)

            continue
        }

        campaignBackoff = instance.settings.retryInterval

        if false == acquired {
            if false == sleepUnlessDone(runContext, instance.settings.retryInterval) {
                return nil
            }

            continue
        }

        /* a stop that arrived while the acquire ran opens no term: OnElected is not handed a context already done */
        if nil != runContext.Err() {
            releaseDetached(runtimeInstance, lock, instance.name)

            return nil
        }

        lostCause := instance.holdTerm(runtimeInstance, lock, acquireIssuedAt)

        if nil != runContext.Err() {
            /* a term the stop ended can still carry a renewal cause, the stop renewal limit passed or the lease lost while OnElected wound down, and the operator must see it; a hook panicking on its stopped context was journaled by the shield and is no lost term */
            if _, isHookPanic := leaderGateHookPanicName(lostCause); nil != lostCause && false == isHookPanic {
                instance.reportLostWhileStopping(runtimeInstance, lostCause)
            }

            return nil
        }

        instance.reportLost(runtimeInstance, lostCause)

        if false == sleepUnlessDone(runContext, instance.settings.retryInterval) {
            return nil
        }
    }
}

/* holdTerm enters the term, leads it and leaves it with the lock released, through defers, so a panicking OnElected or backend still drops the claim and releases the lock. */
func (instance *LeaderGate) holdTerm(
    runtimeInstance containercontract.Runtime,
    lock lockcontract.Lock,
    acquireIssuedAt time.Time,
) error {
    instance.enterTerm(acquireIssuedAt)

    defer releaseDetached(runtimeInstance, lock, instance.name)
    defer instance.leaveTerm()

    return instance.lead(runtimeInstance, lock)
}

/* reportCampaignError hands a failed campaign to the OnCampaignError hook when one is wired, and records it itself otherwise; a wired hook replaces the record. */
func (instance *LeaderGate) reportCampaignError(runtimeInstance containercontract.Runtime, cause error) {
    if nil != instance.settings.onCampaignError {
        instance.runHookShielded(runtimeInstance, "OnCampaignError", func() {
            instance.settings.onCampaignError(runtimeInstance, cause)
        })

        return
    }

    instance.gateLogger(runtimeInstance).Warning(
        "leader gate campaign failed; backing off and campaigning again",
        exception.LogContext(cause, exception.LogContextOptions{Extra: exceptioncontract.Context{"name": instance.name}}),
    )
}

/* reportTtlRefusal is the record of a gate that stops, since the documented `go gate.Run` form may read no return value. */
func (instance *LeaderGate) reportTtlRefusal(runtimeInstance containercontract.Runtime, cause error) {
    if nil != instance.settings.onCampaignError {
        instance.runHookShielded(runtimeInstance, "OnCampaignError", func() {
            instance.settings.onCampaignError(runtimeInstance, cause)
        })

        return
    }

    instance.gateLogger(runtimeInstance).Error(
        "leader gate stopped: the lock refuses its unlimited ttl",
        exception.LogContext(cause, exception.LogContextOptions{Extra: exceptioncontract.Context{"name": instance.name}}),
    )
}

func (instance *LeaderGate) reportLost(runtimeInstance containercontract.Runtime, cause error) {
    if nil != instance.settings.onLost {
        instance.runHookShielded(runtimeInstance, "OnLost", func() {
            instance.settings.onLost(runtimeInstance, cause)
        })

        return
    }

    /* a hook's panic is journaled with its value and its stack where the shield recovered it, so the lost term names the hook alone instead of carrying them a second time */
    if hookName, isHookPanic := leaderGateHookPanicName(cause); true == isHookPanic {
        instance.gateLogger(runtimeInstance).Warning(
            "leader gate lost the term after a hook panicked; campaigning again",
            exceptioncontract.Context{"name": instance.name, "hook": hookName},
        )

        return
    }

    instance.gateLogger(runtimeInstance).Warning(
        "leader gate lost its term; campaigning again",
        exception.LogContext(cause, exception.LogContextOptions{Extra: exceptioncontract.Context{"name": instance.name}}),
    )
}

/* reportLostWhileStopping hands a stopped term's renewal cause to OnLost, or records it, without saying the gate campaigns again: Run returns next */
func (instance *LeaderGate) reportLostWhileStopping(runtimeInstance containercontract.Runtime, cause error) {
    if nil != instance.settings.onLost {
        instance.runHookShielded(runtimeInstance, "OnLost", func() {
            instance.settings.onLost(runtimeInstance, cause)
        })

        return
    }

    instance.gateLogger(runtimeInstance).Warning(
        "leader gate lost its term while stopping",
        exception.LogContext(cause, exception.LogContextOptions{Extra: exceptioncontract.Context{"name": instance.name}}),
    )
}

/* leaderGateHookPanicName answers the hook a cause is the shield's report of, the error runHookShielded answers for a panic */
func leaderGateHookPanicName(cause error) (string, bool) {
    hookErr, isMelodyErr := cause.(*exception.Error)
    if false == isMelodyErr || nil == hookErr || leaderGateHookPanickedReason != hookErr.Context()["reason"] {
        return "", false
    }

    hookName, _ := hookErr.Context()["hook"].(string)

    return hookName, true
}

const leaderGateHookPanickedReason = "leader_gate_hook_panicked"

/* runHookShielded runs a user hook behind a recover, since every hook runs on the bare Run goroutine, where a panic would end the process. The panic is journaled and answered as an error, so the term held for the hook can end. */
func (instance *LeaderGate) runHookShielded(runtimeInstance containercontract.Runtime, hookName string, hook func()) (hookErr error) {
    defer func() {
        recoveredValue := recover()
        if nil == recoveredValue {
            return
        }

        hookErr = exception.NewError(
            "leader gate hook panicked",
            exceptioncontract.Context{
                "reason":         leaderGateHookPanickedReason,
                "hook":           hookName,
                "name":           instance.name,
                "recoveredValue": recoveredValue,
                "panicStack":     string(debug.Stack()),
            },
            exception.PanicCause(recoveredValue),
        )

        instance.gateLogger(runtimeInstance).Error(
            "leader gate hook panicked",
            exception.LogContext(hookErr, exception.LogContextOptions{}),
        )
    }()

    hook()

    return nil
}

func (instance *LeaderGate) gateLogger(runtimeInstance containercontract.Runtime) loggingcontract.Logger {
    logger, loggerErr := runtime.FromRuntime[loggingcontract.Logger](runtimeInstance, logging.ServiceLogger)
    if nil != loggerErr || true == exception.IsNil(logger) {
        logger = logging.EmergencyLogger()
    }

    return panicContainedLogger{Logger: logger}
}

/* panicContainedLogger keeps a logger that panics from ending the process, since a gate started with `go gate.Run` has no caller to contain it */
type panicContainedLogger struct {
    loggingcontract.Logger
}

func (instance panicContainedLogger) Info(message string, context loggingcontract.Context) {
    defer containLoggerPanic()

    instance.Logger.Info(message, context)
}

func (instance panicContainedLogger) Warning(message string, context loggingcontract.Context) {
    defer containLoggerPanic()

    instance.Logger.Warning(message, context)
}

func (instance panicContainedLogger) Error(message string, context loggingcontract.Context) {
    defer containLoggerPanic()

    instance.Logger.Error(message, context)
}

func containLoggerPanic() {
    if recovered := recover(); nil != recovered {
        logging.EmergencyLogger().Error("the logger of a lock panicked", loggingcontract.Context{"panic": fmt.Sprint(recovered)})
    }
}

/* the renewal starts before OnElected, on a context the stop does not cancel, so the lease is held while the hook winds down */
func (instance *LeaderGate) lead(runtimeInstance containercontract.Runtime, lock lockcontract.Lock) error {
    termContext, cancel := context.WithCancel(runtimeInstance.Context())
    defer cancel()

    termRuntime := runtime.WithContext(runtimeInstance, termContext)

    /* the renewal is detached from the stop, which ends OnElected's work and not the lease the term holds; the term cancels it once the hook has returned and the term has ended */
    renewalContext, cancelRenewal := context.WithCancel(context.WithoutCancel(runtimeInstance.Context()))
    defer cancelRenewal()

    renewalRuntime := runtime.WithContext(runtimeInstance, renewalContext)

    var refreshFailure error
    var waitGroup sync.WaitGroup

    waitGroup.Add(1)
    go func() {
        defer waitGroup.Done()

        /* a panicking backend Refresh would kill the process with the lock held; recovered, it is the same demotion signal a returned error is */
        defer func() {
            if recoveredValue := recover(); nil != recoveredValue {
                panicValue, panicStack := recoveredRefreshPanic(recoveredValue)
                refreshFailure = exception.NewError(
                    "leader gate refresh panicked",
                    exceptioncontract.Context{"name": instance.name, "recoveredValue": panicValue, "panicStack": panicStack},
                    exception.PanicCause(panicValue),
                )
                instance.leaveTerm()
                cancel()
            }
        }()

        refreshFailure = instance.refreshWhileLeading(
            renewalRuntime,
            lock,
            func() {
                instance.leaveTerm()
                cancel()
            },
            newStopRenewalWatch(runtimeInstance.Context(), instance.settings.stopRenewalLimit, instance.settings.sessionMode),
        )
        if nil != refreshFailure {
            /* the lease is gone, so the claim is dropped here rather than where the term unwinds, which waits for OnElected to return; ending the term then stops OnElected */
            instance.leaveTerm()
            cancel()
        }
    }()

    var hookFailure error
    if nil != instance.settings.onElected {
        hookFailure = instance.runHookShielded(termRuntime, "OnElected", func() {
            instance.settings.onElected(termRuntime)
        })
        if nil != hookFailure {
            instance.leaveTerm()
            cancel()
        }
    }

    <-termContext.Done()

    /* OnElected has returned, it runs on this goroutine; cancel before Wait, so a renewal blocked on an unresponsive backend is interrupted rather than wedging the campaign loop */
    cancel()
    cancelRenewal()
    waitGroup.Wait()

    /* a lost lease is the stronger fact, and the failure the operator sees first */
    if nil != refreshFailure {
        return refreshFailure
    }

    return hookFailure
}

/* the term ends at the demotion instant by a timer, whatever the store does, so OnElected stops while nobody else can yet be elected */
func (instance *LeaderGate) refreshWhileLeading(runtimeInstance containercontract.Runtime, lock lockcontract.Lock, demote func(), stopWatch *stopRenewalWatch) error {
    refreshTtl := instance.settings.ttl
    if true == instance.settings.sessionMode {
        /* session mode: a session locker ignores this ttl, while a lease locker rewrites the lease, so it renews for twice the probe cadence (see sessionProbeTtlFactor) */
        refreshTtl = sessionProbeTtlFactor * instance.settings.refreshInterval
    }

    refreshTimeout := resolveRefreshTimeout(instance.settings.refreshInterval)

    ticker := time.NewTicker(instance.settings.refreshInterval)
    defer ticker.Stop()

    /* enterTerm wrote the lease before this goroutine started, and leaveTerm zeroes it; a zero here is a term already left, whose stop is not a lost lease */
    leaseExpiryOffset := instance.leaseExpiry.Load()
    if false == instance.settings.sessionMode && 0 == leaseExpiryOffset {
        return nil
    }

    /* in session mode there is no lease, and only the consecutive-failure threshold ends the term */
    clock := newLeaseDemotionClock(
        false == instance.settings.sessionMode,
        false == instance.settings.sessionMode,
        instance.timeAnchor.Add(time.Duration(leaseExpiryOffset)),
        instance.settings.refreshInterval,
        refreshTimeout,
    )
    defer clock.stop()
    defer stopWatch.stop()

    consecutiveFailureCount := 0

    for {
        select {
        case <-runtimeInstance.Context().Done():
            return nil
        case <-stopWatch.stopped():
            stopWatch.arm()

            continue
        case <-stopWatch.expired():
            if nil != runtimeInstance.Context().Err() {
                return nil
            }

            return stopWatch.expiredError(runtimeInstance, instance.name, leaderGateStopRenewalLimitField)
        case <-clock.demotion():
            /* select picks at random among ready cases: a term the run context already ended has no lease left to lose */
            if nil != runtimeInstance.Context().Err() {
                return nil
            }

            return clock.demotionError()
        case <-ticker.C:
        case <-clock.retry():
        }

        if true == stopWatch.passed() {
            if nil != runtimeInstance.Context().Err() {
                return nil
            }

            return stopWatch.expiredError(runtimeInstance, instance.name, leaderGateStopRenewalLimitField)
        }

        refreshIssuedAt := time.Now()

        renewalBudget, withinLease := clock.renewalBudget(refreshIssuedAt)
        if false == withinLease {
            return clock.demotionError()
        }

        demoted, refreshErr := clock.renew(
            func() error {
                return refreshOnce(runtimeInstance, lock, refreshTtl, renewalBudget)
            },
            demote,
            func() bool {
                return nil != runtimeInstance.Context().Err()
            },
        )
        if true == demoted {
            return clock.demotionError()
        }

        if nil == refreshErr {
            consecutiveFailureCount = 0

            if false == instance.settings.sessionMode {
                instance.leaseExpiry.Store(instance.leaseExpiryOffset(refreshIssuedAt, refreshTtl))
            }

            clock.landed(refreshIssuedAt.Add(refreshTtl))

            continue
        }

        /* the term's join cancels the context the backend is called with once OnElected has returned, so a renewal failing with that cancellation is the term's end, not a lost lease; a stop does not cancel it */
        if nil != runtimeInstance.Context().Err() {
            return nil
        }

        consecutiveFailureCount = consecutiveFailureCount + 1

        if true == clock.failed(time.Now(), refreshErr) || true == instance.refreshFailureEndsTheTerm(consecutiveFailureCount) {
            return refreshErr
        }
    }
}

/* until the lease last written lapses no peer can take the lock, so a failed renewal has cost nothing yet */
func (instance *LeaderGate) refreshFailureEndsTheTerm(consecutiveFailureCount int) bool {
    if false == instance.settings.sessionMode {
        leaseExpiry := instance.timeAnchor.Add(time.Duration(instance.leaseExpiry.Load()))
        if true == leaseIsBeyondRecovery(time.Now(), leaseExpiry, instance.settings.refreshInterval) {
            return true
        }
    }

    if true == instance.settings.refreshFailuresUnlimited {
        return false
    }

    return consecutiveFailureCount >= instance.settings.maxConsecutiveRefreshFailures
}

/* nextCampaignBackoff doubles the backoff after an acquire error and caps it at maxCampaignBackoff, never below the configured RetryInterval, so an outage is never retried faster than the healthy cadence. An overflowed doubling is floored back to the cap. */
func nextCampaignBackoff(current time.Duration, retryInterval time.Duration, maxCampaignBackoff time.Duration) time.Duration {
    backoffCap := maxCampaignBackoff
    if retryInterval > backoffCap {
        backoffCap = retryInterval
    }

    next := current * 2
    if next > backoffCap || 0 >= next {
        next = backoffCap
    }

    return next
}

func sleepUnlessDone(runContext context.Context, delay time.Duration) bool {
    timer := time.NewTimer(delay)
    defer timer.Stop()

    select {
    case <-runContext.Done():
        return false
    case <-timer.C:
        return true
    }
}
