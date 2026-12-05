package mysql

import (
    "sync"

    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/exception"
    "github.com/uptrace/bun"
)

/* databaseSource answers the locker's database: the prebuilt one, or the factory's, resolved under the runtime of the first acquire and memoized on success, so a refused open is tried again by the next acquire */
type databaseSource struct {
    mutex           sync.Mutex
    database        *bun.DB
    databaseFactory func(runtimeInstance containercontract.Runtime) (*bun.DB, error)
}

func (instance *databaseSource) resolve(runtimeInstance containercontract.Runtime) (*bun.DB, error) {
    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    if nil != instance.database {
        return instance.database, nil
    }

    database, databaseErr := instance.databaseFactory(runtimeInstance)
    if nil != databaseErr {
        return nil, exception.NewError("mysql lock database factory failed", map[string]any{"field": "ModuleConfig.DatabaseFactory"}, databaseErr)
    }

    if nil == database {
        return nil, exception.NewError("mysql lock database factory answered no database", map[string]any{"field": "ModuleConfig.DatabaseFactory"}, nil)
    }

    instance.database = database

    return database, nil
}
