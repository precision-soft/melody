package config

import (
    "context"
    "encoding/json"
    "errors"
    "time"

    amqp "github.com/precision-soft/melody/integrations/amqp/v4"
    outbox "github.com/precision-soft/melody/integrations/outbox/v4"
    "github.com/precision-soft/melody/v4/.example/message"
    "github.com/precision-soft/melody/v4/.example/persistence"
    melodyapplicationcontract "github.com/precision-soft/melody/v4/application/contract"
    "github.com/precision-soft/melody/v4/bound"
    melodycontainer "github.com/precision-soft/melody/v4/container"
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
    melodyruntime "github.com/precision-soft/melody/v4/container/runtime"
    "github.com/precision-soft/melody/v4/exception"
    melodyhttp "github.com/precision-soft/melody/v4/http"
    melodylock "github.com/precision-soft/melody/v4/lock"
    melodylockcontract "github.com/precision-soft/melody/v4/lock/contract"
    melodymessagebuscontract "github.com/precision-soft/melody/v4/messagebus/contract"
    melodyserializer "github.com/precision-soft/melody/v4/serializer"
    bun "github.com/uptrace/bun"
)

const outboxNoticeType = "outbox_notice"

const outboxNoticeQueue = "outbox_notice"

const outboxHeaderRequestId = "request-id"

/* a database that does not answer at boot leaves a warning, the first resolution trying again */
func (instance *Module) outboxModuleConfig() outbox.ModuleConfig {
    return outbox.ModuleConfig{
        Store:            instance.outboxStoreFactory,
        StoreBuiltAtBoot: true, StoreBootFailure: melodycontainer.BootFailureWarns,
        Relay: instance.outboxRelayFactory,
    }
}

func (instance *Module) outboxStoreFactory(resolver melodycontainercontract.Resolver) (*outbox.Store, error) {
    database, resolveErr := melodycontainer.FromResolver[*bun.DB](resolver.Runtime().Context(), resolver, serviceDatabase)
    if nil != resolveErr {
        return nil, resolveErr
    }

    store := outbox.NewStore(database, &outboxNoticeCodec{}, outbox.StoreConfig{})
    if schemaErr := store.EnsureSchema(resolver.Runtime()); nil != schemaErr {
        return nil, schemaErr
    }

    return store, nil
}

/* registered as a service so its CloseWithContext joins the ordered teardown */
const serviceOutboxTransport = "service.outbox.transport"

func (instance *Module) registerOutboxTransportService(registrar melodyapplicationcontract.ServiceRegistrar) {
    registrar.RegisterService(
        serviceOutboxTransport,
        func(resolver melodycontainercontract.Resolver) (melodymessagebuscontract.Transport, error) {
            return instance.buildOutboxTransport()
        },
        melodycontainer.RegisterOptions{},
    )
}

/* resolved at first use, so an http-mode process pays for no amqp connection */
func (instance *Module) outboxRelayFactory(resolver melodycontainercontract.Resolver) (*outbox.Relay, error) {
    store, resolveErr := melodycontainer.FromResolver[*outbox.Store](resolver.Runtime().Context(), resolver, outbox.ServiceStore)
    if nil != resolveErr {
        return nil, resolveErr
    }

    transport, transportErr := melodycontainer.FromResolver[melodymessagebuscontract.Transport](resolver.Runtime().Context(), resolver, serviceOutboxTransport)
    if nil != transportErr {
        return nil, transportErr
    }

    /* several replicas running the relay from cron drain one at a time */
    locker, lockerErr := melodycontainer.FromResolver[melodylockcontract.Locker](resolver.Runtime().Context(), resolver, melodylock.ServiceLocker)
    if nil != lockerErr {
        return nil, lockerErr
    }

    return outbox.NewRelay(store, transport, &outboxNoticeCodec{}, outbox.RelayConfig{
        BatchSize: bound.Of(50),
        Locker:    locker,
        LockTtl:   bound.Of(outboxRelayLockTtl),
    }), nil
}

const (
    /* outboxRelayLockTtl outlives one batch of fifty publishes; the relay refreshes the lease while it drains */
    outboxRelayLockTtl = 30 * time.Second
)

/* a dialer, not an opened connection: the transport owns and closes each connection it dials */
func (instance *Module) buildOutboxTransport() (melodymessagebuscontract.Transport, error) {
    dsn := instance.parameterValue(parameterAmqpDsn)
    /* no process-local fallback: nothing in the process would read it, so the rows wait for a broker */
    if "" == dsn {
        return nil, exception.NewError("the outbox has no transport to publish to", map[string]any{"key": environmentKeyAmqpDsn}, message.ErrTransportNotConfigured)
    }

    noticeRegistry := amqp.NewMessageRegistry()
    amqp.RegisterMessage[message.OutboxNotice](noticeRegistry, outboxNoticeType)

    return &outboxRoutingTransport{
        notice:  instance.amqpProvider().NewTransport(outboxNoticeQueue, noticeRegistry, amqp.FromDialer(instance.amqpProvider().Dialer(dsn)), amqp.TransportConfig{}),
        welcome: instance.welcomeEmailAmqpTransport(dsn),
    }, nil
}

/* outboxRoutingTransport is the relay's one transport: a welcome mail lands on the queue the async bus consumes, every other notice on outbox_notice. It only publishes; the async bus reads the welcome queue through its own transport, and nothing in the example consumes outbox_notice. */
type outboxRoutingTransport struct {
    notice  melodymessagebuscontract.Transport
    welcome melodymessagebuscontract.Transport
}

func (instance *outboxRoutingTransport) route(envelope melodymessagebuscontract.Envelope) melodymessagebuscontract.Transport {
    if _, isWelcome := envelope.Message().(message.WelcomeEmail); true == isWelcome {
        return instance.welcome
    }

    return instance.notice
}

func (instance *outboxRoutingTransport) Send(runtimeInstance melodycontainercontract.Runtime, envelope melodymessagebuscontract.Envelope) error {
    return instance.route(envelope).Send(runtimeInstance, envelope)
}

func (instance *outboxRoutingTransport) Receive(runtimeInstance melodycontainercontract.Runtime) (melodymessagebuscontract.Subscription, error) {
    return nil, errOutboxTransportPublishesOnly
}

func (instance *outboxRoutingTransport) Ack(runtimeInstance melodycontainercontract.Runtime, envelope melodymessagebuscontract.Envelope) error {
    return errOutboxTransportPublishesOnly
}

func (instance *outboxRoutingTransport) Nack(runtimeInstance melodycontainercontract.Runtime, envelope melodymessagebuscontract.Envelope, options melodymessagebuscontract.NackOptions) error {
    return errOutboxTransportPublishesOnly
}

func (instance *outboxRoutingTransport) CloseWithContext(closeContext context.Context) error {
    return errors.Join(instance.notice.CloseWithContext(closeContext), instance.welcome.CloseWithContext(closeContext))
}

var errOutboxTransportPublishesOnly = errors.New("the outbox transport only publishes")

func productDeletionNotice(storeSource func(runtimeInstance melodycontainercontract.Runtime) (*outbox.Store, error)) persistence.ProductDeletionNotice {
    return func(runtimeInstance melodycontainercontract.Runtime) (persistence.ProductDeletionNoticeWriter, error) {
        store, storeErr := storeSource(runtimeInstance)
        if nil != storeErr {
            return nil, storeErr
        }

        return productDeletionNoticeWriter(store), nil
    }
}

func productDeletionNoticeWriter(store *outbox.Store) persistence.ProductDeletionNoticeWriter {
    return func(unitRuntime melodycontainercontract.Runtime, executor bun.IDB, productId string, productName string) error {
        return store.Enqueue(unitRuntime, executor, message.OutboxNotice{Reference: productId, Text: "the product " + productName + " was deleted"}, outboxEnqueueOptions(unitRuntime))
    }
}

func accountWelcomeNotice(storeSource func(runtimeInstance melodycontainercontract.Runtime) (*outbox.Store, error)) persistence.AccountWelcomeNotice {
    return func(runtimeInstance melodycontainercontract.Runtime) (persistence.AccountWelcomeNoticeWriter, error) {
        store, storeErr := storeSource(runtimeInstance)
        if nil != storeErr {
            return nil, storeErr
        }

        return accountWelcomeNoticeWriter(store), nil
    }
}

func accountWelcomeNoticeWriter(store *outbox.Store) persistence.AccountWelcomeNoticeWriter {
    return func(unitRuntime melodycontainercontract.Runtime, executor bun.IDB, userId string) error {
        return store.Enqueue(unitRuntime, executor, message.WelcomeEmail{UserId: userId}, outboxEnqueueOptions(unitRuntime))
    }
}

func outboxEnqueueOptions(unitRuntime melodycontainercontract.Runtime) outbox.EnqueueOptions {
    options := outbox.EnqueueOptions{}
    if requestContext, requestContextErr := melodyhttp.RequestContextFromRuntime(unitRuntime); nil == requestContextErr && "" != requestContext.RequestId() {
        options.Headers = map[string]string{outboxHeaderRequestId: requestContext.RequestId()}
    }

    return options
}

func outboxStoreFromRuntime(runtimeInstance melodycontainercontract.Runtime) (*outbox.Store, error) {
    return melodyruntime.FromRuntime[*outbox.Store](runtimeInstance, outbox.ServiceStore)
}

type outboxNoticeCodec struct{}

func (instance *outboxNoticeCodec) Encode(messageInstance any) (string, []byte, error) {
    typeName := ""
    switch messageInstance.(type) {
    case message.OutboxNotice:
        typeName = outboxNoticeType
    case message.WelcomeEmail:
        typeName = messageBusWelcomeType
    default:
        return "", nil, exception.NewError("outbox notice codec: unexpected message type", nil, nil)
    }

    payload, marshalErr := json.Marshal(messageInstance)
    if nil != marshalErr {
        return "", nil, marshalErr
    }

    return typeName, payload, nil
}

/* each kind is read by its exact keys, as every other reader of the row would match them */
func (instance *outboxNoticeCodec) Decode(typeName string, payload []byte) (any, error) {
    switch typeName {
    case outboxNoticeType:
        var notice message.OutboxNotice
        if unmarshalErr := melodyserializer.DecodeExactJson(payload, &notice); nil != unmarshalErr {
            return nil, unmarshalErr
        }

        return notice, nil
    case messageBusWelcomeType:
        var welcome message.WelcomeEmail
        if unmarshalErr := melodyserializer.DecodeExactJson(payload, &welcome); nil != unmarshalErr {
            return nil, unmarshalErr
        }

        return welcome, nil
    }

    return nil, exception.NewError("outbox notice codec: unknown type", map[string]any{"type": typeName}, nil)
}
