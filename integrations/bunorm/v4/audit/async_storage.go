package audit

import (
    "context"
    "errors"
    "fmt"
    "sync"
    "sync/atomic"
    "time"

    "github.com/precision-soft/melody/integrations/bunorm/v4/internal/transactioncontext"
    "github.com/precision-soft/melody/v4/bound"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/container/runtime"
    "github.com/precision-soft/melody/v4/exception"
    "github.com/precision-soft/melody/v4/logging"
    loggingcontract "github.com/precision-soft/melody/v4/logging/contract"
)

/* AsyncStorageConfig declares the storage's queue size and dead-letter logger. */
type AsyncStorageConfig struct {
    BufferSize bound.Count
    Logger     loggingcontract.Logger

    /* BatchSize caps the entries of one table the worker hands the delegate in one Save, taken from what the queue already holds; 100 when left out, at least 1, unlimited refused. A refused batch dead-letters every entry it carried. */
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

var defaultAuditLogger = func() loggingcontract.Logger {
    logger, _ := logging.ResolveOptionalLogger(nil, "audit", "Logger")

    return logger
}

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
    delegate Storage
    /* openFlushRun opens the run a flush saves under, over a scope of its own that the flush closes */
    openFlushRun func(flushContext context.Context) (containercontract.Runtime, error)
    /* flushParentScope is what the flush runs open from when the storage was built from a runtime; the worker closes it as it ends */
    flushParentScope containercontract.Scope
    queue            chan asyncEntry
    batchSize        int
    logger           loggingcontract.Logger
    wait             sync.WaitGroup
    mutex            sync.RWMutex
    closed           bool
    /* closeDone closes once closeErr holds the first close's answer */
    closeDone chan struct{}
    closeErr  error

    workerContext context.Context
    workerCancel  context.CancelFunc

    /* includes the entry in hand; guarded with failed by counterMutex as one snapshot */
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

/* NewAsyncStorage wraps a delegate so entries persist on a background worker; a nil or typed-nil delegate or container, a typed-nil Logger and a BufferSize outside its rule panic, the last two naming the field. Each flush runs under a run runtime over a scope of serviceContainer of its own, since the request that queued an entry may be over by then. */
func NewAsyncStorage(delegate Storage, serviceContainer containercontract.Container, config AsyncStorageConfig) *AsyncStorage {
    if true == exception.IsNil(delegate) {
        exception.Panic(exception.NewError("async audit storage delegate is nil", nil, nil))
    }

    if true == exception.IsNil(serviceContainer) {
        exception.Panic(exception.NewError("async audit storage container is nil", map[string]any{"argument": "serviceContainer"}, nil))
    }

    instance := newAsyncStorage(delegate, config)
    instance.openFlushRun = func(flushContext context.Context) (containercontract.Runtime, error) {
        return runtime.NewRun(flushContext, serviceContainer.NewScope()), nil
    }
    instance.start()

    return instance
}

/* NewAsyncStorageFromRuntime is NewAsyncStorage for a provider, which holds no container. Each flush runs under a child run of a run opened here from parentRuntime, the runtime resolver.Runtime() answers the provider, so a scoped storage still flushes what is queued when its own scope closes. The boot runtime opens no child run, so neither the storage nor a service that resolves it is registered with BuiltAtBoot. A nil runtime, a boot one, or one whose scope cannot open a child scope, panics naming the argument. */
func NewAsyncStorageFromRuntime(delegate Storage, parentRuntime containercontract.Runtime, config AsyncStorageConfig) *AsyncStorage {
    if true == exception.IsNil(delegate) {
        exception.Panic(exception.NewError("async audit storage delegate is nil", nil, nil))
    }

    if true == exception.IsNil(parentRuntime) {
        exception.Panic(exception.NewError("async audit storage runtime is nil", map[string]any{"argument": "parentRuntime"}, nil))
    }

    /* the configuration is judged first, since the worker alone closes the scope opened below */
    instance := newAsyncStorage(delegate, config)

    flushParent, openErr := runtime.NewChildRun(context.Background(), parentRuntime)
    if nil != openErr {
        exception.Panic(exception.NewError("async audit storage runtime cannot open the run of a flush", map[string]any{"argument": "parentRuntime"}, openErr))
    }

    instance.flushParentScope = flushParent.Scope()
    instance.openFlushRun = func(flushContext context.Context) (containercontract.Runtime, error) {
        return runtime.NewChildRun(flushContext, flushParent)
    }
    instance.start()

    return instance
}

func newAsyncStorage(delegate Storage, config AsyncStorageConfig) *AsyncStorage {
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

    return &AsyncStorage{
        delegate:      delegate,
        queue:         make(chan asyncEntry, bufferSize.Value),
        batchSize:     batchSize.Value,
        logger:        logger,
        workerContext: workerContext,
        workerCancel:  workerCancel,
    }
}

func (instance *AsyncStorage) start() {
    instance.wait.Add(1)
    go instance.run()
}

/* Save queues the entries for the worker, or writes them through a delegate that rides the bound transaction; see the README. */
func (instance *AsyncStorage) Save(runtimeInstance containercontract.Runtime, table string, entries []Entry, options SaveOptions) error {
    if nilErr := containercontract.RefuseNilRuntime(runtimeInstance, "audit.AsyncStorage.Save"); nil != nilErr {
        return nilErr
    }

    /* queued, a bound context's rows could land after a rollback */
    if binding, isBound := transactioncontext.From(runtimeInstance.Context()); true == isBound {
        if rider, isRider := instance.delegate.(TransactionRider); true == isRider {
            for ; nil != binding; binding = binding.Outer {
                if true == rider.RidesTransactionOf(binding.Origin) {
                    return instance.delegate.Save(runtimeInstance, table, entries, options)
                }
            }
        }
    }

    instance.mutex.RLock()

    /* read once, so the dead-letter and the refusal name the same logger */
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

    /* after the read lock is released: a logger that closes the storage would wait on it */
    instance.mutex.RUnlock()

    for _, entry := range refusedEntries {
        instance.deadLetterThrough(logger, table, entry, exception.NewError("async audit queue is full, dropped the entry", map[string]any{"table": table}, ErrAsyncStorageQueueFull))
    }

    if 0 == len(refused) {
        return nil
    }

    return exception.NewError("async audit queue is full, dropped the entries", map[string]any{"table": table, "dropped": len(refused), "refused": refused}, &journaledRefusal{sentinel: ErrAsyncStorageQueueFull, journal: logger})
}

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

/* each stretch is half the remainder less a margin; between one and two floors only the drain keeps its half, below the floor both are zero */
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

    margin := max(bound.TimeoutMinimum, remaining/asyncStorageCloseMarginDivisor)
    grace := (remaining - margin) / 2

    if bound.TimeoutMinimum > grace {
        return grace, 0, true
    }

    return grace, grace, true
}

const asyncStorageCloseMarginDivisor = 8

/* CloseWithContext drains the queue, then cancels the worker, within the caller's deadline, a nil context meaning no deadline; a later call waits for the first one's answer within its own context. See the README. */
func (instance *AsyncStorage) CloseWithContext(closeContext context.Context) error {
    if nil == closeContext {
        closeContext = context.Background()
    }

    /* only a context already ended here is one the caller ended before the close began */
    entryErr := closeContext.Err()

    drainGrace, cancellationGrace, bounded := instance.closeGracesWithin(closeContext)

    instance.mutex.Lock()
    if true == instance.closed {
        closeDone := instance.closeDone
        instance.mutex.Unlock()

        select {
        case <-closeDone:
            return instance.closeErr
        case <-closeContext.Done():
            return exception.NewError("async audit storage is still closing under an earlier call; this call's context ended before that close answered", nil, context.Cause(closeContext))
        }
    }
    instance.closed = true
    instance.closeDone = make(chan struct{})
    close(instance.queue)
    instance.mutex.Unlock()

    closeErr := instance.drainAndStop(closeContext, entryErr, drainGrace, cancellationGrace, bounded)
    instance.closeErr = closeErr
    close(instance.closeDone)

    return closeErr
}

func (instance *AsyncStorage) drainAndStop(closeContext context.Context, entryErr error, drainGrace time.Duration, cancellationGrace time.Duration, bounded bool) error {
    if outstanding, _ := instance.counterSnapshot(); 0 == outstanding {
        return nil
    }

    drained := make(chan struct{})
    go func() {
        instance.wait.Wait()
        close(drained)
    }()

    budgetWithdrawn := false
    budgetSpentDuringDrain := false

    switch awaitDrain(drained, closeContext.Done(), drainGrace, bounded) {
    case drainedInTime:
        return nil
    case drainBudgetWithdrawn:
        /* a deadline passed at entry is the spent budget, not a withdrawal */
        budgetWithdrawn = (false == bounded || 0 < drainGrace) && false == closeDeadlineReached(closeContext)
    }

    /* with a grace given, a reached deadline leaves the cancellation none: select picks at random when both are ready */
    if 0 < drainGrace && false == budgetWithdrawn && true == closeDeadlineReached(closeContext) {
        budgetSpentDuringDrain = true
    }

    outstandingAtCancellation, failedAtCancellation := instance.counterSnapshot()
    queuedAtCancellation := len(instance.queue)

    instance.workerCancel()

    /* the drain timer can fire between the last settle and the drained signal: nothing is in hand then */
    if 0 == outstandingAtCancellation {
        return nil
    }

    if true == budgetWithdrawn {
        return cancelledWithoutAGraceVerdict(closeContext.Err(), outstandingAtCancellation, queuedAtCancellation, "async audit storage had its close cancelled by its caller during the drain; the save in hand was cancelled without a grace to observe its reaction, and the entries still outstanding were not confirmed stored")
    }

    if true == budgetSpentDuringDrain {
        return cancelledWithoutAGraceVerdict(closeContext.Err(), outstandingAtCancellation, queuedAtCancellation, "async audit storage reached its close deadline during the drain, its budget already spent before the save in hand could be given a grace to observe its reaction; the entries still outstanding were not confirmed stored")
    }

    /* a zero timer is not now, so a zero grace is decided before any timer */
    if 0 >= cancellationGrace {
        if true == errors.Is(entryErr, context.Canceled) {
            return cancelledWithoutAGraceVerdict(entryErr, outstandingAtCancellation, queuedAtCancellation, "async audit storage had its close cancelled by its caller before it began; the save in hand was cancelled without a grace to observe its reaction, and the entries still outstanding were not confirmed stored")
        }

        noGraceErr := closeContext.Err()
        if true == errors.Is(noGraceErr, context.Canceled) {
            return cancelledWithoutAGraceVerdict(noGraceErr, outstandingAtCancellation, queuedAtCancellation, "async audit storage had its close cancelled by its caller with no grace left to observe a reaction in; the save in hand was cancelled, and the entries still outstanding were not confirmed stored")
        }

        return cancelledWithoutAGraceVerdict(noGraceErr, outstandingAtCancellation, queuedAtCancellation, "async audit storage was closed with its budget already spent, or with less of it left than a grace is measured against; the save in hand was cancelled without a grace to observe its reaction, and the entries still outstanding were not confirmed stored")
    }

    drainedAfterCancellation := false
    var abandonCause error
    cancellationStartedAt := time.Now()

    switch awaitDrain(drained, closeContext.Done(), cancellationGrace, bounded) {
    case drainedInTime:
        drainedAfterCancellation = true
    case drainBudgetWithdrawn:
        if false == closeDeadlineReached(closeContext) {
            return cancelledWithoutAGraceVerdict(closeContext.Err(), outstandingAtCancellation, queuedAtCancellation, "async audit storage had its close cancelled by its caller while it waited for the save in hand to react to its cancellation; the entries still outstanding were not confirmed stored")
        }

        abandonCause = closeContext.Err()
    }

    /* select picks at random when the grace timer and the deadline are ready together: a reached deadline is the cause */
    if false == drainedAfterCancellation && nil == abandonCause && true == closeDeadlineReached(closeContext) {
        abandonCause = closeContext.Err()
    }

    if false == drainedAfterCancellation {
        abandonMessage := "async audit storage abandoned a save that ignored its cancellation after a second drain grace; the entries still queued behind it are not stored yet, and the worker writes them only if the delegate ever answers"
        abandonContext := map[string]any{"grace": cancellationGrace.String(), "outstanding": instance.outstandingEntries(), "queued": len(instance.queue)}

        if nil != abandonCause {
            abandonMessage = "async audit storage abandoned a save that ignored its cancellation until the close deadline cut the second drain grace short; the entries still queued behind it are not stored yet, and the worker writes them only if the delegate ever answers"
            abandonContext["waited"] = time.Since(cancellationStartedAt).String()
        }

        return exception.NewError(abandonMessage, abandonContext, abandonCause)
    }

    /* read off the worker's counters, not the clock: a delegate may react to some saves and not others */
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

/* select picks at random among ready cases, so a done drain is read again and answered as done */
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

/* counts what the cancellation found outstanding, claiming nothing about what the delegate did with it: a save may settle before the verdict is written */
func cancelledWithoutAGraceVerdict(cause error, outstandingAtCancellation int64, queuedAtCancellation int, message string) error {
    return exception.NewError(message, map[string]any{"outstanding": outstandingAtCancellation, "queued": queuedAtCancellation}, cause)
}

func closeDeadlineReached(closeContext context.Context) bool {
    return errors.Is(closeContext.Err(), context.DeadlineExceeded)
}

func (instance *AsyncStorage) outstandingEntries() int64 {
    outstanding, _ := instance.counterSnapshot()

    return outstanding
}

func (instance *AsyncStorage) run() {
    defer instance.wait.Done()

    if nil != instance.flushParentScope {
        defer instance.closeFlushScope(instance.flushParentScope)
    }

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

/* the worker is a bare goroutine, so a panicking delegate is dead-lettered instead of crashing the process */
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

    /* the queuing runtime is never kept: its request may be over and its scope closed */
    flushRun, openErr := instance.openFlushRun(instance.workerContext)
    if nil != openErr {
        for _, entry := range entries {
            instance.deadLetter(table, entry, openErr)
        }

        return true
    }

    defer instance.closeFlushScope(flushRun.Scope())

    if saveErr := instance.delegate.Save(flushRun, table, entries, SaveOptions{}); false == exception.IsNil(saveErr) {
        for _, entry := range entries {
            instance.deadLetter(table, entry, saveErr)
        }

        return true
    }

    return false
}

func (instance *AsyncStorage) closeFlushScope(flushScope containercontract.Scope) {
    closeErr := flushScope.CloseWithContext(context.Background())
    if nil == closeErr || nil == instance.logger {
        return
    }

    defer containLoggerPanic()

    instance.logger.Error("async audit storage could not close the scope of a flush", exception.LogContext(closeErr, exception.LogContextOptions{}))
}

func (instance *AsyncStorage) deadLetterLogger() loggingcontract.Logger {
    return instance.logger
}

func (instance *AsyncStorage) deadLetter(table string, entry Entry, saveErr error) {
    instance.deadLetterThrough(instance.deadLetterLogger(), table, entry, saveErr)
}

func (instance *AsyncStorage) deadLetterThrough(logger loggingcontract.Logger, table string, entry Entry, saveErr error) {
    if nil == logger {
        return
    }

    defer containLoggerPanic()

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

/* containLoggerPanic keeps a logger that panics from ending the process: the worker has no caller to contain it */
func containLoggerPanic() {
    if recovered := recover(); nil != recovered {
        logging.EmergencyLogger().Error("the logger of the async audit storage panicked", loggingcontract.Context{"panic": fmt.Sprint(recovered)})
    }
}

var _ Storage = (*AsyncStorage)(nil)
