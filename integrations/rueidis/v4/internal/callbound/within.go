package callbound

import (
    "context"
    "fmt"
    "maps"
    "net"
    "os"
    "sync/atomic"

    "github.com/precision-soft/melody/integrations/rueidis/v4/internal/storefailure"
    "github.com/precision-soft/melody/v4/exception"
)

const (
    stateRunning int32 = iota
    stateReturned
    stateAbandoned
)

/* sharedDialAttempts bounds how often one call is run while other callers' ended dials keep failing it */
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
    call = pastAnotherCallersDial(callContext, call)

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

/* pastAnotherCallersDial runs call again when the context another caller dialed under ended it: the client dials a pipeline connection under the first caller's context and hands that dial's failure to every caller waiting for it, none of whose commands was sent */
func pastAnotherCallersDial[T any](callContext context.Context, call func() (T, error)) func() (T, error) {
    return func() (T, error) {
        for attempt := 1; ; attempt++ {
            value, callErr := call()
            if sharedDialAttempts == attempt || false == endedByADialsContext(callErr) || nil != callContext.Err() {
                return value, callErr
            }
        }
    }
}

/* endedByADialsContext answers a cancellation, or a deadline that passed while the connection was dialed; a deadline outside a dial is left alone, since the client answers a command it already sent with the same bare error. The dial answers os.ErrDeadlineExceeded when the socket's timer fires before the context's. The dialer's own timeout reads the same and is run again too. */
func endedByADialsContext(callErr error) bool {
    if true == exception.ChainIs(callErr, context.Canceled) {
        return true
    }

    var networkErr *net.OpError

    if false == exception.ChainAs(callErr, &networkErr) || "dial" != networkErr.Op {
        return false
    }

    return true == exception.ChainIs(networkErr, context.DeadlineExceeded) || true == exception.ChainIs(networkErr, os.ErrDeadlineExceeded)
}

/* WithinKeys is Within for a call over several keys, which answers one error per failed key; only the keys another caller's dial failed are run again, since the others may have been written. The error is the context's end alone. */
func WithinKeys(callContext context.Context, keys []string, call func(keys []string) map[string]error) (map[string]error, error) {
    return Within(callContext, func() (map[string]error, error) {
        keyErrors := call(keys)
        for attempt := 1; sharedDialAttempts > attempt && nil == callContext.Err(); attempt++ {
            undialedKeys := keysUndialed(keys, keyErrors)
            if 0 == len(undialedKeys) {
                break
            }

            for _, key := range undialedKeys {
                delete(keyErrors, key)
            }

            maps.Copy(keyErrors, call(undialedKeys))
        }

        return keyErrors, nil
    })
}

func keysUndialed(keys []string, keyErrors map[string]error) []string {
    undialedKeys := make([]string, 0)
    for _, key := range keys {
        if true == endedByADialsContext(keyErrors[key]) {
            undialedKeys = append(undialedKeys, key)
        }
    }

    return undialedKeys
}

/* abandonedErr answers the context's cause, joined with the context's error when the cause does not unwrap to it, so errors.Is matches both the cause and context.Canceled or context.DeadlineExceeded */
func abandonedErr(callContext context.Context) error {
    contextErr := callContext.Err()
    cause := context.Cause(callContext)
    if nil == cause || true == exception.ChainIs(cause, contextErr) {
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
                storefailure.NewCallPanic(exception.PanicCause(recoveredValue)),
            )
        }
    }()

    return call()
}
