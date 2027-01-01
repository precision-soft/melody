package cache

import (
    "context"
    "sync"
    "sync/atomic"
    "time"

    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/exception"
)

const rememberInFlightShardCount = 64

type rememberInFlightShard struct {
    mutex         sync.Mutex
    inFlightByKey map[rememberFlightKey]*rememberInFlightCall
}

var rememberInFlightShardList = buildRememberInFlightShardList()

func newRememberInFlightCall(isCancelable bool) *rememberInFlightCall {
    contextInstance := context.Background()
    var cancelFunc context.CancelFunc = nil

    if true == isCancelable {
        derivedContext, derivedCancelFunc := context.WithCancel(context.Background())
        contextInstance = derivedContext
        cancelFunc = derivedCancelFunc
    }

    return &rememberInFlightCall{
        done:         make(chan struct{}),
        context:      contextInstance,
        cancelFunc:   cancelFunc,
        isCancelable: isCancelable,
    }
}

type rememberInFlightCall struct {
    doneOnce sync.Once
    done     chan struct{}
    result   any
    err      error

    /* master is the value the flight answers, never handed out itself: the first caller to take the answer gets result, a copy made apart from it, and every later one a copy of master through copyOf, so no two callers share a map or a slice */
    master      any
    copyOf      func(waiterRuntime containercontract.Runtime, value any) (any, error)
    resultTaken atomic.Bool

    waitersCount atomic.Int64

    context      context.Context
    cancelOnce   sync.Once
    cancelFunc   context.CancelFunc
    isCancelable bool
}

func (instance *rememberInFlightCall) AddWaiter() {
    instance.waitersCount.Add(1)
}

/* RemoveWaiter takes the shard mutex around the decrement and the cancel decision, the mutex under which joiners inspect IsCanceled and call AddWaiter, so a late joiner never inherits a spurious cancellation. */
func (instance *rememberInFlightCall) RemoveWaiter(shard *rememberInFlightShard) {
    shard.mutex.Lock()
    defer shard.mutex.Unlock()

    remainingWaiters := instance.waitersCount.Add(-1)
    if 0 != remainingWaiters {
        return
    }

    if false == instance.isCancelable {
        return
    }

    if nil == instance.cancelFunc {
        return
    }

    instance.cancelOnce.Do(
        func() {
            instance.cancelFunc()
        },
    )
}

func (instance *rememberInFlightCall) Context() context.Context {
    return instance.context
}

func (instance *rememberInFlightCall) IsCanceled() bool {
    if false == instance.isCancelable {
        return false
    }

    return nil != instance.context.Err()
}

/* Wait ends on whichever comes first: the flight, the caller's runtime's context, or the timeout. The caller leaves, never the flight; the flight's cancelability decides what happens when the last one leaves. A background context contributes a nil channel, which no select chooses. */
func (instance *rememberInFlightCall) Wait(callerRuntime containercontract.Runtime, waitTimeout time.Duration, key string) (any, error) {
    callerContext := callerRuntime.Context()

    /* a zero timeout means no waiting, not no answer: an already memoized result is taken, and only a flight still in the air answers with the timeout */
    if 0 == waitTimeout {
        select {
        case <-instance.done:
            return instance.answer(callerRuntime)
        default:
        }

        return nil, newRememberWaitTimedOutError(key, waitTimeout)
    }

    /* an already memoized answer is taken whatever the caller's context says, so the select does not choose at random between a finished flight and a context lapsing in the same instant */
    select {
    case <-instance.done:
        return instance.answer(callerRuntime)
    default:
    }

    if 0 > waitTimeout {
        select {
        case <-instance.done:
            return instance.answer(callerRuntime)
        case <-callerContext.Done():
            return nil, newRememberWaitCanceledError(callerContext, key)
        }
    }

    timer := time.NewTimer(waitTimeout)
    defer timer.Stop()

    select {
    case <-instance.done:
        return instance.answer(callerRuntime)
    case <-callerContext.Done():
        return nil, newRememberWaitCanceledError(callerContext, key)
    case <-timer.C:
        return nil, newRememberWaitTimedOutError(key, waitTimeout)
    }
}

/* the timeout is the WAITER's: RememberOptions.WaitTimeout bounds how long this caller waits for the flight, not the computation, which keeps running for the callers after */
func newRememberWaitTimedOutError(key string, waitTimeout time.Duration) error {
    return exception.NewError(
        "cache remember wait timed out",
        map[string]any{
            "key":     renderedCacheKey(key),
            "timeout": waitTimeout.String(),
        },
        nil,
    )
}

/* the cancellation is told apart from the timeout by message and by cause, and the context error travels as the cause so errors.Is reaches context.Canceled and context.DeadlineExceeded */
func newRememberWaitCanceledError(callerContext context.Context, key string) error {
    return exception.NewError(
        "cache remember wait canceled by the caller context",
        map[string]any{
            "key": renderedCacheKey(key),
        },
        callerContext.Err(),
    )
}

/* CompleteWithCopies completes the flight with an answer each caller owns: result goes to the first caller and a copy of master, made by copyOf, to every later one */
func (instance *rememberInFlightCall) CompleteWithCopies(result any, master any, copyOf func(waiterRuntime containercontract.Runtime, value any) (any, error)) {
    instance.doneOnce.Do(
        func() {
            instance.result = result
            instance.master = master
            instance.copyOf = copyOf
            close(instance.done)
        },
    )
}

/* answer is what a caller takes from a completed flight: its own copy, made under its own runtime, where the flight was completed with copies, the one result otherwise */
func (instance *rememberInFlightCall) answer(callerRuntime containercontract.Runtime) (any, error) {
    if nil != instance.err || nil == instance.copyOf {
        return instance.result, instance.err
    }

    if true == instance.resultTaken.CompareAndSwap(false, true) {
        return instance.result, nil
    }

    return instance.copyOf(callerRuntime, instance.master)
}

func (instance *rememberInFlightCall) Complete(result any, err error) {
    instance.doneOnce.Do(
        func() {
            instance.result = result
            instance.err = err
            close(instance.done)
        },
    )
}
