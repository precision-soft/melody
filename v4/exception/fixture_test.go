package exception

import (
    "testing"
    "time"
)

func assertPanicsWithEmergency(t *testing.T, expectedMessage string, callback func()) {
    t.Helper()

    defer func() {
        recoveredValue := recover()
        if nil == recoveredValue {
            t.Fatalf("expected a panic")
        }

        recoveredError, ok := recoveredValue.(*Error)
        if false == ok || nil == recoveredError {
            t.Fatalf("expected the panic to carry an *Error, got %v", recoveredValue)
        }

        if expectedMessage != recoveredError.Message() {
            t.Fatalf("expected message %q, got %q", expectedMessage, recoveredError.Message())
        }
    }()

    callback()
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

func newCyclicChainError() *cyclicChainError {
    first := &cyclicChainError{}
    first.next = &cyclicChainError{next: first}

    return first
}

type nilProviderWrapper struct {
}

func (instance *nilProviderWrapper) Error() string {
    return "wrapper"
}

func (instance *nilProviderWrapper) Unwrap() error {
    return (*HttpException)(nil)
}

type panickingAsError struct{}

type panickingUnwrapError struct{}

type cyclicChainError struct {
    next error
}

func (instance *cyclicChainError) Error() string {
    return "cyclic link"
}

func (instance *cyclicChainError) Unwrap() error {
    return instance.next
}
