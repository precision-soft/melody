package bunorm

import (
    "context"
    "database/sql"
    "database/sql/driver"
    "errors"
    "fmt"
    "io"
    "net"
    goruntime "runtime"
    "strings"
    "sync"
    "sync/atomic"
    "testing"
    "time"

    "github.com/precision-soft/melody/v4/bound"
    "github.com/precision-soft/melody/v4/container"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    melodyruntime "github.com/precision-soft/melody/v4/container/runtime"
    "github.com/precision-soft/melody/v4/exception"
    loggingcontract "github.com/precision-soft/melody/v4/logging/contract"
    "github.com/uptrace/bun"
)

type unreachableSplitProvider struct{}

func (instance *unreachableSplitProvider) ProbeConnection(ctx context.Context, database *bun.DB) error {
    return database.PingContext(ctx)
}

func (instance *unreachableSplitProvider) Open(runtimeInstance containercontract.Runtime, parameters ConnectionParameters, logger loggingcontract.Logger) (*bun.DB, error) {
    return nil, exception.NewError("database connection failed", nil, MarkDatabaseUnreachable(errors.New("replica is down")))
}

func (instance *unreachableSplitProvider) OpenForMigration(runtimeInstance containercontract.Runtime, parameters ConnectionParameters, logger loggingcontract.Logger) (*bun.DB, error) {
    return instance.Open(runtimeInstance, parameters, logger)
}

type refusingSplitProvider struct{}

func (instance *refusingSplitProvider) ProbeConnection(ctx context.Context, database *bun.DB) error {
    return database.PingContext(ctx)
}

func (instance *refusingSplitProvider) Open(runtimeInstance containercontract.Runtime, parameters ConnectionParameters, logger loggingcontract.Logger) (*bun.DB, error) {
    return nil, errors.New("pgsql database open refused: the user is empty")
}

func (instance *refusingSplitProvider) OpenForMigration(runtimeInstance containercontract.Runtime, parameters ConnectionParameters, logger loggingcontract.Logger) (*bun.DB, error) {
    return instance.Open(runtimeInstance, parameters, logger)
}

func waitForReplicaDials(splitter *ReadWriteSplitter) {
    for {
        splitter.unreachableMutex.Lock()
        dials := make([]*replicaDial, 0, len(splitter.dialsInFlight))
        for _, dial := range splitter.dialsInFlight {
            dials = append(dials, dial)
        }
        splitter.unreachableMutex.Unlock()

        if 0 == len(dials) {
            return
        }

        for _, dial := range dials {
            <-dial.done
        }
    }
}

/* readSettled reads once and waits for the replica dial that read started, so the next read answers the dial's outcome */
func readSettled(splitter *ReadWriteSplitter, runtimeInstance containercontract.Runtime) (*bun.DB, error) {
    database, readerErr := splitter.Reader(runtimeInstance)
    waitForReplicaDials(splitter)

    return database, readerErr
}

func TestReadWriteSplitter_WriterIsPrimaryReaderRoundRobins(t *testing.T) {
    splitter := &ReadWriteSplitter{
        primaryName:  "primary",
        replicaNames: []string{"replica-a", "replica-b"},
    }

    if "primary" != splitter.WriterName() {
        t.Fatalf("unexpected writer name: %s", splitter.WriterName())
    }

    expected := []string{"replica-a", "replica-b", "replica-a", "replica-b"}
    for index, want := range expected {
        got := splitter.ReaderName()
        if want != got {
            t.Fatalf("round-robin position %d: expected %s, got %s", index, want, got)
        }
    }
}

func TestReadWriteSplitter_ReaderFallsBackToPrimaryWithoutReplicas(t *testing.T) {
    splitter := &ReadWriteSplitter{
        primaryName: "primary",
    }

    if "primary" != splitter.ReaderName() {
        t.Fatalf("expected reader to fall back to primary, got %s", splitter.ReaderName())
    }
}

func TestNewReadWriteSplitter_RefusesAPrimaryOrReplicaNameTheRegistryHoldsNoDefinitionFor(t *testing.T) {
    registry, registryErr := NewManagerRegistry(
        []ProviderDefinition{
            ProviderDefinition{Name: "primary", Provider: &fakeProvider{}, Parameters: testConnectionParameters, IsDefault: true},
        },
        ManagerRegistryConfig{Logger: &fakeLogger{}},
    )
    if nil != registryErr {
        t.Fatalf("registry: %v", registryErr)
    }

    for field, build := range map[string]func(){
        "ReadWriteSplitterConfig.ReplicaNames": func() {
            NewReadWriteSplitter(registry, "primary", ReadWriteSplitterConfig{ReplicaNames: []string{"misspelled-replica"}})
        },
        "primaryName": func() { NewReadWriteSplitter(registry, "misspelled-primary", ReadWriteSplitterConfig{}) },
    } {
        t.Run(field, func(t *testing.T) {
            defer func() {
                recoveredErr, isError := recover().(error)
                if false == isError || false == errors.Is(recoveredErr, ErrProviderDefinitionNotFound) {
                    t.Fatalf("expected ErrProviderDefinitionNotFound at construction, got %v", recoveredErr)
                }

                expectErrorNamingField(t, recoveredErr, field)
            }()

            build()
        })
    }
}

func TestReadWriteSplitter_ReaderFallsBackToPrimaryWhenTheReplicaIsUnreachable(t *testing.T) {
    registry, registryErr := NewManagerRegistry(
        []ProviderDefinition{
            ProviderDefinition{Name: "primary", Provider: &fakeProvider{}, Parameters: testConnectionParameters, IsDefault: true},
            ProviderDefinition{Name: "replica", Provider: &unreachableSplitProvider{}, Parameters: testConnectionParameters},
        },
        ManagerRegistryConfig{Logger: &fakeLogger{}},
    )
    if nil != registryErr {
        t.Fatalf("registry: %v", registryErr)
    }

    splitter := NewReadWriteSplitter(registry, "primary", ReadWriteSplitterConfig{ReplicaNames: []string{"replica"}})

    database, readerErr := splitter.Reader(testRuntime())
    if nil != readerErr {
        t.Fatalf("expected the open failure to fall back to the primary, got: %v", readerErr)
    }

    primary, primaryErr := registry.Database(testRuntime(), "primary")
    if nil != primaryErr {
        t.Fatalf("primary: %v", primaryErr)
    }

    if primary != database {
        t.Fatalf("expected the reader to answer the primary database on a replica open failure")
    }
}

func TestReadWriteSplitter_ReaderNamesBothFailuresWhenThePrimaryFailsToo(t *testing.T) {
    registry, registryErr := NewManagerRegistry(
        []ProviderDefinition{
            ProviderDefinition{Name: "primary", Provider: &unreachableSplitProvider{}, Parameters: testConnectionParameters, IsDefault: true},
            ProviderDefinition{Name: "replica", Provider: &unreachableSplitProvider{}, Parameters: testConnectionParameters},
        },
        ManagerRegistryConfig{Logger: &fakeLogger{}},
    )
    if nil != registryErr {
        t.Fatalf("registry: %v", registryErr)
    }

    splitter := NewReadWriteSplitter(registry, "primary", ReadWriteSplitterConfig{ReplicaNames: []string{"replica"}})

    _, readerErr := splitter.Reader(testRuntime())
    if nil == readerErr {
        t.Fatalf("expected an error when the replica and the primary both fail to open")
    }

    if false == strings.Contains(readerErr.Error(), "could not open the replica nor the primary") {
        t.Fatalf("expected the answer to name both failures, got: %v", readerErr)
    }
}

type nonProbingSplitProvider struct{}

func (instance *nonProbingSplitProvider) Open(runtimeInstance containercontract.Runtime, parameters ConnectionParameters, logger loggingcontract.Logger) (*bun.DB, error) {
    return nil, errors.New("not opened")
}

func (instance *nonProbingSplitProvider) OpenForMigration(runtimeInstance containercontract.Runtime, parameters ConnectionParameters, logger loggingcontract.Logger) (*bun.DB, error) {
    return nil, errors.New("not opened")
}

func TestNewReadWriteSplitter_RefusesAReplicaWhoseProviderCannotProbe(t *testing.T) {
    registry, registryErr := NewManagerRegistry(
        []ProviderDefinition{
            ProviderDefinition{Name: "primary", Provider: &nonProbingSplitProvider{}, Parameters: testConnectionParameters, IsDefault: true},
            ProviderDefinition{Name: "replica", Provider: &nonProbingSplitProvider{}, Parameters: testConnectionParameters},
        },
        ManagerRegistryConfig{Logger: &fakeLogger{}},
    )
    if nil != registryErr {
        t.Fatalf("registry: %v", registryErr)
    }

    NewReadWriteSplitter(registry, "primary", ReadWriteSplitterConfig{ReplicaNames: []string{"primary"}, HealthProbeDisabled: true})

    defer func() {
        recoveredErr, isError := recover().(error)
        if false == isError || false == errors.Is(recoveredErr, ErrReplicaProviderCannotProbe) || false == strings.Contains(fmt.Sprintf("%v", exception.FromError(recoveredErr).Context()), "replica") {
            t.Fatalf("expected ErrReplicaProviderCannotProbe naming the replica at construction, got %v", recoveredErr)
        }
    }()

    NewReadWriteSplitter(registry, "primary", ReadWriteSplitterConfig{ReplicaNames: []string{"replica"}, HealthProbeDisabled: true, QueryFailureWatchDisabled: true})
}

func TestNewReadWriteSplitter_RefusesAnEmptyReplicaName(t *testing.T) {
    registry, registryErr := NewManagerRegistry(
        []ProviderDefinition{
            ProviderDefinition{Name: "primary", Provider: &fakeProvider{}, Parameters: testConnectionParameters, IsDefault: true},
        },
        ManagerRegistryConfig{Logger: &fakeLogger{}},
    )
    if nil != registryErr {
        t.Fatalf("registry: %v", registryErr)
    }

    defer func() {
        recovered := recover()
        if nil == recovered {
            t.Fatalf("expected the empty replica name to be refused at construction")
        }

        if false == strings.Contains(fmt.Sprintf("%v", recovered), "replica name is empty") {
            t.Fatalf("expected the panic to name the empty replica, got %v", recovered)
        }
    }()

    NewReadWriteSplitter(registry, "primary", ReadWriteSplitterConfig{ReplicaNames: []string{"primary", ""}})
}

type noDatabaseSplitProvider struct{}

func (instance *noDatabaseSplitProvider) ProbeConnection(ctx context.Context, database *bun.DB) error {
    return database.PingContext(ctx)
}

func (instance *noDatabaseSplitProvider) Open(runtimeInstance containercontract.Runtime, parameters ConnectionParameters, logger loggingcontract.Logger) (*bun.DB, error) {
    return nil, nil
}

func (instance *noDatabaseSplitProvider) OpenForMigration(runtimeInstance containercontract.Runtime, parameters ConnectionParameters, logger loggingcontract.Logger) (*bun.DB, error) {
    return instance.Open(runtimeInstance, parameters, logger)
}

func TestReadWriteSplitter_ReaderRefusesAReplicaWhoseProviderAnsweredNoDatabase(t *testing.T) {
    registry, registryErr := NewManagerRegistry(
        []ProviderDefinition{
            ProviderDefinition{Name: "primary", Provider: &fakeProvider{}, Parameters: testConnectionParameters, IsDefault: true},
            ProviderDefinition{Name: "replica", Provider: &noDatabaseSplitProvider{}, Parameters: testConnectionParameters},
        },
        ManagerRegistryConfig{Logger: &fakeLogger{}},
    )
    if nil != registryErr {
        t.Fatalf("registry: %v", registryErr)
    }
    t.Cleanup(func() { _ = registry.CloseWithContext(context.Background()) })

    splitter := NewReadWriteSplitter(registry, "primary", ReadWriteSplitterConfig{ReplicaNames: []string{"replica"}})

    _, _ = readSettled(splitter, testRuntime())

    database, readerErr := splitter.Reader(testRuntime())
    if false == errors.Is(readerErr, ErrProviderReturnedNilDatabase) {
        t.Fatalf("expected ErrProviderReturnedNilDatabase, got database=%v err=%v", database, readerErr)
    }

    if nil != database {
        t.Fatal("expected no database beside the refusal")
    }
}

func TestReadWriteSplitter_ReaderRefusesAReplicaWhoseProviderRefused(t *testing.T) {
    registry, registryErr := NewManagerRegistry(
        []ProviderDefinition{
            ProviderDefinition{Name: "primary", Provider: &fakeProvider{}, Parameters: testConnectionParameters, IsDefault: true},
            ProviderDefinition{Name: "replica", Provider: &refusingSplitProvider{}, Parameters: testConnectionParameters},
        },
        ManagerRegistryConfig{Logger: &fakeLogger{}},
    )
    if nil != registryErr {
        t.Fatalf("registry: %v", registryErr)
    }
    t.Cleanup(func() { _ = registry.CloseWithContext(context.Background()) })

    splitter := NewReadWriteSplitter(registry, "primary", ReadWriteSplitterConfig{ReplicaNames: []string{"replica"}})

    _, _ = readSettled(splitter, testRuntime())

    database, readerErr := splitter.Reader(testRuntime())
    if nil != database {
        t.Fatal("expected no database beside the refusal")
    }

    if nil == readerErr || false == strings.Contains(readerErr.Error(), "the user is empty") {
        t.Fatalf("expected the provider's own refusal handed back, got %v", readerErr)
    }

    if primary, primaryErr := registry.Database(testRuntime(), "primary"); nil != primaryErr || nil == primary {
        t.Fatalf("the primary itself stays reachable: %v", primaryErr)
    }
}

type journaledUnreachableSplitProvider struct{}

func (instance *journaledUnreachableSplitProvider) ProbeConnection(ctx context.Context, database *bun.DB) error {
    return database.PingContext(ctx)
}

func (instance *journaledUnreachableSplitProvider) Open(runtimeInstance containercontract.Runtime, parameters ConnectionParameters, logger loggingcontract.Logger) (*bun.DB, error) {
    return nil, exception.MarkLogged(exception.NewError("database connection failed", nil, MarkDatabaseUnreachable(errors.New("primary is down"))))
}

func (instance *journaledUnreachableSplitProvider) OpenForMigration(runtimeInstance containercontract.Runtime, parameters ConnectionParameters, logger loggingcontract.Logger) (*bun.DB, error) {
    return instance.Open(runtimeInstance, parameters, logger)
}

func TestReadWriteSplitter_ADoubleFailureOverAJournaledPrimaryStaysMarkedLogged(t *testing.T) {
    for _, journaled := range []bool{true, false} {
        var primaryProvider Provider = &unreachableSplitProvider{}
        if true == journaled {
            primaryProvider = &journaledUnreachableSplitProvider{}
        }

        registry, registryErr := NewManagerRegistry(
            []ProviderDefinition{
                ProviderDefinition{Name: "primary", Provider: primaryProvider, Parameters: testConnectionParameters, IsDefault: true},
                ProviderDefinition{Name: "replica", Provider: &unreachableSplitProvider{}, Parameters: testConnectionParameters},
            },
            ManagerRegistryConfig{Logger: &fakeLogger{}},
        )
        if nil != registryErr {
            t.Fatalf("registry: %v", registryErr)
        }

        _, readerErr := NewReadWriteSplitter(registry, "primary", ReadWriteSplitterConfig{ReplicaNames: []string{"replica"}}).Reader(testRuntime())
        if nil == readerErr {
            t.Fatal("expected the double failure refused")
        }

        if journaled != exception.IsAlreadyLogged(readerErr) {
            t.Fatalf("expected the refusal marked logged exactly when the primary's failure was (journaled=%v)", journaled)
        }
    }
}

type switchableSplitProvider struct {
    down      bool
    openCount int
}

func (instance *switchableSplitProvider) ProbeConnection(ctx context.Context, database *bun.DB) error {
    return database.PingContext(ctx)
}

func (instance *switchableSplitProvider) Open(runtimeInstance containercontract.Runtime, parameters ConnectionParameters, logger loggingcontract.Logger) (*bun.DB, error) {
    instance.openCount++
    if true == instance.down {
        return nil, exception.NewError("database connection failed", nil, MarkDatabaseUnreachable(errors.New("replica is down")))
    }

    database, _ := newCloseRaceDatabase()

    return database, nil
}

func (instance *switchableSplitProvider) OpenForMigration(runtimeInstance containercontract.Runtime, parameters ConnectionParameters, logger loggingcontract.Logger) (*bun.DB, error) {
    return instance.Open(runtimeInstance, parameters, logger)
}

func TestReadWriteSplitter_AnUnreachableReplicaIsRememberedForTheInterval(t *testing.T) {
    replica := &switchableSplitProvider{down: true}
    registry, registryErr := NewManagerRegistry(
        []ProviderDefinition{
            ProviderDefinition{Name: "primary", Provider: &fakeProvider{}, Parameters: testConnectionParameters, IsDefault: true},
            ProviderDefinition{Name: "replica", Provider: replica, Parameters: testConnectionParameters},
        },
        ManagerRegistryConfig{Logger: &fakeLogger{}},
    )
    if nil != registryErr {
        t.Fatalf("registry: %v", registryErr)
    }

    now := time.Date(2026, 10, 5, 12, 0, 0, 0, time.UTC)
    splitter := NewReadWriteSplitter(registry, "primary", ReadWriteSplitterConfig{ReplicaNames: []string{"replica"}, ReplicaRetryInterval: bound.Of(time.Minute)})
    splitter.now = func() time.Time { return now }

    for range 2 {
        if _, readerErr := readSettled(splitter, testRuntime()); nil != readerErr {
            t.Fatalf("expected the primary served in place of the replica, got: %v", readerErr)
        }
    }

    if 1 != replica.openCount {
        t.Fatalf("expected one dial inside the interval, got %d", replica.openCount)
    }

    now = now.Add(time.Minute)
    if _, readerErr := readSettled(splitter, testRuntime()); nil != readerErr {
        t.Fatalf("expected the primary served in place of the replica, got: %v", readerErr)
    }

    if 2 != replica.openCount {
        t.Fatalf("expected the replica dialled again once the interval lapsed, got %d dials", replica.openCount)
    }
}

func TestReadWriteSplitter_PrimaryFallbackDisabledRefusesTheReadOfAnUnreachableReplica(t *testing.T) {
    primary := &switchableSplitProvider{}
    replica := &switchableSplitProvider{down: true}
    registry, registryErr := NewManagerRegistry(
        []ProviderDefinition{
            ProviderDefinition{Name: "primary", Provider: primary, Parameters: testConnectionParameters, IsDefault: true},
            ProviderDefinition{Name: "replica", Provider: replica, Parameters: testConnectionParameters},
        },
        ManagerRegistryConfig{Logger: &fakeLogger{}},
    )
    if nil != registryErr {
        t.Fatalf("registry: %v", registryErr)
    }

    splitter := NewReadWriteSplitter(registry, "primary", ReadWriteSplitterConfig{ReplicaNames: []string{"replica"}, ReplicaRetryInterval: bound.Of(time.Minute), PrimaryFallbackDisabled: true})

    for range 2 {
        database, readerErr := splitter.Reader(testRuntime())
        if nil != database || nil == readerErr || false == exception.ChainIs(readerErr, ErrDatabaseUnreachable) {
            t.Fatalf("expected the read refused with the replica's failure, got %v, %v", database, readerErr)
        }

        var exceptionErr *exception.Error
        if false == errors.As(readerErr, &exceptionErr) || "ReadWriteSplitterConfig.PrimaryFallbackDisabled" != exceptionErr.Context()["field"] {
            t.Fatalf("expected the refusal to name the field, got %v", readerErr)
        }
    }

    if 0 != primary.openCount || 1 != replica.openCount {
        t.Fatalf("expected the primary never opened and the replica dialled once inside the interval, got %d and %d", primary.openCount, replica.openCount)
    }
}

func TestReadWriteSplitter_WritesOneWarningPerTransition(t *testing.T) {
    logger := &capturingDiagnosticLogger{}
    replica := &switchableSplitProvider{down: true}
    registry, registryErr := NewManagerRegistry(
        []ProviderDefinition{
            ProviderDefinition{Name: "primary", Provider: &fakeProvider{}, Parameters: testConnectionParameters, IsDefault: true},
            ProviderDefinition{Name: "replica", Provider: replica, Parameters: testConnectionParameters},
        },
        ManagerRegistryConfig{Logger: logger},
    )
    if nil != registryErr {
        t.Fatalf("registry: %v", registryErr)
    }

    now := time.Date(2026, 10, 5, 12, 0, 0, 0, time.UTC)
    splitter := NewReadWriteSplitter(registry, "primary", ReadWriteSplitterConfig{ReplicaNames: []string{"replica"}})
    splitter.now = func() time.Time { return now }

    for range 3 {
        _, _ = readSettled(splitter, testRuntime())
        now = now.Add(splitterReplicaRetryIntervalRule.Default)
    }

    replica.down = false
    _, _ = readSettled(splitter, testRuntime())
    _, _ = readSettled(splitter, testRuntime())

    warnings, infos := 0, 0
    for _, record := range logger.captured() {
        switch {
        case loggingcontract.LevelWarning == record.level && "read replica unreachable, reads served by the primary" == record.message:
            warnings++
        case loggingcontract.LevelInfo == record.level && "read replica reachable again, reads served by it" == record.message:
            infos++
        }
    }

    if 3 != replica.openCount-1 || 1 != warnings || 1 != infos {
        t.Fatalf("expected three failed dials journaled as one warning and the recovery as one info, got %d dials, %d warnings, %d infos", replica.openCount, warnings, infos)
    }
}

func TestNewReadWriteSplitter_AnAbsentReplicaRetryIntervalTakesFiveSeconds(t *testing.T) {
    registry, registryErr := NewManagerRegistry([]ProviderDefinition{ProviderDefinition{Name: "primary", Provider: &fakeProvider{}, Parameters: testConnectionParameters, IsDefault: true}}, ManagerRegistryConfig{Logger: &fakeLogger{}})
    if nil != registryErr {
        t.Fatalf("registry: %v", registryErr)
    }

    if splitter := NewReadWriteSplitter(registry, "primary", ReadWriteSplitterConfig{}); 5*time.Second != splitter.replicaRetryInterval {
        t.Fatalf("expected an absent interval to take 5s, got %s", splitter.replicaRetryInterval)
    }
}

func TestNewReadWriteSplitter_RefusesAReplicaRetryIntervalOutsideItsRuleNamingTheField(t *testing.T) {
    registry, registryErr := NewManagerRegistry([]ProviderDefinition{ProviderDefinition{Name: "primary", Provider: &fakeProvider{}, Parameters: testConnectionParameters, IsDefault: true}}, ManagerRegistryConfig{Logger: &fakeLogger{}})
    if nil != registryErr {
        t.Fatalf("registry: %v", registryErr)
    }

    for name, interval := range map[string]bound.Duration{
        "zero":              bound.Of(time.Duration(0)),
        "negative":          bound.Of(-time.Second),
        "below the minimum": bound.Of(time.Microsecond),
        "unlimited":         bound.UnlimitedDuration(),
    } {
        t.Run(name, func(t *testing.T) {
            expectPanicNamingField(t, "ReadWriteSplitterConfig.ReplicaRetryInterval", func() {
                NewReadWriteSplitter(registry, "primary", ReadWriteSplitterConfig{ReplicaRetryInterval: interval})
            })
        })
    }

    if splitter := NewReadWriteSplitter(registry, "primary", ReadWriteSplitterConfig{ReplicaRetryInterval: bound.Of(time.Millisecond)}); time.Millisecond != splitter.replicaRetryInterval {
        t.Fatalf("expected the 1ms minimum admitted, got %s", splitter.replicaRetryInterval)
    }
}

type cyclicSplitProvider struct{}

func (instance *cyclicSplitProvider) ProbeConnection(ctx context.Context, database *bun.DB) error {
    return database.PingContext(ctx)
}

func (instance *cyclicSplitProvider) Open(runtimeInstance containercontract.Runtime, parameters ConnectionParameters, logger loggingcontract.Logger) (*bun.DB, error) {
    return nil, newCyclicChainError()
}

func (instance *cyclicSplitProvider) OpenForMigration(runtimeInstance containercontract.Runtime, parameters ConnectionParameters, logger loggingcontract.Logger) (*bun.DB, error) {
    return instance.Open(runtimeInstance, parameters, logger)
}

func TestReadWriteSplitter_ReaderReturnsOnACyclicChainFromAProvider(t *testing.T) {
    registry, registryErr := NewManagerRegistry(
        []ProviderDefinition{
            {Name: "primary", Provider: &fakeProvider{}, Parameters: testConnectionParameters, IsDefault: true},
            {Name: "replica", Provider: &cyclicSplitProvider{}, Parameters: testConnectionParameters},
        },
        ManagerRegistryConfig{Logger: &fakeLogger{}},
    )
    if nil != registryErr {
        t.Fatalf("registry: %v", registryErr)
    }

    splitter := NewReadWriteSplitter(registry, "primary", ReadWriteSplitterConfig{ReplicaNames: []string{"replica"}})

    assertReturnsOnACyclicChain(t, func() {
        _, _ = readSettled(splitter, testRuntime())

        if _, readerErr := splitter.Reader(testRuntime()); nil == readerErr {
            t.Error("expected the provider's refusal")
        }
    })
}

type stallingSplitProvider struct {
    stall   chan struct{}
    entered chan struct{}
    opens   atomic.Int64
}

func (instance *stallingSplitProvider) ProbeConnection(ctx context.Context, database *bun.DB) error {
    return database.PingContext(ctx)
}

func (instance *stallingSplitProvider) Open(runtimeInstance containercontract.Runtime, parameters ConnectionParameters, logger loggingcontract.Logger) (*bun.DB, error) {
    if 1 < instance.opens.Add(1) {
        instance.entered <- struct{}{}
        <-instance.stall
    }

    return nil, exception.NewError("database connection failed", nil, MarkDatabaseUnreachable(errors.New("replica is down")))
}

func (instance *stallingSplitProvider) OpenForMigration(runtimeInstance containercontract.Runtime, parameters ConnectionParameters, logger loggingcontract.Logger) (*bun.DB, error) {
    return instance.Open(runtimeInstance, parameters, logger)
}

func TestReadWriteSplitter_OneReaderProbesALapsedReplicaWhileTheOthersKeepThePrimary(t *testing.T) {
    replica := &stallingSplitProvider{stall: make(chan struct{}), entered: make(chan struct{}, 1)}
    registry, registryErr := NewManagerRegistry(
        []ProviderDefinition{
            ProviderDefinition{Name: "primary", Provider: &fakeProvider{}, Parameters: testConnectionParameters, IsDefault: true},
            ProviderDefinition{Name: "replica", Provider: replica, Parameters: testConnectionParameters},
        },
        ManagerRegistryConfig{Logger: &fakeLogger{}},
    )
    if nil != registryErr {
        t.Fatalf("registry: %v", registryErr)
    }

    var clock atomic.Int64
    start := time.Date(2026, 10, 5, 12, 0, 0, 0, time.UTC)
    splitter := NewReadWriteSplitter(registry, "primary", ReadWriteSplitterConfig{ReplicaNames: []string{"replica"}, ReplicaRetryInterval: bound.Of(time.Minute)})
    splitter.now = func() time.Time { return start.Add(time.Duration(clock.Load())) }

    if _, readerErr := readSettled(splitter, testRuntime()); nil != readerErr {
        t.Fatalf("expected the primary served in place of the replica, got: %v", readerErr)
    }

    clock.Store(int64(time.Minute))

    probed := make(chan error, 1)
    go func() {
        _, probeErr := splitter.Reader(testRuntime())
        probed <- probeErr
    }()

    select {
    case <-replica.entered:
    case <-time.After(2 * time.Second):
        t.Fatal("the lapsed interval dialled no probe")
    }

    served := make(chan error, 1)
    go func() {
        _, readerErr := splitter.Reader(testRuntime())
        served <- readerErr
    }()

    select {
    case readerErr := <-served:
        if nil != readerErr {
            t.Fatalf("expected the primary served beside the probe, got: %v", readerErr)
        }
    case <-time.After(2 * time.Second):
        t.Fatal("a reader beside the probe waited on the replica's open")
    }

    close(replica.stall)

    if probeErr := <-probed; nil != probeErr {
        t.Fatalf("expected the probe served by the primary while its dial ran, got: %v", probeErr)
    }

    waitForReplicaDials(splitter)

    if 2 != replica.opens.Load() {
        t.Fatalf("expected one dial for the lapsed interval, got %d", replica.opens.Load()-1)
    }
}

type departingCallerReplicaProvider struct {
    opens   atomic.Int32
    entered chan struct{}
}

func (instance *departingCallerReplicaProvider) ProbeConnection(ctx context.Context, database *bun.DB) error {
    return database.PingContext(ctx)
}

func (instance *departingCallerReplicaProvider) Open(runtimeInstance containercontract.Runtime, parameters ConnectionParameters, logger loggingcontract.Logger) (*bun.DB, error) {
    if 1 < instance.opens.Add(1) {
        database, _ := newCloseRaceDatabase()

        return database, nil
    }

    close(instance.entered)
    <-runtimeInstance.Context().Done()

    return nil, exception.NewError("database connection failed", nil, MarkDatabaseUnreachable(runtimeInstance.Context().Err()))
}

func (instance *departingCallerReplicaProvider) OpenForMigration(runtimeInstance containercontract.Runtime, parameters ConnectionParameters, logger loggingcontract.Logger) (*bun.DB, error) {
    return instance.Open(runtimeInstance, parameters, logger)
}

func newBlackholedReplicaSplitter(t *testing.T, config ReadWriteSplitterConfig) (*ReadWriteSplitter, *fakeProvider, *departingCallerReplicaProvider, *ManagerRegistry) {
    t.Helper()

    primary := &fakeProvider{}
    replica := &departingCallerReplicaProvider{entered: make(chan struct{})}

    registry, registryErr := NewManagerRegistry(
        []ProviderDefinition{
            ProviderDefinition{Name: "primary", Provider: primary, Parameters: testConnectionParameters, IsDefault: true},
            ProviderDefinition{Name: "replica", Provider: replica, Parameters: testConnectionParameters},
        },
        ManagerRegistryConfig{Logger: &fakeLogger{}},
    )
    if nil != registryErr {
        t.Fatalf("registry: %v", registryErr)
    }

    config.ReplicaNames = []string{"replica"}
    config.ReplicaRetryInterval = bound.Of(time.Hour)
    config.HealthProbeDisabled = true

    return NewReadWriteSplitter(registry, "primary", config), primary, replica, registry
}

func dialInFlight(splitter *ReadWriteSplitter, replicaName string) bool {
    splitter.unreachableMutex.Lock()
    defer splitter.unreachableMutex.Unlock()

    _, inFlight := splitter.dialsInFlight[replicaName]

    return inFlight
}

func TestReadWriteSplitter_AnUnopenedBlackholedReplicaNeitherHoldsNorFailsAReaderUnderAShortDeadline(t *testing.T) {
    splitter, primary, replica, registry := newBlackholedReplicaSplitter(t, ReadWriteSplitterConfig{})

    for index := range 3 {
        /* a reader held by the dial waits out its 2s deadline, so 1s tells it apart on a loaded machine */
        readerContext, cancelReader := context.WithTimeout(context.Background(), 2*time.Second)
        started := time.Now()
        database, readerErr := splitter.Reader(testRuntimeUnder(readerContext))
        elapsed := time.Since(started)
        cancelReader()

        if nil != readerErr || nil == database {
            t.Fatalf("read %d: expected the primary served while the replica is not open, got %v", index, readerErr)
        }

        if time.Second < elapsed {
            t.Fatalf("read %d: expected the reader not held by the replica's dial, took %s", index, elapsed)
        }
    }

    <-replica.entered
    time.Sleep(100 * time.Millisecond)

    if false == dialInFlight(splitter, "replica") || 1 != replica.opens.Load() {
        t.Fatalf("expected one dial going on past every reader's deadline, got in flight %v and %d dials", dialInFlight(splitter, "replica"), replica.opens.Load())
    }

    if 1 != primary.openCount {
        t.Fatalf("expected the primary opened once for the three reads, got %d", primary.openCount)
    }

    _ = registry.CloseWithContext(context.Background())
    waitForReplicaDials(splitter)

    if true == dialInFlight(splitter, "replica") {
        t.Fatal("expected the registry's close to end the dial")
    }
}

func TestReadWriteSplitter_PrimaryFallbackDisabledWaitsForTheDialUntilTheReadersOwnContextEnds(t *testing.T) {
    splitter, primary, replica, registry := newBlackholedReplicaSplitter(t, ReadWriteSplitterConfig{PrimaryFallbackDisabled: true})
    t.Cleanup(func() {
        _ = registry.CloseWithContext(context.Background())
        waitForReplicaDials(splitter)
    })

    readerContext, cancelReader := context.WithTimeout(context.Background(), 50*time.Millisecond)
    defer cancelReader()

    if _, readerErr := splitter.Reader(testRuntimeUnder(readerContext)); false == errors.Is(readerErr, context.DeadlineExceeded) {
        t.Fatalf("expected the reader's own deadline, got %v", readerErr)
    }

    <-replica.entered

    if false == dialInFlight(splitter, "replica") || 0 != primary.openCount {
        t.Fatalf("expected the dial going on and the primary untouched, got in flight %v and %d primary opens", dialInFlight(splitter, "replica"), primary.openCount)
    }
}

func TestReadWriteSplitter_AProbeOutlastingTheIntervalIsNotJoinedByAnotherReader(t *testing.T) {
    replica := &stallingSplitProvider{stall: make(chan struct{}), entered: make(chan struct{}, 2)}
    registry, registryErr := NewManagerRegistry(
        []ProviderDefinition{
            ProviderDefinition{Name: "primary", Provider: &fakeProvider{}, Parameters: testConnectionParameters, IsDefault: true},
            ProviderDefinition{Name: "replica", Provider: replica, Parameters: testConnectionParameters},
        },
        ManagerRegistryConfig{Logger: &fakeLogger{}},
    )
    if nil != registryErr {
        t.Fatalf("registry: %v", registryErr)
    }

    var clock atomic.Int64
    start := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
    splitter := NewReadWriteSplitter(registry, "primary", ReadWriteSplitterConfig{ReplicaNames: []string{"replica"}, ReplicaRetryInterval: bound.Of(time.Minute)})
    splitter.now = func() time.Time { return start.Add(time.Duration(clock.Load())) }

    if _, readerErr := readSettled(splitter, testRuntime()); nil != readerErr {
        t.Fatalf("expected the primary served in place of the replica, got: %v", readerErr)
    }

    clock.Store(int64(time.Minute))

    probed := make(chan error, 1)
    go func() {
        _, probeErr := splitter.Reader(testRuntime())
        probed <- probeErr
    }()

    select {
    case <-replica.entered:
    case <-time.After(2 * time.Second):
        t.Fatal("the lapsed interval dialled no probe")
    }

    clock.Store(int64(3 * time.Minute))

    served := make(chan error, 1)
    go func() {
        _, readerErr := splitter.Reader(testRuntime())
        served <- readerErr
    }()

    select {
    case readerErr := <-served:
        if nil != readerErr {
            t.Fatalf("expected the primary served beside the long probe, got: %v", readerErr)
        }
    case <-time.After(2 * time.Second):
        close(replica.stall)
        t.Fatal("a reader joined a probe that outlasted the interval")
    }

    close(replica.stall)

    if probeErr := <-probed; nil != probeErr {
        t.Fatalf("expected the probe served by the primary while its dial ran, got: %v", probeErr)
    }

    waitForReplicaDials(splitter)

    if 2 != replica.opens.Load() {
        t.Fatalf("expected one dial during the probe, got %d", replica.opens.Load()-1)
    }

    remembered, _ := splitter.unreachableReplicas["replica"]
    if false == remembered.failedAt.Equal(start.Add(3*time.Minute)) {
        t.Fatalf("expected the failure dated at the probe's end, got %v", remembered.failedAt)
    }
}

func TestReadWriteSplitter_ARefusedDialLetsTheNextIntervalProbe(t *testing.T) {
    registry, registryErr := NewManagerRegistry(
        []ProviderDefinition{
            ProviderDefinition{Name: "primary", Provider: &fakeProvider{}, Parameters: testConnectionParameters, IsDefault: true},
            ProviderDefinition{Name: "replica", Provider: &refusingSplitProvider{}, Parameters: testConnectionParameters},
        },
        ManagerRegistryConfig{Logger: &fakeLogger{}},
    )
    if nil != registryErr {
        t.Fatalf("registry: %v", registryErr)
    }

    now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
    splitter := NewReadWriteSplitter(registry, "primary", ReadWriteSplitterConfig{ReplicaNames: []string{"replica"}, ReplicaRetryInterval: bound.Of(time.Minute)})
    splitter.now = func() time.Time { return now }
    splitter.unreachableReplicas["replica"] = unreachableReplica{failedAt: now.Add(-time.Minute), err: errors.New("replica is down")}

    reservation, _, rememberedErr := splitter.rememberedUnreachable("replica")
    if nil != rememberedErr || false == reservation.reserved {
        t.Fatalf("expected the lapsed interval reserved, got %v", rememberedErr)
    }

    if _, _, beside := splitter.rememberedUnreachable("replica"); nil == beside {
        t.Fatal("expected a reader beside the probe kept off the replica")
    }

    splitter.rememberRefused("replica", errors.New("pgsql database open refused: the user is empty"))
    now = now.Add(time.Minute)

    if next, _, nextErr := splitter.rememberedUnreachable("replica"); nil != nextErr || false == next.reserved {
        t.Fatalf("expected the next interval to probe again, got %v", nextErr)
    }
}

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
        return nil, MarkDatabaseUnreachable(openErr)
    }

    return bun.NewDB(sql.OpenDB(&healthConnector{state: instance.state}), newCloseRaceDialect()), nil
}

func (instance *healthProvider) ProbeConnection(ctx context.Context, database *bun.DB) error {
    connection, _ := (&healthConnector{state: instance.state}).Connect(ctx)

    return connection.(driver.Pinger).Ping(ctx)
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

    if _, isOpen := splitter.registry.openedDatabase("replica"); false == isOpen {
        _, _ = readSettled(splitter, testRuntime())
    }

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
    splitter := NewReadWriteSplitter(registry, "primary", ReadWriteSplitterConfig{ReplicaNames: []string{"replica"}, ReplicaRetryInterval: bound.Of(time.Hour), HealthProbeDisabled: true})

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
        "bad connection":      {failure: driver.ErrBadConn, expected: true},
        "end of stream":       {failure: io.EOF, expected: true},
        "unexpected end":      {failure: io.ErrUnexpectedEOF, expected: true},
        "deadline":            {failure: context.DeadlineExceeded, expected: true},
        "network":             {failure: &net.OpError{Op: "read", Err: errors.New("connection reset")}, expected: true},
        "provider classified": {failure: classified, expected: true},
        "cancel":              {failure: context.Canceled, expected: false},
        "no rows":             {failure: sql.ErrNoRows, expected: false},
        "statement refused":   {failure: errors.New("syntax error"), expected: false},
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
    splitter := NewReadWriteSplitter(registry, "primary", ReadWriteSplitterConfig{ReplicaNames: []string{"replica"}, ReplicaRetryInterval: bound.Of(time.Hour), HealthProbeDisabled: true})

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
    splitter := NewReadWriteSplitter(registry, "primary", ReadWriteSplitterConfig{ReplicaNames: []string{"replica"}, ReplicaRetryInterval: bound.Of(time.Hour), ProbeTimeout: bound.Of(20 * time.Millisecond), HealthProbeDisabled: true})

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
    splitter := NewReadWriteSplitter(registry, "primary", ReadWriteSplitterConfig{ReplicaNames: []string{"replica"}, ReplicaRetryInterval: bound.Of(5 * time.Millisecond), QueryFailureWatchDisabled: true})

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
    splitter := NewReadWriteSplitter(registry, "primary", ReadWriteSplitterConfig{ReplicaNames: []string{"replica"}, ReplicaRetryInterval: bound.Of(time.Hour), HealthProbeDisabled: true})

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
    splitter := NewReadWriteSplitter(registry, "primary", ReadWriteSplitterConfig{ReplicaNames: []string{"replica"}, ReplicaRetryInterval: bound.Of(time.Minute), HealthProbeDisabled: true})

    now := time.Date(2026, 12, 2, 23, 0, 0, 0, time.UTC)
    splitter.now = func() time.Time { return now }

    replicaDatabase := mustReplicaOpen(t, splitter, registry)
    splitter.rememberUnreachable("replica", MarkDatabaseUnreachable(errors.New("down")), false)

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

    splitter := NewReadWriteSplitter(registry, "primary", ReadWriteSplitterConfig{ReplicaNames: []string{"replica"}, ReplicaRetryInterval: bound.Of(time.Hour), HealthProbeDisabled: true})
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

    splitter := NewReadWriteSplitter(registry, "primary", ReadWriteSplitterConfig{ReplicaNames: []string{"replica"}, ReplicaRetryInterval: bound.Of(time.Hour), HealthProbeDisabled: true})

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
    splitter := NewReadWriteSplitter(registry, "primary", ReadWriteSplitterConfig{ReplicaNames: []string{"replica"}, ReplicaRetryInterval: bound.Of(time.Millisecond), HealthProbeDisabled: true, QueryFailureWatchDisabled: true})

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

    if splitter := NewReadWriteSplitter(registry, "primary", ReadWriteSplitterConfig{HealthProbeDisabled: true}); time.Second != splitter.probeTimeout {
        t.Fatalf("expected 1s, got %s", splitter.probeTimeout)
    }

    for _, probeTimeout := range []bound.Duration{bound.Of(time.Nanosecond), bound.Of(-time.Second), bound.UnlimitedDuration()} {
        expectPanicNamingField(t, "ReadWriteSplitterConfig.ProbeTimeout", func() {
            NewReadWriteSplitter(registry, "primary", ReadWriteSplitterConfig{ProbeTimeout: probeTimeout, HealthProbeDisabled: true})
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
    splitter := NewReadWriteSplitter(registry, "primary", ReadWriteSplitterConfig{ReplicaNames: []string{"replica"}, ReplicaRetryInterval: bound.Of(time.Hour), ProbeTimeout: bound.Of(300 * time.Millisecond), HealthProbeDisabled: true})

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
    splitter := NewReadWriteSplitter(registry, "primary", ReadWriteSplitterConfig{ReplicaNames: []string{"replica"}, ReplicaRetryInterval: bound.Of(time.Hour), HealthProbeDisabled: true})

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

    splitter.rememberUnreachable("replica", MarkDatabaseUnreachable(errors.New("ping failed")), false)
    close(provider.openGate)

    if readerErr := <-readerDone; nil != readerErr {
        t.Fatalf("reader: %v", readerErr)
    }

    if false == splitter.isRememberedUnreachable("replica") {
        t.Fatalf("expected the mark kept by a reader that held no probe")
    }
}

func TestReadWriteSplitter_AReservationJoiningAnUnreservedDialIsEndedWhenTheDialSucceeds(t *testing.T) {
    state := &healthDriverState{}
    provider := &healthProvider{state: state, openGate: make(chan struct{})}
    registry := newHealthRegistry(t, provider, &fakeLogger{})
    splitter := NewReadWriteSplitter(registry, "primary", ReadWriteSplitterConfig{ReplicaNames: []string{"replica"}, ReplicaRetryInterval: bound.Of(time.Minute), HealthProbeDisabled: true})

    var clock atomic.Int64
    start := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
    splitter.now = func() time.Time { return start.Add(time.Duration(clock.Load())) }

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

    splitter.rememberUnreachable("replica", MarkDatabaseUnreachable(errors.New("ping failed")), false)
    clock.Store(int64(2 * time.Minute))

    if _, joinerErr := splitter.Reader(testRuntime()); nil != joinerErr {
        t.Fatalf("joiner: %v", joinerErr)
    }

    close(provider.openGate)

    if readerErr := <-readerDone; nil != readerErr {
        t.Fatalf("reader: %v", readerErr)
    }

    waitForReplicaDials(splitter)

    clock.Store(int64(4 * time.Minute))

    if _, judgeErr := splitter.Reader(testRuntime()); nil != judgeErr {
        t.Fatalf("judge: %v", judgeErr)
    }

    eventually(t, "the mark forgotten by the next interval's ping", func() bool {
        return false == splitter.isRememberedUnreachable("replica")
    })
}

func probeLoopsRunning() int {
    buffer := make([]byte, 1<<20)
    stacks := string(buffer[:goruntime.Stack(buffer, true)])

    return strings.Count(stacks, "(*ReadWriteSplitter).probeLoop")
}

func TestReadWriteSplitter_TheHealthProbeEndsWithTheRegistry(t *testing.T) {
    before := probeLoopsRunning()

    registry := newHealthRegistry(t, &healthProvider{state: &healthDriverState{}}, &fakeLogger{})
    _ = NewReadWriteSplitter(registry, "primary", ReadWriteSplitterConfig{ReplicaNames: []string{"replica"}, ReplicaRetryInterval: bound.Of(time.Millisecond)})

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

func TestReadWriteSplitter_AHealthyReplicaBehindASaturatedPoolIsNotMarked(t *testing.T) {
    state := &healthDriverState{}
    registry := newHealthRegistry(t, &healthProvider{state: state}, &fakeLogger{})
    splitter := NewReadWriteSplitter(registry, "primary", ReadWriteSplitterConfig{ReplicaNames: []string{"replica"}, ReplicaRetryInterval: bound.Of(time.Hour), ProbeTimeout: bound.Of(20 * time.Millisecond), HealthProbeDisabled: true})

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

func TestReadWriteSplitter_ADeadReplicaBehindASaturatedPoolIsMarkedUnreachable(t *testing.T) {
    state := &healthDriverState{}
    registry := newHealthRegistry(t, &healthProvider{state: state}, &fakeLogger{})
    splitter := NewReadWriteSplitter(registry, "primary", ReadWriteSplitterConfig{ReplicaNames: []string{"replica"}, ReplicaRetryInterval: bound.Of(time.Hour), ProbeTimeout: bound.Of(20 * time.Millisecond), HealthProbeDisabled: true})

    replicaDatabase := mustReplicaOpen(t, splitter, registry)
    replicaDatabase.SetMaxOpenConns(1)

    held, heldErr := replicaDatabase.Conn(context.Background())
    if nil != heldErr {
        t.Fatalf("conn: %v", heldErr)
    }
    defer held.Close()

    state.setPing(nil, true)

    splitter.pingReplica("replica", replicaDatabase)

    if false == splitter.isRememberedUnreachable("replica") {
        t.Fatalf("expected a replica that answered no probe marked unreachable while its pool was saturated")
    }
}

func TestReadWriteSplitter_AProbeTheServerRefusedAtItsConnectionCapMovesNoMark(t *testing.T) {
    state := &healthDriverState{}
    registry := newHealthRegistry(t, &healthProvider{state: state}, &fakeLogger{})
    splitter := NewReadWriteSplitter(registry, "primary", ReadWriteSplitterConfig{ReplicaNames: []string{"replica"}, ReplicaRetryInterval: bound.Of(time.Hour), HealthProbeDisabled: true})

    replicaDatabase := mustReplicaOpen(t, splitter, registry)

    state.setPing(MarkProbeInconclusive(errors.New("Error 1040: Too many connections")), false)

    splitter.pingReplica("replica", replicaDatabase)
    if true == splitter.isRememberedUnreachable("replica") {
        t.Fatalf("expected a serving replica whose server refused the probe at its connection cap left unmarked")
    }

    splitter.rememberUnreachable("replica", MarkDatabaseUnreachable(errors.New("down")), false)
    splitter.pingReplica("replica", replicaDatabase)
    if false == splitter.isRememberedUnreachable("replica") {
        t.Fatalf("expected an inconclusive probe to leave a marked replica marked")
    }
}

func TestReadWriteSplitter_AReservationHandedToAPingIsClearedWhenAFailureReDatedTheReplica(t *testing.T) {
    state := &healthDriverState{}
    registry := newHealthRegistry(t, &healthProvider{state: state}, &fakeLogger{})
    splitter := NewReadWriteSplitter(registry, "primary", ReadWriteSplitterConfig{ReplicaNames: []string{"replica"}, ReplicaRetryInterval: bound.Of(time.Minute), HealthProbeDisabled: true})

    now := time.Date(2026, 12, 2, 23, 0, 0, 0, time.UTC)
    splitter.now = func() time.Time { return now }

    _ = mustReplicaOpen(t, splitter, registry)
    splitter.rememberUnreachable("replica", MarkDatabaseUnreachable(errors.New("down")), false)

    now = now.Add(time.Minute)
    reservation, _, rememberedErr := splitter.rememberedUnreachable("replica")
    if nil != rememberedErr || false == reservation.reserved {
        t.Fatalf("expected the lapsed reader to reserve, got %v", rememberedErr)
    }

    splitter.rememberUnreachable("replica", MarkDatabaseUnreachable(errors.New("ping failed")), false)
    splitter.clearProbe("replica")

    now = now.Add(time.Minute)
    if next, _, _ := splitter.rememberedUnreachable("replica"); false == next.reserved {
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
    splitter := NewReadWriteSplitter(registry, "primary", ReadWriteSplitterConfig{ReplicaNames: []string{"replica"}, ReplicaRetryInterval: bound.Of(time.Minute), HealthProbeDisabled: true, QueryFailureWatchDisabled: true})

    now := time.Date(2026, 12, 2, 23, 0, 0, 0, time.UTC)
    splitter.now = func() time.Time { return now }
    splitter.rememberUnreachable("replica", MarkDatabaseUnreachable(errors.New("down")), false)
    now = now.Add(time.Minute)

    if _, readerErr := readSettled(splitter, testRuntime()); nil != readerErr {
        t.Fatalf("expected the primary served while the reserved dial ran, got %v", readerErr)
    }

    splitter.unreachableMutex.Lock()
    remembered := splitter.unreachableReplicas["replica"]
    splitter.unreachableMutex.Unlock()

    if true == remembered.probing || false == remembered.refused {
        t.Fatalf("expected the panic filed as a refusal with the reservation released, got probing %v and refused %v", remembered.probing, remembered.refused)
    }

    if _, readerErr := splitter.Reader(testRuntime()); nil == readerErr || false == strings.Contains(readerErr.Error(), "panicked") {
        t.Fatalf("expected the next read refused with the panic, got %v", readerErr)
    }
}

type scopeResolvingSplitProvider struct {
    openStarted chan struct{}
    releaseOpen chan struct{}
    startedOnce sync.Once
}

func (instance *scopeResolvingSplitProvider) ProbeConnection(ctx context.Context, database *bun.DB) error {
    return database.PingContext(ctx)
}

func (instance *scopeResolvingSplitProvider) Open(runtimeInstance containercontract.Runtime, parameters ConnectionParameters, logger loggingcontract.Logger) (*bun.DB, error) {
    instance.startedOnce.Do(func() { close(instance.openStarted) })
    <-instance.releaseOpen

    if _, resolveErr := runtimeInstance.Scope().Get(runtimeInstance.Context(), "splitter.hook.dependency"); nil != resolveErr {
        return nil, resolveErr
    }

    database, _ := newCloseRaceDatabase()

    return database, nil
}

func (instance *scopeResolvingSplitProvider) OpenForMigration(runtimeInstance containercontract.Runtime, parameters ConnectionParameters, logger loggingcontract.Logger) (*bun.DB, error) {
    return instance.Open(runtimeInstance, parameters, logger)
}

func TestReadWriteSplitter_TheReplicaDialOutlivesTheReadersScope(t *testing.T) {
    provider := &scopeResolvingSplitProvider{openStarted: make(chan struct{}), releaseOpen: make(chan struct{})}

    registry, registryErr := NewManagerRegistry(
        []ProviderDefinition{
            ProviderDefinition{Name: "primary", Provider: &fakeProvider{}, Parameters: testConnectionParameters, IsDefault: true},
            ProviderDefinition{Name: "replica", Provider: provider, Parameters: testConnectionParameters},
        },
        ManagerRegistryConfig{Logger: &fakeLogger{}},
    )
    if nil != registryErr {
        t.Fatalf("registry: %v", registryErr)
    }
    t.Cleanup(func() { _ = registry.CloseWithContext(context.Background()) })

    serviceContainer := container.NewContainer(container.ContainerConfig{})
    serviceContainer.MustRegister("splitter.hook.dependency", func(resolver containercontract.Resolver) (string, error) {
        return "dependency", nil
    }, container.RegisterOptions{})

    readerScope := serviceContainer.NewScope()
    splitter := NewReadWriteSplitter(registry, "primary", ReadWriteSplitterConfig{ReplicaNames: []string{"replica"}})

    if _, readerErr := splitter.Reader(melodyruntime.NewRequest(context.Background(), readerScope)); nil != readerErr {
        t.Fatalf("expected the first read served by the primary, got %v", readerErr)
    }

    <-provider.openStarted
    _ = readerScope.CloseWithContext(context.Background())
    close(provider.releaseOpen)
    waitForReplicaDials(splitter)

    replica, replicaErr := splitter.Reader(melodyruntime.NewRequest(context.Background(), serviceContainer.NewScope()))
    if nil != replicaErr || nil == replica {
        t.Fatalf("expected the replica opened by the dial after the reader's scope closed, got %v", replicaErr)
    }

    if primary, _ := registry.Database(testRuntime(), "primary"); primary == replica {
        t.Fatal("expected the replica's pool, not the primary's")
    }
}

type childlessScope struct {
    containercontract.Scope
}

func TestReadWriteSplitter_AClosedScopeIsNotRememberedAsARefusedReplica(t *testing.T) {
    provider := &scopeResolvingSplitProvider{openStarted: make(chan struct{}), releaseOpen: make(chan struct{})}

    registry, registryErr := NewManagerRegistry(
        []ProviderDefinition{
            ProviderDefinition{Name: "primary", Provider: &fakeProvider{}, Parameters: testConnectionParameters, IsDefault: true},
            ProviderDefinition{Name: "replica", Provider: provider, Parameters: testConnectionParameters},
        },
        ManagerRegistryConfig{Logger: &fakeLogger{}},
    )
    if nil != registryErr {
        t.Fatalf("registry: %v", registryErr)
    }
    t.Cleanup(func() { _ = registry.CloseWithContext(context.Background()) })

    readerScope := container.NewContainer(container.ContainerConfig{}).NewScope()
    splitter := NewReadWriteSplitter(registry, "primary", ReadWriteSplitterConfig{ReplicaNames: []string{"replica"}})

    if _, readerErr := splitter.Reader(melodyruntime.NewRequest(context.Background(), childlessScope{Scope: readerScope})); nil != readerErr {
        t.Fatalf("expected the first read served by the primary, got %v", readerErr)
    }

    <-provider.openStarted
    _ = readerScope.CloseWithContext(context.Background())
    close(provider.releaseOpen)
    waitForReplicaDials(splitter)

    if _, readerErr := splitter.Reader(testRuntime()); nil != readerErr {
        t.Fatalf("expected the replica's reads not refused over a closed scope, got %v", readerErr)
    }
}

func TestReadWriteSplitter_TheReaderJudgingARefusedReplicaIsRefusedToo(t *testing.T) {
    registry, registryErr := NewManagerRegistry(
        []ProviderDefinition{
            ProviderDefinition{Name: "primary", Provider: &fakeProvider{}, Parameters: testConnectionParameters, IsDefault: true},
            ProviderDefinition{Name: "replica", Provider: &refusingSplitProvider{}, Parameters: testConnectionParameters},
        },
        ManagerRegistryConfig{Logger: &fakeLogger{}},
    )
    if nil != registryErr {
        t.Fatalf("registry: %v", registryErr)
    }
    t.Cleanup(func() { _ = registry.CloseWithContext(context.Background()) })

    now := time.Date(2026, 10, 5, 12, 0, 0, 0, time.UTC)
    splitter := NewReadWriteSplitter(registry, "primary", ReadWriteSplitterConfig{ReplicaNames: []string{"replica"}, ReplicaRetryInterval: bound.Of(time.Minute)})
    splitter.now = func() time.Time { return now }

    _, _ = readSettled(splitter, testRuntime())

    now = now.Add(time.Minute)
    if database, readerErr := readSettled(splitter, testRuntime()); nil != database || nil == readerErr || false == strings.Contains(readerErr.Error(), "the user is empty") {
        t.Fatalf("expected the judging reader refused with the replica's failure, got %v", readerErr)
    }
}

type countingUnreachableSplitProvider struct {
    opens atomic.Int64
}

func (instance *countingUnreachableSplitProvider) ProbeConnection(ctx context.Context, database *bun.DB) error {
    return database.PingContext(ctx)
}

func (instance *countingUnreachableSplitProvider) Open(runtimeInstance containercontract.Runtime, parameters ConnectionParameters, logger loggingcontract.Logger) (*bun.DB, error) {
    instance.opens.Add(1)

    return nil, exception.NewError("database connection failed", nil, MarkDatabaseUnreachable(errors.New("replica is down")))
}

func (instance *countingUnreachableSplitProvider) OpenForMigration(runtimeInstance containercontract.Runtime, parameters ConnectionParameters, logger loggingcontract.Logger) (*bun.DB, error) {
    return instance.Open(runtimeInstance, parameters, logger)
}

type onWarningLogger struct {
    fakeLogger
    once sync.Once
    hook func()
}

func (instance *onWarningLogger) Warning(message string, context loggingcontract.Context) {
    instance.once.Do(instance.hook)
}

func TestReadWriteSplitter_AReaderArrivingAsAFailedDialIsFiledLeavesNoReservationBehind(t *testing.T) {
    replica := &countingUnreachableSplitProvider{}
    logger := &onWarningLogger{}
    registry, registryErr := NewManagerRegistry(
        []ProviderDefinition{
            ProviderDefinition{Name: "primary", Provider: &fakeProvider{}, Parameters: testConnectionParameters, IsDefault: true},
            ProviderDefinition{Name: "replica", Provider: replica, Parameters: testConnectionParameters},
        },
        ManagerRegistryConfig{Logger: logger},
    )
    if nil != registryErr {
        t.Fatalf("registry: %v", registryErr)
    }

    var clock atomic.Int64
    start := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
    splitter := NewReadWriteSplitter(registry, "primary", ReadWriteSplitterConfig{ReplicaNames: []string{"replica"}, ReplicaRetryInterval: bound.Of(time.Minute), HealthProbeDisabled: true, QueryFailureWatchDisabled: true})
    splitter.now = func() time.Time { return start.Add(time.Duration(clock.Load())) }

    hooked := make(chan struct{})
    logger.hook = func() {
        defer close(hooked)

        clock.Store(int64(2 * time.Minute))
        _, _ = splitter.Reader(testRuntime())
    }

    if _, readerErr := splitter.Reader(testRuntime()); nil != readerErr {
        t.Fatalf("expected the primary served in place of the replica, got: %v", readerErr)
    }

    select {
    case <-hooked:
    case <-time.After(2 * time.Second):
        t.Fatal("the failed dial wrote no journal record")
    }
    waitForReplicaDials(splitter)

    clock.Store(int64(10 * time.Minute))
    if _, readerErr := readSettled(splitter, testRuntime()); nil != readerErr {
        t.Fatalf("expected the primary served in place of the replica, got: %v", readerErr)
    }

    splitter.unreachableMutex.Lock()
    remembered := splitter.unreachableReplicas["replica"]
    splitter.unreachableMutex.Unlock()

    if true == remembered.probing {
        t.Fatal("expected no reservation left once every dial ended")
    }

    if opened := replica.opens.Load(); 3 > opened {
        t.Fatalf("expected the lapsed intervals to dial the replica again, got %d dials", opened)
    }
}

func TestIsConnectionFailure_ReturnsOnACyclicChain(t *testing.T) {
    assertReturnsOnACyclicChain(t, func() {
        if true == isConnectionFailure(newCyclicChainError(), nil) {
            t.Error("expected a cyclic error read as no connection failure")
        }
    })
}

type panickingProbeProvider struct {
    healthProvider
    probePanics atomic.Bool
}

func (instance *panickingProbeProvider) ProbeConnection(ctx context.Context, database *bun.DB) error {
    if true == instance.probePanics.Load() {
        panic("probe")
    }

    return instance.healthProvider.ProbeConnection(ctx, database)
}

func TestReadWriteSplitter_AProbeThatPanicsIsAFailedProbe(t *testing.T) {
    for _, testCase := range []struct {
        name                string
        healthProbeDisabled bool
    }{
        {name: "the health probe", healthProbeDisabled: false},
        {name: "the ping a failed query asks for", healthProbeDisabled: true},
    } {
        t.Run(testCase.name, func(t *testing.T) {
            provider := &panickingProbeProvider{healthProvider: healthProvider{state: &healthDriverState{}}}
            provider.probePanics.Store(true)
            logger := &capturingDiagnosticLogger{}
            registry := newHealthRegistry(t, provider, logger)
            splitter := NewReadWriteSplitter(registry, "primary", ReadWriteSplitterConfig{ReplicaNames: []string{"replica"}, ReplicaRetryInterval: bound.Of(5 * time.Millisecond), HealthProbeDisabled: testCase.healthProbeDisabled, QueryFailureWatchDisabled: true})
            database := mustReplicaOpen(t, splitter, registry)

            ping := func() {
                if true == testCase.healthProbeDisabled {
                    splitter.verifyReplica("replica", database)
                }
            }

            ping()
            eventually(t, "the panicked probe marking the replica", func() bool {
                return 1 == countRecords(logger, loggingcontract.LevelWarning, warningServedByPrimary)
            })

            provider.probePanics.Store(false)
            eventually(t, "a later probe forgetting the replica", func() bool {
                ping()

                return 1 == countRecords(logger, loggingcontract.LevelInfo, infoReachableAgain)
            })
        })
    }
}

type panickingSplitLogger struct {
    fakeLogger
    records atomic.Int64
}

func (instance *panickingSplitLogger) Info(message string, context loggingcontract.Context) {
    instance.records.Add(1)
    panic("logger")
}

func (instance *panickingSplitLogger) Warning(message string, context loggingcontract.Context) {
    instance.records.Add(1)
    panic("logger")
}

func (instance *panickingSplitLogger) Error(message string, context loggingcontract.Context) {
    instance.records.Add(1)
    panic("logger")
}

func TestReadWriteSplitter_ALoggerThatPanicsEndsNeitherTheProbeNorTheDial(t *testing.T) {
    state := &healthDriverState{}
    probeLogger := &panickingSplitLogger{}
    registry := newHealthRegistry(t, &healthProvider{state: state}, probeLogger)
    splitter := NewReadWriteSplitter(registry, "primary", ReadWriteSplitterConfig{ReplicaNames: []string{"replica"}, ReplicaRetryInterval: bound.Of(5 * time.Millisecond), QueryFailureWatchDisabled: true})
    _ = mustReplicaOpen(t, splitter, registry)

    state.setPing(errors.New("connection refused"), false)
    eventually(t, "the probe marking the replica", func() bool {
        return 1 == probeLogger.records.Load() && true == splitter.isRememberedUnreachable("replica")
    })

    state.setPing(nil, false)
    eventually(t, "the probe forgetting the replica", func() bool {
        return 2 == probeLogger.records.Load() && false == splitter.isRememberedUnreachable("replica")
    })

    dialLogger := &panickingSplitLogger{}
    dialSplitter := NewReadWriteSplitter(newHealthRegistry(t, &panickingHealthProvider{}, dialLogger), "primary", ReadWriteSplitterConfig{ReplicaNames: []string{"replica"}, ReplicaRetryInterval: bound.Of(time.Minute), HealthProbeDisabled: true, QueryFailureWatchDisabled: true})
    if _, readerErr := readSettled(dialSplitter, testRuntime()); nil != readerErr {
        t.Fatalf("expected the primary served while the replica was dialled, got %v", readerErr)
    }

    if _, readerErr := dialSplitter.Reader(testRuntime()); nil == readerErr || false == strings.Contains(readerErr.Error(), "panicked") {
        t.Fatalf("expected the panicked dial remembered as a refusal, got %v", readerErr)
    }

    if 1 != dialLogger.records.Load() {
        t.Fatalf("expected the refusal journaled once, got %d", dialLogger.records.Load())
    }
}

func TestReadWriteSplitter_ALoggerThatPanicsOnTheRecoveredReplicaDoesNotRefuseIt(t *testing.T) {
    registry := newHealthRegistry(t, &healthProvider{state: &healthDriverState{}}, &panickingSplitLogger{})
    splitter := NewReadWriteSplitter(registry, "primary", ReadWriteSplitterConfig{ReplicaNames: []string{"replica"}, ReplicaRetryInterval: bound.Of(time.Minute), HealthProbeDisabled: true, QueryFailureWatchDisabled: true})

    now := time.Date(2026, 12, 2, 23, 0, 0, 0, time.UTC)
    splitter.now = func() time.Time { return now }
    splitter.rememberUnreachable("replica", MarkDatabaseUnreachable(errors.New("down")), false)
    now = now.Add(time.Minute)

    if _, readerErr := readSettled(splitter, testRuntime()); nil != readerErr {
        t.Fatalf("expected the primary served while the reserved dial ran, got %v", readerErr)
    }

    replica := mustOpened(t, registry, "replica")
    if read, readerErr := splitter.Reader(testRuntime()); nil != readerErr || replica != read {
        t.Fatalf("expected the reopened replica read, got %v", readerErr)
    }
}
