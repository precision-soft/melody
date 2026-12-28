package amqp

import (
    "context"
    "errors"
    "fmt"
    "os"
    "strings"
    "sync"
    "sync/atomic"
    "testing"
    "time"

    "github.com/precision-soft/melody/v4/bound"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/exception"
    melodyhttp "github.com/precision-soft/melody/v4/http"
    "github.com/precision-soft/melody/v4/logging"
    loggingcontract "github.com/precision-soft/melody/v4/logging/contract"
    serializercontract "github.com/precision-soft/melody/v4/serializer/contract"
    amqp091 "github.com/rabbitmq/amqp091-go"
)

func TestServerSentEventBackplane_PublishAfterCloseDoesNotRetry(t *testing.T) {
    hub := melodyhttp.NewServerSentEventHub(melodyhttp.ServerSentEventHubConfig{})
    backplane := newTestServerSentEventBackplane(hub, FromDialer(func(dialContext context.Context) (*Connection, error) {
        return nil, errors.New("no broker")
    }), ServerSentEventBackplaneConfig{})

    if closeErr := backplane.CloseWithContext(t.Context()); nil != closeErr {
        t.Fatalf("close: %v", closeErr)
    }

    done := make(chan error, 1)
    go func() {
        done <- backplane.Publish(newReconnectRuntime(context.Background()), "orders", melodyhttp.ServerSentEvent{Data: "after-close"})
    }()

    select {
    case publishErr := <-done:
        if nil == publishErr {
            t.Fatalf("expected publish on a closed backplane to fail")
        }
    case <-time.After(2 * time.Second):
        t.Fatalf("publish on a closed backplane hung instead of short-circuiting the retry")
    }
}

func TestServerSentEventBackplane_ADialThatNeverAnswersIsEndedByTheDialTimeout(t *testing.T) {
    dialEnded := make(chan error, 8)

    hub := melodyhttp.NewServerSentEventHub(melodyhttp.ServerSentEventHubConfig{})
    backplane := newTestServerSentEventBackplane(hub, FromDialer(func(dialContext context.Context) (*Connection, error) {
        <-dialContext.Done()
        dialEnded <- dialContext.Err()

        return nil, dialContext.Err()
    }), ServerSentEventBackplaneConfig{
        DialTimeout: bound.Of(100 * time.Millisecond),
    })
    t.Cleanup(func() { _ = backplane.CloseWithContext(context.Background()) })

    select {
    case dialErr := <-dialEnded:
        if false == errors.Is(dialErr, context.DeadlineExceeded) {
            t.Fatalf("expected the dial ended by its deadline, got %v", dialErr)
        }
    case <-time.After(2 * time.Second):
        t.Fatalf("expected a dial whose broker never answers ended by ServerSentEventBackplaneConfig.DialTimeout")
    }
}

func TestServerSentEventBackplane_ADialAnsweredAsItsBoundEndsIsTakenNotDrained(t *testing.T) {
    instance := &ServerSentEventBackplane{logger: logging.NewNopLogger(), ctx: context.Background(), dialTimeout: time.Millisecond}

    endedBound, cancelBound := context.WithCancel(context.Background())
    cancelBound()

    for round := 0; round < 64; round++ {
        outcome := make(chan dialOutcome, 1)
        outcome <- dialOutcome{}

        if _, dialErr := instance.awaitDial(endedBound, outcome); nil != dialErr {
            t.Fatalf("round %d: expected the answered dial taken over the ended bound, got %v", round, dialErr)
        }
    }
}

func TestServerSentEventBackplane_ADialerThatHonoursItsContextIsAnsweredByTheBoundItRanUnder(t *testing.T) {
    instance := &ServerSentEventBackplane{logger: logging.NewNopLogger(), ctx: context.Background(), dialTimeout: time.Millisecond}

    endedBound, cancelBound := context.WithDeadline(context.Background(), time.Now())
    defer cancelBound()
    <-endedBound.Done()

    for round := 0; round < 64; round++ {
        outcome := make(chan dialOutcome, 1)
        outcome <- dialOutcome{err: endedBound.Err()}

        _, dialErr := instance.awaitDial(endedBound, outcome)
        if false == errors.Is(dialErr, context.DeadlineExceeded) || false == strings.Contains(fmt.Sprint(exception.LogContext(dialErr, exception.LogContextOptions{})), serverSentEventBackplaneDialTimeoutRule.Name) {
            t.Fatalf("round %d: expected the dialer's own failure at the bound answered naming the bound, got %v", round, dialErr)
        }
    }
}

func TestServerSentEventBackplane_ADialPastItsBoundAnswersTheBoundAndItsLateConnectionIsClosed(t *testing.T) {
    broker := dialFakeBroker(t)
    release := make(chan struct{})

    instance := &ServerSentEventBackplane{
        logger:      logging.NewNopLogger(),
        ctx:         context.Background(),
        exchange:    "melody.sse.test.dial-bound",
        dialTimeout: 50 * time.Millisecond,
        publishHalf: publishHalf{joinBound: 200 * time.Millisecond},
        dialer: func(dialContext context.Context) (*Connection, error) {
            <-release

            return ownerOf(broker.connection), nil
        },
    }

    _, dialErr := instance.dialWithContext()
    if false == errors.Is(dialErr, context.DeadlineExceeded) || false == strings.Contains(fmt.Sprint(exception.LogContext(dialErr, exception.LogContextOptions{})), serverSentEventBackplaneDialTimeoutRule.Name) {
        t.Fatalf("expected the dial answered as ended by its bound, naming it, got %v", dialErr)
    }

    close(release)

    deadline := time.Now().Add(3 * time.Second)
    for false == broker.connection.IsClosed() {
        if time.Now().After(deadline) {
            t.Fatalf("expected the connection the dial answered after its bound closed by the drain")
        }

        time.Sleep(10 * time.Millisecond)
    }
}

func TestNewServerSentEventBackplane_RefusesAnUnlimitedDialTimeout(t *testing.T) {
    defer func() {
        recovered, isError := recover().(error)
        if false == isError || false == strings.Contains(fmt.Sprint(exception.LogContext(recovered, exception.LogContextOptions{})), "ServerSentEventBackplaneConfig.DialTimeout") {
            t.Fatalf("expected an unlimited dial timeout refused naming the field, got %v", recovered)
        }
    }()

    newTestServerSentEventBackplane(melodyhttp.NewServerSentEventHub(melodyhttp.ServerSentEventHubConfig{}), FromDialer(func(dialContext context.Context) (*Connection, error) {
        return nil, errors.New("no broker")
    }), ServerSentEventBackplaneConfig{DialTimeout: bound.UnlimitedDuration()})
}

func TestServerSentEventBackplane_CloseDoesNotDeadlockDuringReconnect(t *testing.T) {
    dialStarted := make(chan struct{}, 1)
    dialUnblock := make(chan struct{})

    hub := melodyhttp.NewServerSentEventHub(melodyhttp.ServerSentEventHubConfig{})
    backplane := newTestServerSentEventBackplane(hub, FromDialer(func(dialContext context.Context) (*Connection, error) {
        select {
        case dialStarted <- struct{}{}:
        default:
        }
        <-dialUnblock
        return nil, errors.New("dial cancelled")
    }), ServerSentEventBackplaneConfig{})

    select {
    case <-dialStarted:
    case <-time.After(2 * time.Second):
        t.Fatalf("dial never started")
    }

    done := make(chan error, 1)
    go func() { done <- backplane.CloseWithContext(t.Context()) }()

    time.Sleep(50 * time.Millisecond)
    close(dialUnblock)

    select {
    case closeErr := <-done:
        if nil != closeErr {
            t.Fatalf("close: %v", closeErr)
        }
    case <-time.After(2 * time.Second):
        t.Fatalf("Close() deadlocked — mutex was held during dial and blocked Close()")
    }
}

func TestServerSentEventBackplane_CloseReturnsWhileDialStillBlocked(t *testing.T) {
    dialStarted := make(chan struct{}, 1)
    dialUnblock := make(chan struct{})

    hub := melodyhttp.NewServerSentEventHub(melodyhttp.ServerSentEventHubConfig{})
    backplane := newTestServerSentEventBackplane(hub, FromDialer(func(dialContext context.Context) (*Connection, error) {
        select {
        case dialStarted <- struct{}{}:
        default:
        }
        <-dialUnblock
        return nil, errors.New("dial released")
    }), ServerSentEventBackplaneConfig{})

    select {
    case <-dialStarted:
    case <-time.After(2 * time.Second):
        close(dialUnblock)
        t.Fatalf("dial never started")
    }

    done := make(chan error, 1)
    go func() { done <- backplane.CloseWithContext(t.Context()) }()

    select {
    case closeErr := <-done:
        if nil != closeErr {
            close(dialUnblock)
            t.Fatalf("close: %v", closeErr)
        }
    case <-time.After(2 * time.Second):
        close(dialUnblock)
        t.Fatalf("Close() blocked on the in-flight dial instead of returning once the context was cancelled")
    }

    close(dialUnblock)
}

func TestServerSentEventBackplane_ReplicatesBroadcastToAnotherInstance(t *testing.T) {
    dsn := os.Getenv("AMQP_DSN")
    if "" == dsn {
        t.Skip("AMQP_DSN not set; skipping amqp sse backplane integration test")
    }

    provider := NewProvider("melody", ProviderConfig{})
    connectionOwner, openErr := provider.Open(newReconnectRuntime(t.Context()), dsn)
    if nil != openErr {
        t.Fatalf("open connection: %v", openErr)
    }
    connection := connectionOwner.Raw()
    defer connectionOwner.CloseWithContext(context.Background())

    exchange := "melody.sse.test"

    hubA := melodyhttp.NewServerSentEventHub(melodyhttp.ServerSentEventHubConfig{})
    backplaneA := newTestServerSentEventBackplane(hubA, borrowedSource(connection), ServerSentEventBackplaneConfig{Exchange: exchange})
    defer backplaneA.CloseWithContext(context.Background())

    hubB := melodyhttp.NewServerSentEventHub(melodyhttp.ServerSentEventHubConfig{})
    backplaneB := newTestServerSentEventBackplane(hubB, borrowedSource(connection), ServerSentEventBackplaneConfig{Exchange: exchange})
    defer backplaneB.CloseWithContext(context.Background())

    subscriber := subscribeTestTopic(t, hubB, "orders")
    defer hubB.Unsubscribe(subscriber)

    deadline := time.After(10 * time.Second)
    tick := time.NewTicker(150 * time.Millisecond)
    defer tick.Stop()

    for {
        hubA.Broadcast(newReconnectRuntime(context.Background()), "orders", melodyhttp.ServerSentEvent{Data: "from-a"})

        select {
        case event := <-subscriber.Events():
            if "from-a" != event.Data {
                t.Fatalf("unexpected replicated event: %q", event.Data)
            }

            return
        case <-tick.C:
        case <-deadline:
            t.Fatalf("expected the broadcast to be replicated to the other instance")
        }
    }
}

func TestServerSentEventBackplane_DoesNotEchoToOriginInstanceTwice(t *testing.T) {
    dsn := os.Getenv("AMQP_DSN")
    if "" == dsn {
        t.Skip("AMQP_DSN not set; skipping amqp sse backplane integration test")
    }

    provider := NewProvider("melody", ProviderConfig{})
    connectionOwner, openErr := provider.Open(newReconnectRuntime(t.Context()), dsn)
    if nil != openErr {
        t.Fatalf("open connection: %v", openErr)
    }
    connection := connectionOwner.Raw()
    defer connectionOwner.CloseWithContext(context.Background())

    hub := melodyhttp.NewServerSentEventHub(melodyhttp.ServerSentEventHubConfig{})
    backplane := newTestServerSentEventBackplane(hub, borrowedSource(connection), ServerSentEventBackplaneConfig{Exchange: "melody.sse.test.echo"})
    defer backplane.CloseWithContext(context.Background())

    subscriber := subscribeTestTopic(t, hub, "orders")
    defer hub.Unsubscribe(subscriber)

    if delivered := hub.Broadcast(newReconnectRuntime(context.Background()), "orders", melodyhttp.ServerSentEvent{Data: "once"}); 1 != delivered {
        t.Fatalf("expected exactly one local delivery, got %d", delivered)
    }

    select {
    case event := <-subscriber.Events():
        if "once" != event.Data {
            t.Fatalf("unexpected event: %q", event.Data)
        }
    case <-time.After(2 * time.Second):
        t.Fatalf("expected the local delivery")
    }

    select {
    case event := <-subscriber.Events():
        t.Fatalf("expected no echoed re-delivery of the origin's own broadcast, got %q", event.Data)
    case <-time.After(time.Second):
    }
}

func TestShouldResetReconnectBackoff(t *testing.T) {
    initialBackoff := defaultReconnect.Initial

    if true == reconnectBackoffShouldReset(defaultReconnect, initialBackoff-time.Nanosecond) {
        t.Fatalf("expected no backoff reset for a subscription that died sooner than the initial backoff")
    }

    if false == reconnectBackoffShouldReset(defaultReconnect, initialBackoff) {
        t.Fatalf("expected a backoff reset for a subscription that lived at least the initial backoff")
    }

    if false == reconnectBackoffShouldReset(defaultReconnect, 2*initialBackoff) {
        t.Fatalf("expected a backoff reset for a long-lived subscription")
    }
}

func TestServerSentEventBackplane_ListenStopsWhenConnectionGoneAndNoDialer(t *testing.T) {
    ctx, cancel := context.WithCancel(context.Background())
    defer cancel()

    instance := &ServerSentEventBackplane{
        dialTimeout: 30 * time.Second,
        logger:      logging.NewNopLogger(),
        reconnect:   defaultReconnect,
        ctx:         ctx,
        cancel:      cancel,
    }

    instance.wait.Add(1)

    done := make(chan struct{})
    go func() {
        instance.listen()
        close(done)
    }()

    select {
    case <-done:
    case <-time.After(2 * time.Second):
        cancel()
        t.Fatalf("listen kept backing off instead of stopping when the connection is gone and no dialer is configured")
    }
}

func TestServerSentEventBackplane_EnsurePublishChannel_ReopensClosedChannel(t *testing.T) {
    dsn := os.Getenv("AMQP_DSN")
    if "" == dsn {
        t.Skip("AMQP_DSN not set; skipping amqp integration test")
    }

    provider := NewProvider("melody", ProviderConfig{})
    connectionOwner, openErr := provider.Open(newReconnectRuntime(t.Context()), dsn)
    if nil != openErr {
        t.Fatalf("open connection: %v", openErr)
    }
    connection := connectionOwner.Raw()
    defer connectionOwner.CloseWithContext(context.Background())

    backplane := newTestServerSentEventBackplane(melodyhttp.NewServerSentEventHub(melodyhttp.ServerSentEventHubConfig{}), borrowedSource(connection), ServerSentEventBackplaneConfig{
        Exchange: "melody.sse.reopen-publish",
    })

    first, _, firstErr := backplane.ensurePublishChannel(context.Background())
    if nil != firstErr {
        t.Fatalf("first ensurePublishChannel: %v", firstErr)
    }

    first.Close()
    if false == first.IsClosed() {
        t.Fatalf("expected the channel to report closed after Close")
    }

    second, _, secondErr := backplane.ensurePublishChannel(context.Background())
    if nil != secondErr {
        t.Fatalf("second ensurePublishChannel: %v", secondErr)
    }
    if true == second.IsClosed() {
        t.Fatalf("expected a fresh open channel, got a closed one (the stale channel was reused)")
    }
    if second == first {
        t.Fatalf("expected the stale closed channel to be replaced, got the same channel")
    }
}

func TestBackplane_TerminalStopIsReportedThroughTheConfiguredLogger(t *testing.T) {
    dsn := os.Getenv("AMQP_DSN")
    if "" == dsn {
        t.Skip("AMQP_DSN not set; skipping amqp integration test")
    }

    connection, dialErr := amqp091.Dial(dsn)
    if nil != dialErr {
        t.Fatalf("dial: %v", dialErr)
    }

    logger := &recordingBackplaneLogger{}
    hub := melodyhttp.NewServerSentEventHub(melodyhttp.ServerSentEventHubConfig{})

    backplane := newTestServerSentEventBackplane(hub, borrowedSource(connection), ServerSentEventBackplaneConfig{
        Logger: logger,
    })
    defer backplane.CloseWithContext(context.Background())

    _ = connection.Close()

    deadline := time.Now().Add(5 * time.Second)
    for false == logger.sawTerminalStop() {
        if true == time.Now().After(deadline) {
            t.Fatal("expected the terminal listen stop to be reported: the receive half died and the operator must see it")
        }
        time.Sleep(10 * time.Millisecond)
    }
}

type recordingBackplaneLogger struct {
    mutex    sync.Mutex
    messages []string
}

func (instance *recordingBackplaneLogger) Log(level loggingcontract.Level, message string, context loggingcontract.Context) {
    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    instance.messages = append(instance.messages, message)
}
func (instance *recordingBackplaneLogger) Debug(message string, context loggingcontract.Context) {
    instance.Log("", message, context)
}
func (instance *recordingBackplaneLogger) Info(message string, context loggingcontract.Context) {
    instance.Log("", message, context)
}
func (instance *recordingBackplaneLogger) Warning(message string, context loggingcontract.Context) {
    instance.Log("", message, context)
}
func (instance *recordingBackplaneLogger) Error(message string, context loggingcontract.Context) {
    instance.Log("", message, context)
}
func (instance *recordingBackplaneLogger) Emergency(message string, context loggingcontract.Context) {
    instance.Log("", message, context)
}

func (instance *recordingBackplaneLogger) Enabled(level loggingcontract.Level) bool {
    return true
}

func (instance *recordingBackplaneLogger) CauseChainDepth() int {
    return 8
}

func (instance *recordingBackplaneLogger) sawTerminalStop() bool {
    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    for _, message := range instance.messages {
        if true == strings.Contains(message, "permanently stops receiving") {
            return true
        }
    }

    return false
}

/* it bounds the subscription too, several answers of the broker, which a loaded one gives late */
const backplaneTestCallTimeout = time.Second

func awaitBackplaneSubscribed(t *testing.T, backplane *ServerSentEventBackplane) {
    t.Helper()

    deadline := time.Now().Add(5 * time.Second)
    for time.Now().Before(deadline) {
        backplane.mutex.Lock()
        subscribed := nil != backplane.consumeChannel
        backplane.mutex.Unlock()

        if true == subscribed {
            return
        }

        time.Sleep(10 * time.Millisecond)
    }

    t.Fatalf("the backplane never finished subscribing")
}

func TestServerSentEventBackplane_PublishReturnsWithinTheCallTimeoutOnAWedgedWrite(t *testing.T) {
    dsn := amqpDsnOrSkip(t)
    connection, gated := dialGated(t, dsn)

    hub := melodyhttp.NewServerSentEventHub(melodyhttp.ServerSentEventHubConfig{})
    backplane := newTestServerSentEventBackplane(hub, borrowedSource(connection), ServerSentEventBackplaneConfig{
        Exchange:    "melody.sse.test.wedge",
        CallTimeout: bound.Of(backplaneTestCallTimeout),
    })
    awaitBackplaneSubscribed(t, backplane)

    if publishErr := backplane.Publish(newReconnectRuntime(context.Background()), "orders", melodyhttp.ServerSentEvent{Data: "healthy"}); nil != publishErr {
        t.Fatalf("healthy publish: %v", publishErr)
    }

    gated.Wedge()

    outcome := make(chan error, 1)
    go func() { outcome <- backplane.Publish(newReconnectRuntime(context.Background()), "orders", melodyhttp.ServerSentEvent{Data: "wedged"}) }()

    publishErr := awaitOutcome(t, "publish on a wedged write", outcome, 2*time.Second)
    if nil == publishErr {
        t.Fatalf("expected the wedged publish to fail")
    }

    if false == errors.Is(publishErr, errServerSentEventBackplanePublishTimedOut) {
        t.Fatalf("expected the call-timeout sentinel, got: %v", publishErr)
    }

    if 1 != gated.BlockedWrites() {
        t.Fatalf("expected exactly one write to have been blocked, got %d", gated.BlockedWrites())
    }
}

func TestServerSentEventBackplane_ATimedOutPublishOnAnOwnedConnectionRedialsOnTheNextPublish(t *testing.T) {
    dsn := amqpDsnOrSkip(t)
    dialer := newGatedDialer(t, dsn)

    hub := melodyhttp.NewServerSentEventHub(melodyhttp.ServerSentEventHubConfig{})
    backplane := newTestServerSentEventBackplane(hub, FromDialer(dialer.Dial), ServerSentEventBackplaneConfig{
        Exchange:    "melody.sse.test.wedge",
        CallTimeout: bound.Of(backplaneTestCallTimeout),
    })
    defer backplane.CloseWithContext(context.Background())
    awaitBackplaneSubscribed(t, backplane)

    if publishErr := backplane.Publish(newReconnectRuntime(context.Background()), "orders", melodyhttp.ServerSentEvent{Data: "healthy"}); nil != publishErr {
        t.Fatalf("healthy publish: %v", publishErr)
    }

    if 1 != dialer.Dials() {
        t.Fatalf("expected one dial before the wedge, got %d", dialer.Dials())
    }

    dialer.Latest().Wedge()

    outcome := make(chan error, 1)
    go func() { outcome <- backplane.Publish(newReconnectRuntime(context.Background()), "orders", melodyhttp.ServerSentEvent{Data: "wedged"}) }()

    if publishErr := awaitOutcome(t, "publish on a wedged write", outcome, 2*time.Second); nil == publishErr {
        t.Fatalf("expected the wedged publish to fail")
    }

    go func() { outcome <- backplane.Publish(newReconnectRuntime(context.Background()), "orders", melodyhttp.ServerSentEvent{Data: "after-the-wedge"}) }()

    if publishErr := awaitOutcome(t, "publish after the wedge", outcome, 5*time.Second); nil != publishErr {
        t.Fatalf("expected the publish after the wedge to succeed on a fresh connection, got: %v", publishErr)
    }

    if 2 != dialer.Dials() {
        t.Fatalf("expected the wedged connection to have been cut and redialed once, got %d dials", dialer.Dials())
    }
}

func TestServerSentEventBackplane_ACutOwnedConnectionIsLetGoBeforeTheAbandonReturns(t *testing.T) {
    wedge := wedgeAPublishOnAFakeBroker(t)
    redialed := dialFakeBroker(t)

    ctx, cancel := context.WithCancel(context.Background())
    defer cancel()

    dials := 0
    instance := &ServerSentEventBackplane{
        logger:         logging.NewNopLogger(),
        exchange:       "melody.sse.test.wedge",
        callTimeout:    time.Second,
        dialTimeout:    30 * time.Second,
        ctx:            ctx,
        cancel:         cancel,
        ownsConnection: true,
        connection:     wedge.connection,
        publishChannel: wedge.channel,
        consumeChannel: wedge.channel,
        dialer: func(dialContext context.Context) (*Connection, error) {
            dials++

            return ownerOf(redialed.connection), nil
        },
    }
    instance.joinBound = 2 * time.Second

    if abandonErr := instance.abandonWedgedPublish(wedge.connection, wedge.written); false == errors.Is(abandonErr, errServerSentEventBackplanePublishTimedOut) {
        t.Fatalf("expected the publish-timeout sentinel, got %v", abandonErr)
    }

    instance.mutex.Lock()
    connection := instance.connection
    publishChannel := instance.publishChannel
    consumeChannel := instance.consumeChannel
    instance.mutex.Unlock()

    if nil != connection || nil != publishChannel || nil != consumeChannel {
        t.Fatalf("expected the cut connection and its channels let go of, got connection %v publish channel %v consume channel %v", connection, publishChannel, consumeChannel)
    }

    connected, connectErr := instance.liveConnection(context.Background())
    if nil != connectErr {
        t.Fatalf("expected the next publish to redial, got %v", connectErr)
    }

    if redialed.connection != connected || 1 != dials {
        t.Fatalf("expected the next publish to be handed the redialed connection after one dial, got the cut one %v after %d dials", wedge.connection == connected, dials)
    }
}

func TestServerSentEventBackplane_ASecondPublishOnAWedgedCallerOwnedConnectionIsRefusedAtOnce(t *testing.T) {
    dsn := amqpDsnOrSkip(t)
    connection, gated := dialGated(t, dsn)

    hub := melodyhttp.NewServerSentEventHub(melodyhttp.ServerSentEventHubConfig{})
    backplane := newTestServerSentEventBackplane(hub, borrowedSource(connection), ServerSentEventBackplaneConfig{
        Exchange:    "melody.sse.test.wedge",
        CallTimeout: bound.Of(backplaneTestCallTimeout),
    })
    awaitBackplaneSubscribed(t, backplane)

    if publishErr := backplane.Publish(newReconnectRuntime(context.Background()), "orders", melodyhttp.ServerSentEvent{Data: "healthy"}); nil != publishErr {
        t.Fatalf("healthy publish: %v", publishErr)
    }

    gated.Wedge()

    outcome := make(chan error, 1)
    go func() { outcome <- backplane.Publish(newReconnectRuntime(context.Background()), "orders", melodyhttp.ServerSentEvent{Data: "wedged"}) }()

    firstErr := awaitOutcome(t, "publish on a wedged write", outcome, 2*time.Second)
    if false == errorChainContains(firstErr, "did not return within the call timeout on a caller-owned connection") {
        t.Fatalf("expected the first publish to report the call timeout on a caller-owned connection, got: %v", firstErr)
    }

    go func() { outcome <- backplane.Publish(newReconnectRuntime(context.Background()), "orders", melodyhttp.ServerSentEvent{Data: "while-wedged"}) }()

    secondErr := awaitOutcome(t, "publish while wedged", outcome, 2*time.Second)
    if false == errorChainContains(secondErr, "an earlier write is still blocked on this connection") {
        t.Fatalf("expected the second publish to be refused for the earlier blocked write, got: %v", secondErr)
    }

    if 1 != gated.BlockedWrites() {
        t.Fatalf("expected the refusal to reach the socket zero times, got %d blocked writes", gated.BlockedWrites())
    }
}

func TestServerSentEventBackplane_CloseReturnsWhileAPublishWriteIsWedged(t *testing.T) {
    dsn := amqpDsnOrSkip(t)
    dialer := newGatedDialer(t, dsn)

    hub := melodyhttp.NewServerSentEventHub(melodyhttp.ServerSentEventHubConfig{})
    backplane := newTestServerSentEventBackplane(hub, FromDialer(dialer.Dial), ServerSentEventBackplaneConfig{
        Exchange:     "melody.sse.test.wedge",
        CallTimeout:  bound.Of(backplaneTestCallTimeout),
        CloseTimeout: bound.Of(time.Second),
    })
    awaitBackplaneSubscribed(t, backplane)

    if publishErr := backplane.Publish(newReconnectRuntime(context.Background()), "orders", melodyhttp.ServerSentEvent{Data: "healthy"}); nil != publishErr {
        t.Fatalf("healthy publish: %v", publishErr)
    }

    dialer.Latest().Wedge()

    publishOutcome := make(chan error, 1)
    go func() { publishOutcome <- backplane.Publish(newReconnectRuntime(context.Background()), "orders", melodyhttp.ServerSentEvent{Data: "wedged"}) }()

    closeOutcome := make(chan error, 1)
    go func() { closeOutcome <- backplane.CloseWithContext(t.Context()) }()

    awaitOutcome(t, "close while a publish write is wedged", closeOutcome, 3*time.Second)
    awaitOutcome(t, "the wedged publish after close", publishOutcome, 3*time.Second)
}

func TestServerSentEventBackplane_HubShutdownReturnsWhileABroadcastIsWedged(t *testing.T) {
    dsn := amqpDsnOrSkip(t)
    connection, gated := dialGated(t, dsn)

    hub := melodyhttp.NewServerSentEventHub(melodyhttp.ServerSentEventHubConfig{})
    backplane := newTestServerSentEventBackplane(hub, borrowedSource(connection), ServerSentEventBackplaneConfig{
        Exchange:    "melody.sse.test.wedge",
        CallTimeout: bound.Of(backplaneTestCallTimeout),
    })
    awaitBackplaneSubscribed(t, backplane)

    hub.Broadcast(newReconnectRuntime(context.Background()), "orders", melodyhttp.ServerSentEvent{Data: "healthy"})

    gated.Wedge()

    broadcastOutcome := make(chan error, 1)
    go func() {
        hub.Broadcast(newReconnectRuntime(context.Background()), "orders", melodyhttp.ServerSentEvent{Data: "wedged"})
        broadcastOutcome <- nil
    }()

    awaitBlockedWrites(t, gated, 1)

    shutdownOutcome := make(chan error, 1)
    go func() {
        _ = hub.CloseWithContext(context.Background())
        shutdownOutcome <- nil
    }()

    awaitOutcome(t, "hub shutdown while a broadcast is wedged", shutdownOutcome, 3*time.Second)
    awaitOutcome(t, "the wedged broadcast", broadcastOutcome, 3*time.Second)

    if 0 == hub.BackplaneFailures() {
        t.Fatalf("expected the wedged broadcast to be counted as a backplane failure")
    }
}

func TestServerSentEventBackplane_CloseReturnsWhenTheSocketWedgedWhileIdle(t *testing.T) {
    dsn := amqpDsnOrSkip(t)
    dialer := newGatedDialer(t, dsn)

    hub := melodyhttp.NewServerSentEventHub(melodyhttp.ServerSentEventHubConfig{})
    backplane := newTestServerSentEventBackplane(hub, FromDialer(dialer.Dial), ServerSentEventBackplaneConfig{
        Exchange:     "melody.sse.test.wedge",
        CallTimeout:  bound.Of(backplaneTestCallTimeout),
        CloseTimeout: bound.Of(time.Second),
    })
    awaitBackplaneSubscribed(t, backplane)

    if publishErr := backplane.Publish(newReconnectRuntime(context.Background()), "orders", melodyhttp.ServerSentEvent{Data: "healthy"}); nil != publishErr {
        t.Fatalf("healthy publish: %v", publishErr)
    }

    dialer.Latest().Wedge()

    closeOutcome := make(chan error, 1)
    go func() { closeOutcome <- backplane.CloseWithContext(t.Context()) }()

    awaitOutcome(t, "close on a socket that wedged while idle", closeOutcome, 3*time.Second)
}

func TestServerSentEventBackplane_CloseNamesTheBlockedWriteOnAWedgedCallerOwnedConnection(t *testing.T) {
    dsn := amqpDsnOrSkip(t)
    connection, gated := dialGated(t, dsn)

    hub := melodyhttp.NewServerSentEventHub(melodyhttp.ServerSentEventHubConfig{})
    backplane := newTestServerSentEventBackplane(hub, borrowedSource(connection), ServerSentEventBackplaneConfig{
        Exchange:    "melody.sse.test.wedge",
        CallTimeout: bound.Of(backplaneTestCallTimeout),
    })
    awaitBackplaneSubscribed(t, backplane)

    if publishErr := backplane.Publish(newReconnectRuntime(context.Background()), "orders", melodyhttp.ServerSentEvent{Data: "healthy"}); nil != publishErr {
        t.Fatalf("healthy publish: %v", publishErr)
    }

    gated.Wedge()

    publishOutcome := make(chan error, 1)
    go func() { publishOutcome <- backplane.Publish(newReconnectRuntime(context.Background()), "orders", melodyhttp.ServerSentEvent{Data: "wedged"}) }()

    if publishErr := awaitOutcome(t, "publish on a wedged write", publishOutcome, 2*time.Second); nil == publishErr {
        t.Fatalf("expected the wedged publish to fail")
    }

    closeOutcome := make(chan error, 1)
    go func() { closeOutcome <- backplane.CloseWithContext(t.Context()) }()

    closeErr := awaitOutcome(t, "close on a wedged caller-owned connection", closeOutcome, 3*time.Second)
    if false == errorChainContains(closeErr, "left a publish write blocked on a caller-owned connection") {
        t.Fatalf("expected close to name the write it could not end, got: %v", closeErr)
    }
}

func TestServerSentEventBackplane_RefusalKeepsTheChannelForATimedOutWriteAndForAClosingBackplane(t *testing.T) {
    instance := &ServerSentEventBackplane{logger: logging.NewNopLogger()}

    if true == instance.refusalKeepsTheChannel(errors.New("channel is closed")) {
        t.Fatalf("an ordinary failure must let the caller reset the channel it failed on")
    }

    if false == instance.refusalKeepsTheChannel(fmt.Errorf("wrapped: %w", errServerSentEventBackplanePublishTimedOut)) {
        t.Fatalf("a write that ran out of time is still holding the channel; resetting it joins that write")
    }

    instance.mutex.Lock()
    instance.closing = true
    instance.mutex.Unlock()

    if false == instance.refusalKeepsTheChannel(errors.New("channel is closed")) {
        t.Fatalf("a closing backplane has nothing to reopen, so it keeps the channel it has")
    }
}

func TestServerSentEventBackplane_IsClosingAnswersWhileAChannelCloseIsOnAWedgedSocket(t *testing.T) {
    dsn := amqpDsnOrSkip(t)
    connection, gated := dialGated(t, dsn)

    hub := melodyhttp.NewServerSentEventHub(melodyhttp.ServerSentEventHubConfig{})
    backplane := newTestServerSentEventBackplane(hub, borrowedSource(connection), ServerSentEventBackplaneConfig{
        Exchange:    "melody.sse.test.mutex",
        CallTimeout: bound.Of(backplaneTestCallTimeout),
    })
    awaitBackplaneSubscribed(t, backplane)

    channel, _, channelErr := backplane.ensurePublishChannel(context.Background())
    if nil != channelErr {
        t.Fatalf("ensurePublishChannel: %v", channelErr)
    }

    gated.Wedge()

    go backplane.resetPublishChannel(channel)

    awaitBlockedWrites(t, gated, 1)

    answered := make(chan bool, 1)
    go func() { answered <- backplane.isClosing() }()

    select {
    case <-answered:
    case <-time.After(2 * time.Second):
        t.Fatalf("isClosing did not answer while a channel close was on the wedged socket")
    }
}

func backplaneWatchQueueDeliveries(t *testing.T, connection *amqp091.Connection, exchange string) <-chan amqp091.Delivery {
    t.Helper()

    channel, channelErr := connection.Channel()
    if nil != channelErr {
        t.Fatalf("watch channel: %v", channelErr)
    }
    t.Cleanup(func() { _ = channel.Close() })

    queue, declareErr := channel.QueueDeclare("", false, true, true, false, nil)
    if nil != declareErr {
        t.Fatalf("watch queue: %v", declareErr)
    }

    if bindErr := channel.QueueBind(queue.Name, "", exchange, false, nil); nil != bindErr {
        t.Fatalf("watch bind: %v", bindErr)
    }

    deliveries, consumeErr := channel.Consume(queue.Name, "", true, true, false, false, nil)
    if nil != consumeErr {
        t.Fatalf("watch consume: %v", consumeErr)
    }

    return deliveries
}

func TestServerSentEventBackplane_CloseClosesTheChannelsWhenNoWriteIsInFlight(t *testing.T) {
    dsn := amqpDsnOrSkip(t)
    connection, _ := dialGated(t, dsn)

    hub := melodyhttp.NewServerSentEventHub(melodyhttp.ServerSentEventHubConfig{})
    backplane := newTestServerSentEventBackplane(hub, borrowedSource(connection), ServerSentEventBackplaneConfig{
        Exchange:    "melody.sse.test.wedge",
        CallTimeout: bound.Of(backplaneTestCallTimeout),
    })
    awaitBackplaneSubscribed(t, backplane)

    if publishErr := backplane.Publish(newReconnectRuntime(context.Background()), "orders", melodyhttp.ServerSentEvent{Data: "healthy"}); nil != publishErr {
        t.Fatalf("healthy publish: %v", publishErr)
    }

    backplane.mutex.Lock()
    publishChannel := backplane.publishChannel
    consumeChannel := backplane.consumeChannel
    backplane.mutex.Unlock()

    releaseBackplanePublish := holdPublishMutex(t, &backplane.publishMutex)

    closeOutcome := make(chan error, 1)
    go func() { closeOutcome <- backplane.CloseWithContext(t.Context()) }()

    closeErr := awaitOutcome(t, "close with the publish half merely busy", closeOutcome, 5*time.Second)

    releaseBackplanePublish()

    if true == errorChainContains(closeErr, "left a publish write blocked on a caller-owned connection") {
        t.Fatalf("teardown named a blocked write over a socket nothing was ever written to: %v", closeErr)
    }

    if nil == publishChannel || false == publishChannel.IsClosed() {
        t.Fatalf("the publish channel was left open, and the field it lived in is already nil")
    }

    if nil == consumeChannel || false == consumeChannel.IsClosed() {
        t.Fatalf("the consume channel was left open, and the field it lived in is already nil")
    }
}

func TestServerSentEventBackplane_ABroadcastQueuedBehindAnotherIsNotReportedAsAWedgedWrite(t *testing.T) {
    dsn := amqpDsnOrSkip(t)
    connection, _ := dialGated(t, dsn)

    hub := melodyhttp.NewServerSentEventHub(melodyhttp.ServerSentEventHubConfig{})
    backplane := newTestServerSentEventBackplane(hub, borrowedSource(connection), ServerSentEventBackplaneConfig{
        Exchange:    "melody.sse.test.wedge",
        CallTimeout: bound.Of(backplaneTestCallTimeout),
    })
    awaitBackplaneSubscribed(t, backplane)

    if publishErr := backplane.Publish(newReconnectRuntime(context.Background()), "orders", melodyhttp.ServerSentEvent{Data: "healthy"}); nil != publishErr {
        t.Fatalf("healthy publish: %v", publishErr)
    }

    backplane.mutex.Lock()
    publishChannelBefore := backplane.publishChannel
    backplane.mutex.Unlock()

    releaseBackplanePublish := holdPublishMutex(t, &backplane.publishMutex)

    publishOutcome := make(chan error, 1)
    go func() { publishOutcome <- backplane.Publish(newReconnectRuntime(context.Background()), "orders", melodyhttp.ServerSentEvent{Data: "queued"}) }()

    publishErr := awaitOutcome(t, "broadcast queued behind the publish mutex", publishOutcome, 3*time.Second)

    releaseBackplanePublish()

    if nil == publishErr || false == errorChainContains(publishErr, "did not reach the socket within the call timeout") {
        t.Fatalf("expected the refusal to name the queue rather than a blocked write, got: %v", publishErr)
    }

    backplane.mutex.Lock()
    wedged := backplane.wedged
    publishChannelAfter := backplane.publishChannel
    backplane.mutex.Unlock()

    if true == wedged {
        t.Fatalf("a broadcast that never reached the socket marked the whole backplane wedged, so every later broadcast is refused at once")
    }

    if publishChannelBefore != publishChannelAfter {
        t.Fatalf("a broadcast that only stood in the queue reset the publish channel the broadcasts ahead of it were writing on")
    }
}

func TestServerSentEventBackplane_ABroadcastAbandonedWhileQueuedIsNeverWritten(t *testing.T) {
    dsn := amqpDsnOrSkip(t)
    connection, _ := dialGated(t, dsn)

    hub := melodyhttp.NewServerSentEventHub(melodyhttp.ServerSentEventHubConfig{})
    backplane := newTestServerSentEventBackplane(hub, borrowedSource(connection), ServerSentEventBackplaneConfig{
        Exchange:    "melody.sse.test.wedge",
        CallTimeout: bound.Of(backplaneTestCallTimeout),
    })
    awaitBackplaneSubscribed(t, backplane)

    if publishErr := backplane.Publish(newReconnectRuntime(context.Background()), "orders", melodyhttp.ServerSentEvent{Data: "healthy"}); nil != publishErr {
        t.Fatalf("healthy publish: %v", publishErr)
    }

    deliveries := backplaneWatchQueueDeliveries(t, connection, "melody.sse.test.wedge")

    releaseBackplanePublish := holdPublishMutex(t, &backplane.publishMutex)

    publishOutcome := make(chan error, 1)
    go func() { publishOutcome <- backplane.Publish(newReconnectRuntime(context.Background()), "orders", melodyhttp.ServerSentEvent{Data: "abandoned"}) }()

    if publishErr := awaitOutcome(t, "broadcast abandoned while queued", publishOutcome, 3*time.Second); nil == publishErr {
        t.Fatalf("expected the queued broadcast to be refused")
    }

    releaseBackplanePublish()

    awaitNoPublishGoroutine(t, "(*ServerSentEventBackplane).publishOnce.func", 3*time.Second)

    if publishErr := backplane.Publish(newReconnectRuntime(context.Background()), "orders", melodyhttp.ServerSentEvent{Data: "fence"}); nil != publishErr {
        t.Fatalf("fence publish: %v", publishErr)
    }

    fenceTerm := time.After(3 * time.Second)

    for {
        select {
        case delivery, open := <-deliveries:
            if false == open {
                t.Fatalf("the watching queue's delivery channel closed before the fence arrived")
            }

            body := string(delivery.Body)

            if true == strings.Contains(body, `"abandoned"`) {
                t.Fatalf("the broadcast the caller was told had failed was published anyway: %s", body)
            }

            if true == strings.Contains(body, `"fence"`) {
                return
            }
        case <-fenceTerm:
            t.Fatalf("the fence published after the abandoned broadcast never reached the watching queue")
        }
    }
}

func TestServerSentEventBackplane_CloseWaitsForACallerOwnedChannelCloseBeyondTheCallTimeout(t *testing.T) {
    dsn := amqpDsnOrSkip(t)
    connection, gated := dialGated(t, dsn)

    hub := melodyhttp.NewServerSentEventHub(melodyhttp.ServerSentEventHubConfig{})
    backplane := newTestServerSentEventBackplane(hub, borrowedSource(connection), ServerSentEventBackplaneConfig{
        Exchange:    "melody.sse.test.slowclose",
        CallTimeout: bound.Of(backplaneTestCallTimeout),
    })
    awaitBackplaneSubscribed(t, backplane)

    gated.HoldReplies()
    go func() {
        time.Sleep(600 * time.Millisecond)
        gated.ReleaseReplies()
    }()

    closeOutcome := make(chan error, 1)
    go func() { closeOutcome <- backplane.CloseWithContext(t.Context()) }()

    if closeErr := awaitOutcome(t, "close over a broker that answers the channel close late", closeOutcome, 5*time.Second); nil != closeErr {
        t.Fatalf("a channel close the broker answered three call timeouts later was reported as a failure: %v", closeErr)
    }
}

func TestServerSentEventBackplane_ResolveExpiredWriteAnswersAWriteThatAlreadyReturned(t *testing.T) {
    dsn := amqpDsnOrSkip(t)
    dialer := newGatedDialer(t, dsn)

    hub := melodyhttp.NewServerSentEventHub(melodyhttp.ServerSentEventHubConfig{})
    backplane := newTestServerSentEventBackplane(hub, FromDialer(dialer.Dial), ServerSentEventBackplaneConfig{
        Exchange:    "melody.sse.test.wedge",
        CallTimeout: bound.Of(backplaneTestCallTimeout),
    })
    awaitBackplaneSubscribed(t, backplane)

    if publishErr := backplane.Publish(newReconnectRuntime(context.Background()), "orders", melodyhttp.ServerSentEvent{Data: "healthy"}); nil != publishErr {
        t.Fatalf("healthy publish: %v", publishErr)
    }

    backplane.mutex.Lock()
    connection := backplane.connection
    backplane.mutex.Unlock()

    if nil == connection || true == connection.IsClosed() {
        t.Fatalf("the backplane must own a live connection for this to mean anything")
    }

    written := make(chan struct{})
    close(written)

    finished := errors.New("the outcome the write itself produced")
    outcome := make(chan error, 1)
    outcome <- finished

    if resolvedErr := backplane.resolveExpiredWrite(nil, written, outcome); false == errors.Is(resolvedErr, finished) {
        t.Fatalf("expected the write's own outcome, got: %v", resolvedErr)
    }

    if true == connection.IsClosed() {
        t.Fatalf("a write that had already returned was abandoned: the owned connection was cut under a broadcast that was done")
    }
}

func TestServerSentEventBackplane_AnOwnedConnectionClosesUnderCloseTimeout(t *testing.T) {
    cases := []struct {
        callTimeout  time.Duration
        closeTimeout time.Duration
    }{
        {callTimeout: time.Millisecond, closeTimeout: 600 * time.Millisecond},
        {callTimeout: time.Hour, closeTimeout: 300 * time.Millisecond},
    }

    for _, testCase := range cases {
        fake := dialFakeBroker(t)

        backplaneContext, backplaneCancel := context.WithCancel(context.Background())
        backplane := &ServerSentEventBackplane{
            logger:         logging.NewNopLogger(),
            connection:     fake.connection,
            ownsConnection: true,
            hub:            melodyhttp.NewServerSentEventHub(melodyhttp.ServerSentEventHubConfig{}),
            exchange:       "melody.sse.test.close.stretch",
            ctx:            backplaneContext,
            cancel:         backplaneCancel,
            callTimeout:    testCase.callTimeout,
            dialTimeout:    30 * time.Second,
            publishHalf:    publishHalf{joinBound: testCase.closeTimeout},
        }

        started := time.Now()
        closeOutcome := make(chan error, 1)
        go func() { closeOutcome <- backplane.CloseWithContext(t.Context()) }()

        awaitArmedDeadline(t, fake.gated)

        stretch := fake.gated.Deadline().Sub(started)
        if stretch < testCase.closeTimeout-50*time.Millisecond || stretch > testCase.closeTimeout+500*time.Millisecond {
            t.Fatalf("call timeout %s, close timeout %s: the owned connection's close armed a stretch of %s", testCase.callTimeout, testCase.closeTimeout, stretch)
        }

        if closeErr := awaitOutcome(t, "close of an owned connection the broker never answers", closeOutcome, testCase.closeTimeout+3*time.Second); nil == closeErr {
            t.Fatalf("a close the broker never answered was reported clean")
        }
    }
}

func TestServerSentEventBackplane_CloseGivesAnOwnedConnectionItsHandshakeWhenNothingIsInFlight(t *testing.T) {
    dsn := amqpDsnOrSkip(t)
    dialer := newGatedDialer(t, dsn)

    hub := melodyhttp.NewServerSentEventHub(melodyhttp.ServerSentEventHubConfig{})
    backplane := newTestServerSentEventBackplane(hub, FromDialer(dialer.Dial), ServerSentEventBackplaneConfig{
        Exchange:    "melody.sse.test.wedge",
        CallTimeout: bound.Of(backplaneTestCallTimeout),
    })
    awaitBackplaneSubscribed(t, backplane)

    if publishErr := backplane.Publish(newReconnectRuntime(context.Background()), "orders", melodyhttp.ServerSentEvent{Data: "healthy"}); nil != publishErr {
        t.Fatalf("healthy publish: %v", publishErr)
    }

    releaseBackplanePublish := holdPublishMutex(t, &backplane.publishMutex)

    closeOutcome := make(chan error, 1)
    go func() { closeOutcome <- backplane.CloseWithContext(t.Context()) }()

    closeErr := awaitOutcome(t, "close of an owned connection with the publish half busy", closeOutcome, 5*time.Second)

    releaseBackplanePublish()

    if nil != closeErr {
        t.Fatalf("the close handshake was cut off over a socket nothing was written to: %v", closeErr)
    }
}

func TestServerSentEventBackplane_CloseWithContextClosesAnOwnedConnectionUnderACancelledContext(t *testing.T) {
    dsn := amqpDsnOrSkip(t)
    dialer := newGatedDialer(t, dsn)

    hub := melodyhttp.NewServerSentEventHub(melodyhttp.ServerSentEventHubConfig{})
    backplane := newTestServerSentEventBackplane(hub, FromDialer(dialer.Dial), ServerSentEventBackplaneConfig{
        Exchange:    "melody.sse.test.spent",
        CallTimeout: bound.Of(backplaneTestCallTimeout),
    })
    awaitBackplaneSubscribed(t, backplane)

    if false == backplane.ownsConnection {
        t.Fatalf("this test needs a backplane that OWNS its connection; it measures the owned branch")
    }

    cancelledContext, cancel := context.WithCancel(context.Background())
    cancel()

    if _, hasDeadline := cancelledContext.Deadline(); true == hasDeadline {
        t.Fatalf("this test needs a cancellation with NO deadline, this context carries one")
    }

    closeOutcome := make(chan error, 1)
    go func() { closeOutcome <- backplane.CloseWithContext(cancelledContext) }()

    if closeErr := awaitOutcome(t, "close of a healthy owned connection under a cancellation", closeOutcome, 5*time.Second); nil != closeErr {
        t.Fatalf("a healthy owned connection closed under a cancellation reported a failure: %v", closeErr)
    }
}

func TestServerSentEventBackplane_CloseWithContextClosesAnOwnedConnectionUnderASpentDeadline(t *testing.T) {
    dsn := amqpDsnOrSkip(t)
    dialer := newGatedDialer(t, dsn)

    hub := melodyhttp.NewServerSentEventHub(melodyhttp.ServerSentEventHubConfig{})
    backplane := newTestServerSentEventBackplane(hub, FromDialer(dialer.Dial), ServerSentEventBackplaneConfig{
        Exchange:    "melody.sse.test.spent.deadline",
        CallTimeout: bound.Of(backplaneTestCallTimeout),
    })
    awaitBackplaneSubscribed(t, backplane)

    spentContext, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
    defer cancel()

    closeOutcome := make(chan error, 1)
    go func() { closeOutcome <- backplane.CloseWithContext(spentContext) }()

    if closeErr := awaitOutcome(t, "close of a healthy owned connection under a spent deadline", closeOutcome, 5*time.Second); nil != closeErr {
        t.Fatalf("a healthy owned connection closed under a spent deadline reported a failure: %v", closeErr)
    }
}

func TestServerSentEventBackplane_CloseWithContextStillReportsACutWedgedWrite(t *testing.T) {
    dsn := amqpDsnOrSkip(t)
    dialer := newGatedDialer(t, dsn)

    hub := melodyhttp.NewServerSentEventHub(melodyhttp.ServerSentEventHubConfig{})
    backplane := newTestServerSentEventBackplane(hub, FromDialer(dialer.Dial), ServerSentEventBackplaneConfig{
        Exchange:    "melody.sse.test.spent.wedged",
        CallTimeout: bound.Of(backplaneTestCallTimeout),
    })
    awaitBackplaneSubscribed(t, backplane)

    if false == backplane.ownsConnection {
        t.Fatalf("this test needs a backplane that OWNS its connection; it measures the cut of the owned branch")
    }

    gated := dialer.Latest()
    if nil == gated {
        t.Fatalf("the gated connection was never recorded; there is no socket to wedge")
    }

    if publishErr := backplane.Publish(newReconnectRuntime(context.Background()), "orders", melodyhttp.ServerSentEvent{Data: "healthy"}); nil != publishErr {
        t.Fatalf("the healthy publish failed, so nothing below measures a wedged one: %v", publishErr)
    }

    gated.Wedge()

    publishing := make(chan error, 1)
    go func() { publishing <- backplane.Publish(newReconnectRuntime(context.Background()), "orders", melodyhttp.ServerSentEvent{Data: "wedged"}) }()

    deadline := time.Now().Add(2 * time.Second)
    for 0 == backplane.writesInFlight.Load() {
        if true == time.Now().After(deadline) {
            t.Fatalf("the publish never reached the socket; there is nothing wedged for the close to cut")
        }

        time.Sleep(5 * time.Millisecond)
    }

    if 0 != gated.BlockedWrites() && 0 == backplane.writesInFlight.Load() {
        t.Fatalf("the write in flight ended before the close; the measurement would be of a free publish half")
    }

    spentContext, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
    defer cancel()

    closeOutcome := make(chan error, 1)
    go func() { closeOutcome <- backplane.CloseWithContext(spentContext) }()

    closeErr := awaitOutcome(t, "close of an owned connection with a wedged write", closeOutcome, 5*time.Second)

    <-publishing

    if nil == closeErr {
        t.Fatalf("a cut wedged write was reported as a clean close")
    }
}

func TestNewServerSentEventBackplane_ResolvesEveryLimitToItsDefault(t *testing.T) {
    hub := melodyhttp.NewServerSentEventHub(melodyhttp.ServerSentEventHubConfig{})
    backplane := newTestServerSentEventBackplane(hub, FromDialer(refusingDialer), ServerSentEventBackplaneConfig{})
    defer backplane.CloseWithContext(context.Background())

    if time.Second != backplane.callTimeout || closeJoinTimeout != backplane.joinBound || defaultReconnect != backplane.reconnect {
        t.Fatalf("expected call timeout 1s, close timeout 30s and the default reconnect, got %s / %s / %+v", backplane.callTimeout, backplane.joinBound, backplane.reconnect)
    }
}

func TestNewServerSentEventBackplane_AGivenConfigReachesTheBackplane(t *testing.T) {
    hub := melodyhttp.NewServerSentEventHub(melodyhttp.ServerSentEventHubConfig{})
    logger := &recordingBackplaneLogger{}
    backplane := newTestServerSentEventBackplane(hub, FromDialer(refusingDialer), ServerSentEventBackplaneConfig{
        Exchange:     "melody.custom",
        Logger:       logger,
        Reconnect:    ReconnectConfig{Backoff: bound.Backoff{Factor: 3}},
        CallTimeout:  bound.Of(250 * time.Millisecond),
        CloseTimeout: bound.Of(4 * time.Second),
    })
    defer backplane.CloseWithContext(context.Background())

    if 250*time.Millisecond != backplane.callTimeout || 4*time.Second != backplane.joinBound || 3.0 != backplane.reconnect.Factor {
        t.Fatalf("expected 250ms / 4s / 3, got %s / %s / %v", backplane.callTimeout, backplane.joinBound, backplane.reconnect.Factor)
    }

    if "melody.custom" != backplane.exchange || logger != backplane.logger {
        t.Fatalf("expected the given exchange and logger, got %q / %v", backplane.exchange, backplane.logger)
    }
}

func TestNewServerSentEventBackplane_RefusesANilHubNamingTheArgument(t *testing.T) {
    cases := []struct {
        name     string
        build    func()
        argument string
    }{
        {"a nil hub", func() {
            newTestServerSentEventBackplane(nil, FromDialer(refusingDialer), ServerSentEventBackplaneConfig{})
        }, "hub"},
        {"a nil hub through a provider", func() {
            NewProvider("melody", ProviderConfig{}).NewServerSentEventBackplane(nil, FromDialer(refusingDialer), ServerSentEventBackplaneConfig{})
        }, "hub"},
    }

    for _, testCase := range cases {
        t.Run(testCase.name, func(t *testing.T) {
            expectPanicNamingTheArgument(t, testCase.argument, testCase.build)
        })
    }
}

func TestNewServerSentEventBackplane_ATypedNilLoggerIsRefused(t *testing.T) {
    hub := melodyhttp.NewServerSentEventHub(melodyhttp.ServerSentEventHubConfig{})
    var typedNil *recordingBackplaneLogger

    expectPanicNamingField(t, "ServerSentEventBackplaneConfig.Logger", func() {
        newTestServerSentEventBackplane(hub, FromDialer(refusingDialer), ServerSentEventBackplaneConfig{Logger: typedNil})
    })
}

func TestServerSentEventBackplane_AnAbsentLoggerRecordsATerminalStopOnTheEmergencyLogger(t *testing.T) {
    hub := melodyhttp.NewServerSentEventHub(melodyhttp.ServerSentEventHubConfig{})

    /* built inside the capture, so its background dial cannot open the emergency logger on the real stderr first */
    written := captureStandardError(t, func() {
        backplane := newTestServerSentEventBackplane(hub, FromDialer(refusingDialer), ServerSentEventBackplaneConfig{})
        defer backplane.CloseWithContext(context.Background())

        backplane.logError("amqp backplane receive stopped for good", errors.New("channel gone"))
        backplane.logError("amqp backplane publish failed", errors.New("broker away"))
    })

    if false == strings.Contains(written, "amqp backplane receive stopped for good") || false == strings.Contains(written, "amqp backplane publish failed") {
        t.Fatalf("expected the terminal stop and the failure on the emergency logger, got %q", written)
    }
}

func TestNewServerSentEventBackplane_ARefusedLimitLeavesTheHubWithoutABackplane(t *testing.T) {
    cases := []struct {
        name   string
        config ServerSentEventBackplaneConfig
        field  string
    }{
        {name: "call timeout zero", config: ServerSentEventBackplaneConfig{CallTimeout: bound.Of(time.Duration(0))}, field: "ServerSentEventBackplaneConfig.CallTimeout"},
        {name: "call timeout below the minimum", config: ServerSentEventBackplaneConfig{CallTimeout: bound.Of(time.Microsecond)}, field: "ServerSentEventBackplaneConfig.CallTimeout"},
        {name: "call timeout unlimited", config: ServerSentEventBackplaneConfig{CallTimeout: bound.UnlimitedDuration()}, field: "ServerSentEventBackplaneConfig.CallTimeout"},
        {name: "close timeout unlimited", config: ServerSentEventBackplaneConfig{CloseTimeout: bound.UnlimitedDuration()}, field: "ServerSentEventBackplaneConfig.CloseTimeout"},
        {name: "reconnect factor below one", config: ServerSentEventBackplaneConfig{Reconnect: ReconnectConfig{Backoff: bound.Backoff{Factor: 0.5}}}, field: "ReconnectConfig.Backoff.Factor"},
    }

    for _, testCase := range cases {
        t.Run(testCase.name, func(t *testing.T) {
            hub := melodyhttp.NewServerSentEventHub(melodyhttp.ServerSentEventHubConfig{})
            config := testCase.config

            expectPanicNamingField(t, testCase.field, func() {
                newTestServerSentEventBackplane(hub, refusingSource(), config)
            })

            hub.Broadcast(newReconnectRuntime(context.Background()), "orders", melodyhttp.ServerSentEvent{Data: "probe"})
            if 0 != hub.BackplaneFailures() {
                t.Fatalf("expected a refused config to leave the hub without a backplane, but a broadcast reached one")
            }
        })
    }

    hub := melodyhttp.NewServerSentEventHub(melodyhttp.ServerSentEventHubConfig{})
    backplane := newTestServerSentEventBackplane(hub, FromDialer(refusingDialer), ServerSentEventBackplaneConfig{})
    defer backplane.CloseWithContext(context.Background())

    hub.Broadcast(newReconnectRuntime(context.Background()), "orders", melodyhttp.ServerSentEvent{Data: "probe"})
    if 0 == hub.BackplaneFailures() {
        t.Fatalf("expected the control's broadcast to reach the installed backplane and fail over the refusing dialer")
    }
}

func TestProviderNewServerSentEventBackplane_InheritsTheProvidersReconnectAndCloseTimeout(t *testing.T) {
    provider := NewProvider("melody", ProviderConfig{Reconnect: ReconnectConfig{Backoff: bound.Backoff{Initial: bound.Of(2 * time.Second)}}, CloseTimeout: bound.Of(6 * time.Second)})
    hub := melodyhttp.NewServerSentEventHub(melodyhttp.ServerSentEventHubConfig{})
    backplane := provider.NewServerSentEventBackplane(hub, FromDialer(refusingDialer), ServerSentEventBackplaneConfig{})
    defer backplane.CloseWithContext(context.Background())

    if 2*time.Second != backplane.reconnect.Initial || 6*time.Second != backplane.joinBound {
        t.Fatalf("expected the provider's 2s initial backoff and 6s close timeout, got %s / %s", backplane.reconnect.Initial, backplane.joinBound)
    }
}

func TestServerSentEventBackplane_CloseWithContextReturnsWithinTheDeadlineWhileTheClientShutdownIsStalled(t *testing.T) {
    wedge := wedgeAPublishOnAFakeBroker(t)
    wedge.beginClientShutdown(t)

    backplaneContext, backplaneCancel := context.WithCancel(context.Background())
    backplane := &ServerSentEventBackplane{
        dialTimeout:    30 * time.Second,
        logger:         logging.NewNopLogger(),
        connection:     wedge.connection,
        ownsConnection: true,
        publishChannel: wedge.channel,
        hub:            melodyhttp.NewServerSentEventHub(melodyhttp.ServerSentEventHubConfig{}),
        exchange:       "melody.sse.test.fake.broker",
        ctx:            backplaneContext,
        cancel:         backplaneCancel,
    }

    holdPublishMutex(t, &backplane.publishMutex)
    backplane.writesInFlight.Add(1)
    defer backplane.writesInFlight.Add(-1)

    bound := 500 * time.Millisecond
    closeContext, cancel := context.WithTimeout(context.Background(), bound)
    defer cancel()

    closeOutcome := make(chan error, 1)
    started := time.Now()
    go func() { closeOutcome <- backplane.CloseWithContext(closeContext) }()

    select {
    case closeErr := <-closeOutcome:
        t.Logf("close returned after %s under a deadline of %s: %v", time.Since(started), bound, closeErr)

        if nil == closeErr {
            t.Fatal("expected the close that could not finish reported")
        }
    case <-time.After(bound + 2*time.Second):
        t.Fatalf("the close did not return within the deadline %s plus two seconds; it is held behind the client's stalled shutdown", bound)
    }
}

func TestServerSentEventBackplane_ARedialOverAWedgedPublishChannelDoesNotHoldTheMutex(t *testing.T) {
    wedge := wedgeAPublishOnAFakeBroker(t)
    wedge.beginClientShutdown(t)

    fresh := dialFakeBroker(t)

    ctx, cancel := context.WithCancel(context.Background())
    defer cancel()

    instance := &ServerSentEventBackplane{
        dialTimeout:    30 * time.Second,
        logger:         logging.NewNopLogger(),
        connection:     wedge.connection,
        ownsConnection: true,
        publishChannel: wedge.channel,
        dialer:         func(dialContext context.Context) (*Connection, error) { return ownerOf(fresh.connection), nil },
        reconnect:      defaultReconnect,
        ctx:            ctx,
        cancel:         cancel,
    }
    instance.joinBound = 5 * time.Second

    redialed := make(chan error, 1)
    started := time.Now()
    go func() {
        _, redialErr := instance.liveConnection(context.Background())
        redialed <- redialErr
    }()

    select {
    case redialErr := <-redialed:
        if nil != redialErr {
            t.Fatalf("expected the redial to succeed, got %v", redialErr)
        }
    case <-time.After(time.Second):
        t.Fatal("the redial did not return within a second; it waits on the close of the wedged channel")
    }

    t.Logf("the redial returned after %s", time.Since(started))

    answered := make(chan bool, 1)
    go func() { answered <- instance.isClosing() }()

    select {
    case <-answered:
    case <-time.After(100 * time.Millisecond):
        t.Fatal("isClosing did not answer while the old channel's close is pending; the mutex is held")
    }
}

func TestServerSentEventBackplane_CloseWithContextReturnsWithinTheDeadlineWhenAnEarlierCutHasNotFreedTheWrite(t *testing.T) {
    wedge := wedgeAPublishOnAFakeBroker(t)
    wedge.beginUnfreedCut(t, 4*time.Second)

    backplaneContext, backplaneCancel := context.WithCancel(context.Background())
    backplane := &ServerSentEventBackplane{
        logger:         logging.NewNopLogger(),
        connection:     wedge.connection,
        ownsConnection: true,
        publishChannel: wedge.channel,
        hub:            melodyhttp.NewServerSentEventHub(melodyhttp.ServerSentEventHubConfig{}),
        exchange:       "melody.sse.test.fake.broker",
        ctx:            backplaneContext,
        cancel:         backplaneCancel,
        callTimeout:    200 * time.Millisecond,
        dialTimeout:    30 * time.Second,
    }

    holdPublishMutex(t, &backplane.publishMutex)
    backplane.writesInFlight.Add(1)
    defer backplane.writesInFlight.Add(-1)

    bound := 500 * time.Millisecond
    closeContext, cancel := context.WithTimeout(context.Background(), bound)
    defer cancel()

    closeOutcome := make(chan error, 1)
    started := time.Now()
    go func() { closeOutcome <- backplane.CloseWithContext(closeContext) }()

    select {
    case closeErr := <-closeOutcome:
        t.Logf("close returned after %s under a deadline of %s: %v", time.Since(started), bound, closeErr)
    case <-time.After(bound + time.Second):
        t.Fatalf("the close did not return within the deadline %s plus one second; the channel close is parked on the mutex the unfreed write holds", bound)
    }
}

func TestServerSentEventBackplane_CloseNamesTheWriteLeftBlockedOnAConnectionAnEarlierAbandonCut(t *testing.T) {
    wedge := wedgeAPublishOnAFakeBroker(t)
    wedge.beginClientShutdown(t)

    backplaneContext, backplaneCancel := context.WithCancel(context.Background())
    backplane := &ServerSentEventBackplane{
        logger:         logging.NewNopLogger(),
        connection:     wedge.connection,
        ownsConnection: true,
        publishChannel: wedge.channel,
        hub:            melodyhttp.NewServerSentEventHub(melodyhttp.ServerSentEventHubConfig{}),
        exchange:       "melody.sse.test.fake.broker",
        ctx:            backplaneContext,
        cancel:         backplaneCancel,
        callTimeout:    200 * time.Millisecond,
        dialTimeout:    30 * time.Second,
    }
    backplane.joinBound = 300 * time.Millisecond

    holdPublishMutex(t, &backplane.publishMutex)
    backplane.writesInFlight.Add(1)
    defer backplane.writesInFlight.Add(-1)

    if abandonErr := backplane.abandonWedgedPublish(wedge.connection, wedge.written); nil == abandonErr || false == strings.Contains(abandonErr.Error(), "the write has not returned") {
        t.Fatalf("expected a cut that did not free the write, got %v", abandonErr)
    }

    closeContext, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
    defer cancel()

    closeErr := backplane.CloseWithContext(closeContext)
    if nil == closeErr || false == strings.Contains(closeErr.Error(), "the owned connection, already cut") {
        t.Fatalf("expected the close to name the write left blocked on the cut connection, got %v", closeErr)
    }
}

func TestServerSentEventBackplane_ADialThatLandsAfterCloseBeganIsClosedOffTheCallersPathUnderCloseTimeout(t *testing.T) {
    fake := dialFakeBroker(t)

    var backplane *ServerSentEventBackplane
    backplane = &ServerSentEventBackplane{
        logger:      logging.NewNopLogger(),
        ctx:         context.Background(),
        callTimeout: time.Hour,
        dialTimeout: 30 * time.Second,
        dialer: func(dialContext context.Context) (*Connection, error) {
            backplane.mutex.Lock()
            backplane.closing = true
            backplane.mutex.Unlock()

            fake.gated.Wedge()

            return ownerOf(fake.connection), nil
        },
        publishHalf: publishHalf{joinBound: time.Second},
    }

    connectOutcome := make(chan error, 1)
    go func() {
        _, connectErr := backplane.liveConnection(context.Background())
        connectOutcome <- connectErr
    }()

    select {
    case connectErr := <-connectOutcome:
        if nil == connectErr {
            t.Fatal("expected liveConnection to refuse a dial that landed after Close began")
        }
    case <-time.After(300 * time.Millisecond):
        t.Fatal("liveConnection did not return before the late connection's close budget ran out; the close is held on the wedged socket")
    }

    select {
    case <-fake.gated.closed:
    case <-time.After(3 * time.Second):
        t.Fatal("the late connection's socket was never closed; the dial that landed after Close began is leaked")
    }
}

func TestServerSentEventBackplane_ADialThatLandsAfterTheCancellationIsClosedWithinOneCloseTimeout(t *testing.T) {
    fake := dialFakeBroker(t)

    release := make(chan struct{})
    backplaneContext, cancel := context.WithCancel(context.Background())
    backplane := &ServerSentEventBackplane{
        logger:      logging.NewNopLogger(),
        ctx:         backplaneContext,
        cancel:      cancel,
        callTimeout: time.Hour,
        dialTimeout: 30 * time.Second,
        publishHalf: publishHalf{joinBound: 200 * time.Millisecond},
        dialer: func(dialContext context.Context) (*Connection, error) {
            <-release

            fake.gated.Wedge()

            return ownerOf(fake.connection), nil
        },
    }

    dialOutcome := make(chan error, 1)
    go func() {
        _, dialErr := backplane.dialWithContext()
        dialOutcome <- dialErr
    }()

    cancel()

    select {
    case dialErr := <-dialOutcome:
        if nil == dialErr {
            t.Fatal("expected the cancelled dial to report the cancellation")
        }
    case <-time.After(time.Second):
        t.Fatal("the cancellation did not interrupt the dial")
    }

    close(release)

    select {
    case <-fake.gated.closed:
    case <-time.After(2 * time.Second):
        t.Fatal("the late connection's socket was never closed; its close is parked behind a write the broker never reads")
    }
}

func TestServerSentEventBackplane_TheFirstDialIsNotAReconnect(t *testing.T) {
    ctx, cancel := context.WithCancel(context.Background())
    defer cancel()

    instance := &ServerSentEventBackplane{
        dialTimeout: 30 * time.Second,
        logger:      logging.NewNopLogger(),
        ctx:         ctx,
        cancel:      cancel,
        dialer: func(dialContext context.Context) (*Connection, error) {
            return nil, errors.New("dial refused")
        },
        publishHalf: publishHalf{joinBound: closeJoinTimeout},
    }

    _, firstErr := instance.liveConnection(context.Background())
    if nil == firstErr || "amqp sse backplane first dial failed" != firstErr.Error() {
        t.Fatalf("expected the first dial named, got %v", firstErr)
    }

    instance.connectedOnce = true

    _, reconnectErr := instance.liveConnection(context.Background())
    if nil == reconnectErr || "amqp sse backplane reconnect dial failed" != reconnectErr.Error() {
        t.Fatalf("expected the reconnect named after a connection was held, got %v", reconnectErr)
    }
}

func TestServerSentEventBackplane_APanickingDialerIsAnsweredAsADialFailure(t *testing.T) {
    ctx, cancel := context.WithCancel(context.Background())
    defer cancel()

    instance := &ServerSentEventBackplane{
        dialTimeout: 30 * time.Second,
        logger:      logging.NewNopLogger(),
        ctx:         ctx,
        cancel:      cancel,
        dialer: func(dialContext context.Context) (*Connection, error) {
            panic("the application's dialer exploded")
        },
        publishHalf: publishHalf{joinBound: closeJoinTimeout},
    }

    _, dialErr := instance.liveConnection(context.Background())
    if nil == dialErr || "amqp sse backplane first dial failed" != dialErr.Error() {
        t.Fatalf("expected the dial failure, got %v", dialErr)
    }

    if cause := errors.Unwrap(dialErr); nil == cause || "amqp sse backplane dialer panicked" != cause.Error() {
        t.Fatalf("expected the dialer's panic as the cause, got %v", cause)
    }
}

func TestServerSentEventBackplane_PublishReturnsOnACyclicChainFromTheDialer(t *testing.T) {
    ctx, cancel := context.WithCancel(context.Background())
    defer cancel()

    instance := &ServerSentEventBackplane{
        dialTimeout: 30 * time.Second,
        logger:      logging.NewNopLogger(),
        ctx:         ctx,
        cancel:      cancel,
        dialer: func(dialContext context.Context) (*Connection, error) {
            return nil, newCyclicChainError()
        },
    }

    assertReturnsOnACyclicChain(t, func() {
        if publishErr := instance.Publish(newReconnectRuntime(context.Background()), "topic", melodyhttp.ServerSentEvent{}); nil == publishErr {
            t.Error("expected the dialer's refusal")
        }
    })
}

func TestServerSentEventBackplane_ListenReturnsOnACyclicChainFromTheDialer(t *testing.T) {
    ctx, cancel := context.WithCancel(context.Background())
    defer cancel()

    dialed := make(chan struct{}, 1)
    instance := &ServerSentEventBackplane{
        dialTimeout: 30 * time.Second,
        logger:      logging.NewNopLogger(),
        reconnect:   defaultReconnect,
        ctx:         ctx,
        cancel:      cancel,
        dialer: func(dialContext context.Context) (*Connection, error) {
            select {
            case dialed <- struct{}{}:
            default:
            }

            return nil, newCyclicChainError()
        },
    }

    instance.wait.Add(1)

    assertReturnsOnACyclicChain(t, func() {
        go func() {
            <-dialed
            cancel()
        }()

        instance.listen()
    })
}

func TestServerSentEventBackplane_ListenGrowsTheWaitOverConsecutiveSubscribeFailures(t *testing.T) {
    ctx, cancel := context.WithCancel(context.Background())
    defer cancel()

    var mutex sync.Mutex
    dialedAt := make([]time.Time, 0, 4)
    instance := &ServerSentEventBackplane{
        logger:      logging.NewNopLogger(),
        exchange:    "melody.sse.test.growth",
        callTimeout: time.Second,
        dialTimeout: 30 * time.Second,
        reconnect:   bound.ResolvedBackoff{Initial: 20 * time.Millisecond, Max: 10 * time.Second, Factor: 2},
        ctx:         ctx,
        cancel:      cancel,
        dialer: func(dialContext context.Context) (*Connection, error) {
            mutex.Lock()
            dialedAt = append(dialedAt, time.Now())
            if 4 <= len(dialedAt) {
                cancel()
            }
            mutex.Unlock()

            return nil, exception.NewError("dial refused", nil, nil)
        },
    }

    instance.wait.Add(1)

    done := make(chan struct{})
    go func() {
        instance.listen()
        close(done)
    }()

    select {
    case <-done:
    case <-time.After(5 * time.Second):
        cancel()
        t.Fatal("listen did not return after the fourth dial")
    }

    mutex.Lock()
    defer mutex.Unlock()

    if 4 > len(dialedAt) {
        t.Fatalf("expected four dials, got %d", len(dialedAt))
    }

    for index, minimum := range []time.Duration{20 * time.Millisecond, 40 * time.Millisecond, 80 * time.Millisecond} {
        if gap := dialedAt[index+1].Sub(dialedAt[index]); gap < minimum {
            t.Fatalf("expected wait %d to have grown to %s, waited %s", index+1, minimum, gap)
        }
    }
}

func TestServerSentEventBackplane_ASubscriptionThatLivedTheInitialBackoffResubscribesAtOnce(t *testing.T) {
    dsn := os.Getenv("AMQP_DSN")
    if "" == dsn {
        t.Skip("AMQP_DSN not set; skipping amqp integration test")
    }

    connections := make(chan *amqp091.Connection, 8)
    dialedAt := make(chan time.Time, 8)

    backplane := newTestServerSentEventBackplane(melodyhttp.NewServerSentEventHub(melodyhttp.ServerSentEventHubConfig{}), FromDialer(func(dialContext context.Context) (*Connection, error) {
        dialedAt <- time.Now()

        connection, dialErr := amqp091.Dial(dsn)
        if nil == dialErr {
            connections <- connection
        }

        return ownerOf(connection), dialErr
    }), ServerSentEventBackplaneConfig{
        Exchange:  "melody.sse.test.reset",
        Reconnect: ReconnectConfig{Backoff: bound.Backoff{Initial: bound.Of(1200 * time.Millisecond), Max: bound.Of(10 * time.Second)}},
    })
    defer backplane.CloseWithContext(context.Background())

    var connection *amqp091.Connection
    select {
    case <-dialedAt:
        connection = <-connections
    case <-time.After(10 * time.Second):
        t.Fatal("the backplane never dialed")
    }

    time.Sleep(1600 * time.Millisecond)

    droppedAt := time.Now()
    if dropErr := connection.Close(); nil != dropErr {
        t.Fatalf("drop connection: %v", dropErr)
    }

    select {
    case redialedAt := <-dialedAt:
        /* a redial that waited the 1.2s initial backoff fails the 750ms budget */
        if gap := redialedAt.Sub(droppedAt); 750*time.Millisecond <= gap {
            t.Fatalf("expected a subscription that lived the initial backoff to resubscribe at once, waited %s", gap)
        }
    case <-time.After(10 * time.Second):
        t.Fatal("the backplane never redialed")
    }
}

func TestServerSentEventBackplane_AClosedBackplaneCancelsADialInFlight(t *testing.T) {
    started := make(chan struct{}, 1)
    observed := make(chan error, 1)

    backplane := newTestServerSentEventBackplane(melodyhttp.NewServerSentEventHub(melodyhttp.ServerSentEventHubConfig{}), FromDialer(cancellableDialer(started, observed)), ServerSentEventBackplaneConfig{Exchange: "melody.amqp.v4.sse.cancel"})

    select {
    case <-started:
    case <-time.After(5 * time.Second):
        t.Fatal("the listener never dialed")
    }

    closeStarted := time.Now()
    _ = backplane.CloseWithContext(context.Background())

    select {
    case dialErr := <-observed:
        if false == errors.Is(dialErr, context.Canceled) {
            t.Fatalf("expected the dial's context cancelled, got %v", dialErr)
        }
    case <-time.After(2 * time.Second):
        t.Fatal("the close did not cancel the dial in flight")
    }

    if elapsed := time.Since(closeStarted); 2*time.Second <= elapsed {
        t.Fatalf("expected the close to return at once, it took %s", elapsed)
    }
}

func TestServerSentEventBackplane_PublishIsCappedByCallTimeoutWithinTheCallersContext(t *testing.T) {
    queuedBehindAHeldPublish := func(t *testing.T, callTimeout time.Duration, runtimeInstance containercontract.Runtime) (error, time.Duration, *ServerSentEventBackplane, *amqp091.Channel) {
        dsn := amqpDsnOrSkip(t)
        connection, _ := dialGated(t, dsn)

        hub := melodyhttp.NewServerSentEventHub(melodyhttp.ServerSentEventHubConfig{})
        backplane := newTestServerSentEventBackplane(hub, borrowedSource(connection), ServerSentEventBackplaneConfig{
            Exchange:    "melody.sse.test.wedge",
            CallTimeout: bound.Of(callTimeout),
        })
        awaitBackplaneSubscribed(t, backplane)

        if publishErr := backplane.Publish(newReconnectRuntime(context.Background()), "orders", melodyhttp.ServerSentEvent{Data: "healthy"}); nil != publishErr {
            t.Fatalf("healthy publish: %v", publishErr)
        }

        backplane.mutex.Lock()
        publishChannelBefore := backplane.publishChannel
        backplane.mutex.Unlock()

        releaseBackplanePublish := holdPublishMutex(t, &backplane.publishMutex)
        defer releaseBackplanePublish()

        started := time.Now()
        publishOutcome := make(chan error, 1)
        go func() { publishOutcome <- backplane.Publish(runtimeInstance, "orders", melodyhttp.ServerSentEvent{Data: "queued"}) }()

        publishErr := awaitOutcome(t, "broadcast queued behind the publish mutex", publishOutcome, 3*time.Second)

        return publishErr, time.Since(started), backplane, publishChannelBefore
    }

    t.Run("the call timeout caps a caller's context without a deadline", func(t *testing.T) {
        publishErr, waited, _, _ := queuedBehindAHeldPublish(t, backplaneTestCallTimeout, newReconnectRuntime(context.Background()))

        if false == errors.Is(publishErr, errServerSentEventBackplanePublishTimedOut) || backplaneTestCallTimeout-50*time.Millisecond > waited {
            t.Fatalf("expected the call timeout to end the turn, got %v after %v", publishErr, waited)
        }
    })

    t.Run("the caller's earlier deadline wins over the call timeout", func(t *testing.T) {
        callerContext, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
        defer cancel()

        publishErr, waited, backplane, publishChannelBefore := queuedBehindAHeldPublish(t, time.Hour, newReconnectRuntime(callerContext))

        if false == errors.Is(publishErr, errServerSentEventBackplanePublishCallerDone) || false == errors.Is(publishErr, context.DeadlineExceeded) {
            t.Fatalf("expected the caller's deadline to end the turn, got %v", publishErr)
        }

        if 2*time.Second < waited {
            t.Fatalf("expected the turn to end at the caller's deadline, waited %v", waited)
        }

        backplane.mutex.Lock()
        wedged := backplane.wedged
        publishChannelAfter := backplane.publishChannel
        backplane.mutex.Unlock()

        if true == wedged || publishChannelBefore != publishChannelAfter {
            t.Fatalf("a turn the caller gave up on touched no socket: expected the channel kept and nothing wedged, wedged %v", wedged)
        }
    })
}

func TestServerSentEventBackplane_PublishRefusesADoneContextBeforeMarshalling(t *testing.T) {
    ctx, cancel := context.WithCancel(context.Background())
    defer cancel()

    dials := 0
    instance := &ServerSentEventBackplane{
        dialTimeout: 30 * time.Second,
        logger:      logging.NewNopLogger(),
        ctx:         ctx,
        cancel:      cancel,
        dialer: func(dialContext context.Context) (*Connection, error) {
            dials++

            return nil, errors.New("no broker")
        },
    }

    cause := errors.New("the request went away")
    callerContext, cancelCaller := context.WithCancelCause(context.Background())
    cancelCaller(cause)

    publishErr := instance.Publish(newReconnectRuntime(callerContext), "orders", melodyhttp.ServerSentEvent{Data: "x"})
    if nil == publishErr || "sse backplane publish refused: the caller's context is done" != publishErr.Error() || false == errors.Is(publishErr, cause) {
        t.Fatalf("expected the done-context refusal carrying its cause, got %v", publishErr)
    }

    if 0 != dials {
        t.Fatalf("expected no dial under a done context, got %d", dials)
    }
}

func TestServerSentEventBackplane_PublishRefusesANilRuntimeNamingTheDoor(t *testing.T) {
    ctx, cancel := context.WithCancel(context.Background())
    defer cancel()

    instance := &ServerSentEventBackplane{logger: logging.NewNopLogger(), ctx: ctx, cancel: cancel}

    publishErr := instance.Publish(nil, "orders", melodyhttp.ServerSentEvent{Data: "x"})
    if nil == publishErr || "amqp.ServerSentEventBackplane.Publish" != exception.LogContext(publishErr, exception.LogContextOptions{})["door"] {
        t.Fatalf("expected the nil runtime refused naming the door, got %v", publishErr)
    }
}

func TestServerSentEventBackplane_AQueuedPublishEndsWhenTheBackplaneCloses(t *testing.T) {
    dsn := amqpDsnOrSkip(t)
    connection, _ := dialGated(t, dsn)

    hub := melodyhttp.NewServerSentEventHub(melodyhttp.ServerSentEventHubConfig{})
    backplane := newTestServerSentEventBackplane(hub, borrowedSource(connection), ServerSentEventBackplaneConfig{
        Exchange:    "melody.sse.test.wedge",
        CallTimeout: bound.Of(time.Hour),
    })
    awaitBackplaneSubscribed(t, backplane)

    if publishErr := backplane.Publish(newReconnectRuntime(context.Background()), "orders", melodyhttp.ServerSentEvent{Data: "healthy"}); nil != publishErr {
        t.Fatalf("healthy publish: %v", publishErr)
    }

    releaseBackplanePublish := holdPublishMutex(t, &backplane.publishMutex)
    defer releaseBackplanePublish()

    publishOutcome := make(chan error, 1)
    go func() { publishOutcome <- backplane.Publish(newReconnectRuntime(context.Background()), "orders", melodyhttp.ServerSentEvent{Data: "queued"}) }()

    backplane.cancel()

    if publishErr := awaitOutcome(t, "broadcast queued while the backplane closes", publishOutcome, 3*time.Second); nil == publishErr {
        t.Fatalf("expected the queued broadcast to be refused once the backplane closed")
    }
}

type endingAfterFirstCheckContext struct {
    context.Context
    checks atomic.Int64
}

func (instance *endingAfterFirstCheckContext) Err() error {
    if 1 == instance.checks.Add(1) {
        return nil
    }

    return context.Canceled
}

func TestServerSentEventBackplane_AFailedDialIsNotRetriedByThePublish(t *testing.T) {
    ctx, cancel := context.WithCancel(context.Background())
    defer cancel()

    var dials atomic.Int64
    instance := &ServerSentEventBackplane{
        logger:      logging.NewNopLogger(),
        ctx:         ctx,
        cancel:      cancel,
        reconnect:   defaultReconnect,
        callTimeout: time.Second,
        dialTimeout: 30 * time.Second,
        dialer: func(dialContext context.Context) (*Connection, error) {
            dials.Add(1)

            return nil, errors.New("no broker")
        },
    }

    publishErr := instance.Publish(newReconnectRuntime(&endingAfterFirstCheckContext{Context: context.Background()}), "orders", melodyhttp.ServerSentEvent{Data: "x"})
    if nil == publishErr || false == exception.ChainIs(publishErr, errServerSentEventBackplaneDialFailed) {
        t.Fatalf("expected the dial failure answered, got %v", publishErr)
    }

    if 1 != dials.Load() {
        t.Fatalf("expected one dial and no retry, got %d", dials.Load())
    }
}

func TestServerSentEventBackplane_AThirdMajorMessageIsTranslatedOrDroppedByTheSupportedVersions(t *testing.T) {
    thirdMajorMessage := []byte(`{"origin":"another-instance","topic":"orders","event":{"Id":"1","Event":"tick","Data":"from-v3","Retry":0}}`)

    for _, testCase := range []struct {
        name      string
        supported []serializercontract.FormatVersion
        delivered bool
    }{
        {name: "the default", supported: nil, delivered: true},
        {name: "the current version alone", supported: []serializercontract.FormatVersion{serializercontract.FormatVersion4}, delivered: false},
    } {
        hub := melodyhttp.NewServerSentEventHub(melodyhttp.ServerSentEventHubConfig{})
        logger := &recordingBackplaneLogger{}
        backplane := newTestServerSentEventBackplane(hub, FromDialer(refusingDialer), ServerSentEventBackplaneConfig{Logger: logger, SupportedFormatVersions: testCase.supported})

        subscriber := subscribeTestTopic(t, hub, "orders")

        backplane.handle(thirdMajorMessage)

        select {
        case event := <-subscriber.Events():
            if false == testCase.delivered || "from-v3" != event.Data || "tick" != event.Event || "1" != event.Id {
                t.Fatalf("%s: unexpected delivery %+v", testCase.name, event)
            }
        case <-time.After(200 * time.Millisecond):
            if true == testCase.delivered {
                t.Fatalf("%s: expected the third major's message delivered", testCase.name)
            }
        }

        backplane.handle(thirdMajorMessage)
        backplane.handle(thirdMajorMessage)
        logger.mutex.Lock()
        for _, message := range logger.messages {
            if true == strings.Contains(message, "could not decode") {
                logger.mutex.Unlock()
                t.Fatalf("%s: expected no decode error line for a third-major message, got %q", testCase.name, message)
            }
        }
        logger.mutex.Unlock()

        hub.Unsubscribe(subscriber)
        _ = backplane.CloseWithContext(context.Background())
    }
}

func TestNewServerSentEventBackplane_RefusesASupportedFormatVersionWithoutATranslatorNamingTheField(t *testing.T) {
    hub := melodyhttp.NewServerSentEventHub(melodyhttp.ServerSentEventHubConfig{})

    expectPanicNamingField(t, "ServerSentEventBackplaneConfig.SupportedFormatVersions", func() {
        newTestServerSentEventBackplane(hub, FromDialer(refusingDialer), ServerSentEventBackplaneConfig{SupportedFormatVersions: []serializercontract.FormatVersion{2}})
    })
}

func TestServerSentEventBackplane_ClosingAReplacedBackplaneLeavesItsSuccessorInstalled(t *testing.T) {
    hub := melodyhttp.NewServerSentEventHub(melodyhttp.ServerSentEventHubConfig{})
    replaced := newTestServerSentEventBackplane(hub, FromDialer(refusingDialer), ServerSentEventBackplaneConfig{})

    if clearErr := hub.ClearBackplane(context.Background()); nil != clearErr {
        t.Fatalf("clear: %v", clearErr)
    }

    successor := newTestServerSentEventBackplane(hub, FromDialer(refusingDialer), ServerSentEventBackplaneConfig{})
    defer successor.CloseWithContext(context.Background())

    if closeErr := replaced.CloseWithContext(context.Background()); nil != closeErr {
        t.Fatalf("close of the replaced backplane: %v", closeErr)
    }

    hub.Broadcast(newReconnectRuntime(context.Background()), "orders", melodyhttp.ServerSentEvent{Data: "probe"})
    if 0 == hub.BackplaneFailures() {
        t.Fatalf("expected the replaced backplane's close to leave its successor installed, but no broadcast reached it")
    }
}

func TestServerSentEventBackplane_ABroadcastWaitingForItsTurnWhenTheCloseBeginsIsRefusedAsClosing(t *testing.T) {
    dsn := amqpDsnOrSkip(t)
    connection, _ := dialGated(t, dsn)

    hub := melodyhttp.NewServerSentEventHub(melodyhttp.ServerSentEventHubConfig{})
    backplane := newTestServerSentEventBackplane(hub, borrowedSource(connection), ServerSentEventBackplaneConfig{
        Exchange:    "melody.sse.test.wedge",
        CallTimeout: bound.Of(10 * time.Second),
    })
    awaitBackplaneSubscribed(t, backplane)
    defer backplane.CloseWithContext(context.Background())

    releaseBackplanePublish := holdPublishMutex(t, &backplane.publishMutex)
    defer releaseBackplanePublish()

    publishOutcome := make(chan error, 1)
    go func() { publishOutcome <- backplane.Publish(newReconnectRuntime(context.Background()), "orders", melodyhttp.ServerSentEvent{Data: "queued"}) }()

    time.Sleep(100 * time.Millisecond)
    backplane.cancel()

    publishErr := awaitOutcome(t, "broadcast queued when the close began", publishOutcome, 3*time.Second)
    if nil == publishErr || false == errorChainContains(publishErr, "amqp sse backplane is closing") || true == errorChainContains(publishErr, "within the call timeout") {
        t.Fatalf("expected the refusal to name the close rather than the call timeout, got: %v", publishErr)
    }
}

func TestServerSentEventBackplane_APublishWaitingOnADialInFlightKeepsItsCallTimeoutAndItsCallersContext(t *testing.T) {
    dialInFlight := func(t *testing.T, callTimeout time.Duration) *ServerSentEventBackplane {
        started := make(chan struct{}, 4)
        observed := make(chan error, 4)

        backplane := newTestServerSentEventBackplane(melodyhttp.NewServerSentEventHub(melodyhttp.ServerSentEventHubConfig{}), FromDialer(cancellableDialer(started, observed)), ServerSentEventBackplaneConfig{
            Exchange:    "melody.amqp.v4.sse.dial.wait",
            CallTimeout: bound.Of(callTimeout),
        })
        t.Cleanup(func() { _ = backplane.CloseWithContext(context.Background()) })

        select {
        case <-started:
        case <-time.After(5 * time.Second):
            t.Fatal("the listener never dialed")
        }

        return backplane
    }

    t.Run("the call timeout ends the wait", func(t *testing.T) {
        backplane := dialInFlight(t, 200*time.Millisecond)

        started := time.Now()
        publishOutcome := make(chan error, 1)
        go func() {
            publishOutcome <- backplane.Publish(newReconnectRuntime(context.Background()), "orders", melodyhttp.ServerSentEvent{Data: "waiting"})
        }()

        publishErr := awaitOutcome(t, "publish waiting on the dial in flight", publishOutcome, 3*time.Second)
        if false == errors.Is(publishErr, errServerSentEventBackplanePublishTimedOut) || 150*time.Millisecond > time.Since(started) {
            t.Fatalf("expected the call timeout to end the wait, got %v after %v", publishErr, time.Since(started))
        }
    })

    t.Run("the caller's context ends the wait", func(t *testing.T) {
        backplane := dialInFlight(t, time.Hour)

        callerContext, cancelCaller := context.WithCancel(context.Background())
        publishOutcome := make(chan error, 1)
        go func() {
            publishOutcome <- backplane.Publish(newReconnectRuntime(callerContext), "orders", melodyhttp.ServerSentEvent{Data: "waiting"})
        }()

        time.Sleep(100 * time.Millisecond)
        cancelCaller()

        publishErr := awaitOutcome(t, "publish waiting on the dial in flight", publishOutcome, 3*time.Second)
        if false == errors.Is(publishErr, errServerSentEventBackplanePublishCallerDone) || false == errors.Is(publishErr, context.Canceled) {
            t.Fatalf("expected the caller's context to end the wait, got %v", publishErr)
        }
    })
}

func TestServerSentEventBackplane_APublishWhoseChannelOpenIsNotAnsweredEndsWithinTheCallTimeout(t *testing.T) {
    dsn := amqpDsnOrSkip(t)
    connection, gated := dialGated(t, dsn)

    hub := melodyhttp.NewServerSentEventHub(melodyhttp.ServerSentEventHubConfig{})
    backplane := newTestServerSentEventBackplane(hub, borrowedSource(connection), ServerSentEventBackplaneConfig{
        Exchange:    "melody.sse.test.channelopen",
        CallTimeout: bound.Of(backplaneTestCallTimeout),
    })
    awaitBackplaneSubscribed(t, backplane)
    defer backplane.CloseWithContext(context.Background())

    gated.HoldReplies()
    time.AfterFunc(5*time.Second, gated.ReleaseReplies)

    started := time.Now()
    publishErr := backplane.Publish(newReconnectRuntime(context.Background()), "orders", melodyhttp.ServerSentEvent{Data: "held"})
    elapsed := time.Since(started)
    gated.ReleaseReplies()

    if 2*time.Second < elapsed || nil == publishErr {
        t.Fatalf("expected the publish ended within the call timeout at its channel open, got %v after %s", publishErr, elapsed)
    }
}

func TestServerSentEventBackplane_ALostSubscriptionIsJournaledBeforeItsResubscription(t *testing.T) {
    dsn := amqpDsnOrSkip(t)
    connection, _ := dialGated(t, dsn)

    logger := &recordingBackplaneLogger{}
    hub := melodyhttp.NewServerSentEventHub(melodyhttp.ServerSentEventHubConfig{})
    backplane := newTestServerSentEventBackplane(hub, borrowedSource(connection), ServerSentEventBackplaneConfig{
        Exchange: "melody.sse.test.resubscribe",
        Logger:   logger,
    })
    defer backplane.CloseWithContext(context.Background())
    awaitBackplaneSubscribed(t, backplane)

    backplane.mutex.Lock()
    consumeChannel := backplane.consumeChannel
    backplane.mutex.Unlock()
    _ = consumeChannel.Close()

    deadline := time.Now().Add(5 * time.Second)
    for false == logger.saw("deliveries closed, re-subscribing") {
        if true == time.Now().After(deadline) {
            t.Fatal("expected the lost subscription journaled")
        }

        time.Sleep(10 * time.Millisecond)
    }
}

func (instance *recordingBackplaneLogger) saw(fragment string) bool {
    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    for _, message := range instance.messages {
        if true == strings.Contains(message, fragment) {
            return true
        }
    }

    return false
}

func TestServerSentEventBackplane_OneChannelOpenIsLeftPendingPerConnectionAndTheNextPublishesAreRefusedAtOnce(t *testing.T) {
    dsn := amqpDsnOrSkip(t)
    connection, gated := dialGated(t, dsn)
    defer gated.ReleaseReplies()

    const publishes = 8

    hub := melodyhttp.NewServerSentEventHub(melodyhttp.ServerSentEventHubConfig{})
    backplane := newTestServerSentEventBackplane(hub, borrowedSource(connection), ServerSentEventBackplaneConfig{
        Exchange:    "melody.sse.test.channelopenpending",
        CallTimeout: bound.Of(time.Second),
    })
    awaitBackplaneSubscribed(t, backplane)
    defer backplane.CloseWithContext(context.Background())

    publish := func() error {
        return backplane.Publish(newReconnectRuntime(context.Background()), "orders", melodyhttp.ServerSentEvent{Data: "pending"})
    }

    gated.HoldReplies()

    /* the publish's own call timeout and the open's budget are one length, so either may end the open first */
    if publishErr := publish(); false == exception.ChainIs(publishErr, errChannelOpenTimedOut) && false == exception.ChainIs(publishErr, errServerSentEventBackplanePublishTimedOut) {
        t.Fatalf("expected the first publish ended by the call timeout at its channel open, got %v", publishErr)
    }

    started := time.Now()
    for index := 1; index < publishes; index++ {
        if publishErr := publish(); false == errors.Is(publishErr, ErrChannelOpenPending) {
            t.Fatalf("expected every further publish refused with ErrChannelOpenPending, got %v", publishErr)
        }
    }

    /* a refusal that waited out the 1s call timeout fails the 700ms budget even alone */
    if elapsed := time.Since(started); 700*time.Millisecond < elapsed {
        t.Fatalf("expected the further publishes refused at once, took %s", elapsed)
    }

    if pending := backplane.channelOpens.pendingOn(connection); 1 != pending {
        t.Fatalf("expected one channel open pending on the connection, got %d", pending)
    }

    gated.ReleaseReplies()

    deadline := time.Now().Add(5 * time.Second)
    for 0 != backplane.channelOpens.pendingOn(connection) {
        if true == time.Now().After(deadline) {
            t.Fatal("expected the pending open settled once the broker answered")
        }

        time.Sleep(10 * time.Millisecond)
    }

    if publishErr := publish(); nil != publishErr {
        t.Fatalf("expected a publish to work once the pending open settled, got %v", publishErr)
    }
}

func TestServerSentEventBackplane_APublishStartingADialWaitsForItOnlyAsLongAsTheCallTimeout(t *testing.T) {
    ctx, cancel := context.WithCancel(context.Background())
    defer cancel()

    release := make(chan struct{})
    defer close(release)

    var dials atomic.Int64
    instance := &ServerSentEventBackplane{
        logger:      logging.NewNopLogger(),
        ctx:         ctx,
        cancel:      cancel,
        reconnect:   defaultReconnect,
        callTimeout: 100 * time.Millisecond,
        dialTimeout: 30 * time.Second,
        publishHalf: publishHalf{joinBound: closeJoinTimeout},
        dialer: func(dialContext context.Context) (*Connection, error) {
            dials.Add(1)
            /* a broker dropping the packets: the dial answers only at its own timeout */
            <-release

            return nil, errors.New("dial timed out")
        },
    }

    startedAt := time.Now()
    publishErr := instance.Publish(newReconnectRuntime(context.Background()), "orders", melodyhttp.ServerSentEvent{Data: "x"})
    if nil == publishErr {
        t.Fatalf("expected the publish refused while the dial is pending")
    }

    if elapsed := time.Since(startedAt); 2*time.Second < elapsed {
        t.Fatalf("expected the publish released at its call timeout, held %s", elapsed)
    }

    if 1 != dials.Load() {
        t.Fatalf("expected one dial for the publish, got %d", dials.Load())
    }
}

func TestServerSentEventBackplane_ANilCloseContextClosesWithoutADeadline(t *testing.T) {
    hub := melodyhttp.NewServerSentEventHub(melodyhttp.ServerSentEventHubConfig{})
    backplane := newTestServerSentEventBackplane(hub, FromDialer(func(dialContext context.Context) (*Connection, error) {
        return nil, errors.New("no broker")
    }), ServerSentEventBackplaneConfig{})

    if closeErr := backplane.CloseWithContext(nil); nil != closeErr {
        t.Fatalf("expected a nil close context read as one without a deadline, got %v", closeErr)
    }
}

type brokenBackplaneLogger struct{ loggingcontract.Logger }

func (instance brokenBackplaneLogger) Error(string, loggingcontract.Context) { panic("logger broke") }

func TestServerSentEventBackplane_ALoggerThatPanicsDoesNotEndTheListener(t *testing.T) {
    backplane := &ServerSentEventBackplane{logger: brokenBackplaneLogger{logging.NewNopLogger()}, hub: melodyhttp.NewServerSentEventHub(melodyhttp.ServerSentEventHubConfig{}), origin: "own"}

    backplane.handle([]byte("{"))
}
