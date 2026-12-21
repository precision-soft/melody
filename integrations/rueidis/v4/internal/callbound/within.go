package callbound

import (
    "context"
    "errors"
    "fmt"
    "sync/atomic"

    "github.com/precision-soft/melody/v4/exception"
)

const (
    stateRunning int32 = iota
    stateReturned
    stateAbandoned
)

/* sharedDialAttempts bounds how often one call is run while other callers' cancelled dials keep failing it */
const sharedDialAttempts = 4

type outcome[T any] struct {
    value T
    err   error
}

/* Within runs call on its own goroutine and answers the context's end when that comes first; the call left behind ends within the client's own bounds. */
func Within[T any](callContext context.Context, call func() (T, error)) (T, error) {
    return WithinThen(callContext, call, nil)
}

/* WithinThen is Within that runs afterAbandon on the call's goroutine once a call the caller stopped waiting for has returned, so a side effect it may still land can be undone after it. */
func WithinThen[T any](callContext context.Context, call func() (T, error), afterAbandon func()) (T, error) {
    call = pastAnotherCallersCancellation(callContext, call)

    if nil == callContext.Done() {
        return call()
    }

    outcomes := make(chan outcome[T], 1)
    state := &atomic.Int32{}

    go func() {
        value, callErr := recovered(call)
        returned := state.CompareAndSwap(stateRunning, stateReturned)
        outcomes <- outcome[T]{value: value, err: callErr}

        if true == returned || nil == afterAbandon {
            return
        }

        _, _ = recovered(func() (struct{}, error) {
            afterAbandon()

            return struct{}{}, nil
        })
    }()

    select {
    case result := <-outcomes:
        return result.value, result.err
    case <-callContext.Done():
    }

    /* a call that returned in the same instant as the context's end is answered as itself */
    if false == state.CompareAndSwap(stateRunning, stateAbandoned) {
        result := <-outcomes

        return result.value, result.err
    }

    var zero T

    return zero, abandonedErr(callContext)
}

/* pastAnotherCallersCancellation runs call again when it answers a cancellation its own context did not have: the client dials a pipeline connection under the first caller's context and hands that dial's failure to every caller waiting for it, none of whose commands was sent */
func pastAnotherCallersCancellation[T any](callContext context.Context, call func() (T, error)) func() (T, error) {
    return func() (T, error) {
        for attempt := 1; ; attempt++ {
            value, callErr := call()
            if sharedDialAttempts == attempt || false == errors.Is(callErr, context.Canceled) || nil != callContext.Err() {
                return value, callErr
            }
        }
    }
}

/* CanceledAmong answers a cancellation found among the errors of a call over several keys, nil when none is, so the call can answer it as its own error. */
func CanceledAmong(keyErrors map[string]error) error {
    for _, keyErr := range keyErrors {
        if true == errors.Is(keyErr, context.Canceled) {
            return keyErr
        }
    }

    return nil
}

/* abandonedErr answers the context's cause, joined with the context's error when the cause does not unwrap to it, so errors.Is matches both the cause and context.Canceled or context.DeadlineExceeded */
func abandonedErr(callContext context.Context) error {
    contextErr := callContext.Err()
    cause := context.Cause(callContext)
    if nil == cause || true == errors.Is(cause, contextErr) {
        if nil == cause {
            return contextErr
        }

        return cause
    }

    return fmt.Errorf("%w: %w", contextErr, cause)
}

/* recovered answers a panic of call as its error, since the call runs past the caller's own containment */
func recovered[T any](call func() (T, error)) (value T, callErr error) {
    defer func() {
        if recoveredValue := recover(); nil != recoveredValue {
            var zero T
            value = zero
            callErr = exception.NewError(
                "redis call panicked",
                map[string]any{"panicValue": fmt.Sprintf("%v", recoveredValue)},
                exception.PanicCause(recoveredValue),
            )
        }
    }()

    return call()
}
