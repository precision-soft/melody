package pgsql

import (
    "context"
    "database/sql"
    sqldriver "database/sql/driver"
    "errors"
    "io"
    "net"
    "os"
    "testing"

    "github.com/uptrace/bun/driver/pgdriver"
)

/* readsAsConnectionFailure is the union a read/write splitter reads a failed query by: the shapes every driver shares and the provider's own */
func readsAsConnectionFailure(provider *Provider, failure error) bool {
    var networkErr net.Error

    return errors.Is(failure, sqldriver.ErrBadConn) || errors.Is(failure, io.EOF) || errors.Is(failure, io.ErrUnexpectedEOF) || errors.As(failure, &networkErr) || provider.IsConnectionFailure(failure)
}

func TestProvider_AQueryOnASessionTheServerTerminatedReadsAsAConnectionFailure(t *testing.T) {
    dsn := os.Getenv("POSTGRES_DSN")
    if "" == dsn {
        t.Skip("POSTGRES_DSN not set; skipping the pgsql connection failure test")
    }

    victim := sql.OpenDB(pgdriver.NewConnector(pgdriver.WithDSN(dsn)))
    defer victim.Close()

    killer := sql.OpenDB(pgdriver.NewConnector(pgdriver.WithDSN(dsn)))
    defer killer.Close()

    ctx := context.Background()

    connection, connectionErr := victim.Conn(ctx)
    if nil != connectionErr {
        t.Fatalf("conn: %v", connectionErr)
    }
    defer connection.Close()

    var backendPid int64
    if scanErr := connection.QueryRowContext(ctx, "SELECT pg_backend_pid()").Scan(&backendPid); nil != scanErr {
        t.Fatalf("backend pid: %v", scanErr)
    }

    if _, terminateErr := killer.ExecContext(ctx, "SELECT pg_terminate_backend($1)", backendPid); nil != terminateErr {
        t.Fatalf("terminate: %v", terminateErr)
    }

    _, queryErr := connection.ExecContext(ctx, "SELECT 1")
    if nil == queryErr {
        t.Fatalf("expected the query on the terminated session to fail")
    }

    if false == readsAsConnectionFailure(&Provider{}, queryErr) {
        t.Fatalf("expected the failure read as a connection failure, got %T %v", queryErr, queryErr)
    }
}
