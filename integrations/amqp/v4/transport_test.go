package amqp

import (
    "bufio"
    "context"
    "encoding/json"
    "errors"
    "fmt"
    "math"
    "os"
    "os/exec"
    "strconv"
    "strings"
    "sync"
    "sync/atomic"
    "testing"
    "time"

    "github.com/precision-soft/melody/v4/bound"
    clicontract "github.com/precision-soft/melody/v4/cli/contract"
    "github.com/precision-soft/melody/v4/container"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/container/runtime"
    "github.com/precision-soft/melody/v4/exception"
    "github.com/precision-soft/melody/v4/logging"
    loggingcontract "github.com/precision-soft/melody/v4/logging/contract"
    melodymessagebus "github.com/precision-soft/melody/v4/messagebus"
    messagebuscontract "github.com/precision-soft/melody/v4/messagebus/contract"
    melodyserializer "github.com/precision-soft/melody/v4/serializer"
    serializercontract "github.com/precision-soft/melody/v4/serializer/contract"
    amqp091 "github.com/rabbitmq/amqp091-go"
)

type reconnectMessage struct {
    Id int
}

type closeUnblockMessage struct {
    Id int
}

type closeJoinMessage struct {
    Id int
}

type blockingDeserializer struct {
    inner   serializercontract.Serializer
    once    sync.Once
    entered chan struct{}
    release chan struct{}
}

func newBlockingDeserializer() *blockingDeserializer {
    return &blockingDeserializer{
        inner:   melodyserializer.NewJsonSerializer(),
        entered: make(chan struct{}),
        release: make(chan struct{}),
    }
}

func (instance *blockingDeserializer) Serialize(value any) ([]byte, error) {
    return instance.inner.Serialize(value)
}

func (instance *blockingDeserializer) Deserialize(payload []byte, target any) error {
    instance.once.Do(func() {
        close(instance.entered)
    })

    <-instance.release

    return instance.inner.Deserialize(payload, target)
}

func (instance *blockingDeserializer) ContentType() string {
    return instance.inner.ContentType()
}

var _ serializercontract.Serializer = (*blockingDeserializer)(nil)

var _ loggingcontract.Logger = (*recordingLogger)(nil)

func awaitClosedOutput(t *testing.T, out <-chan messagebuscontract.Envelope) {
    t.Helper()

    select {
    case _, open := <-out:
        if true == open {
            t.Fatalf("expected out to be closed without delivering a message")
        }
    case <-time.After(2 * time.Second):
        t.Fatalf("expected consumeLoop to close out")
    }
}

func drainedToDeadLetter(t *testing.T, connection *amqp091.Connection, deadLetterQueue string, timeout time.Duration) bool {
    t.Helper()

    channel, channelErr := connection.Channel()
    if nil != channelErr {
        t.Fatalf("open inspection channel: %v", channelErr)
    }
    defer channel.Close()

    deadline := time.After(timeout)
    for {
        select {
        case <-deadline:
            return false
        default:
            message, ok, getErr := channel.Get(deadLetterQueue, true)
            if nil != getErr {
                t.Fatalf("get from dead-letter queue: %v", getErr)
            }

            if true == ok {
                _ = message

                return true
            }

            time.Sleep(100 * time.Millisecond)
        }
    }
}

func TestTransport_SendReceiveAck(t *testing.T) {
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

    registry := NewMessageRegistry()
    RegisterMessage[testMessage](registry, "amqp.test.message")

    transport := newTestTransport("melody.amqp.v4.test", registry, borrowedSource(connection), TransportConfig{
        Prefetch: bound.Of(10),
    })

    ctx, cancel := context.WithCancel(context.Background())
    defer cancel()

    serviceContainer := container.NewContainer(container.ContainerConfig{})
    runtimeInstance := runtime.NewRun(ctx, serviceContainer.NewScope())
    defer transport.CloseWithContext(context.Background())

    sent := []testMessage{
        {Id: 1, Name: "one"},
        {Id: 2, Name: "two"},
    }

    for _, messageInstance := range sent {
        sendErr := transport.Send(runtimeInstance, melodymessagebus.NewEnvelope(messageInstance, nil))
        if nil != sendErr {
            t.Fatalf("send: %v", sendErr)
        }
    }

    queueSubscription, receiveErr := transport.Receive(runtimeInstance)
    if nil != receiveErr {
        t.Fatalf("receive: %v", receiveErr)
    }

    queue := queueSubscription.Envelopes()

    received := make(map[int]string)
    timeout := time.After(10 * time.Second)

    for len(received) < len(sent) {
        select {
        case envelopeInstance := <-queue:
            messageInstance, isType := envelopeInstance.Message().(testMessage)
            if false == isType {
                t.Fatalf("unexpected message type %T", envelopeInstance.Message())
            }

            received[messageInstance.Id] = messageInstance.Name

            ackErr := transport.Ack(runtimeInstance, envelopeInstance)
            if nil != ackErr {
                t.Fatalf("ack: %v", ackErr)
            }
        case <-timeout:
            t.Fatalf("timed out waiting for messages, received=%v", received)
        }
    }

    if "one" != received[1] || "two" != received[2] {
        t.Fatalf("unexpected payloads: %v", received)
    }
}

func TestTransport_AnUndelayedRequeueReachesTheTransportsOwnQueueAloneOnASharedExchange(t *testing.T) {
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

    registry := NewMessageRegistry()
    RegisterMessage[testMessage](registry, "amqp.test.requeue.shared")

    queueName := "melody.amqp.v4.requeue.shared"
    transport := newTestTransport(queueName, registry, borrowedSource(connection), TransportConfig{
        Prefetch:   bound.Of(1),
        Exchange:   queueName + ".exchange",
        RoutingKey: "shared",
    })

    channel, channelErr := connection.Channel()
    if nil != channelErr {
        t.Fatalf("channel: %v", channelErr)
    }
    defer channel.Close()

    otherQueue := queueName + ".other"

    clearQueues := func() {
        cleanupChannel, cleanupErr := connection.Channel()
        if nil != cleanupErr {
            return
        }
        defer cleanupChannel.Close()

        _, _ = cleanupChannel.QueueDelete(otherQueue, false, false, false)
        _, _ = cleanupChannel.QueuePurge(queueName, false)
    }
    clearQueues()
    defer clearQueues()

    ctx, cancel := context.WithCancel(context.Background())
    defer cancel()

    serviceContainer := container.NewContainer(container.ContainerConfig{})
    runtimeInstance := runtime.NewRun(ctx, serviceContainer.NewScope())
    defer transport.CloseWithContext(context.Background())

    if _, _, _, channelErr := transport.ensurePublishChannel(ctx); nil != channelErr {
        t.Fatalf("open the transport's channel: %v", channelErr)
    }

    if _, declareErr := channel.QueueDeclare(otherQueue, true, false, false, false, nil); nil != declareErr {
        t.Fatalf("declare the other queue: %v", declareErr)
    }

    if bindErr := channel.QueueBind(otherQueue, "shared", transport.exchange, false, nil); nil != bindErr {
        t.Fatalf("bind the other queue: %v", bindErr)
    }

    if sendErr := transport.Send(runtimeInstance, melodymessagebus.NewEnvelope(testMessage{Id: 1, Name: "shared"}, nil)); nil != sendErr {
        t.Fatalf("send: %v", sendErr)
    }

    queueSubscription, receiveErr := transport.Receive(runtimeInstance)
    if nil != receiveErr {
        t.Fatalf("receive: %v", receiveErr)
    }

    queue := queueSubscription.Envelopes()

    first := receiveWithin(t, queue, 10*time.Second)
    if nackErr := transport.Nack(runtimeInstance, first.WithStamps([]messagebuscontract.Stamp{melodymessagebus.RedeliveryStamp{Count: 1}}), messagebuscontract.NackOptions{Requeue: true}); nil != nackErr {
        t.Fatalf("nack requeue: %v", nackErr)
    }

    second := receiveWithin(t, queue, 10*time.Second)
    if 1 != melodymessagebus.RedeliveryCount(second) {
        t.Fatalf("expected the requeued message back on the transport's queue, got count %d", melodymessagebus.RedeliveryCount(second))
    }

    if ackErr := transport.Ack(runtimeInstance, second); nil != ackErr {
        t.Fatalf("ack: %v", ackErr)
    }

    time.Sleep(200 * time.Millisecond)

    inspected, inspectErr := channel.QueueDeclarePassive(otherQueue, false, false, false, false, nil)
    if nil != inspectErr {
        t.Fatalf("inspect the other queue: %v", inspectErr)
    }

    if 1 != inspected.Messages {
        t.Fatalf("expected the other queue to hold only the send's copy, got %d messages", inspected.Messages)
    }
}

func TestTransport_RequeuePersistsRedeliveryCountThenDeadLetters(t *testing.T) {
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

    registry := NewMessageRegistry()
    RegisterMessage[testMessage](registry, "amqp.test.retry")

    queueName := "melody.amqp.v4.retry"
    transport := newTestTransport(queueName, registry, borrowedSource(connection), TransportConfig{
        Prefetch: bound.Of(1),
    })

    ctx, cancel := context.WithCancel(context.Background())
    defer cancel()

    serviceContainer := container.NewContainer(container.ContainerConfig{})
    runtimeInstance := runtime.NewRun(ctx, serviceContainer.NewScope())
    defer transport.CloseWithContext(context.Background())

    if sendErr := transport.Send(runtimeInstance, melodymessagebus.NewEnvelope(testMessage{Id: 1, Name: "retry"}, nil)); nil != sendErr {
        t.Fatalf("send: %v", sendErr)
    }

    queueSubscription, receiveErr := transport.Receive(runtimeInstance)
    if nil != receiveErr {
        t.Fatalf("receive: %v", receiveErr)
    }

    queue := queueSubscription.Envelopes()

    first := receiveWithin(t, queue, 10*time.Second)
    if 0 != melodymessagebus.RedeliveryCount(first) {
        t.Fatalf("expected initial redelivery count 0, got %d", melodymessagebus.RedeliveryCount(first))
    }

    retried := first.WithStamps([]messagebuscontract.Stamp{melodymessagebus.RedeliveryStamp{Count: 1}})
    if nackErr := transport.Nack(runtimeInstance, retried, messagebuscontract.NackOptions{Requeue: true}); nil != nackErr {
        t.Fatalf("nack requeue: %v", nackErr)
    }

    second := receiveWithin(t, queue, 10*time.Second)
    if 1 != melodymessagebus.RedeliveryCount(second) {
        t.Fatalf("expected persisted redelivery count 1, got %d", melodymessagebus.RedeliveryCount(second))
    }

    if nackErr := transport.Nack(runtimeInstance, second, messagebuscontract.NackOptions{}); nil != nackErr {
        t.Fatalf("nack dead-letter: %v", nackErr)
    }

    if false == drainedToDeadLetter(t, connection, queueName+".dlq", 5*time.Second) {
        t.Fatalf("expected the message to land in the dead-letter queue")
    }
}

func TestTransport_DelayStampRoutesThroughDelayQueue(t *testing.T) {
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

    registry := NewMessageRegistry()
    RegisterMessage[testMessage](registry, "amqp.test.delay")

    transport := newTestTransport("melody.amqp.v4.delay", registry, borrowedSource(connection), TransportConfig{
        Prefetch: bound.Of(1),
    })

    ctx, cancel := context.WithCancel(context.Background())
    defer cancel()

    serviceContainer := container.NewContainer(container.ContainerConfig{})
    runtimeInstance := runtime.NewRun(ctx, serviceContainer.NewScope())
    defer transport.CloseWithContext(context.Background())

    if sendErr := transport.Send(runtimeInstance, melodymessagebus.NewEnvelope(testMessage{Id: 1, Name: "delay"}, nil)); nil != sendErr {
        t.Fatalf("send: %v", sendErr)
    }

    queueSubscription, receiveErr := transport.Receive(runtimeInstance)
    if nil != receiveErr {
        t.Fatalf("receive: %v", receiveErr)
    }

    queue := queueSubscription.Envelopes()

    first := receiveWithin(t, queue, 10*time.Second)

    retried := first.
        WithStamps([]messagebuscontract.Stamp{melodymessagebus.RedeliveryStamp{Count: 1}}).
        WithStamps([]messagebuscontract.Stamp{melodymessagebus.DelayStamp{Delay: 1500 * time.Millisecond}})

    start := time.Now()
    if nackErr := transport.Nack(runtimeInstance, retried, messagebuscontract.NackOptions{Requeue: true}); nil != nackErr {
        t.Fatalf("nack requeue: %v", nackErr)
    }

    select {
    case <-queue:
        t.Fatalf("delayed message arrived before its delay elapsed")
    case <-time.After(700 * time.Millisecond):
    }

    second := receiveWithin(t, queue, 5*time.Second)
    if elapsed := time.Since(start); elapsed < 1200*time.Millisecond {
        t.Fatalf("delayed message returned too early after %s", elapsed)
    }

    if 1 != melodymessagebus.RedeliveryCount(second) {
        t.Fatalf("expected the delayed message to keep redelivery count 1, got %d", melodymessagebus.RedeliveryCount(second))
    }

    if ackErr := transport.Ack(runtimeInstance, second); nil != ackErr {
        t.Fatalf("ack: %v", ackErr)
    }
}

func TestTransport_ReconnectsAfterConnectionDrop(t *testing.T) {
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

    registry := NewMessageRegistry()
    RegisterMessage[testMessage](registry, "amqp.test.reconnect")

    queueName := "melody.amqp.v4.reconnect"
    transport := newTestTransport(queueName, registry, connectionThenDialerSource(connection, provider.Dialer(dsn)), TransportConfig{
        Prefetch: bound.Of(1),
    })

    ctx, cancel := context.WithCancel(context.Background())
    defer cancel()

    serviceContainer := container.NewContainer(container.ContainerConfig{})
    runtimeInstance := runtime.NewRun(ctx, serviceContainer.NewScope())
    defer transport.CloseWithContext(context.Background())

    queueSubscription, receiveErr := transport.Receive(runtimeInstance)
    if nil != receiveErr {
        t.Fatalf("receive: %v", receiveErr)
    }

    queue := queueSubscription.Envelopes()

    if dropErr := connection.Close(); nil != dropErr {
        t.Fatalf("drop connection: %v", dropErr)
    }

    publisherConnection, publisherErr := provider.Open(newReconnectRuntime(t.Context()), dsn)
    if nil != publisherErr {
        t.Fatalf("open publisher connection: %v", publisherErr)
    }
    defer publisherConnection.CloseWithContext(context.Background())

    publisher := newTestTransport(queueName, registry, FromConnection(publisherConnection), TransportConfig{})
    defer publisher.CloseWithContext(context.Background())

    if sendErr := publisher.Send(runtimeInstance, melodymessagebus.NewEnvelope(testMessage{Id: 7, Name: "after-reconnect"}, nil)); nil != sendErr {
        t.Fatalf("send after drop: %v", sendErr)
    }

    deadline := time.After(20 * time.Second)
    for {
        select {
        case envelopeInstance := <-queue:
            messageInstance, isType := envelopeInstance.Message().(testMessage)
            if true == isType && 7 == messageInstance.Id {
                if ackErr := transport.Ack(runtimeInstance, envelopeInstance); nil != ackErr {
                    t.Logf("ack after reconnect (expected to occasionally fail on a rotated channel): %v", ackErr)
                }

                return
            }
        case <-deadline:
            t.Fatalf("expected the consumer to reconnect and deliver the message")
        }
    }
}

func TestTransport_TheDefaultReconnectWaitsDoubleFromOneSecondToTheCap(t *testing.T) {
    expected := []time.Duration{
        time.Second,
        2 * time.Second,
        4 * time.Second,
        8 * time.Second,
        16 * time.Second,
        30 * time.Second,
        30 * time.Second,
    }

    instance := &Transport{reconnect: defaultReconnect}

    for index, want := range expected {
        if delay := instance.reconnect.Delay(index + 1); want != delay {
            t.Fatalf("attempt %d: expected %s, got %s", index+1, want, delay)
        }
    }
}

func TestConnect_NoDialerReturnsError(t *testing.T) {
    instance := &Transport{queue: "orders"}

    _, connectErr := instance.connect(context.Background())
    if nil == connectErr {
        t.Fatalf("expected an error when no connection and no dialer are configured")
    }
}

func TestConnect_DialFailureIsWrapped(t *testing.T) {
    calls := 0
    instance := &Transport{
        queue: "orders",
        dialer: func(dialContext context.Context) (*Connection, error) {
            calls++
            return nil, exception.NewError("dial refused", nil, nil)
        },
    }

    _, connectErr := instance.connect(context.Background())
    if nil == connectErr {
        t.Fatalf("expected the dial failure to surface")
    }

    if 1 != calls {
        t.Fatalf("expected the dialer to be invoked once, got %d", calls)
    }

    if true == instance.reconnecting {
        t.Fatalf("expected the reconnecting flag to be cleared after a failed dial")
    }
}

func TestSubscribeWithRetry_NoDialerDoesNotLoop(t *testing.T) {
    instance := &Transport{queue: "orders", closeSignal: make(chan struct{})}

    _, _, _, _, subscribeErr := instance.subscribeWithRetry(newReconnectRuntime(context.Background()))
    if nil == subscribeErr {
        t.Fatalf("expected an error when no connection and no dialer are configured")
    }
}

func TestSubscribeWithRetry_RetriesThenStopsOnContextCancel(t *testing.T) {
    ctx, cancel := context.WithCancel(context.Background())

    calls := 0
    instance := &Transport{
        queue:       "orders",
        closeSignal: make(chan struct{}),
        reconnect:   bound.ResolvedBackoff{Initial: time.Millisecond, Max: time.Millisecond, Factor: 2},
        dialer: func(dialContext context.Context) (*Connection, error) {
            calls++
            if 3 <= calls {
                cancel()
            }

            return nil, exception.NewError("dial refused", nil, nil)
        },
    }

    _, _, _, _, subscribeErr := instance.subscribeWithRetry(newReconnectRuntime(ctx))
    if nil == subscribeErr {
        t.Fatalf("expected an error after the context is cancelled")
    }

    if 3 > calls {
        t.Fatalf("expected the initial subscribe to be retried, got %d calls", calls)
    }
}

func TestSubscribeWithRetry_ZeroBackoffDoesNotBusyLoop(t *testing.T) {
    ctx, cancel := context.WithCancel(context.Background())

    calls := 0
    instance := &Transport{
        queue:       "orders",
        closeSignal: make(chan struct{}),
        reconnect:   bound.ResolvedBackoff{Initial: 0, Max: time.Second, Factor: 2},
        dialer: func(dialContext context.Context) (*Connection, error) {
            calls++

            return nil, exception.NewError("dial refused", nil, nil)
        },
    }

    go func() {
        time.Sleep(50 * time.Millisecond)
        cancel()
    }()

    _, _, _, _, subscribeErr := instance.subscribeWithRetry(newReconnectRuntime(ctx))
    if nil == subscribeErr {
        t.Fatalf("expected an error after the context is cancelled")
    }

    if 100 < calls {
        t.Fatalf("expected the zero initial backoff to be clamped, got %d dial attempts in 50ms", calls)
    }
}

func TestConsumeLoop_ZeroBackoffDoesNotBusyLoop(t *testing.T) {
    ctx, cancel := context.WithCancel(context.Background())

    calls := 0
    instance := &Transport{
        queue:       "orders",
        closeSignal: make(chan struct{}),
        reconnect:   bound.ResolvedBackoff{Initial: 0, Max: time.Second, Factor: 2},
        dialer: func(dialContext context.Context) (*Connection, error) {
            calls++

            return nil, exception.NewError("dial refused", nil, nil)
        },
    }

    deliveries := make(chan amqp091.Delivery)
    close(deliveries)

    out := make(chan messagebuscontract.Envelope)
    done := make(chan struct{})

    go func() {
        instance.consumeLoop(newReconnectRuntime(ctx), nil, 0, "", deliveries, &subscription{envelopes: out})
        close(done)
    }()

    go func() {
        time.Sleep(50 * time.Millisecond)
        cancel()
    }()

    select {
    case <-done:
    case <-time.After(2 * time.Second):
        cancel()
        t.Fatalf("consumeLoop did not return after context cancellation")
    }

    if 100 < calls {
        t.Fatalf("expected the zero initial backoff to be clamped, got %d reconnect attempts in 50ms", calls)
    }
}

func TestConnect_SingleFlightACallerArrivingDuringTheDialWaitsForItsOutcome(t *testing.T) {
    entered := make(chan struct{})
    release := make(chan struct{})
    var calls atomic.Int32

    instance := &Transport{
        queue: "orders",
        dialer: func(dialContext context.Context) (*Connection, error) {
            if 1 == calls.Add(1) {
                close(entered)
                <-release
            }
            return nil, exception.NewError("dial refused", nil, nil)
        },
    }

    go instance.connect(context.Background())

    <-entered

    shortContext, cancelShort := context.WithTimeout(context.Background(), 20*time.Millisecond)
    defer cancelShort()

    _, shortErr := instance.connect(shortContext)
    if false == errors.Is(shortErr, errReconnectInProgress) || false == errors.Is(shortErr, context.DeadlineExceeded) || 1 != calls.Load() {
        t.Fatalf("expected a caller whose context ends during the dial answered in progress without a dial of its own, got %v after %d dials", shortErr, calls.Load())
    }

    waiterDone := make(chan error, 1)
    go func() {
        _, waiterErr := instance.connect(context.Background())
        waiterDone <- waiterErr
    }()

    select {
    case waiterErr := <-waiterDone:
        t.Fatalf("expected the waiter to wait for the dial in flight, got %v", waiterErr)
    case <-time.After(20 * time.Millisecond):
    }

    close(release)

    select {
    case waiterErr := <-waiterDone:
        if nil == waiterErr || true == errors.Is(waiterErr, errReconnectInProgress) {
            t.Fatalf("expected the waiter to dial once the dial in flight ended, got %v", waiterErr)
        }
    case <-time.After(2 * time.Second):
        t.Fatalf("expected the waiter woken by the end of the dial in flight")
    }
}

func TestForwardDeliveries_ChannelLost(t *testing.T) {
    deliveries := make(chan amqp091.Delivery)
    close(deliveries)

    instance := &Transport{queue: "orders"}
    out := make(chan messagebuscontract.Envelope, 1)

    reason := instance.forwardDeliveries(newReconnectRuntime(context.Background()), nil, 0, deliveries, out)
    if forwardChannelLost != reason {
        t.Fatalf("expected forwardChannelLost, got %v", reason)
    }
}

func TestForwardDeliveries_ContextDone(t *testing.T) {
    ctx, cancel := context.WithCancel(context.Background())
    cancel()

    instance := &Transport{queue: "orders"}
    deliveries := make(chan amqp091.Delivery)
    out := make(chan messagebuscontract.Envelope, 1)

    reason := instance.forwardDeliveries(newReconnectRuntime(ctx), nil, 0, deliveries, out)
    if forwardDone != reason {
        t.Fatalf("expected forwardDone, got %v", reason)
    }
}

func TestConsumeLoop_NoDialerClosesOut(t *testing.T) {
    deliveries := make(chan amqp091.Delivery)
    close(deliveries)

    instance := &Transport{queue: "orders"}
    out := make(chan messagebuscontract.Envelope)

    go instance.consumeLoop(newReconnectRuntime(context.Background()), nil, 0, "", deliveries, &subscription{envelopes: out})

    select {
    case _, open := <-out:
        if true == open {
            t.Fatalf("expected out to be closed without delivering a message")
        }
    case <-time.After(2 * time.Second):
        t.Fatalf("expected consumeLoop to close out after the channel was lost")
    }
}

func TestConsumeLoop_NoDialerLogsWhyTheConsumerStops(t *testing.T) {
    runtimeInstance, logger := newRecordingLoggerRuntime(context.Background())

    deliveries := make(chan amqp091.Delivery)
    close(deliveries)

    instance := &Transport{queue: "orders"}
    out := make(chan messagebuscontract.Envelope)

    go instance.consumeLoop(runtimeInstance, nil, 0, "", deliveries, &subscription{envelopes: out})

    awaitClosedOutput(t, out)

    errorMessages := logger.errorMessages()
    if 1 != len(errorMessages) {
        t.Fatalf("expected exactly one error record naming the stop, got %v", errorMessages)
    }

    if false == strings.Contains(errorMessages[0], "consumer is stopping") {
        t.Fatalf("expected the record to name the stop, got %q", errorMessages[0])
    }
}

func TestConsumeLoop_NoDialerEndsTheSubscriptionWithItsReason(t *testing.T) {
    deliveries := make(chan amqp091.Delivery)
    close(deliveries)

    instance := &Transport{queue: "orders"}
    subscriptionInstance := &subscription{envelopes: make(chan messagebuscontract.Envelope)}

    go instance.consumeLoop(newReconnectRuntime(context.Background()), nil, 0, "", deliveries, subscriptionInstance)

    awaitClosedOutput(t, subscriptionInstance.Envelopes())

    if nil == subscriptionInstance.Err() || false == strings.Contains(subscriptionInstance.Err().Error(), "the connection is gone with no dialer") {
        t.Fatalf("expected the subscription to name why it ended, got %v", subscriptionInstance.Err())
    }
}

func TestConsumeLoop_AStopThroughTheRuntimeOrTheCloseEndsTheSubscriptionWithNoReason(t *testing.T) {
    cancelledContext, cancel := context.WithCancel(context.Background())
    cancel()

    for name, instance := range map[string]*Transport{
        "closing":   {queue: "orders", closing: true, closeSignal: make(chan struct{})},
        "cancelled": {queue: "orders"},
    } {
        deliveries := make(chan amqp091.Delivery)
        close(deliveries)

        runtimeContext := context.Background()
        if "cancelled" == name {
            runtimeContext = cancelledContext
        }

        subscriptionInstance := &subscription{envelopes: make(chan messagebuscontract.Envelope)}

        go instance.consumeLoop(newReconnectRuntime(runtimeContext), nil, 0, "", deliveries, subscriptionInstance)

        awaitClosedOutput(t, subscriptionInstance.Envelopes())

        if nil != subscriptionInstance.Err() {
            t.Fatalf("%s: expected no reason for a stop the consumer asked for, got %v", name, subscriptionInstance.Err())
        }
    }
}

func TestConsumeLoop_ClosingTransportStopsWithoutLogging(t *testing.T) {
    runtimeInstance, logger := newRecordingLoggerRuntime(context.Background())

    deliveries := make(chan amqp091.Delivery)
    close(deliveries)

    instance := &Transport{queue: "orders", closing: true, closeSignal: make(chan struct{})}
    out := make(chan messagebuscontract.Envelope)

    go instance.consumeLoop(runtimeInstance, nil, 0, "", deliveries, &subscription{envelopes: out})

    awaitClosedOutput(t, out)

    if errorMessages := logger.errorMessages(); 0 != len(errorMessages) {
        t.Fatalf("expected a closing transport to stop silently, got %v", errorMessages)
    }
}

func TestConsumeLoop_CancelledContextStopsWithoutLogging(t *testing.T) {
    ctx, cancel := context.WithCancel(context.Background())
    cancel()

    runtimeInstance, logger := newRecordingLoggerRuntime(ctx)

    deliveries := make(chan amqp091.Delivery)
    close(deliveries)

    instance := &Transport{queue: "orders", closeSignal: make(chan struct{})}
    out := make(chan messagebuscontract.Envelope)

    go instance.consumeLoop(runtimeInstance, nil, 0, "", deliveries, &subscription{envelopes: out})

    awaitClosedOutput(t, out)

    if errorMessages := logger.errorMessages(); 0 != len(errorMessages) {
        t.Fatalf("expected a cancelled context to stop the consumer silently, got %v", errorMessages)
    }
}

func TestConnectionAlive_ReportsLiveAndGone(t *testing.T) {
    gone := &Transport{queue: "orders"}
    if true == gone.connectionAlive() {
        t.Fatalf("expected connectionAlive to report false without a connection")
    }

    live := &Transport{queue: "orders", connection: &amqp091.Connection{}}
    if false == live.connectionAlive() {
        t.Fatalf("expected connectionAlive to report true for a non-nil open connection")
    }
}

func TestPublishRetryable_LiveStaticConnectionRetriesWithoutDialer(t *testing.T) {
    liveStatic := &Transport{queue: "orders", connection: &amqp091.Connection{}}
    if false == liveStatic.publishRetryable() {
        t.Fatalf("expected a publish on a live static connection to be retryable without a dialer")
    }

    gone := &Transport{queue: "orders"}
    if true == gone.publishRetryable() {
        t.Fatalf("expected no retry when there is no dialer and no live connection")
    }

    dialerBacked := &Transport{queue: "orders", dialer: func(dialContext context.Context) (*Connection, error) { return nil, nil }}
    if false == dialerBacked.publishRetryable() {
        t.Fatalf("expected a dialer-backed transport to stay retryable")
    }

    closing := &Transport{queue: "orders", connection: &amqp091.Connection{}, closing: true}
    if true == closing.publishRetryable() {
        t.Fatalf("expected a closing transport never to retry a publish")
    }
}

func TestSubscribeRetryable_LiveStaticConnectionRetriesWithoutDialer(t *testing.T) {
    liveStatic := &Transport{queue: "orders", connection: &amqp091.Connection{}}
    if false == liveStatic.subscribeRetryable() {
        t.Fatalf("expected a subscribe on a live static connection to be retryable without a dialer")
    }

    gone := &Transport{queue: "orders"}
    if true == gone.subscribeRetryable() {
        t.Fatalf("expected no retry when there is no dialer and no live connection")
    }

    dialerBacked := &Transport{queue: "orders", dialer: func(dialContext context.Context) (*Connection, error) { return nil, nil }}
    if false == dialerBacked.subscribeRetryable() {
        t.Fatalf("expected a dialer-backed transport to stay retryable")
    }

    closing := &Transport{queue: "orders", connection: &amqp091.Connection{}, closing: true}
    if true == closing.subscribeRetryable() {
        t.Fatalf("expected a closing transport never to retry a subscribe")
    }
}

func TestConsumeLoop_StaticLiveConnectionRecoversFromChannelOnlyLoss(t *testing.T) {
    ctx, cancel := context.WithCancel(context.Background())
    defer cancel()

    instance := &Transport{
        queue:       "orders",
        connection:  &amqp091.Connection{},
        closeSignal: make(chan struct{}),
        reconnect:   bound.ResolvedBackoff{Initial: 5 * time.Second, Max: 5 * time.Second, Factor: 2},
    }

    deliveries := make(chan amqp091.Delivery)
    close(deliveries)

    out := make(chan messagebuscontract.Envelope)
    done := make(chan struct{})

    go func() {
        instance.consumeLoop(newReconnectRuntime(ctx), nil, 0, "", deliveries, &subscription{envelopes: out})
        close(done)
    }()

    select {
    case _, open := <-out:
        if false == open {
            t.Fatalf("consumer closed out and stopped on a channel-only loss even though the static connection is still alive")
        }

        t.Fatalf("did not expect a delivery on a bare consume loop")
    case <-done:
        t.Fatalf("consumeLoop returned instead of recovering on the live static connection")
    case <-time.After(200 * time.Millisecond):
    }

    cancel()

    select {
    case <-done:
    case <-time.After(2 * time.Second):
        t.Fatalf("consumeLoop did not return after context cancellation")
    }
}

func TestDecode_StampsCurrentGeneration(t *testing.T) {
    registry := NewMessageRegistry()
    RegisterMessage[reconnectMessage](registry, "amqp.test.gen")

    serializer := melodyserializer.NewJsonSerializer()
    instance := &Transport{queue: "orders", registry: registry, serializer: serializer}

    body, serializeErr := serializer.Serialize(reconnectMessage{Id: 1})
    if nil != serializeErr {
        t.Fatalf("serialize: %v", serializeErr)
    }

    delivery := amqp091.Delivery{
        Headers:     amqp091.Table{HeaderMessageType: "amqp.test.gen"},
        DeliveryTag: 5,
        Body:        body,
    }

    envelopeInstance, decodeErr := instance.decode(delivery, 9)
    if nil != decodeErr {
        t.Fatalf("decode: %v", decodeErr)
    }

    stamp, exists := melodymessagebus.LastStampOfType[DeliveryStamp](envelopeInstance)
    if false == exists {
        t.Fatalf("expected a delivery stamp on the decoded envelope")
    }

    if 9 != stamp.Generation {
        t.Fatalf("expected the delivery to carry generation 9, got %d", stamp.Generation)
    }
}

func TestTransport_RequeuePersistsDeadLetterAttemptCount(t *testing.T) {
    registry := NewMessageRegistry()
    RegisterMessage[reconnectMessage](registry, "amqp.test.deadletter")

    serializer := melodyserializer.NewJsonSerializer()
    instance := &Transport{queue: "orders", registry: registry, serializer: serializer}

    envelope := melodymessagebus.NewEnvelope(reconnectMessage{Id: 1}, nil).
        WithStamps([]messagebuscontract.Stamp{melodymessagebus.DeadLetterAttemptStamp{Count: 2}})

    publishing, buildErr := instance.buildPublishing(envelope, "", false)
    if nil != buildErr {
        t.Fatalf("build publishing: %v", buildErr)
    }

    delivery := amqp091.Delivery{Headers: publishing.Headers, Body: publishing.Body}
    decoded, decodeErr := instance.decode(delivery, 1)
    if nil != decodeErr {
        t.Fatalf("decode: %v", decodeErr)
    }

    if 2 != melodymessagebus.DeadLetterAttemptCount(decoded) {
        t.Fatalf("expected the decoded envelope to keep dead-letter attempt count 2, got %d", melodymessagebus.DeadLetterAttemptCount(decoded))
    }
}

func TestTransport_BuildPublishingCarriesMessageId(t *testing.T) {
    registry := NewMessageRegistry()
    RegisterMessage[reconnectMessage](registry, "amqp.test.messageid")

    serializer := melodyserializer.NewJsonSerializer()
    instance := &Transport{queue: "orders", registry: registry, serializer: serializer}

    envelope := melodymessagebus.NewEnvelope(reconnectMessage{Id: 1}, nil).
        WithStamps([]messagebuscontract.Stamp{melodymessagebus.MessageIdStamp{MessageId: "melody-outbox-42"}})

    publishing, buildErr := instance.buildPublishing(envelope, "", false)
    if nil != buildErr {
        t.Fatalf("build publishing: %v", buildErr)
    }

    if "melody-outbox-42" != publishing.MessageId {
        t.Fatalf("expected the stamped message id on the publishing, got %q", publishing.MessageId)
    }
}

func TestTransport_MessageIdSurvivesDecodeAndRepublish(t *testing.T) {
    registry := NewMessageRegistry()
    RegisterMessage[reconnectMessage](registry, "amqp.test.messageid.roundtrip")

    serializer := melodyserializer.NewJsonSerializer()
    instance := &Transport{queue: "orders", registry: registry, serializer: serializer}

    sent := melodymessagebus.NewEnvelope(reconnectMessage{Id: 1}, nil).
        WithStamps([]messagebuscontract.Stamp{melodymessagebus.MessageIdStamp{MessageId: "melody-outbox-42"}})
    published, buildErr := instance.buildPublishing(sent, "", false)
    if nil != buildErr {
        t.Fatalf("build publishing: %v", buildErr)
    }

    delivery := amqp091.Delivery{
        Headers:   published.Headers,
        Body:      published.Body,
        MessageId: published.MessageId,
    }
    decoded, decodeErr := instance.decode(delivery, 1)
    if nil != decodeErr {
        t.Fatalf("decode: %v", decodeErr)
    }

    roundTripped, present := melodymessagebus.MessageId(decoded)
    if false == present || "melody-outbox-42" != roundTripped {
        t.Fatalf("expected decode to surface the message id, got %q present=%v", roundTripped, present)
    }

    republished, republishErr := instance.buildPublishing(decoded, "", true)
    if nil != republishErr {
        t.Fatalf("rebuild publishing: %v", republishErr)
    }

    if "melody-outbox-42" != republished.MessageId {
        t.Fatalf("expected the republished message to keep its id, got %q", republished.MessageId)
    }
}

func TestTransport_BuildPublishingWithoutMessageIdStampLeavesItEmpty(t *testing.T) {
    registry := NewMessageRegistry()
    RegisterMessage[reconnectMessage](registry, "amqp.test.nomessageid")

    serializer := melodyserializer.NewJsonSerializer()
    instance := &Transport{queue: "orders", registry: registry, serializer: serializer}

    publishing, buildErr := instance.buildPublishing(melodymessagebus.NewEnvelope(reconnectMessage{Id: 1}, nil), "", false)
    if nil != buildErr {
        t.Fatalf("build publishing: %v", buildErr)
    }

    if "" != publishing.MessageId {
        t.Fatalf("expected no message id without a stamp, got %q", publishing.MessageId)
    }
}

func TestAckNack_StaleGenerationIsNoOp(t *testing.T) {
    runtimeInstance := newReconnectRuntime(context.Background())

    newInstance := func() *Transport {
        return &Transport{
            queue:             "orders",
            consumeChannel:    &amqp091.Channel{},
            consumeGeneration: 2,
        }
    }

    staleEnvelope := melodymessagebus.NewEnvelope(reconnectMessage{Id: 1}, []messagebuscontract.Stamp{DeliveryStamp{Tag: 5, Generation: 1}})

    if ackErr := newInstance().Ack(runtimeInstance, staleEnvelope); nil != ackErr {
        t.Fatalf("expected a stale-generation ack to be a no-op, got %v", ackErr)
    }

    if nackErr := newInstance().Nack(runtimeInstance, staleEnvelope, messagebuscontract.NackOptions{}); nil != nackErr {
        t.Fatalf("expected a stale-generation drop nack to be a no-op, got %v", nackErr)
    }

    if nackErr := newInstance().Nack(runtimeInstance, staleEnvelope, messagebuscontract.NackOptions{Requeue: true}); nil != nackErr {
        t.Fatalf("expected a stale-generation requeue nack to be a no-op, got %v", nackErr)
    }
}

func TestAckNack_AStaleGenerationIsANoOpAlsoWhileNoChannelIsOpen(t *testing.T) {
    runtimeInstance := newReconnectRuntime(context.Background())
    instance := &Transport{queue: "orders", consumeGeneration: 2}
    staleEnvelope := melodymessagebus.NewEnvelope(reconnectMessage{Id: 1}, []messagebuscontract.Stamp{DeliveryStamp{Tag: 5, Generation: 1}})

    if ackErr := instance.Ack(runtimeInstance, staleEnvelope); nil != ackErr {
        t.Fatalf("expected a stale-generation ack without a channel to be a no-op, got %v", ackErr)
    }

    if nackErr := instance.Nack(runtimeInstance, staleEnvelope, messagebuscontract.NackOptions{Requeue: true}); nil != nackErr {
        t.Fatalf("expected a stale-generation nack without a channel to be a no-op, got %v", nackErr)
    }

    currentEnvelope := melodymessagebus.NewEnvelope(reconnectMessage{Id: 1}, []messagebuscontract.Stamp{DeliveryStamp{Tag: 5, Generation: 2}})
    if ackErr := instance.Ack(runtimeInstance, currentEnvelope); nil == ackErr {
        t.Fatalf("expected the current generation's ack without a channel refused")
    }
}

func TestConsumeLoop_ContextDoneClosesOut(t *testing.T) {
    ctx, cancel := context.WithCancel(context.Background())

    instance := &Transport{queue: "orders"}
    deliveries := make(chan amqp091.Delivery)
    out := make(chan messagebuscontract.Envelope)

    go instance.consumeLoop(newReconnectRuntime(ctx), nil, 0, "", deliveries, &subscription{envelopes: out})

    cancel()

    select {
    case _, open := <-out:
        if true == open {
            t.Fatalf("expected out to be closed on context cancellation")
        }
    case <-time.After(2 * time.Second):
        t.Fatalf("expected consumeLoop to close out after context cancellation")
    }
}

func TestForwardDeliveries_CloseUnblocksGoroutineParkedOnOutput(t *testing.T) {
    registry := NewMessageRegistry()
    RegisterMessage[closeUnblockMessage](registry, "amqp.test.close-unblock")

    transport := newTestTransport("melody.amqp.v4.close-unblock", registry, FromDialer(func(dialContext context.Context) (*Connection, error) { return nil, nil }), TransportConfig{})

    ctx, cancel := context.WithCancel(context.Background())
    defer cancel()

    serviceContainer := container.NewContainer(container.ContainerConfig{})
    runtimeInstance := runtime.NewRun(ctx, serviceContainer.NewScope())

    body, marshalErr := json.Marshal(closeUnblockMessage{Id: 1})
    if nil != marshalErr {
        t.Fatalf("marshal: %v", marshalErr)
    }

    deliveries := make(chan amqp091.Delivery, 1)
    deliveries <- amqp091.Delivery{
        Headers:     amqp091.Table{HeaderMessageType: "amqp.test.close-unblock"},
        Body:        body,
        DeliveryTag: 1,
    }

    out := make(chan messagebuscontract.Envelope)
    done := make(chan forwardReason, 1)

    go func() {
        done <- transport.forwardDeliveries(runtimeInstance, nil, 0, deliveries, out)
    }()

    time.Sleep(50 * time.Millisecond)

    transport.CloseWithContext(t.Context())

    select {
    case reason := <-done:
        if forwardDone != reason {
            t.Fatalf("expected forwardDone after Close, got %v", reason)
        }
    case <-time.After(2 * time.Second):
        t.Fatalf("forwardDeliveries did not return after Close — the consume goroutine leaked")
    }
}

func TestReopenConsume_CloseUnblocksGoroutineParkedOnBackoff(t *testing.T) {
    transport := newTestTransport("melody.amqp.v4.reopen-backoff", NewMessageRegistry(), FromDialer(func(dialContext context.Context) (*Connection, error) { return nil, errors.New("broker down") }), TransportConfig{})

    ctx, cancel := context.WithCancel(context.Background())
    defer cancel()

    serviceContainer := container.NewContainer(container.ContainerConfig{})
    runtimeInstance := runtime.NewRun(ctx, serviceContainer.NewScope())

    attempts := &reconnectAttempts{backoff: transport.reconnect, attempt: 5}
    done := make(chan error, 1)

    go func() {
        _, _, _, _, reopenErr := transport.reopenConsume(runtimeInstance, attempts)
        done <- reopenErr
    }()

    time.Sleep(50 * time.Millisecond)

    transport.CloseWithContext(t.Context())

    select {
    case reopenErr := <-done:
        if nil == reopenErr {
            t.Fatalf("expected reopenConsume to return an error after Close")
        }
    case <-time.After(2 * time.Second):
        t.Fatalf("reopenConsume did not return after Close — the reconnect goroutine leaked while parked on backoff")
    }
}

func TestClose_WaitsForTheConsumeGoroutine(t *testing.T) {
    registry := NewMessageRegistry()
    RegisterMessage[closeJoinMessage](registry, "amqp.test.close-join")

    serializer := newBlockingDeserializer()

    instance := &Transport{
        queue:       "orders",
        registry:    registry,
        serializer:  serializer,
        closeSignal: make(chan struct{}),
        reconnect:   defaultReconnect,
        publishHalf: publishHalf{joinBound: closeJoinTimeout},
    }

    body, marshalErr := json.Marshal(closeJoinMessage{Id: 1})
    if nil != marshalErr {
        t.Fatalf("marshal: %v", marshalErr)
    }

    deliveries := make(chan amqp091.Delivery, 1)
    deliveries <- amqp091.Delivery{
        Headers:     amqp091.Table{HeaderMessageType: "amqp.test.close-join"},
        Body:        body,
        DeliveryTag: 1,
    }

    runtimeInstance := newReconnectRuntime(context.Background())
    out := make(chan messagebuscontract.Envelope)

    instance.startConsumeLoop(runtimeInstance, nil, 0, "", deliveries, &subscription{envelopes: out})

    select {
    case <-serializer.entered:
    case <-time.After(2 * time.Second):
        t.Fatalf("the consume goroutine never reached the deserializer")
    }

    closed := make(chan struct{})
    go func() {
        instance.CloseWithContext(t.Context())

        close(closed)
    }()

    select {
    case <-closed:
        t.Fatalf("Close returned while the consume goroutine was still inside the deserializer")
    case <-time.After(100 * time.Millisecond):
    }

    close(serializer.release)

    select {
    case <-closed:
    case <-time.After(2 * time.Second):
        t.Fatalf("Close did not return after the consume goroutine finished")
    }

    select {
    case envelopeInstance, open := <-out:
        if true == open {
            t.Fatalf("an envelope reached the application after Close returned: %+v", envelopeInstance.Message())
        }
    default:
        t.Fatalf("expected the consume goroutine to have closed out before Close returned")
    }
}

func TestClose_ReturnsPromptlyWhileALoopIsStuckInTheDialer(t *testing.T) {
    dialing := make(chan struct{})
    release := make(chan struct{})

    var once sync.Once

    instance := &Transport{
        queue:       "orders",
        closeSignal: make(chan struct{}),
        reconnect:   bound.ResolvedBackoff{Initial: time.Millisecond, Max: time.Millisecond, Factor: 2},
        dialer: func(dialContext context.Context) (*Connection, error) {
            once.Do(func() {
                close(dialing)
            })

            <-release

            return nil, exception.NewError("dial refused", nil, nil)
        },
        publishHalf: publishHalf{joinBound: closeJoinTimeout},
    }

    deliveries := make(chan amqp091.Delivery)
    close(deliveries)

    runtimeInstance := newReconnectRuntime(context.Background())
    out := make(chan messagebuscontract.Envelope)

    instance.startConsumeLoop(runtimeInstance, nil, 0, "", deliveries, &subscription{envelopes: out})

    select {
    case <-dialing:
    case <-time.After(2 * time.Second):
        t.Fatalf("the consume goroutine never reached the dialer")
    }

    dialDuration := 200 * time.Millisecond

    go func() {
        time.Sleep(dialDuration)

        close(release)
    }()

    start := time.Now()
    instance.CloseWithContext(t.Context())
    elapsed := time.Since(start)

    if elapsed >= dialDuration {
        t.Fatalf("Close blocked %s on a dialer it can now interrupt through the close signal", elapsed)
    }
}

func TestTransport_CloseJoinsTheConsumerStartedByReceive(t *testing.T) {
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

    registry := NewMessageRegistry()
    RegisterMessage[closeJoinMessage](registry, "amqp.test.close-join.live")

    queueName := "melody.amqp.v4.close-join"
    serializer := newBlockingDeserializer()

    transport := newTestTransport(queueName, registry, borrowedSource(connection), TransportConfig{
        Prefetch:   bound.Of(1),
        Serializer: serializer,
    })

    ctx, cancel := context.WithCancel(context.Background())
    defer cancel()

    serviceContainer := container.NewContainer(container.ContainerConfig{})
    runtimeInstance := runtime.NewRun(ctx, serviceContainer.NewScope())

    if sendErr := transport.Send(runtimeInstance, melodymessagebus.NewEnvelope(closeJoinMessage{Id: 1}, nil)); nil != sendErr {
        t.Fatalf("send: %v", sendErr)
    }

    out, receiveErr := transport.Receive(runtimeInstance)
    if nil != receiveErr {
        t.Fatalf("receive: %v", receiveErr)
    }

    select {
    case <-serializer.entered:
    case <-time.After(10 * time.Second):
        t.Fatalf("the consumer never reached the deserializer")
    }

    closed := make(chan struct{})
    go func() {
        transport.CloseWithContext(t.Context())

        close(closed)
    }()

    select {
    case <-closed:
        t.Fatalf("Close returned while the consumer was still inside the deserializer")
    case <-time.After(100 * time.Millisecond):
    }

    close(serializer.release)

    select {
    case <-closed:
    case <-time.After(5 * time.Second):
        t.Fatalf("Close did not return after the consumer finished")
    }

    select {
    case envelopeInstance, open := <-out.Envelopes():
        if true == open {
            t.Fatalf("an envelope reached the application after Close returned: %+v", envelopeInstance.Message())
        }
    default:
        t.Fatalf("expected the consumer to have closed its output before Close returned")
    }

    admin, adminErr := connection.Channel()
    if nil != adminErr {
        t.Fatalf("open admin channel: %v", adminErr)
    }
    defer admin.Close()

    if _, purgeErr := admin.QueuePurge(queueName, false); nil != purgeErr {
        t.Fatalf("purge queue: %v", purgeErr)
    }
}

func TestTransport_SendSurfacesUnroutablePublishAfterQueueDelete(t *testing.T) {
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

    registry := NewMessageRegistry()
    RegisterMessage[testMessage](registry, "amqp.confirm.message")

    queueName := "melody.amqp.v4.confirm-unroutable"

    transport := newTestTransport(queueName, registry, borrowedSource(connection), TransportConfig{})

    ctx, cancel := context.WithCancel(context.Background())
    defer cancel()

    serviceContainer := container.NewContainer(container.ContainerConfig{})
    runtimeInstance := runtime.NewRun(ctx, serviceContainer.NewScope())
    defer transport.CloseWithContext(context.Background())

    firstErr := transport.Send(runtimeInstance, melodymessagebus.NewEnvelope(testMessage{Id: 1, Name: "routable"}, nil))
    if nil != firstErr {
        t.Fatalf("first send: %v", firstErr)
    }

    admin, adminErr := connection.Channel()
    if nil != adminErr {
        t.Fatalf("open admin channel: %v", adminErr)
    }
    defer admin.Close()

    if _, deleteErr := admin.QueueDelete(queueName, false, false, false); nil != deleteErr {
        t.Fatalf("delete queue: %v", deleteErr)
    }

    secondErr := transport.Send(runtimeInstance, melodymessagebus.NewEnvelope(testMessage{Id: 2, Name: "unroutable"}, nil))
    if nil == secondErr {
        t.Fatalf("expected Send to fail after the queue was deleted; the broker silently discarded the message")
    }

    if true == exception.IsInfrastructureFailure(secondErr) {
        t.Fatalf("expected the broker's verdict on the message left unmarked, got %v", secondErr)
    }
}

func TestEnsurePublishChannel_ReopensClosedChannelWithoutDialer(t *testing.T) {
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

    transport := newTestTransport("melody.amqp.v4.reopen-publish", NewMessageRegistry(), borrowedSource(connection), TransportConfig{})

    first, _, _, firstErr := transport.ensurePublishChannel(context.Background())
    if nil != firstErr {
        t.Fatalf("first ensurePublishChannel: %v", firstErr)
    }

    first.Close()
    if false == first.IsClosed() {
        t.Fatalf("expected the channel to report closed after Close")
    }

    second, _, _, secondErr := transport.ensurePublishChannel(context.Background())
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

func TestEnsureConsumeChannel_ReopensClosedChannelWithoutDialer(t *testing.T) {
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

    transport := newTestTransport("melody.amqp.v4.reopen-consume", NewMessageRegistry(), borrowedSource(connection), TransportConfig{})

    first, firstGeneration, firstErr := transport.ensureConsumeChannel(context.Background())
    if nil != firstErr {
        t.Fatalf("first ensureConsumeChannel: %v", firstErr)
    }

    first.Close()
    if false == first.IsClosed() {
        t.Fatalf("expected the channel to report closed after Close")
    }

    second, secondGeneration, secondErr := transport.ensureConsumeChannel(context.Background())
    if nil != secondErr {
        t.Fatalf("second ensureConsumeChannel: %v", secondErr)
    }

    if secondGeneration != firstGeneration+1 {
        t.Fatalf("expected the fresh channel answered with the generation minted for it (%d), got %d", firstGeneration+1, secondGeneration)
    }
    if true == second.IsClosed() {
        t.Fatalf("expected a fresh open channel, got a closed one (the stale channel was reused)")
    }
    if second == first {
        t.Fatalf("expected the stale closed channel to be replaced, got the same channel")
    }
}

func TestDelayExpirationMilliseconds_ClampsSubMillisecondToOne(t *testing.T) {
    if 1 != delayExpirationMilliseconds(200*time.Microsecond) {
        t.Fatalf("expected a sub-millisecond delay to clamp to 1ms, got %d (a \"0\" TTL expires immediately and drops the backoff)", delayExpirationMilliseconds(200*time.Microsecond))
    }

    if 1 != delayExpirationMilliseconds(999*time.Microsecond) {
        t.Fatalf("expected 999us to clamp to 1ms, got %d", delayExpirationMilliseconds(999*time.Microsecond))
    }

    if 5 != delayExpirationMilliseconds(5*time.Millisecond) {
        t.Fatalf("expected 5ms to stay 5, got %d", delayExpirationMilliseconds(5*time.Millisecond))
    }
}

func TestDelayExpirationMilliseconds_ClampsHugeDelayToCap(t *testing.T) {
    huge := time.Duration(math.MaxUint32+1000) * time.Millisecond
    if maxDelayExpirationMilliseconds != delayExpirationMilliseconds(huge) {
        t.Fatalf("expected a huge delay to clamp to %d, got %d", maxDelayExpirationMilliseconds, delayExpirationMilliseconds(huge))
    }

    atCap := time.Duration(maxDelayExpirationMilliseconds) * time.Millisecond
    if maxDelayExpirationMilliseconds != delayExpirationMilliseconds(atCap) {
        t.Fatalf("expected a delay at the cap to stay %d, got %d", maxDelayExpirationMilliseconds, delayExpirationMilliseconds(atCap))
    }
}

func TestDrainPublishReturn_DrainsEveryQueuedReturn(t *testing.T) {
    returns := make(chan amqp091.Return, 8)
    returns <- amqp091.Return{ReplyCode: 312, ReplyText: "first"}
    returns <- amqp091.Return{ReplyCode: 312, ReplyText: "second"}
    returns <- amqp091.Return{ReplyCode: 312, ReplyText: "third"}

    last, drained := drainPublishReturn(returns)
    if false == drained {
        t.Fatal("expected drained to report the accumulated returns")
    }

    if "third" != last.ReplyText {
        t.Fatalf("expected the last return reported, got %q", last.ReplyText)
    }

    if 0 != len(returns) {
        t.Fatalf("expected every queued return drained, %d left", len(returns))
    }

    if _, stillDrained := drainPublishReturn(returns); true == stillDrained {
        t.Fatal("expected an empty channel to report nothing drained")
    }
}

func TestTakePublishReturn_AnswersNoReturnOfAnotherPublish(t *testing.T) {
    returns := make(chan amqp091.Return, 8)
    returns <- amqp091.Return{Exchange: "", RoutingKey: "orders.delay.5000ms", MessageId: "second", ReplyText: "late"}
    returns <- amqp091.Return{Exchange: "events", RoutingKey: "orders", MessageId: "second", ReplyText: "late"}
    returns <- amqp091.Return{Exchange: "", RoutingKey: "orders", MessageId: "first", ReplyText: "late"}

    if returned, wasReturned := takePublishReturn(returns, "", "orders", "second"); true == wasReturned || 0 != len(returns) {
        t.Fatalf("expected another publish's return drained and not answered, got %v and %d left", returned, len(returns))
    }

    returns <- amqp091.Return{Exchange: "", RoutingKey: "orders", MessageId: "second", ReplyText: "own"}
    returns <- amqp091.Return{Exchange: "", RoutingKey: "orders.delay.5000ms", MessageId: "second", ReplyText: "late"}

    if returned, wasReturned := takePublishReturn(returns, "", "orders", "second"); false == wasReturned || "own" != returned.ReplyText {
        t.Fatalf("expected the publish's own return, got %v %v", returned, wasReturned)
    }
}

func TestNewTransport_ADeadLetterQueueNamedAsADelayBucketsIsRefused(t *testing.T) {
    expectPanicNamingField(t, "TransportConfig.QueueSuffixes.DeadLetterQueue", func() {
        newTestTransport("orders", NewMessageRegistry(), refusingSource(), TransportConfig{QueueSuffixes: QueueSuffixConfig{DeadLetterQueue: ".delay.5000ms"}})
    })

    expectPanicNamingField(t, "TransportConfig.QueueSuffixes.DeadLetterQueue", func() {
        newTestTransport("orders", NewMessageRegistry(), refusingSource(), TransportConfig{DelayBuckets: []time.Duration{time.Second}, QueueSuffixes: QueueSuffixConfig{Delay: ".later", DeadLetterQueue: ".later.1000ms"}})
    })

    newTestTransport("orders", NewMessageRegistry(), refusingSource(), TransportConfig{DelayBuckets: []time.Duration{time.Second}, QueueSuffixes: QueueSuffixConfig{DeadLetterQueue: ".delay.5000ms"}})
}

func TestRedeliveryCountFromHeader(t *testing.T) {
    cases := []struct {
        name     string
        headers  amqp091.Table
        expected int
    }{
        {name: "missing", headers: amqp091.Table{}, expected: 0},
        {name: "int64", headers: amqp091.Table{HeaderRedeliveryCount: int64(3)}, expected: 3},
        {name: "int32", headers: amqp091.Table{HeaderRedeliveryCount: int32(2)}, expected: 2},
        {name: "int", headers: amqp091.Table{HeaderRedeliveryCount: 5}, expected: 5},
        {name: "float64", headers: amqp091.Table{HeaderRedeliveryCount: float64(4)}, expected: 4},
        {name: "float32", headers: amqp091.Table{HeaderRedeliveryCount: float32(6)}, expected: 6},
        {name: "uint", headers: amqp091.Table{HeaderRedeliveryCount: uint(8)}, expected: 8},
        {name: "uint32", headers: amqp091.Table{HeaderRedeliveryCount: uint32(9)}, expected: 9},
        {name: "text", headers: amqp091.Table{HeaderRedeliveryCount: "7"}, expected: 7},
        {name: "wrong type", headers: amqp091.Table{HeaderRedeliveryCount: true}, expected: math.MaxInt},
    }

    for _, testCase := range cases {
        t.Run(testCase.name, func(t *testing.T) {
            got := redeliveryCountFromHeader(testCase.headers)
            if testCase.expected != got {
                t.Fatalf("expected %d, got %d", testCase.expected, got)
            }
        })
    }
}

func TestNewTransport_RefusesAPrefetchAboveTheWireMaximum(t *testing.T) {
    newInstance := func(prefetch int) *Transport {
        return newTransport("orders", NewMessageRegistry(), FromDialer(func(dialContext context.Context) (*Connection, error) { return nil, nil }), TransportConfig{
            Prefetch: bound.Of(prefetch),
        }, defaultComponentParent)
    }

    for _, refused := range []int{65536, 70000, 0} {
        expectPanicNamingField(t, "TransportConfig.Prefetch", func() {
            newInstance(refused)
        })
    }

    if 65535 != newInstance(65535).prefetch {
        t.Fatalf("expected a prefetch at the wire maximum to stay 65535, got %d", newInstance(65535).prefetch)
    }

    if 10 != newInstance(10).prefetch {
        t.Fatalf("expected an in-range prefetch to be preserved, got %d", newInstance(10).prefetch)
    }
}

func TestMessageTypeName_NilDoesNotPanic(t *testing.T) {
    if "<nil>" != messageTypeName(nil) {
        t.Fatalf("expected a placeholder name for a nil message, got %q", messageTypeName(nil))
    }
}

func TestMessageTypeName_ReportsConcreteType(t *testing.T) {
    type sample struct{}

    if "amqp.sample" != messageTypeName(sample{}) {
        t.Fatalf("unexpected type name: %q", messageTypeName(sample{}))
    }
}

func TestResolveDelayBuckets_DefaultsWhenEmpty(t *testing.T) {
    buckets := resolveDelayBuckets(nil)

    if 4 != len(buckets) || 5*time.Second != buckets[0] || 1*time.Hour != buckets[3] {
        t.Fatalf("unexpected default buckets: %v", buckets)
    }
}

func TestResolveDelayBuckets_RejectsNonAscending(t *testing.T) {
    defer func() {
        if nil == recover() {
            t.Fatalf("expected non-ascending buckets to be rejected")
        }
    }()

    _ = resolveDelayBuckets([]time.Duration{time.Minute, time.Second})
}

func TestResolveDelayBuckets_RejectsNonPositive(t *testing.T) {
    defer func() {
        if nil == recover() {
            t.Fatalf("expected a non-positive bucket to be rejected")
        }
    }()

    _ = resolveDelayBuckets([]time.Duration{0, time.Second})
}

func TestResolveDelayBuckets_RejectsTooMany(t *testing.T) {
    tooMany := make([]time.Duration, maxDelayBuckets+1)
    for index := range tooMany {
        tooMany[index] = time.Duration(index+1) * time.Second
    }

    defer func() {
        if nil == recover() {
            t.Fatalf("expected more than %d buckets to be rejected", maxDelayBuckets)
        }
    }()

    _ = resolveDelayBuckets(tooMany)
}

func TestDelayBucketFor_SelectsLargestNotExceeding(t *testing.T) {
    buckets := []time.Duration{5 * time.Second, time.Minute, 10 * time.Minute, time.Hour}

    cases := []struct {
        name  string
        delay time.Duration
        want  time.Duration
        found bool
    }{
        {name: "below smallest keeps legacy queue", delay: time.Second, want: 0, found: false},
        {name: "exact smallest", delay: 5 * time.Second, want: 5 * time.Second, found: true},
        {name: "between buckets quantizes down", delay: 90 * time.Second, want: time.Minute, found: true},
        {name: "exact middle", delay: 10 * time.Minute, want: 10 * time.Minute, found: true},
        {name: "above largest clamps to largest", delay: 3 * time.Hour, want: time.Hour, found: true},
        {name: "just below smallest", delay: 5*time.Second - time.Millisecond, want: 0, found: false},
    }

    for _, current := range cases {
        got, found := delayBucketFor(buckets, current.delay)
        if current.found != found || current.want != got {
            t.Fatalf("%s: delayBucketFor(%v) = (%v, %v), want (%v, %v)", current.name, current.delay, got, found, current.want, current.found)
        }
    }
}

func TestDelayBucketQueueName_IsDeterministic(t *testing.T) {
    if "orders.delay.60000ms" != delayBucketQueueName("orders.delay", time.Minute) {
        t.Fatalf("unexpected bucket queue name: %s", delayBucketQueueName("orders.delay", time.Minute))
    }
}

func TestTransport_BucketedDelaysAvoidHeadOfLineBlocking(t *testing.T) {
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

    registry := NewMessageRegistry()
    RegisterMessage[testMessage](registry, "amqp.test.delay.bucket")

    transport := newTestTransport("melody.amqp.v4.delay.bucket", registry, borrowedSource(connection), TransportConfig{
        Prefetch:     bound.Of(2),
        DelayBuckets: []time.Duration{2 * time.Second, 8 * time.Second},
    })

    ctx, cancel := context.WithCancel(context.Background())
    defer cancel()

    serviceContainer := container.NewContainer(container.ContainerConfig{})
    runtimeInstance := runtime.NewRun(ctx, serviceContainer.NewScope())
    defer transport.CloseWithContext(context.Background())

    queueSubscription, receiveErr := transport.Receive(runtimeInstance)
    if nil != receiveErr {
        t.Fatalf("receive: %v", receiveErr)
    }

    queue := queueSubscription.Envelopes()

    for draining := true; true == draining; {
        select {
        case leftover := <-queue:
            if ackErr := transport.Ack(runtimeInstance, leftover); nil != ackErr {
                t.Fatalf("ack leftover: %v", ackErr)
            }
        case <-time.After(1500 * time.Millisecond):
            draining = false
        }
    }

    if sendErr := transport.Send(runtimeInstance, melodymessagebus.NewEnvelope(testMessage{Id: 1, Name: "long"}, nil)); nil != sendErr {
        t.Fatalf("send long: %v", sendErr)
    }
    if sendErr := transport.Send(runtimeInstance, melodymessagebus.NewEnvelope(testMessage{Id: 2, Name: "short"}, nil)); nil != sendErr {
        t.Fatalf("send short: %v", sendErr)
    }

    first := receiveWithin(t, queue, 10*time.Second)
    second := receiveWithin(t, queue, 10*time.Second)

    longDelayed := first.
        WithStamps([]messagebuscontract.Stamp{melodymessagebus.RedeliveryStamp{Count: 1}}).
        WithStamps([]messagebuscontract.Stamp{melodymessagebus.DelayStamp{Delay: 8 * time.Second}})
    shortDelayed := second.
        WithStamps([]messagebuscontract.Stamp{melodymessagebus.RedeliveryStamp{Count: 1}}).
        WithStamps([]messagebuscontract.Stamp{melodymessagebus.DelayStamp{Delay: 2 * time.Second}})

    start := time.Now()
    if nackErr := transport.Nack(runtimeInstance, longDelayed, messagebuscontract.NackOptions{Requeue: true}); nil != nackErr {
        t.Fatalf("nack long: %v", nackErr)
    }
    if nackErr := transport.Nack(runtimeInstance, shortDelayed, messagebuscontract.NackOptions{Requeue: true}); nil != nackErr {
        t.Fatalf("nack short: %v", nackErr)
    }

    redelivered := receiveWithin(t, queue, 6*time.Second)

    elapsed := time.Since(start)
    if 6*time.Second <= elapsed {
        t.Fatalf("short delay stalled behind the long one for %s", elapsed)
    }

    shortMessage, isShort := redelivered.Message().(testMessage)
    if false == isShort || "short" != shortMessage.Name {
        t.Fatalf("expected the short-delayed message first, got %+v", redelivered.Message())
    }

    if ackErr := transport.Ack(runtimeInstance, redelivered); nil != ackErr {
        t.Fatalf("ack: %v", ackErr)
    }

    longRedelivered := receiveWithin(t, queue, 12*time.Second)

    longMessage, isLong := longRedelivered.Message().(testMessage)
    if false == isLong || "long" != longMessage.Name {
        t.Fatalf("expected the long-delayed message second, got %+v", longRedelivered.Message())
    }

    if ackErr := transport.Ack(runtimeInstance, longRedelivered); nil != ackErr {
        t.Fatalf("ack long: %v", ackErr)
    }
}

func TestStartConsumeLoop_RefusesOnceCloseHasBegun(t *testing.T) {
    instance := &Transport{
        queue:       "orders",
        registry:    NewMessageRegistry(),
        serializer:  melodyserializer.NewJsonSerializer(),
        closeSignal: make(chan struct{}),
        reconnect:   defaultReconnect,
        publishHalf: publishHalf{joinBound: closeJoinTimeout},
    }

    runtimeInstance := newReconnectRuntime(context.Background())

    if closeErr := instance.CloseWithContext(t.Context()); nil != closeErr {
        t.Fatalf("close: %v", closeErr)
    }

    deliveries := make(chan amqp091.Delivery)
    out := make(chan messagebuscontract.Envelope)

    if true == instance.startConsumeLoop(runtimeInstance, nil, 0, "", deliveries, &subscription{envelopes: out}) {
        t.Fatalf("expected a closing transport to refuse a new consume loop")
    }

    joined := make(chan struct{})
    go func() {
        instance.wait.Wait()

        close(joined)
    }()

    select {
    case <-joined:
    case <-time.After(2 * time.Second):
        t.Fatalf("a refused start must leave the wait group at zero, so nothing outlives the join")
    }
}

func TestPublishRequeue_RetriesABoundedNumberOfTimesBeforeGivingUp(t *testing.T) {
    dialCount := 0

    instance := &Transport{
        queue:             "orders",
        closeSignal:       make(chan struct{}),
        reconnect:         bound.ResolvedBackoff{Initial: time.Millisecond, Max: time.Millisecond, Factor: 1},
        republishAttempts: transportRepublishAttemptsRule.Default,
        dialer: func(dialContext context.Context) (*Connection, error) {
            dialCount++

            return nil, exception.NewError("dial refused", nil, nil)
        },
    }

    publishErr := instance.publishRequeue(
        newReconnectRuntime(context.Background()),
        "",
        "orders",
        amqp091.Publishing{},
    )
    if nil == publishErr {
        t.Fatalf("expected the re-publish to fail once every attempt is spent")
    }

    if 2*transportRepublishAttemptsRule.Default != dialCount {
        t.Fatalf("expected %d dial attempts across %d re-publish attempts, got %d", 2*transportRepublishAttemptsRule.Default, transportRepublishAttemptsRule.Default, dialCount)
    }
}

func TestPublishRequeue_ClosingTransportStopsWithoutRetrying(t *testing.T) {
    dialCount := 0

    instance := &Transport{
        queue:             "orders",
        closeSignal:       make(chan struct{}),
        reconnect:         bound.ResolvedBackoff{Initial: time.Millisecond, Max: time.Millisecond, Factor: 1},
        republishAttempts: transportRepublishAttemptsRule.Default,
        closing:           true,
        dialer: func(dialContext context.Context) (*Connection, error) {
            dialCount++

            return nil, exception.NewError("dial refused", nil, nil)
        },
    }

    if publishErr := instance.publishRequeue(newReconnectRuntime(context.Background()), "", "orders", amqp091.Publishing{}); nil == publishErr {
        t.Fatalf("expected the re-publish to fail on a closing transport")
    }

    if 0 != dialCount {
        t.Fatalf("expected a closing transport never to dial, got %d", dialCount)
    }
}

func TestTransport_RequeueThatCannotCarryItsCountersDeadLettersInsteadOfLooping(t *testing.T) {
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

    registry := NewMessageRegistry()
    RegisterMessage[testMessage](registry, "amqp.test.uncounted")

    queueName := "melody.amqp.v4.uncounted"
    transport := newTestTransport(queueName, registry, borrowedSource(connection), TransportConfig{
        Prefetch: bound.Of(1),
    })

    ctx, cancel := context.WithCancel(context.Background())
    defer cancel()

    serviceContainer := container.NewContainer(container.ContainerConfig{})
    runtimeInstance := runtime.NewRun(ctx, serviceContainer.NewScope())
    defer transport.CloseWithContext(context.Background())

    purgeQueue(t, connection, queueName)
    purgeQueue(t, connection, queueName+".dlq")

    if sendErr := transport.Send(runtimeInstance, melodymessagebus.NewEnvelope(testMessage{Id: 1, Name: "uncounted"}, nil)); nil != sendErr {
        t.Fatalf("send: %v", sendErr)
    }

    queueSubscription, receiveErr := transport.Receive(runtimeInstance)
    if nil != receiveErr {
        t.Fatalf("receive: %v", receiveErr)
    }

    queue := queueSubscription.Envelopes()

    delivered := receiveWithin(t, queue, 10*time.Second)
    if 0 != melodymessagebus.RedeliveryCount(delivered) {
        t.Fatalf("expected initial redelivery count 0, got %d", melodymessagebus.RedeliveryCount(delivered))
    }

    deleteQueue(t, connection, queueName+".delay")

    retried := delivered.
        WithStamps([]messagebuscontract.Stamp{melodymessagebus.RedeliveryStamp{Count: 1}}).
        WithStamps([]messagebuscontract.Stamp{melodymessagebus.DelayStamp{Delay: 100 * time.Millisecond}})

    if nackErr := transport.Nack(runtimeInstance, retried, messagebuscontract.NackOptions{Requeue: true}); nil == nackErr || false == strings.Contains(nackErr.Error(), "requeue was not performed") {
        t.Fatalf("expected the nack to answer that the requeue was not performed, got: %v", nackErr)
    }

    select {
    case looped := <-queue:
        t.Fatalf("expected no redelivery, got the message back with redelivery count %d", melodymessagebus.RedeliveryCount(looped))
    case <-time.After(3 * time.Second):
    }

    if false == drainedToDeadLetter(t, connection, queueName+".dlq", 10*time.Second) {
        t.Fatalf("expected the requeue that could not carry its counters to reach the dead-letter queue")
    }
}

func deleteQueue(t *testing.T, connection *amqp091.Connection, queueName string) {
    t.Helper()

    channel, channelErr := connection.Channel()
    if nil != channelErr {
        t.Fatalf("open delete channel: %v", channelErr)
    }
    defer channel.Close()

    if _, deleteErr := channel.QueueDelete(queueName, false, false, false); nil != deleteErr {
        t.Fatalf("delete queue %q: %v", queueName, deleteErr)
    }
}

func purgeQueue(t *testing.T, connection *amqp091.Connection, queueName string) {
    t.Helper()

    channel, channelErr := connection.Channel()
    if nil != channelErr {
        t.Fatalf("open purge channel: %v", channelErr)
    }
    defer channel.Close()

    _, _ = channel.QueuePurge(queueName, false)
}

func TestRequeueOnRejectedRepublish_KeepsTheMessageWhenNothingElseWould(t *testing.T) {
    if false == requeueOnRejectedRepublish(false, false) {
        t.Fatal("without a dead-letter queue a refusal discards the message, so it must be requeued instead: at-least-once becomes at-most-once otherwise")
    }

    if true == requeueOnRejectedRepublish(true, false) || true == requeueOnRejectedRepublish(true, true) {
        t.Fatal("with a dead-letter queue the refusal routes the message there, which keeps it and preserves the counts; requeuing instead would loop it")
    }
}

func TestRequeueOnRejectedRepublish_ADeterministicBuildFailureWithoutADeadLetterQueueIsNotRequeued(t *testing.T) {
    if true == requeueOnRejectedRepublish(false, true) {
        t.Fatal("a build failure every redelivery meets again must not be requeued uncounted: it would redeliver without end")
    }
}

func TestResetConsumeChannel_ANilFailedChannelIdentifiesNothingAndIsANoOp(t *testing.T) {
    instance := &Transport{queue: "orders", publishHalf: publishHalf{joinBound: closeJoinTimeout}}

    instance.resetConsumeChannel(nil)

    if nil != instance.consumeChannel {
        t.Fatal("expected no consume channel")
    }
}

func TestIntFromHeader_ClampsOutOfRangeCountsInsteadOfWrapping(t *testing.T) {
    headers := amqp091.Table{
        "wrapping-uint":  uint64(1) << 63,
        "negative":       int64(-5),
        "huge-float":     float64(1e30),
        "nan":            math.NaN(),
        "ordinary":       int64(7),
        "negative-float": float64(-3.5),
    }

    if clamped := intFromHeader(headers, "wrapping-uint"); math.MaxInt != clamped {
        t.Fatalf("expected the wrapping uint clamped high (fail-closed), got %d", clamped)
    }

    if clamped := intFromHeader(headers, "huge-float"); math.MaxInt != clamped {
        t.Fatalf("expected the huge float clamped high, got %d", clamped)
    }

    for _, key := range []string{"negative", "nan", "negative-float"} {
        if clamped := intFromHeader(headers, key); 0 != clamped {
            t.Fatalf("expected %q read as absence, got %d", key, clamped)
        }
    }

    if clamped := intFromHeader(headers, "ordinary"); 7 != clamped {
        t.Fatalf("expected the ordinary count untouched, got %d", clamped)
    }
}

func TestResolveDelayBuckets_RefusesABucketPastTheWireTtlLimit(t *testing.T) {
    defer func() {
        if nil == recover() {
            t.Fatal("expected a bucket past the 32-bit millisecond wire limit to be refused: its queue name would promise a delay its clamped ttl cannot honour")
        }
    }()

    resolveDelayBuckets([]time.Duration{time.Minute, 60 * 24 * time.Hour})
}

func TestResolveDelayBuckets_RefusesASubMillisecondBucket(t *testing.T) {
    defer func() {
        if nil == recover() {
            t.Fatal("expected a sub-millisecond bucket to be refused: it truncates to a 0ms queue name and collapses declared tiers")
        }
    }()

    resolveDelayBuckets([]time.Duration{500 * time.Microsecond, time.Second})
}

func TestResolveDelayBuckets_RefusesABucketThatIsNotWholeMilliseconds(t *testing.T) {
    defer func() {
        recoveredErr, isError := recover().(error)
        if false == isError || false == strings.Contains(recoveredErr.Error(), "amqp transport delay buckets must be whole milliseconds") {
            t.Fatalf("expected 1.2ms and 1.7ms refused before they share one queue, got %v", recoveredErr)
        }
    }()

    resolveDelayBuckets([]time.Duration{1200 * time.Microsecond, 1700 * time.Microsecond})
}

func TestPublishRecoverable_ACancelledCallerContextDoesNotRetryOrResetTheSharedChannel(t *testing.T) {
    dialCalls := 0

    instance := &Transport{
        queue:       "orders",
        closeSignal: make(chan struct{}),
        dialer: func(dialContext context.Context) (*Connection, error) {
            dialCalls++

            return nil, exception.NewError("dial refused", nil, nil)
        },
    }

    cancelledContext, cancel := context.WithCancel(context.Background())
    cancel()

    _, publishErr := instance.publishRecoverable(cancelledContext, "", "orders", amqp091.Publishing{})

    if nil == publishErr {
        t.Fatal("expected the publish to fail")
    }

    if 0 != dialCalls {
        t.Fatalf("expected no dial against the dead context - the failure is the caller's, not the channel's; dialer ran %d times", dialCalls)
    }
}

func TestClose_DrainsAConnectionTheDialYieldsAfterTheInterrupt(t *testing.T) {
    dsn := os.Getenv("AMQP_DSN")
    if "" == dsn {
        t.Skip("AMQP_DSN not set; skipping amqp integration test")
    }

    dialing := make(chan struct{})
    release := make(chan struct{})
    dialed := make(chan *amqp091.Connection, 1)

    var once sync.Once

    instance := &Transport{
        queue:       "orders",
        closeSignal: make(chan struct{}),
        reconnect:   bound.ResolvedBackoff{Initial: time.Millisecond, Max: time.Millisecond, Factor: 2},
        dialer: func(dialContext context.Context) (*Connection, error) {
            once.Do(func() {
                close(dialing)
            })

            <-release

            connection, dialErr := amqp091.Dial(dsn)
            if nil == dialErr {
                dialed <- connection
            }

            return ownerOf(connection), dialErr
        },
        publishHalf: publishHalf{joinBound: closeJoinTimeout},
    }

    deliveries := make(chan amqp091.Delivery)
    close(deliveries)

    runtimeInstance := newReconnectRuntime(context.Background())
    out := make(chan messagebuscontract.Envelope)

    instance.startConsumeLoop(runtimeInstance, nil, 0, "", deliveries, &subscription{envelopes: out})

    <-dialing

    closeDone := make(chan struct{})
    go func() {
        instance.CloseWithContext(t.Context())
        close(closeDone)
    }()

    <-closeDone
    close(release)

    select {
    case connection := <-dialed:
        deadline := time.Now().Add(5 * time.Second)
        for false == connection.IsClosed() {
            if true == time.Now().After(deadline) {
                t.Fatal("the connection the dial yielded after Close was never drained: it would leak a broker connection per interrupted dial")
            }
            time.Sleep(10 * time.Millisecond)
        }
    case <-time.After(5 * time.Second):
        t.Fatal("the dialer never completed against the live broker")
    }
}

func TestForwardDeliveries_StampsTheGenerationOfItsOwnChannelNotTheTransportCounter(t *testing.T) {
    registry := NewMessageRegistry()
    RegisterMessage[reconnectMessage](registry, "amqp.test.paired-generation")

    serializer := melodyserializer.NewJsonSerializer()

    transport := newTestTransport("melody.amqp.v4.paired-generation", registry, FromDialer(func(dialContext context.Context) (*Connection, error) {
        return nil, errors.New("no broker in this test")
    }), TransportConfig{
        Serializer: serializer,
    })

    transport.mutex.Lock()
    transport.consumeGeneration = 3
    transport.mutex.Unlock()

    body, serializeErr := serializer.Serialize(reconnectMessage{Id: 1})
    if nil != serializeErr {
        t.Fatalf("serialize: %v", serializeErr)
    }

    ctx, cancel := context.WithCancel(context.Background())
    defer cancel()

    runtimeInstance := newReconnectRuntime(ctx)

    deliveries := make(chan amqp091.Delivery, 1)
    deliveries <- amqp091.Delivery{
        Headers:     amqp091.Table{HeaderMessageType: "amqp.test.paired-generation"},
        Body:        body,
        DeliveryTag: 7,
    }
    close(deliveries)

    out := make(chan messagebuscontract.Envelope)
    done := make(chan forwardReason, 1)

    go func() {
        done <- transport.forwardDeliveries(runtimeInstance, nil, 2, deliveries, out)
    }()

    var envelopeInstance messagebuscontract.Envelope

    select {
    case envelopeInstance = <-out:
    case <-time.After(2 * time.Second):
        t.Fatalf("forwardDeliveries did not forward the buffered delivery")
    }

    select {
    case reason := <-done:
        if forwardChannelLost != reason {
            t.Fatalf("expected forwardChannelLost after the deliveries channel closed, got %v", reason)
        }
    case <-time.After(2 * time.Second):
        t.Fatalf("forwardDeliveries did not return after the deliveries channel closed")
    }

    stamp, exists := melodymessagebus.LastStampOfType[DeliveryStamp](envelopeInstance)
    if false == exists {
        t.Fatalf("expected a delivery stamp on the forwarded envelope")
    }

    if 2 != stamp.Generation {
        t.Fatalf("expected the delivery stamped with the generation of its own channel (2), got %d", stamp.Generation)
    }

    if stamp.Generation == transport.currentGeneration() {
        t.Fatalf("expected the stamp to disagree with the transport counter, so the ack guard refuses the dead channel's tag")
    }
}

func TestEnsureConsumeChannel_AnswersTheCachedChannelWithItsOwnGeneration(t *testing.T) {
    transport := newTestTransport("melody.amqp.v4.cached-generation", NewMessageRegistry(), FromDialer(func(dialContext context.Context) (*Connection, error) {
        return nil, errors.New("no broker in this test")
    }), TransportConfig{})

    cachedChannel := &amqp091.Channel{}

    transport.mutex.Lock()
    transport.consumeChannel = cachedChannel
    transport.consumeGeneration = 4
    transport.mutex.Unlock()

    channel, generation, channelErr := transport.ensureConsumeChannel(context.Background())
    if nil != channelErr {
        t.Fatalf("ensureConsumeChannel: %v", channelErr)
    }

    if channel != cachedChannel {
        t.Fatalf("expected the cached open channel to be answered")
    }

    if 4 != generation {
        t.Fatalf("expected the cached channel answered with its own generation 4, got %d", generation)
    }
}

const (
    wedgeCallTimeout       = 200 * time.Millisecond
    wedgeWarmupCallTimeout = 5 * time.Second
    wedgeCloseTimeout      = time.Second
)

func newWedgeTestTransport(t *testing.T, connection *amqp091.Connection, dialer Dialer) (*Transport, containercontract.Runtime) {
    t.Helper()

    registry := NewMessageRegistry()
    RegisterMessage[testMessage](registry, "amqp.test.wedge.message")

    var source ConnectionSource
    if nil != connection {
        source = borrowedSource(connection)
    } else {
        source = FromDialer(dialer)
    }

    transport := newTestTransport("melody.amqp.v4.test.wedge", registry, source, TransportConfig{
        CallTimeout:  bound.Of(wedgeWarmupCallTimeout),
        CloseTimeout: bound.Of(wedgeCloseTimeout),
    })

    serviceContainer := container.NewContainer(container.ContainerConfig{})
    runtimeInstance := runtime.NewRun(context.Background(), serviceContainer.NewScope())

    if sendErr := transport.Send(runtimeInstance, melodymessagebus.NewEnvelope(testMessage{Id: 1, Name: "healthy"}, nil)); nil != sendErr {
        t.Fatalf("healthy send: %v", sendErr)
    }

    transport.callTimeout = wedgeCallTimeout
    transport.confirmationTimeout = wedgeCallTimeout

    return transport, runtimeInstance
}

func TestTransport_SendReturnsWithinTheCallTimeoutOnAWedgedWrite(t *testing.T) {
    dsn := amqpDsnOrSkip(t)
    connection, gated := dialGated(t, dsn)
    transport, runtimeInstance := newWedgeTestTransport(t, connection, nil)

    gated.Wedge()

    outcome := make(chan error, 1)
    go func() { outcome <- transport.Send(runtimeInstance, melodymessagebus.NewEnvelope(testMessage{Id: 2, Name: "wedged"}, nil)) }()

    sendErr := awaitOutcome(t, "send on a wedged write", outcome, 2*time.Second)
    if nil == sendErr {
        t.Fatalf("expected the wedged send to fail")
    }

    if false == errors.Is(sendErr, errPublishTimedOut) {
        t.Fatalf("expected the publish-timeout sentinel, got: %v", sendErr)
    }

    if 1 != gated.BlockedWrites() {
        t.Fatalf("expected exactly one write to have been blocked, got %d", gated.BlockedWrites())
    }
}

func TestTransport_ATimedOutSendOnAnOwnedConnectionRedialsAndDelivers(t *testing.T) {
    dsn := amqpDsnOrSkip(t)
    dialer := newGatedDialer(t, dsn)
    transport, runtimeInstance := newWedgeTestTransport(t, nil, dialer.Dial)
    defer transport.CloseWithContext(context.Background())

    if 1 != dialer.Dials() {
        t.Fatalf("expected one dial before the wedge, got %d", dialer.Dials())
    }

    dialer.Latest().Wedge()

    outcome := make(chan error, 1)
    go func() { outcome <- transport.Send(runtimeInstance, melodymessagebus.NewEnvelope(testMessage{Id: 2, Name: "wedged"}, nil)) }()

    if sendErr := awaitOutcome(t, "send on a wedged owned connection", outcome, 5*time.Second); nil != sendErr {
        t.Fatalf("expected the send to be retried on a fresh connection and succeed, got: %v", sendErr)
    }

    if 2 != dialer.Dials() {
        t.Fatalf("expected the wedged connection to have been cut and redialed once, got %d dials", dialer.Dials())
    }
}

func TestTransport_ASecondSendOnAWedgedCallerOwnedConnectionIsRefusedAtOnce(t *testing.T) {
    dsn := amqpDsnOrSkip(t)
    connection, gated := dialGated(t, dsn)
    transport, runtimeInstance := newWedgeTestTransport(t, connection, nil)

    gated.Wedge()

    outcome := make(chan error, 1)
    go func() { outcome <- transport.Send(runtimeInstance, melodymessagebus.NewEnvelope(testMessage{Id: 2, Name: "wedged"}, nil)) }()

    firstErr := awaitOutcome(t, "send on a wedged write", outcome, 2*time.Second)
    if nil == firstErr || false == strings.Contains(firstErr.Error(), "did not return within the call timeout on a caller-owned connection") {
        t.Fatalf("expected the first send to report the call timeout on a caller-owned connection, got: %v", firstErr)
    }

    go func() { outcome <- transport.Send(runtimeInstance, melodymessagebus.NewEnvelope(testMessage{Id: 3, Name: "while-wedged"}, nil)) }()

    secondErr := awaitOutcome(t, "send while wedged", outcome, 2*time.Second)
    if nil == secondErr || false == strings.Contains(secondErr.Error(), "an earlier write is still blocked on this connection") {
        t.Fatalf("expected the second send to be refused for the earlier blocked write, got: %v", secondErr)
    }

    if 1 != gated.BlockedWrites() {
        t.Fatalf("expected the refusal to reach the socket zero times, got %d blocked writes", gated.BlockedWrites())
    }
}

func TestTransport_CloseReturnsWhileASendWriteIsWedgedOnAnOwnedConnection(t *testing.T) {
    dsn := amqpDsnOrSkip(t)
    dialer := newGatedDialer(t, dsn)
    transport, runtimeInstance := newWedgeTestTransport(t, nil, dialer.Dial)

    dialer.Latest().Wedge()

    sendOutcome := make(chan error, 1)
    go func() { sendOutcome <- transport.Send(runtimeInstance, melodymessagebus.NewEnvelope(testMessage{Id: 2, Name: "wedged"}, nil)) }()

    closeOutcome := make(chan error, 1)
    go func() { closeOutcome <- transport.CloseWithContext(t.Context()) }()

    awaitOutcome(t, "close while a send write is wedged", closeOutcome, 3*time.Second)
    awaitOutcome(t, "the wedged send after close", sendOutcome, 3*time.Second)
}

func TestTransport_CloseReturnsAndNamesTheBlockedWriteOnAWedgedCallerOwnedConnection(t *testing.T) {
    dsn := amqpDsnOrSkip(t)
    connection, gated := dialGated(t, dsn)
    transport, runtimeInstance := newWedgeTestTransport(t, connection, nil)

    gated.Wedge()

    sendOutcome := make(chan error, 1)
    go func() { sendOutcome <- transport.Send(runtimeInstance, melodymessagebus.NewEnvelope(testMessage{Id: 2, Name: "wedged"}, nil)) }()

    if sendErr := awaitOutcome(t, "send on a wedged write", sendOutcome, 2*time.Second); nil == sendErr {
        t.Fatalf("expected the wedged send to fail")
    }

    closeOutcome := make(chan error, 1)
    go func() { closeOutcome <- transport.CloseWithContext(t.Context()) }()

    closeErr := awaitOutcome(t, "close on a wedged caller-owned connection", closeOutcome, 3*time.Second)
    if nil == closeErr || false == strings.Contains(closeErr.Error(), "left a publish write blocked on a caller-owned connection") {
        t.Fatalf("expected close to name the write it could not end, got: %v", closeErr)
    }
}

func TestClose_WaitsForTheInFlightPublishBeforeClosingTheChannel(t *testing.T) {
    instance := &Transport{
        queue:       "orders",
        closeSignal: make(chan struct{}),
        reconnect:   defaultReconnect,
        callTimeout: 2 * time.Second,
        publishHalf: publishHalf{joinBound: closeJoinTimeout},
    }

    releaseInstancePublish := holdPublishMutex(t, &instance.publishMutex)

    closed := make(chan error, 1)
    go func() { closed <- instance.CloseWithContext(t.Context()) }()

    refuseOutcome(t, "close while a publish holds the mutex", closed, 200*time.Millisecond)

    releaseInstancePublish()

    awaitOutcome(t, "close after the publish released the mutex", closed, 2*time.Second)
}

func TestTransport_AnOwnedConnectionClosesUnderCloseTimeout(t *testing.T) {
    cases := []struct {
        callTimeout  time.Duration
        closeTimeout time.Duration
    }{
        {callTimeout: time.Millisecond, closeTimeout: 600 * time.Millisecond},
        {callTimeout: time.Hour, closeTimeout: 300 * time.Millisecond},
    }

    for _, testCase := range cases {
        fake := dialFakeBroker(t)

        transport := newTestTransport("melody.amqp.v4.test.close.stretch", NewMessageRegistry(), FromDialer(func(dialContext context.Context) (*Connection, error) { return ownerOf(fake.connection), nil }), TransportConfig{
            CallTimeout:  bound.Of(testCase.callTimeout),
            CloseTimeout: bound.Of(testCase.closeTimeout),
        })

        if _, connectErr := transport.connect(context.Background()); nil != connectErr {
            t.Fatalf("the fake broker connection was not taken: %v", connectErr)
        }

        if false == transport.ownsConnection {
            t.Fatalf("this test needs a transport that OWNS its connection")
        }

        started := time.Now()
        closeOutcome := make(chan error, 1)
        go func() { closeOutcome <- transport.CloseWithContext(t.Context()) }()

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

func TestTransport_ThePublishJoinStillFollowsCallTimeout(t *testing.T) {
    instance := &Transport{
        queue:       "orders",
        closeSignal: make(chan struct{}),
        reconnect:   defaultReconnect,
        callTimeout: 100 * time.Millisecond,
        publishHalf: publishHalf{joinBound: time.Hour},
    }

    releaseInstancePublish := holdPublishMutex(t, &instance.publishMutex)
    defer releaseInstancePublish()

    started := time.Now()
    closed := make(chan error, 1)
    go func() { closed <- instance.CloseWithContext(t.Context()) }()

    if closeErr := awaitOutcome(t, "close past the call timeout", closed, 2*time.Second); nil != closeErr {
        t.Fatalf("expected a close with no write in flight and no connection to answer nil, got: %v", closeErr)
    }

    if elapsed := time.Since(started); elapsed > time.Second {
        t.Fatalf("expected the join to give up after the call timeout, not the hour-long join bound, it took %s", elapsed)
    }
}

func TestDecode_ReadsAByteArrayMessageTypeHeader(t *testing.T) {
    registry := NewMessageRegistry()
    RegisterMessage[testMessage](registry, "amqp.test.message")

    instance := &Transport{
        queue:      "orders",
        registry:   registry,
        serializer: melodyserializer.NewJsonSerializer(),
    }

    body, marshalErr := json.Marshal(testMessage{Id: 7, Name: "bytes"})
    if nil != marshalErr {
        t.Fatalf("marshal: %v", marshalErr)
    }

    envelopeInstance, decodeErr := instance.decode(amqp091.Delivery{
        Headers:     amqp091.Table{HeaderMessageType: []byte("amqp.test.message")},
        Body:        body,
        DeliveryTag: 1,
    }, 1)
    if nil != decodeErr {
        t.Fatalf("decode: %v", decodeErr)
    }

    message, ok := envelopeInstance.Message().(testMessage)
    if false == ok || 7 != message.Id {
        t.Fatalf("expected the byte-array typed delivery to decode into the registered message, got %#v", envelopeInstance.Message())
    }

    _, untypedErr := instance.decode(amqp091.Delivery{
        Headers: amqp091.Table{HeaderMessageType: int32(7)},
        Body:    body,
    }, 1)
    if nil == untypedErr || false == strings.Contains(untypedErr.Error(), "missing the message type header") {
        t.Fatalf("expected a header of another type to read as absent, got: %v", untypedErr)
    }
}

func TestTransport_CloseReturnsWhenTheSocketWedgedWhileIdle(t *testing.T) {
    dsn := amqpDsnOrSkip(t)
    dialer := newGatedDialer(t, dsn)
    transport, _ := newWedgeTestTransport(t, nil, dialer.Dial)

    dialer.Latest().Wedge()

    closeOutcome := make(chan error, 1)
    go func() { closeOutcome <- transport.CloseWithContext(t.Context()) }()

    awaitOutcome(t, "close on a socket that wedged while idle", closeOutcome, 3*time.Second)
}

func TestTransport_SendIsBoundedWhenTheBrokerNeverConfirms(t *testing.T) {
    dsn := amqpDsnOrSkip(t)
    connection, gated := dialGated(t, dsn)
    transport, runtimeInstance := newWedgeTestTransport(t, connection, nil)
    defer gated.ReleaseReplies()

    gated.HoldReplies()

    outcome := make(chan error, 1)
    go func() {
        outcome <- transport.Send(runtimeInstance, melodymessagebus.NewEnvelope(testMessage{Id: 2, Name: "unconfirmed"}, nil))
    }()

    sendErr := awaitOutcome(t, "send whose confirmation never arrives", outcome, 3*time.Second)
    if nil == sendErr {
        t.Fatalf("expected the unconfirmed send to fail")
    }

    if false == strings.Contains(sendErr.Error(), "confirmation wait failed") {
        t.Fatalf("expected the refusal to name the confirmation wait, got: %v", sendErr)
    }
}

func TestTransport_ASendQueuedBehindAnotherIsNotReportedAsAWedgedWrite(t *testing.T) {
    dsn := amqpDsnOrSkip(t)
    connection, _ := dialGated(t, dsn)
    transport, runtimeInstance := newWedgeTestTransport(t, connection, nil)

    releaseTransportPublish := holdPublishMutex(t, &transport.publishMutex)

    outcome := make(chan error, 1)
    go func() {
        outcome <- transport.Send(runtimeInstance, melodymessagebus.NewEnvelope(testMessage{Id: 2, Name: "queued"}, nil))
    }()

    sendErr := awaitOutcome(t, "send queued behind the publish mutex", outcome, 3*time.Second)

    releaseTransportPublish()

    if nil == sendErr || false == strings.Contains(sendErr.Error(), "did not reach the socket within the call timeout") {
        t.Fatalf("expected the refusal to name the queue rather than a blocked write, got: %v", sendErr)
    }

    if false == errors.Is(sendErr, errPublishTimedOut) {
        t.Fatalf("expected the publish-timeout sentinel, got: %v", sendErr)
    }

    transport.mutex.Lock()
    wedged := transport.wedged
    transport.mutex.Unlock()

    if true == wedged {
        t.Fatalf("a send that never reached the socket marked the transport wedged")
    }
}

func TestTransport_APublishAbandonedWhileQueuedIsNeverWritten(t *testing.T) {
    dsn := amqpDsnOrSkip(t)
    connection, _ := dialGated(t, dsn)
    transport, runtimeInstance := newWedgeTestTransport(t, connection, nil)

    before := publishedFrameCount(t, connection)

    releaseTransportPublish := holdPublishMutex(t, &transport.publishMutex)

    outcome := make(chan error, 1)
    go func() {
        outcome <- transport.Send(runtimeInstance, melodymessagebus.NewEnvelope(testMessage{Id: 2, Name: "abandoned"}, nil))
    }()

    if sendErr := awaitOutcome(t, "abandoned send", outcome, 3*time.Second); nil == sendErr {
        t.Fatalf("expected the queued send to fail")
    }

    releaseTransportPublish()

    awaitNoPublishGoroutine(t, "(*Transport).publishOnce.func", 3*time.Second)

    if sendErr := transport.Send(runtimeInstance, melodymessagebus.NewEnvelope(testMessage{Id: 3, Name: "fence"}, nil)); nil != sendErr {
        t.Fatalf("fence send: %v", sendErr)
    }

    after := publishedFrameCount(t, connection)
    if before+1 != after {
        t.Fatalf("the abandoned publish reached the broker: the queue went from %d to %d, and only the fence was sent after it", before, after)
    }
}

func publishedFrameCount(t *testing.T, connection *amqp091.Connection) int {
    t.Helper()

    channel, channelErr := connection.Channel()
    if nil != channelErr {
        t.Fatalf("inspect channel: %v", channelErr)
    }
    defer channel.Close()

    queue, inspectErr := channel.QueueInspect("melody.amqp.v4.test.wedge")
    if nil != inspectErr {
        t.Fatalf("inspect: %v", inspectErr)
    }

    return queue.Messages
}

func TestTransport_IsClosingAnswersWhileAChannelCloseIsOnAWedgedSocket(t *testing.T) {
    dsn := amqpDsnOrSkip(t)
    connection, gated := dialGated(t, dsn)
    transport, _ := newWedgeTestTransport(t, connection, nil)

    channel, _, _, channelErr := transport.ensurePublishChannel(context.Background())
    if nil != channelErr {
        t.Fatalf("ensurePublishChannel: %v", channelErr)
    }

    gated.Wedge()

    go transport.resetPublishChannel(channel)

    awaitBlockedWrites(t, gated, 1)

    answered := make(chan bool, 1)
    go func() { answered <- transport.isClosing() }()

    select {
    case <-answered:
    case <-time.After(2 * time.Second):
        t.Fatalf("isClosing did not answer while a channel close was on the wedged socket")
    }
}

func TestTransport_AWedgedRefusalIsNotReportedAsRetryable(t *testing.T) {
    dsn := amqpDsnOrSkip(t)
    connection, gated := dialGated(t, dsn)
    transport, runtimeInstance := newWedgeTestTransport(t, connection, nil)

    gated.Wedge()

    outcome := make(chan error, 1)
    go func() {
        outcome <- transport.Send(runtimeInstance, melodymessagebus.NewEnvelope(testMessage{Id: 2, Name: "wedging"}, nil))
    }()

    if firstErr := awaitOutcome(t, "wedging send", outcome, 3*time.Second); nil == firstErr {
        t.Fatalf("expected the wedging send to fail")
    }

    publishing, buildErr := transport.buildPublishing(melodymessagebus.NewEnvelope(testMessage{Id: 3, Name: "refused"}, nil), "", false)
    if nil != buildErr {
        t.Fatalf("buildPublishing: %v", buildErr)
    }

    exchange, routingKey := transport.mainTarget()

    recoverable, refusalErr := transport.publishRecoverable(runtimeInstance.Context(), exchange, routingKey, publishing)
    if nil == refusalErr {
        t.Fatalf("expected the send to be refused while the earlier write is blocked")
    }

    if true == recoverable {
        t.Fatalf("the refusal was reported as recoverable, so a caller that keeps trying would spend its attempts on it")
    }
}

func TestTransport_CloseClosesTheChannelsWhenNoWriteIsInFlight(t *testing.T) {
    dsn := amqpDsnOrSkip(t)
    connection, _ := dialGated(t, dsn)
    transport, _ := newWedgeTestTransport(t, connection, nil)

    channel, _, _, channelErr := transport.ensurePublishChannel(context.Background())
    if nil != channelErr {
        t.Fatalf("ensurePublishChannel: %v", channelErr)
    }

    releaseTransportPublish := holdPublishMutex(t, &transport.publishMutex)
    defer releaseTransportPublish()

    closeErr := transport.CloseWithContext(t.Context())

    if nil != closeErr && true == strings.Contains(closeErr.Error(), "left a publish write blocked") {
        t.Fatalf("close named a blocked write over a socket that was never wedged: %v", closeErr)
    }

    if false == channel.IsClosed() {
        t.Fatalf("close left the publish channel open on a caller-owned connection with nothing in flight")
    }
}

func TestTransport_ATurnTimeoutIsWorthAFurtherAttemptWithoutFaultingTheChannel(t *testing.T) {
    dsn := amqpDsnOrSkip(t)
    connection, _ := dialGated(t, dsn)
    transport, runtimeInstance := newWedgeTestTransport(t, connection, nil)

    publishing, buildErr := transport.buildPublishing(melodymessagebus.NewEnvelope(testMessage{Id: 4, Name: "queued"}, nil), "", false)
    if nil != buildErr {
        t.Fatalf("buildPublishing: %v", buildErr)
    }

    exchange, routingKey := transport.mainTarget()

    transport.mutex.Lock()
    channelBefore := transport.publishChannel
    transport.mutex.Unlock()

    releaseTransportPublish := holdPublishMutex(t, &transport.publishMutex)

    outcome := make(chan error, 1)
    var disposition publishDisposition
    go func() {
        _, once, onceErr := transport.publishOnce(runtimeInstance.Context(), exchange, routingKey, publishing)
        disposition = once
        outcome <- onceErr
    }()

    onceErr := awaitOutcome(t, "publish that only stood in the queue", outcome, 3*time.Second)

    recoverableOutcome := make(chan error, 1)
    var recoverable bool
    go func() {
        answer, recoverableErr := transport.publishRecoverable(runtimeInstance.Context(), exchange, routingKey, publishing)
        recoverable = answer
        recoverableOutcome <- recoverableErr
    }()

    awaitOutcome(t, "publishRecoverable on a turn timeout", recoverableOutcome, 3*time.Second)

    releaseTransportPublish()

    if nil == onceErr || false == errors.Is(onceErr, errPublishTimedOut) {
        t.Fatalf("expected the queued send to be refused with the publish-timeout sentinel, got: %v", onceErr)
    }

    if true == disposition.channelFaulted {
        t.Fatalf("a publish that never reached the socket blamed the channel, so the retry would tear down a channel it never used")
    }

    if false == disposition.furtherAttemptMayRecover {
        t.Fatalf("a publish that only waited for its turn was reported as unrecoverable, so a requeue gives up its remaining attempts on it")
    }

    if false == recoverable {
        t.Fatalf("publishRecoverable did not pass the turn timeout on as recoverable, which is the answer publishRequeue reads")
    }

    transport.mutex.Lock()
    channelAfter := transport.publishChannel
    transport.mutex.Unlock()

    if channelBefore != channelAfter {
        t.Fatalf("the cached publish channel was torn down over a publish that never reached the socket")
    }
}

func TestTransport_ResolveExpiredWriteAnswersAWriteThatAlreadyReturned(t *testing.T) {
    dsn := amqpDsnOrSkip(t)
    dialer := newGatedDialer(t, dsn)
    transport, _ := newWedgeTestTransport(t, nil, dialer.Dial)

    transport.mutex.Lock()
    connection := transport.connection
    transport.mutex.Unlock()

    if nil == connection || true == connection.IsClosed() {
        t.Fatalf("the transport must own a live connection for this probe to mean anything")
    }

    written := make(chan struct{})
    close(written)

    finished := errors.New("the outcome the write itself produced")
    outcome := make(chan publishOutcome, 1)
    outcome <- publishOutcome{disposition: publishDisposition{channelFaulted: true, furtherAttemptMayRecover: true}, err: finished}

    exchange, routingKey := transport.mainTarget()

    disposition, resolvedErr := transport.resolveExpiredWrite(exchange, routingKey, nil, written, outcome)

    if false == errors.Is(resolvedErr, finished) {
        t.Fatalf("expected the publish's own outcome, got: %v", resolvedErr)
    }

    if false == disposition.channelFaulted || false == disposition.furtherAttemptMayRecover {
        t.Fatalf("the publish's own disposition was replaced by the abandon's, got %+v", disposition)
    }

    if true == connection.IsClosed() {
        t.Fatalf("a write that had already returned was abandoned: the connection was cut under a publish that was done")
    }
}

func TestTeardownStretchWithin_AnswersTheRemainderOrThePackageBound(t *testing.T) {
    if answered := teardownStretchWithin(context.Background(), closeJoinTimeout); closeJoinTimeout != answered {
        t.Fatalf("a context with no deadline answered %s, wanted the package bound %s", answered, closeJoinTimeout)
    }

    boundedContext, cancelBounded := context.WithTimeout(context.Background(), 250*time.Millisecond)
    defer cancelBounded()

    answered := teardownStretchWithin(boundedContext, closeJoinTimeout)
    if 0 >= answered || 250*time.Millisecond < answered {
        t.Fatalf("a 250ms deadline answered %s", answered)
    }

    spentContext, cancelSpent := context.WithTimeout(context.Background(), time.Nanosecond)
    defer cancelSpent()

    time.Sleep(5 * time.Millisecond)

    if answered := teardownStretchWithin(spentContext, closeJoinTimeout); 0 != answered {
        t.Fatalf("a spent deadline answered %s, wanted zero", answered)
    }
}

func TestTeardownStretchWithin_ClampsAGenerousDeadlineToThePackageBound(t *testing.T) {
    generousContext, cancelGenerous := context.WithTimeout(context.Background(), time.Hour)
    defer cancelGenerous()

    if answered := teardownStretchWithin(generousContext, closeJoinTimeout); closeJoinTimeout != answered {
        t.Fatalf("an hour-long deadline gave one stretch %s, wanted it clamped to the package bound %s", answered, closeJoinTimeout)
    }
}

func TestTeardownStretchWithin_ACancelledContextWithoutADeadlineDoesNotWait(t *testing.T) {
    cancelledContext, cancel := context.WithCancel(context.Background())
    cancel()

    if _, hasDeadline := cancelledContext.Deadline(); true == hasDeadline {
        t.Fatalf("the probe needs a context with a cancellation and NO deadline, this one carries a deadline")
    }

    if answered := teardownStretchWithin(cancelledContext, closeJoinTimeout); 0 != answered {
        t.Fatalf("a cancelled context answered %s, wanted zero", answered)
    }
}

func TestTransport_LockWithinTakesAFreeMutexAtAZeroBound(t *testing.T) {
    var mutex sync.Mutex

    if false == lockWithin(&mutex, 0) {
        t.Fatalf("a free mutex was reported as a failed join at a zero bound")
    }

    mutex.Unlock()
}

func TestTransport_LockWithinStillRefusesAHeldMutexAtAZeroBound(t *testing.T) {
    var mutex sync.Mutex

    mutex.Lock()
    defer mutex.Unlock()

    if true == lockWithin(&mutex, 0) {
        t.Fatalf("a held mutex was reported as joined at a zero bound")
    }
}

func TestTransport_CloseChannelsWithinAnswersNothingToCloseAtAZeroBound(t *testing.T) {
    if closeErrs := closeChannelsWithin(0); 0 != len(closeErrs) {
        t.Fatalf("closing no channels at all reported %d failures: %v", len(closeErrs), closeErrs)
    }

    if closeErrs := closeChannelsWithin(0, nil, nil); 0 != len(closeErrs) {
        t.Fatalf("closing two nil channels reported %d failures: %v", len(closeErrs), closeErrs)
    }
}

func TestTransport_CloseWithContextClosesAnOwnedConnectionUnderACancelledContext(t *testing.T) {
    dsn := amqpDsnOrSkip(t)

    transport := newTestTransport("melody.amqp.v4.test.spent.teardown", NewMessageRegistry(), FromDialer(func(dialContext context.Context) (*Connection, error) { return ownedDial(dsn) }), TransportConfig{})

    if _, connectErr := transport.connect(context.Background()); nil != connectErr {
        t.Fatalf("the connection was not opened, so nothing below measures a healthy close: %v", connectErr)
    }

    if false == transport.ownsConnection {
        t.Fatalf("this test needs a transport that OWNS its connection; it measures the owned branch")
    }

    cancelledContext, cancel := context.WithCancel(context.Background())
    cancel()

    if _, hasDeadline := cancelledContext.Deadline(); true == hasDeadline {
        t.Fatalf("this test needs a cancellation with NO deadline, this context carries one")
    }

    if closeErr := transport.CloseWithContext(cancelledContext); nil != closeErr {
        t.Fatalf("a healthy owned connection closed under a cancellation reported a failure: %v", closeErr)
    }
}

func TestTransport_CloseWithContextClosesAnOwnedConnectionUnderASpentDeadline(t *testing.T) {
    dsn := amqpDsnOrSkip(t)

    transport := newTestTransport("melody.amqp.v4.test.spent.teardown.deadline", NewMessageRegistry(), FromDialer(func(dialContext context.Context) (*Connection, error) { return ownedDial(dsn) }), TransportConfig{})

    if _, connectErr := transport.connect(context.Background()); nil != connectErr {
        t.Fatalf("the connection was not opened, so nothing below measures a healthy close: %v", connectErr)
    }

    spentContext, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
    defer cancel()

    if closeErr := transport.CloseWithContext(spentContext); nil != closeErr {
        t.Fatalf("a healthy owned connection closed under a spent deadline reported a failure: %v", closeErr)
    }
}

func TestTransport_CloseWithContextStillReportsACutWedgedWrite(t *testing.T) {
    dsn := amqpDsnOrSkip(t)
    connection, gated := dialGated(t, dsn)
    transport, runtimeInstance := newWedgeTestTransport(t, nil, func(dialContext context.Context) (*Connection, error) { return ownerOf(connection), nil })

    if false == transport.ownsConnection {
        t.Fatalf("this test needs a transport that OWNS its connection; it measures the cut of the owned branch")
    }

    gated.Wedge()

    sending := make(chan error, 1)
    go func() {
        sending <- transport.Send(runtimeInstance, melodymessagebus.NewEnvelope(testMessage{Id: 3, Name: "wedged"}, nil))
    }()

    deadline := time.Now().Add(2 * time.Second)
    for 0 == transport.writesInFlight.Load() {
        if true == time.Now().After(deadline) {
            t.Fatalf("the send never reached the socket; there is nothing wedged for the close to cut")
        }

        time.Sleep(5 * time.Millisecond)
    }

    spentContext, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
    defer cancel()

    closeErr := transport.CloseWithContext(spentContext)

    <-sending

    if nil == closeErr {
        t.Fatalf("a cut wedged write was reported as a clean close")
    }
}

func TestTransport_CloseWithContextLeavesTheChannelsOfACallerOwnedConnectionToCloseUnderASpentDeadline(t *testing.T) {
    dsn := amqpDsnOrSkip(t)
    connection, _ := dialGated(t, dsn)
    transport, runtimeInstance := newWedgeTestTransport(t, connection, nil)

    if true == transport.ownsConnection {
        t.Fatalf("this test needs a connection the CALLER owns; it measures the channel branch")
    }

    if sendErr := transport.Send(runtimeInstance, melodymessagebus.NewEnvelope(testMessage{Id: 4, Name: "healthy"}, nil)); nil != sendErr {
        t.Fatalf("the send did not open the publish channel, so nothing below measures an open channel: %v", sendErr)
    }

    transport.mutex.Lock()
    publishChannel := transport.publishChannel
    transport.mutex.Unlock()

    if nil == publishChannel {
        t.Fatalf("expected the send to leave a publish channel open")
    }

    spentContext, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
    defer cancel()

    if closeErr := transport.CloseWithContext(spentContext); nil != closeErr {
        t.Fatalf("a channel close given no time was reported as a failure: %v", closeErr)
    }

    deadline := time.Now().Add(2 * time.Second)
    for false == publishChannel.IsClosed() {
        if true == time.Now().After(deadline) {
            t.Fatalf("the channel left to close on its own never did")
        }

        time.Sleep(5 * time.Millisecond)
    }
}

func TestTransport_CloseWithContextStillReportsTheChannelsOfACallerOwnedConnectionThatOutliveAPositiveBound(t *testing.T) {
    dsn := amqpDsnOrSkip(t)
    connection, gated := dialGated(t, dsn)
    transport, runtimeInstance := newWedgeTestTransport(t, connection, nil)

    if true == transport.ownsConnection {
        t.Fatalf("this test needs a connection the CALLER owns; it measures the channel branch")
    }

    if sendErr := transport.Send(runtimeInstance, melodymessagebus.NewEnvelope(testMessage{Id: 5, Name: "healthy"}, nil)); nil != sendErr {
        t.Fatalf("the send did not open the publish channel: %v", sendErr)
    }

    gated.Wedge()

    boundedContext, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
    defer cancel()

    closeErr := transport.CloseWithContext(boundedContext)
    if nil == closeErr || false == strings.Contains(closeErr.Error(), "did not return within the bound") {
        t.Fatalf("a channel close that outlived a positive bound was not reported: %v", closeErr)
    }
}

func TestTransport_CloseWithContextStillReportsAnOwnedConnectionThatOutlivesAPositiveBound(t *testing.T) {
    dsn := amqpDsnOrSkip(t)
    connection, gated := dialGated(t, dsn)
    transport, _ := newWedgeTestTransport(t, nil, func(dialContext context.Context) (*Connection, error) { return ownerOf(connection), nil })

    if _, connectErr := transport.connect(context.Background()); nil != connectErr {
        t.Fatalf("the connection was not opened: %v", connectErr)
    }

    if false == transport.ownsConnection {
        t.Fatalf("this test needs a transport that OWNS its connection")
    }

    gated.Wedge()

    boundedContext, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
    defer cancel()

    if closeErr := transport.CloseWithContext(boundedContext); nil == closeErr {
        t.Fatalf("an owned connection whose close outlived a positive bound was reported as a clean close")
    }
}

func TestTransport_MainTargetIsTheConfiguredExchangeAndRoutingKey(t *testing.T) {
    routed := &Transport{queue: "orders.queue", exchange: "orders.direct", routingKey: "orders"}
    if exchange, routingKey := routed.mainTarget(); "orders.direct" != exchange || "orders" != routingKey {
        t.Fatalf("expected the configured exchange and routing key, got %q %q", exchange, routingKey)
    }

    direct := &Transport{queue: "orders.queue", routingKey: "ignored"}
    if exchange, routingKey := direct.mainTarget(); "" != exchange || "orders.queue" != routingKey {
        t.Fatalf("expected the default exchange keyed by the queue, got %q %q", exchange, routingKey)
    }
}

func TestTransport_SendRoutesThroughTheConfiguredExchangeAndRoutingKey(t *testing.T) {
    dsn := amqpDsnOrSkip(t)

    provider := NewProvider("melody", ProviderConfig{})
    connectionOwner, openErr := provider.Open(newReconnectRuntime(t.Context()), dsn)
    if nil != openErr {
        t.Fatalf("open connection: %v", openErr)
    }
    connection := connectionOwner.Raw()
    defer connectionOwner.CloseWithContext(context.Background())

    suffix := strconv.FormatInt(time.Now().UnixNano(), 10)
    queueName := "melody.amqp.v4.test.routed." + suffix
    exchangeName := "melody.amqp.v4.test.direct." + suffix

    registry := NewMessageRegistry()
    RegisterMessage[testMessage](registry, "amqp.test.message")

    transport := newTestTransport(queueName, registry, borrowedSource(connection), TransportConfig{
        Exchange:   exchangeName,
        RoutingKey: "orders",
    })
    defer transport.CloseWithContext(context.Background())

    ctx, cancel := context.WithCancel(context.Background())
    defer cancel()

    serviceContainer := container.NewContainer(container.ContainerConfig{})
    runtimeInstance := runtime.NewRun(ctx, serviceContainer.NewScope())

    queueSubscription, receiveErr := transport.Receive(runtimeInstance)
    if nil != receiveErr {
        t.Fatalf("receive: %v", receiveErr)
    }

    queue := queueSubscription.Envelopes()

    channel, channelErr := connection.Channel()
    if nil != channelErr {
        t.Fatalf("open channel: %v", channelErr)
    }
    defer channel.Close()
    defer func() {
        _, _ = channel.QueueDelete(queueName, false, false, false)
        _, _ = channel.QueueDelete(queueName+".delay", false, false, false)
        for _, bucket := range transport.delayBuckets {
            _, _ = channel.QueueDelete(delayBucketQueueName(queueName+".delay", bucket), false, false, false)
        }
        _ = channel.ExchangeDelete(exchangeName, false, false)
    }()

    probeQueue, probeErr := channel.QueueDeclare("", false, true, true, false, nil)
    if nil != probeErr {
        t.Fatalf("declare probe queue: %v", probeErr)
    }

    if bindErr := channel.QueueBind(probeQueue.Name, "orders", exchangeName, false, nil); nil != bindErr {
        t.Fatalf("bind probe queue: %v", bindErr)
    }

    if sendErr := transport.Send(runtimeInstance, melodymessagebus.NewEnvelope(testMessage{Id: 7, Name: "routed"}, nil)); nil != sendErr {
        t.Fatalf("send through the exchange: %v", sendErr)
    }

    select {
    case envelopeInstance := <-queue:
        messageInstance, isType := envelopeInstance.Message().(testMessage)
        if false == isType || 7 != messageInstance.Id {
            t.Fatalf("unexpected message %#v", envelopeInstance.Message())
        }

        if ackErr := transport.Ack(runtimeInstance, envelopeInstance); nil != ackErr {
            t.Fatalf("ack: %v", ackErr)
        }
    case <-time.After(10 * time.Second):
        t.Fatalf("timed out waiting for the message routed through the exchange")
    }

    delivery, delivered, getErr := channel.Get(probeQueue.Name, true)
    if nil != getErr {
        t.Fatalf("read the probe queue: %v", getErr)
    }

    if false == delivered || "amqp.test.message" != delivery.Headers["x-message-type"] {
        t.Fatalf("expected the probe queue bound under the routing key to hold a copy of the send, delivered=%v headers=%v", delivered, delivery.Headers)
    }
}

func TestTransport_CloseWithContextReturnsWithinTheDeadlineWhileTheClientShutdownIsStalled(t *testing.T) {
    wedge := wedgeAPublishOnAFakeBroker(t)
    wedge.beginClientShutdown(t)

    transport := newTestTransport("melody.amqp.v4.test.fake.broker", NewMessageRegistry(), FromDialer(func(dialContext context.Context) (*Connection, error) {
        return nil, errors.New("the fake broker is dialed once, by the test")
    }), TransportConfig{})

    transport.mutex.Lock()
    transport.connection = wedge.connection
    transport.ownsConnection = true
    transport.publishChannel = wedge.channel
    transport.mutex.Unlock()

    holdPublishMutex(t, &transport.publishMutex)
    transport.writesInFlight.Add(1)
    defer transport.writesInFlight.Add(-1)

    bound := 500 * time.Millisecond
    closeContext, cancel := context.WithTimeout(context.Background(), bound)
    defer cancel()

    closeOutcome := make(chan error, 1)
    started := time.Now()
    go func() { closeOutcome <- transport.CloseWithContext(closeContext) }()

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

func TestTransport_AResetOfAChannelWhoseWriteIsWedgedReturnsWithinItsBoundWhileTheClientShutdownIsStalled(t *testing.T) {
    wedge := wedgeAPublishOnAFakeBroker(t)
    wedge.beginClientShutdown(t)

    bound := 300 * time.Millisecond
    instance := &Transport{queue: "orders", publishChannel: wedge.channel}
    instance.joinBound = bound

    reset := make(chan struct{})
    go func() {
        instance.resetPublishChannel(wedge.channel)
        close(reset)
    }()

    select {
    case <-reset:
    case <-time.After(bound + 2*time.Second):
        t.Fatalf("the reset did not return within its bound %s plus two seconds; the channel close is parked on the mutex the wedged write holds", bound)
    }

    if true == writeReturned(wedge.written) {
        t.Fatal("the wedged write returned, so the client's shutdown was not stalled behind it and nothing was measured")
    }
}

func TestTransport_ACutThatDidNotFreeTheWriteIsNoChannelFaultAndASecondSendIsRefusedAtOnce(t *testing.T) {
    wedge := wedgeAPublishOnAFakeBroker(t)
    wedge.beginClientShutdown(t)

    instance := &Transport{queue: "orders", ownsConnection: true, connection: wedge.connection, publishChannel: wedge.channel}
    instance.joinBound = 300 * time.Millisecond

    disposition, abandonErr := instance.abandonWedgedPublish("", "orders", wedge.connection, wedge.written)
    if true == disposition.channelFaulted || false == disposition.furtherAttemptMayRecover || false == errors.Is(abandonErr, errPublishTimedOut) {
        t.Fatalf("expected a timed-out publish that is no channel fault, got %+v %v", disposition, abandonErr)
    }

    /* a refusal that waited out the join bound takes 3s, so the 500ms budget tells it apart under load */
    instance.joinBound = 3 * time.Second

    started := time.Now()
    _, _, _, channelErr := instance.ensurePublishChannel(context.Background())
    elapsed := time.Since(started)

    if false == errors.Is(channelErr, errPublishTimedOut) || false == strings.Contains(channelErr.Error(), "still blocked on this connection") {
        t.Fatalf("expected the second send refused over the blocked write, got %v", channelErr)
    }

    if 500*time.Millisecond < elapsed {
        t.Fatalf("expected the refusal at once, it took %s", elapsed)
    }
}

func TestTransport_ACutOwnedConnectionIsLetGoBeforeTheAbandonReturns(t *testing.T) {
    wedge := wedgeAPublishOnAFakeBroker(t)
    redialed := dialFakeBroker(t)

    dials := 0
    publishReturns := make(chan amqp091.Return)
    instance := &Transport{
        queue:          "orders",
        callTimeout:    time.Second,
        closeSignal:    make(chan struct{}),
        ownsConnection: true,
        connection:     wedge.connection,
        publishChannel: wedge.channel,
        publishReturns: publishReturns,
        consumeChannel: wedge.channel,
        dialer: func(dialContext context.Context) (*Connection, error) {
            dials++

            return ownerOf(redialed.connection), nil
        },
    }
    instance.joinBound = 2 * time.Second

    _, abandonErr := instance.abandonWedgedPublish("", "orders", wedge.connection, wedge.written)
    if false == errors.Is(abandonErr, errPublishTimedOut) {
        t.Fatalf("expected the publish-timeout sentinel, got %v", abandonErr)
    }

    instance.mutex.Lock()
    connection := instance.connection
    publishChannel := instance.publishChannel
    returns := instance.publishReturns
    consumeChannel := instance.consumeChannel
    instance.mutex.Unlock()

    if nil != connection || nil != publishChannel || nil != returns || nil != consumeChannel {
        t.Fatalf("expected the cut connection and its channels let go of, got connection %v publish channel %v returns %v consume channel %v", connection, publishChannel, returns, consumeChannel)
    }

    connected, connectErr := instance.connect(context.Background())
    if nil != connectErr {
        t.Fatalf("expected the next connect to redial, got %v", connectErr)
    }

    if redialed.connection != connected || 1 != dials {
        t.Fatalf("expected the next connect to hand back the redialed connection after one dial, got the cut one %v after %d dials", wedge.connection == connected, dials)
    }
}

func TestTransport_CloseNamesTheWriteLeftBlockedOnAConnectionAnEarlierAbandonCut(t *testing.T) {
    wedge := wedgeAPublishOnAFakeBroker(t)
    wedge.beginClientShutdown(t)

    transport := newTestTransport("melody.amqp.v4.test.fake.broker", NewMessageRegistry(), FromDialer(func(dialContext context.Context) (*Connection, error) {
        return nil, errors.New("the fake broker is dialed once, by the test")
    }), TransportConfig{
        CallTimeout:  bound.Of(200 * time.Millisecond),
        CloseTimeout: bound.Of(300 * time.Millisecond),
    })

    transport.mutex.Lock()
    transport.connection = wedge.connection
    transport.ownsConnection = true
    transport.publishChannel = wedge.channel
    transport.mutex.Unlock()

    holdPublishMutex(t, &transport.publishMutex)
    transport.writesInFlight.Add(1)
    defer transport.writesInFlight.Add(-1)

    disposition, abandonErr := transport.abandonWedgedPublish("", "orders", wedge.connection, wedge.written)
    if true == disposition.channelFaulted || false == errors.Is(abandonErr, errPublishTimedOut) {
        t.Fatalf("expected a cut that did not free the write, got %+v %v", disposition, abandonErr)
    }

    closeContext, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
    defer cancel()

    closeErr := transport.CloseWithContext(closeContext)
    if nil == closeErr || false == strings.Contains(closeErr.Error(), "the owned connection, already cut") {
        t.Fatalf("expected the close to name the write left blocked on the cut connection, got %v", closeErr)
    }
}

func TestIntFromHeader_ReadsTheTextBytesAndDecimalFormsAndAnUnreadableValueDeadLetters(t *testing.T) {
    headers := amqp091.Table{
        "text":            "7",
        "padded-text":     " 7 ",
        "bytes":           []byte("7"),
        "decimal":         amqp091.Decimal{Scale: 0, Value: 7},
        "scaled-decimal":  amqp091.Decimal{Scale: 1, Value: 75},
        "unreadable-text": "x",
        "unreadable-type": true,
        "void":            nil,
    }

    for _, key := range []string{"text", "padded-text", "bytes", "decimal", "scaled-decimal"} {
        if count := intFromHeader(headers, key); 7 != count {
            t.Fatalf("expected %q read as 7, got %d", key, count)
        }
    }

    for _, key := range []string{"unreadable-text", "unreadable-type"} {
        if count := intFromHeader(headers, key); math.MaxInt != count {
            t.Fatalf("expected %q read as math.MaxInt so the message dead-letters, got %d", key, count)
        }
    }

    if count := intFromHeader(headers, "void"); 0 != count {
        t.Fatalf("expected a void header read as absence, got %d", count)
    }
}

func TestUnackedPublishOutcome_AChannelThatClosedBeforeTheConfirmationIsNotReportedAsANack(t *testing.T) {
    closed := unackedPublishOutcome(true, false, "orders")
    if true == closed.disposition.channelFaulted || false == closed.disposition.furtherAttemptMayRecover || false == strings.Contains(closed.err.Error(), "closed before the confirmation") {
        t.Fatalf("expected a closed channel reported as an unknown fate a further attempt may recover, got %+v %v", closed.disposition, closed.err)
    }

}

func TestUnackedPublishOutcome_ANackIsAnOutageAFurtherAttemptMayRecover(t *testing.T) {
    nacked := unackedPublishOutcome(false, true, "orders")

    if true == nacked.disposition.channelFaulted {
        t.Fatalf("expected a nack to fault no channel, got %+v", nacked.disposition)
    }

    if false == nacked.disposition.furtherAttemptMayRecover {
        t.Fatalf("expected a nack to be worth a further attempt, got %+v", nacked.disposition)
    }

    if false == strings.Contains(nacked.err.Error(), "nacked by the broker") {
        t.Fatalf("expected the nack named, got %v", nacked.err)
    }

    if false == exception.ChainIs(nacked.err, errBrokerNack) {
        t.Fatalf("expected the nack sentinel in the chain, got %v", nacked.err)
    }

    if true == exception.ChainIs(nacked.err, errBrokerVerdict) {
        t.Fatalf("expected a nack to carry no broker verdict, got %v", nacked.err)
    }
}

func TestTransport_CloseWithContextReturnsWithinTheDeadlineWhenAnEarlierCutHasNotFreedTheWrite(t *testing.T) {
    wedge := wedgeAPublishOnAFakeBroker(t)
    wedge.beginUnfreedCut(t, 4*time.Second)

    transport := newTestTransport("melody.amqp.v4.test.fake.broker", NewMessageRegistry(), FromDialer(func(dialContext context.Context) (*Connection, error) {
        return nil, errors.New("the fake broker is dialed once, by the test")
    }), TransportConfig{
        CallTimeout: bound.Of(200 * time.Millisecond),
    })

    transport.mutex.Lock()
    transport.connection = wedge.connection
    transport.ownsConnection = true
    transport.publishChannel = wedge.channel
    transport.mutex.Unlock()

    holdPublishMutex(t, &transport.publishMutex)
    transport.writesInFlight.Add(1)
    defer transport.writesInFlight.Add(-1)

    bound := 500 * time.Millisecond
    closeContext, cancel := context.WithTimeout(context.Background(), bound)
    defer cancel()

    closeOutcome := make(chan error, 1)
    started := time.Now()
    go func() { closeOutcome <- transport.CloseWithContext(closeContext) }()

    select {
    case closeErr := <-closeOutcome:
        t.Logf("close returned after %s under a deadline of %s: %v", time.Since(started), bound, closeErr)
    case <-time.After(bound + time.Second):
        t.Fatalf("the close did not return within the deadline %s plus one second; the channel close is parked on the mutex the unfreed write holds", bound)
    }
}

func TestConnect_ADialThatLandsAfterCloseBeganIsClosedOffTheMutexUnderCloseTimeout(t *testing.T) {
    fake := dialFakeBroker(t)

    var transport *Transport
    transport = &Transport{
        queue:       "orders",
        callTimeout: time.Hour,
        publishHalf: publishHalf{joinBound: time.Second},
        closeSignal: make(chan struct{}),
        dialer: func(dialContext context.Context) (*Connection, error) {
            transport.mutex.Lock()
            transport.closing = true
            transport.mutex.Unlock()

            fake.gated.Wedge()

            return ownerOf(fake.connection), nil
        },
    }

    connectOutcome := make(chan error, 1)
    go func() {
        _, connectErr := transport.connect(context.Background())
        connectOutcome <- connectErr
    }()

    select {
    case connectErr := <-connectOutcome:
        if nil == connectErr {
            t.Fatal("expected connect to refuse a dial that landed after Close began")
        }
    case <-time.After(300 * time.Millisecond):
        t.Fatal("connect did not return before the late connection's close budget ran out; the close is held on the wedged socket")
    }

    if false == transport.mutex.TryLock() {
        t.Fatal("instance.mutex is still held after connect returned")
    }
    transport.mutex.Unlock()

    select {
    case <-fake.gated.closed:
    case <-time.After(3 * time.Second):
        t.Fatal("the late connection's socket was never closed; the dial that landed after Close began is leaked")
    }
}

func TestTransport_AnAbandonedDialIsDrainedUnderCloseTimeout(t *testing.T) {
    fake := dialFakeBroker(t)

    release := make(chan struct{})
    transport := &Transport{
        queue:       "orders",
        callTimeout: time.Hour,
        publishHalf: publishHalf{joinBound: 200 * time.Millisecond},
        closeSignal: make(chan struct{}),
        dialer: func(dialContext context.Context) (*Connection, error) {
            <-release

            fake.gated.Wedge()

            return ownerOf(fake.connection), nil
        },
    }

    dialOutcome := make(chan error, 1)
    go func() {
        _, dialErr := transport.dialInterruptibly(context.Background())
        dialOutcome <- dialErr
    }()

    close(transport.closeSignal)

    select {
    case dialErr := <-dialOutcome:
        if nil == dialErr {
            t.Fatal("expected the interrupted dial to report the closing transport")
        }
    case <-time.After(time.Second):
        t.Fatal("the close signal did not interrupt the dial")
    }

    close(release)

    select {
    case <-fake.gated.closed:
    case <-time.After(2 * time.Second):
        t.Fatal("the late connection's socket was never closed; its close is parked behind a write the broker never reads")
    }
}

func TestTransport_ASendWhoseContextEndsWhileTheDialHangsIsAnsweredAtOnceAndTheDialLandsForTheNextSend(t *testing.T) {
    fake := dialFakeBroker(t)

    release := make(chan struct{})
    dialSawCancellation := make(chan struct{}, 1)
    transport := &Transport{
        queue:       "orders",
        callTimeout: time.Hour,
        dialTimeout: time.Hour,
        publishHalf: publishHalf{joinBound: 200 * time.Millisecond},
        closeSignal: make(chan struct{}),
        dialer: func(dialContext context.Context) (*Connection, error) {
            <-release

            if nil != dialContext.Err() {
                dialSawCancellation <- struct{}{}
            }

            return ownerOf(fake.connection), nil
        },
    }

    callerContext, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
    defer cancel()

    started := time.Now()
    publishErr := transport.publish(callerContext, "", "orders", amqp091.Publishing{Body: []byte("x")})
    if elapsed := time.Since(started); time.Second < elapsed {
        t.Fatalf("expected the send answered at its own deadline, it waited %s", elapsed)
    }

    if false == errors.Is(publishErr, context.DeadlineExceeded) {
        t.Fatalf("expected the caller's deadline in the chain, got %v", publishErr)
    }

    if true == exception.IsInfrastructureFailure(publishErr) {
        t.Fatalf("expected a send its own context ended left unmarked, got %v", publishErr)
    }

    close(release)

    deadline := time.Now().Add(2 * time.Second)
    for {
        transport.mutex.Lock()
        installed := transport.connection
        reconnecting := transport.reconnecting
        transport.mutex.Unlock()

        if nil != installed && false == reconnecting {
            if fake.connection != installed {
                t.Fatalf("expected the dial's connection installed for the next send")
            }

            break
        }

        if true == time.Now().After(deadline) {
            t.Fatal("expected the dial the short caller started to land and install its connection for the next send")
        }

        time.Sleep(5 * time.Millisecond)
    }

    select {
    case <-dialSawCancellation:
        t.Fatal("expected the dial to outlive the caller's context")
    default:
    }
}

func TestConnect_TheFirstDialIsNotAReconnect(t *testing.T) {
    instance := &Transport{
        queue: "orders",
        dialer: func(dialContext context.Context) (*Connection, error) {
            return nil, exception.NewError("dial refused", nil, nil)
        },
    }

    _, connectErr := instance.connect(context.Background())
    firstRefusal, isFirstRefusal := connectErr.(*exception.Error)
    if false == isFirstRefusal || "amqp first dial failed" != firstRefusal.Message() || "first" != firstRefusal.Context()["attempt"] {
        t.Fatalf("expected the first dial named, got %v", connectErr)
    }

    instance.connectedOnce = true

    _, reconnectErr := instance.connect(context.Background())
    reconnectRefusal, isReconnectRefusal := reconnectErr.(*exception.Error)
    if false == isReconnectRefusal || "amqp reconnect dial failed" != reconnectRefusal.Message() || "reconnect" != reconnectRefusal.Context()["attempt"] {
        t.Fatalf("expected the reconnect named after a connection was held, got %v", reconnectErr)
    }
}

func TestConnect_APanickingDialerIsAnsweredAsADialFailure(t *testing.T) {
    instance := &Transport{
        queue: "orders",
        dialer: func(dialContext context.Context) (*Connection, error) {
            panic("the application's dialer exploded")
        },
    }

    _, connectErr := instance.connect(context.Background())
    refusal, isRefusal := connectErr.(*exception.Error)
    if false == isRefusal || "amqp first dial failed" != refusal.Message() {
        t.Fatalf("expected the dial failure, got %v", connectErr)
    }

    cause, isCause := errors.Unwrap(connectErr).(*exception.Error)
    if false == isCause || "amqp dialer panicked" != cause.Message() {
        t.Fatalf("expected the dialer's panic as the cause, got %v", errors.Unwrap(connectErr))
    }
}

type brokenTransportLogger struct{ loggingcontract.Logger }

func (instance brokenTransportLogger) Error(string, loggingcontract.Context) { panic("logger broke") }

func (instance brokenTransportLogger) Warning(string, loggingcontract.Context) {
    panic("logger broke")
}

func TestTransport_ALoggerThatPanicsOnADeliveryDoesNotEndTheConsumer(t *testing.T) {
    serviceContainer := container.NewContainer(container.ContainerConfig{})
    container.MustRegister[loggingcontract.Logger](
        serviceContainer,
        logging.ServiceLogger,
        func(resolver containercontract.Resolver) (loggingcontract.Logger, error) {
            return brokenTransportLogger{logging.NewNopLogger()}, nil
        },
        container.RegisterOptions{},
    )
    runtimeInstance := runtime.NewRun(context.Background(), serviceContainer.NewScope())

    registry := NewMessageRegistry()
    RegisterMessage[reconnectMessage](registry, "amqp.test.logger")
    instance := &Transport{queue: "orders", registry: registry, serializer: melodyserializer.NewJsonSerializer(), closeSignal: make(chan struct{})}

    instance.logError(runtimeInstance, "amqp message decode failed, dead-lettering", errors.New("unknown type"))

    deliveries := make(chan amqp091.Delivery, 1)
    deliveries <- amqp091.Delivery{Headers: amqp091.Table{HeaderMessageType: "amqp.test.logger", ApplicationHeaderPrefix + "count": int64(1)}, Body: []byte("{}")}
    close(deliveries)

    out := make(chan messagebuscontract.Envelope, 1)
    if reason := instance.forwardDeliveries(runtimeInstance, nil, 1, deliveries, out); forwardChannelLost != reason || 1 != len(out) {
        t.Fatalf("expected the delivery forwarded past the panic of the logger, got %v and %d envelopes", reason, len(out))
    }
}

type panickingDecodeSerializer struct{}

func (instance panickingDecodeSerializer) Serialize(value any) ([]byte, error) {
    return nil, nil
}

func (instance panickingDecodeSerializer) Deserialize(payload []byte, target any) error {
    panic("the application's serializer exploded")
}

func (instance panickingDecodeSerializer) ContentType() string {
    return "application/json"
}

func TestDecode_APanickingSerializerIsAnsweredAsADecodeError(t *testing.T) {
    registry := NewMessageRegistry()
    RegisterMessage[reconnectMessage](registry, "amqp.test.panic")

    instance := &Transport{queue: "orders", registry: registry, serializer: panickingDecodeSerializer{}}

    _, decodeErr := instance.decode(amqp091.Delivery{Headers: amqp091.Table{HeaderMessageType: "amqp.test.panic"}, Body: []byte("{}")}, 1)
    refusal, isRefusal := decodeErr.(*exception.Error)
    if false == isRefusal || "amqp message decode panicked" != refusal.Message() || "amqp.test.panic" != refusal.Context()["messageType"] {
        t.Fatalf("expected the serializer's panic answered as a decode error, got %v", decodeErr)
    }
}

func TestConnect_TheAttemptWordIsReadUnderTheMutex(t *testing.T) {
    dsn := os.Getenv("AMQP_DSN")
    if "" == dsn {
        t.Skip("AMQP_DSN not set; skipping amqp integration test")
    }

    liveDialer := NewProvider("melody", ProviderConfig{}).Dialer(dsn)

    for round := 0; round < 10; round++ {
        release := make(chan struct{})
        instance := &Transport{
            queue: "melody.amqp.v4.attempt",
            dialer: func(dialContext context.Context) (*Connection, error) {
                <-release

                return liveDialer(dialContext)
            },
            dialTimeout: transportDialTimeoutRule.Default,
            publishHalf: publishHalf{joinBound: closeJoinTimeout},
        }

        firstDone := make(chan error, 1)
        go func() {
            _, firstErr := instance.connect(context.Background())
            firstDone <- firstErr
        }()

        for {
            instance.mutex.Lock()
            parked := instance.reconnecting
            instance.mutex.Unlock()
            if true == parked {
                break
            }

            time.Sleep(time.Millisecond)
        }

        secondContext, cancelSecond := context.WithTimeout(context.Background(), 5*time.Millisecond)
        _, secondErr := instance.connect(secondContext)
        cancelSecond()
        if false == errors.Is(secondErr, errReconnectInProgress) {
            t.Fatalf("expected the second connect left in progress by its context, got %v", secondErr)
        }

        close(release)

        landed := false
        for false == landed {
            select {
            case firstErr := <-firstDone:
                if nil != firstErr {
                    t.Fatalf("expected the first dial to land on the broker, got %v", firstErr)
                }
                landed = true
            default:
                _, _ = instance.connect(context.Background())
            }
        }

        instance.mutex.Lock()
        connection := instance.connection
        instance.mutex.Unlock()
        if nil != connection {
            _ = connection.Close()
        }
    }
}

func TestTransport_SendReturnsOnACyclicChainFromTheDialer(t *testing.T) {
    registry := NewMessageRegistry()
    RegisterMessage[testMessage](registry, "test")

    transport := newTestTransport("q", registry, FromDialer(func(dialContext context.Context) (*Connection, error) {
        return nil, newCyclicChainError()
    }), TransportConfig{})

    assertReturnsOnACyclicChain(t, func() {
        if sendErr := transport.Send(newReconnectRuntime(context.Background()), melodymessagebus.NewEnvelope(testMessage{Id: 1}, nil)); nil == sendErr {
            t.Error("expected the dialer's refusal")
        }
    })
}

func TestIgnoringAlreadyClosed_ReturnsOnACyclicChain(t *testing.T) {
    assertReturnsOnACyclicChain(t, func() {
        chain := newCyclicChainError()

        if closeErr := ignoringAlreadyClosed(chain); chain != closeErr {
            t.Errorf("expected the failure kept, got: %v", closeErr)
        }

        if closeErr := ignoringAlreadyClosed(errors.Join(amqp091.ErrClosed, chain)); nil != closeErr {
            t.Errorf("expected the already closed connection ignored, got: %v", closeErr)
        }
    })
}

func TestTransport_MarksANackUnavailableAndKeepsTheReturnAVerdict(t *testing.T) {
    transport := &Transport{}
    transportFailure := exception.NewError("amqp channel open failed", nil, errors.New("connection refused"))
    verdict := exception.NewError("amqp publish was returned as unroutable", nil, errBrokerVerdict)
    nack := unackedPublishOutcome(false, true, "orders").err

    if false == exception.IsInfrastructureFailure(transport.markTransportUnavailable(context.Background(), nack)) {
        t.Fatal("expected a nack marked unavailable")
    }

    if nil != transport.markTransportUnavailable(context.Background(), nil) {
        t.Fatal("expected no error left as none")
    }

    if false == exception.IsInfrastructureFailure(transport.markTransportUnavailable(context.Background(), transportFailure)) {
        t.Fatal("expected a transport failure marked unavailable")
    }

    if true == exception.IsInfrastructureFailure(transport.markTransportUnavailable(context.Background(), verdict)) {
        t.Fatal("expected the broker's verdict left unmarked")
    }

    canceledContext, cancel := context.WithCancel(context.Background())
    cancel()
    if true == exception.IsInfrastructureFailure(transport.markTransportUnavailable(canceledContext, transportFailure)) {
        t.Fatal("expected a failure the caller's own context explains left unmarked")
    }

    transport.closing = true
    if true == exception.IsInfrastructureFailure(transport.markTransportUnavailable(context.Background(), transportFailure)) {
        t.Fatal("expected a failure of a closing transport left unmarked")
    }
}

func TestUnackedPublishOutcome_AChannelTheBrokerClosedOverALiveConnectionCarriesTheVerdict(t *testing.T) {
    closedOverLiveConnection := unackedPublishOutcome(true, true, "orders").err
    if false == exception.ChainIs(closedOverLiveConnection, errBrokerVerdict) || true == exception.ChainIs(closedOverLiveConnection, errBrokerNack) {
        t.Fatalf("expected a channel the broker closed over a live connection to carry the verdict alone, got %v", closedOverLiveConnection)
    }

    diedWithItsConnection := unackedPublishOutcome(true, false, "orders").err
    if true == exception.ChainIs(diedWithItsConnection, errBrokerVerdict) || true == exception.ChainIs(diedWithItsConnection, errBrokerNack) {
        t.Fatalf("expected a channel that died with its connection to carry neither sentinel, got %v", diedWithItsConnection)
    }
}

func TestTransport_ARequeueRepublishKeepsTryingThroughANack(t *testing.T) {
    dsn := amqpDsnOrSkip(t)
    connection, _ := dialGated(t, dsn)
    transport, runtimeInstance := newWedgeTestTransport(t, connection, nil)
    transport.callTimeout = 5 * time.Second

    fullQueue := "melody.amqp.v4.test.reject-publish"
    declareChannel, channelErr := connection.Channel()
    if nil != channelErr {
        t.Fatalf("channel: %v", channelErr)
    }
    defer declareChannel.Close()

    _, _ = declareChannel.QueueDelete(fullQueue, false, false, false)
    if _, declareErr := declareChannel.QueueDeclare(fullQueue, true, false, false, false, amqp091.Table{"x-queue-type": "classic", "x-max-length": int32(1), "x-overflow": "reject-publish"}); nil != declareErr {
        t.Fatalf("declare the full queue: %v", declareErr)
    }
    defer func() { _, _ = declareChannel.QueueDelete(fullQueue, false, false, false) }()

    publishing, buildErr := transport.buildPublishing(melodymessagebus.NewEnvelope(testMessage{Id: 5, Name: "overflow"}, nil), "", false)
    if nil != buildErr {
        t.Fatalf("buildPublishing: %v", buildErr)
    }

    if _, firstErr := transport.publishRecoverable(runtimeInstance.Context(), "", fullQueue, publishing); nil != firstErr {
        t.Fatalf("expected the first publish to fill the queue, got %v", firstErr)
    }

    transport.mutex.Lock()
    channelBefore := transport.publishChannel
    transport.mutex.Unlock()

    recoverable, nackErr := transport.publishRecoverable(runtimeInstance.Context(), "", fullQueue, publishing)
    if nil == nackErr || false == exception.ChainIs(nackErr, errBrokerNack) {
        t.Fatalf("expected the publish over a full reject-publish queue nacked, got %v", nackErr)
    }

    if false == recoverable {
        t.Fatal("expected a nack answered recoverable, which is what publishRequeue reads to keep trying")
    }

    transport.mutex.Lock()
    channelAfter := transport.publishChannel
    transport.mutex.Unlock()

    if channelBefore != channelAfter {
        t.Fatal("expected a nack to keep the healthy publish channel")
    }

    if false == exception.IsInfrastructureFailure(transport.markTransportUnavailable(runtimeInstance.Context(), nackErr)) {
        t.Fatal("expected a reject-publish overflow marked unavailable")
    }

    retryBackoff := 50 * time.Millisecond
    transport.reconnect = bound.ResolvedBackoff{Initial: retryBackoff, Max: retryBackoff, Factor: 1}
    loggerRuntime, logger := newRecordingLoggerRuntime(context.Background())

    startedAt := time.Now()
    requeueErr := transport.publishRequeue(loggerRuntime, "", fullQueue, publishing)
    elapsed := time.Since(startedAt)

    if nil == requeueErr || false == exception.ChainIs(requeueErr, errBrokerNack) {
        t.Fatalf("expected the requeue re-publish to end on the nack, got %v", requeueErr)
    }

    retryCount := 0
    for _, message := range logger.errorMessages() {
        if "amqp requeue re-publish failed, retrying with the advanced retry counters" == message {
            retryCount++
        }
    }

    if transportRepublishAttemptsRule.Default-1 != retryCount {
        t.Fatalf("expected %d publishes through the nack, %d of them retried, got %d retries", transportRepublishAttemptsRule.Default, transportRepublishAttemptsRule.Default-1, retryCount)
    }

    if time.Duration(transportRepublishAttemptsRule.Default-1)*retryBackoff > elapsed {
        t.Fatalf("expected a backoff between the attempts, the re-publish took %s", elapsed)
    }

    inspected, inspectErr := declareChannel.QueueDeclarePassive(fullQueue, false, true, false, false, amqp091.Table{"x-max-length": int32(1), "x-overflow": "reject-publish"})
    if nil != inspectErr {
        t.Fatalf("inspect the full queue: %v", inspectErr)
    }

    if 1 != inspected.Messages {
        t.Fatalf("expected the full queue to keep its one message, got %d", inspected.Messages)
    }
}

func TestTransport_SendOverAConnectionThatIsGoneIsMarkedUnavailable(t *testing.T) {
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

    registry := NewMessageRegistry()
    RegisterMessage[testMessage](registry, "amqp.unavailable.message")

    transport := newTestTransport("melody.amqp.v4.unavailable-mark", registry, borrowedSource(connection), TransportConfig{})
    defer transport.CloseWithContext(context.Background())

    connectionOwner.CloseWithContext(context.Background())

    serviceContainer := container.NewContainer(container.ContainerConfig{})
    runtimeInstance := runtime.NewRun(context.Background(), serviceContainer.NewScope())

    sendErr := transport.Send(runtimeInstance, melodymessagebus.NewEnvelope(testMessage{Id: 1, Name: "gone"}, nil))
    if nil == sendErr || false == exception.IsInfrastructureFailure(sendErr) {
        t.Fatalf("expected a send over a connection that is gone marked unavailable, got %v", sendErr)
    }
}

func TestSubscribeWithRetry_TheWaitGrowsByTheFactorOverConsecutiveFailures(t *testing.T) {
    ctx, cancel := context.WithCancel(context.Background())
    defer cancel()

    var mutex sync.Mutex
    dialedAt := make([]time.Time, 0, 4)
    instance := &Transport{
        queue:       "orders",
        closeSignal: make(chan struct{}),
        reconnect:   bound.ResolvedBackoff{Initial: 20 * time.Millisecond, Max: 10 * time.Second, Factor: 3},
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

    if _, _, _, _, subscribeErr := instance.subscribeWithRetry(newReconnectRuntime(ctx)); nil == subscribeErr {
        t.Fatal("expected an error after the context is cancelled")
    }

    mutex.Lock()
    defer mutex.Unlock()

    if 4 > len(dialedAt) {
        t.Fatalf("expected four dials, got %d", len(dialedAt))
    }

    if gap := dialedAt[3].Sub(dialedAt[2]); 180*time.Millisecond > gap {
        t.Fatalf("expected the third wait to have grown to 180ms, waited %s", gap)
    }
}

func TestConsumeLoop_TheReopenWaitGrowsFromTheWaitAfterTheLostChannel(t *testing.T) {
    ctx, cancel := context.WithCancel(context.Background())
    defer cancel()

    var mutex sync.Mutex
    dialedAt := make([]time.Time, 0, 3)
    instance := &Transport{
        queue:       "orders",
        closeSignal: make(chan struct{}),
        reconnect:   bound.ResolvedBackoff{Initial: 20 * time.Millisecond, Max: 10 * time.Second, Factor: 3},
        dialer: func(dialContext context.Context) (*Connection, error) {
            mutex.Lock()
            dialedAt = append(dialedAt, time.Now())
            if 3 <= len(dialedAt) {
                cancel()
            }
            mutex.Unlock()

            return nil, exception.NewError("dial refused", nil, nil)
        },
    }

    deliveries := make(chan amqp091.Delivery)
    close(deliveries)

    done := make(chan struct{})
    go func() {
        instance.consumeLoop(newReconnectRuntime(ctx), nil, 0, "", deliveries, &subscription{envelopes: make(chan messagebuscontract.Envelope)})
        close(done)
    }()

    select {
    case <-done:
    case <-time.After(5 * time.Second):
        cancel()
        t.Fatal("consumeLoop did not return after the third dial")
    }

    mutex.Lock()
    defer mutex.Unlock()

    if 3 > len(dialedAt) {
        t.Fatalf("expected three dials, got %d", len(dialedAt))
    }

    if gap := dialedAt[1].Sub(dialedAt[0]); 60*time.Millisecond > gap {
        t.Fatalf("expected the first reopen failure to wait the second attempt's 60ms, waited %s", gap)
    }

    if gap := dialedAt[2].Sub(dialedAt[1]); 180*time.Millisecond > gap {
        t.Fatalf("expected the second reopen failure to wait the third attempt's 180ms, waited %s", gap)
    }
}

func TestConsumeLoop_AChannelLostAfterLivingTheInitialBackoffReopensAtOnce(t *testing.T) {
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

    providerDialer := provider.Dialer(dsn)
    dialedAt := make(chan time.Time, 8)

    registry := NewMessageRegistry()
    RegisterMessage[testMessage](registry, "amqp.test.reconnect.reset")

    transport := newTestTransport("melody.amqp.v4.reconnect.reset", registry, connectionThenDialerSource(connection, func(dialContext context.Context) (*Connection, error) {
        dialedAt <- time.Now()

        return providerDialer(dialContext)
    }), TransportConfig{
        Prefetch:  bound.Of(1),
        Reconnect: ReconnectConfig{Backoff: bound.Backoff{Initial: bound.Of(1200 * time.Millisecond), Max: bound.Of(10 * time.Second)}},
    })
    defer transport.CloseWithContext(context.Background())

    ctx, cancel := context.WithCancel(context.Background())
    defer cancel()

    if _, receiveErr := transport.Receive(runtime.NewRun(ctx, container.NewContainer(container.ContainerConfig{}).NewScope())); nil != receiveErr {
        t.Fatalf("receive: %v", receiveErr)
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
            t.Fatalf("expected a channel that lived the initial backoff to reopen at once, waited %s", gap)
        }
    case <-time.After(10 * time.Second):
        t.Fatal("the consumer never redialed")
    }
}

func openTopologyFor(t *testing.T, connection *amqp091.Connection, queueName string, deadLetterDisabled bool) error {
    t.Helper()

    return openTopologyWith(t, connection, queueName, TransportConfig{DeadLetterDisabled: deadLetterDisabled})
}

func openTopologyWith(t *testing.T, connection *amqp091.Connection, queueName string, config TransportConfig) error {
    t.Helper()

    registry := NewMessageRegistry()
    RegisterMessage[testMessage](registry, "amqp.test.message")

    transport := newTestTransport(queueName, registry, borrowedSource(connection), config)
    defer transport.CloseWithContext(context.Background())

    serviceContainer := container.NewContainer(container.ContainerConfig{})

    return transport.Send(runtime.NewRun(context.Background(), serviceContainer.NewScope()), melodymessagebus.NewEnvelope(testMessage{Id: 1, Name: "topology"}, nil))
}

func deleteTopologyOf(connection *amqp091.Connection, queueName string) {
    channel, channelErr := connection.Channel()
    if nil != channelErr {
        return
    }
    defer channel.Close()

    for _, name := range []string{queueName, queueName + ".delay", queueName + ".dlq"} {
        _, _ = channel.QueueDelete(name, false, false, false)
    }
    _ = channel.ExchangeDelete(queueName+".dlx", false, false)
}

func queueExists(t *testing.T, connection *amqp091.Connection, queueName string) bool {
    t.Helper()

    channel, channelErr := connection.Channel()
    if nil != channelErr {
        t.Fatalf("channel: %v", channelErr)
    }
    defer channel.Close()

    _, inspectErr := channel.QueueDeclarePassive(queueName, true, false, false, false, nil)

    return nil == inspectErr
}

func TestTransport_ZeroConfigDeclaresTheDeadLetterTopology(t *testing.T) {
    dsn := amqpDsnOrSkip(t)

    provider := NewProvider("melody", ProviderConfig{})
    connectionOwner, openErr := provider.Open(newReconnectRuntime(t.Context()), dsn)
    if nil != openErr {
        t.Fatalf("open connection: %v", openErr)
    }
    connection := connectionOwner.Raw()
    defer connectionOwner.CloseWithContext(context.Background())

    queueName := "melody.amqp.v4.test.dead-letter-default." + strconv.FormatInt(time.Now().UnixNano(), 10)
    defer deleteTopologyOf(connection, queueName)

    if sendErr := openTopologyFor(t, connection, queueName, false); nil != sendErr {
        t.Fatalf("send: %v", sendErr)
    }

    if false == queueExists(t, connection, queueName+".dlq") {
        t.Fatal("expected the dead-letter queue declared with the field left out")
    }
}

func TestTransport_DeadLetterDisabledDeclaresNoDeadLetterTopology(t *testing.T) {
    dsn := amqpDsnOrSkip(t)

    provider := NewProvider("melody", ProviderConfig{})
    connectionOwner, openErr := provider.Open(newReconnectRuntime(t.Context()), dsn)
    if nil != openErr {
        t.Fatalf("open connection: %v", openErr)
    }
    connection := connectionOwner.Raw()
    defer connectionOwner.CloseWithContext(context.Background())

    queueName := "melody.amqp.v4.test.dead-letter-disabled." + strconv.FormatInt(time.Now().UnixNano(), 10)
    defer deleteTopologyOf(connection, queueName)

    if sendErr := openTopologyFor(t, connection, queueName, true); nil != sendErr {
        t.Fatalf("send: %v", sendErr)
    }

    if true == queueExists(t, connection, queueName+".dlq") {
        t.Fatal("expected no dead-letter queue behind the off door")
    }

}

func TestTransport_AQueueDeclaredWithoutTheDeadLetterArgumentNamesTheDoor(t *testing.T) {
    dsn := amqpDsnOrSkip(t)

    provider := NewProvider("melody", ProviderConfig{})
    connectionOwner, openErr := provider.Open(newReconnectRuntime(t.Context()), dsn)
    if nil != openErr {
        t.Fatalf("open connection: %v", openErr)
    }
    connection := connectionOwner.Raw()
    defer connectionOwner.CloseWithContext(context.Background())

    queueName := "melody.amqp.v4.test.dead-letter-upgrade." + strconv.FormatInt(time.Now().UnixNano(), 10)
    defer deleteTopologyOf(connection, queueName)

    if sendErr := openTopologyFor(t, connection, queueName, true); nil != sendErr {
        t.Fatalf("declare the queue without its dead-letter argument: %v", sendErr)
    }

    sendErr := openTopologyFor(t, connection, queueName, false)

    var refusal *exception.Error
    if false == errors.As(sendErr, &refusal) || "amqp queue declare failed" != refusal.Message() || "TransportConfig.DeadLetterDisabled" != refusal.Context()["door"] {
        t.Fatalf("expected the redeclare refused naming the door, got %v", sendErr)
    }

    otherQueueName := queueName + ".reverse"
    defer deleteTopologyOf(connection, otherQueueName)

    if declareErr := openTopologyFor(t, connection, otherQueueName, false); nil != declareErr {
        t.Fatalf("declare the queue with its dead-letter argument: %v", declareErr)
    }

    disabledErr := openTopologyFor(t, connection, otherQueueName, true)

    var disabledRefusal *exception.Error
    if false == errors.As(disabledErr, &disabledRefusal) || "amqp queue declare failed" != disabledRefusal.Message() || nil != disabledRefusal.Context()["door"] {
        t.Fatalf("expected the redeclare behind the thrown door refused naming no door, got %v", disabledErr)
    }
}

func redeclareQueue(t *testing.T, connection *amqp091.Connection, queueName string, arguments amqp091.Table) error {
    t.Helper()

    channel, channelErr := connection.Channel()
    if nil != channelErr {
        t.Fatalf("channel: %v", channelErr)
    }
    defer channel.Close()

    _, declareErr := channel.QueueDeclare(queueName, true, false, false, false, arguments)

    return declareErr
}

func TestTransport_TheDeadLetterCapsAreTheDeadLetterQueueArguments(t *testing.T) {
    dsn := amqpDsnOrSkip(t)

    provider := NewProvider("melody", ProviderConfig{})
    connectionOwner, openErr := provider.Open(newReconnectRuntime(t.Context()), dsn)
    if nil != openErr {
        t.Fatalf("open connection: %v", openErr)
    }
    connection := connectionOwner.Raw()
    defer connectionOwner.CloseWithContext(context.Background())

    suffix := strconv.FormatInt(time.Now().UnixNano(), 10)

    defaultQueue := "melody.amqp.v4.test.dead-letter-uncapped." + suffix
    defer deleteTopologyOf(connection, defaultQueue)

    if sendErr := openTopologyWith(t, connection, defaultQueue, TransportConfig{}); nil != sendErr {
        t.Fatalf("send: %v", sendErr)
    }

    if declareErr := redeclareQueue(t, connection, defaultQueue+".dlq", nil); nil != declareErr {
        t.Fatalf("expected the uncapped .dlq declared without arguments, got %v", declareErr)
    }

    cappedQueue := "melody.amqp.v4.test.dead-letter-capped." + suffix
    defer deleteTopologyOf(connection, cappedQueue)

    capped := TransportConfig{DeadLetterMaxLength: bound.Of(5), DeadLetterTtl: bound.Of(time.Minute)}
    if sendErr := openTopologyWith(t, connection, cappedQueue, capped); nil != sendErr {
        t.Fatalf("send: %v", sendErr)
    }

    if declareErr := redeclareQueue(t, connection, cappedQueue+".dlq", amqp091.Table{"x-max-length": int64(5), "x-message-ttl": int64(60000)}); nil != declareErr {
        t.Fatalf("expected the .dlq declared with the two caps, got %v", declareErr)
    }

    if declareErr := redeclareQueue(t, connection, cappedQueue+".dlq", nil); nil == declareErr {
        t.Fatal("expected the capped .dlq to refuse a declare without its arguments")
    }

    if declareErr := redeclareQueue(t, connection, cappedQueue, amqp091.Table{"x-dead-letter-exchange": cappedQueue + ".dlx"}); nil != declareErr {
        t.Fatalf("expected the main queue declared without the caps, got %v", declareErr)
    }

    changedErr := openTopologyWith(t, connection, cappedQueue, TransportConfig{DeadLetterMaxLength: bound.Of(6), DeadLetterTtl: bound.Of(time.Minute)})

    var refusal *exception.Error
    if false == errors.As(changedErr, &refusal) || "amqp dead-letter queue declare failed" != refusal.Message() || "[TransportConfig.DeadLetterMaxLength TransportConfig.DeadLetterTtl]" != fmt.Sprint(refusal.Context()["fields"]) {
        t.Fatalf("expected a changed cap refused naming the two fields, got %v", changedErr)
    }
}

func TestResolveDeadLetterQueueArguments_DeclaresOnlyTheCapsSetAndRefusesNamingTheField(t *testing.T) {
    if arguments, resolveErr := resolveDeadLetterQueueArguments(TransportConfig{}); nil != resolveErr || nil != arguments {
        t.Fatalf("expected no arguments with both caps left out, got %v, %v", arguments, resolveErr)
    }

    if arguments, resolveErr := resolveDeadLetterQueueArguments(TransportConfig{DeadLetterMaxLength: bound.Of(1)}); nil != resolveErr || "map[x-max-length:1]" != fmt.Sprint(arguments) {
        t.Fatalf("expected x-max-length alone, got %v, %v", arguments, resolveErr)
    }

    if arguments, resolveErr := resolveDeadLetterQueueArguments(TransportConfig{DeadLetterTtl: bound.Of(time.Millisecond), DeadLetterMaxLength: bound.UnlimitedCount()}); nil != resolveErr || "map[x-message-ttl:1]" != fmt.Sprint(arguments) {
        t.Fatalf("expected x-message-ttl alone, got %v, %v", arguments, resolveErr)
    }

    for field, config := range map[string]TransportConfig{
        "TransportConfig.DeadLetterMaxLength":  {DeadLetterMaxLength: bound.Of(0)},
        "TransportConfig.DeadLetterTtl":        {DeadLetterTtl: bound.Of(time.Millisecond + time.Microsecond)},
        "TransportConfig.DeadLetterTtl ":       {DeadLetterTtl: bound.Of(time.Duration(maxDelayExpirationMilliseconds+1) * time.Millisecond)},
        "TransportConfig.DeadLetterTtl  ":      {DeadLetterTtl: bound.Of(time.Microsecond)},
        "TransportConfig.DeadLetterMaxLength ": {DeadLetterMaxLength: bound.Of(5), DeadLetterDisabled: true},
        "TransportConfig.DeadLetterTtl   ":     {DeadLetterTtl: bound.Of(time.Second), DeadLetterDisabled: true},
    } {
        _, resolveErr := resolveDeadLetterQueueArguments(config)

        var refusal *exception.Error
        if false == errors.As(resolveErr, &refusal) || strings.TrimSpace(field) != refusal.Context()["field"] {
            t.Fatalf("%q: expected the refusal naming the field, got %v", field, resolveErr)
        }
    }

    expectPanicNamingField(t, "TransportConfig.DeadLetterMaxLength", func() {
        newTestTransport("orders", NewMessageRegistry(), FromDialer(func(dialContext context.Context) (*Connection, error) { return nil, nil }), TransportConfig{DeadLetterMaxLength: bound.Of(0)})
    })
}

func TestNewTransport_DeadLetterIsOnUnlessItsDoorIsSet(t *testing.T) {
    registry := NewMessageRegistry()

    if false == newTestTransport("orders", registry, FromDialer(func(dialContext context.Context) (*Connection, error) { return nil, nil }), TransportConfig{}).deadLetter {
        t.Fatal("expected the dead-letter topology on with the field left out")
    }

    disabled := newTestTransport("orders", registry, FromDialer(func(dialContext context.Context) (*Connection, error) { return nil, nil }), TransportConfig{DeadLetterDisabled: true})
    if true == disabled.deadLetter || false == requeueOnRejectedRepublish(disabled.deadLetter, false) {
        t.Fatal("expected the off door to drop the topology and requeue a rejected republish")
    }
}

func TestTransport_AClosedTransportCancelsADialInFlight(t *testing.T) {
    started := make(chan struct{}, 1)
    observed := make(chan error, 1)

    registry := NewMessageRegistry()
    RegisterMessage[testMessage](registry, "amqp.test.cancel.message")

    transport := newTestTransport("melody.amqp.v4.test.cancel", registry, FromDialer(cancellableDialer(started, observed)), TransportConfig{})

    sent := make(chan error, 1)
    go func() {
        sent <- transport.Send(newReconnectRuntime(t.Context()), melodymessagebus.NewEnvelope(testMessage{Id: 1, Name: "cancel"}, nil))
    }()

    select {
    case <-started:
    case <-time.After(5 * time.Second):
        t.Fatal("the send never dialed")
    }

    closeStarted := time.Now()
    if closeErr := transport.CloseWithContext(context.Background()); nil != closeErr {
        t.Fatalf("close: %v", closeErr)
    }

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

    if sendErr := awaitOutcome(t, "send", sent, 5*time.Second); nil == sendErr {
        t.Fatal("expected the send refused by the close")
    }
}

func TestTransport_ADialerAnsweringNoConnectionAndNoErrorIsRefused(t *testing.T) {
    transport := newTestTransport("melody.amqp.v4.test.nil-dial", NewMessageRegistry(), FromDialer(func(dialContext context.Context) (*Connection, error) { return nil, nil }), TransportConfig{})
    defer transport.CloseWithContext(context.Background())

    _, connectErr := transport.connect(context.Background())
    if nil == connectErr || false == errorChainContains(connectErr, "amqp dialer answered no connection and no error") {
        t.Fatalf("expected a dialer answering nothing refused, got %v", connectErr)
    }
}

func TestTransport_AStaticConnectionLostIsTerminal(t *testing.T) {
    fake := dialFakeBroker(t)

    transport := newTestTransport("melody.amqp.v4.test.static", NewMessageRegistry(), FromConnection(NewConnection(fake.connection, ConnectionConfig{})), TransportConfig{})

    if nil != transport.dialer || true == transport.ownsConnection || false == transport.connectedOnce {
        t.Fatalf("expected a borrowed connection and no dialer, got dialer %v, owns %v", nil != transport.dialer, transport.ownsConnection)
    }

    _ = fake.connection.CloseDeadline(time.Now())

    _, connectErr := transport.connect(context.Background())
    if nil == connectErr || false == errorChainContains(connectErr, "no dialer is configured") {
        t.Fatalf("expected a lost static connection to be terminal, got %v", connectErr)
    }
}

func TestTransport_ADialerRedials(t *testing.T) {
    var dials atomic.Int64

    transport := newTestTransport("melody.amqp.v4.test.redial", NewMessageRegistry(), FromDialer(func(dialContext context.Context) (*Connection, error) {
        dials.Add(1)

        return nil, errors.New("no broker in this test")
    }), TransportConfig{})
    defer transport.CloseWithContext(context.Background())

    if nil != transport.connection || true == transport.connectedOnce || 0 != dials.Load() {
        t.Fatalf("expected no connection and no dial before the first use, got %d dials", dials.Load())
    }

    _, _ = transport.connect(context.Background())
    _, _ = transport.connect(context.Background())

    if 2 != dials.Load() {
        t.Fatalf("expected a dial on each use after a failure, got %d", dials.Load())
    }
}

func TestTransport_AConnectionADialerAnsweredBesideItsErrorIsClosed(t *testing.T) {
    fake := dialFakeBroker(t)

    transport := newTestTransport("melody.amqp.v4.test.dial-error", NewMessageRegistry(), FromDialer(func(dialContext context.Context) (*Connection, error) {
        return ownerOf(fake.connection), errors.New("the dialer failed after it connected")
    }), TransportConfig{})
    defer transport.CloseWithContext(context.Background())

    if _, connectErr := transport.connect(context.Background()); nil == connectErr {
        t.Fatal("expected the dialer's error")
    }

    deadline := time.Now().Add(5 * time.Second)
    for false == fake.connection.IsClosed() {
        if time.Now().After(deadline) {
            t.Fatal("expected the connection answered beside the error closed")
        }

        time.Sleep(10 * time.Millisecond)
    }
}

func headersStampsOf(envelopeInstance messagebuscontract.Envelope) []melodymessagebus.HeadersStamp {
    stamps := make([]melodymessagebus.HeadersStamp, 0)
    for _, stamp := range envelopeInstance.Stamps() {
        if headersStamp, isHeaders := stamp.(melodymessagebus.HeadersStamp); true == isHeaders {
            stamps = append(stamps, headersStamp)
        }
    }

    return stamps
}

func expectTheTwoHeaders(t *testing.T, label string, envelopeInstance messagebuscontract.Envelope) {
    t.Helper()

    stamps := headersStampsOf(envelopeInstance)
    if 1 != len(stamps) {
        t.Fatalf("%s: expected one headers stamp, got %d", label, len(stamps))
    }

    if 2 != len(stamps[0].Headers) || "request-7" != stamps[0].Headers["request-id"] || "north" != stamps[0].Headers["tenant"] {
        t.Fatalf("%s: expected the two headers, got %v", label, stamps[0].Headers)
    }
}

func TestTransport_HeadersCrossTheBroker(t *testing.T) {
    connection := openHeadersTestConnection(t)

    registry := NewMessageRegistry()
    RegisterMessage[testMessage](registry, "amqp.test.headers.cross")

    deleteHeadersTestQueues(t, connection, "melody.amqp.v4.headers.cross")

    transport := newTestTransport("melody.amqp.v4.headers.cross", registry, borrowedSource(connection), TransportConfig{Prefetch: bound.Of(1)})
    defer transport.CloseWithContext(context.Background())

    runtimeInstance := newReconnectRuntime(t.Context())

    sent := melodymessagebus.NewEnvelope(
        testMessage{Id: 1, Name: "headers"},
        []messagebuscontract.Stamp{melodymessagebus.HeadersStamp{Headers: map[string]string{"request-id": "request-7", "tenant": "north"}}},
    )

    publishing, buildErr := transport.buildPublishing(sent, "", false)
    if nil != buildErr {
        t.Fatalf("build publishing: %v", buildErr)
    }

    if "request-7" != publishing.Headers["x-melody-header-request-id"] || "north" != publishing.Headers["x-melody-header-tenant"] {
        t.Fatalf("expected the amqp table to carry x-melody-header-<name>, got %v", publishing.Headers)
    }

    if sendErr := transport.Send(runtimeInstance, sent); nil != sendErr {
        t.Fatalf("send: %v", sendErr)
    }

    subscriptionInstance, receiveErr := transport.Receive(runtimeInstance)
    if nil != receiveErr {
        t.Fatalf("receive: %v", receiveErr)
    }

    received := receiveWithin(t, subscriptionInstance.Envelopes(), 10*time.Second)
    expectTheTwoHeaders(t, "received", received)

    if ackErr := transport.Ack(runtimeInstance, received); nil != ackErr {
        t.Fatalf("ack: %v", ackErr)
    }
}

func TestTransport_HeadersSurviveADelayARedeliveryAndADeadLetter(t *testing.T) {
    connection := openHeadersTestConnection(t)

    registry := NewMessageRegistry()
    RegisterMessage[testMessage](registry, "amqp.test.headers.survive")

    queueName := "melody.amqp.v4.headers.survive"
    deleteHeadersTestQueues(t, connection, queueName)
    transport := newTestTransport(queueName, registry, borrowedSource(connection), TransportConfig{Prefetch: bound.Of(1)})
    defer transport.CloseWithContext(context.Background())

    runtimeInstance := newReconnectRuntime(t.Context())

    sent := melodymessagebus.NewEnvelope(
        testMessage{Id: 1, Name: "survive"},
        []messagebuscontract.Stamp{melodymessagebus.HeadersStamp{Headers: map[string]string{"request-id": "request-7", "tenant": "north"}}},
    )
    if sendErr := transport.Send(runtimeInstance, sent); nil != sendErr {
        t.Fatalf("send: %v", sendErr)
    }

    subscriptionInstance, receiveErr := transport.Receive(runtimeInstance)
    if nil != receiveErr {
        t.Fatalf("receive: %v", receiveErr)
    }
    queue := subscriptionInstance.Envelopes()

    first := receiveWithin(t, queue, 10*time.Second)
    expectTheTwoHeaders(t, "first", first)

    redelivered := first.WithStamps([]messagebuscontract.Stamp{melodymessagebus.RedeliveryStamp{Count: 1}})
    if nackErr := transport.Nack(runtimeInstance, redelivered, messagebuscontract.NackOptions{Requeue: true}); nil != nackErr {
        t.Fatalf("nack requeue: %v", nackErr)
    }

    second := receiveWithin(t, queue, 10*time.Second)
    expectTheTwoHeaders(t, "redelivered", second)

    delayed := second.WithStamps([]messagebuscontract.Stamp{melodymessagebus.RedeliveryStamp{Count: 2}, melodymessagebus.DelayStamp{Delay: 300 * time.Millisecond}})
    if nackErr := transport.Nack(runtimeInstance, delayed, messagebuscontract.NackOptions{Requeue: true}); nil != nackErr {
        t.Fatalf("nack delay: %v", nackErr)
    }

    third := receiveWithin(t, queue, 10*time.Second)
    expectTheTwoHeaders(t, "delayed", third)

    if nackErr := transport.Nack(runtimeInstance, third, messagebuscontract.NackOptions{}); nil != nackErr {
        t.Fatalf("nack dead-letter: %v", nackErr)
    }

    channel, channelErr := connection.Channel()
    if nil != channelErr {
        t.Fatalf("open inspection channel: %v", channelErr)
    }
    defer channel.Close()

    deadline := time.Now().Add(5 * time.Second)
    for {
        message, found, getErr := channel.Get(queueName+".dlq", true)
        if nil != getErr {
            t.Fatalf("get from dead-letter queue: %v", getErr)
        }

        if true == found {
            if "request-7" != message.Headers["x-melody-header-request-id"] || "north" != message.Headers["x-melody-header-tenant"] {
                t.Fatalf("expected the dead letter to keep the headers, got %v", message.Headers)
            }

            return
        }

        if time.Now().After(deadline) {
            t.Fatalf("expected the message to land in the dead-letter queue")
        }

        time.Sleep(100 * time.Millisecond)
    }
}

func TestTransport_AHeaderRefusalIsNotAnOutage(t *testing.T) {
    registry := NewMessageRegistry()
    RegisterMessage[testMessage](registry, "amqp.test.headers.refused")

    dials := atomic.Int64{}
    dialer := func(dialContext context.Context) (*Connection, error) {
        dials.Add(1)

        return nil, errors.New("no broker")
    }

    transport := newTestTransport("melody.amqp.v4.headers.refused", registry, FromDialer(dialer), TransportConfig{Headers: melodymessagebus.HeaderLimitsConfig{MaxCount: bound.Of(1)}})
    defer transport.CloseWithContext(context.Background())

    refused := melodymessagebus.NewEnvelope(
        testMessage{Id: 1},
        []messagebuscontract.Stamp{melodymessagebus.HeadersStamp{Headers: map[string]string{"a": "1", "b": "2"}}},
    )

    sendErr := transport.Send(newReconnectRuntime(t.Context()), refused)
    if false == errors.Is(sendErr, melodymessagebus.ErrHeadersRefused) {
        t.Fatalf("expected the send refused by ErrHeadersRefused, got %v", sendErr)
    }

    if "TransportConfig.Headers.MaxCount" != exception.LogContext(sendErr, exception.LogContextOptions{})["field"] {
        t.Fatalf("expected the refusal to name TransportConfig.Headers.MaxCount, got %v", exception.LogContext(sendErr, exception.LogContextOptions{}))
    }

    if true == exception.IsInfrastructureFailure(sendErr) {
        t.Fatalf("expected a header refusal not marked as an outage")
    }

    if 0 != dials.Load() {
        t.Fatalf("expected no write and no dial for a refused message, got %d dials", dials.Load())
    }
}

func TestTransport_APrefixedHeaderOfAnotherTypeIsSkippedWithAWarning(t *testing.T) {
    registry := NewMessageRegistry()
    RegisterMessage[testMessage](registry, "amqp.test.headers.foreign")

    instance := &Transport{queue: "orders", registry: registry, serializer: melodyserializer.NewJsonSerializer(), closeSignal: make(chan struct{})}

    body, serializeErr := instance.serializer.Serialize(testMessage{Id: 1})
    if nil != serializeErr {
        t.Fatalf("serialize: %v", serializeErr)
    }

    secret := int64(424242)
    deliveries := make(chan amqp091.Delivery, 1)
    deliveries <- amqp091.Delivery{
        Headers: amqp091.Table{
            HeaderMessageType:            "amqp.test.headers.foreign",
            "x-melody-header-request-id": "request-7",
            "x-melody-header-count":      secret,
            "x-other":                    int64(1),
        },
        Body: body,
    }
    close(deliveries)

    runtimeInstance, logger := newRecordingLoggerRuntime(t.Context())
    out := make(chan messagebuscontract.Envelope, 1)
    instance.forwardDeliveries(runtimeInstance, nil, 1, deliveries, out)

    received := <-out
    headers := melodymessagebus.Headers(received)
    if 1 != len(headers) || "request-7" != headers["request-id"] {
        t.Fatalf("expected only the string header, got %v", headers)
    }

    logger.mutex.Lock()
    defer logger.mutex.Unlock()

    warnings := 0
    for _, record := range logger.records {
        if loggingcontract.LevelWarning != record.level {
            continue
        }

        warnings++
        if "x-melody-header-count" != record.context["header"] || "int64" != record.context["headerType"] {
            t.Fatalf("expected the warning to name the header and its go type, got %v", record.context)
        }

        if true == strings.Contains(fmt.Sprint(record.context), strconv.FormatInt(secret, 10)) {
            t.Fatalf("expected the warning to carry no value, got %v", record.context)
        }
    }

    if 1 != warnings {
        t.Fatalf("expected one warning, got %d", warnings)
    }
}

func TestTransport_AReceivedHeaderTheWriteRuleRefusesIsSkippedSoTheRequeueCounts(t *testing.T) {
    expectARawDeliveryRequeuesCounted(t, "melody.amqp.v4.headers.unwritable", amqp091.Table{
        "x-melody-header-bad name":   "spaced",
        "x-melody-header-":           "empty name",
        "x-melody-header-tabbed":     "a\tb",
        "x-melody-header-request-id": "request-7",
    }, map[string]string{"request-id": "request-7"}, nil)
}

func TestTransport_AReceivedEnvelopeOverTheHeaderLimitsRequeuesCounted(t *testing.T) {
    headers := amqp091.Table{}
    expected := map[string]string{}
    for index := 0; index <= melodymessagebus.DefaultHeaderMaxCount; index++ {
        name := "h" + strconv.Itoa(index)
        headers[ApplicationHeaderPrefix+name] = "value"
        expected[name] = "value"
    }

    expectARawDeliveryRequeuesCounted(t, "melody.amqp.v4.headers.overlimit", headers, expected, nil)
}

func TestTransport_AHeaderTheHandlerAddsThatFailsTheRuleIsDroppedSoTheRequeueCounts(t *testing.T) {
    logger := expectARawDeliveryRequeuesCounted(t, "melody.amqp.v4.headers.handleradded", amqp091.Table{
        "x-melody-header-request-id": "request-7",
    }, map[string]string{"request-id": "request-7"}, map[string]string{"bad name": "spaced", "tabbed": "a\tb"})

    logger.mutex.Lock()
    defer logger.mutex.Unlock()

    named := []string{}
    for _, record := range logger.records {
        if loggingcontract.LevelWarning == record.level && "amqp requeue header fails the header rule, dropped" == record.message {
            named = append(named, fmt.Sprint(record.context["header"]))
        }
    }

    if "x-melody-header-bad name,x-melody-header-tabbed" != strings.Join(named, ",") {
        t.Fatalf("expected the requeue to warn naming each dropped header, got %v", named)
    }
}

func TestTransport_ARequeueIsBoundedByTheLargerOfTheLimitsAndWhatItArrivedWith(t *testing.T) {
    registry := NewMessageRegistry()
    RegisterMessage[testMessage](registry, "amqp.test.headers.requeuebound")

    instance := &Transport{queue: "orders", registry: registry, serializer: melodyserializer.NewJsonSerializer()}

    body, serializeErr := instance.serializer.Serialize(testMessage{Id: 1})
    if nil != serializeErr {
        t.Fatalf("serialize: %v", serializeErr)
    }

    decodeWith := func(headerCount int, valueLength int) messagebuscontract.Envelope {
        headers := amqp091.Table{HeaderMessageType: "amqp.test.headers.requeuebound"}
        for index := 0; index < headerCount; index++ {
            headers[ApplicationHeaderPrefix+"h"+strconv.Itoa(index)] = strings.Repeat("v", valueLength)
        }

        decoded, decodeErr := instance.decode(amqp091.Delivery{Headers: headers, Body: body}, 1)
        if nil != decodeErr {
            t.Fatalf("decode: %v", decodeErr)
        }

        return decoded
    }

    addHeaders := func(envelopeInstance messagebuscontract.Envelope, count int, valueLength int) messagebuscontract.Envelope {
        added := map[string]string{}
        for index := 0; index < count; index++ {
            added["added"+strconv.Itoa(index)] = strings.Repeat("a", valueLength)
        }

        return envelopeInstance.WithStamps([]messagebuscontract.Stamp{melodymessagebus.HeadersStamp{Headers: added}})
    }

    overCount := melodymessagebus.DefaultHeaderMaxCount + 8
    overBytes := melodymessagebus.DefaultHeaderMaxBytes + 1024

    cases := []struct {
        name     string
        envelope messagebuscontract.Envelope
        refused  bool
    }{
        {name: "arrived over the count", envelope: decodeWith(overCount, 1), refused: false},
        {name: "grown past what it arrived with", envelope: addHeaders(decodeWith(overCount, 1), 1, 1), refused: true},
        {name: "grown up to the transport's count", envelope: addHeaders(decodeWith(2, 1), melodymessagebus.DefaultHeaderMaxCount-2, 1), refused: false},
        {name: "grown past the transport's count", envelope: addHeaders(decodeWith(2, 1), melodymessagebus.DefaultHeaderMaxCount-1, 1), refused: true},
        {name: "arrived over the bytes", envelope: decodeWith(1, overBytes), refused: false},
        {name: "grown past the bytes it arrived with", envelope: addHeaders(decodeWith(1, overBytes), 1, 16), refused: true},
        {name: "grown past the transport's bytes", envelope: addHeaders(decodeWith(1, 1), 1, melodymessagebus.DefaultHeaderMaxBytes), refused: true},
    }

    for _, testCase := range cases {
        _, buildErr := instance.buildPublishing(testCase.envelope, "", true)
        if true == testCase.refused && false == errors.Is(buildErr, melodymessagebus.ErrHeadersRefused) {
            t.Fatalf("%s: expected the requeue refused for its headers, got %v", testCase.name, buildErr)
        }

        if false == testCase.refused && nil != buildErr {
            t.Fatalf("%s: expected the requeue built, got %v", testCase.name, buildErr)
        }
    }
}

func TestTransport_ARequeueKeepsANameAsLongAsItArrivedWithAndDropsALongerOneTheHandlerAdds(t *testing.T) {
    registry := NewMessageRegistry()
    RegisterMessage[testMessage](registry, "amqp.test.headers.namelength")

    instance := &Transport{queue: "orders", registry: registry, serializer: melodyserializer.NewJsonSerializer()}

    body, serializeErr := instance.serializer.Serialize(testMessage{Id: 1})
    if nil != serializeErr {
        t.Fatalf("serialize: %v", serializeErr)
    }

    arrivedName := strings.Repeat("r", melodymessagebus.DefaultHeaderMaxNameLength+16)
    decoded, decodeErr := instance.decode(amqp091.Delivery{
        Headers: amqp091.Table{HeaderMessageType: "amqp.test.headers.namelength", ApplicationHeaderPrefix + arrivedName: "kept"},
        Body:    body,
    }, 1)
    if nil != decodeErr {
        t.Fatalf("decode: %v", decodeErr)
    }

    addedWithin := strings.Repeat("w", melodymessagebus.DefaultHeaderMaxNameLength+16)
    addedBeyond := strings.Repeat("b", melodymessagebus.DefaultHeaderMaxNameLength+17)
    retried := decoded.WithStamps([]messagebuscontract.Stamp{melodymessagebus.HeadersStamp{Headers: map[string]string{addedWithin: "within", addedBeyond: "beyond"}}})

    publishing, buildErr := instance.buildPublishing(retried, "", true)
    if nil != buildErr {
        t.Fatalf("expected the requeue built, got %v", buildErr)
    }

    if "kept" != publishing.Headers[ApplicationHeaderPrefix+arrivedName] || "within" != publishing.Headers[ApplicationHeaderPrefix+addedWithin] {
        t.Fatalf("expected the names up to the arrived length kept, got %v", publishing.Headers)
    }

    if _, present := publishing.Headers[ApplicationHeaderPrefix+addedBeyond]; true == present {
        t.Fatalf("expected the longer name the handler added dropped, got %v", publishing.Headers)
    }

    configured := &Transport{queue: "orders", registry: registry, serializer: melodyserializer.NewJsonSerializer(), headerMaxNameLength: 8}
    if _, dropped := writableHeaders(map[string]string{"eightchr": "a", "ninechars": "b"}, configured.requeueHeaderNameLength(melodymessagebus.NewEnvelope(testMessage{Id: 1}, nil))); 1 != len(dropped) || "ninechars" != dropped[0] {
        t.Fatalf("expected the transport's name length to bound a requeue, got dropped %v", dropped)
    }
}

func TestTransport_AHeaderTheHandlerAddsThatFailsTheRuleIsDroppedWithAWarningNamingIt(t *testing.T) {
    registry := NewMessageRegistry()
    RegisterMessage[testMessage](registry, "amqp.test.headers.handlerdropped")

    instance := &Transport{queue: "orders", registry: registry, serializer: melodyserializer.NewJsonSerializer()}

    body, serializeErr := instance.serializer.Serialize(testMessage{Id: 1})
    if nil != serializeErr {
        t.Fatalf("serialize: %v", serializeErr)
    }

    decoded, decodeErr := instance.decode(amqp091.Delivery{
        Headers: amqp091.Table{HeaderMessageType: "amqp.test.headers.handlerdropped", "x-melody-header-request-id": "request-7"},
        Body:    body,
    }, 1)
    if nil != decodeErr {
        t.Fatalf("decode: %v", decodeErr)
    }

    retried := decoded.WithStamps([]messagebuscontract.Stamp{melodymessagebus.HeadersStamp{Headers: map[string]string{"bad name": "secret"}}})

    publishing, buildErr := instance.buildPublishing(retried, "", true)
    if nil != buildErr {
        t.Fatalf("expected the requeue built without the refused header, got %v", buildErr)
    }

    if _, present := publishing.Headers["x-melody-header-bad name"]; true == present {
        t.Fatalf("expected the refused header dropped, got %v", publishing.Headers)
    }

    if "request-7" != publishing.Headers["x-melody-header-request-id"] {
        t.Fatalf("expected the received header kept, got %v", publishing.Headers)
    }

    runtimeInstance, logger := newRecordingLoggerRuntime(t.Context())
    instance.warnDroppedRequeueHeaders(runtimeInstance, retried)

    logger.mutex.Lock()
    defer logger.mutex.Unlock()

    if 1 != len(logger.records) || loggingcontract.LevelWarning != logger.records[0].level || "x-melody-header-bad name" != logger.records[0].context["header"] {
        t.Fatalf("expected one warning naming the dropped header, got %v", logger.records)
    }

    if true == strings.Contains(fmt.Sprint(logger.records[0].context), "secret") {
        t.Fatalf("expected the warning to carry no value, got %v", logger.records[0].context)
    }
}

func TestTransport_AHeaderFailingTheWriteRuleIsSkippedWithAWarningNamingIt(t *testing.T) {
    registry := NewMessageRegistry()
    RegisterMessage[testMessage](registry, "amqp.test.headers.unwritable")

    instance := &Transport{queue: "orders", registry: registry, serializer: melodyserializer.NewJsonSerializer(), closeSignal: make(chan struct{})}

    body, serializeErr := instance.serializer.Serialize(testMessage{Id: 1})
    if nil != serializeErr {
        t.Fatalf("serialize: %v", serializeErr)
    }

    deliveries := make(chan amqp091.Delivery, 1)
    deliveries <- amqp091.Delivery{
        Headers: amqp091.Table{
            HeaderMessageType:            "amqp.test.headers.unwritable",
            "x-melody-header-request-id": "request-7",
            "x-melody-header-tabbed":     "secret\tvalue",
        },
        Body: body,
    }
    close(deliveries)

    runtimeInstance, logger := newRecordingLoggerRuntime(t.Context())
    out := make(chan messagebuscontract.Envelope, 1)
    instance.forwardDeliveries(runtimeInstance, nil, 1, deliveries, out)

    received := <-out
    headers := melodymessagebus.Headers(received)
    if 1 != len(headers) || "request-7" != headers["request-id"] {
        t.Fatalf("expected only the writable header, got %v", headers)
    }

    logger.mutex.Lock()
    defer logger.mutex.Unlock()

    warnings := 0
    for _, record := range logger.records {
        if loggingcontract.LevelWarning != record.level {
            continue
        }

        warnings++
        if "x-melody-header-tabbed" != record.context["header"] {
            t.Fatalf("expected the warning to name the header, got %v", record.context)
        }

        if true == strings.Contains(fmt.Sprint(record.context), "secret") {
            t.Fatalf("expected the warning to carry no value, got %v", record.context)
        }
    }

    if 1 != warnings {
        t.Fatalf("expected one warning, got %d", warnings)
    }
}

func TestNewTransport_RefusesAHeaderNameLengthBeyondTheKeyBehindThePrefix(t *testing.T) {
    if 239 != HeaderNameMaximumLength {
        t.Fatalf("expected the ceiling 255 less the prefix, 239, got %d", HeaderNameMaximumLength)
    }

    expectPanicNamingField(t, "TransportConfig.Headers.MaxNameLength", func() {
        newTestTransport("melody.amqp.v4.headers.name-ceiling", NewMessageRegistry(), refusingSource(), TransportConfig{Headers: melodymessagebus.HeaderLimitsConfig{MaxNameLength: bound.Of(HeaderNameMaximumLength + 1)}})
    })

    transport := newTestTransport("melody.amqp.v4.headers.name-ceiling", NewMessageRegistry(), refusingSource(), TransportConfig{Headers: melodymessagebus.HeaderLimitsConfig{MaxNameLength: bound.Of(HeaderNameMaximumLength)}})
    if HeaderNameMaximumLength != transport.headerMaxNameLength {
        t.Fatalf("expected the ceiling admitted, got %d", transport.headerMaxNameLength)
    }
}

func TestNewTransport_RefusesUnlimitedHeaderLimitsNamingTheField(t *testing.T) {
    expectPanicNamingField(t, "TransportConfig.Headers.MaxBytes", func() {
        newTestTransport("melody.amqp.v4.headers.limits", NewMessageRegistry(), refusingSource(), TransportConfig{Headers: melodymessagebus.HeaderLimitsConfig{MaxBytes: bound.UnlimitedCount()}})
    })
}

func TestTransport_ReceiveEndedByItsContextHandsItsWithheldDeliveriesToTheNextReceive(t *testing.T) {
    dsn := amqpDsnOrSkip(t)

    provider := NewProvider("melody", ProviderConfig{})
    connectionOwner, openErr := provider.Open(newReconnectRuntime(t.Context()), dsn)
    if nil != openErr {
        t.Fatalf("open connection: %v", openErr)
    }
    connection := connectionOwner.Raw()
    defer connectionOwner.CloseWithContext(context.Background())

    queueName := "melody.amqp.v4.test.withheld." + strconv.FormatInt(time.Now().UnixNano(), 10)

    registry := NewMessageRegistry()
    RegisterMessage[testMessage](registry, "amqp.test.message")

    transport := newTestTransport(queueName, registry, borrowedSource(connection), TransportConfig{
        Prefetch: bound.Of(5),
    })
    defer transport.CloseWithContext(context.Background())
    defer func() {
        channel, channelErr := connection.Channel()
        if nil != channelErr {
            return
        }
        defer channel.Close()

        _, _ = channel.QueueDelete(queueName, false, false, false)
        _, _ = channel.QueueDelete(queueName+".delay", false, false, false)
        _, _ = channel.QueueDelete(queueName+".dlq", false, false, false)
        _ = channel.ExchangeDelete(queueName+".dlx", false, false)
    }()

    serviceContainer := container.NewContainer(container.ContainerConfig{})

    firstContext, cancelFirst := context.WithCancel(context.Background())
    defer cancelFirst()
    firstRuntime := runtime.NewRun(firstContext, serviceContainer.NewScope())

    for index := 1; index <= 5; index++ {
        if sendErr := transport.Send(firstRuntime, melodymessagebus.NewEnvelope(testMessage{Id: index, Name: "withheld"}, nil)); nil != sendErr {
            t.Fatalf("send: %v", sendErr)
        }
    }

    firstSubscription, firstErr := transport.Receive(firstRuntime)
    if nil != firstErr {
        t.Fatalf("first receive: %v", firstErr)
    }

    select {
    case envelopeInstance := <-firstSubscription.Envelopes():
        if ackErr := transport.Ack(firstRuntime, envelopeInstance); nil != ackErr {
            t.Fatalf("ack: %v", ackErr)
        }
    case <-time.After(10 * time.Second):
        t.Fatal("timed out waiting for the first delivery")
    }

    cancelFirst()

    drainRuntime := runtime.NewRun(context.Background(), serviceContainer.NewScope())
    for envelopeInstance := range firstSubscription.Envelopes() {
        if nackErr := transport.Nack(drainRuntime, envelopeInstance, messagebuscontract.NackOptions{Requeue: true}); nil != nackErr {
            t.Fatalf("nack: %v", nackErr)
        }
    }

    secondContext, cancelSecond := context.WithCancel(context.Background())
    defer cancelSecond()
    secondRuntime := runtime.NewRun(secondContext, serviceContainer.NewScope())

    secondSubscription, secondErr := transport.Receive(secondRuntime)
    if nil != secondErr {
        t.Fatalf("second receive: %v", secondErr)
    }

    received := 0
    timeout := time.After(5 * time.Second)
    for received < 4 {
        select {
        case envelopeInstance := <-secondSubscription.Envelopes():
            if ackErr := transport.Ack(secondRuntime, envelopeInstance); nil != ackErr {
                t.Fatalf("ack: %v", ackErr)
            }
            received++
        case <-timeout:
            t.Fatalf("expected the four deliveries the ended receive withheld to reach the next receive, got %d", received)
        }
    }
}

func TestTransport_DeclaresTheConfiguredExchangeKindAndQueueSuffixes(t *testing.T) {
    dsn := amqpDsnOrSkip(t)

    provider := NewProvider("melody", ProviderConfig{})
    connectionOwner, openErr := provider.Open(newReconnectRuntime(t.Context()), dsn)
    if nil != openErr {
        t.Fatalf("open connection: %v", openErr)
    }
    connection := connectionOwner.Raw()
    defer connectionOwner.CloseWithContext(context.Background())

    queueName := "melody.amqp.v4.test.suffixes." + strconv.FormatInt(time.Now().UnixNano(), 10)
    exchangeName := queueName + ".exchange"
    defer func() {
        channel, channelErr := connection.Channel()
        if nil != channelErr {
            return
        }
        defer channel.Close()

        for _, name := range []string{queueName, queueName + "-parked", queueName + "-dead"} {
            _, _ = channel.QueueDelete(name, false, false, false)
        }
        _ = channel.ExchangeDelete(queueName+"-dead-exchange", false, false)
        _ = channel.ExchangeDelete(exchangeName, false, false)
    }()

    sendErr := openTopologyWith(t, connection, queueName, TransportConfig{
        Exchange:     exchangeName,
        ExchangeKind: amqp091.ExchangeTopic,
        RoutingKey:   "orders.created",
        QueueSuffixes: QueueSuffixConfig{
            DeadLetterExchange: "-dead-exchange",
            DeadLetterQueue:    "-dead",
            Delay:              "-parked",
        },
    })
    if nil != sendErr {
        t.Fatalf("send: %v", sendErr)
    }

    for _, name := range []string{queueName + "-dead", queueName + "-parked"} {
        if false == queueExists(t, connection, name) {
            t.Fatalf("expected the queue %q declared under its configured suffix", name)
        }
    }

    if true == queueExists(t, connection, queueName+".dlq") {
        t.Fatal("expected no queue under the default dead-letter suffix")
    }

    channel, channelErr := connection.Channel()
    if nil != channelErr {
        t.Fatalf("channel: %v", channelErr)
    }
    defer channel.Close()

    if passiveErr := channel.ExchangeDeclarePassive(exchangeName, amqp091.ExchangeTopic, true, false, false, false, nil); nil != passiveErr {
        t.Fatalf("expected the exchange declared as a topic exchange: %v", passiveErr)
    }
}

func TestNewTransport_ResolvesTheTopologyDefaults(t *testing.T) {
    transport := newTestTransport("melody.amqp.v4.topology.defaults", NewMessageRegistry(), refusingSource(), TransportConfig{})

    if DefaultExchangeKind != transport.exchangeKind {
        t.Fatalf("expected the default exchange kind, got %q", transport.exchangeKind)
    }

    if (QueueSuffixConfig{DeadLetterExchange: ".dlx", DeadLetterQueue: ".dlq", Delay: ".delay"}) != transport.queueSuffixes {
        t.Fatalf("expected the default suffixes, got %+v", transport.queueSuffixes)
    }

    if 3 != transport.republishAttempts {
        t.Fatalf("expected 3 republish attempts, got %d", transport.republishAttempts)
    }
}

func TestNewTransport_RefusesATopologyConfigurationNamingTheField(t *testing.T) {
    expectPanicNamingField(t, "TransportConfig.ExchangeKind", func() {
        newTestTransport("melody.amqp.v4.topology.kind", NewMessageRegistry(), refusingSource(), TransportConfig{ExchangeKind: amqp091.ExchangeTopic})
    })

    expectPanicNamingField(t, "TransportConfig.ExchangeKind", func() {
        newTestTransport("melody.amqp.v4.topology.kind", NewMessageRegistry(), refusingSource(), TransportConfig{Exchange: "orders", ExchangeKind: "x-consistent-hash"})
    })

    expectPanicNamingField(t, "TransportConfig.QueueSuffixes.DeadLetterQueue", func() {
        newTestTransport("melody.amqp.v4.topology.suffix", NewMessageRegistry(), refusingSource(), TransportConfig{QueueSuffixes: QueueSuffixConfig{DeadLetterQueue: ".delay"}})
    })

    expectPanicNamingField(t, "TransportConfig.RepublishAttempts", func() {
        newTestTransport("melody.amqp.v4.topology.attempts", NewMessageRegistry(), refusingSource(), TransportConfig{RepublishAttempts: bound.Of(0)})
    })

    expectPanicNamingField(t, "TransportConfig.RepublishAttempts", func() {
        newTestTransport("melody.amqp.v4.topology.attempts", NewMessageRegistry(), refusingSource(), TransportConfig{RepublishAttempts: bound.UnlimitedCount()})
    })
}

func TestTransport_RefusesANilRuntimeAtEveryDoor(t *testing.T) {
    transport := newTestTransport("melody.amqp.v4.nil-runtime", NewMessageRegistry(), refusingSource(), TransportConfig{})
    envelopeInstance := melodymessagebus.NewEnvelope(testMessage{Id: 1}, nil)

    expectErrorNamingDoor := func(door string, refusal error) {
        t.Helper()

        if nil == refusal || door != exception.LogContext(refusal, exception.LogContextOptions{})["door"] {
            t.Fatalf("expected a nil-runtime refusal naming %s, got %v", door, refusal)
        }
    }

    expectErrorNamingDoor("amqp.Transport.Send", transport.Send(nil, envelopeInstance))

    _, receiveErr := transport.Receive(nil)
    expectErrorNamingDoor("amqp.Transport.Receive", receiveErr)

    expectErrorNamingDoor("amqp.Transport.Ack", transport.Ack(nil, envelopeInstance))
    expectErrorNamingDoor("amqp.Transport.Nack", transport.Nack(nil, envelopeInstance, messagebuscontract.NackOptions{}))
}

func TestTransport_AnAbsentConfirmationTimeoutIsTheCallTimeout(t *testing.T) {
    config := newTestTransportConfig()
    config.CallTimeout = bound.Of(3 * time.Second)

    if instance := newTestTransport("orders", NewMessageRegistry(), refusingSource(), config); 3*time.Second != instance.confirmationTimeout {
        t.Fatalf("expected the call timeout 3s, got %s", instance.confirmationTimeout)
    }

    if instance := newTestTransport("orders", NewMessageRegistry(), refusingSource(), newTestTransportConfig()); 30*time.Second != instance.confirmationTimeout {
        t.Fatalf("expected the default call timeout 30s, got %s", instance.confirmationTimeout)
    }

    config.ConfirmationTimeout = bound.Of(time.Second)
    if instance := newTestTransport("orders", NewMessageRegistry(), refusingSource(), config); time.Second != instance.confirmationTimeout || 3*time.Second != instance.callTimeout {
        t.Fatalf("expected the given 1s beside the call timeout 3s, got %s / %s", instance.confirmationTimeout, instance.callTimeout)
    }
}

func TestNewTransport_RefusesAConfirmationTimeoutBelowItsMinimumByName(t *testing.T) {
    for _, refused := range []bound.Duration{bound.Of(time.Duration(0)), bound.Of(time.Microsecond), bound.UnlimitedDuration()} {
        config := newTestTransportConfig()
        config.ConfirmationTimeout = refused

        expectPanicNamingField(t, "TransportConfig.ConfirmationTimeout", func() {
            newTestTransport("orders", NewMessageRegistry(), refusingSource(), config)
        })
    }
}

func TestNewTransport_RefusesAConfirmationTimeoutAboveTheCallTimeoutByName(t *testing.T) {
    config := newTestTransportConfig()
    config.CallTimeout = bound.Of(2 * time.Second)
    config.ConfirmationTimeout = bound.Of(2*time.Second + time.Millisecond)

    expectPanicNamingField(t, "TransportConfig.ConfirmationTimeout", func() {
        newTestTransport("orders", NewMessageRegistry(), refusingSource(), config)
    })

    config.ConfirmationTimeout = bound.Of(2 * time.Second)
    if instance := newTestTransport("orders", NewMessageRegistry(), refusingSource(), config); 2*time.Second != instance.confirmationTimeout {
        t.Fatalf("expected a confirmation timeout equal to the call timeout admitted, got %s", instance.confirmationTimeout)
    }
}

func TestTransport_AConfirmationSlowerThanItsOwnTimeoutFailsTheSendWhileTheCallTimeoutIsLonger(t *testing.T) {
    dsn := amqpDsnOrSkip(t)
    connection, gated := dialGated(t, dsn)
    transport, runtimeInstance := newWedgeTestTransport(t, connection, nil)
    defer gated.ReleaseReplies()

    transport.callTimeout = time.Hour
    transport.confirmationTimeout = wedgeCallTimeout

    gated.HoldReplies()

    outcome := make(chan error, 1)
    go func() {
        outcome <- transport.Send(runtimeInstance, melodymessagebus.NewEnvelope(testMessage{Id: 2, Name: "slow confirmation"}, nil))
    }()

    sendErr := awaitOutcome(t, "send whose confirmation outlives its own timeout", outcome, 3*time.Second)
    if nil == sendErr || false == strings.Contains(sendErr.Error(), "confirmation wait failed") {
        t.Fatalf("expected the confirmation wait refused within its own timeout, got: %v", sendErr)
    }

    if wedgeCallTimeout.String() != exception.LogContext(sendErr, exception.LogContextOptions{})["confirmationTimeout"] {
        t.Fatalf("expected the refusal to carry the confirmation timeout, got %v", exception.LogContext(sendErr, exception.LogContextOptions{}))
    }
}

func TestTransport_ATimedOutConfirmationIsMarkedAnInfrastructureFailure(t *testing.T) {
    dsn := amqpDsnOrSkip(t)
    connection, gated := dialGated(t, dsn)
    transport, runtimeInstance := newWedgeTestTransport(t, connection, nil)
    defer gated.ReleaseReplies()

    transport.callTimeout = time.Hour

    gated.HoldReplies()

    outcome := make(chan error, 1)
    go func() {
        outcome <- transport.Send(runtimeInstance, melodymessagebus.NewEnvelope(testMessage{Id: 2, Name: "unconfirmed"}, nil))
    }()

    sendErr := awaitOutcome(t, "send whose confirmation never arrives", outcome, 3*time.Second)
    if nil == sendErr || false == exception.IsInfrastructureFailure(sendErr) {
        t.Fatalf("expected a timed-out confirmation marked an infrastructure failure, got: %v", sendErr)
    }
}

func TestTransport_TheWriteIsStillBoundedByTheCallTimeoutWhenTheConfirmationTimeoutIsLonger(t *testing.T) {
    dsn := amqpDsnOrSkip(t)
    connection, gated := dialGated(t, dsn)
    transport, runtimeInstance := newWedgeTestTransport(t, connection, nil)

    transport.confirmationTimeout = time.Hour

    gated.Wedge()

    outcome := make(chan error, 1)
    go func() { outcome <- transport.Send(runtimeInstance, melodymessagebus.NewEnvelope(testMessage{Id: 2, Name: "wedged"}, nil)) }()

    sendErr := awaitOutcome(t, "send on a wedged write under a long confirmation timeout", outcome, 2*time.Second)
    if false == errors.Is(sendErr, errPublishTimedOut) {
        t.Fatalf("expected the write bounded by the call timeout, got: %v", sendErr)
    }
}

func TestTransport_ASendWhoseChannelOpenIsNotAnsweredEndsWithinTheCallTimeout(t *testing.T) {
    dsn := amqpDsnOrSkip(t)
    connection, gated := dialGated(t, dsn)

    registry := NewMessageRegistry()
    RegisterMessage[testMessage](registry, "amqp.test.channel-open.message")

    transport := newTestTransport("melody.amqp.v4.test.channel-open", registry, borrowedSource(connection), TransportConfig{CallTimeout: bound.Of(500 * time.Millisecond)})

    gated.HoldReplies()
    time.AfterFunc(5*time.Second, gated.ReleaseReplies)

    serviceContainer := container.NewContainer(container.ContainerConfig{})
    started := time.Now()
    sendErr := transport.Send(runtime.NewRun(context.Background(), serviceContainer.NewScope()), melodymessagebus.NewEnvelope(testMessage{Id: 1, Name: "held"}, nil))
    elapsed := time.Since(started)
    gated.ReleaseReplies()
    _ = transport.CloseWithContext(context.Background())

    if 2*time.Second < elapsed || false == exception.ChainIs(sendErr, errChannelOpenTimedOut) {
        t.Fatalf("expected the send ended by the call timeout at its channel open, got %v after %s", sendErr, elapsed)
    }
}

func TestTransport_AChannelOpenEndsWithTheCallersContext(t *testing.T) {
    dsn := amqpDsnOrSkip(t)
    connection, gated := dialGated(t, dsn)

    registry := NewMessageRegistry()
    RegisterMessage[testMessage](registry, "amqp.test.channel-open.message")

    transport := newTestTransport("melody.amqp.v4.test.channel-open", registry, borrowedSource(connection), TransportConfig{CallTimeout: bound.Of(time.Minute)})

    gated.HoldReplies()
    time.AfterFunc(5*time.Second, gated.ReleaseReplies)

    callerContext, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
    defer cancel()

    started := time.Now()
    _, _, channelErr := transport.ensureConsumeChannel(callerContext)
    elapsed := time.Since(started)
    gated.ReleaseReplies()
    _ = transport.CloseWithContext(context.Background())

    if 2*time.Second < elapsed || false == errors.Is(channelErr, context.DeadlineExceeded) {
        t.Fatalf("expected the channel open left with the caller's context, got %v after %s", channelErr, elapsed)
    }
}

func TestTransport_ASurplusChannelIsClosedWithinTheCallTimeoutOfABrokerThatStoppedAnswering(t *testing.T) {
    dsn := amqpDsnOrSkip(t)
    connection, gated := dialGated(t, dsn)
    defer gated.ReleaseReplies()

    transport := newTestTransport("amqp.test.surplus", NewMessageRegistry(), borrowedSource(connection), TransportConfig{CallTimeout: bound.Of(200 * time.Millisecond), DeadLetterDisabled: true})
    defer transport.CloseWithContext(context.Background())

    channel, channelErr := connection.Channel()
    if nil != channelErr {
        t.Fatalf("channel: %v", channelErr)
    }

    gated.HoldReplies()

    startedAt := time.Now()
    transport.closeSurplusChannel(channel)
    if elapsed := time.Since(startedAt); 2*time.Second < elapsed {
        t.Fatalf("the surplus close held its caller %s past a 200ms call timeout", elapsed)
    }
}

func TestTransport_OneChannelOpenIsLeftPendingPerConnectionAndTheNextSendsAreRefusedAtOnce(t *testing.T) {
    dsn := amqpDsnOrSkip(t)
    connection, gated := dialGated(t, dsn)
    defer gated.ReleaseReplies()

    const queue = "melody.amqp.v4.test.channel-open-pending"
    const sends = 8

    registry := NewMessageRegistry()
    RegisterMessage[testMessage](registry, "amqp.test.channel-open-pending.message")

    /* a refusal that waited out the call timeout takes 1s, so the 700ms budget tells it apart under load */
    transport := newTestTransport(queue, registry, borrowedSource(connection), TransportConfig{CallTimeout: bound.Of(time.Second), DeadLetterDisabled: true})
    defer transport.CloseWithContext(context.Background())

    serviceContainer := container.NewContainer(container.ContainerConfig{})
    send := func(id int) error {
        return transport.Send(runtime.NewRun(context.Background(), serviceContainer.NewScope()), melodymessagebus.NewEnvelope(testMessage{Id: id, Name: "pending"}, nil))
    }

    gated.HoldReplies()

    if sendErr := send(1); false == exception.ChainIs(sendErr, errChannelOpenTimedOut) {
        t.Fatalf("expected the first send ended by the call timeout at its channel open, got %v", sendErr)
    }

    refusals := make(chan error, sends-1)
    started := time.Now()
    var group sync.WaitGroup
    for index := 2; index <= sends; index++ {
        group.Add(1)
        go func(id int) {
            defer group.Done()
            refusals <- send(id)
        }(index)
    }
    group.Wait()
    elapsed := time.Since(started)
    close(refusals)

    for refusal := range refusals {
        if false == errors.Is(refusal, ErrChannelOpenPending) || false == exception.IsInfrastructureFailure(refusal) {
            t.Fatalf("expected every further send refused with ErrChannelOpenPending as an outage, got %v", refusal)
        }
    }

    if 700*time.Millisecond < elapsed {
        t.Fatalf("expected the further sends refused at once, took %s", elapsed)
    }

    if pending := transport.channelOpens.pendingOn(connection); 1 != pending {
        t.Fatalf("expected one channel open pending on the connection, got %d", pending)
    }

    exchange, routingKey := transport.mainTarget()
    if recoverable, publishErr := transport.publishRecoverable(context.Background(), exchange, routingKey, amqp091.Publishing{}); true == recoverable || false == errors.Is(publishErr, ErrChannelOpenPending) {
        t.Fatalf("expected a refused open not worth a requeue's further attempt, got %v %v", recoverable, publishErr)
    }

    gated.ReleaseReplies()

    deadline := time.Now().Add(5 * time.Second)
    for 0 != transport.channelOpens.pendingOn(connection) {
        if true == time.Now().After(deadline) {
            t.Fatal("expected the pending open settled once the broker answered")
        }

        time.Sleep(10 * time.Millisecond)
    }

    if sendErr := send(sends + 1); nil != sendErr {
        t.Fatalf("expected a send to work once the pending open settled, got %v", sendErr)
    }

    if cleanup, channelErr := connection.Channel(); nil == channelErr {
        _, _ = cleanup.QueueDelete(queue, false, false, false)
        _ = cleanup.Close()
    }
}

func TestTransport_APendingChannelOpenNoLongerRefusesOnceItsConnectionClosed(t *testing.T) {
    dsn := amqpDsnOrSkip(t)
    connection, gated := dialGated(t, dsn)
    defer gated.ReleaseReplies()

    transport := newTestTransport("melody.amqp.v4.test.channel-open-closed", NewMessageRegistry(), borrowedSource(connection), TransportConfig{CallTimeout: bound.Of(300 * time.Millisecond), DeadLetterDisabled: true})
    defer transport.CloseWithContext(context.Background())

    gated.HoldReplies()

    if _, _, channelErr := transport.ensureConsumeChannel(context.Background()); false == exception.ChainIs(channelErr, errChannelOpenTimedOut) {
        t.Fatalf("expected the open ended by the call timeout, got %v", channelErr)
    }

    _ = connection.CloseDeadline(time.Now())

    deadline := time.Now().Add(5 * time.Second)
    for false == connection.IsClosed() {
        if true == time.Now().After(deadline) {
            t.Fatal("expected the connection closed")
        }

        time.Sleep(10 * time.Millisecond)
    }

    if _, channelErr := transport.openChannelWithin(context.Background(), connection, func(*amqp091.Channel) error { return nil }); true == errors.Is(channelErr, ErrChannelOpenPending) {
        t.Fatalf("expected a closed connection's pending open no longer refusing, got %v", channelErr)
    }

    for 0 != transport.channelOpens.pendingOn(connection) {
        if true == time.Now().After(deadline) {
            t.Fatal("expected the pending open settled once its connection closed")
        }

        time.Sleep(10 * time.Millisecond)
    }
}

func TestTransport_AnUnansweredConsumeOrCancelEndsAtTheCallTimeoutAndResetsTheChannel(t *testing.T) {
    dsn := os.Getenv("AMQP_DSN")
    if "" == dsn {
        t.Skip("AMQP_DSN not set; skipping amqp integration test")
    }

    provider := NewProvider("melody", ProviderConfig{})
    connectionOwner, openErr := provider.Open(newReconnectRuntime(t.Context()), dsn)
    if nil != openErr {
        t.Fatalf("open connection: %v", openErr)
    }
    defer connectionOwner.CloseWithContext(context.Background())

    unanswered := make(chan struct{})
    defer close(unanswered)

    previousStart, previousCancel := startConsumer, cancelConsumer
    t.Cleanup(func() { startConsumer, cancelConsumer = previousStart, previousCancel })

    for _, call := range []string{"consume", "cancel"} {
        transport := newTestTransport("melody.amqp.v4.consumer-bound", NewMessageRegistry(), borrowedSource(connectionOwner.Raw()), TransportConfig{})

        startConsumer, cancelConsumer = previousStart, previousCancel
        if "consume" == call {
            startConsumer = func(*amqp091.Channel, string, string) (<-chan amqp091.Delivery, error) {
                <-unanswered

                return nil, nil
            }
        } else {
            cancelConsumer = func(*amqp091.Channel, string) error {
                <-unanswered

                return nil
            }
        }

        /* the calls the broker answers keep the default bound: a loaded broker misses a short one */
        if _, _, channelErr := transport.ensureConsumeChannel(context.Background()); nil != channelErr {
            t.Fatalf("open the consume channel: %v", channelErr)
        }

        if "consume" == call {
            transport.callTimeout = 100 * time.Millisecond
        }

        startedAt := time.Now()
        channel, _, consumerTag, deliveries, subscribeErr := transport.subscribe(context.Background())
        if "cancel" == call {
            if nil != subscribeErr {
                t.Fatalf("subscribe: %v", subscribeErr)
            }

            transport.callTimeout = 100 * time.Millisecond
            startedAt = time.Now()
            transport.releaseConsumer(newReconnectRuntime(context.Background()), channel, consumerTag, deliveries)
        } else if false == errors.Is(subscribeErr, errConsumerCallTimedOut) {
            t.Fatalf("expected the unanswered consume to end at the call timeout, got %v", subscribeErr)
        }

        if held := time.Since(startedAt); 2*time.Second < held {
            t.Fatalf("expected the unanswered %s bounded by the call timeout, held %s", call, held)
        }

        transport.mutex.Lock()
        kept := transport.consumeChannel
        transport.mutex.Unlock()
        if nil != kept {
            t.Fatalf("expected the channel of the unanswered %s reset", call)
        }

        _ = transport.CloseWithContext(context.Background())
    }
}

func TestTransport_ANilCloseContextClosesWithoutADeadline(t *testing.T) {
    instance := &Transport{
        queue:       "orders",
        registry:    NewMessageRegistry(),
        closeSignal: make(chan struct{}),
        reconnect:   defaultReconnect,
        publishHalf: publishHalf{joinBound: closeJoinTimeout},
    }

    if closeErr := instance.CloseWithContext(nil); nil != closeErr {
        t.Fatalf("expected a nil close context read as one without a deadline, got %v", closeErr)
    }
}

func TestTransport_AChannelWhoseSetupIsRefusedIsClosed(t *testing.T) {
    fake := dialFakeBroker(t)
    transport := newTestTransport("melody.amqp.v4.test.channel-open-setup", NewMessageRegistry(), borrowedSource(fake.connection), TransportConfig{CallTimeout: bound.Of(5 * time.Second), DeadLetterDisabled: true})
    defer transport.CloseWithContext(context.Background())

    brokerErrs := make(chan error, 1)
    go func() {
        for _, step := range []func() error{
            func() error { return readFakeBrokerMethod(fake.brokerSide, 20, 10) },
            func() error { return writeFakeBrokerMethod(fake.brokerSide, 2, 20, 11, []byte{0, 0, 0, 0}) },
            func() error { return readFakeBrokerMethod(fake.brokerSide, 20, 40) },
            func() error { return writeFakeBrokerMethod(fake.brokerSide, 2, 20, 41, nil) },
        } {
            if stepErr := step(); nil != stepErr {
                brokerErrs <- stepErr

                return
            }
        }

        brokerErrs <- nil
    }()

    setupRefusal := errors.New("setup refused")
    var readied *amqp091.Channel

    channel, channelErr := transport.openChannelWithin(context.Background(), fake.connection, func(opened *amqp091.Channel) error {
        readied = opened

        return setupRefusal
    })

    if nil != channel || false == errors.Is(channelErr, setupRefusal) {
        t.Fatalf("expected the setup's refusal answered, got %v %v", channel, channelErr)
    }

    if nil == readied || false == readied.IsClosed() {
        t.Fatal("expected the channel whose setup was refused closed")
    }

    if brokerErr := <-brokerErrs; nil != brokerErr {
        t.Fatalf("expected the broker told of the close: %v", brokerErr)
    }
}

const killedWorkerQueueKey = "MELODY_AMQP_KILLED_WORKER_QUEUE"

func openKilledWorkerTransport(t *testing.T, queueName string) (*Transport, *amqp091.Connection) {
    t.Helper()

    connectionOwner, openErr := NewProvider("melody", ProviderConfig{}).Open(newReconnectRuntime(t.Context()), os.Getenv("AMQP_DSN"))
    if nil != openErr {
        t.Fatalf("open connection: %v", openErr)
    }
    t.Cleanup(func() { _ = connectionOwner.CloseWithContext(context.Background()) })

    registry := NewMessageRegistry()
    RegisterMessage[testMessage](registry, "amqp.test.killed")

    transport := newTestTransport(queueName, registry, borrowedSource(connectionOwner.Raw()), TransportConfig{Prefetch: bound.Of(2)})
    t.Cleanup(func() { _ = transport.CloseWithContext(context.Background()) })

    return transport, connectionOwner.Raw()
}

func TestTransport_AWorkerKilledInTheMiddleOfAMessageLosesNone(t *testing.T) {
    if "" == os.Getenv("AMQP_DSN") {
        t.Skip("AMQP_DSN not set; skipping amqp integration test")
    }

    if queueName := os.Getenv(killedWorkerQueueKey); "" != queueName {
        workUntilKilled(t, queueName)

        return
    }

    queueName := fmt.Sprintf("melody.amqp.v4.killed.%d", time.Now().UnixNano())
    transport, connection := openKilledWorkerTransport(t, queueName)
    t.Cleanup(func() { deleteKilledWorkerQueues(connection, queueName) })

    runtimeInstance := newReconnectRuntime(t.Context())
    for id := 1; id <= 3; id++ {
        if sendErr := transport.Send(runtimeInstance, melodymessagebus.NewEnvelope(testMessage{Id: id, Name: "killed"}, nil)); nil != sendErr {
            t.Fatalf("send %d: %v", id, sendErr)
        }
    }

    workerContext, stopWorker := context.WithTimeout(t.Context(), 30*time.Second)
    defer stopWorker()
    worker := exec.CommandContext(workerContext, os.Args[0], "-test.run=^"+t.Name()+"$")
    worker.Env = append(os.Environ(), killedWorkerQueueKey+"="+queueName)
    output, pipeErr := worker.StdoutPipe()
    if nil != pipeErr {
        t.Fatalf("read the worker's output: %v", pipeErr)
    }
    if startErr := worker.Start(); nil != startErr {
        t.Fatalf("start the worker: %v", startErr)
    }

    holding := false
    for lines := bufio.NewScanner(output); false == holding && true == lines.Scan(); {
        holding = strings.Contains(lines.Text(), "holding 2")
    }
    _ = worker.Process.Kill()
    _ = worker.Wait()
    if false == holding {
        t.Fatalf("the worker never held the second message")
    }

    subscription, receiveErr := transport.Receive(runtimeInstance)
    if nil != receiveErr {
        t.Fatalf("receive: %v", receiveErr)
    }

    received := map[int]bool{}
    for range 2 {
        delivered := receiveWithin(t, subscription.Envelopes(), 20*time.Second)
        received[delivered.Message().(testMessage).Id] = true
        if ackErr := transport.Ack(runtimeInstance, delivered); nil != ackErr {
            t.Fatalf("ack: %v", ackErr)
        }
    }

    if false == received[2] || false == received[3] {
        t.Fatalf("expected the message in hand and the one prefetched delivered again, and the acknowledged one not, got %v", received)
    }
}

func workUntilKilled(t *testing.T, queueName string) {
    transport, _ := openKilledWorkerTransport(t, queueName)
    runtimeInstance := newReconnectRuntime(t.Context())

    subscription, receiveErr := transport.Receive(runtimeInstance)
    if nil != receiveErr {
        t.Fatalf("receive: %v", receiveErr)
    }

    first := receiveWithin(t, subscription.Envelopes(), 10*time.Second)
    if ackErr := transport.Ack(runtimeInstance, first); nil != ackErr {
        t.Fatalf("ack: %v", ackErr)
    }

    second := receiveWithin(t, subscription.Envelopes(), 10*time.Second)
    fmt.Printf("\nholding %d\n", second.Message().(testMessage).Id)

    time.Sleep(time.Minute)
}

func deleteKilledWorkerQueues(connection *amqp091.Connection, queueName string) {
    channel, channelErr := connection.Channel()
    if nil != channelErr {
        return
    }
    defer channel.Close()

    for _, suffix := range []string{"", ".dlq", ".delay", ".delay.5000ms", ".delay.60000ms", ".delay.600000ms", ".delay.3600000ms"} {
        _, _ = channel.QueueDelete(queueName+suffix, false, false, false)
    }
}

func TestTransport_TheOutageRetryStateCrossesTheBroker(t *testing.T) {
    registry := NewMessageRegistry()
    RegisterMessage[reconnectMessage](registry, "amqp.test.outage.roundtrip")
    instance := &Transport{queue: "orders", registry: registry, serializer: melodyserializer.NewJsonSerializer()}

    if false == instance.CarriesOutageRetry() {
        t.Fatalf("expected the transport to declare that it carries the outage retry state")
    }

    untouched, untouchedErr := instance.buildPublishing(melodymessagebus.NewEnvelope(reconnectMessage{Id: 1}, nil), "", false)
    if nil != untouchedErr {
        t.Fatalf("build publishing: %v", untouchedErr)
    }

    if 3 != len(untouched.Headers) {
        t.Fatalf("expected a message that met no outage to carry the three headers it always did, got %v", untouched.Headers)
    }

    since := time.Date(2027, time.January, 5, 10, 0, 0, 123_000_000, time.UTC)
    published, buildErr := instance.buildPublishing(
        melodymessagebus.NewEnvelope(reconnectMessage{Id: 1}, []messagebuscontract.Stamp{melodymessagebus.OutageRetryStamp{Count: 2, Since: since}}),
        "",
        false,
    )
    if nil != buildErr {
        t.Fatalf("build publishing: %v", buildErr)
    }

    if int64(2) != published.Headers[HeaderOutageRetryCount] || since.UnixMilli() != published.Headers[HeaderOutageRetrySince] || int64(0) != published.Headers[HeaderRedeliveryCount] {
        t.Fatalf("expected the outage state on the wire and no redelivery, got %v", published.Headers)
    }

    for name, testCase := range map[string]struct {
        count         any
        since         any
        expectedCount int
        expectedSince time.Time
    }{
        "as written":              {int64(2), since.UnixMilli(), 2, since},
        "a start of another type": {int64(2), "yesterday", 2, time.Time{}},
        "a negative start":        {int64(2), int64(-5), 2, time.Time{}},
        "a foreign count":         {uint64(math.MaxUint64), since.UnixMilli(), math.MaxInt, since},
        "a zero count":            {int64(0), since.UnixMilli(), 0, time.Time{}},
    } {
        t.Run(name, func(t *testing.T) {
            decoded, decodeErr := instance.decode(amqp091.Delivery{
                Headers: amqp091.Table{HeaderMessageType: "amqp.test.outage.roundtrip", HeaderOutageRetryCount: testCase.count, HeaderOutageRetrySince: testCase.since},
                Body:    published.Body,
            }, 1)
            if nil != decodeErr {
                t.Fatalf("decode: %v", decodeErr)
            }

            decodedSince, _ := melodymessagebus.OutageRetrySince(decoded)
            if testCase.expectedCount != melodymessagebus.OutageRetryCount(decoded) || false == testCase.expectedSince.Equal(decodedSince) {
                t.Fatalf("expected %d since %s, got %d since %s", testCase.expectedCount, testCase.expectedSince, melodymessagebus.OutageRetryCount(decoded), decodedSince)
            }
        })
    }
}

func TestTransport_AnOutageRetryComesBackFromItsDelayTierWithItsRedeliveriesUntouched(t *testing.T) {
    dsn := os.Getenv("AMQP_DSN")
    if "" == dsn {
        t.Skip("AMQP_DSN not set; skipping amqp integration test")
    }

    provider := NewProvider("melody", ProviderConfig{})
    connectionOwner, openErr := provider.Open(newReconnectRuntime(t.Context()), dsn)
    if nil != openErr {
        t.Fatalf("open connection: %v", openErr)
    }
    defer connectionOwner.CloseWithContext(context.Background())

    registry := NewMessageRegistry()
    RegisterMessage[testMessage](registry, "amqp.test.outage")

    queueName := "melody.amqp.v4.test.outage." + strconv.FormatInt(time.Now().UnixNano(), 10)
    transport := newTestTransport(queueName, registry, borrowedSource(connectionOwner.Raw()), TransportConfig{})
    defer func() {
        _ = transport.CloseWithContext(context.Background())

        for _, bucket := range transport.delayBuckets {
            deleteQueue(t, connectionOwner.Raw(), delayBucketQueueName(queueName+DefaultDelaySuffix, bucket))
        }
        deleteHeadersTestQueues(t, connectionOwner.Raw(), queueName)
        deleteTestExchange(t, connectionOwner.Raw(), queueName+DefaultDeadLetterExchangeSuffix)
    }()

    if sendErr := transport.Send(newReconnectRuntime(t.Context()), melodymessagebus.NewEnvelope(testMessage{Id: 1, Name: "outage"}, nil)); nil != sendErr {
        t.Fatalf("send: %v", sendErr)
    }

    locator := melodymessagebus.NewHandlerLocator()
    var deliveries []messagebuscontract.Envelope
    var handledAt []time.Time
    melodymessagebus.RegisterHandler(locator, func(runtimeInstance containercontract.Runtime, message testMessage, envelope messagebuscontract.Envelope) error {
        deliveries = append(deliveries, envelope)
        handledAt = append(handledAt, time.Now())
        if 1 == len(deliveries) {
            return exception.MarkInfrastructureFailure(errors.New("the database does not answer"))
        }

        return nil
    })

    serviceContainer := container.NewContainer(container.ContainerConfig{})
    serviceContainer.MustRegister(melodymessagebus.ServiceBus, func(resolver containercontract.Resolver) (messagebuscontract.Bus, error) {
        return melodymessagebus.NewManager("default", []messagebuscontract.Middleware{melodymessagebus.NewHandleMessageMiddleware(locator, melodymessagebus.HandleMiddlewareConfig{})}, melodymessagebus.ManagerConfig{}), nil
    }, containercontract.RegisterOptions{})
    melodymessagebus.RegisterTransports(&containerRegistrar{serviceContainer: serviceContainer}, map[string]messagebuscontract.Transport{"async": transport})

    consumeContext, cancelConsume := context.WithTimeout(t.Context(), 30*time.Second)
    defer cancelConsume()

    consumeCommand := melodymessagebus.NewConsumeCommand(melodymessagebus.ConsumeCommandConfig{})
    commandContext := &clicontract.CommandContext{
        Name:  consumeCommand.Name(),
        Flags: consumeCommand.Flags(),
        Action: func(ctx context.Context, parsed *clicontract.CommandContext) error {
            return consumeCommand.Run(runtime.NewRun(ctx, serviceContainer.NewScope()), parsed)
        },
    }
    if consumeErr := commandContext.Run(consumeContext, []string{consumeCommand.Name(), "--transport=async", "--limit=2"}); nil != consumeErr {
        t.Fatalf("consume: %v", consumeErr)
    }

    if 2 != len(deliveries) || 0 != melodymessagebus.RedeliveryCount(deliveries[1]) || 1 != melodymessagebus.OutageRetryCount(deliveries[1]) {
        t.Fatalf("expected the message back once with one outage retry and no redelivery, got %d deliveries", len(deliveries))
    }

    if waited := handledAt[1].Sub(handledAt[0]); 4500*time.Millisecond > waited {
        t.Fatalf("expected the retry after the 5s tier, got it after %s", waited)
    }

    if since, carried := melodymessagebus.OutageRetrySince(deliveries[1]); false == carried || time.Minute < time.Since(since) {
        t.Fatalf("expected the first failure's time carried, got %s", since)
    }
}
