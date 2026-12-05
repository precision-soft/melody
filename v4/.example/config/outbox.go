package config

import (
    "encoding/json"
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
        Relay:            instance.outboxRelayFactory,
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
        BatchSize:  bound.Of(50),
        Locker:     locker,
        LockTtl:    bound.Of(outboxRelayLockTtl),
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

    registry := amqp.NewMessageRegistry()
    amqp.RegisterMessage[message.OutboxNotice](registry, outboxNoticeType)

    return amqp.NewTransport(outboxNoticeQueue, registry, amqp.FromDialer(instance.amqpProvider().Dialer(dsn)), amqp.TransportConfig{}), nil
}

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
        options := outbox.EnqueueOptions{}
        if requestContext, requestContextErr := melodyhttp.RequestContextFromRuntime(unitRuntime); nil == requestContextErr && "" != requestContext.RequestId() {
            options.Headers = map[string]string{outboxHeaderRequestId: requestContext.RequestId()}
        }

        return store.Enqueue(unitRuntime.Context(), executor, message.OutboxNotice{Reference: productId, Text: "the product " + productName + " was deleted"}, options)
    }
}

func outboxStoreFromRuntime(runtimeInstance melodycontainercontract.Runtime) (*outbox.Store, error) {
    return melodyruntime.FromRuntime[*outbox.Store](runtimeInstance, outbox.ServiceStore)
}

type outboxNoticeCodec struct{}

func (instance *outboxNoticeCodec) Encode(messageInstance any) (string, []byte, error) {
    notice, isNotice := messageInstance.(message.OutboxNotice)
    if false == isNotice {
        return "", nil, exception.NewError("outbox notice codec: unexpected message type", nil, nil)
    }

    payload, marshalErr := json.Marshal(notice)
    if nil != marshalErr {
        return "", nil, marshalErr
    }

    return outboxNoticeType, payload, nil
}

func (instance *outboxNoticeCodec) Decode(typeName string, payload []byte) (any, error) {
    if outboxNoticeType != typeName {
        return nil, exception.NewError("outbox notice codec: unknown type", map[string]any{"type": typeName}, nil)
    }

    /* read by its exact keys, as every other reader of the row would match them */
    var notice message.OutboxNotice
    if unmarshalErr := melodyserializer.DecodeExactJson(payload, &notice); nil != unmarshalErr {
        return nil, unmarshalErr
    }

    return notice, nil
}
