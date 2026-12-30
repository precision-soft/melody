package amqp

import (
    "context"
    "errors"
    "strings"
    "sync"
    "sync/atomic"
    "testing"
    "time"

    "github.com/precision-soft/melody/v4/bound"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    melodyhttp "github.com/precision-soft/melody/v4/http"
    melodymessagebus "github.com/precision-soft/melody/v4/messagebus"
)

func newTestSharedConnection(dialer Dialer) *SharedConnection {
    return NewProvider("melody", ProviderConfig{}).NewSharedConnection(dialer, SharedConnectionConfig{})
}

/* fakeSharedDialer answers a new connection to a fake broker for every dial, each held until the test releases it */
type fakeSharedDialer struct {
    dials   atomic.Int64
    entered chan struct{}
    answers chan dialOutcome
}

func newFakeSharedDialer() *fakeSharedDialer {
    return &fakeSharedDialer{entered: make(chan struct{}, 16), answers: make(chan dialOutcome, 16)}
}

func (instance *fakeSharedDialer) Dial(dialContext context.Context) (*Connection, error) {
    instance.dials.Add(1)
    instance.entered <- struct{}{}

    select {
    case answer := <-instance.answers:
        if nil != answer.err {
            return nil, answer.err
        }

        return ownerOf(answer.connection), nil
    case <-dialContext.Done():
        return nil, dialContext.Err()
    }
}

func TestSharedConnection_CallersTogetherShareOneDialAndItsConnection(t *testing.T) {
    dialer := newFakeSharedDialer()
    shared := newTestSharedConnection(dialer.Dial)
    connection := dialFakeBroker(t).connection

    var waitGroup sync.WaitGroup
    for range 8 {
        waitGroup.Add(1)
        go func() {
            defer waitGroup.Done()

            if acquired, acquireErr := shared.acquire(t.Context()); nil != acquireErr || connection != acquired.Raw() {
                t.Errorf("expected the one connection, got %v %v", acquired.Raw(), acquireErr)
            }
        }()
    }

    <-dialer.entered
    dialer.answers <- dialOutcome{connection: connection}
    waitGroup.Wait()

    if 1 != dialer.dials.Load() {
        t.Fatalf("expected one dial, got %d", dialer.dials.Load())
    }
}

func TestSharedConnection_AFailedDialIsAnsweredAndTheNextUseDialsAgain(t *testing.T) {
    dialer := newFakeSharedDialer()
    shared := newTestSharedConnection(dialer.Dial)
    refused := errors.New("broker refused")

    dialer.answers <- dialOutcome{err: refused}
    if _, acquireErr := shared.acquire(t.Context()); false == errors.Is(acquireErr, refused) {
        t.Fatalf("expected the dial's own failure, got %v", acquireErr)
    }

    dialer.answers <- dialOutcome{connection: dialFakeBroker(t).connection}
    if _, acquireErr := shared.acquire(t.Context()); nil != acquireErr {
        t.Fatalf("expected the next use to dial again, got %v", acquireErr)
    }
}

func TestSharedConnection_ACallerWhoLeavesDoesNotEndTheDial(t *testing.T) {
    dialer := newFakeSharedDialer()
    shared := newTestSharedConnection(dialer.Dial)

    callerContext, leave := context.WithCancel(t.Context())
    left := make(chan error, 1)
    go func() {
        _, acquireErr := shared.acquire(callerContext)
        left <- acquireErr
    }()

    <-dialer.entered
    leave()
    if leftErr := <-left; false == errors.Is(leftErr, context.Canceled) {
        t.Fatalf("expected the caller answered by its context, got %v", leftErr)
    }

    dialer.answers <- dialOutcome{connection: dialFakeBroker(t).connection}
    if _, acquireErr := shared.acquire(t.Context()); nil != acquireErr || 1 != dialer.dials.Load() {
        t.Fatalf("expected the first dial's connection, got %v after %d dials", acquireErr, dialer.dials.Load())
    }
}

func TestSharedConnection_ALetGoConnectionIsRiddenByNobody(t *testing.T) {
    dialer := newFakeSharedDialer()
    shared := newTestSharedConnection(dialer.Dial)
    first := dialFakeBroker(t).connection
    second := dialFakeBroker(t).connection

    dialer.answers <- dialOutcome{connection: first}
    if _, acquireErr := shared.acquire(t.Context()); nil != acquireErr {
        t.Fatal(acquireErr)
    }

    shared.letGo(second)
    if false == shared.carries(first) {
        t.Fatal("expected letting go of another connection to leave this one")
    }

    shared.letGo(first)
    if true == first.IsClosed() || true == shared.carries(first) {
        t.Fatal("expected a connection let go of refused while the client still reports it open")
    }

    dialer.answers <- dialOutcome{connection: second}
    if acquired, acquireErr := shared.acquire(t.Context()); nil != acquireErr || second != acquired.Raw() {
        t.Fatalf("expected a new dial, got %v", acquireErr)
    }
}

func TestSharedConnection_ClosingEndsTheDialInFlightAndEveryLaterUse(t *testing.T) {
    dialer := newFakeSharedDialer()
    shared := newTestSharedConnection(dialer.Dial)

    outcome := make(chan error, 1)
    go func() {
        _, acquireErr := shared.acquire(t.Context())
        outcome <- acquireErr
    }()
    <-dialer.entered

    for range 2 {
        if closeErr := shared.CloseWithContext(t.Context()); nil != closeErr {
            t.Fatalf("expected a repeated close answered nil, got %v", closeErr)
        }
    }

    if dialErr := awaitOutcome(t, "the dial in flight", outcome, 2*time.Second); false == errors.Is(dialErr, melodymessagebus.ErrTransportClosing) {
        t.Fatalf("expected the dial ended by the close, got %v", dialErr)
    }

    if _, acquireErr := shared.acquire(t.Context()); false == errors.Is(acquireErr, melodymessagebus.ErrTransportClosing) || 1 != dialer.dials.Load() {
        t.Fatalf("expected a later use refused with no dial, got %v after %d dials", acquireErr, dialer.dials.Load())
    }
}

func TestSharedConnection_ADialerDeafToItsContextIsLeftAndItsLateConnectionClosed(t *testing.T) {
    late := dialFakeBroker(t).connection
    next := dialFakeBroker(t).connection
    release := make(chan struct{})

    var dials atomic.Int64
    shared := NewProvider("melody", ProviderConfig{}).NewSharedConnection(func(dialContext context.Context) (*Connection, error) {
        if 1 == dials.Add(1) {
            <-release

            return ownerOf(late), nil
        }

        return ownerOf(next), nil
    }, SharedConnectionConfig{DialTimeout: bound.Of(20 * time.Millisecond), CloseTimeout: bound.Of(100 * time.Millisecond)})

    if _, acquireErr := shared.acquire(t.Context()); false == errors.Is(acquireErr, context.DeadlineExceeded) {
        t.Fatalf("expected the dial timed out, got %v", acquireErr)
    }

    if acquired, acquireErr := shared.acquire(t.Context()); nil != acquireErr || next != acquired.Raw() {
        t.Fatalf("expected the next use to dial again, got %v", acquireErr)
    }

    close(release)
    deadline := time.Now().Add(3 * time.Second)
    for false == late.IsClosed() {
        if true == time.Now().After(deadline) {
            t.Fatal("expected the late connection closed")
        }
        time.Sleep(5 * time.Millisecond)
    }

    if false == shared.carries(next) {
        t.Fatal("expected the late connection to leave the current one alone")
    }
}

func TestNewSharedConnection_RefusesANilDialerAndLimitsOutsideTheirRule(t *testing.T) {
    provider := NewProvider("melody", ProviderConfig{})

    expectPanicNamingTheArgument(t, "dialer", func() { provider.NewSharedConnection(nil, SharedConnectionConfig{}) })
    expectPanicNamingField(t, "SharedConnectionConfig.DialTimeout", func() {
        provider.NewSharedConnection(refusingDialer, SharedConnectionConfig{DialTimeout: bound.UnlimitedDuration()})
    })
    expectPanicNamingField(t, "SharedConnectionConfig.CloseTimeout", func() {
        provider.NewSharedConnection(refusingDialer, SharedConnectionConfig{CloseTimeout: bound.Of(time.Microsecond)})
    })
}

/* sharedRiders are two transports, each consuming its own queue, over one shared connection to the live broker */
type sharedRiders struct {
    dialer     *gatedDialer
    shared     *SharedConnection
    runtime    containercontract.Runtime
    transports []*Transport
    received   []sharedReceiver
}

type sharedReceiver func(timeout time.Duration, id int)

func newSharedRiders(t *testing.T) *sharedRiders {
    t.Helper()

    dialer := newGatedDialer(t, amqpDsnOrSkip(t))
    provider := NewProvider("melody", ProviderConfig{})
    riders := &sharedRiders{dialer: dialer, runtime: newReconnectRuntime(t.Context()), shared: provider.NewSharedConnection(dialer.Dial, SharedConnectionConfig{CloseTimeout: bound.Of(2 * time.Second)})}
    t.Cleanup(func() { _ = riders.shared.CloseWithContext(context.Background()) })

    cleaner := openHeadersTestConnection(t)
    registry := NewMessageRegistry()
    RegisterMessage[testMessage](registry, "shared")

    for _, name := range []string{"first", "second"} {
        queue := "melody.amqp.v4.test.shared." + name
        transport := provider.NewTransport(queue, registry, FromShared(riders.shared), TransportConfig{
            CallTimeout:  bound.Of(500 * time.Millisecond),
            CloseTimeout: bound.Of(time.Second),
            Reconnect:    ReconnectConfig{Backoff: bound.Backoff{Initial: bound.Of(20 * time.Millisecond), Max: bound.Of(200 * time.Millisecond)}},
        })
        t.Cleanup(func() {
            _ = transport.CloseWithContext(context.Background())
            deleteHeadersTestQueues(t, cleaner, queue)
        })

        subscription, receiveErr := transport.Receive(riders.runtime)
        if nil != receiveErr {
            t.Fatalf("receive: %v", receiveErr)
        }

        riders.transports = append(riders.transports, transport)
        riders.received = append(riders.received, func(timeout time.Duration, id int) {
            t.Helper()

            envelope := receiveWithin(t, subscription.Envelopes(), timeout)
            if message := envelope.Message().(testMessage); id != message.Id {
                t.Fatalf("expected message %d on %s, got %d", id, queue, message.Id)
            }
            if ackErr := transport.Ack(riders.runtime, envelope); nil != ackErr {
                t.Fatalf("ack: %v", ackErr)
            }
        })
    }

    return riders
}

func (instance *sharedRiders) send(index int, id int) error {
    return instance.transports[index].Send(instance.runtime, melodymessagebus.NewEnvelope(testMessage{Id: id, Name: "shared"}, nil))
}

func (instance *sharedRiders) expectDelivered(t *testing.T, index int, id int) {
    t.Helper()

    if sendErr := instance.send(index, id); nil != sendErr {
        t.Fatalf("send on transport %d: %v", index, sendErr)
    }
    instance.received[index](5*time.Second, id)
}

func TestSharedConnection_TransportsAndABackplaneRideOneConnectionAndClosingOneLeavesTheOthers(t *testing.T) {
    riders := newSharedRiders(t)
    riders.expectDelivered(t, 0, 1)
    riders.expectDelivered(t, 1, 2)

    hub := melodyhttp.NewServerSentEventHub(melodyhttp.ServerSentEventHubConfig{})
    backplane := newTestServerSentEventBackplane(hub, FromShared(riders.shared), ServerSentEventBackplaneConfig{Exchange: "melody.amqp.v4.test.shared.sse"})
    if publishErr := backplane.Publish(riders.runtime, "topic", melodyhttp.ServerSentEvent{Data: "event"}); nil != publishErr {
        t.Fatalf("backplane publish: %v", publishErr)
    }

    if closeErr := backplane.CloseWithContext(t.Context()); nil != closeErr {
        t.Fatalf("close the backplane: %v", closeErr)
    }
    if closeErr := riders.transports[0].CloseWithContext(t.Context()); nil != closeErr {
        t.Fatalf("close the first transport: %v", closeErr)
    }

    riders.expectDelivered(t, 1, 3)
    if 1 != riders.dialer.Dials() {
        t.Fatalf("expected one connection for all of them, got %d dials", riders.dialer.Dials())
    }
}

func TestSharedConnection_ALostConnectionIsDialledOnceAndEveryConsumerComesBack(t *testing.T) {
    riders := newSharedRiders(t)
    riders.expectDelivered(t, 0, 1)

    _ = riders.dialer.Latest().Conn.Close()

    riders.expectDelivered(t, 0, 2)
    riders.expectDelivered(t, 1, 3)
    if 2 != riders.dialer.Dials() {
        t.Fatalf("expected one dial after the loss, got %d in all", riders.dialer.Dials())
    }
}

func TestSharedConnection_AWriteBlockedOnOneTransportIsCutForAllAndBothComeBack(t *testing.T) {
    riders := newSharedRiders(t)
    riders.expectDelivered(t, 0, 1)
    riders.expectDelivered(t, 1, 2)

    riders.dialer.Latest().Wedge()

    outcome := make(chan error, 1)
    go func() { outcome <- riders.send(0, 3) }()
    if sendErr := awaitOutcome(t, "the blocked send", outcome, 5*time.Second); nil != sendErr {
        t.Fatalf("expected the blocked send retried on the next connection, got %v", sendErr)
    }

    riders.received[0](5*time.Second, 3)
    riders.expectDelivered(t, 1, 4)
    if 2 != riders.dialer.Dials() {
        t.Fatalf("expected one dial after the cut, got %d in all", riders.dialer.Dials())
    }
}

func TestSharedConnection_ATransportClosedBehindItsBlockedWriteCutsTheConnectionForItsNeighbour(t *testing.T) {
    riders := newSharedRiders(t)
    riders.expectDelivered(t, 0, 1)
    riders.expectDelivered(t, 1, 2)

    wedged := riders.dialer.Latest()
    wedged.Wedge()
    go func() { _ = riders.send(0, 3) }()
    for deadline := time.Now().Add(5 * time.Second); 0 == wedged.BlockedWrites(); time.Sleep(time.Millisecond) {
        if true == time.Now().After(deadline) {
            t.Fatal("expected the write to block")
        }
    }

    /* a caller out of time ends the join while the write is still inside its own budget */
    closeContext, cancelClose := context.WithCancel(context.Background())
    cancelClose()

    closeErr := riders.transports[0].CloseWithContext(closeContext)
    if nil == closeErr || false == strings.Contains(closeErr.Error(), "blocked on the shared connection") {
        t.Fatalf("expected the close to name the shared connection, got %v", closeErr)
    }

    riders.expectDelivered(t, 1, 4)
    if dials := riders.dialer.Dials(); 2 != dials {
        t.Fatalf("expected one new dial, got %d in all", dials)
    }
}

func TestSharedConnection_ADialEndedByTheCloseIsAnsweredAsClosed(t *testing.T) {
    dialer := newFakeSharedDialer()
    shared := newTestSharedConnection(dialer.Dial)
    dial := &sharedDial{done: make(chan struct{})}

    if closeErr := shared.CloseWithContext(context.Background()); nil != closeErr {
        t.Fatal(closeErr)
    }
    shared.run(context.Background(), dial)

    if false == errors.Is(dial.err, melodymessagebus.ErrTransportClosing) {
        t.Fatalf("expected the dial answered as closed, got %v", dial.err)
    }
}

func TestSharedConnection_AClosedOneEndsItsConsumersNamingIt(t *testing.T) {
    riders := newSharedRiders(t)
    subscription, receiveErr := newTestTransport("melody.amqp.v4.test.shared.first", riders.transports[0].registry, FromShared(riders.shared), TransportConfig{}).Receive(riders.runtime)
    if nil != receiveErr {
        t.Fatal(receiveErr)
    }

    if closeErr := riders.shared.CloseWithContext(t.Context()); nil != closeErr {
        t.Fatal(closeErr)
    }

    select {
    case _, open := <-subscription.Envelopes():
        if true == open {
            t.Fatal("expected no message")
        }
    case <-time.After(5 * time.Second):
        t.Fatal("expected the consumer ended by the close of the shared connection")
    }

    if endErr := subscription.Err(); nil == endErr || false == strings.Contains(endErr.Error(), "the shared connection is closed") {
        t.Fatalf("expected the end to name the shared connection, got %v", endErr)
    }

    if sendErr := riders.send(1, 1); false == errors.Is(sendErr, melodymessagebus.ErrTransportClosing) {
        t.Fatalf("expected a send refused, got %v", sendErr)
    }
}
