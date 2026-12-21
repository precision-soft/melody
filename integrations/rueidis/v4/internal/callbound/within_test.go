package callbound

import (
    "context"
    "errors"
    "fmt"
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

func TestWithin_AnotherCallersCancellationIsRunAgain(t *testing.T) {
    liveContext, cancel := context.WithTimeout(context.Background(), time.Minute)
    defer cancel()

    for name, callContext := range map[string]context.Context{"a context that may end": liveContext, "a context that never ends": context.Background()} {
        t.Run(name, func(t *testing.T) {
            calls := 0

            value, withinErr := Within(callContext, func() (int, error) {
                calls++
                if 3 > calls {
                    return 0, fmt.Errorf("dial: %w", context.Canceled)
                }

                return 7, nil
            })
            if 7 != value || nil != withinErr || 3 != calls {
                t.Fatalf("expected the third call's answer, got %d, %v after %d calls", value, withinErr, calls)
            }
        })
    }
}

func TestWithin_AnotherCallersCancellationIsRunAgainABoundedNumberOfTimes(t *testing.T) {
    calls := 0

    _, withinErr := Within(context.Background(), func() (int, error) {
        calls++

        return 0, context.Canceled
    })
    if context.Canceled != withinErr || sharedDialAttempts != calls {
        t.Fatalf("expected the cancellation after %d calls, got %v after %d", sharedDialAttempts, withinErr, calls)
    }
}

func TestWithin_OnlyAnotherCallersCancellationIsRunAgain(t *testing.T) {
    cancelledContext, cancel := context.WithCancel(context.Background())
    cancel()

    for name, scenario := range map[string]struct {
        callContext context.Context
        callErr     error
    }{
        "the caller's own cancellation": {callContext: cancelledContext, callErr: context.Canceled},
        "a refusal of the store":        {callContext: context.Background(), callErr: errors.New("store refused")},
        "a deadline":                    {callContext: context.Background(), callErr: context.DeadlineExceeded},
    } {
        t.Run(name, func(t *testing.T) {
            calls := 0

            _, callErr := pastAnotherCallersCancellation(scenario.callContext, func() (int, error) {
                calls++

                return 0, scenario.callErr
            })()
            if scenario.callErr != callErr || 1 != calls {
                t.Fatalf("expected the first call's error, got %v after %d calls", callErr, calls)
            }
        })
    }
}

func TestCanceledAmong_AnswersTheCancellationAlone(t *testing.T) {
    refusal := errors.New("store refused")

    if canceledErr := CanceledAmong(map[string]error{"one": refusal, "two": context.DeadlineExceeded}); nil != canceledErr {
        t.Fatalf("expected no cancellation, got %v", canceledErr)
    }

    if canceledErr := CanceledAmong(map[string]error{"one": refusal, "two": context.Canceled}); context.Canceled != canceledErr {
        t.Fatalf("expected the cancellation, got %v", canceledErr)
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
