package callbound

import (
    "context"
    "errors"
    "testing"
    "time"

    "github.com/precision-soft/melody/v4/exception"
)

func TestWithin_ACallThatReturnsFirstIsAnsweredAsItself(t *testing.T) {
    callContext, cancel := context.WithTimeout(context.Background(), time.Minute)
    defer cancel()

    callErr := errors.New("store refused")

    value, withinErr := Within(callContext, func() (int, error) {
        return 7, callErr
    })
    if 7 != value || callErr != withinErr {
        t.Fatalf("expected the call's own answer, got %d, %v", value, withinErr)
    }
}

func TestWithin_ACallUnderAContextThatNeverEndsIsAnsweredAsItself(t *testing.T) {
    value, withinErr := Within(context.Background(), func() (string, error) {
        return "answered", nil
    })
    if "answered" != value || nil != withinErr {
        t.Fatalf("expected the call's own answer, got %q, %v", value, withinErr)
    }
}

func TestWithin_TheContextsEndIsAnsweredWithoutWaitingForTheCall(t *testing.T) {
    release := make(chan struct{})
    defer close(release)

    callContext, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
    defer cancel()

    started := time.Now()
    value, withinErr := Within(callContext, func() (int, error) {
        select {
        case <-release:
        case <-time.After(2 * time.Second):
        }

        return 7, nil
    })

    if 0 != value || false == errors.Is(withinErr, context.DeadlineExceeded) {
        t.Fatalf("expected the zero value and the deadline, got %d, %v", value, withinErr)
    }

    if elapsed := time.Since(started); time.Second < elapsed {
        t.Fatalf("expected the deadline answered at once, it took %s", elapsed)
    }
}

func TestWithin_TheContextsCauseIsAnswered(t *testing.T) {
    cause := errors.New("call timeout")
    callContext, cancel := context.WithTimeoutCause(context.Background(), 10*time.Millisecond, cause)
    defer cancel()

    release := make(chan struct{})
    defer close(release)

    _, withinErr := Within(callContext, func() (int, error) {
        select {
        case <-release:
        case <-time.After(2 * time.Second):
        }

        return 0, nil
    })
    if false == errors.Is(withinErr, cause) || false == errors.Is(withinErr, context.DeadlineExceeded) {
        t.Fatalf("expected the context's cause joined with its deadline, got %v", withinErr)
    }
}

func TestWithin_ACauseThatIsTheContextsErrorIsAnsweredAsItself(t *testing.T) {
    callContext, cancel := context.WithTimeoutCause(context.Background(), 10*time.Millisecond, timeoutCause{})
    defer cancel()

    release := make(chan struct{})
    defer close(release)

    _, withinErr := Within(callContext, func() (int, error) {
        select {
        case <-release:
        case <-time.After(2 * time.Second):
        }

        return 0, nil
    })
    if (timeoutCause{}) != withinErr {
        t.Fatalf("expected the cause itself, got %v", withinErr)
    }
}

func TestWithin_ACancelledContextWithoutACauseIsAnsweredAsCanceled(t *testing.T) {
    callContext, cancel := context.WithCancel(context.Background())

    release := make(chan struct{})
    defer close(release)

    go func() {
        time.Sleep(10 * time.Millisecond)
        cancel()
    }()

    _, withinErr := Within(callContext, func() (int, error) {
        select {
        case <-release:
        case <-time.After(2 * time.Second):
        }

        return 0, nil
    })
    if context.Canceled != withinErr {
        t.Fatalf("expected context.Canceled, got %v", withinErr)
    }
}

type timeoutCause struct{}

func (timeoutCause) Error() string {
    return "timeout cause"
}

func (timeoutCause) Unwrap() error {
    return context.DeadlineExceeded
}

func TestWithin_APanickingCallIsAnsweredAsItsError(t *testing.T) {
    callContext, cancel := context.WithTimeout(context.Background(), time.Minute)
    defer cancel()

    _, withinErr := Within(callContext, func() (int, error) {
        panic("broken client")
    })
    if nil == withinErr || "broken client" != exception.LogContext(withinErr, exception.LogContextOptions{})["panicValue"] {
        t.Fatalf("expected the panic answered as an error naming its value, got %v", withinErr)
    }
}

func TestWithinThen_RunsAfterAbandonOnceTheAbandonedCallReturned(t *testing.T) {
    release := make(chan struct{})
    returned := make(chan struct{})
    undone := make(chan bool, 1)

    callContext, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
    defer cancel()

    _, withinErr := WithinThen(callContext, func() (int, error) {
        select {
        case <-release:
        case <-time.After(2 * time.Second):
        }
        close(returned)

        return 1, nil
    }, func() {
        select {
        case <-returned:
            undone <- true
        default:
            undone <- false
        }
    })
    if false == errors.Is(withinErr, context.DeadlineExceeded) {
        t.Fatalf("expected the deadline, got %v", withinErr)
    }

    select {
    case <-undone:
        t.Fatalf("expected the undo to wait for the abandoned call")
    case <-time.After(50 * time.Millisecond):
    }

    close(release)

    select {
    case afterReturn := <-undone:
        if false == afterReturn {
            t.Fatalf("expected the undo to run after the call returned")
        }
    case <-time.After(5 * time.Second):
        t.Fatalf("expected the undo to run once the abandoned call returned")
    }
}

func TestWithinThen_ACallAnsweredToTheCallerIsNotUndone(t *testing.T) {
    callContext, cancel := context.WithTimeout(context.Background(), time.Minute)
    defer cancel()

    undone := make(chan struct{}, 1)

    value, withinErr := WithinThen(callContext, func() (int, error) {
        return 1, nil
    }, func() {
        undone <- struct{}{}
    })
    if 1 != value || nil != withinErr {
        t.Fatalf("expected the call's own answer, got %d, %v", value, withinErr)
    }

    select {
    case <-undone:
        t.Fatalf("expected no undo for a call answered to the caller")
    case <-time.After(50 * time.Millisecond):
    }
}

func TestWithinThen_APanickingUndoDoesNotTakeTheProcessDown(t *testing.T) {
    release := make(chan struct{})
    finished := make(chan struct{})

    callContext, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
    defer cancel()

    _, _ = WithinThen(callContext, func() (int, error) {
        select {
        case <-release:
        case <-time.After(2 * time.Second):
        }

        return 1, nil
    }, func() {
        defer close(finished)

        panic("undo failed")
    })

    close(release)

    select {
    case <-finished:
    case <-time.After(5 * time.Second):
        t.Fatalf("expected the undo to run")
    }
}

func BenchmarkWithin(b *testing.B) {
    callContext, cancel := context.WithTimeout(context.Background(), time.Hour)
    defer cancel()

    call := func() (int, error) {
        return 1, nil
    }

    b.ReportAllocs()

    for b.Loop() {
        _, _ = Within(callContext, call)
    }
}

func BenchmarkWithin_ContextThatNeverEnds(b *testing.B) {
    call := func() (int, error) {
        return 1, nil
    }

    b.ReportAllocs()

    for b.Loop() {
        _, _ = Within(context.Background(), call)
    }
}
