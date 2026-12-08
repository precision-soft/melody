package mysql

import (
    "fmt"
    "sync"

    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/exception"
    "github.com/uptrace/bun"
)

/* memoized on success only; concurrent acquires share one resolution, a refusal included */
type databaseSource struct {
    mutex           sync.Mutex
    database        *bun.DB
    databaseFactory func(runtimeInstance containercontract.Runtime) (*bun.DB, error)
    inFlight        *databaseResolution
}

type databaseResolution struct {
    done     chan struct{}
    database *bun.DB
    err      error

    /* leaderLeft marks a failure the opening acquire's own context caused, which a waiter whose context is alive does not take for its own */
    leaderLeft bool

    /* the acquires that joined this open, counted under the source's lock as each joins */
    waiters int
}

func (instance *databaseSource) resolve(runtimeInstance containercontract.Runtime) (*bun.DB, error) {
    instance.mutex.Lock()
    if nil != instance.database {
        database := instance.database
        instance.mutex.Unlock()

        return database, nil
    }

    resolution := instance.inFlight
    if nil != resolution {
        resolution.waiters = resolution.waiters + 1
        instance.mutex.Unlock()

        database, retry, awaitErr := instance.awaitResolution(runtimeInstance, resolution)
        if true == retry {
            return instance.resolve(runtimeInstance)
        }

        return database, awaitErr
    }

    resolution = &databaseResolution{done: make(chan struct{})}
    instance.inFlight = resolution
    instance.mutex.Unlock()

    return instance.runResolution(runtimeInstance, resolution)
}

func (instance *databaseSource) runResolution(runtimeInstance containercontract.Runtime, resolution *databaseResolution) (*bun.DB, error) {
    finished := false

    /* a panicking factory still releases the acquirers waiting on it, handing them the panic value as the cause; the panic travels on */
    defer func() {
        if true == finished {
            return
        }

        recoveredValue := recover()

        /* nil is a factory that left through runtime.Goexit, since a panic(nil) recovers a PanicNilError: the goroutine keeps on leaving, nothing re-raised */
        if nil == recoveredValue {
            instance.finishResolution(resolution, false, nil, exception.NewError("mysql lock database factory left its goroutine without returning", map[string]any{"field": "ModuleConfig.DatabaseFactory"}, nil))

            return
        }

        instance.finishResolution(resolution, false, nil, exception.NewError("mysql lock database factory panicked", map[string]any{"field": "ModuleConfig.DatabaseFactory", "panic": fmt.Sprintf("%v", recoveredValue)}, exception.PanicCause(recoveredValue)))

        panic(recoveredValue)
    }()

    database, databaseErr := instance.open(runtimeInstance)
    finished = true
    instance.finishResolution(resolution, nil != databaseErr && nil != runtimeInstance.Context().Err(), database, databaseErr)

    return database, databaseErr
}

func (instance *databaseSource) finishResolution(resolution *databaseResolution, leaderLeft bool, database *bun.DB, databaseErr error) {
    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    if nil == databaseErr {
        instance.database = database
    }

    resolution.database = database
    resolution.err = databaseErr
    resolution.leaderLeft = leaderLeft
    instance.inFlight = nil
    close(resolution.done)
}

func (instance *databaseSource) awaitResolution(runtimeInstance containercontract.Runtime, resolution *databaseResolution) (*bun.DB, bool, error) {
    ctx := runtimeInstance.Context()

    select {
    case <-resolution.done:
        if true == resolution.leaderLeft && nil == ctx.Err() {
            return nil, true, nil
        }

        return resolution.database, false, resolution.err
    case <-ctx.Done():
        return nil, false, exception.NewError(
            "mysql lock database resolution left by the caller's context while another acquire opens it",
            map[string]any{"field": "ModuleConfig.DatabaseFactory"},
            ctx.Err(),
        )
    }
}

func (instance *databaseSource) open(runtimeInstance containercontract.Runtime) (*bun.DB, error) {
    database, databaseErr := instance.databaseFactory(runtimeInstance)
    if nil != databaseErr {
        return nil, exception.NewError("mysql lock database factory failed", map[string]any{"field": "ModuleConfig.DatabaseFactory"}, databaseErr)
    }

    if nil == database {
        return nil, exception.NewError("mysql lock database factory answered no database", map[string]any{"field": "ModuleConfig.DatabaseFactory"}, nil)
    }

    return database, nil
}
