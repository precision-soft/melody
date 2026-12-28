package rueidis

import (
    "context"
    "crypto/rand"
    "encoding/hex"
    "errors"
    "fmt"
    "time"

    "github.com/precision-soft/melody/integrations/rueidis/v4/internal/callbound"
    "github.com/precision-soft/melody/v4/bound"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/exception"
    melodyhttp "github.com/precision-soft/melody/v4/http"
    "github.com/precision-soft/melody/v4/logging"
    loggingcontract "github.com/precision-soft/melody/v4/logging/contract"
    melodyserializer "github.com/precision-soft/melody/v4/serializer"
    serializercontract "github.com/precision-soft/melody/v4/serializer/contract"
    "github.com/redis/rueidis"
)

const serverSentEventBackplaneChannelSuffix = "sse"

const defaultServerSentEventBackplaneCallTimeout = time.Second

type ServerSentEventBackplane struct {
    connection              *Connection
    hub                     *melodyhttp.ServerSentEventHub
    channel                 string
    origin                  string
    logger                  loggingcontract.Logger
    supportedFormatVersions []serializercontract.FormatVersion
    reconnect               bound.ResolvedBackoff
    callTimeout             time.Duration

    ctx    context.Context
    cancel context.CancelFunc
    /* listenerDone is closed by the listener as it leaves, so a close reads its exit without a goroutine of its own */
    listenerDone chan struct{}
}

/* ServerSentEventBackplaneConfig declares the backplane; its zero value is the default backplane. A limit outside its rule is refused before the backplane is installed on the hub or its listener starts. */
type ServerSentEventBackplaneConfig struct {
    /* Channel is the pub/sub channel every instance shares, used verbatim: <namespace>:sse when empty, the connection's namespace. */
    Channel string

    /* Logger is the journal of subscription failures and reconnects; nil is the emergency logger, a typed nil is refused. */
    Logger loggingcontract.Logger

    /* Reconnect is the re-subscribe backoff. */
    Reconnect ReconnectConfig

    /* SupportedFormatVersions is the application's Kernel().SupportedFormatVersions(), the versions read from other instances. */
    SupportedFormatVersions []serializercontract.FormatVersion

    /* CallTimeout bounds one Publish round trip, so a broadcasting request, whose context typically carries no deadline, fails fast against an unresponsive store: 1s by default, at least 1ms, unlimited refused. */
    CallTimeout bound.Duration
}

var serverSentEventBackplaneCallTimeoutRule = callTimeoutRule("ServerSentEventBackplaneConfig.CallTimeout", defaultServerSentEventBackplaneCallTimeout)

/* NewServerSentEventBackplane resolves the configuration once, then installs the backplane on the hub and starts its listener; a nil client or hub, or a limit outside its rule, panics naming it and leaves the hub without a backplane. */
func NewServerSentEventBackplane(connection *Connection, hub *melodyhttp.ServerSentEventHub, config ServerSentEventBackplaneConfig) *ServerSentEventBackplane {
    refuseNilConnection(connection)

    if nil == hub {
        exception.Panic(exception.NewError("redis sse backplane hub is nil", nil, nil))
    }

    reconnect, reconnectErr := resolveReconnect(config.Reconnect)
    if nil != reconnectErr {
        exception.Panic(exception.FromError(reconnectErr))
    }

    callTimeout, callTimeoutErr := bound.Resolve(config.CallTimeout, serverSentEventBackplaneCallTimeoutRule)
    if nil != callTimeoutErr {
        exception.Panic(exception.FromError(callTimeoutErr))
    }

    channel := config.Channel
    if "" == channel {
        channel = connection.namespacedName(serverSentEventBackplaneChannelSuffix)
    }

    logger, loggerErr := logging.ResolveOptionalLogger(config.Logger, "rueidis server sent event backplane", "ServerSentEventBackplaneConfig.Logger")
    if nil != loggerErr {
        exception.Panic(exception.FromError(loggerErr))
    }

    supportedFormatVersions, supportedFormatVersionsErr := melodyserializer.ResolveSupportedFormatVersions(config.SupportedFormatVersions, "ServerSentEventBackplaneConfig.SupportedFormatVersions")
    if nil != supportedFormatVersionsErr {
        exception.Panic(exception.FromError(supportedFormatVersionsErr))
    }

    ctx, cancel := context.WithCancel(context.Background())

    backplane := &ServerSentEventBackplane{
        connection:              connection,
        hub:                     hub,
        channel:                 channel,
        origin:                  newBackplaneOrigin(),
        logger:                  logger,
        supportedFormatVersions: supportedFormatVersions,
        reconnect:               reconnect,
        callTimeout:             callTimeout.Value,
        ctx:                     ctx,
        cancel:                  cancel,
        listenerDone:            make(chan struct{}),
    }

    hub.SetBackplane(backplane)

    go backplane.listen()

    return backplane
}

/* Publish refuses a nil runtime and a done caller's context before the event is encoded; the round trip runs under the caller's context capped by the call timeout, and a CloseWithContext ends it too. */
func (instance *ServerSentEventBackplane) Publish(runtimeInstance containercontract.Runtime, topic string, event melodyhttp.ServerSentEvent) error {
    if refusal := containercontract.RefuseNilRuntime(runtimeInstance, "rueidis.ServerSentEventBackplane.Publish"); nil != refusal {
        return refusal
    }

    callerContext := runtimeInstance.Context()
    if nil != callerContext.Err() {
        return exception.NewError("sse backplane publish refused: the caller's context is done", map[string]any{"topic": topic}, context.Cause(callerContext))
    }

    payload, marshalErr := melodyhttp.EncodeServerSentEventBackplaneMessage(melodyhttp.ServerSentEventBackplaneMessage{Origin: instance.origin, Topic: topic, Event: event})
    if nil != marshalErr {
        return exception.NewError("redis sse backplane could not encode the event", map[string]any{"topic": topic}, marshalErr)
    }

    callContext, cancel := context.WithTimeout(callerContext, instance.callTimeout)
    defer cancel()

    stopCancelOnClose := context.AfterFunc(instance.ctx, cancel)
    defer stopCancelOnClose()

    client, clientErr := instance.connection.clientWithContext(callContext)
    if nil != clientErr {
        return exception.NewError("redis sse backplane publish failed", map[string]any{"topic": topic}, clientErr)
    }

    _, resultErr := callbound.Within(callContext, func() (struct{}, error) {
        return struct{}{}, client.Do(
            callContext,
            client.B().Publish().Channel(instance.channel).Message(string(payload)).Build(),
        ).Error()
    })
    if nil != resultErr {
        return exception.NewError("redis sse backplane publish failed", map[string]any{"topic": topic}, resultErr)
    }

    return nil
}

/* CloseWithContext clears this backplane from the hub and stops the listener under the deadline. */
func (instance *ServerSentEventBackplane) CloseWithContext(closeContext context.Context) error {
    if nil == closeContext {
        closeContext = context.Background()
    }

    var closeErrs []error

    if clearErr := instance.hub.ClearBackplaneIfCurrent(closeContext, instance); nil != clearErr {
        closeErrs = append(closeErrs, clearErr)
    }

    instance.cancel()

    select {
    case <-instance.listenerDone:
    case <-closeContext.Done():
        /* a listener that left in the same instant as the deadline is answered as gone, since a select between two ready channels picks at random */
        select {
        case <-instance.listenerDone:
        default:
            closeErrs = append(closeErrs, exception.NewError("redis sse backplane listener did not stop before the close deadline", nil, closeContext.Err()))
        }
    }

    return errors.Join(closeErrs...)
}

func (instance *ServerSentEventBackplane) listen() {
    defer close(instance.listenerDone)

    attempts := newReconnectAttempts(instance.reconnect)

    for {
        if nil != instance.ctx.Err() {
            return
        }

        /* a lazy connection dials here, under the backplane's own lifetime */
        client, dialErr := instance.connection.clientWithContext(instance.ctx)

        startedAt := time.Now()

        var receiveErr error
        if nil == dialErr {
            receiveErr = client.Receive(
                instance.ctx,
                client.B().Subscribe().Channel(instance.channel).Build(),
                instance.handle,
            )
        }

        if nil != instance.ctx.Err() {
            return
        }

        if nil != dialErr {
            instance.logError("redis sse backplane could not dial its connection, retrying", dialErr)
        }

        if nil != receiveErr {
            instance.logError("redis sse backplane subscription lost, resubscribing", receiveErr)
        }

        /* a failed dial counts as a subscription that never lived, so it waits out the reconnect schedule however long the dial took */
        subscriptionDuration := time.Duration(0)
        if nil == dialErr {
            subscriptionDuration = time.Since(startedAt)
        }

        wait, waits := attempts.afterSubscription(subscriptionDuration)
        if false == waits {
            continue
        }

        select {
        case <-time.After(wait):
        case <-instance.ctx.Done():
            return
        }
    }
}

func (instance *ServerSentEventBackplane) handle(message rueidis.PubSubMessage) {
    /* the decoding journals a refused version through the same logger */
    defer containLoggerPanic()

    wire, unmarshalErr := melodyhttp.DecodeServerSentEventBackplaneMessage([]byte(message.Message), instance.supportedFormatVersions, instance.logger)
    if nil != unmarshalErr {
        /* a refused version was journaled by the decoding, at most once a minute, so a peer of an unsupported major is not a line per event */
        if true == errors.Is(unmarshalErr, serializercontract.ErrFormatVersionRefused) {
            return
        }

        instance.logError("redis sse backplane could not decode an event", unmarshalErr)

        return
    }

    if wire.Origin == instance.origin {
        return
    }

    instance.hub.DeliverLocal(wire.Topic, wire.Event)
}

/* containLoggerPanic keeps a logger that panics from ending the process: the listener has no caller to contain it */
func containLoggerPanic() {
    if recovered := recover(); nil != recovered {
        logging.EmergencyLogger().Error("the logger of the redis sse backplane panicked", loggingcontract.Context{"panic": fmt.Sprint(recovered)})
    }
}

func (instance *ServerSentEventBackplane) logError(message string, err error) {
    defer containLoggerPanic()

    instance.logger.Error(message, exception.LogContext(err, exception.LogContextOptions{}))
}

func newBackplaneOrigin() string {
    buffer := make([]byte, 16)

    if _, readErr := rand.Read(buffer); nil != readErr {
        exception.Panic(exception.NewError("could not generate a backplane origin", nil, readErr))
    }

    return hex.EncodeToString(buffer)
}

var _ melodyhttp.ServerSentEventBackplane = (*ServerSentEventBackplane)(nil)
