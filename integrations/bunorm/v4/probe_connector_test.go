package bunorm

import (
    "context"
    "database/sql"
    "errors"
    "testing"

    "github.com/uptrace/bun"
)

func TestProbeConnectors_ProbeDialsOutsideASaturatedPoolAndAnswersItsPing(t *testing.T) {
    state := &healthDriverState{}
    connector := &healthConnector{state: state}
    sqlDatabase := sql.OpenDB(connector)
    defer sqlDatabase.Close()

    sqlDatabase.SetMaxOpenConns(1)
    held, heldErr := sqlDatabase.Conn(context.Background())
    if nil != heldErr {
        t.Fatalf("conn: %v", heldErr)
    }
    defer held.Close()

    connectors := &ProbeConnectors{}
    connectors.Remember(sqlDatabase, connector)
    database := bun.NewDB(sqlDatabase, newCloseRaceDialect())

    if probeErr := connectors.Probe(context.Background(), database); nil != probeErr {
        t.Fatalf("expected the probe answered beside a saturated pool, got %v", probeErr)
    }

    pingErr := errors.New("server gone")
    state.setPing(pingErr, false)

    if probeErr := connectors.Probe(context.Background(), database); false == errors.Is(probeErr, pingErr) {
        t.Fatalf("expected the probe's ping failure answered, got %v", probeErr)
    }
}

func TestProbeConnectors_APoolNeverRememberedIsRefused(t *testing.T) {
    sqlDatabase := sql.OpenDB(&healthConnector{state: &healthDriverState{}})
    defer sqlDatabase.Close()

    probeErr := (&ProbeConnectors{}).Probe(context.Background(), bun.NewDB(sqlDatabase, newCloseRaceDialect()))
    if false == errors.Is(probeErr, ErrProbeConnectorNotFound) {
        t.Fatalf("expected ErrProbeConnectorNotFound, got %v", probeErr)
    }
}
