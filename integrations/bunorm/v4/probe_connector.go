package bunorm

import (
    "context"
    "database/sql"
    "database/sql/driver"
    "runtime"
    "sync"
    "weak"

    "github.com/uptrace/bun"

    "github.com/precision-soft/melody/v4/exception"
)

/* ProbeConnectors keeps each pool's connector for a probe outside the pool; the zero value is ready, an entry drops with its pool. */
type ProbeConnectors struct {
    connectors sync.Map
}

func (instance *ProbeConnectors) Remember(database *sql.DB, connector driver.Connector) {
    key := weak.Make(database)
    instance.connectors.Store(key, connector)

    runtime.AddCleanup(database, func(key weak.Pointer[sql.DB]) {
        instance.connectors.Delete(key)
    }, key)
}

/* Probe dials, pings and closes one connection over the pool's connector under ctx; an unknown pool answers ErrProbeConnectorNotFound. */
func (instance *ProbeConnectors) Probe(ctx context.Context, database *bun.DB) error {
    stored, isStored := instance.connectors.Load(weak.Make(database.DB))
    if false == isStored {
        return ErrProbeConnectorNotFound
    }

    connection, connectErr := stored.(driver.Connector).Connect(ctx)
    if nil != connectErr {
        return exception.NewError("probe connection dial failed", nil, connectErr)
    }
    defer connection.Close()

    if pinger, isPinger := connection.(driver.Pinger); true == isPinger {
        if pingErr := pinger.Ping(ctx); nil != pingErr {
            return exception.NewError("probe connection ping failed", nil, pingErr)
        }
    }

    return nil
}
