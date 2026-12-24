package shareddial

import (
    "bufio"
    "context"
    "crypto/tls"
    "errors"
    "fmt"
    "net"
    "os"
    "reflect"
    "strconv"
    "strings"
    "sync/atomic"
    "testing"
    "time"

    "github.com/redis/rueidis"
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
        "a deadline outside a dial":     {callContext: context.Background(), callErr: context.DeadlineExceeded},
        "a deadline on a read":          {callContext: context.Background(), callErr: &net.OpError{Op: "read", Net: "tcp", Err: context.DeadlineExceeded}},
        "a socket deadline on a read":   {callContext: context.Background(), callErr: &net.OpError{Op: "read", Net: "tcp", Err: os.ErrDeadlineExceeded}},
        "a dial the store refused":      {callContext: context.Background(), callErr: &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("connection refused")}},
        "the caller's own dial":         {callContext: cancelledContext, callErr: expiredDialErr(t)},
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

/* expiredDialErr is the error the network answers for a dial whose context's deadline passed */
func expiredDialErr(t *testing.T) error {
    t.Helper()

    expiredContext, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
    defer cancel()

    _, dialErr := (&net.Dialer{}).DialContext(expiredContext, "tcp", "127.0.0.1:1")
    if nil == dialErr {
        t.Fatal("expected the dial to fail")
    }

    return dialErr
}

/* socketExpiredDialErr is the error the network answers instead when the socket's timer fires before the context's */
func socketExpiredDialErr() error {
    return &net.OpError{Op: "dial", Net: "tcp", Err: os.ErrDeadlineExceeded}
}

func TestKeyErrors_AnotherCallersExpiredDialIsRunAgain(t *testing.T) {
    for name, dialErr := range map[string]error{
        "noticed by the context": expiredDialErr(t),
        "noticed by the socket":  socketExpiredDialErr(),
    } {
        t.Run(name, func(t *testing.T) {
            runs := make([][]string, 0)

            keyErrors := KeyErrors(context.Background(), []string{"sent", "undialed"}, func(keys []string) map[string]error {
                runs = append(runs, keys)
                if 1 < len(runs) {
                    return map[string]error{}
                }

                return map[string]error{"sent": context.DeadlineExceeded, "undialed": dialErr}
            })

            if expected := [][]string{{"sent", "undialed"}, {"undialed"}}; false == reflect.DeepEqual(expected, runs) {
                t.Fatalf("expected the runs %v, got %v", expected, runs)
            }

            if context.DeadlineExceeded != keyErrors["sent"] || nil != keyErrors["undialed"] {
                t.Fatalf("expected the sent key's deadline alone, got %v", keyErrors)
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

/* pipedStoreClient is a client over in-memory connections to a store that answers OK to every command, and an error to one on the key "refused"; dial runs before each connection is opened */
func pipedStoreClient(t *testing.T, dial func(ctx context.Context) error) rueidis.Client {
    t.Helper()

    client, clientErr := rueidis.NewClient(rueidis.ClientOption{
        InitAddress:       []string{"127.0.0.1:1"},
        ForceSingleClient: true,
        DisableCache:      true,
        ClientSetInfo:     rueidis.DisableClientSetInfo,
        PipelineMultiplex: 2,
        DialCtxFn: func(ctx context.Context, _ string, _ *net.Dialer, _ *tls.Config) (net.Conn, error) {
            if dialErr := dial(ctx); nil != dialErr {
                return nil, dialErr
            }

            clientSide, storeSide := net.Pipe()
            go answerCommands(storeSide)

            return clientSide, nil
        },
    })
    if nil != clientErr {
        t.Fatalf("could not build the client: %v", clientErr)
    }

    t.Cleanup(client.Close)

    return client
}

func answerCommands(connection net.Conn) {
    defer func() { _ = connection.Close() }()

    lines := bufio.NewScanner(connection)
    for true == lines.Scan() {
        count, _ := strconv.Atoi(strings.TrimPrefix(lines.Text(), "*"))
        parts := make([]string, 0, count)
        for len(parts) < count && true == lines.Scan() && true == lines.Scan() {
            parts = append(parts, lines.Text())
        }

        reply := "+OK\r\n"
        if 0 < len(parts) && "HELLO" == parts[0] {
            reply = "-ERR unknown command 'HELLO'\r\n"
        }

        if 1 < len(parts) && "refused" == parts[1] {
            reply = "-ERR refused\r\n"
        }

        if _, writeErr := connection.Write([]byte(reply)); nil != writeErr {
            return
        }
    }
}

func TestResult_AWriteOutlivesTheCancelledDialItWaitedFor(t *testing.T) {
    assertWritesOutliveTheDial(t, func() (context.Context, context.CancelFunc) {
        return context.WithCancel(context.Background())
    }, func(cancel context.CancelFunc) { cancel() })
}

func TestResult_AWriteOutlivesTheExpiredDialItWaitedFor(t *testing.T) {
    assertWritesOutliveTheDial(t, func() (context.Context, context.CancelFunc) {
        return context.WithTimeout(context.Background(), time.Second)
    }, func(_ context.CancelFunc) {})
}

/* assertWritesOutliveTheDial holds one dial until the context of the caller that started it ends, with the other callers waiting for it */
func assertWritesOutliveTheDial(t *testing.T, dialerContext func() (context.Context, context.CancelFunc), end func(cancel context.CancelFunc)) {
    t.Helper()

    const waiters = 64

    var hold atomic.Bool
    dialing := make(chan struct{}, 1)
    client := pipedStoreClient(t, func(ctx context.Context) error {
        if false == hold.CompareAndSwap(true, false) {
            return nil
        }

        dialing <- struct{}{}
        <-ctx.Done()
        _, dialErr := (&net.Dialer{}).DialContext(ctx, "tcp", "127.0.0.1:1")

        return dialErr
    })

    set := func(ctx context.Context) rueidis.RedisResult {
        return client.Do(ctx, client.B().Set().Key("key").Value("value").Build())
    }

    endedContext, cancel := dialerContext()
    defer cancel()

    hold.Store(true)
    ended := make(chan error, 1)
    for held := false; false == held; {
        go func() { ended <- set(endedContext).Error() }()

        select {
        case <-dialing:
            held = true
        case setErr := <-ended:
            if nil != setErr {
                t.Fatalf("a write over an open connection failed: %v", setErr)
            }
        }
    }

    var runs atomic.Int64
    outcomes := make(chan error, waiters)
    for index := 0; index < waiters; index++ {
        go func() {
            outcomes <- Result(context.Background(), func() rueidis.RedisResult {
                runs.Add(1)

                return set(context.Background())
            }).Error()
        }()
    }

    for deadline := time.Now().Add(5 * time.Second); waiters > runs.Load() && time.Now().Before(deadline); {
        time.Sleep(time.Millisecond)
    }
    time.Sleep(50 * time.Millisecond)
    end(cancel)

    for index := 0; index < waiters; index++ {
        if waiterErr := <-outcomes; nil != waiterErr {
            t.Fatalf("a caller whose context stands failed: %v", waiterErr)
        }
    }

    if endedErr := <-ended; nil == endedErr {
        t.Fatal("expected the caller that dialled to fail")
    }

    if waiters >= runs.Load() {
        t.Fatal("no caller waited for the held dial")
    }
}

func TestResult_OnlyAnotherCallersCancellationIsRunAgainABoundedNumberOfTimes(t *testing.T) {
    client := pipedStoreClient(t, func(_ context.Context) error { return nil })

    cancelledContext, cancel := context.WithCancel(context.Background())
    cancel()

    expiredContext, cancelExpired := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
    defer cancelExpired()

    for name, scenario := range map[string]struct {
        callContext    context.Context
        commandContext context.Context
        key            string
        expectedCalls  int
        expectedFailed bool
    }{
        "another caller's cancellation": {callContext: context.Background(), commandContext: cancelledContext, key: "key", expectedCalls: attempts, expectedFailed: true},
        "the caller's own cancellation": {callContext: cancelledContext, commandContext: cancelledContext, key: "key", expectedCalls: 1, expectedFailed: true},
        "a deadline":                    {callContext: context.Background(), commandContext: expiredContext, key: "key", expectedCalls: 1, expectedFailed: true},
        "a refusal of the store":        {callContext: context.Background(), commandContext: context.Background(), key: "refused", expectedCalls: 1, expectedFailed: true},
        "a success":                     {callContext: context.Background(), commandContext: context.Background(), key: "key", expectedCalls: 1},
    } {
        t.Run(name, func(t *testing.T) {
            calls := 0

            result := Result(scenario.callContext, func() rueidis.RedisResult {
                calls++

                return client.Do(scenario.commandContext, client.B().Set().Key(scenario.key).Value("value").Build())
            })
            if scenario.expectedCalls != calls || scenario.expectedFailed != (nil != result.Error()) {
                t.Fatalf("expected %d calls and failed %v, got %d and %v", scenario.expectedCalls, scenario.expectedFailed, calls, result.Error())
            }
        })
    }
}
