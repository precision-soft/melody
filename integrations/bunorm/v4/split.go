package bunorm

import (
    "context"
    "database/sql/driver"
    "errors"
    "io"
    "net"
    "sync"
    "sync/atomic"
    "time"

    "github.com/uptrace/bun"

    "github.com/precision-soft/melody/v4/bound"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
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

/* NewReadWriteSplitter routes writes to the primary and reads round-robin over the replicas; a nil registry, an empty primary name, an empty replica name and a ReplicaRetryInterval or a ProbeTimeout outside its rule panic, the last two naming the field. It watches each replica's queries from its next open on, a replica already open being covered by the health probe alone and named by a warning, and starts the health probe, which runs until the registry is closed: one splitter per registry and primary is the shape, since each one probes on its own. */
func NewReadWriteSplitter(registry *ManagerRegistry, primaryName string, config SplitterConfig) *ReadWriteSplitter {
    if nil == registry {
        exception.Panic(exception.NewError("read/write splitter registry is nil", nil, nil))
    }

    if "" == primaryName {
        exception.Panic(exception.NewError("read/write splitter primary name is empty", nil, nil))
    }

    /* an empty replica name would fail every resolution it is picked for, and the fallback below would route that share of the reads to the primary forever with no signal; it is a wiring error and is refused where it is written */
    for index, replicaName := range config.ReplicaNames {
        if "" == replicaName {
            exception.Panic(exception.NewError("read/write splitter replica name is empty", map[string]any{"index": index}, nil))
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
}

type unreachableReplica struct {
    failedAt time.Time
    err      error
    probing  bool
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

/* Reader answers the round-robin replica, and falls back to the primary only when the replica is unreachable: an open failure filed under ErrDatabaseUnreachable, or a ping that failed after a query on the replica failed on its connection or during the health probe. Every other failure, a wiring error or a teardown in progress, is refused, so a dead replica configuration is never served silently from the primary. An unreachable replica is remembered for the retry interval, so its reads go to the primary without reaching it, and the change is journaled once each way: a warning when reads move to the primary, an info when the replica takes them back. Once the interval lapsed, one reader judges it alone: a replica whose pool is open is pinged in the background under ProbeTimeout while that reader is served by the primary, and one never opened is dialled under the reader's runtime. Under SplitterConfig.PrimaryFallbackDisabled the unreachable replica's read is refused with its failure as the cause and the primary is not opened. When the primary fails too, the answer carries its failure as the cause and names the replica failure beside it. A replica open that the caller's own context ended is answered as that refusal: the caller left, so the replica is not remembered unreachable and the primary is not opened in its place. A query already handed a replica's pool is not rerouted when the replica dies under it. */
func (instance *ReadWriteSplitter) Reader(runtimeInstance containercontract.Runtime) (*bun.DB, error) {
    readerName := instance.ReaderName()

    var probe probeReservation
    if readerName != instance.primaryName {
        reservation, rememberedErr := instance.rememberedUnreachable(readerName)
        if nil != rememberedErr {
            return instance.primaryInPlaceOf(runtimeInstance, readerName, rememberedErr)
        }

        if true == reservation.reserved {
            /* an open pool proves nothing by answering again, so it is pinged, in the background and under the probe's own bound, and this reader keeps the primary */
            if openDatabase, isOpen := instance.registry.openedDatabase(readerName); true == isOpen {
                instance.clearProbe(readerName)
                instance.verifyReplica(readerName, openDatabase)

                return instance.primaryInPlaceOf(runtimeInstance, readerName, reservation.err)
            }
        }

        probe = reservation
    }

    if true == probe.reserved {
        /* a provider that panics during the reserved dial must not leave the replica reserved for good */
        defer func() {
            if recovered := recover(); nil != recovered {
                instance.clearProbe(readerName)
                panic(recovered)
            }
        }()
    }

    database, databaseErr := instance.registry.Database(runtimeInstance, readerName)
    if nil == databaseErr {
        /* only the reader that dialled the replica alone proved it reachable; a memoized pool answering proves nothing */
        if true == probe.reserved {
            instance.forgetUnreachable(readerName)
        }

        return database, nil
    }

    if true == endedByCallerContext(runtimeInstance, databaseErr) {
        /* a probe its own caller cut proved nothing about the replica, so the next reader probes it */
        instance.releaseProbe(readerName, probe)

        return nil, databaseErr
    }

    if false == exception.ChainIs(databaseErr, ErrDatabaseUnreachable) {
        instance.endProbe(readerName, probe)

        return nil, databaseErr
    }

    if readerName == instance.primaryName {
        return nil, databaseErr
    }

    instance.rememberUnreachable(readerName, databaseErr, true)

    return instance.primaryInPlaceOf(runtimeInstance, readerName, databaseErr)
}

/* endedByCallerContext answers whether a failure is the caller's own departure: its context is done and the failure carries that context's error or cause */
func endedByCallerContext(runtimeInstance containercontract.Runtime, failure error) bool {
    if true == exception.IsNil(runtimeInstance) || true == exception.IsNil(runtimeInstance.Context()) {
        return false
    }

    callerContext := runtimeInstance.Context()
    if nil == callerContext.Err() {
        return false
    }

    return true == exception.ChainIs(failure, callerContext.Err()) || true == exception.ChainIs(failure, context.Cause(callerContext))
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

/* probeReservation is the lapsed failure instant a lone probe re-dated and the instant it dated it to; the zero value reserves nothing */
type probeReservation struct {
    reserved   bool
    failedAt   time.Time
    reservedAt time.Time
    err        error
}

/* rememberedUnreachable answers the failure of a replica still inside its retry interval, and nil for a replica to dial, once per lapsed interval, with the reservation of the reader that dials it alone */
func (instance *ReadWriteSplitter) rememberedUnreachable(replicaName string) (probeReservation, error) {
    instance.unreachableMutex.Lock()
    defer instance.unreachableMutex.Unlock()

    remembered, isRemembered := instance.unreachableReplicas[replicaName]
    if false == isRemembered {
        return probeReservation{}, nil
    }

    /* a probe still dialling holds the replica whatever the clock says, so a dial outlasting the interval is not joined by every reader of the next one */
    if true == remembered.probing {
        return probeReservation{}, remembered.err
    }

    now := instance.now()
    if instance.replicaRetryInterval <= now.Sub(remembered.failedAt) {
        /* the reader that finds the interval lapsed dials alone: the failure is dated again, so the readers beside it keep the primary instead of waiting on its open */
        reservation := probeReservation{reserved: true, failedAt: remembered.failedAt, reservedAt: now, err: remembered.err}
        remembered.failedAt = now
        remembered.probing = true
        instance.unreachableReplicas[replicaName] = remembered

        return reservation, nil
    }

    return probeReservation{}, remembered.err
}

/* releaseProbe puts back the lapsed failure instant a probe re-dated, unless another reader recorded or forgot the replica since */
func (instance *ReadWriteSplitter) releaseProbe(replicaName string, reservation probeReservation) {
    if false == reservation.reserved {
        return
    }

    instance.unreachableMutex.Lock()
    defer instance.unreachableMutex.Unlock()

    remembered, isRemembered := instance.unreachableReplicas[replicaName]
    if false == isRemembered || false == remembered.failedAt.Equal(reservation.reservedAt) {
        return
    }

    remembered.failedAt = reservation.failedAt
    remembered.probing = false
    instance.unreachableReplicas[replicaName] = remembered
}

/* clearProbe ends a reservation whatever the replica's date says, for a reader that hands its judgement to a ping or a dial that panicked: a failure filed beside it re-dated the entry, which endProbe would read as another reader's */
func (instance *ReadWriteSplitter) clearProbe(replicaName string) {
    instance.unreachableMutex.Lock()
    defer instance.unreachableMutex.Unlock()

    remembered, isRemembered := instance.unreachableReplicas[replicaName]
    if false == isRemembered {
        return
    }

    remembered.probing = false
    instance.unreachableReplicas[replicaName] = remembered
}

/* endProbe lets the next lapsed interval probe again after a probe that failed otherwise than unreachable, keeping the date it was dialled at */
func (instance *ReadWriteSplitter) endProbe(replicaName string, reservation probeReservation) {
    if false == reservation.reserved {
        return
    }

    instance.unreachableMutex.Lock()
    defer instance.unreachableMutex.Unlock()

    remembered, isRemembered := instance.unreachableReplicas[replicaName]
    if false == isRemembered || false == remembered.failedAt.Equal(reservation.reservedAt) {
        return
    }

    remembered.probing = false
    instance.unreachableReplicas[replicaName] = remembered
}

/* rememberUnreachable records the replica's failure and journals the move of its reads to the primary when it was not already remembered; the reader whose own dial failed ends its reservation, and a failure filed beside a dial in flight keeps that dial's, so a second reader does not dial too */
func (instance *ReadWriteSplitter) rememberUnreachable(replicaName string, replicaErr error, endsOwnProbe bool) {
    instance.unreachableMutex.Lock()
    remembered, wasRemembered := instance.unreachableReplicas[replicaName]
    instance.unreachableReplicas[replicaName] = unreachableReplica{failedAt: instance.now(), err: replicaErr, probing: remembered.probing && false == endsOwnProbe}
    instance.unreachableMutex.Unlock()

    if true == wasRemembered {
        return
    }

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

/* forgetUnreachable drops a replica that answered again and journals that it takes its reads back */
func (instance *ReadWriteSplitter) forgetUnreachable(replicaName string) {
    instance.unreachableMutex.Lock()
    _, wasRemembered := instance.unreachableReplicas[replicaName]
    delete(instance.unreachableReplicas, replicaName)
    instance.unreachableMutex.Unlock()

    if false == wasRemembered {
        return
    }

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
