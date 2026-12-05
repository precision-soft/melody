package rueidis

import (
    "context"
    "errors"
    "os"
    "strings"
    "sync"
    "sync/atomic"
    "testing"
    "time"

    "github.com/redis/rueidis"

    "github.com/precision-soft/melody/v4/bound"
    "github.com/precision-soft/melody/v4/exception"
    "github.com/precision-soft/melody/v4/logging"
    httpcontract "github.com/precision-soft/melody/v4/http/contract"
    lockcontract "github.com/precision-soft/melody/v4/lock/contract"
    melodyhttp "github.com/precision-soft/melody/v4/http"
)

type closeCountingClient struct {
    rueidis.Client
    closed atomic.Int64
}

func (instance *closeCountingClient) Close() {
    instance.closed.Add(1)
}

func waitUntil(t *testing.T, budget time.Duration, condition func() bool) {
    t.Helper()

    deadline := time.Now().Add(budget)
    for false == condition() {
        if time.Now().After(deadline) {
            t.Fatalf("the condition did not hold within %s", budget)
        }

        time.Sleep(time.Millisecond)
    }
}

func TestProviderOpen_ALazyDialOpensNoSocketBeforeTheFirstCommand(t *testing.T) {
    address, accepted := countingListener(t)

    provider := NewProvider("melody", ProviderConfig{
        Client: ClientConfig{LazyDial: true, DialTimeout: bound.Of(250 * time.Millisecond), BootPingTimeout: bound.Of(250 * time.Millisecond)},
        Retry:  RetryConfig{MaxAttempts: bound.Of(1)},
        Logger: &capturingLogger{},
    })

    connection, openErr := provider.Open(openRuntime(t), ConnectionParameters{Address: address})
    if nil != openErr {
        t.Fatalf("expected a lazy open to answer without dialling, got %v", openErr)
    }

    defer connection.CloseWithContext(context.Background())

    time.Sleep(50 * time.Millisecond)

    if 0 != accepted.Load() {
        t.Fatalf("expected no socket before the first command, %d were opened", accepted.Load())
    }

    if _, clientErr := connection.ClientWithRuntime(openRuntime(t)); nil == clientErr {
        t.Fatal("expected the first command's dial to fail against a listener that speaks no redis")
    }

    if 0 == accepted.Load() {
        t.Fatal("expected the first command to dial")
    }
}

func TestProviderOpen_ALazyDialStillRefusesAnEmptyAddressAtOpen(t *testing.T) {
    provider := NewProvider("melody", ProviderConfig{Client: ClientConfig{LazyDial: true}})

    connection, openErr := provider.Open(openRuntime(t), ConnectionParameters{Address: " , "})
    if nil != connection || nil == openErr || false == strings.Contains(openErr.Error(), "redis address is empty") {
        t.Fatalf("expected the empty address refused at Open, got %v, %v", connection, openErr)
    }
}

func TestProviderOpen_ALazyDialUnderADoneContextIsRefusedAtOpen(t *testing.T) {
    provider := NewProvider("melody", ProviderConfig{Client: ClientConfig{LazyDial: true}})

    doneContext, cancel := context.WithCancel(t.Context())
    cancel()

    connection, openErr := provider.Open(runtimeOver(doneContext), ConnectionParameters{Address: "127.0.0.1:1"})
    if nil != connection || false == errors.Is(openErr, context.Canceled) {
        t.Fatalf("expected the done context refused at Open, got %v, %v", connection, openErr)
    }
}

func TestConnection_ALazyDialThatFailsAnswersTheDialErrorAtTheFirstCommandAndRetriesTheNext(t *testing.T) {
    dialRefused := errors.New("the store refused the dial")
    client := &stubClient{}
    dials := &atomic.Int64{}

    connection := newLazyConnection(func(context.Context) (rueidis.Client, error) {
        if 1 == dials.Add(1) {
            return nil, dialRefused
        }

        return client, nil
    }, "melody")

    if _, firstErr := connection.ClientWithRuntime(openRuntime(t)); false == errors.Is(firstErr, dialRefused) {
        t.Fatalf("expected the first command answered the dial's error, got %v", firstErr)
    }

    for range 2 {
        answered, nextErr := connection.ClientWithRuntime(openRuntime(t))
        if nil != nextErr || client != answered {
            t.Fatalf("expected the next command to dial again and keep the client, got %v, %v", answered, nextErr)
        }
    }

    if 2 != dials.Load() {
        t.Fatalf("expected two dials, the failed one and the one kept, got %d", dials.Load())
    }
}

func TestConnection_ALazyDialIsDialledOnceUnderConcurrentFirstCommands(t *testing.T) {
    client := &stubClient{}
    dials := &atomic.Int64{}
    release := make(chan struct{})

    connection := newLazyConnection(func(context.Context) (rueidis.Client, error) {
        dials.Add(1)
        <-release

        return client, nil
    }, "melody")

    const callers = 16

    var waitGroup sync.WaitGroup
    answers := make(chan rueidis.Client, callers)

    for range callers {
        waitGroup.Add(1)

        go func() {
            defer waitGroup.Done()

            answered, clientErr := connection.ClientWithRuntime(openRuntime(t))
            if nil != clientErr {
                t.Errorf("expected every caller answered the one dial's client, got %v", clientErr)
            }

            answers <- answered
        }()
    }

    waitUntil(t, time.Second, func() bool { return 1 == dials.Load() })
    close(release)
    waitGroup.Wait()
    close(answers)

    for answered := range answers {
        if client != answered {
            t.Fatalf("expected the one client, got %v", answered)
        }
    }

    if 1 != dials.Load() {
        t.Fatalf("expected one dial, got %d", dials.Load())
    }
}

func TestConnection_CloseWithContextOnANeverDialledConnectionDialsNothing(t *testing.T) {
    dials := &atomic.Int64{}

    connection := newLazyConnection(func(context.Context) (rueidis.Client, error) {
        dials.Add(1)

        return &stubClient{}, nil
    }, "melody")

    for range 2 {
        if closeErr := connection.CloseWithContext(t.Context()); nil != closeErr {
            t.Fatalf("expected the close of a never dialled connection to answer nil, got %v", closeErr)
        }
    }

    if _, clientErr := connection.ClientWithRuntime(openRuntime(t)); nil == clientErr || false == strings.Contains(clientErr.Error(), "redis connection is closed") {
        t.Fatalf("expected a closed connection refused, got %v", clientErr)
    }

    if 0 != dials.Load() {
        t.Fatalf("expected no dial, got %d", dials.Load())
    }
}

func TestConnection_AWaiterWhoseContextEndsIsAnsweredItsOwnCauseWhileTheDialGoesOn(t *testing.T) {
    client := &stubClient{}
    dials := &atomic.Int64{}
    release := make(chan struct{})
    dialContextEnded := make(chan bool, 1)

    connection := newLazyConnection(func(dialContext context.Context) (rueidis.Client, error) {
        dials.Add(1)
        <-release
        dialContextEnded <- nil != dialContext.Err()

        return client, nil
    }, "melody")

    callerCause := errors.New("the request went away")
    callerContext, cancel := context.WithCancelCause(t.Context())

    abandoned := make(chan error, 1)
    go func() {
        _, clientErr := connection.ClientWithRuntime(runtimeOver(callerContext))
        abandoned <- clientErr
    }()

    waitUntil(t, time.Second, func() bool { return 1 == dials.Load() })
    cancel(callerCause)

    if abandonedErr := <-abandoned; false == errors.Is(abandonedErr, callerCause) {
        t.Fatalf("expected the waiter answered its own context's cause, got %v", abandonedErr)
    }

    close(release)

    if true == <-dialContextEnded {
        t.Fatal("expected the dial to outlive the caller that started it")
    }

    answered, clientErr := connection.ClientWithRuntime(openRuntime(t))
    if nil != clientErr || client != answered || 1 != dials.Load() {
        t.Fatalf("expected the next command to take the client the abandoned dial kept, got %v, %v after %d dials", answered, clientErr, dials.Load())
    }
}

func TestConnection_TheFirstCallersValuesReachTheDial(t *testing.T) {
    type valueKey struct{}

    seen := make(chan any, 1)

    connection := newLazyConnection(func(dialContext context.Context) (rueidis.Client, error) {
        seen <- dialContext.Value(valueKey{})

        return &stubClient{}, nil
    }, "melody")

    if _, clientErr := connection.ClientWithRuntime(runtimeOver(context.WithValue(t.Context(), valueKey{}, "trace"))); nil != clientErr {
        t.Fatalf("dial: %v", clientErr)
    }

    if "trace" != <-seen {
        t.Fatal("expected the first caller's values on the dial's context")
    }
}

func TestConnection_CloseWithContextEndsADialInFlight(t *testing.T) {
    dialStarted := make(chan struct{})

    connection := newLazyConnection(func(dialContext context.Context) (rueidis.Client, error) {
        close(dialStarted)
        <-dialContext.Done()

        return nil, context.Cause(dialContext)
    }, "melody")

    waiting := make(chan error, 1)
    go func() {
        _, clientErr := connection.ClientWithRuntime(openRuntime(t))
        waiting <- clientErr
    }()

    <-dialStarted

    closeContext, cancel := context.WithTimeout(t.Context(), time.Second)
    defer cancel()

    if closeErr := connection.CloseWithContext(closeContext); nil != closeErr {
        t.Fatalf("expected the close to end the dial and answer nil, got %v", closeErr)
    }

    if waitingErr := <-waiting; nil == waitingErr {
        t.Fatal("expected the command waiting on the ended dial to fail")
    }
}

func TestConnection_AClientDialledAfterTheCloseIsClosedByTheDial(t *testing.T) {
    client := &closeCountingClient{}
    release := make(chan struct{})
    dialStarted := make(chan struct{})

    connection := newLazyConnection(func(context.Context) (rueidis.Client, error) {
        close(dialStarted)
        <-release

        return client, nil
    }, "melody")

    waiting := make(chan error, 1)
    go func() {
        _, clientErr := connection.ClientWithRuntime(openRuntime(t))
        waiting <- clientErr
    }()

    <-dialStarted

    closeContext, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
    defer cancel()

    if closeErr := connection.CloseWithContext(closeContext); false == errors.Is(closeErr, context.DeadlineExceeded) {
        t.Fatalf("expected the close to wait for the dial under its deadline, got %v", closeErr)
    }

    close(release)

    if waitingErr := <-waiting; nil == waitingErr || false == strings.Contains(waitingErr.Error(), "closed while it dialled") {
        t.Fatalf("expected the command answered the close, got %v", waitingErr)
    }

    waitUntil(t, time.Second, func() bool { return 1 == client.closed.Load() })

    if laterErr := connection.CloseWithContext(t.Context()); nil != laterErr {
        t.Fatalf("expected the finished close to answer nil, got %v", laterErr)
    }

    if 1 != client.closed.Load() {
        t.Fatalf("expected the late client closed once, got %d", client.closed.Load())
    }
}

func TestConnection_APanickingDialIsAnsweredAsItsErrorAndTheNextCommandDialsAgain(t *testing.T) {
    client := &stubClient{}
    dials := &atomic.Int64{}

    connection := newLazyConnection(func(context.Context) (rueidis.Client, error) {
        if 1 == dials.Add(1) {
            panic("the driver lost its state")
        }

        return client, nil
    }, "melody")

    if _, firstErr := connection.ClientWithRuntime(openRuntime(t)); nil == firstErr || false == strings.Contains(firstErr.Error(), "dial panicked") {
        t.Fatalf("expected the panic answered as the dial's error, got %v", firstErr)
    }

    if answered, nextErr := connection.ClientWithRuntime(openRuntime(t)); nil != nextErr || client != answered {
        t.Fatalf("expected the next command to dial again, got %v, %v", answered, nextErr)
    }
}

func TestConnection_ClientWithRuntimeRefusesANilRuntimeAndAnEmptyConnection(t *testing.T) {
    _, nilErr := NewConnection(&stubClient{}, "melody").ClientWithRuntime(nil)
    expectRefusalNamingDoor(t, nilErr, "rueidis.Connection.ClientWithRuntime")

    if _, emptyErr := (&Connection{}).ClientWithRuntime(openRuntime(t)); nil == emptyErr || false == strings.Contains(emptyErr.Error(), "holds no client") {
        t.Fatalf("expected a connection without a client or a dial refused, got %v", emptyErr)
    }
}

func TestComponent_EveryDoorOverALazyConnectionToAnUnreachableStoreAnswersTheDialError(t *testing.T) {
    provider := NewProvider("melody", ProviderConfig{
        Client: ClientConfig{LazyDial: true, DialTimeout: bound.Of(100 * time.Millisecond)},
        Retry:  RetryConfig{MaxAttempts: bound.Of(1)},
        Logger: &capturingLogger{},
    })

    connection, openErr := provider.Open(openRuntime(t), ConnectionParameters{Address: "127.0.0.1:1"})
    if nil != openErr {
        t.Fatalf("expected the lazy open to answer, got %v", openErr)
    }

    defer connection.CloseWithContext(context.Background())

    hub := melodyhttp.NewServerSentEventHub(melodyhttp.ServerSentEventHubConfig{})
    backplane := NewServerSentEventBackplane(connection, hub, ServerSentEventBackplaneConfig{Logger: &capturingLogger{}})
    defer backplane.CloseWithContext(context.Background())

    lock := mustCreateLock(NewLocker(connection, LockerConfig{}).CreateLock("lazy", lockcontract.CreateLockOptions{Ttl: bound.Of(time.Second)}))
    limiter := NewRateLimiter(connection, "lazy", 1, time.Second, RateLimiterConfig{FailureMode: FailureModeOpen})
    store := NewTokenStore(connection, TokenStoreConfig{})

    for _, door := range []struct {
        name    string
        message string
        call    func() error
    }{
        {"lock acquire", "redis lock acquire failed", func() error { _, err := lock.Acquire(openRuntime(t)); return err }},
        {"rate limiter allow", "redis rate limiter store failure", func() error {
            decision, err := limiter.Allow(openRuntime(t), "key", httpcontract.AllowOptions{})
            if false == decision.Allowed {
                t.Errorf("expected the open failure mode to admit on a failed dial")
            }

            return err
        }},
        {"nonce guard", "redis nonce guard failed", func() error {
            _, err := NewNonceGuard(connection, NonceGuardConfig{}).Remember(openRuntime(t), "nonce", bound.Of(time.Second))
            return err
        }},
        {"token store lookup", "redis token store lookup failed", func() error { _, _, err := store.Lookup(openRuntime(t), "token"); return err }},
        {"backplane publish", "redis sse backplane publish failed", func() error {
            return backplane.Publish(openRuntime(t), "orders", melodyhttp.ServerSentEvent{Data: "x"})
        }},
        {"provider ping", "redis client creation failed", func() error { return provider.Ping(openRuntime(t), connection) }},
    } {
        t.Run(door.name, func(t *testing.T) {
            doorErr := door.call()
            if nil == doorErr || false == strings.Contains(doorErr.Error(), door.message) {
                t.Fatalf("expected %q, got %v", door.message, doorErr)
            }

            if false == strings.Contains(fullErrorText(doorErr), "connection refused") {
                t.Fatalf("expected the dial's error in the chain, got %v", fullErrorText(doorErr))
            }
        })
    }
}

func TestComponent_EveryDoorOverALazyConnectionWorksOnceTheStoreAnswers(t *testing.T) {
    address := os.Getenv("REDIS_ADDRESS")
    if "" == address {
        t.Skip("REDIS_ADDRESS is not set")
    }

    connection, openErr := NewProvider("melody", ProviderConfig{Client: ClientConfig{LazyDial: true}}).Open(openRuntime(t), ConnectionParameters{Address: address})
    if nil != openErr {
        t.Fatalf("open: %v", openErr)
    }

    defer connection.CloseWithContext(context.Background())

    lock := mustCreateLock(NewLocker(connection, LockerConfig{KeyPrefix: "melody:test:lazy:" + t.Name() + ":"}).CreateLock("lazy", lockcontract.CreateLockOptions{Ttl: bound.Of(time.Second)}))

    acquired, acquireErr := lock.Acquire(openRuntime(t))
    if nil != acquireErr || false == acquired {
        t.Fatalf("expected the first command to dial and acquire, got %v, %v", acquired, acquireErr)
    }

    if releaseErr := lock.Release(openRuntime(t)); nil != releaseErr {
        t.Fatalf("release: %v", releaseErr)
    }

    decision, allowErr := NewRateLimiter(connection, "lazy"+strings.ReplaceAll(time.Now().Format("150405.000000"), ".", ""), 1, time.Minute, RateLimiterConfig{}).Allow(openRuntime(t), "key", httpcontract.AllowOptions{})
    if nil != allowErr || false == decision.Allowed {
        t.Fatalf("expected the limiter to count on the dialled client, got %+v, %v", decision, allowErr)
    }

    if _, _, lookupErr := NewTokenStore(connection, TokenStoreConfig{Prefix: "melody:test:lazy:" + t.Name()}).Lookup(openRuntime(t), "absent"); nil != lookupErr {
        t.Fatalf("expected the token store to read on the dialled client, got %v", lookupErr)
    }

    hub := melodyhttp.NewServerSentEventHub(melodyhttp.ServerSentEventHubConfig{})
    backplane := NewServerSentEventBackplane(connection, hub, ServerSentEventBackplaneConfig{Channel: "melody:test:lazy:" + t.Name(), Logger: logging.NewNopLogger()})
    defer backplane.CloseWithContext(context.Background())

    if publishErr := backplane.Publish(openRuntime(t), "orders", melodyhttp.ServerSentEvent{Data: "x"}); nil != publishErr {
        t.Fatalf("expected the backplane to publish on the dialled client, got %v", publishErr)
    }

    nonce := "lazy-" + time.Now().Format(time.RFC3339Nano)
    if seen, rememberErr := NewNonceGuard(connection, NonceGuardConfig{}).Remember(openRuntime(t), nonce, bound.Of(time.Second)); nil != rememberErr || true == seen {
        t.Fatalf("expected the nonce remembered on the dialled client, got %v, %v", seen, rememberErr)
    }
}

/* fullErrorText is the error with every cause of its chain, which a melody error's Error() leaves out */
func fullErrorText(err error) string {
    parts := []string{}
    for link := err; nil != link; link = errors.Unwrap(link) {
        parts = append(parts, link.Error())
    }

    return strings.Join(parts, " <- ")
}

func TestConnection_AClosedEagerConnectionRefusesTheClient(t *testing.T) {
    connection := NewConnection(&closeCountingClient{}, "melody")

    if closeErr := connection.CloseWithContext(t.Context()); nil != closeErr {
        t.Fatalf("close: %v", closeErr)
    }

    if _, clientErr := connection.ClientWithRuntime(openRuntime(t)); nil == clientErr || false == strings.Contains(clientErr.Error(), "redis connection is closed") {
        t.Fatalf("expected the closed connection refused, got %v", clientErr)
    }
}

func TestConnection_ACallerAlreadyDoneIsRefusedBeforeAnyDial(t *testing.T) {
    dials := &atomic.Int64{}

    connection := newLazyConnection(func(context.Context) (rueidis.Client, error) {
        dials.Add(1)

        return &stubClient{}, nil
    }, "melody")

    doneContext, cancel := context.WithCancel(t.Context())
    cancel()

    if _, clientErr := connection.ClientWithRuntime(runtimeOver(doneContext)); false == errors.Is(clientErr, context.Canceled) {
        t.Fatalf("expected the done caller refused with its cause, got %v", clientErr)
    }

    if 0 != dials.Load() {
        t.Fatalf("expected no dial for a caller already done, got %d", dials.Load())
    }
}

func TestConnection_ADialTheCloseOvertookIsAnsweredAsTheCloseNotAsTheCaller(t *testing.T) {
    dialStarted := make(chan struct{})

    connection := newLazyConnection(func(dialContext context.Context) (rueidis.Client, error) {
        close(dialStarted)
        <-dialContext.Done()

        return nil, context.Cause(dialContext)
    }, "melody")

    waiting := make(chan error, 1)
    go func() {
        _, clientErr := connection.ClientWithRuntime(openRuntime(t))
        waiting <- clientErr
    }()

    <-dialStarted

    if closeErr := connection.CloseWithContext(t.Context()); nil != closeErr {
        t.Fatalf("close: %v", closeErr)
    }

    waitingErr := <-waiting
    if nil == waitingErr || false == strings.Contains(waitingErr.Error(), "closed while it dialled") || true == errors.Is(waitingErr, context.Canceled) {
        t.Fatalf("expected the close answered, not a cancellation, got %v", waitingErr)
    }
}

func TestClientMustFromRuntime_ALazyConnectionDialsAndAFailedDialPanicsWithItsError(t *testing.T) {
    dialRefused := errors.New("the store refused the dial")
    client := &stubClient{}
    dials := &atomic.Int64{}

    connection := newLazyConnection(func(context.Context) (rueidis.Client, error) {
        if 1 == dials.Add(1) {
            return nil, dialRefused
        }

        return client, nil
    }, "melody")

    func() {
        defer func() {
            recovered := recover()
            recoveredErr, isErr := recovered.(error)
            if false == isErr || false == errors.Is(recoveredErr, dialRefused) {
                t.Fatalf("expected a panic carrying the dial's error, got %v", recovered)
            }
        }()

        mustClient(connection, openRuntime(t))
    }()

    if client != mustClient(connection, openRuntime(t)) {
        t.Fatal("expected the next call to dial and answer the client")
    }
}

func TestServerSentEventBackplane_AListenerOverALazyConnectionWaitsTheReconnectScheduleAfterAFailedDial(t *testing.T) {
    dials := &atomic.Int64{}

    connection := newLazyConnection(func(context.Context) (rueidis.Client, error) {
        dials.Add(1)
        time.Sleep(60 * time.Millisecond)

        return nil, errors.New("the store refused the dial")
    }, "melody")

    hub := melodyhttp.NewServerSentEventHub(melodyhttp.ServerSentEventHubConfig{})
    backplane := NewServerSentEventBackplane(connection, hub, ServerSentEventBackplaneConfig{
        Logger:    logging.NewNopLogger(),
        Reconnect: ReconnectConfig{Backoff: bound.Backoff{Initial: bound.Of(50 * time.Millisecond), Max: bound.Of(time.Second), Factor: 2}},
    })

    time.Sleep(800 * time.Millisecond)

    if closeErr := backplane.CloseWithContext(t.Context()); nil != closeErr {
        t.Fatalf("close: %v", closeErr)
    }

    /* waits of 50, 100, 200 and 400ms after dials of 60ms leave room for five dials; a listener that read a failed dial as a subscription that lived redials every 60ms */
    if dialled := dials.Load(); 1 > dialled || 6 < dialled {
        t.Fatalf("expected the failed dials spaced by the reconnect schedule, got %d dials in 800ms", dialled)
    }
}

func TestComponent_ALazyDialSlowerThanTheCallTimeoutIsAnsweredWithinIt(t *testing.T) {
    release := make(chan struct{})
    defer close(release)

    /* the dial ends on its own after two seconds, so a door that waited for it outside its call timeout fails the bound below rather than hanging */
    connection := newLazyConnection(func(context.Context) (rueidis.Client, error) {
        select {
        case <-release:
        case <-time.After(2 * time.Second):
        }

        return nil, errors.New("the store never answered the dial")
    }, "melody")

    limiter := NewRateLimiter(connection, "slow", 1, time.Second, RateLimiterConfig{CallTimeout: bound.Of(50 * time.Millisecond)})
    store := NewTokenStore(connection, TokenStoreConfig{CallTimeout: bound.Of(50 * time.Millisecond)})
    guard := NewNonceGuard(connection, NonceGuardConfig{CallTimeout: bound.Of(50 * time.Millisecond)})
    lock := mustCreateLock(NewLocker(connection, LockerConfig{CallTimeout: bound.Of(50 * time.Millisecond)}).CreateLock("slow", lockcontract.CreateLockOptions{Ttl: bound.Of(time.Second)}))

    for _, door := range []struct {
        name string
        call func() error
    }{
        {"rate limiter", func() error {
            decision, err := limiter.Allow(openRuntime(t), "key", httpcontract.AllowOptions{})
            if true == decision.Allowed {
                t.Errorf("expected the closed failure mode to deny on a dial past the call timeout")
            }

            return err
        }},
        {"token store", func() error {
            _, _, err := store.Lookup(openRuntime(t), "token")
            if false == exception.IsInfrastructureFailure(err) {
                t.Errorf("expected the dial's failure marked as an infrastructure failure, got %v", err)
            }

            return err
        }},
        {"nonce guard", func() error { _, err := guard.Remember(openRuntime(t), "nonce", bound.Of(time.Second)); return err }},
        {"lock", func() error { _, err := lock.Acquire(openRuntime(t)); return err }},
    } {
        t.Run(door.name, func(t *testing.T) {
            started := time.Now()
            doorErr := door.call()
            elapsed := time.Since(started)

            if nil == doorErr || false == errors.Is(doorErr, context.DeadlineExceeded) {
                t.Fatalf("expected the call timeout's deadline, got %v", doorErr)
            }

            if 500*time.Millisecond < elapsed {
                t.Fatalf("expected the door answered within its call timeout, it took %s", elapsed)
            }
        })
    }
}
