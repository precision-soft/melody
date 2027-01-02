package amqp

import (
    "context"
    "fmt"
    "strings"
    "testing"
    "time"

    amqp091 "github.com/rabbitmq/amqp091-go"

    "github.com/precision-soft/melody/v4/bound"
    "github.com/precision-soft/melody/v4/exception"
    melodyhttp "github.com/precision-soft/melody/v4/http"
)

func TestConnectionSource_TheZeroValueIsRefusedNamingEveryDoor(t *testing.T) {
    for name, build := range map[string]func(){
        "transport": func() { newTestTransport("orders", NewMessageRegistry(), ConnectionSource{}, TransportConfig{}) },
        "transport through provider": func() {
            NewProvider("melody", ProviderConfig{}).NewTransport("orders", NewMessageRegistry(), ConnectionSource{}, TransportConfig{})
        },
        "backplane": func() {
            newTestServerSentEventBackplane(melodyhttp.NewServerSentEventHub(melodyhttp.ServerSentEventHubConfig{}), ConnectionSource{}, ServerSentEventBackplaneConfig{})
        },
        "backplane through provider": func() {
            NewProvider("melody", ProviderConfig{}).NewServerSentEventBackplane(melodyhttp.NewServerSentEventHub(melodyhttp.ServerSentEventHubConfig{}), ConnectionSource{}, ServerSentEventBackplaneConfig{})
        },
    } {
        t.Run(name, func(t *testing.T) {
            defer func() {
                recoveredErr, isError := recover().(error)
                if false == isError {
                    t.Fatal("expected the zero source refused")
                }

                context := exception.LogContext(recoveredErr, exception.LogContextOptions{})
                if "source" != context["argument"] || "amqp.FromConnection, amqp.FromDialer, amqp.FromShared" != context["doors"] {
                    t.Fatalf("expected the refusal to name the argument and every door, got %v", context)
                }
            }()

            build()
        })
    }
}

func TestConnection_CloseArmsADeadlineOnAWedgedConnection(t *testing.T) {
    dsn := amqpDsnOrSkip(t)
    connection, gated := dialGated(t, dsn)

    gated.Wedge()

    go func() { _ = NewConnection(connection, ConnectionConfig{}).CloseWithContext(context.Background()) }()

    awaitArmedDeadline(t, gated)
}

func TestConnection_CloseWithContextReturnsWithinTheCallersDeadlineWhileTheClientShutdownIsStalled(t *testing.T) {
    wedge := wedgeAPublishOnAFakeBroker(t)
    wedge.beginClientShutdown(t)

    deadline := 300 * time.Millisecond
    closeContext, cancel := context.WithTimeout(context.Background(), deadline)
    defer cancel()

    closed := make(chan error, 1)
    go func() {
        closed <- NewConnection(wedge.connection, ConnectionConfig{}).CloseWithContext(closeContext)
    }()

    select {
    case closeErr := <-closed:
        if nil == closeErr || false == strings.Contains(closeErr.Error(), "did not return within the bound") {
            t.Fatalf("expected the close that did not return reported as such, got %v", closeErr)
        }
    case <-time.After(deadline + 2*time.Second):
        t.Fatalf("the close did not return within the deadline %s plus two seconds; it is held behind the client's stalled shutdown", deadline)
    }
}

func TestConnection_CloseWithContextAnswersTheClientsOwnTimeoutWhenNoShutdownIsInProgress(t *testing.T) {
    fake := dialFakeBroker(t)

    closeContext, cancel := context.WithTimeout(context.Background(), time.Second)
    defer cancel()

    closeErr := NewConnection(fake.connection, ConnectionConfig{}).CloseWithContext(closeContext)
    if nil == closeErr || true == strings.Contains(closeErr.Error(), "did not return within the bound") {
        t.Fatalf("expected the client's own answer to an unanswered close, got %v", closeErr)
    }
}

/* the fake broker reads nothing after its handshake, so a close is never answered and returns at the bound */
func TestConnection_CloseWithContextIsIdempotentAndCarriesTheProvidersTimeout(t *testing.T) {
    address := listenFakeBroker(t)

    provider := NewProvider("melody", ProviderConfig{CloseTimeout: bound.Of(200 * time.Millisecond)})

    connection, openErr := provider.Open(newReconnectRuntime(t.Context()), "amqp://guest:guest@"+address+"/?heartbeat=0")
    if nil != openErr {
        t.Fatalf("open the fake broker: %v", openErr)
    }

    started := time.Now()
    firstErr := connection.CloseWithContext(context.Background())

    if elapsed := time.Since(started); 5*time.Second <= elapsed {
        t.Fatalf("expected the close bounded by the provider's 200ms close timeout and a grace, it took %s", elapsed)
    }

    started = time.Now()
    secondErr := connection.CloseWithContext(context.Background())

    if elapsed := time.Since(started); 50*time.Millisecond <= elapsed || fmt.Sprint(firstErr) != fmt.Sprint(secondErr) {
        t.Fatalf("expected the second close to answer the first's error at once, got %v after %s (first %v)", secondErr, elapsed, firstErr)
    }
}

func TestConnection_ClosingAConnectionTheBrokerAlreadyClosedAnswersNil(t *testing.T) {
    fake := dialFakeBroker(t)

    _ = fake.brokerSide.Close()

    deadline := time.Now().Add(2 * time.Second)
    for false == fake.connection.IsClosed() {
        if true == time.Now().After(deadline) {
            t.Fatal("the client never began its shutdown after the broker side dropped")
        }

        time.Sleep(5 * time.Millisecond)
    }

    if closeErr := NewConnection(fake.connection, ConnectionConfig{}).CloseWithContext(context.Background()); nil != closeErr {
        t.Fatalf("expected a connection the broker already closed to close as nil, got %v", closeErr)
    }
}

func TestConnection_ANilOwnerAndANilRawCloseAsNothing(t *testing.T) {
    var nilOwner *Connection
    if closeErr := nilOwner.CloseWithContext(context.Background()); nil != closeErr || nil != nilOwner.Raw() {
        t.Fatalf("expected a nil owner to close as nothing, got %v", closeErr)
    }

    if closeErr := (&Connection{}).CloseWithContext(context.Background()); nil != closeErr {
        t.Fatalf("expected an owner with no connection to close as nothing, got %v", closeErr)
    }
}

func TestNewConnection_RefusesANilConnectionAndACloseTimeoutItsRuleRefuses(t *testing.T) {
    expectPanicNamingTheArgument(t, "raw", func() {
        NewConnection(nil, ConnectionConfig{})
    })

    for name, limit := range map[string]bound.Duration{"below the minimum": bound.Of(time.Microsecond), "unlimited": bound.UnlimitedDuration()} {
        t.Run(name, func(t *testing.T) {
            expectPanicNamingField(t, "ConnectionConfig.CloseTimeout", func() {
                NewConnection(&amqp091.Connection{}, ConnectionConfig{CloseTimeout: limit})
            })
        })
    }
}

func TestConnectionSource_ANilConnectionAndANilDialerAreRefusedAtTheDoor(t *testing.T) {
    for door, callback := range map[string]func(){
        "amqp.FromConnection":                    func() { FromConnection(nil) },
        "amqp.FromConnection with no connection": func() { FromConnection(&Connection{}) },
        "amqp.FromDialer":                        func() { FromDialer(nil) },
        "amqp.FromShared":                        func() { FromShared(nil) },
    } {
        t.Run(door, func(t *testing.T) {
            defer func() {
                recoveredErr, isError := recover().(error)
                if false == isError || false == strings.HasPrefix(door, fmt.Sprint(exception.LogContext(recoveredErr, exception.LogContextOptions{})["door"])) {
                    t.Fatalf("expected a refusal naming the door %s, got %v", door, recoveredErr)
                }
            }()

            callback()
        })
    }
}

func TestConnection_ANilCloseContextClosesWithoutADeadline(t *testing.T) {
    address := listenFakeBroker(t)

    provider := NewProvider("melody", ProviderConfig{CloseTimeout: bound.Of(200 * time.Millisecond)})

    connection, openErr := provider.Open(newReconnectRuntime(t.Context()), "amqp://guest:guest@"+address+"/?heartbeat=0")
    if nil != openErr {
        t.Fatalf("open the fake broker: %v", openErr)
    }

    defer func() {
        if recovered := recover(); nil != recovered {
            t.Fatalf("expected a nil close context read as one without a deadline, got a panic: %v", recovered)
        }
    }()

    _ = connection.CloseWithContext(nil)
}
