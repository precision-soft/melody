package mysql

import (
    "context"
    "database/sql"
    sqldriver "database/sql/driver"
    "errors"
    "fmt"
    "io"
    "net"
    "os"
    "testing"

    _ "github.com/go-sql-driver/mysql"
)

/* readsAsConnectionFailure is the union a read/write splitter reads a failed query by: the shapes every driver shares and the provider's own */
func readsAsConnectionFailure(provider *Provider, failure error) bool {
    var networkErr net.Error

    return errors.Is(failure, sqldriver.ErrBadConn) || errors.Is(failure, io.EOF) || errors.Is(failure, io.ErrUnexpectedEOF) || errors.As(failure, &networkErr) || provider.IsConnectionFailure(failure)
}

func TestProvider_AQueryOnASessionTheServerKilledReadsAsAConnectionFailure(t *testing.T) {
    dsn := os.Getenv("MYSQL_DSN")
    if "" == dsn {
        t.Skip("MYSQL_DSN not set; skipping the mysql connection failure test")
    }

    victim, victimErr := sql.Open("mysql", dsn)
    if nil != victimErr {
        t.Fatalf("open: %v", victimErr)
    }
    defer victim.Close()

    killer, killerErr := sql.Open("mysql", dsn)
    if nil != killerErr {
        t.Fatalf("open: %v", killerErr)
    }
    defer killer.Close()

    ctx := context.Background()

    connection, connectionErr := victim.Conn(ctx)
    if nil != connectionErr {
        t.Fatalf("conn: %v", connectionErr)
    }
    defer connection.Close()

    var connectionId int64
    if scanErr := connection.QueryRowContext(ctx, "SELECT CONNECTION_ID()").Scan(&connectionId); nil != scanErr {
        t.Fatalf("connection id: %v", scanErr)
    }

    if _, killErr := killer.ExecContext(ctx, fmt.Sprintf("KILL CONNECTION %d", connectionId)); nil != killErr {
        t.Fatalf("kill: %v", killErr)
    }

    _, queryErr := connection.ExecContext(ctx, "SELECT 1")
    if nil == queryErr {
        t.Fatalf("expected the query on the killed session to fail")
    }

    if false == readsAsConnectionFailure(&Provider{}, queryErr) {
        t.Fatalf("expected the failure read as a connection failure, got %T %v", queryErr, queryErr)
    }
}
