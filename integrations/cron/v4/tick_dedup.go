package cron

import (
    "context"
    "crypto/sha256"
    "encoding/hex"
    "fmt"
    "math"
    "runtime/debug"
    "slices"
    "strconv"
    "sync"
    "sync/atomic"
    "time"
    "unicode"

    applicationcontract "github.com/precision-soft/melody/v4/application/contract"
    "github.com/precision-soft/melody/v4/bound"
    melodyconfig "github.com/precision-soft/melody/v4/config"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/container/runtime"
    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
    "github.com/precision-soft/melody/v4/lock"
    lockcontract "github.com/precision-soft/melody/v4/lock/contract"
    "github.com/precision-soft/melody/v4/logging"
)

/* TickDedupConfig declares how the runner keeps one tick of an entry to one replica; see the README. */
type TickDedupConfig struct {
    /* Disabled turns the dedup off for every entry: each replica runs every due entry, as a runner with no locker does. */
    Disabled bool

    /* Locker holds the tick markers, the application's service.lock.locker when left out. */
    Locker lockcontract.Locker

    /* KeyPrefix opens every tick marker's name, the application namespace and ":cron:tick:" when left out. */
    KeyPrefix string

    /* Window is how far apart two replicas may evaluate one tick and still be deduplicated, 5m by default; see the README. */
    Window bound.Duration

    /* FailureMode is what a due entry does when the locker cannot be reached, TickDedupFailureSkip when left out. */
    FailureMode TickDedupFailureMode

    /* CallTimeout bounds each acquire and each release the runner issues: 5s by default, at least 1ms, unlimited refused, since a store that never answers would hold the tick's goroutine. An acquire it ends is a locker failure. */
    CallTimeout bound.Duration
}

/* EntryTickDedupConfig is what one entry declares for itself under the in-process runner's tick dedup; its zero value follows the runner, and the generated manifests ignore it. */
type EntryTickDedupConfig struct {
    /* Disabled runs this entry on every replica that evaluates its tick, whatever RunnerConfig.TickDedup says: the door for a job that is per-replica by nature, a local cache warm-up or a temporary directory sweep. */
    Disabled bool

    /* Window replaces RunnerConfig.TickDedup.Window for this entry: the runner's when left out, at least 1s, unlimited refused. */
    Window bound.Duration

    /* FailureMode replaces RunnerConfig.TickDedup.FailureMode for this entry: the runner's when left out. */
    FailureMode TickDedupFailureMode
}

/* TickDedupFailureMode selects what a due entry does when the tick dedup locker cannot be reached. */
type TickDedupFailureMode string

const (
    /* TickDedupFailureSkip does not run the tick and reports it as a failed run: an unreachable store must not run one tick on every replica. */
    TickDedupFailureSkip TickDedupFailureMode = "skip"

    /* TickDedupFailureRun runs the tick without the marker, on every replica that could not reach the locker. */
    TickDedupFailureRun TickDedupFailureMode = "run"
)

/* TickSkipReasonHeldByAnotherInstance is the reason a minute's document gives an entry it skipped because another instance holds its tick. */
const TickSkipReasonHeldByAnotherInstance = "the tick is held by another instance"

const tickDedupKeyPrefixInfix = ":cron:tick:"

var runnerTickDedupWindowRule = bound.Rule[time.Duration]{
    Name:    "RunnerConfig.TickDedup.Window",
    Default: 5 * time.Minute,
    Minimum: time.Second,
}

var runnerTickDedupCallTimeoutRule = bound.Rule[time.Duration]{
    Name:    "RunnerConfig.TickDedup.CallTimeout",
    Default: 5 * time.Second,
    Minimum: bound.TimeoutMinimum,
}

var entryTickDedupWindowRule = bound.Rule[time.Duration]{
    Name:    "EntryConfig.TickDedup.Window",
    Minimum: time.Second,
}

const (
    runnerTickDedupFailureModeField = "RunnerConfig.TickDedup.FailureMode"
    entryTickDedupFailureModeField  = "EntryConfig.TickDedup.FailureMode"
)

type resolvedTickDedup struct {
    disabled    bool
    locker      lockcontract.Locker
    keyPrefix   string
    window      time.Duration
    failureMode TickDedupFailureMode
    callTimeout time.Duration
}

func resolveTickDedupConfig(config TickDedupConfig) (resolvedTickDedup, error) {
    if nil != config.Locker && true == exception.IsNil(config.Locker) {
        return resolvedTickDedup{}, exception.NewError(
            "cron runner tick dedup locker is nil",
            exceptioncontract.Context{"field": "RunnerConfig.TickDedup.Locker"},
            nil,
        )
    }

    for _, character := range config.KeyPrefix {
        if true == unicode.IsControl(character) || true == unicode.IsSpace(character) {
            return resolvedTickDedup{}, exception.NewError(
                "cron runner tick dedup key prefix holds whitespace or a control character",
                exceptioncontract.Context{
                    "field": "RunnerConfig.TickDedup.KeyPrefix",
                    "value": strconv.Quote(config.KeyPrefix),
                },
                nil,
            )
        }
    }

    window, windowErr := bound.Resolve(config.Window, runnerTickDedupWindowRule)
    if nil != windowErr {
        return resolvedTickDedup{}, windowErr
    }

    callTimeout, callTimeoutErr := bound.Resolve(config.CallTimeout, runnerTickDedupCallTimeoutRule)
    if nil != callTimeoutErr {
        return resolvedTickDedup{}, callTimeoutErr
    }

    failureMode, failureModeErr := resolveTickDedupFailureMode(config.FailureMode, TickDedupFailureSkip, runnerTickDedupFailureModeField)
    if nil != failureModeErr {
        return resolvedTickDedup{}, failureModeErr
    }

    return resolvedTickDedup{
        disabled:    config.Disabled,
        locker:      config.Locker,
        keyPrefix:   config.KeyPrefix,
        window:      window.Value,
        failureMode: failureMode,
        callTimeout: callTimeout.Value,
    }, nil
}

func resolveTickDedupFailureMode(mode TickDedupFailureMode, inherited TickDedupFailureMode, field string) (TickDedupFailureMode, error) {
    switch mode {
    case "":
        return inherited, nil
    case TickDedupFailureSkip, TickDedupFailureRun:
        return mode, nil
    default:
        return "", exception.NewError(
            ErrUnknownTickDedupFailureMode.Error(),
            exceptioncontract.Context{
                "field": field,
                "value": string(mode),
            },
            ErrUnknownTickDedupFailureMode,
        )
    }
}

type resolvedEntryTickDedup struct {
    disabled    bool
    hold        time.Duration
    failureMode TickDedupFailureMode
}

/* resolveEntryTickDedup resolves one entry's posture over the runner's; its hold covers how late reconcileWallClock may evaluate it: up to the threshold for a fixed-time entry, never under a short stall for any. */
func resolveEntryTickDedup(commandName string, config EntryTickDedupConfig, fixedTime bool, runner resolvedRunner) (resolvedEntryTickDedup, error) {
    window := runner.tickDedup.window

    if false == config.Window.IsAbsent() {
        entryWindow, entryWindowErr := bound.Resolve(config.Window, entryTickDedupWindowRule)
        if nil != entryWindowErr {
            return resolvedEntryTickDedup{}, withCommandName(entryWindowErr, commandName)
        }

        window = entryWindow.Value
    }

    failureMode, failureModeErr := resolveTickDedupFailureMode(config.FailureMode, runner.tickDedup.failureMode, entryTickDedupFailureModeField)
    if nil != failureModeErr {
        return resolvedEntryTickDedup{}, withCommandName(failureModeErr, commandName)
    }

    /* the armed minute runs until a short stall ends, not the whole window past it: a session locker pins a connection per held tick */
    hold := max(window, shortStallMinutes*time.Minute)
    if true == fixedTime {
        /* the window is cut to what leaves room for the threshold, since neither has a maximum and their sum would wrap */
        hold = max(min(window, math.MaxInt64-runner.clockJumpResetThreshold)+runner.clockJumpResetThreshold, shortStallMinutes*time.Minute)
    }

    return resolvedEntryTickDedup{
        disabled:    config.Disabled,
        hold:        hold,
        failureMode: failureMode,
    }, nil
}

/* entryIdentityDigest tells apart two entries scheduling one command under different schedules or arguments: each field is length-prefixed, so no separator inside a field can make two lists hash alike. */
func entryIdentityDigest(commandName string, schedule string, arguments []string) string {
    hash := sha256.New()

    for _, field := range append([]string{commandName, schedule}, arguments...) {
        _, _ = fmt.Fprintf(hash, "%d:%s", len(field), field)
    }

    return hex.EncodeToString(hash.Sum(nil))[:16]
}

/* tickDedupKey names the marker of one tick of one entry; the minute is the absolute unix minute, never the wall index, so replicas in one zone agree and the two instants of a repeated wall minute stay two ticks. A spring-forward gap minute keeps its utc form, whose unix minute is a later real minute of the zone, so it is keyed apart. */
func tickDedupKey(prefix string, entry *scheduledRunEntry, at time.Time, location *time.Location) string {
    minute := strconv.FormatInt(at.Unix()/60, 10)
    if nil != location && time.UTC != location && time.UTC == at.Location() {
        minute = "gap" + minute
    }

    return prefix + entry.commandName + ":" + entry.identityDigest + ":" + minute
}

/* tickDedupRun is what one Run of the runner deduplicates against: the locker, or the failure resolving the registered one, and the key prefix under the run's namespace. A nil run deduplicates nothing. */
type tickDedupRun struct {
    locker    lockcontract.Locker
    lockerErr error
    keyPrefix string
    /* askPending is set when the Run's ask failed, so the first tick that reaches the locker asks once more */
    askPending   atomic.Bool
    resolveMutex sync.Mutex
}

/* tickLocker answers the run's locker; a registered locker whose resolution failed is resolved again at each tick until it succeeds, then asked once whether its leases are shared */
func (instance *tickDedupRun) tickLocker(runtimeInstance containercontract.Runtime) (lockcontract.Locker, error) {
    instance.resolveMutex.Lock()
    defer instance.resolveMutex.Unlock()

    if nil != instance.lockerErr {
        instance.locker, instance.lockerErr = resolveRegisteredTickLocker(runtimeInstance)
        if nil == instance.lockerErr {
            instance.askPending.Store(true)
        }
    }

    return instance.locker, instance.lockerErr
}

func resolveRegisteredTickLocker(runtimeInstance containercontract.Runtime) (lockcontract.Locker, error) {
    locker, lockerErr := runtime.FromRuntime[lockcontract.Locker](runtimeInstance, lock.ServiceLocker)
    if nil == lockerErr && true == exception.IsNil(locker) {
        return nil, exception.NewError("the registered locker resolved to nil", exceptioncontract.Context{"serviceName": lock.ServiceLocker}, nil)
    }

    return locker, lockerErr
}

/* resolveTickDedupRun finds the locker once per Run: the configured one, else service.lock.locker when the run's scope has it, else none. */
func (instance *RunnerCommand) resolveTickDedupRun(runtimeInstance containercontract.Runtime) *tickDedupRun {
    if true == instance.tickDedup.disabled {
        return nil
    }

    dedupRun := &tickDedupRun{locker: instance.tickDedup.locker}

    if nil == dedupRun.locker {
        scope := runtimeInstance.Scope()
        if true == exception.IsNil(scope) || false == scope.Has(lock.ServiceLocker) {
            return nil
        }

        dedupRun.locker, dedupRun.lockerErr = resolveRegisteredTickLocker(runtimeInstance)
    }

    dedupRun.keyPrefix = instance.tickDedup.keyPrefix
    if "" == dedupRun.keyPrefix {
        dedupRun.keyPrefix = melodyconfig.NamespaceFromRuntime(runtimeInstance) + tickDedupKeyPrefixInfix
    }

    return dedupRun
}

/* currentTickDedupRun answers the run Run resolved, else resolves one for a caller driving the dispatch directly. */
func (instance *RunnerCommand) currentTickDedupRun(runtimeInstance containercontract.Runtime) *tickDedupRun {
    if stored := instance.tickDedupRun.Load(); nil != stored {
        return stored
    }

    return instance.resolveTickDedupRun(runtimeInstance)
}

/* hasDedupedEntry answers whether any entry takes part in the dedup, so a runner whose every entry opted out writes no warning. */
func (instance *RunnerCommand) hasDedupedEntry() bool {
    for _, entry := range instance.entries {
        if false == entry.tickDedup.disabled {
            return true
        }
    }

    return false
}

/* BootWarningNameTickDedupNoLocker is the code of the warning Run writes when the tick dedup has no locker, the code a process lists in MELODY_BOOT_WARNINGS_IGNORED to leave it out, declared by DeclareRunnerBootWarnings, which the module calls */
const BootWarningNameTickDedupNoLocker = "cron.tickDedup.noLocker"

/* BootWarningNameTickDedupLockerNotSharedLease is the code of the warning Run writes over a locker without shared leases. */
const BootWarningNameTickDedupLockerNotSharedLease = "cron.tickDedup.lockerNotSharedLease"

/* BootWarningNameTickDedupLockerAskFailed is the code of the warning Run writes when the tick dedup's locker cannot be asked whether its leases are shared, the code a process lists in MELODY_BOOT_WARNINGS_IGNORED to leave it out, declared by DeclareRunnerBootWarnings, which the module calls */
const BootWarningNameTickDedupLockerAskFailed = "cron.tickDedup.lockerAskFailed"

const tickDedupNoLockerWarningMessage = "cron runner has no tick dedup locker: on several replicas every tick runs once per replica; name RunnerConfig.TickDedup.Locker, register service.lock.locker, or set RunnerConfig.TickDedup.Disabled"

const tickDedupLockerNotSharedLeaseWarningMessage = "cron runner tick dedup locker is not a lease shared by the replicas: a session locker pins one connection per held tick for its window and loses the marker with its process, an in-process locker deduplicates inside this process alone; register a shared lease locker, the rueidis one, name one in RunnerConfig.TickDedup.Locker, or set RunnerConfig.TickDedup.Disabled"

const tickDedupLockerAskFailedWarningMessage = "cron runner could not ask its tick dedup locker whether its leases are shared by the replicas: the first tick that reaches the locker asks it once more, and a registered locker that cannot be resolved fails its ticks until a tick resolves it"

/* warnWithoutTickDedupLocker writes the one warning of a runner that deduplicates nothing because it has no locker. */
func (instance *RunnerCommand) warnWithoutTickDedupLocker(runtimeInstance containercontract.Runtime, dedupRun *tickDedupRun) {
    if nil != dedupRun || true == instance.tickDedup.disabled || false == instance.hasDedupedEntry() {
        return
    }

    writeTickDedupWarning(runtimeInstance, BootWarningNameTickDedupNoLocker, tickDedupNoLockerWarningMessage, map[string]any{"serviceName": lock.ServiceLocker})
}

/* warnOverALockerThatIsNotASharedLease writes the one warning of a runner that deduplicates over a locker whose locks are not leases shared by the replicas; a locker that cannot be asked writes the ask-failed warning instead and is asked once more at the first tick that reaches it. */
func (instance *RunnerCommand) warnOverALockerThatIsNotASharedLease(runtimeInstance containercontract.Runtime, dedupRun *tickDedupRun) {
    if nil == dedupRun || false == instance.hasDedupedEntry() {
        return
    }

    if nil != dedupRun.lockerErr {
        instance.warnTickDedupLockerAskFailed(runtimeInstance, dedupRun, dedupRun.lockerErr)

        return
    }

    if askErr := instance.askAndWarnOverALockerThatIsNotASharedLease(runtimeInstance, dedupRun); nil != askErr {
        instance.warnTickDedupLockerAskFailed(runtimeInstance, dedupRun, askErr)
        dedupRun.askPending.Store(true)
    }
}

/* reaskAtTheFirstTickThatReachedTheLocker asks the locker the Run could not ask, once, and follows the not shared lease rule on the answer. */
func (instance *RunnerCommand) reaskAtTheFirstTickThatReachedTheLocker(runtimeInstance containercontract.Runtime, dedupRun *tickDedupRun) {
    if false == dedupRun.askPending.CompareAndSwap(true, false) {
        return
    }

    _ = instance.askAndWarnOverALockerThatIsNotASharedLease(runtimeInstance, dedupRun)
}

func (instance *RunnerCommand) askAndWarnOverALockerThatIsNotASharedLease(runtimeInstance containercontract.Runtime, dedupRun *tickDedupRun) error {
    shared, askErr := askLeasesAcrossReplicas(runtimeInstance, dedupRun.locker)
    if nil != askErr {
        return askErr
    }

    if true == shared {
        return nil
    }

    warningContext := instance.tickDedupLockerWarningContext(dedupRun)
    warningContext["window"] = instance.tickDedup.window.String()

    if resolved, resolveErr := resolvedLocker(runtimeInstance, dedupRun.locker); nil == resolveErr {
        warningContext["resolvedLocker"] = fmt.Sprintf("%T", resolved)
    }

    writeTickDedupWarning(runtimeInstance, BootWarningNameTickDedupLockerNotSharedLease, tickDedupLockerNotSharedLeaseWarningMessage, warningContext)

    return nil
}

func (instance *RunnerCommand) warnTickDedupLockerAskFailed(runtimeInstance containercontract.Runtime, dedupRun *tickDedupRun, askErr error) {
    warningContext := exception.LogContext(askErr, exception.LogContextOptions{Extra: instance.tickDedupLockerWarningContext(dedupRun)})

    writeTickDedupWarning(runtimeInstance, BootWarningNameTickDedupLockerAskFailed, tickDedupLockerAskFailedWarningMessage, warningContext)
}

/* tickDedupLockerWarningContext names the locker's type and where it came from: the field that configured it, else the registered service */
func (instance *RunnerCommand) tickDedupLockerWarningContext(dedupRun *tickDedupRun) map[string]any {
    warningContext := map[string]any{}

    if nil != dedupRun.locker {
        warningContext["locker"] = fmt.Sprintf("%T", dedupRun.locker)
    }

    if nil == instance.tickDedup.locker {
        warningContext["serviceName"] = lock.ServiceLocker
    } else {
        warningContext["field"] = "RunnerConfig.TickDedup.Locker"
    }

    return warningContext
}

/* a panic resolving the locker the lazy one wraps is an unknown name, so the record leaves it out */
func resolvedLocker(runtimeInstance containercontract.Runtime, locker lockcontract.Locker) (resolved lockcontract.Locker, resolveErr error) {
    defer func() {
        if recovered := recover(); nil != recovered {
            resolved, resolveErr = nil, fmt.Errorf("the locker panicked when resolved: %v", recovered)
        }
    }()

    return lock.ResolvedLocker(runtimeInstance, locker)
}

/* a panic in the asked locker is an unknown answer, as the ticks treat a locker panic as a locker failure, so Run does not die of a diagnostic */
func askLeasesAcrossReplicas(runtimeInstance containercontract.Runtime, locker lockcontract.Locker) (shared bool, askErr error) {
    defer func() {
        if recovered := recover(); nil != recovered {
            shared, askErr = false, fmt.Errorf("the locker panicked when asked whether its leases are shared: %v", recovered)
        }
    }()

    return lockcontract.LeasesAcrossReplicas(runtimeInstance, locker)
}

/* writeTickDedupWarning writes a coded warning through the runtime's logger, left out when the runtime's configuration lists the code; a panic writing it is dropped, as the tick side drops its warning's, so Run does not die of a diagnostic */
func writeTickDedupWarning(runtimeInstance containercontract.Runtime, code string, message string, warningContext map[string]any) {
    defer func() {
        _ = recover()
    }()

    configuration, configurationErr := melodyconfig.ConfigFromRuntime(runtimeInstance)
    if nil == configurationErr && false == exception.IsNil(configuration) {
        if kernelConfiguration := configuration.Kernel(); false == exception.IsNil(kernelConfiguration) && true == slices.Contains(kernelConfiguration.BootWarningsIgnored(), code) {
            return
        }
    }

    logger := logging.LoggerFromRuntime(runtimeInstance)
    warningContext[applicationcontract.BootWarningContextKey] = code

    logger.Warning(message, warningContext)
}

type tickVerdict int

const (
    tickVerdictRun tickVerdict = iota
    tickVerdictSkip
    tickVerdictFailed
    tickVerdictCancelled
)

/* tickClaim is one key's verdict inside one evaluated minute, resolved once by whichever entry asks first, so two entries of one identity get one verdict. */
type tickClaim struct {
    key     string
    tick    time.Time
    hold    time.Duration
    once    sync.Once
    verdict tickVerdict
    cause   error
}

func (instance *RunnerCommand) resolveClaim(runtimeInstance containercontract.Runtime, dedupRun *tickDedupRun, claim *tickClaim) (tickVerdict, error) {
    claim.once.Do(func() {
        claim.verdict, claim.cause = instance.claimTick(runtimeInstance, dedupRun, claim)
    })

    return claim.verdict, claim.cause
}

func (instance *RunnerCommand) claimTick(runtimeInstance containercontract.Runtime, dedupRun *tickDedupRun, claim *tickClaim) (verdict tickVerdict, cause error) {
    if true == instance.wonTicks.holds(claim.key) {
        return tickVerdictRun, nil
    }

    defer func() {
        if recovered := recover(); nil != recovered {
            verdict = tickVerdictFailed
            cause = exception.NewError(
                "cron: the tick dedup locker panicked",
                exceptioncontract.Context{"panicValue": fmt.Sprintf("%v", recovered)},
                exception.PanicCause(recovered),
            )
        }
    }()

    locker, lockerErr := dedupRun.tickLocker(runtimeInstance)
    if nil != lockerErr {
        return tickVerdictFailed, lockerErr
    }

    tickLock, createErr := lock.CreateLock(locker, claim.key, lockcontract.CreateLockOptions{Ttl: bound.Of(claim.hold)})
    if nil != createErr {
        return tickVerdictFailed, createErr
    }

    acquireContext, cancel := context.WithTimeout(runtimeInstance.Context(), instance.tickDedup.callTimeout)
    defer cancel()

    acquired, acquireErr := tickLock.Acquire(runtime.WithContext(runtimeInstance, acquireContext))
    if nil != acquireErr {
        /* an acquire the stop ended is the stop, not an outage */
        if nil != runtimeInstance.Context().Err() {
            return tickVerdictCancelled, acquireErr
        }

        return tickVerdictFailed, acquireErr
    }

    instance.reaskAtTheFirstTickThatReachedTheLocker(runtimeInstance, dedupRun)

    if false == acquired {
        return tickVerdictSkip, nil
    }

    instance.wonTicks.record(claim.key, claim.tick, tickLock, claim.hold)

    return tickVerdictRun, nil
}

/* tickDedupUnavailableFailure is the single-valued link that answers errors.Is against ErrTickDedupUnavailable and keeps the locker's own cause on one chain, the shape commandTimeoutFailure has. */
type tickDedupUnavailableFailure struct {
    cause error
}

func (instance *tickDedupUnavailableFailure) Error() string {
    return ErrTickDedupUnavailable.Error()
}

func (instance *tickDedupUnavailableFailure) Is(target error) bool {
    return ErrTickDedupUnavailable == target
}

func (instance *tickDedupUnavailableFailure) Unwrap() error {
    return instance.cause
}

func newTickDedupUnavailableError(entry *scheduledRunEntry, claim *tickClaim, cause error) error {
    return exception.NewError(
        "cron: the tick dedup locker failed, the tick was not run",
        exceptioncontract.Context{
            "commandName":  entry.commandName,
            "tickDedupKey": claim.key,
            "tick":         claim.tick.Format(time.RFC3339),
        },
        &tickDedupUnavailableFailure{cause: cause},
    )
}

/* wonTick is one tick this runner won: its marker is released once its hold has elapsed, and the row is kept until the wall clock is also past the tick's hold, so a step back still finds it. */
type wonTick struct {
    tick     time.Time
    lock     lockcontract.Lock
    wonAt    time.Time
    hold     time.Duration
    released bool
}

/* wonTickLedger is what makes a runner never refuse itself: a tick it won runs again on a re-evaluation without asking the locker. */
type wonTickLedger struct {
    mutex sync.Mutex
    ticks map[string]*wonTick
}

func newWonTickLedger() *wonTickLedger {
    return &wonTickLedger{ticks: make(map[string]*wonTick)}
}

func (instance *wonTickLedger) holds(key string) bool {
    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    _, held := instance.ticks[key]

    return held
}

/* record dates the hold from after the acquire returned, so the release never precedes the store's own expiry. */
func (instance *wonTickLedger) record(key string, tick time.Time, tickLock lockcontract.Lock, hold time.Duration) {
    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    instance.ticks[key] = &wonTick{tick: tick, lock: tickLock, wonAt: time.Now(), hold: hold}
}

func (instance *wonTickLedger) length() int {
    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    return len(instance.ticks)
}

/* a stopping runner releases nothing: a lease must outlive the process, or a rolling deploy reopens every tick it won */
func (instance *RunnerCommand) sweepWonTicks(runtimeInstance containercontract.Runtime, wallNow time.Time) {
    if nil != runtimeInstance.Context().Err() {
        return
    }

    instance.wonTicks.mutex.Lock()
    due := make(map[string]*wonTick)
    for key, won := range instance.wonTicks.ticks {
        if instance.elapsedSince(won.wonAt) < won.hold {
            continue
        }

        if false == won.released {
            won.released = true
            due[key] = won
        }

        if true == wallNow.After(won.tick.Add(won.hold)) {
            delete(instance.wonTicks.ticks, key)
        }
    }
    instance.wonTicks.mutex.Unlock()

    /* releases run off the scheduler loop, so a stalled lock store never delays the minute's dispatch */
    for key, won := range due {
        instance.inFlight.Add(1)

        go func(key string, won *wonTick) {
            defer instance.inFlight.Done()

            instance.releaseWonTick(runtimeInstance, key, won)
        }(key, won)
    }
}

func (instance *RunnerCommand) releaseWonTick(runtimeInstance containercontract.Runtime, key string, won *wonTick) {
    defer func() {
        _ = recover()
    }()

    releaseContext, cancel := context.WithTimeout(context.WithoutCancel(runtimeInstance.Context()), instance.tickDedup.callTimeout)
    defer cancel()

    releaseErr := won.lock.Release(runtime.WithContext(runtimeInstance, releaseContext))
    if nil == releaseErr {
        return
    }

    logger := logging.LoggerFromRuntime(runtimeInstance)
    logger.Warning(
        "cron runner could not release a won tick; the marker lapses with its ttl",
        exception.LogContext(releaseErr, exception.LogContextOptions{Extra: exceptioncontract.Context{"tickDedupKey": key}}),
    )
}

/* gateTick resolves an entry's claim and answers what replaces its run: a skip row, a failed or cancelled row, or nothing when the entry runs. A locker failure under TickDedupFailureRun runs the entry with a warning, a logger panicking on that warning included. Any other panic in the gate, the application's logger included, is the entry's failed row, as it is around a run. */
func (instance *RunnerCommand) gateTick(
    runtimeInstance containercontract.Runtime,
    dedupRun *tickDedupRun,
    entry *scheduledRunEntry,
    claim *tickClaim,
) (skip *dueSkip, row *dueRun, failure error, counted bool, gated bool) {
    defer func() {
        recovered := recover()
        if nil == recovered {
            return
        }

        runId := logging.GenerateProcessId()
        failure = exception.NewError(
            "cron: the runner panicked gating a scheduled tick",
            exceptioncontract.Context{
                "commandName":  entry.commandName,
                "tickDedupKey": claim.key,
                "cronRunId":    runId,
                "panicValue":   fmt.Sprintf("%v", recovered),
                "panicStack":   string(debug.Stack()),
            },
            exception.PanicCause(recovered),
        )

        failedRow := newDueRun(entry, runId, time.Now(), failure, false)
        skip, row, counted, gated = nil, &failedRow, true, true

        instance.reportContained(runtimeInstance, entry, runId, failure)
    }()

    verdict, cause := instance.resolveClaim(runtimeInstance, dedupRun, claim)

    switch verdict {
    case tickVerdictRun:
        return nil, nil, nil, false, false
    case tickVerdictSkip:
        logger := logging.LoggerFromRuntime(runtimeInstance)
        logger.Debug(
            "cron runner skipped a tick another instance holds",
            map[string]any{"commandName": entry.commandName, "tickDedupKey": claim.key},
        )

        return &dueSkip{
            Command:   entry.commandName,
            Schedule:  entry.schedule,
            Arguments: argumentsOrEmpty(entry.reportedArguments),
            Reason:    TickSkipReasonHeldByAnotherInstance,
        }, nil, nil, false, true
    case tickVerdictCancelled:
        cancelledRow := newDueRun(entry, "", time.Now(), cause, true)

        return nil, &cancelledRow, nil, false, true
    }

    unavailable := newTickDedupUnavailableError(entry, claim, cause)

    if TickDedupFailureRun == entry.tickDedup.failureMode {
        warnTickRunsWithoutItsMarker(runtimeInstance, unavailable)

        return nil, nil, nil, false, false
    }

    runId := logging.GenerateProcessId()
    failedRow := newDueRun(entry, runId, time.Now(), unavailable, false)
    counted = instance.reportRunOutcome(runtimeInstance, entry, runId, unavailable, false)

    return nil, &failedRow, unavailable, counted, true
}

/* warnTickRunsWithoutItsMarker swallows a logger's panic: the mode promises the run, and the warning is all that failed. */
func warnTickRunsWithoutItsMarker(runtimeInstance containercontract.Runtime, unavailable error) {
    defer func() {
        _ = recover()
    }()

    logger := logging.LoggerFromRuntime(runtimeInstance)
    logger.Warning(
        "cron runner could not reach the tick dedup locker and runs the tick without its marker",
        exception.LogContext(unavailable, exception.LogContextOptions{}),
    )
}
