package amqp

import (
    "context"
    "crypto/rand"
    "encoding/hex"
    "errors"
    "fmt"
    "sync"
    "time"

    "github.com/precision-soft/melody/v4/bound"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
    melodyhttp "github.com/precision-soft/melody/v4/http"
    "github.com/precision-soft/melody/v4/logging"
    loggingcontract "github.com/precision-soft/melody/v4/logging/contract"
    melodyserializer "github.com/precision-soft/melody/v4/serializer"
    serializercontract "github.com/precision-soft/melody/v4/serializer/contract"
    amqp091 "github.com/rabbitmq/amqp091-go"
)

const serverSentEventBackplaneExchangeSuffix = "sse"

/* the amqp client discards the publish context, so the call timeout bounds the round trip */
var serverSentEventBackplaneCallTimeoutRule = bound.Rule[time.Duration]{
    Name:    "ServerSentEventBackplaneConfig.CallTimeout",
    Default: time.Second,
    Minimum: bound.TimeoutMinimum,
}

var serverSentEventBackplaneDialTimeoutRule = bound.Rule[time.Duration]{
    Name:    "ServerSentEventBackplaneConfig.DialTimeout",
    Default: 30 * time.Second,
    Minimum: bound.TimeoutMinimum,
}

var serverSentEventBackplaneCloseTimeoutRule = bound.Rule[time.Duration]{
    Name:    "ServerSentEventBackplaneConfig.CloseTimeout",
    Default: closeJoinTimeout,
    Minimum: bound.TimeoutMinimum,
}

/* a plain sentinel: a shared *exception.Error would carry its logged mark process-wide */
var errServerSentEventBackplaneConnectionGone = errors.New("amqp sse backplane connection is closed and no dialer is configured")

/* never retried: a retry after a timed-out write would first close the channel that write still holds */
var errServerSentEventBackplanePublishTimedOut = errors.New("amqp sse backplane publish did not return within the call timeout")

/* errServerSentEventBackplaneDialFailed marks a publish refused by a failed dial: a retry would only dial again */
var errServerSentEventBackplaneDialFailed = errors.New("amqp sse backplane dial failed")

/* the caller's context ended before the socket was touched: the channel is kept, nothing retried */
var errServerSentEventBackplanePublishCallerDone = errors.New("amqp sse backplane publish was abandoned by the caller's context")

type ServerSentEventBackplane struct {
    connection *amqp091.Connection
    dialer     Dialer
    shared     *SharedConnection
    /* names a dial refusal the first dial or a reconnect */
    connectedOnce           bool
    hub                     *melodyhttp.ServerSentEventHub
    exchange                string
    origin                  string
    logger                  loggingcontract.Logger
    supportedFormatVersions []serializercontract.FormatVersion
    reconnect               bound.ResolvedBackoff
    callTimeout             time.Duration
    dialTimeout             time.Duration

    mutex          sync.Mutex
    publishChannel *amqp091.Channel
    /* the connection publishChannel rides, so an abandon cuts the one the wedged write is on */
    publishConnection *amqp091.Connection
    consumeChannel    *amqp091.Channel
    closing           bool
    pendingDial       *serverSentEventBackplaneDial
    ownsConnection    bool
    /* wedged is guarded by mutex, beside closing and connection */
    publishHalf

    ctx    context.Context
    cancel context.CancelFunc
    wait   sync.WaitGroup

    channelOpens channelOpenGate

    /* the listener dials before any runtime reaches it */
    plaintextDial dialJournalHolder
}

/* ServerSentEventBackplaneConfig declares the backplane; its fields and defaults are in the README. */
type ServerSentEventBackplaneConfig struct {
    Exchange string
    Logger   loggingcontract.Logger
    /* Reconnect is the re-subscribe backoff, each field left out inherited from the provider that built the backplane, or the package default. */
    Reconnect ReconnectConfig
    /* CallTimeout bounds the wait for a turn and the write of one Publish, 1s by default. */
    CallTimeout bound.Duration
    /* DialTimeout bounds one dial of a FromDialer source and its handshake, 30s by default, at least 1ms, unlimited refused. */
    DialTimeout bound.Duration
    /* CloseTimeout bounds each stretch of CloseWithContext that cannot observe its signal. */
    CloseTimeout bound.Duration
    /* SupportedFormatVersions is the application's Kernel().SupportedFormatVersions(), the versions read from other instances. */
    SupportedFormatVersions []serializercontract.FormatVersion
}

func newServerSentEventBackplane(hub *melodyhttp.ServerSentEventHub, source ConnectionSource, config ServerSentEventBackplaneConfig, parent componentParent) *ServerSentEventBackplane {
    if nil == hub {
        exception.Panic(exception.NewError("amqp sse backplane hub is nil", exceptioncontract.Context{"argument": "hub"}, nil))
    }

    refuseEmptySource(source, "amqp sse backplane connection source is empty")

    exchange := config.Exchange
    if "" == exchange {
        exchange = parent.namespace + "." + serverSentEventBackplaneExchangeSuffix
    }

    reconnect, reconnectErr := resolveReconnectOver(parent.reconnect, config.Reconnect)
    if nil != reconnectErr {
        exception.Panic(exception.FromError(reconnectErr))
    }

    callTimeout, callTimeoutErr := bound.Resolve(config.CallTimeout, serverSentEventBackplaneCallTimeoutRule)
    if nil != callTimeoutErr {
        exception.Panic(exception.FromError(callTimeoutErr))
    }

    dialTimeout, dialTimeoutErr := bound.Resolve(config.DialTimeout, serverSentEventBackplaneDialTimeoutRule)
    if nil != dialTimeoutErr {
        exception.Panic(exception.FromError(dialTimeoutErr))
    }

    closeTimeout, closeTimeoutErr := resolveInheritedDuration(config.CloseTimeout, parent.closeTimeout, serverSentEventBackplaneCloseTimeoutRule)
    if nil != closeTimeoutErr {
        exception.Panic(exception.FromError(closeTimeoutErr))
    }

    logger, loggerErr := logging.ResolveOptionalLogger(config.Logger, "amqp server sent event backplane", "ServerSentEventBackplaneConfig.Logger")
    if nil != loggerErr {
        exception.Panic(exception.FromError(loggerErr))
    }

    supportedFormatVersions, supportedFormatVersionsErr := melodyserializer.ResolveSupportedFormatVersions(config.SupportedFormatVersions, "ServerSentEventBackplaneConfig.SupportedFormatVersions")
    if nil != supportedFormatVersionsErr {
        exception.Panic(exception.FromError(supportedFormatVersionsErr))
    }

    ctx, cancel := context.WithCancel(context.Background())

    backplane := &ServerSentEventBackplane{
        connection:              source.connection.Raw(),
        dialer:                  source.dialer,
        shared:                  source.shared,
        connectedOnce:           nil != source.connection,
        hub:                     hub,
        exchange:                exchange,
        origin:                  newServerSentEventBackplaneOrigin(),
        logger:                  logger,
        supportedFormatVersions: supportedFormatVersions,
        reconnect:               reconnect,
        callTimeout:             callTimeout.Value,
        dialTimeout:             dialTimeout.Value,
        publishHalf:             publishHalf{joinBound: closeTimeout},
        ctx:                     ctx,
        cancel:                  cancel,
    }

    backplane.plaintextDial.journal.Store(&plaintextJournal{logger: logger})

    hub.SetBackplane(backplane)

    backplane.wait.Add(1)
    go backplane.listen()

    return backplane
}

/* Publish is best-effort: the channel runs without confirms, so an event the broker discards after accepting the frame is lost with no error; a timed-out write is not retried. */
func (instance *ServerSentEventBackplane) Publish(runtimeInstance containercontract.Runtime, topic string, event melodyhttp.ServerSentEvent) error {
    if refusal := containercontract.RefuseNilRuntime(runtimeInstance, "amqp.ServerSentEventBackplane.Publish"); nil != refusal {
        return refusal
    }

    callerContext := runtimeInstance.Context()
    if nil != callerContext.Err() {
        return refuseServerSentEventPublishForDoneContext(callerContext, topic)
    }

    payload, marshalErr := melodyhttp.EncodeServerSentEventBackplaneMessage(melodyhttp.ServerSentEventBackplaneMessage{Origin: instance.origin, Topic: topic, Event: event})
    if nil != marshalErr {
        return exception.NewError("amqp sse backplane could not encode the event", map[string]any{"topic": topic}, marshalErr)
    }

    usedChannel, publishErr := instance.publishOnce(callerContext, payload)
    if nil != publishErr {
        if true == instance.refusalKeepsTheChannel(publishErr) {
            return exception.NewError("amqp sse backplane publish failed", map[string]any{"topic": topic}, publishErr)
        }

        instance.resetPublishChannel(usedChannel)

        if nil != callerContext.Err() {
            return refuseServerSentEventPublishForDoneContext(callerContext, topic)
        }

        retryChannel, retryErr := instance.publishOnce(callerContext, payload)
        if nil != retryErr {
            if false == instance.refusalKeepsTheChannel(retryErr) {
                instance.resetPublishChannel(retryChannel)
            }

            return exception.NewError("amqp sse backplane publish failed", map[string]any{"topic": topic}, retryErr)
        }
    }

    return nil
}

func refuseServerSentEventPublishForDoneContext(callerContext context.Context, topic string) error {
    return exception.NewError("sse backplane publish refused: the caller's context is done", map[string]any{"topic": topic}, context.Cause(callerContext))
}

/* closing it would join the timed-out write still holding it */
func (instance *ServerSentEventBackplane) refusalKeepsTheChannel(publishErr error) bool {
    if true == instance.isClosing() {
        return true
    }

    return exception.ChainIs(publishErr, errServerSentEventBackplanePublishTimedOut) || exception.ChainIs(publishErr, errServerSentEventBackplanePublishCallerDone) || exception.ChainIs(publishErr, errChannelOpenTimedOut) || exception.ChainIs(publishErr, ErrChannelOpenPending) || exception.ChainIs(publishErr, errServerSentEventBackplaneDialFailed)
}

/* CloseWithContext bounds every stretch, since no amqp client call observes a context: the publish join by the call timeout, the owned connection's and the channels' closes by the close timeout, each within the caller's deadline. */
func (instance *ServerSentEventBackplane) CloseWithContext(closeContext context.Context) error {
    if nil == closeContext {
        closeContext = context.Background()
    }

    var closeErrs []error

    /* under the same deadline, so a broadcast the hub cannot end does not hold the close */
    if clearErr := instance.hub.ClearBackplaneIfCurrent(closeContext, instance); nil != clearErr {
        closeErrs = append(closeErrs, clearErr)
    }

    instance.mutex.Lock()
    instance.closing = true
    consumeChannel := instance.consumeChannel
    publishChannel := instance.publishChannel
    publishConnection := instance.publishConnection
    instance.consumeChannel = nil
    instance.publishChannel = nil
    instance.publishConnection = nil
    ownsConnection := instance.ownsConnection
    connection := instance.connection
    instance.mutex.Unlock()

    instance.cancel()

    join := instance.joinPublishWithin(closeContext, instance.callTimeout)
    if true == join.joined {
        defer instance.publishMutex.Unlock()
    }

    /* first: after the connection shut down a channel close answers without touching the socket */
    connectionCloseReturned := true

    if true == ownsConnection && nil != connection {
        connectionCloseErr, reported, returned := instance.closeOwnedConnectionWithin(closeContext, instance.joinBound, join, connection)
        if true == reported {
            closeErrs = append(closeErrs, connectionCloseErr)
        }

        connectionCloseReturned = returned
    }

    switch {
    case nil != instance.shared && true == join.wedgedWrite():
        closeErrs = append(closeErrs, instance.shared.cutBehindWedgedWrite(closeContext, instance.joinBound, publishConnection))
    case false == ownsConnection && true == join.wedgedWrite():
        /* a caller-owned wedged connection cannot be cut here; its channels die with it */
        closeErrs = append(closeErrs, exception.NewError(
            "amqp sse backplane close left a publish write blocked on a caller-owned connection; the channels were not closed and end with that connection",
            map[string]any{"exchange": instance.exchange},
            nil,
        ))
    case true == ownsConnection && nil == connection && true == join.wedgedWrite():
        /* already cut; the pending write ends when the operating system fails it */
        closeErrs = append(closeErrs, exception.NewError(
            "amqp sse backplane close left a publish write blocked on the owned connection, already cut; it ends when that write returns",
            map[string]any{"exchange": instance.exchange},
            nil,
        ))
    case false == connectionCloseReturned:
        /* a channel close would queue behind the same send lock */
    default:
        /* under a resource alarm the broker answers a channel close as late as a publish */
        closeErrs = append(closeErrs, closeChannelsWithin(teardownStretchWithin(closeContext, instance.joinBound), consumeChannel, publishChannel)...)
    }

    /* subscribe's RPCs observe no context, so a wedged broker would otherwise hold teardown */
    joined := make(chan struct{})
    go func() {
        instance.wait.Wait()

        close(joined)
    }()

    timer := time.NewTimer(teardownStretchWithin(closeContext, instance.joinBound))
    defer timer.Stop()

    select {
    case <-joined:
    case <-timer.C:
        /* the listen goroutine ends when its RPC does */
    }

    return errors.Join(closeErrs...)
}

/* a queued broadcast is the ordinary state of a busy fan-out, not a blocked write */
func (instance *ServerSentEventBackplane) publishOnce(callerContext context.Context, payload []byte) (*amqp091.Channel, error) {
    waitContext, cancelWait := context.WithTimeoutCause(callerContext, instance.callTimeout, errServerSentEventBackplanePublishTimedOut)
    channel, channelConnection, channelErr := instance.ensurePublishChannel(waitContext)
    cancelWait()
    if nil != channelErr {
        return nil, channelErr
    }

    budget := instance.callTimeout
    outcome := make(chan error, 1)
    attempt := instance.beginPublish(budget)

    var publishErr error

    attempt.run(
        func() {
            publishErr = channel.PublishWithContext(instance.ctx, instance.exchange, "", false, false, amqp091.Publishing{
                ContentType: "application/json",
                Body:        payload,
            })
        },
        func() {
            outcome <- publishErr
        },
    )

    /* abandoning a begun write on the caller's word would cut the connection it holds */
    turnContext, cancelTurn := context.WithCancel(callerContext)
    defer cancelTurn()

    stopCancelOnClose := context.AfterFunc(instance.ctx, cancelTurn)
    defer stopCancelOnClose()

    if true == attempt.awaitTurn(turnContext) {
        if nil != callerContext.Err() && nil == instance.ctx.Err() {
            return channel, exception.NewError(
                "amqp sse backplane publish refused: the caller's context ended before its turn",
                map[string]any{"exchange": instance.exchange},
                errors.Join(errServerSentEventBackplanePublishCallerDone, context.Cause(callerContext)),
            )
        }

        if nil != instance.ctx.Err() {
            return channel, exception.NewError("amqp sse backplane is closing", map[string]any{"exchange": instance.exchange}, nil)
        }

        /* only the wait for a turn ran out: the backplane is not wedged */
        return channel, exception.NewError(
            "amqp sse backplane publish did not reach the socket within the call timeout while earlier broadcasts still held it",
            map[string]any{"exchange": instance.exchange, "callTimeout": budget.String()},
            errServerSentEventBackplanePublishTimedOut,
        )
    }

    if true == attempt.awaitWrite() {
        return channel, <-outcome
    }

    return channel, instance.resolveExpiredWrite(channelConnection, attempt.written, outcome)
}

/* a door so a test can hand it the same-instant state */
func (instance *ServerSentEventBackplane) resolveExpiredWrite(channelConnection *amqp091.Connection, written <-chan struct{}, outcome <-chan error) error {
    if true == writeReturned(written) {
        return <-outcome
    }

    return instance.abandonWedgedPublish(channelConnection, written)
}

/* a caller-owned connection marked wedged refuses every publish until the write returns */
func (instance *ServerSentEventBackplane) abandonWedgedPublish(channelConnection *amqp091.Connection, written <-chan struct{}) error {
    verdict := instance.abandonWedgedWrite(
        &instance.mutex,
        func() publishOwnerState {
            return publishOwnerState{closing: instance.closing, ownsConnection: instance.ownsConnection || nil != instance.shared, connection: instance.connection}
        },
        func() {
            instance.shared.letGo(instance.connection)

            /* closing the channels would park on the mutex the wedged write holds */
            instance.connection = nil
            instance.publishChannel = nil
            instance.publishConnection = nil
            instance.consumeChannel = nil
        },
        channelConnection,
        written,
    )

    errorContext := map[string]any{"exchange": instance.exchange, "callTimeout": instance.callTimeout.String()}
    if nil != instance.shared {
        errorContext["connection"] = "shared"
    }

    switch verdict {
    case wedgedWriteWhileClosing:
        return exception.NewError(
            "amqp sse backplane publish did not return within the call timeout while the backplane was closing",
            errorContext,
            errServerSentEventBackplanePublishTimedOut,
        )
    case wedgedWriteCut:
        return exception.NewError(
            "amqp sse backplane publish did not return within the call timeout; the owned connection the write rode was torn down and is redialed on the next publish",
            errorContext,
            errServerSentEventBackplanePublishTimedOut,
        )
    case wedgedWriteCutUnfreed:
        return exception.NewError(
            "amqp sse backplane publish did not return within the call timeout; the owned connection the write rides is being torn down but the write has not returned, publishes are refused until it does",
            errorContext,
            errServerSentEventBackplanePublishTimedOut,
        )
    }

    return exception.NewError(
        "amqp sse backplane publish did not return within the call timeout on a caller-owned connection; publishes are refused until that write returns",
        errorContext,
        errServerSentEventBackplanePublishTimedOut,
    )
}

func (instance *ServerSentEventBackplane) listen() {
    defer instance.wait.Done()

    attempts := newReconnectAttempts(instance.reconnect)

    for {
        if nil != instance.ctx.Err() || true == instance.isClosing() {
            return
        }

        deliveries, subscribeErr := instance.subscribe()
        if nil != subscribeErr {
            /* without a dialer re-subscribing never recovers */
            if true == exception.ChainIs(subscribeErr, errServerSentEventBackplaneConnectionGone) {
                reason := "connection lost and no dialer is configured"
                if nil != instance.shared {
                    reason = "shared connection is closed"
                }

                instance.logError("amqp sse backplane "+reason+", stopping: this node permanently stops receiving remote server-sent events", subscribeErr)

                return
            }

            instance.logError("amqp sse backplane subscribe failed, backing off", subscribeErr)

            if false == instance.sleep(attempts.afterFailure()) {
                return
            }

            continue
        }

        startedAt := time.Now()
        instance.forward(deliveries)

        /* the exclusive queue went with the channel, so every broadcast until the re-subscription is lost */
        if nil == instance.ctx.Err() && false == instance.isClosing() {
            instance.logError("amqp sse backplane deliveries closed, re-subscribing: remote server-sent events published until the re-subscription are lost", exception.NewError("amqp sse backplane deliveries closed", map[string]any{"exchange": instance.exchange}, nil))
        }

        wait, waits := attempts.afterSubscription(time.Since(startedAt))
        if true == waits && false == instance.sleep(wait) {
            return
        }
    }
}

func (instance *ServerSentEventBackplane) forward(deliveries <-chan amqp091.Delivery) {
    for {
        select {
        case <-instance.ctx.Done():
            return
        case delivery, open := <-deliveries:
            if false == open {
                return
            }

            instance.handle(delivery.Body)
        }
    }
}

func (instance *ServerSentEventBackplane) handle(body []byte) {
    /* the decoding journals a refused version through the same logger */
    defer containLoggerPanic("amqp sse backplane")

    wire, unmarshalErr := melodyhttp.DecodeServerSentEventBackplaneMessage(body, instance.supportedFormatVersions, instance.logger)
    if nil != unmarshalErr {
        /* the decoding journals a refused version at most once a minute */
        if true == errors.Is(unmarshalErr, serializercontract.ErrFormatVersionRefused) {
            return
        }

        instance.logError("amqp sse backplane could not decode an event", unmarshalErr)

        return
    }

    if wire.Origin == instance.origin {
        return
    }

    instance.hub.DeliverLocal(wire.Topic, wire.Event)
}

func (instance *ServerSentEventBackplane) subscribe() (<-chan amqp091.Delivery, error) {
    connection, connectErr := instance.liveConnection(instance.ctx)
    if nil != connectErr {
        return nil, connectErr
    }

    var deliveries <-chan amqp091.Delivery
    channel, channelErr := instance.openChannelWithin(instance.ctx, connection, func(channel *amqp091.Channel) error {
        if declareErr := instance.declareExchange(channel); nil != declareErr {
            return declareErr
        }

        queue, queueErr := channel.QueueDeclare("", false, true, true, false, nil)
        if nil != queueErr {
            return exception.NewError("amqp sse backplane queue declare failed", nil, queueErr)
        }

        if bindErr := channel.QueueBind(queue.Name, "", instance.exchange, false, nil); nil != bindErr {
            return exception.NewError("amqp sse backplane queue bind failed", nil, bindErr)
        }

        consumed, consumeErr := channel.Consume(queue.Name, "", true, true, false, false, nil)
        if nil != consumeErr {
            return exception.NewError("amqp sse backplane consume failed", nil, consumeErr)
        }

        deliveries = consumed

        return nil
    })
    if nil != channelErr {
        return nil, channelErr
    }

    instance.mutex.Lock()
    if true == instance.closing {
        instance.mutex.Unlock()
        _ = closeChannelsWithin(instance.callTimeout, channel)

        return nil, exception.NewError("amqp sse backplane is closing", nil, nil)
    }
    replaced := instance.consumeChannel
    instance.consumeChannel = channel
    instance.mutex.Unlock()

    /* off the mutex and under the join bound, as every close into the client */
    _ = closeChannelsWithin(instance.joinBound, replaced)

    return deliveries, nil
}

func (instance *ServerSentEventBackplane) ensurePublishChannel(waitContext context.Context) (*amqp091.Channel, *amqp091.Connection, error) {
    instance.mutex.Lock()
    closing := instance.closing
    wedged := instance.wedged
    existing := instance.publishChannel
    existingConnection := instance.publishConnection
    instance.mutex.Unlock()

    if true == closing {
        return nil, nil, exception.NewError("amqp sse backplane is closing", nil, nil)
    }

    if true == wedged {
        return nil, nil, exception.NewError(
            "amqp sse backplane publish is refused: an earlier write is still blocked on this connection",
            map[string]any{"exchange": instance.exchange},
            errServerSentEventBackplanePublishTimedOut,
        )
    }

    if nil != existing && false == existing.IsClosed() && true == instance.rides(existingConnection) {
        return existing, existingConnection, nil
    }

    connection, connectErr := instance.liveConnection(waitContext)
    if nil != connectErr {
        return nil, nil, connectErr
    }

    channel, channelErr := instance.openChannelWithin(waitContext, connection, instance.declareExchange)
    if nil != channelErr {
        return nil, nil, channelErr
    }

    instance.mutex.Lock()

    if true == instance.closing {
        instance.mutex.Unlock()
        _ = closeChannelsWithin(instance.callTimeout, channel)

        return nil, nil, exception.NewError("amqp sse backplane is closing", nil, nil)
    }

    if nil != instance.publishChannel && false == instance.publishChannel.IsClosed() && true == instance.rides(instance.publishConnection) {
        cached := instance.publishChannel
        cachedConnection := instance.publishConnection
        instance.mutex.Unlock()

        _ = closeChannelsWithin(instance.callTimeout, channel)

        return cached, cachedConnection, nil
    }

    instance.publishChannel = channel
    instance.publishConnection = connection
    instance.mutex.Unlock()

    return channel, connection, nil
}

/* rides answers whether a cached channel's connection may take another write; only a neighbour's cut of a shared connection ends one before the client closes the channel */
func (instance *ServerSentEventBackplane) rides(connection *amqp091.Connection) bool {
    return nil == instance.shared || true == instance.shared.carries(connection)
}

/* the client's channel calls take no context */
func (instance *ServerSentEventBackplane) openChannelWithin(ctx context.Context, connection *amqp091.Connection, setup func(*amqp091.Channel) error) (*amqp091.Channel, error) {
    channel, verdict, openErr := instance.channelOpens.openWithin(ctx, instance.callTimeout, connection, func() (*amqp091.Channel, error) {
        return openReadiedChannel(connection, setup, func(channelErr error) error {
            return exception.NewError("amqp sse backplane channel open failed", nil, channelErr)
        })
    })

    switch verdict {
    case channelOpenRefused:
        return nil, exception.NewError("amqp sse backplane channel open is refused: an earlier open on this connection is still unanswered", map[string]any{"exchange": instance.exchange}, ErrChannelOpenPending)
    case channelOpenTimedOut:
        return nil, exception.NewError("amqp sse backplane channel open was not answered within the call timeout", map[string]any{"exchange": instance.exchange, "callTimeout": instance.callTimeout.String()}, errChannelOpenTimedOut)
    case channelOpenLeft:
        return nil, exception.NewError("amqp sse backplane channel open was left by its context", map[string]any{"exchange": instance.exchange}, openErr)
    }

    return channel, openErr
}

func (instance *ServerSentEventBackplane) declareExchange(channel *amqp091.Channel) error {
    if declareErr := channel.ExchangeDeclare(instance.exchange, "fanout", false, false, false, false, nil); nil != declareErr {
        return exception.NewError("amqp sse backplane exchange declare failed", map[string]any{"exchange": instance.exchange}, declareErr)
    }

    return nil
}

/* an application's dialer may honour only its context, so the dial timeout ends that context */
func (instance *ServerSentEventBackplane) dialWithContext() (*amqp091.Connection, error) {
    dialContext, cancelDial := context.WithTimeout(instance.ctx, instance.dialTimeout)
    defer cancelDial()

    outcome := make(chan dialOutcome, 1)
    go func() {
        outcome <- runDialer(instance.plaintextDial.dialContext(dialContext), instance.dialer, "amqp sse backplane dialer panicked", map[string]any{"exchange": instance.exchange})
    }()

    return instance.awaitDial(dialContext, outcome)
}

/* a select between two ready cases picks at random: a dial answered as its bound ends is still taken */
func (instance *ServerSentEventBackplane) awaitDial(dialContext context.Context, outcome chan dialOutcome) (*amqp091.Connection, error) {
    var result dialOutcome

    select {
    case result = <-outcome:
    case <-dialContext.Done():
        taken := false
        if nil == instance.ctx.Err() {
            select {
            case result = <-outcome:
                taken = true
            default:
            }
        }

        if false == taken {
            if nil == instance.shared {
                /* a late dial is closed by the drain goroutine under its own close timeout */
                drainAbandonedDial(outcome, instance.joinBound)
            }

            if nil == instance.ctx.Err() {
                return nil, instance.dialBoundEnded(dialContext.Err())
            }

            return nil, exception.NewError("amqp sse backplane dial canceled", nil, instance.ctx.Err())
        }
    }

    if nil != result.err && nil == instance.ctx.Err() && nil != dialContext.Err() {
        return nil, instance.dialBoundEnded(result.err)
    }

    return result.connection, result.err
}

func (instance *ServerSentEventBackplane) dialBoundEnded(cause error) error {
    return exception.NewError("amqp sse backplane dial timed out", map[string]any{"bound": serverSentEventBackplaneDialTimeoutRule.Name, "exchange": instance.exchange}, cause)
}

func (instance *ServerSentEventBackplane) liveConnection(waitContext context.Context) (*amqp091.Connection, error) {
    instance.mutex.Lock()

    if true == instance.closing {
        instance.mutex.Unlock()

        return nil, exception.NewError("amqp sse backplane is closing", nil, nil)
    }

    existing := instance.connection
    if true == instance.shared.carries(existing) {
        instance.mutex.Unlock()

        return existing, nil
    }

    if nil != instance.shared && true == instance.shared.isClosed() {
        instance.mutex.Unlock()

        return nil, exception.NewError(
            "amqp sse backplane shared connection is closed",
            map[string]any{"exchange": instance.exchange},
            errServerSentEventBackplaneConnectionGone,
        )
    }

    if nil == instance.dialer {
        instance.mutex.Unlock()

        return nil, exception.NewError(
            "amqp sse backplane connection is closed and no dialer is configured",
            map[string]any{"exchange": instance.exchange},
            errServerSentEventBackplaneConnectionGone,
        )
    }

    /* the dial runs on its own goroutine, bounded by its own timeout, and every caller, the one that started it included, waits for it only as long as its waitContext, so a publish is never held by a dial */
    dial := instance.pendingDial
    if nil == dial {
        dial = &serverSentEventBackplaneDial{done: make(chan struct{})}
        instance.pendingDial = dial

        go instance.runDial(dial)
    }
    instance.mutex.Unlock()

    select {
    case <-dial.done:
        if nil != dial.err {
            return nil, dial.err
        }

        return instance.liveConnection(waitContext)
    case <-instance.ctx.Done():
        return nil, exception.NewError("amqp sse backplane dial canceled", nil, instance.ctx.Err())
    case <-waitContext.Done():
        cause := context.Cause(waitContext)
        if false == errors.Is(cause, errServerSentEventBackplanePublishTimedOut) {
            cause = errors.Join(errServerSentEventBackplanePublishCallerDone, cause)
        }

        return nil, exception.NewError("amqp sse backplane dial in progress left before its outcome", map[string]any{"exchange": instance.exchange}, cause)
    }
}

/* serverSentEventBackplaneDial is one dial in flight: done closes once err holds its outcome and a won connection is installed */
type serverSentEventBackplaneDial struct {
    done chan struct{}
    err  error
}

/* serverSentEventBackplaneDialFailure carries a dial's own failure as it is, and is errServerSentEventBackplaneDialFailed for the retry judgement */
type serverSentEventBackplaneDialFailure struct {
    cause error
}

func (instance serverSentEventBackplaneDialFailure) Error() string {
    return instance.cause.Error()
}

func (instance serverSentEventBackplaneDialFailure) Unwrap() error {
    return instance.cause
}

func (instance serverSentEventBackplaneDialFailure) Is(target error) bool {
    return errServerSentEventBackplaneDialFailed == target
}

func (instance *ServerSentEventBackplane) runDial(dial *serverSentEventBackplaneDial) {
    connection, dialErr := instance.dialWithContext()

    instance.mutex.Lock()
    defer func() {
        instance.pendingDial = nil
        close(dial.done)
        instance.mutex.Unlock()
    }()

    if nil != dialErr {
        attempt := instance.dialAttempt()
        dial.err = exception.NewError("amqp sse backplane "+attempt+" dial failed", map[string]any{"attempt": attempt}, serverSentEventBackplaneDialFailure{cause: dialErr})

        return
    }

    if true == instance.closing {
        if nil == instance.shared {
            /* a dial landing after CloseWithContext began belongs to nobody */
            closeAbandonedConnection(connection, time.Now().Add(instance.joinBound))
        }

        dial.err = exception.NewError("amqp sse backplane is closing", nil, nil)

        return
    }

    previousPublishChannel := instance.publishChannel
    previousConsumeChannel := instance.consumeChannel

    instance.connection = connection
    instance.connectedOnce = true
    instance.ownsConnection = nil == instance.shared
    instance.publishChannel = nil
    instance.publishConnection = nil
    instance.consumeChannel = nil

    /* a wedged write holds the publish channel's mutex */
    if nil != previousPublishChannel || nil != previousConsumeChannel {
        joinBound := instance.joinBound

        go func() {
            _ = closeChannelsWithin(joinBound, previousPublishChannel, previousConsumeChannel)
        }()
    }
}

/* only the channel the caller failed on is closed, so a healthy channel a concurrent publisher reopened is kept */
func (instance *ServerSentEventBackplane) resetPublishChannel(failed *amqp091.Channel) {
    instance.mutex.Lock()

    if nil == instance.publishChannel || nil == failed || instance.publishChannel != failed {
        instance.mutex.Unlock()

        return
    }

    detached := instance.publishChannel
    instance.publishChannel = nil
    instance.publishConnection = nil
    instance.mutex.Unlock()

    /* off the mutex, so a peer that stopped reading cannot park the publish path */
    _ = closeChannelsWithin(instance.joinBound, detached)
}

func (instance *ServerSentEventBackplane) isClosing() bool {
    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    return instance.closing
}

func (instance *ServerSentEventBackplane) sleep(backoff time.Duration) bool {
    timer := time.NewTimer(backoff)
    defer timer.Stop()

    select {
    case <-timer.C:
        return true
    case <-instance.ctx.Done():
        return false
    }
}

/* containLoggerPanic keeps a logger that panics from ending the process: the listener and the consumer have no caller to contain it */
func containLoggerPanic(owner string) {
    if recovered := recover(); nil != recovered {
        logging.EmergencyLogger().Error("the logger of the "+owner+" panicked", loggingcontract.Context{"panic": fmt.Sprint(recovered)})
    }
}

func (instance *ServerSentEventBackplane) logError(message string, err error) {
    defer containLoggerPanic("amqp sse backplane")

    instance.logger.Error(message, exception.LogContext(err, exception.LogContextOptions{}))
}

func newServerSentEventBackplaneOrigin() string {
    buffer := make([]byte, 16)

    if _, readErr := rand.Read(buffer); nil != readErr {
        exception.Panic(exception.NewError("could not generate a backplane origin", nil, readErr))
    }

    return hex.EncodeToString(buffer)
}

var _ melodyhttp.ServerSentEventBackplane = (*ServerSentEventBackplane)(nil)

func (instance *ServerSentEventBackplane) dialAttempt() string {
    if true == instance.connectedOnce {
        return "reconnect"
    }

    return "first"
}
