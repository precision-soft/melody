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
    "time"

    driver "github.com/go-sql-driver/mysql"
)

func TestIsDuplicateKey(t *testing.T) {
    testCases := []struct {
        name        string
        inputErr    error
        isDuplicate bool
    }{
        {
            name:        "nil error is not a duplicate key",
            inputErr:    nil,
            isDuplicate: false,
        },
        {
            name:        "mysql error 1062 is a duplicate key",
            inputErr:    &driver.MySQLError{Number: 1062, Message: "Duplicate entry 'a' for key 'PRIMARY'"},
            isDuplicate: true,
        },
        {
            name:        "wrapped mysql error 1062 is a duplicate key",
            inputErr:    fmt.Errorf("insert widget: %w", &driver.MySQLError{Number: 1062, Message: "Duplicate entry"}),
            isDuplicate: true,
        },
        {
            name:        "mysql error with another number is not a duplicate key",
            inputErr:    &driver.MySQLError{Number: 1064, Message: "You have an error in your SQL syntax"},
            isDuplicate: false,
        },
        {
            name:        "plain error mentioning 1062 is not a duplicate key",
            inputErr:    errors.New("Error 1062: Duplicate entry"),
            isDuplicate: false,
        },
    }

    for _, testCase := range testCases {
        t.Run(testCase.name, func(t *testing.T) {
            if testCase.isDuplicate != IsDuplicateKey(testCase.inputErr) {
                t.Fatalf("expected IsDuplicateKey=%v for %v", testCase.isDuplicate, testCase.inputErr)
            }
        })
    }
}

func TestIsDuplicateKey_ReturnsOnACyclicChain(t *testing.T) {
    assertReturnsOnACyclicChain(t, func() {
        if true == IsDuplicateKey(newCyclicChainError()) {
            t.Error("expected a chain without a server error to read as another failure")
        }
    })
}

func TestProvider_IsConnectionFailureReadsTheInvalidConnectionAndAServerShuttingDown(t *testing.T) {
    provider := &Provider{}

    if false == provider.IsConnectionFailure(fmt.Errorf("query: %w", driver.ErrInvalidConn)) {
        t.Fatalf("expected the invalid connection read as a connection failure")
    }

    if false == provider.IsConnectionFailure(fmt.Errorf("query: %w", &driver.MySQLError{Number: 1053, Message: "Server shutdown in progress"})) {
        t.Fatalf("expected a server shutting down read as a connection failure")
    }

    for _, other := range []error{&driver.MySQLError{Number: 1062}, &driver.MySQLError{Number: 3024}, errors.New("invalid connection")} {
        if true == provider.IsConnectionFailure(other) {
            t.Fatalf("expected %v read as no connection failure", other)
        }
    }
}

func TestProvider_IsConnectionFailureReturnsOnACyclicChain(t *testing.T) {
    answered := make(chan bool, 1)
    go func() { answered <- (&Provider{}).IsConnectionFailure(newCyclicChainError()) }()

    select {
    case isFailure := <-answered:
        if true == isFailure {
            t.Fatal("expected a cyclic application error read as no connection failure")
        }
    case <-time.After(5 * time.Second):
        t.Fatal("expected the classifier to return on an error chain that reaches itself")
    }
}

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
