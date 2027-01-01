package lock

import (
    "context"
    "errors"
    "runtime/debug"
    "sync"
    "time"

    loggingcontract "github.com/precision-soft/melody/v4/logging/contract"

    "github.com/precision-soft/melody/v4/bound"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/container/runtime"
    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
    lockcontract "github.com/precision-soft/melody/v4/lock/contract"
    "github.com/precision-soft/melody/v4/logging"
)

/* defaultSessionProbeInterval is the liveness-probe cadence for an unlimited ttl when ProbeInterval is left out: a session-style locker (MySQL GET_LOCK, PostgreSQL advisory) holds until the session drops, so there is no lease to extend, only a connection to watch. */
const defaultSessionProbeInterval = 15 * time.Second

func sessionProbeIntervalRule(name string) bound.Rule[time.Duration] {
    return bound.Rule[time.Duration]{
        Name:    name,
        Default: defaultSessionProbeInterval,
        Minimum: minimumRefreshInterval,
    }
}

/* resolveSessionProbeInterval resolves the probe cadence of a session lock; one set beside a lease ttl, which is renewed at half its ttl and never probed, is refused naming the field rather than ignored. */
func resolveSessionProbeInterval(field string, configured bound.Duration, ttl bound.Resolved[time.Duration]) (time.Duration, error) {
    if false == ttl.Unlimited && false == configured.IsAbsent() {
        return 0, exception.NewError(
            "the probe interval applies to an unlimited ttl only",
            exceptioncontract.Context{
                "field": field,
                "ttl":   ttl.Limit().String(),
            },
            nil,
        )
    }

    probeInterval, probeIntervalErr := bound.Resolve(configured, sessionProbeIntervalRule(field))
    if nil != probeIntervalErr {
        return 0, probeIntervalErr
    }

    return probeInterval.Value, nil
}

/* minimumRefreshInterval floors the derived refresh cadence, since a ttl of a few nanoseconds would compute a zero, and time.NewTicker(0) panics on the refresh goroutine, where no recover reaches. */
const minimumRefreshInterval = 1 * time.Millisecond

/* minimumLeaseTtl is the shortest lease the helpers renew at half its ttl: below it the cadence is floored, and a lease of one and a half floored cadences or less is demoted before its first renewal tick. */
const minimumLeaseTtl = 2 * minimumRefreshInterval

/* a lease locker rewrites the lease to now+ttl, so a probe renewing for its own interval would race its expiry */
const sessionProbeTtlFactor = 2

/* ExclusiveOptions is what an exclusive run declares beyond its locker and its lock name; its zero value is the default. */
type ExclusiveOptions struct {
    /* Ttl is the lease handed to the locker, 30s by default; see .documentation/package/LOCK.md. */
    Ttl bound.Duration

    /* StopRenewalLimit is how long after the stop the lease is still renewed while callback winds down, so no peer acquires the lock meanwhile: 30s by default, never below the refresh interval, unlimited renewing until callback returns. */
    StopRenewalLimit bound.Duration

    /* ProbeInterval is the liveness-probe cadence of a session-style lock, read under an unlimited Ttl only: 15s by default, at least 1ms, unlimited refused, since a lock never probed loses its session unnoticed; set beside a lease Ttl it is refused naming the field. */
    ProbeInterval bound.Duration
}

const exclusiveProbeIntervalField = "ExclusiveOptions.ProbeInterval"

var exclusiveTtlRule = bound.Rule[time.Duration]{
    Name:              "ExclusiveOptions.Ttl",
    Default:           lockcontract.LockTtlRule().Default,
    Minimum:           minimumLeaseTtl,
    UnlimitedAdmitted: true,
}

const exclusiveStopRenewalLimitField = "ExclusiveOptions.StopRenewalLimit"

/* RunExclusive runs callback holding the named lock and always releases it, answering (false, nil) when another holder owns it; the lease is renewed while callback runs, and callback's runtime is cancelled at the lease's demotion instant when no renewal landed. */
func RunExclusive(
    runtimeInstance containercontract.Runtime,
    locker lockcontract.Locker,
    name string,
    options ExclusiveOptions,
    callback func(containercontract.Runtime) error,
) (bool, error) {
    if true == exception.IsNil(runtimeInstance) {
        exception.Panic(exception.NewError("run exclusive runtime is nil", nil, nil))
    }

    if true == exception.IsNil(locker) {
        exception.Panic(exception.NewError("run exclusive locker is nil", nil, nil))
    }

    if "" == name {
        exception.Panic(exception.NewError("run exclusive lock name is empty", nil, nil))
    }

    if nil == callback {
        exception.Panic(exception.NewError("run exclusive callback is nil", nil, nil))
    }

    refuseARuntimeThatCannotBeRewrapped(runtimeInstance, "run exclusive")

    ttl, ttlErr := bound.Resolve(options.Ttl, exclusiveTtlRule)
    if nil != ttlErr {
        return false, ttlErr
    }

    probeInterval, probeIntervalErr := resolveSessionProbeInterval(exclusiveProbeIntervalField, options.ProbeInterval, ttl)
    if nil != probeIntervalErr {
        return false, probeIntervalErr
    }

    refreshInterval, _ := resolveRefreshSchedule(ttl, probeInterval)
    stopRenewalLimit, stopRenewalLimitErr := resolveStopRenewalLimit(exclusiveStopRenewalLimitField, options.StopRenewalLimit, refreshInterval, ttl.Unlimited)
    if nil != stopRenewalLimitErr {
        return false, stopRenewalLimitErr
    }

    lock, createErr := CreateLock(locker, name, lockcontract.CreateLockOptions{Ttl: ttl.Limit()})
    if nil != createErr {
        return false, createErr
    }

    /* the lease is dated from the instant the acquire is issued, since the store starts it somewhere inside the call, as enterTerm does on the leader gate */
    acquireIssuedAt := time.Now()

    acquired, acquireErr := lock.Acquire(runtimeInstance)
    acquireErr = nilUnlessError(acquireErr)
    if nil != acquireErr {
        releaseAfterFailedAcquire(runtimeInstance, lock)

        /* a shutdown cancels the context the backend is called with, so an Acquire failing with the cancellation is the stop itself, not a failed run */
        if nil != runtimeInstance.Context().Err() {
            return false, nil
        }

        /* exclusivity fails closed: an unreachable store must not double-run the work */
        return false, acquireErr
    }

    if false == acquired {
        return false, nil
    }

    defer releaseDetached(runtimeInstance, lock, name)

    childContext, cancel := context.WithCancel(runtimeInstance.Context())
    defer cancel()

    childRuntime := runtime.WithContext(runtimeInstance, childContext)

    /* the renewal is detached from the stop, which ends callback's work and not the lease it holds; the join below is what cancels it */
    renewalContext, cancelRenewal := context.WithCancel(context.WithoutCancel(runtimeInstance.Context()))
    defer cancelRenewal()

    renewalRuntime := runtime.WithContext(runtimeInstance, renewalContext)

    refreshDone := make(chan struct{})
    var refreshFailure error
    var waitGroup sync.WaitGroup

    /* registered after releaseDetached, it runs before the release on an unwind, so the refresh goroutine and Release never use the lock at once */
    var joinOnce sync.Once
    joinRefresh := func() {
        joinOnce.Do(func() {
            /* close before cancel, so a refresh failing because of the cancel reads as the run's end, not a lost lease; cancel before Wait, so a refresh blocked on an unresponsive backend that reads its context is interrupted while the lock is still held */
            close(refreshDone)
            cancel()
            cancelRenewal()
            waitGroup.Wait()
        })
    }
    defer joinRefresh()

    waitGroup.Add(1)
    go func() {
        defer waitGroup.Done()

        /* a panicking backend Refresh would kill the process with the lock held; recovered, it is the same demotion signal a returned error is. A callback that then panics propagates its own panic, and the lock is still released once. */
        defer func() {
            if recoveredValue := recover(); nil != recoveredValue {
                panicValue, panicStack := recoveredRefreshPanic(recoveredValue)
                refreshFailure = exception.NewError(
                    "lock refresh panicked",
                    exceptioncontract.Context{"name": name, "recoveredValue": panicValue, "panicStack": panicStack},
                    exception.PanicCause(panicValue),
                )
                cancel()
            }
        }()

        refreshFailure = refreshWhileHeld(renewalRuntime, lock, ttl, probeInterval, acquireIssuedAt, refreshDone, cancel, newStopRenewalWatch(runtimeInstance.Context(), stopRenewalLimit, ttl.Unlimited), name)
        if nil != refreshFailure {
            /* the lease could not be extended, so callback is stopped rather than left working beside whoever may hold the lock now */
            cancel()
        }
    }()

    runErr := nilUnlessError(callback(childRuntime))

    joinRefresh()

    if nil != refreshFailure {
        /* the callback's own error joins the cause chain, so an independent failure keeps its identity for errors.Is and errors.As */
        return true, exception.NewError(
            "exclusive run lost the lock lease while running",
            exceptioncontract.Context{
                "name":     name,
                "runError": errorMessageOrEmpty(runErr),
            },
            errors.Join(refreshFailure, runErr),
        )
    }

    return true, runErr
}

/* demoted by a timer at the demotion instant, whatever the store does; a failed renewal is retried once halfway, since the next tick would come too late */
func refreshWhileHeld(
    runtimeInstance containercontract.Runtime,
    lock lockcontract.Lock,
    ttl bound.Resolved[time.Duration],
    probeInterval time.Duration,
    acquireIssuedAt time.Time,
    done <-chan struct{},
    demote func(),
    stopWatch *stopRenewalWatch,
    name string,
) error {
    refreshInterval, refreshTtl := resolveRefreshSchedule(ttl, probeInterval)
    refreshTimeout := resolveRefreshTimeout(refreshInterval)

    ticker := time.NewTicker(refreshInterval)
    defer ticker.Stop()

    /* the lease runs from the instant the acquire was issued, so a slow acquire answer cannot make the believed lease outlive the real one; the leader gate's enterTerm dates it the same way */
    /* a session probe has no lease clock to arm, and a failed probe is still judged on the lease it believes it wrote */
    clock := newLeaseDemotionClock(false == ttl.Unlimited, true, acquireIssuedAt.Add(refreshTtl), refreshInterval, refreshTimeout)
    defer clock.stop()
    defer stopWatch.stop()

    /* the run ended: its callback returned and the join cancelled the renewal's runtime */
    settled := func() bool {
        select {
        case <-done:
            return true
        default:
            return nil != runtimeInstance.Context().Err()
        }
    }

    for {
        select {
        case <-done:
            return nil
        case <-runtimeInstance.Context().Done():
            return nil
        case <-stopWatch.stopped():
            stopWatch.arm()

            continue
        case <-stopWatch.expired():
            if true == settled() {
                return nil
            }

            return stopWatch.expiredError(runtimeInstance, name, exclusiveStopRenewalLimitField)
        case <-clock.demotion():
            /* select picks at random among ready cases: a callback that returned as the instant came has no lease left to lose */
            if true == settled() {
                return nil
            }

            return clock.demotionError()
        case <-ticker.C:
        case <-clock.retry():
        }

        if true == stopWatch.passed() {
            if true == settled() {
                return nil
            }

            return stopWatch.expiredError(runtimeInstance, name, exclusiveStopRenewalLimitField)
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
            settled,
        )
        if true == demoted {
            return clock.demotionError()
        }

        if nil == refreshErr {
            clock.landed(refreshIssuedAt.Add(refreshTtl))

            continue
        }

        /* callback finished and the join cancelled the context the backend is called with: a failing refresh then is the run's end, not a lost lease; a stop does not cancel it, so a renewal failing while the work winds down is judged by the lease clock */
        select {
        case <-done:
            return nil
        case <-runtimeInstance.Context().Done():
            return nil
        default:
        }

        if true == clock.failed(time.Now(), refreshErr) {
            return refreshErr
        }
    }
}

type leaseDemotionClock struct {
    leaseClocked          bool
    failuresJudgedOnLease bool
    leaseExpiry           time.Time
    refreshInterval       time.Duration
    refreshTimeout        time.Duration
    demotionTimer         *time.Timer
    retryTimer            *time.Timer
    retryArmed            bool
    lastRefreshErr        error
}

func newLeaseDemotionClock(leaseClocked bool, failuresJudgedOnLease bool, leaseExpiry time.Time, refreshInterval time.Duration, refreshTimeout time.Duration) *leaseDemotionClock {
    clock := &leaseDemotionClock{
        leaseClocked:          leaseClocked,
        failuresJudgedOnLease: failuresJudgedOnLease,
        leaseExpiry:           leaseExpiry,
        refreshInterval:       refreshInterval,
        refreshTimeout:        refreshTimeout,
    }

    if true == leaseClocked {
        clock.demotionTimer = time.NewTimer(time.Until(leaseDemotionAt(leaseExpiry, refreshInterval)))
    }

    return clock
}

func (instance *leaseDemotionClock) stop() {
    if nil != instance.demotionTimer {
        instance.demotionTimer.Stop()
    }

    if nil != instance.retryTimer {
        instance.retryTimer.Stop()
    }
}

func (instance *leaseDemotionClock) demotion() <-chan time.Time {
    if nil == instance.demotionTimer {
        return nil
    }

    return instance.demotionTimer.C
}

func (instance *leaseDemotionClock) retry() <-chan time.Time {
    if false == instance.retryArmed {
        return nil
    }

    return instance.retryTimer.C
}

/* renewalBudget answers the budget of a renewal issued now: the cadence's, bounded to the demotion instant; false once that instant has passed. */
func (instance *leaseDemotionClock) renewalBudget(now time.Time) (time.Duration, bool) {
    instance.retryArmed = false

    if false == instance.leaseClocked {
        return instance.refreshTimeout, true
    }

    untilDemotion := leaseDemotionAt(instance.leaseExpiry, instance.refreshInterval).Sub(now)
    if 0 >= untilDemotion {
        return 0, false
    }

    if untilDemotion < instance.refreshTimeout {
        return untilDemotion, true
    }

    return instance.refreshTimeout, true
}

/* the answer is still awaited after a demotion, so the release that follows never overtakes a renewal on the wire */
func (instance *leaseDemotionClock) renew(renewal func() error, demote func(), settled func() bool) (bool, error) {
    if false == instance.leaseClocked {
        return false, renewal()
    }

    answered := make(chan renewalAnswer, 1)
    go func() {
        defer func() {
            if recoveredValue := recover(); nil != recoveredValue {
                answered <- renewalAnswer{panicked: true, recoveredValue: recoveredValue, panicStack: string(debug.Stack())}
            }
        }()

        answered <- renewalAnswer{err: renewal()}
    }()

    demoted := false

    var answer renewalAnswer
    select {
    case answer = <-answered:
    case <-instance.demotionTimer.C:
        /* a run that ended before the instant, its callback returned or its runtime shut down, has no lease left to lose; the renewal's answer is still awaited, and the loop reads the ending */
        demoted = false == settled()
        if true == demoted {
            demote()
        }

        answer = <-answered
    }

    if true == answer.panicked {
        panic(renewalPanic{value: answer.recoveredValue, stack: answer.panicStack})
    }

    if true == demoted {
        return true, nil
    }

    if nil == answer.err && false == time.Now().Before(leaseDemotionAt(instance.leaseExpiry, instance.refreshInterval)) && false == settled() {
        /* the lease is lost as surely as at the timer, so the caller is told to stop here too */
        demote()

        return true, nil
    }

    return false, answer.err
}

type renewalAnswer struct {
    err            error
    panicked       bool
    recoveredValue any
    panicStack     string
}

/* renewalPanic carries a panic raised on the renewal's own goroutine to the loop's recovery with the stack it was raised on, the one place that stack exists */
type renewalPanic struct {
    value any
    stack string
}

/* recoveredRefreshPanic answers the value a refresh panicked with and the stack it was raised on: the renewal goroutine's for a panic renew raised again, the current one, still the panicking one inside a deferred recover, for a renewal run inline */
func recoveredRefreshPanic(recoveredValue any) (any, string) {
    if carried, isCarried := recoveredValue.(renewalPanic); true == isCarried {
        return carried.value, carried.stack
    }

    return recoveredValue, string(debug.Stack())
}

func (instance *leaseDemotionClock) landed(leaseExpiry time.Time) {
    instance.leaseExpiry = leaseExpiry
    instance.lastRefreshErr = nil

    if true == instance.leaseClocked {
        instance.demotionTimer.Reset(time.Until(leaseDemotionAt(leaseExpiry, instance.refreshInterval)))
    }
}

/* failed records a failed renewal and answers whether it cost the lease; one that did not is retried once, halfway to the demotion instant. */
func (instance *leaseDemotionClock) failed(now time.Time, refreshErr error) bool {
    firstFailure := nil == instance.lastRefreshErr
    instance.lastRefreshErr = refreshErr

    if true == instance.failuresJudgedOnLease && true == leaseIsBeyondRecovery(now, instance.leaseExpiry, instance.refreshInterval) {
        return true
    }

    if false == instance.leaseClocked || false == firstFailure {
        return false
    }

    retryDelay := leaseDemotionAt(instance.leaseExpiry, instance.refreshInterval).Sub(now) / 2
    if nil == instance.retryTimer {
        instance.retryTimer = time.NewTimer(retryDelay)
    } else {
        instance.retryTimer.Reset(retryDelay)
    }

    instance.retryArmed = true

    return false
}

/* demotionError is the failure a lease reaching its demotion instant reports: the last renewal that failed, or the lapse itself when none answered at all. */
func (instance *leaseDemotionClock) demotionError() error {
    if nil != instance.lastRefreshErr {
        return instance.lastRefreshErr
    }

    return exception.NewError("lock lease reached its demotion instant before a renewal landed", nil, nil)
}

/* half a cadence before the lapse, so a caller told to stop stops before anybody else can acquire the lock */
func leaseDemotionAt(leaseExpiry time.Time, refreshInterval time.Duration) time.Time {
    return leaseExpiry.Add(-refreshInterval / 2)
}

/* leaseIsBeyondRecovery reports whether the lease last written has reached its demotion instant, so a failed attempt is treated as the lost lock; two lost renewals in a row demote before the lease lapses. */
func leaseIsBeyondRecovery(now time.Time, leaseExpiry time.Time, refreshInterval time.Duration) bool {
    return false == now.Before(leaseDemotionAt(leaseExpiry, refreshInterval))
}

/* floored, since time.NewTicker panics on a non-positive duration */
func resolveRefreshSchedule(ttl bound.Resolved[time.Duration], probeInterval time.Duration) (time.Duration, time.Duration) {
    refreshInterval := probeInterval
    refreshTtl := sessionProbeTtlFactor * probeInterval

    if false == ttl.Unlimited {
        refreshInterval = ttl.Value / 2
        refreshTtl = ttl.Value
    }

    if minimumRefreshInterval > refreshInterval {
        refreshInterval = minimumRefreshInterval
    }

    return refreshInterval, refreshTtl
}

/* floored at minimumRefreshInterval, so a store that never answers cannot park the renewal */
func resolveRefreshTimeout(refreshInterval time.Duration) time.Duration {
    return refreshInterval
}

/* the deadline lives only on the child, so the caller tests its own context to tell the run's end from a lost lease */
func refreshOnce(
    runtimeInstance containercontract.Runtime,
    lock lockcontract.Lock,
    ttl time.Duration,
    timeout time.Duration,
) error {
    refreshContext, cancel := context.WithTimeout(runtimeInstance.Context(), timeout)
    defer cancel()

    refreshRuntime := runtime.WithContext(runtimeInstance, refreshContext)

    return nilUnlessError(lock.Refresh(refreshRuntime, lockcontract.RefreshOptions{Ttl: bound.Of(ttl)}))
}

/* a re-wrap runs the release in a defer, where the refusal would be a second panic with the lock held */
func refuseARuntimeThatCannotBeRewrapped(runtimeInstance containercontract.Runtime, door string) {
    if true == exception.IsNil(runtimeInstance.Scope()) {
        exception.Panic(exception.NewError(door+" runtime scope is nil", nil, nil))
    }

    if true == exception.IsNil(runtimeInstance.Context()) {
        exception.Panic(exception.NewError(door+" runtime context is nil", nil, nil))
    }
}

/* the store may have taken the lock before its answer was lost */
func releaseAfterFailedAcquire(runtimeInstance containercontract.Runtime, lock lockcontract.Lock) {
    _ = lock.Release(runtime.WithContext(runtimeInstance, context.WithoutCancel(runtimeInstance.Context())))
}

/* a release that fails anyway is logged, since the lock stays held up to a ttl and every peer's next tick skips */
func releaseDetached(runtimeInstance containercontract.Runtime, lock lockcontract.Lock, name string) {
    releaseRuntime := runtime.WithContext(runtimeInstance, context.WithoutCancel(runtimeInstance.Context()))

    releaseErr := lock.Release(releaseRuntime)
    if nil == releaseErr {
        return
    }

    logger, loggerErr := runtime.FromRuntime[loggingcontract.Logger](runtimeInstance, logging.ServiceLogger)
    if nil != loggerErr || true == exception.IsNil(logger) {
        logger = logging.EmergencyLogger()
    }

    panicContainedLogger{Logger: logger}.Warning(
        "lock release failed; the lock stays held until the ttl lapses",
        exception.LogContext(releaseErr, exception.LogContextOptions{Extra: exceptioncontract.Context{"name": name}}),
    )
}

/* a typed nil is no error, and its Error may read the nil receiver */
func nilUnlessError(err error) error {
    if true == exception.IsNil(err) {
        return nil
    }

    return err
}

func errorMessageOrEmpty(err error) string {
    if nil == err {
        return ""
    }

    return err.Error()
}
