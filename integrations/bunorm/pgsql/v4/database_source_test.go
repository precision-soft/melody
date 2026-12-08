package pgsql

import (
    "context"
    "errors"
    goruntime "runtime"
    "strings"
    "sync/atomic"
    "testing"
    "time"

    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/exception"
    "github.com/uptrace/bun"
)

func TestDatabaseSource_AFactoryAnsweringNoDatabaseIsRefusedNamingTheFieldAndTriedAgain(t *testing.T) {
    calls := 0
    source := &databaseSource{databaseFactory: func(runtimeInstance containercontract.Runtime) (*bun.DB, error) {
        calls++
        if 1 == calls {
            return nil, nil
        }

        return newUndialedDatabase(), nil
    }}

    if _, resolveErr := source.resolve(testRuntime()); nil == resolveErr || "ModuleConfig.DatabaseFactory" != exception.LogContext(resolveErr, exception.LogContextOptions{})["field"] {
        t.Fatalf("expected the empty answer refused naming the field, got %v", resolveErr)
    }

    first, firstErr := source.resolve(testRuntime())
    second, secondErr := source.resolve(testRuntime())
    if nil != firstErr || nil != secondErr || first != second || 2 != calls {
        t.Fatalf("expected the success memoized after the refusal, got %v %v and %d calls", firstErr, secondErr, calls)
    }
}

func TestDatabaseSource_AnAcquireWaitingOnAnotherOpenLeavesWithItsOwnContextAndTheOpenRunsOnce(t *testing.T) {
    var calls atomic.Int32
    release := make(chan struct{})
    entered := make(chan struct{})
    source := &databaseSource{databaseFactory: func(runtimeInstance containercontract.Runtime) (*bun.DB, error) {
        calls.Add(1)
        close(entered)
        <-release

        return nil, errors.New("the database is down")
    }}

    leaderDone := make(chan error, 1)
    go func() {
        _, leaderErr := source.resolve(testRuntime())
        leaderDone <- leaderErr
    }()
    <-entered

    waiterContext, cancelWaiter := context.WithTimeout(context.Background(), 50*time.Millisecond)
    defer cancelWaiter()

    started := time.Now()
    if _, waiterErr := source.resolve(testRuntimeUnder(waiterContext)); false == errors.Is(waiterErr, context.DeadlineExceeded) {
        t.Fatalf("expected the waiter to leave with its own context, got %v", waiterErr)
    }

    if elapsed := time.Since(started); time.Second < elapsed {
        t.Fatalf("expected the waiter to leave at its deadline, took %s", elapsed)
    }

    sharedDone := make(chan error, 1)
    go func() {
        _, sharedErr := source.resolve(testRuntime())
        sharedDone <- sharedErr
    }()

    awaitDatabaseSourceWaiters(t, source, 2)
    close(release)

    if leaderErr := <-leaderDone; nil == leaderErr {
        t.Fatal("expected the leader's open refused")
    }

    if sharedErr := <-sharedDone; nil == sharedErr {
        t.Fatal("expected the waiter to share the refusal")
    }

    if 1 != calls.Load() {
        t.Fatalf("expected one open for the acquires that met it, got %d", calls.Load())
    }

    source.databaseFactory = func(runtimeInstance containercontract.Runtime) (*bun.DB, error) {
        calls.Add(1)

        return newUndialedDatabase(), nil
    }

    if _, retryErr := source.resolve(testRuntime()); nil != retryErr || 2 != calls.Load() {
        t.Fatalf("expected the refusal not memoized and the next acquire to open again, got %v and %d calls", retryErr, calls.Load())
    }
}

func TestDatabaseSource_AWaiterDoesNotTakeTheCancellationOfTheAcquireThatOpenedForItsOwn(t *testing.T) {
    var calls atomic.Int32
    entered := make(chan struct{})
    source := &databaseSource{databaseFactory: func(runtimeInstance containercontract.Runtime) (*bun.DB, error) {
        if 1 == calls.Add(1) {
            close(entered)
            <-runtimeInstance.Context().Done()

            return nil, runtimeInstance.Context().Err()
        }

        return newUndialedDatabase(), nil
    }}

    leaderContext, cancelLeader := context.WithCancel(context.Background())
    leaderDone := make(chan error, 1)
    go func() {
        _, leaderErr := source.resolve(testRuntimeUnder(leaderContext))
        leaderDone <- leaderErr
    }()
    <-entered

    waiterDone := make(chan error, 1)
    go func() {
        _, waiterErr := source.resolve(testRuntime())
        waiterDone <- waiterErr
    }()

    awaitDatabaseSourceWaiters(t, source, 1)
    cancelLeader()

    if leaderErr := <-leaderDone; false == errors.Is(leaderErr, context.Canceled) {
        t.Fatalf("expected the leader to end with its cancellation, got %v", leaderErr)
    }

    if waiterErr := <-waiterDone; nil != waiterErr || 2 != calls.Load() {
        t.Fatalf("expected the waiter to open again under its own context, got %v and %d calls", waiterErr, calls.Load())
    }
}

/* awaitDatabaseSourceWaiters waits until the open in flight counts the waiters, so the release follows them and no late acquire becomes a second leader */
func awaitDatabaseSourceWaiters(t *testing.T, source *databaseSource, waiters int) {
    t.Helper()

    deadline := time.Now().Add(5 * time.Second)
    for {
        source.mutex.Lock()
        joined := 0
        if nil != source.inFlight {
            joined = source.inFlight.waiters
        }
        source.mutex.Unlock()

        if waiters <= joined {
            return
        }

        if true == time.Now().After(deadline) {
            t.Fatalf("expected %d acquires waiting on the open, %d joined", waiters, joined)
        }

        time.Sleep(time.Millisecond)
    }
}

func TestDatabaseSource_AWaiterOfAPanickingFactoryReceivesThePanicValueAsTheCause(t *testing.T) {
    driverPanic := errors.New("the driver blew up")
    release := make(chan struct{})
    entered := make(chan struct{})
    source := &databaseSource{databaseFactory: func(runtimeInstance containercontract.Runtime) (*bun.DB, error) {
        close(entered)
        <-release

        panic(driverPanic)
    }}

    leaderPanic := make(chan any, 1)
    go func() {
        defer func() {
            leaderPanic <- recover()
        }()

        _, _ = source.resolve(testRuntime())
    }()
    <-entered

    waiterDone := make(chan error, 1)
    go func() {
        _, waiterErr := source.resolve(testRuntime())
        waiterDone <- waiterErr
    }()

    awaitDatabaseSourceWaiters(t, source, 1)
    close(release)

    if recovered := <-leaderPanic; driverPanic != recovered {
        t.Fatalf("expected the panic to travel on to the opening acquire, got %v", recovered)
    }

    waiterErr := <-waiterDone
    if nil == waiterErr || "the driver blew up" != exception.FromError(waiterErr).Context()["panic"] || false == errors.Is(waiterErr, driverPanic) {
        t.Fatalf("expected the waiter's refusal to carry the panic value, got %v", waiterErr)
    }
}

func TestDatabaseSource_AWaiterOfAFactoryLeavingThroughGoexitIsRefusedWithoutAPanic(t *testing.T) {
    release := make(chan struct{})
    entered := make(chan struct{})
    source := &databaseSource{databaseFactory: func(runtimeInstance containercontract.Runtime) (*bun.DB, error) {
        close(entered)
        <-release

        goruntime.Goexit()

        return nil, nil
    }}

    leaderPanic := make(chan any, 1)
    go func() {
        defer func() {
            leaderPanic <- recover()
        }()

        _, _ = source.resolve(testRuntime())
    }()
    <-entered

    waiterDone := make(chan error, 1)
    go func() {
        _, waiterErr := source.resolve(testRuntime())
        waiterDone <- waiterErr
    }()

    awaitDatabaseSourceWaiters(t, source, 1)
    close(release)

    if recovered := <-leaderPanic; nil != recovered {
        t.Fatalf("expected the goroutine to leave without a panic, got %v", recovered)
    }

    waiterErr := <-waiterDone
    if nil == waiterErr || false == strings.Contains(waiterErr.Error(), "left its goroutine without returning") {
        t.Fatalf("expected the waiter refused naming the factory that left, got %v", waiterErr)
    }
}
