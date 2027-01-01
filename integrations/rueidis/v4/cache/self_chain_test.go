package cache

import (
    "context"
    "testing"
    "time"
)

type selfWrappingError struct{}

func (instance *selfWrappingError) Error() string { return "the store refused" }

func (instance *selfWrappingError) Unwrap() error { return instance }

func TestBackend_ARoundTripErrorWhoseChainReachesItselfIsAnswered(t *testing.T) {
    selfWrapping := &selfWrappingError{}

    answered := make(chan error, 1)
    go func() {
        answered <- (&Backend{}).namedRoundTripError(context.Background(), "get", selfWrapping)
    }()

    select {
    case namedErr := <-answered:
        if selfWrapping != namedErr {
            t.Fatalf("expected the error itself, got %v", namedErr)
        }
    case <-time.After(time.Second):
        t.Fatal("expected an answer on an error chain that reaches itself")
    }
}
