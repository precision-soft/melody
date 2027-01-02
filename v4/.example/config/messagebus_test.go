package config

import (
    "context"
    "errors"
    "fmt"
    "reflect"
    "testing"
    "time"

    "github.com/precision-soft/melody/v4/.example/entity"
    "github.com/precision-soft/melody/v4/.example/message"
    "github.com/precision-soft/melody/v4/.example/repository"
    "github.com/precision-soft/melody/v4/.example/subscriber"
    melodybound "github.com/precision-soft/melody/v4/bound"
    melodyclicontract "github.com/precision-soft/melody/v4/cli/contract"
    melodycontainer "github.com/precision-soft/melody/v4/container"
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
    melodyruntime "github.com/precision-soft/melody/v4/container/runtime"
    melodyexception "github.com/precision-soft/melody/v4/exception"
    melodyhttp "github.com/precision-soft/melody/v4/http"
    melodymailer "github.com/precision-soft/melody/v4/mailer"
    melodymailercontract "github.com/precision-soft/melody/v4/mailer/contract"
    melodymessagebus "github.com/precision-soft/melody/v4/messagebus"
    melodymessagebuscontract "github.com/precision-soft/melody/v4/messagebus/contract"
)

/* an address no broker answers on: the transport dials nothing at boot */
func TestBuildMessageBusTransport_DoesNotDialAtBoot(t *testing.T) {
    moduleInstance := moduleWithEnvironment(t, map[string]string{
        "AMQP_DSN": "amqp://guest:guest@broker.invalid:5672/",
    })

    built := make(chan any, 1)
    go func() {
        defer func() {
            built <- recover()
        }()

        transport := moduleInstance.buildMessageBusTransport()
        if nil == transport {
            t.Error("expected a transport built over the dsn")
        }
    }()

    select {
    case recovered := <-built:
        if nil != recovered {
            t.Fatalf("expected the transport to be built without dialing, it panicked: %v", recovered)
        }
    case <-time.After(2 * time.Second):
        t.Fatal("building the transport did not return within 2s, so something dialed")
    }
}

func TestBuildMessageBusTransport_FallsBackToTheInProcessTransportWithoutADsn(t *testing.T) {
    moduleInstance := moduleWithEnvironment(t, map[string]string{})

    transport := moduleInstance.buildMessageBusTransport()

    if _, isInMemory := transport.(*melodymessagebus.InMemoryTransport); false == isInMemory {
        t.Fatalf("expected the in-process transport without a dsn, got %T", transport)
    }
}

func TestBuildMessageBus_TheNotificationHandlerResolvesTheHubAtEachMessage(t *testing.T) {
    moduleInstance := moduleWithEnvironment(t, map[string]string{})
    moduleInstance.buildMessageBus()

    builtHub := melodyhttp.NewServerSentEventHub(melodyhttp.ServerSentEventHubConfig{})
    t.Cleanup(func() { _ = builtHub.CloseWithContext(context.Background()) })
    moduleInstance.builtServerSentEventHub.Store(builtHub)

    registeredHub := melodyhttp.NewServerSentEventHub(melodyhttp.ServerSentEventHubConfig{})
    t.Cleanup(func() { _ = registeredHub.CloseWithContext(context.Background()) })

    containerInstance := melodycontainer.NewContainer(melodycontainer.ContainerConfig{})
    containerInstance.MustRegister(
        subscriber.ServiceCatalogNotificationHub,
        func(resolver melodycontainercontract.Resolver) (*melodyhttp.ServerSentEventHub, error) {
            return registeredHub, nil
        },
        melodycontainer.RegisterOptions{},
    )

    listener := subscribeTestTopic(t, registeredHub, "catalog")
    capturedListener := subscribeTestTopic(t, builtHub, "catalog")

    runtimeInstance := melodyruntime.NewRun(context.Background(), containerInstance.NewScope())
    if _, dispatchErr := moduleInstance.messageBusDispatch.Dispatch(runtimeInstance, message.Notification{Topic: "catalog", Text: "changed"}, melodymessagebuscontract.DispatchOptions{}); nil != dispatchErr {
        t.Fatalf("dispatch the notification: %v", dispatchErr)
    }

    select {
    case received := <-listener.Events():
        if "notification" != received.Event || "changed" != received.Data {
            t.Fatalf("expected the notification event, got %+v", received)
        }
    default:
        t.Fatal("expected the hub the container publishes to broadcast the notification")
    }

    select {
    case received := <-capturedListener.Events():
        t.Fatalf("expected the module's own hub to broadcast nothing, got %+v", received)
    default:
    }
}

func TestRegisterMessageBusServices_TheDispatchBusOwnsTheTypeAndTheConsumeBusIsByName(t *testing.T) {
    moduleInstance := moduleWithEnvironment(t, map[string]string{})
    moduleInstance.buildMessageBus()

    containerInstance := melodycontainer.NewContainer(melodycontainer.ContainerConfig{})
    moduleInstance.registerMessageBusServices(containerRegistrar{Container: containerInstance})

    byType, byTypeErr := melodycontainer.FromResolverByType[melodymessagebuscontract.Bus](t.Context(), containerInstance)
    if nil != byTypeErr || moduleInstance.messageBusDispatch != byType {
        t.Fatalf("expected the dispatch bus on the type index, got %v, %v", byType, byTypeErr)
    }

    consume, consumeErr := melodycontainer.FromResolver[melodymessagebuscontract.Bus](t.Context(), containerInstance, melodymessagebus.ServiceConsumeBus)
    if nil != consumeErr || moduleInstance.messageBusConsume != consume {
        t.Fatalf("expected the consume bus by name, got %v, %v", consume, consumeErr)
    }
}

func TestBuildOutboxTransport_DeclaresTheWelcomeQueueAsTheMessageBusDoes(t *testing.T) {
    moduleInstance := moduleWithEnvironment(t, map[string]string{environmentKeyAmqpDsn: "amqp://guest:guest@broker.invalid:5672/"})

    busTransport := moduleInstance.buildMessageBusTransport()
    t.Cleanup(func() { _ = busTransport.CloseWithContext(context.Background()) })

    outboxTransport, buildErr := moduleInstance.buildOutboxTransport()
    if nil != buildErr {
        t.Fatalf("build the outbox transport: %v", buildErr)
    }
    t.Cleanup(func() { _ = outboxTransport.CloseWithContext(context.Background()) })

    routing, isRouting := outboxTransport.(*outboxRoutingTransport)
    if false == isRouting {
        t.Fatalf("expected the outbox's routing transport, got %T", outboxTransport)
    }

    busDeclaration := reflect.ValueOf(busTransport).Elem()
    welcomeDeclaration := reflect.ValueOf(routing.welcome).Elem()
    for _, field := range []string{"queue", "exchange", "exchangeKind", "queueSuffixes", "routingKey", "prefetch", "deadLetter", "deadLetterQueueArgs", "delayBuckets"} {
        if false == busDeclaration.FieldByName(field).IsValid() {
            t.Fatalf("expected the amqp transport to hold %s", field)
        }

        busValue := fmt.Sprint(busDeclaration.FieldByName(field))
        welcomeValue := fmt.Sprint(welcomeDeclaration.FieldByName(field))
        if busValue != welcomeValue {
            t.Fatalf("expected the welcome queue declared alike by the bus and the outbox, %s is %s and %s", field, busValue, welcomeValue)
        }
    }

    busTypes := fmt.Sprint(busDeclaration.FieldByName("registry").Elem().FieldByName("typeByName").MapKeys())
    welcomeTypes := fmt.Sprint(welcomeDeclaration.FieldByName("registry").Elem().FieldByName("typeByName").MapKeys())
    if "[welcome_email]" != busTypes || busTypes != welcomeTypes {
        t.Fatalf("expected both registries to carry the welcome message alone, got %s and %s", busTypes, welcomeTypes)
    }
}

type stoppedUserRepository struct {
    repository.UserRepository
}

func (instance *stoppedUserRepository) FindById(melodycontainercontract.Runtime, string) (*entity.User, bool, error) {
    return nil, false, melodyexception.MarkInfrastructureFailure(errors.New("the database does not answer"))
}

func TestMessageBus_AWelcomeEmailWhoseUserStoreIsDownIsRetriedAsAnOutage(t *testing.T) {
    moduleInstance := moduleWithEnvironment(t, map[string]string{})
    moduleInstance.buildMessageBus()

    containerInstance := melodycontainer.NewContainer(melodycontainer.ContainerConfig{})
    t.Cleanup(func() { _ = containerInstance.CloseWithContext(context.Background()) })
    registrar := containerRegistrar{Container: containerInstance}
    moduleInstance.registerMessageBusServices(registrar)
    melodymessagebus.RegisterTransports(registrar, map[string]melodymessagebuscontract.Transport{messageBusTransportAsync: moduleInstance.messageBusTransport})
    melodycontainer.MustRegister[repository.UserRepository](containerInstance, repository.ServiceUserRepository, func(melodycontainercontract.Resolver) (repository.UserRepository, error) {
        return &stoppedUserRepository{}, nil
    }, melodycontainer.RegisterOptions{})
    melodycontainer.MustRegister[melodymailercontract.Mailer](containerInstance, melodymailer.ServiceMailer, func(melodycontainercontract.Resolver) (melodymailercontract.Mailer, error) {
        return melodymailer.NewManager(melodymailer.NewInMemoryTransport(), melodymailer.ManagerConfig{}), nil
    }, melodycontainer.RegisterOptions{})

    runContext, cancelRun := context.WithTimeout(t.Context(), 10*time.Second)
    defer cancelRun()

    runtimeInstance := melodyruntime.NewRun(runContext, containerInstance.NewScope())
    if sendErr := moduleInstance.messageBusTransport.Send(runtimeInstance, melodymessagebus.NewEnvelope(message.WelcomeEmail{UserId: "user-7"}, nil)); nil != sendErr {
        t.Fatalf("send the welcome message: %v", sendErr)
    }

    consumeCommand := melodymessagebus.NewConsumeCommand(melodymessagebus.ConsumeCommandConfig{
        Retry: melodymessagebus.RetryPolicy{Outage: melodymessagebus.OutageRetryPolicy{Backoff: melodybound.Backoff{Initial: melodybound.Of(time.Millisecond)}}},
    })
    commandContext := &melodyclicontract.CommandContext{
        Name:  consumeCommand.Name(),
        Flags: consumeCommand.Flags(),
        Action: func(ctx context.Context, parsed *melodyclicontract.CommandContext) error {
            return consumeCommand.Run(melodyruntime.NewRun(ctx, containerInstance.NewScope()), parsed)
        },
    }
    if consumeErr := commandContext.Run(runContext, []string{consumeCommand.Name(), "--transport=" + messageBusTransportAsync, "--limit=1"}); nil != consumeErr {
        t.Fatalf("consume: %v", consumeErr)
    }

    subscription, receiveErr := moduleInstance.messageBusTransport.Receive(runtimeInstance)
    if nil != receiveErr {
        t.Fatalf("receive the retried message: %v", receiveErr)
    }

    select {
    case retried := <-subscription.Envelopes():
        if 1 != melodymessagebus.OutageRetryCount(retried) || 0 != melodymessagebus.RedeliveryCount(retried) {
            t.Fatalf("expected one outage retry and no redelivery, got %d and %d", melodymessagebus.OutageRetryCount(retried), melodymessagebus.RedeliveryCount(retried))
        }
    case <-runContext.Done():
        t.Fatal("expected the message requeued")
    }
}
