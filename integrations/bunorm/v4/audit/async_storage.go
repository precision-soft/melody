package audit

import (
    "context"
    "errors"
    "sync"
    "sync/atomic"
    "time"

    "github.com/precision-soft/melody/v4/bound"
    "github.com/precision-soft/melody/v4/exception"
    "github.com/precision-soft/melody/v4/logging"
    loggingcontract "github.com/precision-soft/melody/v4/logging/contract"
)

/* AsyncStorageConfig declares the storage's queue: BufferSize, the entries the queue holds before a save is refused as ErrAsyncStorageQueueFull, 1024 when left out, at least 1, unlimited refused, since an unbuffered queue would block the request path on the worker; Logger, the dead-letter logger, the emergency logger when nil, a typed nil refused. */
type AsyncStorageConfig struct {
    BufferSize bound.Count
    Logger     loggingcontract.Logger

    /* BatchSize caps the entries of one table the worker hands the delegate in one Save, taken from what the queue already holds so a lone entry is never held back waiting for company; 100 when left out, at least 1, unlimited refused. A refused batch dead-letters every entry it carried. */
    BatchSize bound.Count
}

var asyncStorageBatchSizeRule = bound.Rule[int]{
    Name:    "AsyncStorageConfig.BatchSize",
    Default: 100,
    Minimum: 1,
}

var asyncStorageBufferSizeRule = bound.Rule[int]{
    Name:    "AsyncStorageConfig.BufferSize",
    Default: 1024,
    Minimum: 1,
}

/* defaultAuditLogger is the logger a dead-letter goes through when the config names none, the emergency logger, so no failed save is silent in an assembly that wired no logger; one instance for the recorder and the storage, so an entry is journaled once. A variable so the test can capture it. */
var defaultAuditLogger = func() loggingcontract.Logger {
    logger, _ := logging.ResolveOptionalLogger(nil, "audit", "Logger")

    return logger
}

/* resolveAuditLogger answers the configured logger, the default when none is, and panics on a typed nil naming field. */
func resolveAuditLogger(logger loggingcontract.Logger, component string, field string) loggingcontract.Logger {
    if nil == logger {
        return defaultAuditLogger()
    }

    resolved, resolveErr := logging.ResolveOptionalLogger(logger, component, field)
    if nil != resolveErr {
        exception.Panic(exception.FromError(resolveErr))
    }

    return resolved
}

type AsyncStorage struct {
    delegate  Storage
    queue     chan asyncEntry
    batchSize int
    logger   loggingcontract.Logger
    wait     sync.WaitGroup
    mutex    sync.RWMutex
    closed   bool

    workerContext context.Context
    workerCancel  context.CancelFunc

    /* outstanding includes the entry in hand, so a close knows whether anything is left without waiting on a goroutine; it and failed share counterMutex as one snapshot */
    counterMutex sync.Mutex
    outstanding  int64
    failed       uint64

    dropped atomic.Uint64
}

func (instance *AsyncStorage) admitEntry() {
    instance.counterMutex.Lock()
    defer instance.counterMutex.Unlock()

    instance.outstanding = instance.outstanding + 1
}

/* settleEntry moves a finished entry out of outstanding and, when its save failed, into failed, in one step so no snapshot sees it in neither count. */
func (instance *AsyncStorage) settleEntry(failed bool) {
    instance.counterMutex.Lock()
    defer instance.counterMutex.Unlock()

    instance.outstanding = instance.outstanding - 1
    if true == failed {
        instance.failed = instance.failed + 1
    }
}

func (instance *AsyncStorage) counterSnapshot() (outstanding int64, failed uint64) {
    instance.counterMutex.Lock()
    defer instance.counterMutex.Unlock()

    return instance.outstanding, instance.failed
}

type asyncEntry struct {
    table string
    entry Entry
}

/* NewAsyncStorage wraps a delegate so entries persist on a background worker; a nil or typed-nil delegate, a typed-nil Logger and a BufferSize outside its rule panic, the last two naming the field. */
func NewAsyncStorage(delegate Storage, config AsyncStorageConfig) *AsyncStorage {
    if true == isNilInterface(delegate) {
        exception.Panic(exception.NewError("async audit storage delegate is nil", nil, nil))
    }

    bufferSize, bufferSizeErr := bound.Resolve(config.BufferSize, asyncStorageBufferSizeRule)
    if nil != bufferSizeErr {
        exception.Panic(exception.FromError(bufferSizeErr))
    }

    batchSize, batchSizeErr := bound.Resolve(config.BatchSize, asyncStorageBatchSizeRule)
    if nil != batchSizeErr {
        exception.Panic(exception.FromError(batchSizeErr))
    }

    logger := resolveAuditLogger(config.Logger, "async audit storage", "AsyncStorageConfig.Logger")

    workerContext, workerCancel := context.WithCancel(context.Background())

    instance := &AsyncStorage{
        delegate:      delegate,
        queue:         make(chan asyncEntry, bufferSize.Value),
        batchSize:     batchSize.Value,
        logger:        logger,
        workerContext: workerContext,
        workerCancel:  workerCancel,
    }

    instance.wait.Add(1)
    go instance.run()

    return instance
}

/* Save queues the entries for the worker and returns without waiting for the delegate, except on a context bound to a transaction the delegate rides (TransactionRider): there the entries go through the delegate synchronously, on the caller's context, and its error is returned as is. An entry the queue cannot take is dead-lettered and reported as ErrAsyncStorageQueueFull or ErrAsyncStorageClosed; every entry is attempted, and the first refusal names each dropped entry under "refused" with its position in the call, and the logger it was dead-lettered through, so a caller retries those alone and a Recorder journals the loss unless that logger is its own. */
func (instance *AsyncStorage) Save(ctx context.Context, table string, entries []Entry) error {
    /* a bound context's rows ride its transaction synchronously, since queued they could land after a rollback; a delegate that cannot ride it is queued */
    if binding, isBound := ctx.Value(databaseContextKey{}).(*boundDatabase); true == isBound && nil != binding && nil != binding.handle {
        if rider, isRider := instance.delegate.(TransactionRider); true == isRider && true == rider.RidesTransactionOf(binding.origin) {
            return instance.delegate.Save(ctx, table, entries)
        }
    }

    instance.mutex.RLock()

    /* read once for the whole call, so the dead-letter and the refusal name the same logger */
    logger := instance.deadLetterLogger()

    if true == instance.closed {
        instance.mutex.RUnlock()

        var refused []map[string]any
        for index, entry := range entries {
            refused = append(refused, entryIdentity(index, entry))
            instance.dropped.Add(1)
            instance.deadLetterThrough(logger, table, entry, exception.NewError("async audit storage is closed, dropped the entry", map[string]any{"table": table}, ErrAsyncStorageClosed))
        }

        if 0 == len(refused) {
            return nil
        }

        return exception.NewError("async audit storage is closed, dropped the entries", map[string]any{"table": table, "dropped": len(refused), "refused": refused}, &journaledRefusal{sentinel: ErrAsyncStorageClosed, journal: logger})
    }

    /* the refusal names each dropped entry, not a count: one call can be split between the queue and the journal, and a retry of the whole batch would store the admitted entries twice */
    var refused []map[string]any
    var refusedEntries []Entry
    for index, entry := range entries {
        select {
        case instance.queue <- asyncEntry{table: table, entry: entry}:
            instance.admitEntry()
        default:
            refused = append(refused, entryIdentity(index, entry))
            refusedEntries = append(refusedEntries, entry)
            instance.dropped.Add(1)
        }
    }

    /* the dead-letter logger runs after the read lock is released, since a logger that re-enters the storage, closing it, would otherwise wait on the lock this call holds */
    instance.mutex.RUnlock()

    for _, entry := range refusedEntries {
        instance.deadLetterThrough(logger, table, entry, exception.NewError("async audit queue is full, dropped the entry", map[string]any{"table": table}, ErrAsyncStorageQueueFull))
    }

    if 0 == len(refused) {
        return nil
    }

    return exception.NewError("async audit queue is full, dropped the entries", map[string]any{"table": table, "dropped": len(refused), "refused": refused}, &journaledRefusal{sentinel: ErrAsyncStorageQueueFull, journal: logger})
}

/* entryIdentity is what a refusal carries for an entry it names, enough to retry it alone. The index is the entry's position in the call, since two entries of one call can carry the same entity, id and operation. */
func entryIdentity(index int, entry Entry) map[string]any {
    return map[string]any{"index": index, "entity": entry.Entity, "entityId": entry.EntityId, "operation": entry.Operation}
}

func (instance *AsyncStorage) Dropped() uint64 {
    return instance.dropped.Load()
}

func (instance *AsyncStorage) Failed() uint64 {
    _, failed := instance.counterSnapshot()

    return failed
}

/* closeGracesWithin splits what the caller's deadline leaves, read once at entry, into the drain and the cancellation stretch: each is half the remainder less a margin kept back so the cooperative stretch ends before the deadline. The floor is bound.TimeoutMinimum, the shortest stretch that is a measurement of a delegate's reaction. Between one and two floors the drain keeps its half and the cancellation gives its half up, since no reaction can be observed in it; below the floor, or on a cancelled context, both are zero. A context with no deadline answers unbounded: the drain waits for the worker however long it takes. */
func (instance *AsyncStorage) closeGracesWithin(closeContext context.Context) (drainGrace time.Duration, cancellationGrace time.Duration, bounded bool) {
    if nil != closeContext.Err() {
        return 0, 0, true
    }

    deadline, hasDeadline := closeContext.Deadline()
    if false == hasDeadline {
        return 0, 0, false
    }

    remaining := time.Until(deadline)

    if bound.TimeoutMinimum > remaining {
        return 0, 0, true
    }

    /* a margin keeps the cancellation stretch's timer ahead of the caller's deadline, which would otherwise fire in the same instant */
    margin := max(bound.TimeoutMinimum, remaining/asyncStorageCloseMarginDivisor)
    grace := (remaining - margin) / 2

    if bound.TimeoutMinimum > grace {
        return grace, 0, true
    }

    return grace, grace, true
}

/* asyncStorageCloseMarginDivisor sizes the margin a deadline-bound close keeps back before it splits the remainder into its two stretches: an eighth of it, and never less than the floor */
const asyncStorageCloseMarginDivisor = 8

/* CloseWithContext spends a deadline its caller declares on two stretches, the drain and the cancellation. With no deadline, CloseWithContext drains the queue and joins the worker however long it takes, a cancellation of the caller's context still ending the wait; the application's teardown timeout is what bounds it. Past the first grace the worker's context is cancelled and the answer counts the entries dead-lettered and those a delegate that ignored the cancellation stored; past the second the worker is abandoned with the entries it still holds, and the answer names how many. The delegate is never closed, since it belongs to whoever built it, and a close with nothing outstanding, or a second close while the first drains, answers nil at once. A storage with nothing outstanding answers nil whatever the deadline. A deadline already passed leaves both stretches at zero: the queue is closed, the worker cancelled, and the answer counts what was still outstanding — the save in hand included — without claiming the save ignored a cancellation it was given no grace to react to, which is the whole of what the operator can still be told once the budget is gone. */
func (instance *AsyncStorage) CloseWithContext(closeContext context.Context) error {
    /* read once, before anything waits: only a context already ended here is one the caller ended before the close began */
    entryErr := closeContext.Err()

    drainGrace, cancellationGrace, bounded := instance.closeGracesWithin(closeContext)

    instance.mutex.Lock()
    alreadyClosed := instance.closed
    if false == alreadyClosed {
        instance.closed = true
        close(instance.queue)
    }
    instance.mutex.Unlock()

    /* a second closer owns nothing here: the first is draining under its own graces, so this one answers nil at once rather than cancelling the worker under that drain */
    if true == alreadyClosed {
        return nil
    }

    /* nothing outstanding means nothing to abandon or cancel, so neither grace is reached. The answer comes from the producers' count, which falls to zero only once every accepted entry is settled and cannot rise once the queue is closed under the lock a save holds. */
    if outstanding, _ := instance.counterSnapshot(); 0 == outstanding {
        return nil
    }

    drained := make(chan struct{})
    go func() {
        instance.wait.Wait()
        close(drained)
    }()

    /* the wait reads the caller's context too, so a cancellation during the drain ends it the way a spent deadline does, with no grace left for a reaction */
    budgetWithdrawn := false
    budgetSpentDuringDrain := false

    switch awaitDrain(drained, closeContext.Done(), drainGrace, bounded) {
    case drainedInTime:
        return nil
    case drainBudgetWithdrawn:
        /* a deadline passed at entry leaves the drain no grace and makes Done ready together with the zero timer: that is the spent budget named below, not a withdrawal; a deadline reached during the drain is read just after, and only a cancellation is the caller withdrawing the budget */
        budgetWithdrawn = (false == bounded || 0 < drainGrace) && false == closeDeadlineReached(closeContext)
    }

    /* a drain that was given a grace and ends with the deadline reached leaves the cancellation none to observe a reaction in, whichever case answered: on a stalled machine the drain timer and the deadline are ready together, and select picks at random */
    if 0 < drainGrace && false == budgetWithdrawn && true == closeDeadlineReached(closeContext) {
        budgetSpentDuringDrain = true
    }

    /* what the worker held at the cancellation is the figure every answer below counts against, read as one snapshot with the failures */
    outstandingAtCancellation, failedAtCancellation := instance.counterSnapshot()

    instance.workerCancel()

    /* the drain timer can fire between the worker's last settle and its drained signal: nothing is in hand then, and the promise above — nil for nothing outstanding — holds here too, where the counted verdicts below would report a cancelled save that never was */
    if 0 == outstandingAtCancellation {
        return nil
    }

    if true == budgetWithdrawn {
        return instance.cancelledWithoutAGraceVerdict(closeContext.Err(), "async audit storage had its close cancelled by its caller during the drain; the save in hand was cancelled without a grace to observe its reaction, and the entries still outstanding were not confirmed stored")
    }

    /* the deadline carries its own error as the cause, so errors.Is reads context.DeadlineExceeded off the answer */
    if true == budgetSpentDuringDrain {
        return instance.cancelledWithoutAGraceVerdict(closeContext.Err(), "async audit storage reached its close deadline during the drain, its budget already spent before the save in hand could be given a grace to observe its reaction; the entries still outstanding were not confirmed stored")
    }

    /* a zero grace observes no reaction and is decided before any timer, since a zero timer is not now */
    if 0 >= cancellationGrace {
        if true == errors.Is(entryErr, context.Canceled) {
            return instance.cancelledWithoutAGraceVerdict(entryErr, "async audit storage had its close cancelled by its caller before it began; the save in hand was cancelled without a grace to observe its reaction, and the entries still outstanding were not confirmed stored")
        }

        noGraceErr := closeContext.Err()
        if true == errors.Is(noGraceErr, context.Canceled) {
            return instance.cancelledWithoutAGraceVerdict(noGraceErr, "async audit storage had its close cancelled by its caller with no grace left to observe a reaction in; the save in hand was cancelled, and the entries still outstanding were not confirmed stored")
        }

        return instance.cancelledWithoutAGraceVerdict(noGraceErr, "async audit storage was closed with its budget already spent, or with less of it left than a grace is measured against; the save in hand was cancelled without a grace to observe its reaction, and the entries still outstanding were not confirmed stored")
    }

    /* the answer past this wait is still not nil when the worker DID react: the saves it reacted to were dead-lettered, which is what the counted verdict below says */
    drainedAfterCancellation := false
    var abandonCause error
    cancellationStartedAt := time.Now()

    switch awaitDrain(drained, closeContext.Done(), cancellationGrace, bounded) {
    case drainedInTime:
        drainedAfterCancellation = true
    case drainBudgetWithdrawn:
        /* a deadline reached during this stretch is the budget running out on a save that has not reacted, the abandonment the stretch's timer reports below; only a cancellation is the caller withdrawing it */
        if false == closeDeadlineReached(closeContext) {
            return instance.cancelledWithoutAGraceVerdict(closeContext.Err(), "async audit storage had its close cancelled by its caller while it waited for the save in hand to react to its cancellation; the entries still outstanding were not confirmed stored")
        }

        abandonCause = closeContext.Err()
    }

    /* the grace timer and the deadline can be ready in one instant, and select picks at random: a deadline reached by the time the timer answered is the deadline cutting the grace short, as the other pick reads it, and the answer carries it as its cause */
    if false == drainedAfterCancellation && nil == abandonCause && true == closeDeadlineReached(closeContext) {
        abandonCause = closeContext.Err()
    }

    if false == drainedAfterCancellation {
        abandonMessage := "async audit storage abandoned a save that ignored its cancellation after a second drain grace; the entries still queued behind it are not stored yet, and the worker writes them only if the delegate ever answers"
        abandonContext := map[string]any{"grace": cancellationGrace.String(), "outstanding": instance.outstandingEntries(), "queued": len(instance.queue)}

        /* the deadline, not the grace, ended the wait: the answer says how long the save was actually given */
        if nil != abandonCause {
            abandonMessage = "async audit storage abandoned a save that ignored its cancellation until the close deadline cut the second drain grace short; the entries still queued behind it are not stored yet, and the worker writes them only if the delegate ever answers"
            abandonContext["waited"] = time.Since(cancellationStartedAt).String()
        }

        return exception.NewError(abandonMessage, abandonContext, abandonCause)
    }

    /* what the worker did with the entries it held is read off its counters, not the clock: a delegate that reads its context dead-letters them, one that does not stores them, and one that reacts only to the save in hand does some of each */
    _, failedAfterDrain := instance.counterSnapshot()
    deadLettered := int64(failedAfterDrain - failedAtCancellation)
    stored := max(outstandingAtCancellation-deadLettered, 0)

    verdictContext := map[string]any{"grace": drainGrace.String(), "outstanding": outstandingAtCancellation, "deadLettered": deadLettered, "stored": stored}

    switch {
    case 0 == stored:
        return exception.NewError("async audit storage cancelled the save still in hand after the drain grace; the entries then outstanding were dead-lettered", verdictContext, nil)
    case 0 == deadLettered:
        return exception.NewError("async audit storage cancelled the save still in hand after the drain grace, and the delegate stored every entry then outstanding without reading the cancellation", verdictContext, nil)
    default:
        return exception.NewError("async audit storage cancelled the save still in hand after the drain grace; of the entries then outstanding some were dead-lettered and the delegate stored the rest without reading the cancellation", verdictContext, nil)
    }
}

type drainOutcome int

const (
    drainedInTime drainOutcome = iota
    drainBudgetWithdrawn
    drainGraceRanOut
)

/* awaitDrain waits for the drain under a grace, watching the caller's Done beside the clock; an unbounded wait has no clock. When the drain and another case are ready in the same instant the select picks at random, so the drain is read again and a drain that is done is answered as done. */
func awaitDrain(drained <-chan struct{}, done <-chan struct{}, grace time.Duration, bounded bool) drainOutcome {
    var graceRanOut <-chan time.Time
    if true == bounded {
        graceRanOut = time.After(grace)
    }

    select {
    case <-drained:
        return drainedInTime
    case <-done:
        select {
        case <-drained:
            return drainedInTime
        default:
        }

        return drainBudgetWithdrawn
    case <-graceRanOut:
        select {
        case <-drained:
            return drainedInTime
        default:
        }

        return drainGraceRanOut
    }
}

/* cancelledWithoutAGraceVerdict is the answer of a close that cancelled the worker with no stretch left to observe a reaction in — the budget spent before the storage was reached, or withdrawn by the caller during a stretch — and it counts what was outstanding rather than claiming anything about what the delegate did with it. A withdrawal carries the caller's context error as its cause, so errors.Is reads context.Canceled off the answer; a deadline reached during the drain or passed at entry carries context.DeadlineExceeded, a context cancelled at entry or since carries context.Canceled, and a remainder below the floor carries none while the context has not ended, context.DeadlineExceeded once its deadline passed before the close answered. */
func (instance *AsyncStorage) cancelledWithoutAGraceVerdict(cause error, message string) error {
    return exception.NewError(message, map[string]any{"outstanding": instance.outstandingEntries(), "queued": len(instance.queue)}, cause)
}

/* closeDeadlineReached reports whether the close context ended because its deadline passed rather than because its caller cancelled it: the first is the budget the caller declared running out, the second the caller withdrawing it */
func closeDeadlineReached(closeContext context.Context) bool {
    return errors.Is(closeContext.Err(), context.DeadlineExceeded)
}

func (instance *AsyncStorage) outstandingEntries() int64 {
    outstanding, _ := instance.counterSnapshot()

    return outstanding
}

func (instance *AsyncStorage) run() {
    defer instance.wait.Done()

    var carried *asyncEntry
    for {
        var first asyncEntry
        if nil != carried {
            first = *carried
            carried = nil
        } else {
            item, open := <-instance.queue
            if false == open {
                return
            }
            first = item
        }

        batch := []Entry{first.entry}

    collecting:
        for len(batch) < instance.batchSize {
            select {
            case item, open := <-instance.queue:
                if false == open {
                    break collecting
                }

                /* a batch is one table's, since the delegate writes one table per call; the entry of another opens the next batch */
                if item.table != first.table {
                    carried = &item
                    break collecting
                }

                batch = append(batch, item.entry)
            default:
                break collecting
            }
        }

        failed := instance.saveBatch(first.table, batch)
        for range batch {
            instance.settleEntry(failed)
        }
    }
}

/* saveBatch is one delegate write under a recovery boundary, answering whether the save failed: the worker is a bare goroutine, so a panicking delegate is dead-lettered like any failed save instead of crashing the process. */
func (instance *AsyncStorage) saveBatch(table string, entries []Entry) (failed bool) {
    defer func() {
        recovered := recover()
        if nil == recovered {
            return
        }

        failed = true
        for _, entry := range entries {
            instance.deadLetter(table, entry, exception.NewError(
                "audit storage panicked while saving the entry",
                map[string]any{"panic": recovered},
                exception.PanicCause(recovered),
            ))
        }
    }()

    if saveErr := instance.delegate.Save(instance.workerContext, table, entries); nil != saveErr {
        for _, entry := range entries {
            instance.deadLetter(table, entry, saveErr)
        }

        return true
    }

    return false
}

func (instance *AsyncStorage) deadLetterLogger() loggingcontract.Logger {
    return instance.logger
}

func (instance *AsyncStorage) deadLetter(table string, entry Entry, saveErr error) {
    instance.deadLetterThrough(instance.deadLetterLogger(), table, entry, saveErr)
}

/* deadLetterThrough is deadLetter with the journal chosen by the caller, for the refusal that has to name the same one. */
func (instance *AsyncStorage) deadLetterThrough(logger loggingcontract.Logger, table string, entry Entry, saveErr error) {
    if nil == logger {
        return
    }

    /* the record carries the whole cause chain and the change-set redacted with every encrypted column masked */
    logger.Error("async audit entry could not be stored; dead-lettering", exception.LogContext(saveErr, exception.LogContextOptions{
        Extra: map[string]any{
            "table":         table,
            "entity":        entry.Entity,
            "entityId":      entry.EntityId,
            "operation":     entry.Operation,
            "changes":       entry.deadLetterChanges(),
            "actor":         entry.Actor,
            "transactionId": entry.TransactionId,
            "createdAt":     entry.CreatedAt,
        },
    }))
}

var _ Storage = (*AsyncStorage)(nil)
