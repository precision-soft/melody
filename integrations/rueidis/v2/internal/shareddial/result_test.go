package shareddial

import (
    "context"
    "errors"
    "fmt"
    "reflect"
    "testing"
    "time"
)

func keyErrorsOf(callErr error) map[string]error {
    return map[string]error{"one": errors.New("store refused"), "two": callErr}
}

func TestKeyErrors_AnotherCallersCancellationIsRunAgain(t *testing.T) {
    calls := 0

    keyErrors := KeyErrors(context.Background(), []string{"one", "two"}, func(_ []string) map[string]error {
        calls++
        if 3 > calls {
            return keyErrorsOf(fmt.Errorf("dial: %w", context.Canceled))
        }

        return nil
    })
    if _, failed := keyErrors["two"]; true == failed || 1 != len(keyErrors) || 3 != calls {
        t.Fatalf("expected the other key's refusal alone after 3 calls, got %v after %d calls", keyErrors, calls)
    }
}

func TestKeyErrors_AnotherCallersCancellationIsRunAgainABoundedNumberOfTimes(t *testing.T) {
    calls := 0

    keyErrors := KeyErrors(context.Background(), []string{"one", "two"}, func(_ []string) map[string]error {
        calls++

        return keyErrorsOf(context.Canceled)
    })
    if context.Canceled != keyErrors["two"] || attempts != calls {
        t.Fatalf("expected the cancellation after %d calls, got %v after %d", attempts, keyErrors, calls)
    }
}

func TestKeyErrors_OnlyAnotherCallersCancellationIsRunAgain(t *testing.T) {
    cancelledContext, cancel := context.WithCancel(context.Background())
    cancel()

    for name, scenario := range map[string]struct {
        callContext context.Context
        callErr     error
    }{
        "the caller's own cancellation": {callContext: cancelledContext, callErr: context.Canceled},
        "a refusal of the store":        {callContext: context.Background(), callErr: errors.New("wrong type")},
        "a deadline":                    {callContext: context.Background(), callErr: context.DeadlineExceeded},
    } {
        t.Run(name, func(t *testing.T) {
            calls := 0

            keyErrors := KeyErrors(scenario.callContext, []string{"one", "two"}, func(_ []string) map[string]error {
                calls++

                return keyErrorsOf(scenario.callErr)
            })
            if scenario.callErr != keyErrors["two"] || 1 != calls {
                t.Fatalf("expected the first call's errors, got %v after %d calls", keyErrors, calls)
            }
        })
    }
}

type selfWrappingError struct{}

func (instance *selfWrappingError) Error() string { return "the store refused" }

func (instance *selfWrappingError) Unwrap() error { return instance }

func TestKeyErrors_AnErrorChainThatReachesItselfIsAnswered(t *testing.T) {
    selfWrapping := &selfWrappingError{}

    answered := make(chan map[string]error, 1)
    go func() {
        answered <- KeyErrors(context.Background(), []string{"one", "two"}, func(_ []string) map[string]error { return keyErrorsOf(selfWrapping) })
    }()

    select {
    case keyErrors := <-answered:
        if selfWrapping != keyErrors["two"] {
            t.Fatalf("expected the error itself, got %v", keyErrors)
        }
    case <-time.After(time.Second):
        t.Fatal("expected an answer on an error chain that reaches itself")
    }
}

func TestKeyErrors_OnlyTheCancelledKeysAreRunAgain(t *testing.T) {
    refusal := errors.New("store refused")
    runs := make([][]string, 0)

    keyErrors := KeyErrors(context.Background(), []string{"written", "refused", "cancelled"}, func(keys []string) map[string]error {
        runs = append(runs, keys)
        if 1 < len(runs) {
            return map[string]error{}
        }

        return map[string]error{"written": nil, "refused": refusal, "cancelled": context.Canceled}
    })

    if expected := [][]string{{"written", "refused", "cancelled"}, {"cancelled"}}; false == reflect.DeepEqual(expected, runs) {
        t.Fatalf("expected the runs %v, got %v", expected, runs)
    }

    if refusal != keyErrors["refused"] || nil != keyErrors["written"] || nil != keyErrors["cancelled"] {
        t.Fatalf("expected the refusal alone, got %v", keyErrors)
    }
}
