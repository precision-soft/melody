package bunorm

import (
    "context"
    "database/sql"
    "database/sql/driver"
    "errors"
    "io"
    "net"
    goruntime "runtime"
    "strings"
    "sync"
    "sync/atomic"
    "testing"
    "time"

    "github.com/uptrace/bun"

    "github.com/precision-soft/melody/v4/bound"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    loggingcontract "github.com/precision-soft/melody/v4/logging/contract"
)

/* healthDriverState is the replica a health connector stands for: what its pings and its queries answer, and how many pings reached it */
type healthDriverState struct {
    mutex     sync.Mutex
    pingErr   error
    pingBlock bool
    queryErr  error
    pings     atomic.Int64
    closes    atomic.Int64
}

func (instance *healthDriverState) setPing(pingErr error, pingBlock bool) {
    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    instance.pingErr = pingErr
    instance.pingBlock = pingBlock
}

func (instance *healthDriverState) setQuery(queryErr error) {
    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    instance.queryErr = queryErr
}

func (instance *healthDriverState) ping(ctx context.Context) error {
    instance.pings.Add(1)

    instance.mutex.Lock()
    pingErr, pingBlock := instance.pingErr, instance.pingBlock
    instance.mutex.Unlock()

    if true == pingBlock {
        <-ctx.Done()

        return ctx.Err()
    }

    return pingErr
}

func (instance *healthDriverState) query() error {
    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    return instance.queryErr
}

type healthConnector struct {
    state *healthDriverState
}

func (instance *healthConnector) Connect(context.Context) (driver.Conn, error) {
    return &healthConn{state: instance.state}, nil
}

func (instance *healthConnector) Driver() driver.Driver {
    return healthDriver{}
}

func (instance *healthConnector) Close() error {
    instance.state.closes.Add(1)

    return nil
}

type healthDriver struct{}

func (instance healthDriver) Open(string) (driver.Conn, error) {
    return nil, errors.New("open through the connector")
}

type healthConn struct {
    state *healthDriverState
}

func (instance *healthConn) Prepare(string) (driver.Stmt, error) {
    return nil, errors.New("prepare is not supported")
}

func (instance *healthConn) Close() error {
    return nil
}

func (instance *healthConn) Begin() (driver.Tx, error) {
    return nil, errors.New("begin is not supported")
}

func (instance *healthConn) Ping(ctx context.Context) error {
    return instance.state.ping(ctx)
}

func (instance *healthConn) ExecContext(context.Context, string, []driver.NamedValue) (driver.Result, error) {
    if queryErr := instance.state.query(); nil != queryErr {
        return nil, queryErr
    }

    return driver.RowsAffected(0), nil
}

/* healthProvider opens one pool over its state, or fails the open while openErr is set */
type healthProvider struct {
    state      *healthDriverState
    mutex      sync.Mutex
    openErr    error
    openGate   chan struct{}
    classified error
}

func (instance *healthProvider) Open(runtimeInstance containercontract.Runtime, parameters ConnectionParameters, logger loggingcontract.Logger) (*bun.DB, error) {
    instance.mutex.Lock()
    openErr, openGate := instance.openErr, instance.openGate
    instance.mutex.Unlock()

    if nil != openGate {
        <-openGate
    }

    if nil != openErr {
        return nil, DatabaseUnreachable(openErr)
    }

    return bun.NewDB(sql.OpenDB(&healthConnector{state: instance.state}), newCloseRaceDialect()), nil
}

func (instance *healthProvider) OpenForMigration(runtimeInstance containercontract.Runtime, parameters ConnectionParameters, logger loggingcontract.Logger) (*bun.DB, error) {
    return instance.Open(runtimeInstance, parameters, logger)
}

/* classifyingHealthProvider classifies the one failure it holds as a connection failure, as a driver's own provider would */
type classifyingHealthProvider struct {
    healthProvider
}

func (instance *classifyingHealthProvider) IsConnectionFailure(err error) bool {
    return errors.Is(err, instance.classified)
}

func newHealthRegistry(t *testing.T, replica Provider, logger loggingcontract.Logger) *ManagerRegistry {
    t.Helper()

    registry, registryErr := NewManagerRegistry(
        []ProviderDefinition{
            {Name: "primary", Provider: &fakeProvider{}, Parameters: testConnectionParameters, IsDefault: true},
            {Name: "replica", Provider: replica, Parameters: testConnectionParameters},
        },
        ManagerRegistryConfig{Logger: logger},
    )
    if nil != registryErr {
        t.Fatalf("registry: %v", registryErr)
    }

    t.Cleanup(func() {
        _ = registry.CloseWithContext(context.Background())
    })

    return registry
}

func eventually(t *testing.T, what string, condition func() bool) {
    t.Helper()

    deadline := time.Now().Add(5 * time.Second)
    for false == condition() {
        if time.Now().After(deadline) {
            t.Fatalf("timed out waiting for %s", what)
        }

        time.Sleep(time.Millisecond)
    }
}

func (instance *ReadWriteSplitter) isRememberedUnreachable(replicaName string) bool {
    instance.unreachableMutex.Lock()
    defer instance.unreachableMutex.Unlock()

    _, remembered := instance.unreachableReplicas[replicaName]

    return remembered
}

func (instance *ReadWriteSplitter) isVerifying(replicaName string) bool {
    instance.unreachableMutex.Lock()
    defer instance.unreachableMutex.Unlock()

    return instance.verifyingReplicas[replicaName]
}

func queryReplica(t *testing.T, splitter *ReadWriteSplitter) error {
    t.Helper()

    database, readerErr := splitter.Reader(testRuntime())
    if nil != readerErr {
        t.Fatalf("reader: %v", readerErr)
    }

    _, execErr := database.NewRaw("SELECT 1").Exec(context.Background())

    return execErr
}

func countRecords(logger *capturingDiagnosticLogger, level loggingcontract.Level, message string) int {
    count := 0
    for _, record := range logger.captured() {
        if level == record.level && message == record.message {
            count++
        }
    }

    return count
}

const (
    warningServedByPrimary = "read replica unreachable, reads served by the primary"
    infoReachableAgain     = "read replica reachable again, reads served by it"
)

func TestReadWriteSplitter_AConnectionFailureMarksTheReplicaOnlyWhenItsPingFailsToo(t *testing.T) {
    state := &healthDriverState{}
    logger := &capturingDiagnosticLogger{}
    registry := newHealthRegistry(t, &healthProvider{state: state}, logger)
    splitter := NewReadWriteSplitter(registry, "primary", SplitterConfig{ReplicaNames: []string{"replica"}, ReplicaRetryInterval: bound.Of(time.Hour), HealthProbeDisabled: true})

    state.setQuery(driver.ErrBadConn)
    _ = queryReplica(t, splitter)
    eventually(t, "the ping a healthy replica answers", func() bool { return 1 <= state.pings.Load() && false == splitter.isVerifying("replica") })

    if true == splitter.isRememberedUnreachable("replica") {
        t.Fatalf("expected a replica whose ping answered kept serving reads")
    }

    state.setPing(errors.New("connection refused"), false)
    _ = queryReplica(t, splitter)
    eventually(t, "the replica marked", func() bool { return splitter.isRememberedUnreachable("replica") })

    database, readerErr := splitter.Reader(testRuntime())
    if nil != readerErr || database == mustOpened(t, registry, "replica") {
        t.Fatalf("expected the primary served once the replica is marked, got %v", readerErr)
    }

    eventually(t, "one warning for the move to the primary", func() bool {
        return 1 == countRecords(logger, loggingcontract.LevelWarning, warningServedByPrimary)
    })
}

func mustOpened(t *testing.T, registry *ManagerRegistry, name string) *bun.DB {
    t.Helper()

    database, isOpen := registry.openedDatabase(name)
    if false == isOpen {
        t.Fatalf("expected %s open", name)
    }

    return database
}

func TestIsConnectionFailure_ReadsTheShapesADeadReplicaAnswersAndNotACancel(t *testing.T) {
    classified := errors.New("server is shutting down")
    provider := &classifyingHealthProvider{healthProvider: healthProvider{classified: classified}}

    for name, testCase := range map[string]struct {
        failure  error
        expected bool
    }{
        "bad connection":       {failure: driver.ErrBadConn, expected: true},
        "end of stream":        {failure: io.EOF, expected: true},
        "unexpected end":       {failure: io.ErrUnexpectedEOF, expected: true},
        "deadline":             {failure: context.DeadlineExceeded, expected: true},
        "network":              {failure: &net.OpError{Op: "read", Err: errors.New("connection reset")}, expected: true},
        "provider classified":  {failure: classified, expected: true},
        "cancel":               {failure: context.Canceled, expected: false},
        "no rows":              {failure: sql.ErrNoRows, expected: false},
        "statement refused":    {failure: errors.New("syntax error"), expected: false},
    } {
        if testCase.expected != isConnectionFailure(testCase.failure, provider) {
            t.Fatalf("%s: expected %v", name, testCase.expected)
        }
    }

    if true == isConnectionFailure(classified, &healthProvider{}) {
        t.Fatalf("expected a provider that classifies nothing to add nothing")
    }
}

func TestReadWriteSplitter_ACancelledQueryAsksForNoPing(t *testing.T) {
    state := &healthDriverState{}
    registry := newHealthRegistry(t, &healthProvider{state: state}, &fakeLogger{})
    splitter := NewReadWriteSplitter(registry, "primary", SplitterConfig{ReplicaNames: []string{"replica"}, ReplicaRetryInterval: bound.Of(time.Hour), HealthProbeDisabled: true})

    state.setQuery(context.Canceled)
    _ = queryReplica(t, splitter)
    time.Sleep(20 * time.Millisecond)

    if 0 != state.pings.Load() {
        t.Fatalf("expected a cancelled query to ask for no ping, got %d", state.pings.Load())
    }
}

func TestReadWriteSplitter_ABlackholedReplicaIsMarkedWithinTheProbeTimeout(t *testing.T) {
    state := &healthDriverState{}
    registry := newHealthRegistry(t, &healthProvider{state: state}, &fakeLogger{})
    splitter := NewReadWriteSplitter(registry, "primary", SplitterConfig{ReplicaNames: []string{"replica"}, ReplicaRetryInterval: bound.Of(time.Hour), ProbeTimeout: bound.Of(20 * time.Millisecond), HealthProbeDisabled: true})

    state.setPing(nil, true)
    state.setQuery(context.DeadlineExceeded)

    started := time.Now()
    _ = queryReplica(t, splitter)
    eventually(t, "the blackholed replica marked", func() bool { return splitter.isRememberedUnreachable("replica") })

    if elapsed := time.Since(started); 2*time.Second < elapsed {
        t.Fatalf("expected the ping bounded by ProbeTimeout, took %s", elapsed)
    }
}

func TestReadWriteSplitter_TheHealthProbeMarksAndForgetsAnOpenReplicaWithoutAQuery(t *testing.T) {
    state := &healthDriverState{}
    logger := &capturingDiagnosticLogger{}
    registry := newHealthRegistry(t, &healthProvider{state: state}, logger)
    splitter := NewReadWriteSplitter(registry, "primary", SplitterConfig{ReplicaNames: []string{"replica"}, ReplicaRetryInterval: bound.Of(5 * time.Millisecond), QueryFailureWatchDisabled: true})

    if _, readerErr := splitter.Reader(testRuntime()); nil != readerErr {
        t.Fatalf("reader: %v", readerErr)
    }

    state.setPing(errors.New("connection refused"), false)
    eventually(t, "the probe marking the replica", func() bool {
        return 1 == countRecords(logger, loggingcontract.LevelWarning, warningServedByPrimary)
    })

    state.setPing(nil, false)
    eventually(t, "the probe forgetting the replica", func() bool {
        return 1 == countRecords(logger, loggingcontract.LevelInfo, infoReachableAgain)
    })

    if true == splitter.isRememberedUnreachable("replica") || 1 != countRecords(logger, loggingcontract.LevelWarning, warningServedByPrimary) {
        t.Fatalf("expected the replica forgotten after one warning and one info")
    }

    _ = registry.CloseWithContext(context.Background())
    afterClose := state.pings.Load()
    time.Sleep(30 * time.Millisecond)

    if afterClose+1 < state.pings.Load() {
        t.Fatalf("expected the probe stopped by the registry's close, pings went from %d to %d", afterClose, state.pings.Load())
    }
}

func TestReadWriteSplitter_AConcurrentReaderDoesNotForgetAMarkOnAMemoizedPool(t *testing.T) {
    state := &healthDriverState{}
    registry := newHealthRegistry(t, &healthProvider{state: state}, &fakeLogger{})
    splitter := NewReadWriteSplitter(registry, "primary", SplitterConfig{ReplicaNames: []string{"replica"}, ReplicaRetryInterval: bound.Of(time.Hour), HealthProbeDisabled: true})

    _ = mustReplicaOpen(t, splitter, registry)

    state.setPing(errors.New("connection refused"), false)
    state.setQuery(driver.ErrBadConn)

    var waitGroup sync.WaitGroup
    for range 8 {
        waitGroup.Add(1)
        go func() {
            defer waitGroup.Done()

            for range 50 {
                if database, readerErr := splitter.Reader(testRuntime()); nil == readerErr {
                    _, _ = database.NewRaw("SELECT 1").Exec(context.Background())
                }
            }
        }()
    }
    waitGroup.Wait()

    eventually(t, "the replica marked", func() bool { return splitter.isRememberedUnreachable("replica") && false == splitter.isVerifying("replica") })

    for range 50 {
        _, _ = splitter.Reader(testRuntime())
    }

    if false == splitter.isRememberedUnreachable("replica") {
        t.Fatalf("expected the mark kept by readers that only met the memoized pool")
    }
}

func mustReplicaOpen(t *testing.T, splitter *ReadWriteSplitter, registry *ManagerRegistry) *bun.DB {
    t.Helper()

    if _, openErr := registry.Database(testRuntime(), "replica"); nil != openErr {
        t.Fatalf("open: %v", openErr)
    }

    return mustOpened(t, registry, "replica")
}

func TestReadWriteSplitter_ALapsedMarkOnAnOpenReplicaIsPingedWhileTheReaderKeepsThePrimary(t *testing.T) {
    state := &healthDriverState{}
    registry := newHealthRegistry(t, &healthProvider{state: state}, &fakeLogger{})
    splitter := NewReadWriteSplitter(registry, "primary", SplitterConfig{ReplicaNames: []string{"replica"}, ReplicaRetryInterval: bound.Of(time.Minute), HealthProbeDisabled: true})

    now := time.Date(2026, 12, 2, 23, 0, 0, 0, time.UTC)
    splitter.now = func() time.Time { return now }

    replicaDatabase := mustReplicaOpen(t, splitter, registry)
    splitter.rememberUnreachable("replica", DatabaseUnreachable(errors.New("down")), false)

    now = now.Add(time.Minute)
    database, readerErr := splitter.Reader(testRuntime())
    if nil != readerErr || database == replicaDatabase {
        t.Fatalf("expected the lapsed reader served by the primary, got %v", readerErr)
    }

    eventually(t, "the ping forgetting the replica", func() bool { return false == splitter.isRememberedUnreachable("replica") })

    if database, readerErr := splitter.Reader(testRuntime()); nil != readerErr || database != replicaDatabase {
        t.Fatalf("expected the replica serving again, got %v", readerErr)
    }
}

func TestReadWriteSplitter_ASplitterBuiltDuringAFailingOpenWatchesTheNextOpen(t *testing.T) {
    state := &healthDriverState{}
    logger := &capturingDiagnosticLogger{}
    provider := &healthProvider{state: state, openErr: errors.New("replica is down"), openGate: make(chan struct{})}
    registry := newHealthRegistry(t, provider, logger)

    firstOpen := make(chan error, 1)
    go func() {
        _, openErr := registry.Database(testRuntime(), "replica")
        firstOpen <- openErr
    }()

    eventually(t, "the first open in flight", func() bool {
        registry.lock.Lock()
        defer registry.lock.Unlock()

        _, opening := registry.pendingOpenByName["replica"]

        return opening
    })

    splitter := NewReadWriteSplitter(registry, "primary", SplitterConfig{ReplicaNames: []string{"replica"}, ReplicaRetryInterval: bound.Of(time.Hour), HealthProbeDisabled: true})
    close(provider.openGate)
    if openErr := <-firstOpen; nil == openErr {
        t.Fatalf("expected the first open to fail")
    }

    provider.mutex.Lock()
    provider.openErr = nil
    provider.openGate = nil
    provider.mutex.Unlock()

    _ = mustReplicaOpen(t, splitter, registry)

    state.setQuery(driver.ErrBadConn)
    _, _ = mustOpened(t, registry, "replica").NewRaw("SELECT 1").Exec(context.Background())
    eventually(t, "the ping the watch asked for", func() bool { return 1 <= state.pings.Load() })

    for _, record := range logger.captured() {
        if loggingcontract.LevelWarning == record.level && true == strings.Contains(record.message, "not watched") {
            t.Fatalf("expected no warning for an open in flight, whose pool the hook reaches: %q", record.message)
        }
    }
}

func TestReadWriteSplitter_AReplicaOpenBeforeTheSplitterIsNotWatchedAndIsNamed(t *testing.T) {
    state := &healthDriverState{}
    logger := &capturingDiagnosticLogger{}
    registry := newHealthRegistry(t, &healthProvider{state: state}, logger)

    if _, openErr := registry.Database(testRuntime(), "replica"); nil != openErr {
        t.Fatalf("open: %v", openErr)
    }

    splitter := NewReadWriteSplitter(registry, "primary", SplitterConfig{ReplicaNames: []string{"replica"}, ReplicaRetryInterval: bound.Of(time.Hour), HealthProbeDisabled: true})

    state.setQuery(driver.ErrBadConn)
    _ = queryReplica(t, splitter)
    time.Sleep(20 * time.Millisecond)

    if 0 != state.pings.Load() {
        t.Fatalf("expected no watch on a pool open before the splitter, got %d pings", state.pings.Load())
    }

    if 1 != countRecords(logger, loggingcontract.LevelWarning, "read replica opened before the splitter was built, its queries are not watched and the health probe is disabled, so nothing judges it after its open") {
        t.Fatalf("expected the warning naming the replica opened before")
    }
}

func TestReadWriteSplitter_TheTwoOffDoorsStopTheWatchAndTheProbe(t *testing.T) {
    state := &healthDriverState{}
    registry := newHealthRegistry(t, &healthProvider{state: state}, &fakeLogger{})
    splitter := NewReadWriteSplitter(registry, "primary", SplitterConfig{ReplicaNames: []string{"replica"}, ReplicaRetryInterval: bound.Of(time.Millisecond), HealthProbeDisabled: true, QueryFailureWatchDisabled: true})

    state.setQuery(driver.ErrBadConn)
    _ = queryReplica(t, splitter)
    time.Sleep(30 * time.Millisecond)

    if 0 != state.pings.Load() {
        t.Fatalf("expected neither the watch nor the probe to ping, got %d", state.pings.Load())
    }
}

func TestManagerRegistry_AnOpenHookThatPanicsLeavesNoPoolOpen(t *testing.T) {
    state := &healthDriverState{}
    registry := newHealthRegistry(t, &healthProvider{state: state}, &fakeLogger{})
    registry.addOpenHook("replica", func(*bun.DB) { panic("hook") })

    func() {
        defer func() { _ = recover() }()

        _, _ = registry.Database(testRuntime(), "replica")
    }()

    if 1 != state.closes.Load() {
        t.Fatalf("expected the pool the unwind kept from publishing closed, got %d closes", state.closes.Load())
    }

    if _, isOpen := registry.openedDatabase("replica"); true == isOpen {
        t.Fatalf("expected nothing published")
    }
}

func TestManagerRegistry_APoolSharedWithAMigrationConnectionSkipsTheOpenHooks(t *testing.T) {
    shared := bun.NewDB(sql.OpenDB(&healthConnector{state: &healthDriverState{}}), newCloseRaceDialect())
    logger := &capturingDiagnosticLogger{}
    registry := newHealthRegistry(t, &sharedPoolProvider{database: shared}, logger)

    if _, migrationErr := registry.MigrationDatabase(testRuntime(), "replica"); nil != migrationErr {
        t.Fatalf("migration: %v", migrationErr)
    }

    hooked := false
    registry.addOpenHook("replica", func(*bun.DB) { hooked = true })

    if _, openErr := registry.Database(testRuntime(), "replica"); nil != openErr {
        t.Fatalf("open: %v", openErr)
    }

    if true == hooked || 1 != countRecords(logger, loggingcontract.LevelWarning, "bunorm pool shared with a migration connection already in use, its open hooks are skipped") {
        t.Fatalf("expected the hooks skipped and named")
    }
}

func TestNewReadWriteSplitter_AnAbsentProbeTimeoutTakesOneSecondAndOneOutsideItsRuleIsRefusedNamingTheField(t *testing.T) {
    registry := newHealthRegistry(t, &healthProvider{state: &healthDriverState{}}, &fakeLogger{})

    if splitter := NewReadWriteSplitter(registry, "primary", SplitterConfig{HealthProbeDisabled: true}); time.Second != splitter.probeTimeout {
        t.Fatalf("expected 1s, got %s", splitter.probeTimeout)
    }

    for _, probeTimeout := range []bound.Duration{bound.Of(time.Nanosecond), bound.Of(-time.Second), bound.UnlimitedDuration()} {
        expectPanicNamingField(t, "SplitterConfig.ProbeTimeout", func() {
            NewReadWriteSplitter(registry, "primary", SplitterConfig{ProbeTimeout: probeTimeout, HealthProbeDisabled: true})
        })
    }
}

/* anythingClassifyingProvider classifies every failure as a connection failure, so only the splitter's own guards keep a query that did not fail and a caller's cancel from a ping */
type anythingClassifyingProvider struct {
    healthProvider
}

func (instance *anythingClassifyingProvider) IsConnectionFailure(error) bool {
    return true
}

func TestIsConnectionFailure_NoFailureAndACancelThroughTheNetworkAreNoSignEvenToAProviderClassifyingEverything(t *testing.T) {
    provider := &anythingClassifyingProvider{}

    if true == isConnectionFailure(nil, provider) {
        t.Fatalf("expected a query that did not fail read as no sign")
    }

    if true == isConnectionFailure(&net.OpError{Op: "dial", Err: context.Canceled}, provider) {
        t.Fatalf("expected a dial its caller cancelled read as no sign")
    }
}

func TestReadWriteSplitter_ConcurrentFailedQueriesAskForOnePing(t *testing.T) {
    state := &healthDriverState{}
    registry := newHealthRegistry(t, &healthProvider{state: state}, &fakeLogger{})
    splitter := NewReadWriteSplitter(registry, "primary", SplitterConfig{ReplicaNames: []string{"replica"}, ReplicaRetryInterval: bound.Of(time.Hour), ProbeTimeout: bound.Of(300 * time.Millisecond), HealthProbeDisabled: true})

    replicaDatabase := mustReplicaOpen(t, splitter, registry)
    state.setPing(nil, true)
    state.setQuery(driver.ErrBadConn)

    var waitGroup sync.WaitGroup
    for range 16 {
        waitGroup.Add(1)
        go func() {
            defer waitGroup.Done()

            _, _ = replicaDatabase.NewRaw("SELECT 1").Exec(context.Background())
        }()
    }
    waitGroup.Wait()

    eventually(t, "the one ping ended", func() bool { return 1 <= state.pings.Load() && false == splitter.isVerifying("replica") })

    if 1 != state.pings.Load() {
        t.Fatalf("expected one ping for the failures met while it ran, got %d", state.pings.Load())
    }
}

func TestReadWriteSplitter_AReaderThatReservedNoProbeDoesNotForgetAMarkFiledDuringItsOpen(t *testing.T) {
    state := &healthDriverState{}
    provider := &healthProvider{state: state, openGate: make(chan struct{})}
    registry := newHealthRegistry(t, provider, &fakeLogger{})
    splitter := NewReadWriteSplitter(registry, "primary", SplitterConfig{ReplicaNames: []string{"replica"}, ReplicaRetryInterval: bound.Of(time.Hour), HealthProbeDisabled: true})

    readerDone := make(chan error, 1)
    go func() {
        _, readerErr := splitter.Reader(testRuntime())
        readerDone <- readerErr
    }()

    eventually(t, "the reader's open in flight", func() bool {
        registry.lock.Lock()
        defer registry.lock.Unlock()

        _, opening := registry.pendingOpenByName["replica"]

        return opening
    })

    splitter.rememberUnreachable("replica", DatabaseUnreachable(errors.New("ping failed")), false)
    close(provider.openGate)

    if readerErr := <-readerDone; nil != readerErr {
        t.Fatalf("reader: %v", readerErr)
    }

    if false == splitter.isRememberedUnreachable("replica") {
        t.Fatalf("expected the mark kept by a reader that held no probe")
    }
}

func probeLoopsRunning() int {
    buffer := make([]byte, 1<<20)
    stacks := string(buffer[:goruntime.Stack(buffer, true)])

    return strings.Count(stacks, "(*ReadWriteSplitter).probeLoop")
}

func TestReadWriteSplitter_TheHealthProbeEndsWithTheRegistry(t *testing.T) {
    before := probeLoopsRunning()

    registry := newHealthRegistry(t, &healthProvider{state: &healthDriverState{}}, &fakeLogger{})
    _ = NewReadWriteSplitter(registry, "primary", SplitterConfig{ReplicaNames: []string{"replica"}, ReplicaRetryInterval: bound.Of(time.Millisecond)})

    eventually(t, "the probe started", func() bool { return before < probeLoopsRunning() })

    _ = registry.CloseWithContext(context.Background())
    eventually(t, "the probe ended", func() bool { return before == probeLoopsRunning() })
}

func TestManagerRegistry_AClosedRegistryAnswersNoOpenedDatabase(t *testing.T) {
    registry := newHealthRegistry(t, &healthProvider{state: &healthDriverState{}}, &fakeLogger{})
    if _, openErr := registry.Database(testRuntime(), "replica"); nil != openErr {
        t.Fatalf("open: %v", openErr)
    }

    _ = registry.CloseWithContext(context.Background())

    if _, isOpen := registry.openedDatabase("replica"); true == isOpen {
        t.Fatalf("expected a closed registry to answer no pool to probe")
    }
}

func TestReadWriteSplitter_APingThatWaitedOnASaturatedPoolMarksNothing(t *testing.T) {
    state := &healthDriverState{}
    registry := newHealthRegistry(t, &healthProvider{state: state}, &fakeLogger{})
    splitter := NewReadWriteSplitter(registry, "primary", SplitterConfig{ReplicaNames: []string{"replica"}, ReplicaRetryInterval: bound.Of(time.Hour), ProbeTimeout: bound.Of(20 * time.Millisecond), HealthProbeDisabled: true})

    replicaDatabase := mustReplicaOpen(t, splitter, registry)
    replicaDatabase.SetMaxOpenConns(1)

    held, heldErr := replicaDatabase.Conn(context.Background())
    if nil != heldErr {
        t.Fatalf("conn: %v", heldErr)
    }
    defer held.Close()

    splitter.pingReplica("replica", replicaDatabase)

    if true == splitter.isRememberedUnreachable("replica") {
        t.Fatalf("expected a ping that met the pool's cap read as inconclusive")
    }
}

func TestReadWriteSplitter_AReservationHandedToAPingIsClearedWhenAFailureReDatedTheReplica(t *testing.T) {
    state := &healthDriverState{}
    registry := newHealthRegistry(t, &healthProvider{state: state}, &fakeLogger{})
    splitter := NewReadWriteSplitter(registry, "primary", SplitterConfig{ReplicaNames: []string{"replica"}, ReplicaRetryInterval: bound.Of(time.Minute), HealthProbeDisabled: true})

    now := time.Date(2026, 12, 2, 23, 0, 0, 0, time.UTC)
    splitter.now = func() time.Time { return now }

    _ = mustReplicaOpen(t, splitter, registry)
    splitter.rememberUnreachable("replica", DatabaseUnreachable(errors.New("down")), false)

    now = now.Add(time.Minute)
    reservation, rememberedErr := splitter.rememberedUnreachable("replica")
    if nil != rememberedErr || false == reservation.reserved {
        t.Fatalf("expected the lapsed reader to reserve, got %v", rememberedErr)
    }

    /* a ping filing its failure between the reservation and the reader's hand-off re-dates the entry */
    splitter.rememberUnreachable("replica", DatabaseUnreachable(errors.New("ping failed")), false)
    splitter.clearProbe("replica")

    now = now.Add(time.Minute)
    if next, _ := splitter.rememberedUnreachable("replica"); false == next.reserved {
        t.Fatalf("expected the next lapsed reader to reserve again")
    }
}

type panickingHealthProvider struct {
    healthProvider
}

func (instance *panickingHealthProvider) Open(containercontract.Runtime, ConnectionParameters, loggingcontract.Logger) (*bun.DB, error) {
    panic("provider")
}

func TestReadWriteSplitter_AProviderPanickingDuringTheReservedDialLeavesNoReservation(t *testing.T) {
    registry := newHealthRegistry(t, &panickingHealthProvider{}, &fakeLogger{})
    splitter := NewReadWriteSplitter(registry, "primary", SplitterConfig{ReplicaNames: []string{"replica"}, ReplicaRetryInterval: bound.Of(time.Minute), HealthProbeDisabled: true, QueryFailureWatchDisabled: true})

    now := time.Date(2026, 12, 2, 23, 0, 0, 0, time.UTC)
    splitter.now = func() time.Time { return now }
    splitter.rememberUnreachable("replica", DatabaseUnreachable(errors.New("down")), false)
    now = now.Add(time.Minute)

    func() {
        defer func() { _ = recover() }()

        _, _ = splitter.Reader(testRuntime())
    }()

    splitter.unreachableMutex.Lock()
    probing := splitter.unreachableReplicas["replica"].probing
    splitter.unreachableMutex.Unlock()

    if true == probing {
        t.Fatalf("expected the reservation released by the panic")
    }
}
