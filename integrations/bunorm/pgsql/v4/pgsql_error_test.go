package pgsql

import (
    "errors"
    "fmt"
    "testing"
    "time"

    "github.com/precision-soft/melody/v4/exception"
)

/* pgdriver exports no constructor for its error type, so the fake goes through the interface production matches */
type fakeSqlStateError struct {
    sqlState string
}

func (instance *fakeSqlStateError) Error() string {
    return fmt.Sprintf("ERROR: fake (SQLSTATE=%s)", instance.sqlState)
}

func (instance *fakeSqlStateError) Field(field byte) string {
    if 'C' == field {
        return instance.sqlState
    }

    return ""
}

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
            name:        "typed sqlstate 23505 is a duplicate key",
            inputErr:    &fakeSqlStateError{sqlState: "23505"},
            isDuplicate: true,
        },
        {
            name:        "typed sqlstate 23505 wrapped in a plain error is a duplicate key",
            inputErr:    fmt.Errorf("insert widget: %w", &fakeSqlStateError{sqlState: "23505"}),
            isDuplicate: true,
        },
        {
            /* the exception wrapper's message never renders its cause, so only the typed match sees through it */
            name:        "typed sqlstate 23505 wrapped in an exception is a duplicate key",
            inputErr:    exception.NewError("insert widget failed", nil, &fakeSqlStateError{sqlState: "23505"}),
            isDuplicate: true,
        },
        {
            name:        "typed syntax error is not a duplicate key",
            inputErr:    &fakeSqlStateError{sqlState: "42601"},
            isDuplicate: false,
        },
        {
            name:        "untyped message containing the digits is not a duplicate key",
            inputErr:    errors.New("ERROR: value (1235051) violates check constraint \"widget_check\""),
            isDuplicate: false,
        },
        {
            name:        "untyped duplicate key message is not a duplicate key",
            inputErr:    errors.New("pq: duplicate key value violates unique constraint"),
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

type fakeSqlStateReporter struct {
    sqlState string
}

func (instance *fakeSqlStateReporter) Error() string {
    return fmt.Sprintf("ERROR: fake (SQLSTATE %s)", instance.sqlState)
}

func (instance *fakeSqlStateReporter) SQLState() string {
    return instance.sqlState
}

func TestIsDuplicateKey_ReadsTheSqlStateTheOtherDriversReport(t *testing.T) {
    if false == IsDuplicateKey(&fakeSqlStateReporter{sqlState: "23505"}) {
        t.Fatal("expected a SQLState() 23505 to be a duplicate key")
    }

    if false == IsDuplicateKey(exception.NewError("insert widget failed", nil, &fakeSqlStateReporter{sqlState: "23505"})) {
        t.Fatal("expected the wrapped SQLState() 23505 to be a duplicate key")
    }

    if true == IsDuplicateKey(&fakeSqlStateReporter{sqlState: "42601"}) {
        t.Fatal("expected a SQLState() syntax error not to be a duplicate key")
    }
}

type cyclicChainError struct {
    next error
}

func (instance *cyclicChainError) Error() string {
    return "cyclic link"
}

func (instance *cyclicChainError) Unwrap() error {
    return instance.next
}

func newCyclicChainError() *cyclicChainError {
    first := &cyclicChainError{}
    first.next = &cyclicChainError{next: first}

    return first
}

func assertReturnsOnACyclicChain(t *testing.T, callback func()) {
    t.Helper()

    done := make(chan struct{})
    go func() {
        defer close(done)
        callback()
    }()

    select {
    case <-done:
    case <-time.After(5 * time.Second):
        t.Fatal("expected the call to return on an error chain that reaches itself")
    }
}

func TestIsDuplicateKey_ReturnsOnACyclicChain(t *testing.T) {
    assertReturnsOnACyclicChain(t, func() {
        if true == IsDuplicateKey(newCyclicChainError()) {
            t.Error("expected a chain without a state to read as another failure")
        }
    })
}

func TestProvider_IsConnectionFailureReadsTheSessionEndingStates(t *testing.T) {
    provider := &Provider{}

    for sqlState, expected := range map[string]bool{
        "08006": true,
        "08001": true,
        "57P01": true,
        "57P02": true,
        "57P03": true,
        "57014": false,
        "23505": false,
        "0800":  false,
        "":      false,
    } {
        if expected != provider.IsConnectionFailure(fmt.Errorf("query: %w", &fakeSqlStateError{sqlState: sqlState})) {
            t.Fatalf("%q: expected %v", sqlState, expected)
        }
    }

    if true == provider.IsConnectionFailure(errors.New("08006")) {
        t.Fatalf("expected a message carrying the digits read as no state")
    }
}
