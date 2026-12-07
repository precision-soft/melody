package bunorm

import (
    "context"
    "database/sql/driver"
    "errors"
    "fmt"
    "io"
    "net"
    "sync"
    "sync/atomic"
    "time"

    "github.com/uptrace/bun"

    "github.com/precision-soft/melody/v4/bound"
    "github.com/precision-soft/melody/v4/container"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/container/runtime"
    "github.com/precision-soft/melody/v4/exception"
)

/* SplitterConfig declares the replicas a splitter reads from and how it judges them: ReplicaNames in the order the reads rotate over, none routing every read to the primary, an empty name refused by its index; ReplicaRetryInterval the time a replica found unreachable is skipped before it is judged again and the period of the health probe, 5s when left out, at least 1ms, unlimited refused, since a replica never judged again is a silent primary-only split. */
type SplitterConfig struct {
    ReplicaNames         []string
    ReplicaRetryInterval bound.Duration

    /* PrimaryFallbackDisabled answers an unreachable replica's read with its failure instead of opening the primary, for a primary sized for writes only; the replica is still remembered for ReplicaRetryInterval, so its reads fail without dialling it again. */
    PrimaryFallbackDisabled bool

    /* ProbeTimeout bounds each ping that judges an open replica, the health probe's and the one a failed query asks for: 1s when left out, at least 1ms, unlimited refused, since a ping on a blackholed replica would otherwise wait on the driver's own timeouts. */
    ProbeTimeout bound.Duration

    /* HealthProbeDisabled stops the background probe that pings every open replica each ReplicaRetryInterval, for a deployment whose replicas a proxy already judges; a replica is then judged only by its failed queries and by its opens. */
    HealthProbeDisabled bool

    /* QueryFailureWatchDisabled stops the watch of the replicas' queries, whose connection failure asks for a ping that marks the replica unreachable when it fails too; a replica is then judged only by the health probe and by its opens. */
    QueryFailureWatchDisabled bool
}

/* long enough that a dead replica does not cost every read a connect timeout, short enough that a recovered one takes reads back promptly */
var splitterReplicaRetryIntervalRule = bound.Rule[time.Duration]{
    Name:    "SplitterConfig.ReplicaRetryInterval",
    Default: 5 * time.Second,
    Minimum: bound.TimeoutMinimum,
}

/* a healthy replica answers a ping in milliseconds, so a second tells a dead one apart without holding the probe on the driver's timeouts */
var splitterProbeTimeoutRule = bound.Rule[time.Duration]{
    Name:    "SplitterConfig.ProbeTimeout",
    Default: time.Second,
    Minimum: bound.TimeoutMinimum,
}

/* NewReadWriteSplitter routes writes to the primary and reads round-robin over the replicas; a nil registry, an empty primary name, an empty replica name, a primary or replica name the registry holds no definition under, ErrProviderDefinitionNotFound in the chain, and a ReplicaRetryInterval or a ProbeTimeout outside its rule panic, the last two naming the field. It watches each replica's queries from its next open on, a replica already open being covered by the health probe alone and named by a warning, and starts the health probe, which runs until the registry is closed: one splitter per registry and primary is the shape, since each one probes on its own. */
func NewReadWriteSplitter(registry *ManagerRegistry, primaryName string, config SplitterConfig) *ReadWriteSplitter {
    if nil == registry {
        exception.Panic(exception.NewError("read/write splitter registry is nil", nil, nil))
    }

    if "" == primaryName {
        exception.Panic(exception.NewError("read/write splitter primary name is empty", nil, nil))
    }

    if false == registry.HasProviderDefinition(primaryName) {
        exception.Panic(exception.NewError("read/write splitter primary names no provider definition of the registry", map[string]any{"primary": primaryName, "field": "primaryName"}, ErrProviderDefinitionNotFound))
    }

    /* an empty or misspelt replica name would fail every resolution it is picked for; it is a wiring error and is refused where it is written */
    for index, replicaName := range config.ReplicaNames {
        if "" == replicaName {
            exception.Panic(exception.NewError("read/write splitter replica name is empty", map[string]any{"index": index}, nil))
        }

        if false == registry.HasProviderDefinition(replicaName) {
            exception.Panic(exception.NewError("read/write splitter replica names no provider definition of the registry", map[string]any{"replica": replicaName, "index": index, "field": "SplitterConfig.ReplicaNames"}, ErrProviderDefinitionNotFound))
        }
    }

    replicaRetryInterval, replicaRetryIntervalErr := bound.Resolve(config.ReplicaRetryInterval, splitterReplicaRetryIntervalRule)
    if nil != replicaRetryIntervalErr {
        exception.Panic(exception.FromError(replicaRetryIntervalErr))
    }

    probeTimeout, probeTimeoutErr := bound.Resolve(config.ProbeTimeout, splitterProbeTimeoutRule)
    if nil != probeTimeoutErr {
        exception.Panic(exception.FromError(probeTimeoutErr))
    }

    splitter := &ReadWriteSplitter{
        registry:                registry,
        primaryName:             primaryName,
        replicaNames:            append([]string{}, config.ReplicaNames...),
        replicaRetryInterval:    replicaRetryInterval.Value,
        probeTimeout:            probeTimeout.Value,
        primaryFallbackDisabled: config.PrimaryFallbackDisabled,
        now:                     time.Now,
        unreachableReplicas:     map[string]unreachableReplica{},
        verifyingReplicas:       map[string]bool{},
        dialsInFlight:           map[string]*replicaDial{},
        healthProbeDisabled:     config.HealthProbeDisabled,
    }

    replicaNames := splitter.distinctReplicaNames()

    if false == config.QueryFailureWatchDisabled {
        for _, replicaName := range replicaNames {
            splitter.watchQueries(replicaName)
        }
    }

    if false == config.HealthProbeDisabled && 0 < len(replicaNames) {
        go splitter.probeLoop(replicaNames)
    }

    return splitter
}

type ReadWriteSplitter struct {
    registry     *ManagerRegistry
    primaryName  string
    replicaNames []string
    counter      atomic.Uint64

    replicaRetryInterval    time.Duration
    probeTimeout            time.Duration
    primaryFallbackDisabled bool
    healthProbeDisabled     bool
    now                     func() time.Time

    /* the replicas found unreachable, by an open or by a ping, read and written under unreachableMutex; an entry is the instant of the failure and the failure itself */
    unreachableMutex    sync.Mutex
    unreachableReplicas map[string]unreachableReplica
    /* the replicas a ping is judging, under unreachableMutex, so concurrent failed queries ask for one ping */
    verifyingReplicas map[string]bool
    /* the background open of each replica in flight, under unreachableMutex, so the readers of an unopened replica start one dial */
    dialsInFlight map[string]*replicaDial
}

/* unreachableReplica is a replica's last failure: refused marks a failure that is not unreachable, whose reads are refused with it instead of served by the primary */
type unreachableReplica struct {
    failedAt time.Time
    err      error
    probing  bool
    refused  bool
}

/* distinctReplicaNames answers each replica once, the primary excluded, since a name listed twice rotates twice but is one pool to watch and probe */
func (instance *ReadWriteSplitter) distinctReplicaNames() []string {
    seen := map[string]bool{}
    names := make([]string, 0, len(instance.replicaNames))

    for _, replicaName := range instance.replicaNames {
        if true == seen[replicaName] || replicaName == instance.primaryName {
            continue
        }

        seen[replicaName] = true
        names = append(names, replicaName)
    }

    return names
}

func (instance *ReadWriteSplitter) WriterName() string {
    return instance.primaryName
}

func (instance *ReadWriteSplitter) ReaderName() string {
    if 0 == len(instance.replicaNames) {
        return instance.primaryName
    }

    index := instance.counter.Add(1)
    return instance.replicaNames[(index-1)%uint64(len(instance.replicaNames))]
}

/* Writer answers the primary, opened under the caller's runtime as the registry's Database opens it. */
func (instance *ReadWriteSplitter) Writer(runtimeInstance containercontract.Runtime) (*bun.DB, error) {
    return instance.registry.Database(runtimeInstance, instance.WriterName())
}

/* Reader answers the round-robin replica when its pool is open, and the primary in its place while it is not: a replica not yet open is dialled in the background, one dial at a time, under a runtime that keeps the caller's values but not its deadline or cancellation, bounded by the provider's own open budget and the registry's close, so neither an unopened nor a blackholed replica holds or fails a read. A dial that fails unreachable, an open failure filed under ErrDatabaseUnreachable, remembers the replica for the retry interval, its reads going to the primary without dialling it, and so does a ping that failed after a query on the replica failed on its connection or during the health probe; the change is journaled once each way, a warning when reads move to the primary, an info when the replica takes them back. A dial that fails otherwise, a provider refusing its parameters or panicking, is remembered the same way but its reads are refused with that failure, so a dead replica configuration is never served silently from the primary. Once the interval lapsed, one reader judges the replica alone: an open pool is pinged in the background under ProbeTimeout, one not open is dialled in the background, and that reader is served by the primary, or refused with the failure of a refused replica. Under SplitterConfig.PrimaryFallbackDisabled an unreachable replica's read is refused with its failure as the cause and the primary is not opened, and a reader of a replica not yet open waits for its dial until the reader's own context ends, the dial going on. When the primary fails too, the answer carries its failure as the cause and names the replica failure beside it. A query already handed a replica's pool is not rerouted when the replica dies under it. */
func (instance *ReadWriteSplitter) Reader(runtimeInstance containercontract.Runtime) (*bun.DB, error) {
    if runtimeErr := refuseOpenRuntime(runtimeInstance, "bunorm.ReadWriteSplitter.Reader"); nil != runtimeErr {
        return nil, runtimeErr
    }

    readerName := instance.ReaderName()
    if readerName == instance.primaryName {
        return instance.registry.Database(runtimeInstance, readerName)
    }

    reservation, refused, rememberedErr := instance.rememberedUnreachable(readerName)
    if nil != rememberedErr {
        if true == refused {
            return nil, rememberedErr
        }

        return instance.primaryInPlaceOf(runtimeInstance, readerName, rememberedErr)
    }

    if openDatabase, isOpen := instance.registry.openedDatabase(readerName); true == isOpen {
        if false == reservation.reserved {
            return openDatabase, nil
        }

        /* an open pool proves nothing by answering again, so it is pinged, in the background and under the probe's own bound, and this reader keeps the primary */
        instance.clearProbe(readerName)
        instance.verifyReplica(readerName, openDatabase)

        return instance.primaryInPlaceOf(runtimeInstance, readerName, reservation.err)
    }

    dial := instance.dialReplica(runtimeInstance, readerName, reservation)

    if false == instance.primaryFallbackDisabled {
        /* the reader judging a refused replica is refused as the readers beside it are, never served by the primary */
        if true == reservation.refused {
            return nil, reservation.err
        }

        replicaErr := reservation.err
        if nil == replicaErr {
            replicaErr = errReplicaNotOpenYet(readerName)
        }

        return instance.primaryInPlaceOf(runtimeInstance, readerName, replicaErr)
    }

    callerContext := runtimeInstance.Context()

    select {
    case <-dial.done:
    case <-callerContext.Done():
        return nil, openWaitCancelledByCallerContext(readerName, callerContext)
    }

    if nil == dial.err {
        return dial.database, nil
    }

    if false == exception.ChainIs(dial.err, ErrDatabaseUnreachable) {
        return nil, dial.err
    }

    return instance.primaryInPlaceOf(runtimeInstance, readerName, dial.err)
}

/* replicaDial is one background open of a replica, settled when done is closed */
type replicaDial struct {
    done     chan struct{}
    database *bun.DB
    err      error
}

func errReplicaNotOpenYet(replicaName string) error {
    return exception.NewError("read replica is not open yet, its dial runs in the background", map[string]any{"replica": replicaName}, nil)
}

/* dialReplica answers the background open of a replica in flight, or starts one: its runtime keeps the caller's values over a context neither its deadline nor its cancellation ends, the registry's close still ending the open */
func (instance *ReadWriteSplitter) dialReplica(runtimeInstance containercontract.Runtime, replicaName string, reservation probeReservation) *replicaDial {
    instance.unreachableMutex.Lock()
    if inFlight, isInFlight := instance.dialsInFlight[replicaName]; true == isInFlight {
        instance.unreachableMutex.Unlock()

        return inFlight
    }

    dial := &replicaDial{done: make(chan struct{})}
    instance.dialsInFlight[replicaName] = dial
    instance.unreachableMutex.Unlock()

    dialRuntime, closeDialScope := backgroundDialRuntime(runtimeInstance)

    go instance.runReplicaDial(dialRuntime, closeDialScope, replicaName, reservation, dial)

    return dial
}

/* the dial outlives the reader's scope, keeping its values without its deadline or cancellation */
func backgroundDialRuntime(runtimeInstance containercontract.Runtime) (containercontract.Runtime, func()) {
    dialContext := context.WithoutCancel(runtimeInstance.Context())

    childRuntime, childErr := runtime.NewChildRun(runtimeInstance, dialContext)
    if nil != childErr {
        return runtime.WithContext(runtimeInstance, dialContext), func() {}
    }

    return childRuntime, func() {
        _ = childRuntime.Scope().CloseWithContext(context.Background())
    }
}

func (instance *ReadWriteSplitter) runReplicaDial(dialRuntime containercontract.Runtime, closeDialScope func(), replicaName string, reservation probeReservation, dial *replicaDial) {
    defer closeDialScope()
    defer func() {
        if recovered := recover(); nil != recovered {
            dial.err = exception.NewError("read replica dial panicked", map[string]any{"replica": replicaName, "panic": fmt.Sprintf("%v", recovered)}, exception.PanicCause(recovered))
            instance.settleDial(replicaName, func() func() {
                return instance.rememberRefusedLocked(replicaName, dial.err)
            })
        }

        close(dial.done)
    }()

    dial.database, dial.err = instance.registry.Database(dialRuntime, replicaName)

    /* the outcome is filed in the same hold of the lock that ends the dial, so a reader arriving between the two neither joins a settled dial nor keeps a reservation nothing will end */
    instance.settleDial(replicaName, func() func() {
        switch {
        case nil == dial.err:
            /* only a reader that reserved the lapsed replica proves it reachable again; a first open proves nothing about a mark filed meanwhile */
            if true == reservation.reserved {
                return instance.forgetUnreachableLocked(replicaName)
            }
        case nil != instance.registry.closeSignal.Err(), true == exception.ChainIs(dial.err, container.ErrScopeClosed):
            /* a closed scope says nothing of the replica, so it is not remembered as refused */
            instance.clearProbeLocked(replicaName)
        case true == exception.ChainIs(dial.err, ErrDatabaseUnreachable):
            return instance.rememberUnreachableLocked(replicaName, dial.err, true)
        default:
            return instance.rememberRefusedLocked(replicaName, dial.err)
        }

        return nil
    })
}

/* settleDial ends the replica's dial in flight and files its outcome under one hold of the lock, journaling after the lock is released */
func (instance *ReadWriteSplitter) settleDial(replicaName string, file func() func()) {
    instance.unreachableMutex.Lock()
    delete(instance.dialsInFlight, replicaName)
    journal := file()
    instance.unreachableMutex.Unlock()

    if nil != journal {
        journal()
    }
}

func (instance *ReadWriteSplitter) primaryInPlaceOf(runtimeInstance containercontract.Runtime, readerName string, replicaErr error) (*bun.DB, error) {
    if true == instance.primaryFallbackDisabled {
        return nil, keepLoggedMark(exception.NewError(
            "read/write splitter replica is unreachable and the primary fallback is disabled",
            map[string]any{
                "replica": readerName,
                "primary": instance.primaryName,
                "field":   "SplitterConfig.PrimaryFallbackDisabled",
            },
            replicaErr,
        ), replicaErr)
    }

    primary, primaryErr := instance.registry.Database(runtimeInstance, instance.primaryName)
    if nil != primaryErr {
        return nil, keepLoggedMark(exception.NewError(
            "read/write splitter could not open the replica nor the primary",
            map[string]any{
                "replica":      readerName,
                "primary":      instance.primaryName,
                "replicaError": replicaErr.Error(),
            },
            primaryErr,
        ), primaryErr)
    }

    return primary, nil
}

/* probeReservation is the lone judgement of a replica whose interval lapsed, carrying the failure it re-dated; the zero value reserves nothing */
type probeReservation struct {
    reserved bool
    refused  bool
    err      error
}

/* rememberedUnreachable answers the failure of a replica still inside its retry interval and whether it is a refusal, and nil for a replica to read or dial, once per lapsed interval with the reservation of the reader that judges it alone */
func (instance *ReadWriteSplitter) rememberedUnreachable(replicaName string) (probeReservation, bool, error) {
    instance.unreachableMutex.Lock()
    defer instance.unreachableMutex.Unlock()

    remembered, isRemembered := instance.unreachableReplicas[replicaName]
    if false == isRemembered {
        return probeReservation{}, false, nil
    }

    /* a probe still running holds the replica whatever the clock says, so a dial outlasting the interval is not joined by every reader of the next one */
    if true == remembered.probing {
        return probeReservation{}, remembered.refused, remembered.err
    }

    now := instance.now()
    if instance.replicaRetryInterval <= now.Sub(remembered.failedAt) {
        /* the reader that finds the interval lapsed judges alone: the failure is dated again, so the readers beside it keep the primary */
        reservation := probeReservation{reserved: true, refused: remembered.refused, err: remembered.err}
        remembered.failedAt = now
        remembered.probing = true
        instance.unreachableReplicas[replicaName] = remembered

        return reservation, false, nil
    }

    return probeReservation{}, remembered.refused, remembered.err
}

/* clearProbe ends a reservation whatever the replica's date says, for a reader that hands its judgement to a ping and for a dial the registry's close ended */
func (instance *ReadWriteSplitter) clearProbe(replicaName string) {
    instance.unreachableMutex.Lock()
    defer instance.unreachableMutex.Unlock()

    instance.clearProbeLocked(replicaName)
}

func (instance *ReadWriteSplitter) clearProbeLocked(replicaName string) {
    remembered, isRemembered := instance.unreachableReplicas[replicaName]
    if false == isRemembered {
        return
    }

    remembered.probing = false
    instance.unreachableReplicas[replicaName] = remembered
}

/* rememberUnreachable records the replica's failure and journals the move of its reads to the primary when it was not already remembered; the reader whose own dial failed ends its reservation, and a failure filed beside a dial in flight keeps that dial's, so a second reader does not dial too */
func (instance *ReadWriteSplitter) rememberUnreachable(replicaName string, replicaErr error, endsOwnProbe bool) {
    instance.unreachableMutex.Lock()
    journal := instance.rememberUnreachableLocked(replicaName, replicaErr, endsOwnProbe)
    instance.unreachableMutex.Unlock()

    if nil != journal {
        journal()
    }
}

/* rememberUnreachableLocked files the failure under the held lock and answers the journal record to write once it is released, nil when the replica was already remembered */
func (instance *ReadWriteSplitter) rememberUnreachableLocked(replicaName string, replicaErr error, endsOwnProbe bool) func() {
    remembered, wasRemembered := instance.unreachableReplicas[replicaName]
    instance.unreachableReplicas[replicaName] = unreachableReplica{failedAt: instance.now(), err: replicaErr, probing: remembered.probing && false == endsOwnProbe}

    if true == wasRemembered {
        return nil
    }

    return func() {
        instance.journalUnreachable(replicaName, replicaErr)
    }
}

func (instance *ReadWriteSplitter) journalUnreachable(replicaName string, replicaErr error) {
    message := "read replica unreachable, reads served by the primary"
    if true == instance.primaryFallbackDisabled {
        message = "read replica unreachable, its reads refused since the primary fallback is disabled"
    }

    instance.registry.logger.Warning(
        message,
        map[string]any{
            "replica":    replicaName,
            "primary":    instance.primaryName,
            "retryAfter": instance.replicaRetryInterval.String(),
            "error":      replicaErr.Error(),
        },
    )
}

func (instance *ReadWriteSplitter) rememberRefused(replicaName string, replicaErr error) {
    instance.unreachableMutex.Lock()
    journal := instance.rememberRefusedLocked(replicaName, replicaErr)
    instance.unreachableMutex.Unlock()

    if nil != journal {
        journal()
    }
}

/* rememberRefusedLocked records, under the held lock, a replica whose dial failed otherwise than unreachable, so its reads are refused with that failure until the interval lapses, and answers the journal record of the refusal when it was not already remembered */
func (instance *ReadWriteSplitter) rememberRefusedLocked(replicaName string, replicaErr error) func() {
    _, wasRemembered := instance.unreachableReplicas[replicaName]
    instance.unreachableReplicas[replicaName] = unreachableReplica{failedAt: instance.now(), err: replicaErr, refused: true}

    if true == wasRemembered {
        return nil
    }

    return func() {
        instance.journalRefused(replicaName, replicaErr)
    }
}

func (instance *ReadWriteSplitter) journalRefused(replicaName string, replicaErr error) {
    instance.registry.logger.Error(
        "read replica open refused, its reads refused",
        map[string]any{
            "replica":    replicaName,
            "primary":    instance.primaryName,
            "retryAfter": instance.replicaRetryInterval.String(),
            "error":      replicaErr.Error(),
        },
    )
}

/* forgetUnreachable drops a replica that answered again and journals that it takes its reads back */
func (instance *ReadWriteSplitter) forgetUnreachable(replicaName string) {
    instance.unreachableMutex.Lock()
    journal := instance.forgetUnreachableLocked(replicaName)
    instance.unreachableMutex.Unlock()

    if nil != journal {
        journal()
    }
}

func (instance *ReadWriteSplitter) forgetUnreachableLocked(replicaName string) func() {
    _, wasRemembered := instance.unreachableReplicas[replicaName]
    delete(instance.unreachableReplicas, replicaName)

    if false == wasRemembered {
        return nil
    }

    return func() {
        instance.journalReachableAgain(replicaName)
    }
}

func (instance *ReadWriteSplitter) journalReachableAgain(replicaName string) {
    instance.registry.logger.Info(
        "read replica reachable again, reads served by it",
        map[string]any{"replica": replicaName, "primary": instance.primaryName},
    )
}

/* watchQueries files the hook that watches every query of the replica's next opens; a replica already open is not watched, since bun adds a hook to a pool in use without a lock, and the health probe alone covers it */
func (instance *ReadWriteSplitter) watchQueries(replicaName string) {
    openDatabase, _ := instance.registry.addOpenHook(replicaName, func(database *bun.DB) {
        database.AddQueryHook(&replicaQueryWatch{splitter: instance, replicaName: replicaName, database: database})
    })

    /* an open in flight publishes under the registry's lock, after the hook was filed under it, so its pool is watched */
    if nil == openDatabase {
        return
    }

    message := "read replica opened before the splitter was built, its queries are not watched"
    if true == instance.healthProbeDisabled {
        message = "read replica opened before the splitter was built, its queries are not watched and the health probe is disabled, so nothing judges it after its open"
    }

    instance.registry.logger.Warning(
        message,
        map[string]any{"replica": replicaName, "primary": instance.primaryName},
    )
}

/* replicaQueryWatch asks for a ping of its replica when a query fails on the connection, so a replica that died between two probes leaves the reads after one ping */
type replicaQueryWatch struct {
    splitter    *ReadWriteSplitter
    replicaName string
    database    *bun.DB
}

func (instance *replicaQueryWatch) BeforeQuery(ctx context.Context, _ *bun.QueryEvent) context.Context {
    return ctx
}

func (instance *replicaQueryWatch) AfterQuery(_ context.Context, event *bun.QueryEvent) {
    if nil == event {
        return
    }

    if false == isConnectionFailure(event.Err, instance.splitter.registry.providerOf(instance.replicaName)) {
        return
    }

    instance.splitter.verifyReplica(instance.replicaName, instance.database)
}

/* isConnectionFailure reads a failed query as a sign the connection or the server may be gone: a bad connection, an end of stream, a network error, a deadline, which a blackholed replica answers as often as anything, or what the provider classifies; a cancel is the caller leaving and says nothing. The sign only asks for a ping, so a healthy replica that answered a slow query is not marked. */
func isConnectionFailure(failure error, provider Provider) bool {
    if nil == failure {
        return false
    }

    if true == errors.Is(failure, context.Canceled) && false == errors.Is(failure, context.DeadlineExceeded) {
        return false
    }

    if true == errors.Is(failure, driver.ErrBadConn) || true == errors.Is(failure, io.EOF) || true == errors.Is(failure, io.ErrUnexpectedEOF) || true == errors.Is(failure, context.DeadlineExceeded) {
        return true
    }

    var networkErr net.Error
    if true == errors.As(failure, &networkErr) {
        return true
    }

    if classifier, isClassifier := provider.(ConnectionFailureClassifier); true == isClassifier {
        return classifier.IsConnectionFailure(failure)
    }

    return false
}

/* verifyReplica pings an open replica in the background unless a ping of it is already running, and files the answer */
func (instance *ReadWriteSplitter) verifyReplica(replicaName string, database *bun.DB) {
    if false == instance.reserveVerification(replicaName) {
        return
    }

    go func() {
        defer instance.endVerification(replicaName)

        instance.pingReplica(replicaName, database)
    }()
}

func (instance *ReadWriteSplitter) reserveVerification(replicaName string) bool {
    instance.unreachableMutex.Lock()
    defer instance.unreachableMutex.Unlock()

    if true == instance.verifyingReplicas[replicaName] {
        return false
    }

    instance.verifyingReplicas[replicaName] = true

    return true
}

func (instance *ReadWriteSplitter) endVerification(replicaName string) {
    instance.unreachableMutex.Lock()
    defer instance.unreachableMutex.Unlock()

    delete(instance.verifyingReplicas, replicaName)
}

/* pingReplica judges an open replica by a ping under the probe's own bound and the registry's close: a failure remembers it unreachable, an answer forgets it, and a ping the registry's close ended files nothing */
func (instance *ReadWriteSplitter) pingReplica(replicaName string, database *bun.DB) {
    pingContext, cancelPing := context.WithTimeout(instance.registry.closeSignal, instance.probeTimeout)
    defer cancelPing()

    pingErr := database.PingContext(pingContext)
    if nil != instance.registry.closeSignal.Err() {
        return
    }

    /* a ping that waited out its bound on a pool whose every connection is in use met the pool's cap, not the replica: inconclusive, so a healthy replica under load is not marked */
    if nil != pingErr && true == errors.Is(pingErr, context.DeadlineExceeded) {
        if stats := database.Stats(); 0 < stats.MaxOpenConnections && stats.MaxOpenConnections <= stats.InUse {
            return
        }
    }

    if nil == pingErr {
        instance.forgetUnreachable(replicaName)

        return
    }

    instance.rememberUnreachable(replicaName, DatabaseUnreachable(exception.NewError(
        "read replica did not answer its ping",
        map[string]any{"replica": replicaName, "probeTimeout": instance.probeTimeout.String(), "field": "SplitterConfig.ProbeTimeout"},
        pingErr,
    )), false)
}

/* probeLoop pings every open replica each retry interval until the registry is closed, a replica not open being left to its next open */
func (instance *ReadWriteSplitter) probeLoop(replicaNames []string) {
    ticker := time.NewTicker(instance.replicaRetryInterval)
    defer ticker.Stop()

    for {
        select {
        case <-instance.registry.closeSignal.Done():
            return
        case <-ticker.C:
            for _, replicaName := range replicaNames {
                openDatabase, isOpen := instance.registry.openedDatabase(replicaName)
                if false == isOpen || false == instance.reserveVerification(replicaName) {
                    continue
                }

                instance.pingReplica(replicaName, openDatabase)
                instance.endVerification(replicaName)
            }
        }
    }
}
