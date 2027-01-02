package amqp

import (
    "context"
    "errors"
    "fmt"
    "math"
    "reflect"
    "slices"
    "sort"
    "strconv"
    "strings"
    "sync"
    "sync/atomic"
    "time"

    "github.com/precision-soft/melody/v4/bound"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
    "github.com/precision-soft/melody/v4/logging"
    melodymessagebus "github.com/precision-soft/melody/v4/messagebus"
    messagebuscontract "github.com/precision-soft/melody/v4/messagebus/contract"
    melodyserializer "github.com/precision-soft/melody/v4/serializer"
    serializercontract "github.com/precision-soft/melody/v4/serializer/contract"
    amqp091 "github.com/rabbitmq/amqp091-go"
)

/* ApplicationHeaderPrefix opens the AMQP header of every envelope header: "x-melody-header-<name>". */
const ApplicationHeaderPrefix = "x-melody-header-"

/* ConsumerTagPrefix opens the consumer tag of every broker consumer a Receive starts, numbered per transport. */
const ConsumerTagPrefix = "melody-amqp-consumer-"

/* HeaderNameMaximumLength is the longest envelope header name this transport writes: an amqp field-table key is a short string of at most 255 bytes, and the name rides behind ApplicationHeaderPrefix. */
const HeaderNameMaximumLength = 255 - len(ApplicationHeaderPrefix)

const transportHeadersField = "TransportConfig.Headers"

const sharedDelayQueuesField = "TransportConfig.SharedDelayQueues"

const (
    HeaderMessageType            = "x-message-type"
    HeaderRedeliveryCount        = "x-redelivery-count"
    HeaderDeadLetterAttemptCount = "x-dead-letter-attempt-count"
    /* HeaderOutageRetryCount and HeaderOutageRetrySince are written only on a message that met an infrastructure outage: the retries it had, and the time of the first in Unix milliseconds. */
    HeaderOutageRetryCount       = "x-outage-retry-count"
    HeaderOutageRetrySince       = "x-outage-retry-since"

    defaultPrefetch = 10

    /* the prefetch count is a uint16 on the wire: 65536 would wrap to 0, which RabbitMQ reads as unlimited */
    maxPrefetch = 65535
)

var transportPrefetchRule = bound.Rule[int]{
    Name:    "TransportConfig.Prefetch",
    Default: defaultPrefetch,
    Minimum: 1,
    Maximum: maxPrefetch,
}

/* DefaultExchangeKind is the kind TransportConfig.Exchange is declared with when ExchangeKind is left out. */
const DefaultExchangeKind = amqp091.ExchangeDirect

const (
    /* DefaultDeadLetterExchangeSuffix names the dead-letter exchange <queue><suffix> when QueueSuffixes.DeadLetterExchange is left out. */
    DefaultDeadLetterExchangeSuffix = ".dlx"
    /* DefaultDeadLetterQueueSuffix names the dead-letter queue <queue><suffix> when QueueSuffixes.DeadLetterQueue is left out. */
    DefaultDeadLetterQueueSuffix = ".dlq"
    /* DefaultDelaySuffix names the delay queue <queue><suffix> and opens each delay bucket's queue when QueueSuffixes.Delay is left out. */
    DefaultDelaySuffix = ".delay"
)

/* only the re-publish carries the advanced counters, so a transient failure is worth another attempt */
var transportRepublishAttemptsRule = bound.Rule[int]{
    Name:    "TransportConfig.RepublishAttempts",
    Default: 3,
    Minimum: 1,
}

var transportPublishReturnBufferRule = bound.Rule[int]{
    Name:    "TransportConfig.PublishReturnBuffer",
    Default: 16,
    Minimum: 1,
}

/* sized to a full amqp handshake: a broker under a resource alarm holds publishers for seconds */
var transportCallTimeoutRule = bound.Rule[time.Duration]{
    Name:    "TransportConfig.CallTimeout",
    Default: 30 * time.Second,
    Minimum: bound.TimeoutMinimum,
}

/* the Default and the Maximum are the resolved CallTimeout's, set at resolution: the confirmation holds the publish turn a queued send waits for under CallTimeout */
var transportConfirmationTimeoutRule = bound.Rule[time.Duration]{
    Name:    "TransportConfig.ConfirmationTimeout",
    Default: 30 * time.Second,
    Minimum: bound.TimeoutMinimum,
}

var transportDialTimeoutRule = bound.Rule[time.Duration]{
    Name:    "TransportConfig.DialTimeout",
    Default: 30 * time.Second,
    Minimum: bound.TimeoutMinimum,
}

var transportCloseTimeoutRule = bound.Rule[time.Duration]{
    Name:    "TransportConfig.CloseTimeout",
    Default: closeJoinTimeout,
    Minimum: bound.TimeoutMinimum,
}

type forwardReason int

const (
    forwardDone forwardReason = iota
    forwardChannelLost
)

/* a plain sentinel: a shared *exception.Error would carry its already-logged mark process-wide */
var errReconnectInProgress = errors.New("amqp reconnect already in progress")

var errPublishTimedOut = errors.New("amqp publish did not return within the call timeout")

var errChannelOpenTimedOut = errors.New("amqp channel open was not answered within the call timeout")

var errConsumerCallTimedOut = errors.New("amqp consumer call was not answered within the call timeout")

/* the consumer calls, held in variables so a test can stand in for a broker that stops answering them */
var startConsumer = func(channel *amqp091.Channel, queue string, consumerTag string) (<-chan amqp091.Delivery, error) {
    return channel.Consume(queue, consumerTag, false, false, false, false, nil)
}

var cancelConsumer = func(channel *amqp091.Channel, consumerTag string) error {
    return channel.Cancel(consumerTag, false)
}

/* ErrChannelOpenPending is in the chain of a channel open refused while an earlier open on the same connection is still unanswered; the README states its classification. */
var ErrChannelOpenPending = errors.New("amqp channel open refused: an earlier open on this connection is still unanswered")

/* the broker refused the message itself, which is no outage */
var errBrokerVerdict = errors.New("the broker refused the message")

/* a nack says the broker cannot take a message now, so it is an outage and never a verdict */
var errBrokerNack = errors.New("the broker nacked the publish")

func newTransport(queue string, registry *MessageRegistry, source ConnectionSource, config TransportConfig, parent componentParent) *Transport {
    if "" == queue {
        exception.Panic(exception.NewError("amqp transport queue is empty", exceptioncontract.Context{"argument": "queue"}, nil))
    }

    if nil == registry {
        exception.Panic(exception.NewError("amqp transport registry is nil", exceptioncontract.Context{"argument": "registry"}, nil))
    }

    refuseEmptySource(source, "amqp transport connection source is empty")

    serializerInstance := config.Serializer
    if nil == serializerInstance {
        serializerInstance = melodyserializer.NewJsonSerializer()
    }

    prefetch, prefetchErr := bound.Resolve(config.Prefetch, transportPrefetchRule)
    if nil != prefetchErr {
        exception.Panic(exception.FromError(prefetchErr))
    }

    publishReturnBuffer, publishReturnBufferErr := bound.Resolve(config.PublishReturnBuffer, transportPublishReturnBufferRule)
    if nil != publishReturnBufferErr {
        exception.Panic(exception.FromError(publishReturnBufferErr))
    }

    callTimeout, callTimeoutErr := bound.Resolve(config.CallTimeout, transportCallTimeoutRule)
    if nil != callTimeoutErr {
        exception.Panic(exception.FromError(callTimeoutErr))
    }

    dialTimeout, dialTimeoutErr := bound.Resolve(config.DialTimeout, transportDialTimeoutRule)
    if nil != dialTimeoutErr {
        exception.Panic(exception.FromError(dialTimeoutErr))
    }

    confirmationTimeoutRule := transportConfirmationTimeoutRule
    confirmationTimeoutRule.Default = callTimeout.Value
    confirmationTimeoutRule.Maximum = callTimeout.Value

    confirmationTimeout, confirmationTimeoutErr := bound.Resolve(config.ConfirmationTimeout, confirmationTimeoutRule)
    if nil != confirmationTimeoutErr {
        exception.Panic(exception.FromError(confirmationTimeoutErr))
    }

    reconnect, reconnectErr := resolveReconnectOver(parent.reconnect, config.Reconnect)
    if nil != reconnectErr {
        exception.Panic(exception.FromError(reconnectErr))
    }

    closeTimeout, closeTimeoutErr := resolveInheritedDuration(config.CloseTimeout, parent.closeTimeout, transportCloseTimeoutRule)
    if nil != closeTimeoutErr {
        exception.Panic(exception.FromError(closeTimeoutErr))
    }

    headerLimits, headerLimitsErr := melodymessagebus.ResolveHeaderLimits(config.Headers, transportHeadersField)
    if nil != headerLimitsErr {
        exception.Panic(exception.FromError(headerLimitsErr))
    }

    if headerMaxNameLength := configuredHeaderLimit(config.Headers.MaxNameLength, melodymessagebus.DefaultHeaderMaxNameLength); HeaderNameMaximumLength < headerMaxNameLength {
        exception.Panic(exception.NewError(
            "amqp transport header name length exceeds what an amqp header key holds behind the header prefix",
            exceptioncontract.Context{"field": transportHeadersField + ".MaxNameLength", "value": headerMaxNameLength, "maximum": HeaderNameMaximumLength},
            nil,
        ))
    }

    delayBuckets := resolveDelayBuckets(config.DelayBuckets)

    exchangeKind, exchangeKindErr := resolveExchangeKind(config)
    if nil != exchangeKindErr {
        exception.Panic(exception.FromError(exchangeKindErr))
    }

    queueSuffixes, queueSuffixesErr := resolveQueueSuffixes(config.QueueSuffixes, delayBuckets)
    if nil != queueSuffixesErr {
        exception.Panic(exception.FromError(queueSuffixesErr))
    }

    if sharedDelayErr := refuseSharedDelayQueues(queue, config, queueSuffixes, delayBuckets); nil != sharedDelayErr {
        exception.Panic(exception.FromError(sharedDelayErr))
    }

    republishAttempts, republishAttemptsErr := bound.Resolve(config.RepublishAttempts, transportRepublishAttemptsRule)
    if nil != republishAttemptsErr {
        exception.Panic(exception.FromError(republishAttemptsErr))
    }

    deadLetterQueueArguments, deadLetterQueueArgumentsErr := resolveDeadLetterQueueArguments(config)
    if nil != deadLetterQueueArgumentsErr {
        exception.Panic(exception.FromError(deadLetterQueueArgumentsErr))
    }

    return &Transport{
        connection:          source.connection.Raw(),
        connectedOnce:       nil != source.connection,
        dialer:              source.dialer,
        shared:              source.shared,
        queue:               queue,
        exchange:            config.Exchange,
        exchangeKind:        exchangeKind,
        queueSuffixes:       queueSuffixes,
        sharedDelayQueues:   config.SharedDelayQueues,
        republishAttempts:   republishAttempts.Value,
        routingKey:          config.RoutingKey,
        prefetch:            prefetch.Value,
        registry:            registry,
        serializer:          serializerInstance,
        deadLetter:          false == config.DeadLetterDisabled,
        deadLetterQueueArgs: deadLetterQueueArguments,
        publishReturnBuffer: publishReturnBuffer.Value,
        reconnect:           reconnect,
        delayBuckets:        delayBuckets,
        callTimeout:         callTimeout.Value,
        dialTimeout:         dialTimeout.Value,
        confirmationTimeout: confirmationTimeout.Value,
        headerLimits:        headerLimits,
        headerMaxCount:      configuredHeaderLimit(config.Headers.MaxCount, melodymessagebus.DefaultHeaderMaxCount),
        headerMaxBytes:      configuredHeaderLimit(config.Headers.MaxBytes, melodymessagebus.DefaultHeaderMaxBytes),
        headerMaxNameLength: configuredHeaderLimit(config.Headers.MaxNameLength, melodymessagebus.DefaultHeaderMaxNameLength),
        publishHalf:         publishHalf{joinBound: closeTimeout},
        closeSignal:         make(chan struct{}),
    }
}

func configuredHeaderLimit(limit bound.Count, defaultValue int) int {
    if value, present := limit.Value(); true == present {
        return value
    }

    return defaultValue
}

func resolveExchangeKind(config TransportConfig) (string, error) {
    if "" == config.ExchangeKind {
        return DefaultExchangeKind, nil
    }

    if "" == config.Exchange {
        return "", exception.NewError(
            "amqp transport exchange kind is set without an exchange",
            exceptioncontract.Context{"field": "TransportConfig.ExchangeKind", "value": config.ExchangeKind},
            nil,
        )
    }

    switch config.ExchangeKind {
    case amqp091.ExchangeDirect, amqp091.ExchangeFanout, amqp091.ExchangeTopic, amqp091.ExchangeHeaders:
        return config.ExchangeKind, nil
    }

    return "", exception.NewError(
        "amqp transport exchange kind is not one of direct, fanout, topic and headers",
        exceptioncontract.Context{"field": "TransportConfig.ExchangeKind", "value": config.ExchangeKind},
        nil,
    )
}

/* QueueSuffixConfig names the queues and the exchange a transport declares beside its queue, each <queue><suffix>; a suffix left out takes its default. */
type QueueSuffixConfig struct {
    /* DeadLetterExchange suffixes the dead-letter exchange: DefaultDeadLetterExchangeSuffix when left out. */
    DeadLetterExchange string
    /* DeadLetterQueue suffixes the dead-letter queue: DefaultDeadLetterQueueSuffix when left out. */
    DeadLetterQueue string
    /* Delay suffixes the delay queue and opens each delay bucket's queue, <queue><suffix>.<milliseconds>ms: DefaultDelaySuffix when left out. */
    Delay string
}

/* a dead-letter queue suffix equal to the delay suffix or to a delay bucket's would declare one queue twice with different arguments */
func resolveQueueSuffixes(config QueueSuffixConfig, delayBuckets []time.Duration) (QueueSuffixConfig, error) {
    resolved := QueueSuffixConfig{
        DeadLetterExchange: DefaultDeadLetterExchangeSuffix,
        DeadLetterQueue:    DefaultDeadLetterQueueSuffix,
        Delay:              DefaultDelaySuffix,
    }

    if "" != config.DeadLetterExchange {
        resolved.DeadLetterExchange = config.DeadLetterExchange
    }

    if "" != config.DeadLetterQueue {
        resolved.DeadLetterQueue = config.DeadLetterQueue
    }

    if "" != config.Delay {
        resolved.Delay = config.Delay
    }

    if resolved.DeadLetterQueue == resolved.Delay {
        return QueueSuffixConfig{}, exception.NewError(
            "amqp transport dead-letter queue suffix equals the delay suffix",
            exceptioncontract.Context{"field": "TransportConfig.QueueSuffixes.DeadLetterQueue", "value": resolved.DeadLetterQueue},
            nil,
        )
    }

    for _, bucket := range delayBuckets {
        if resolved.DeadLetterQueue != delayBucketQueueName(resolved.Delay, bucket) {
            continue
        }

        return QueueSuffixConfig{}, exception.NewError(
            "amqp transport dead-letter queue suffix equals the suffix of a delay bucket's queue",
            exceptioncontract.Context{"field": "TransportConfig.QueueSuffixes.DeadLetterQueue", "value": resolved.DeadLetterQueue, "delayBucket": bucket.String()},
            nil,
        )
    }

    return resolved, nil
}

/* refuseSharedDelayQueues refuses the names the broker would refuse at every declare, and the ones it would accept and misroute: a tier's exchange is a fanout, as the dead-letter exchange is */
func refuseSharedDelayQueues(queue string, config TransportConfig, suffixes QueueSuffixConfig, delayBuckets []time.Duration) error {
    if "" == config.SharedDelayQueues {
        return nil
    }

    if "" != config.QueueSuffixes.Delay {
        return exception.NewError(
            "amqp transport delay suffix names queues a transport with shared delay queues does not declare",
            exceptioncontract.Context{"field": "TransportConfig.QueueSuffixes.Delay", "value": config.QueueSuffixes.Delay, "door": sharedDelayQueuesField},
            nil,
        )
    }

    /* the transport's own delay queues of an earlier deployment hold these names under other arguments */
    if queue+suffixes.Delay == config.SharedDelayQueues {
        return exception.NewError(
            "amqp transport shared delay queues are named as the transport's own delay queues",
            exceptioncontract.Context{"field": sharedDelayQueuesField, "value": config.SharedDelayQueues, "queue": queue},
            nil,
        )
    }

    taken := []string{queue}
    if false == config.DeadLetterDisabled {
        taken = append(taken, queue+suffixes.DeadLetterQueue, queue+suffixes.DeadLetterExchange)
    }
    if "" != config.Exchange {
        taken = append(taken, config.Exchange)
    }

    names := []string{sharedPreciseDelayName(config.SharedDelayQueues, delayBuckets[0])}
    for _, bucket := range delayBuckets {
        names = append(names, delayBucketQueueName(config.SharedDelayQueues, bucket))
    }

    for _, name := range names {
        if false == slices.Contains(taken, name) {
            continue
        }

        return exception.NewError(
            "amqp transport shared delay queues take a name the transport already uses",
            exceptioncontract.Context{"field": sharedDelayQueuesField, "value": config.SharedDelayQueues, "queue": queue, "name": name},
            nil,
        )
    }

    return nil
}

type TransportConfig struct {
    Exchange string
    /* ExchangeKind is the kind Exchange is declared with: DefaultExchangeKind, direct, when left out; one of direct, fanout, topic and headers, refused beside no Exchange. */
    ExchangeKind string
    RoutingKey   string
    /* QueueSuffixes names the dead-letter exchange, the dead-letter queue and the delay queues declared beside the queue. */
    QueueSuffixes QueueSuffixConfig
    /* RepublishAttempts bounds the publishes of one requeue carrying its advanced counters: 3 by default, at least 1, unlimited refused. */
    RepublishAttempts bound.Count
    /* Prefetch is the unacknowledged deliveries in flight: 10 by default, 1 to 65535, the range of the 16-bit prefetch count of basic.qos, unlimited refused. */
    Prefetch   bound.Count
    Serializer serializercontract.Serializer
    /* DeadLetterDisabled declares the queue without its <queue>.dlx exchange and <queue>.dlq queue, so a poison message is dropped; left out, it is dead-lettered. */
    DeadLetterDisabled bool
    /* DeadLetterMaxLength is the .dlq x-max-length: unlimited when left out, at least 1; changing it is a queue migration the broker refuses until the queue is deleted or a policy applied. */
    DeadLetterMaxLength bound.Count
    /* DeadLetterTtl is the .dlq x-message-ttl in whole milliseconds: unlimited when left out, 1ms to the 32-bit limit; a queue migration as DeadLetterMaxLength. */
    DeadLetterTtl bound.Duration
    /* Reconnect is the re-dial backoff; a field left out is inherited from the provider. */
    Reconnect ReconnectConfig
    /* PublishReturnBuffer buffers the broker's returns: 16 by default, at least 1. */
    PublishReturnBuffer bound.Count
    /* DelayBuckets are the ascending queue-level-ttl delay tiers, from 1ms to the 32-bit millisecond limit. */
    DelayBuckets []time.Duration
    /* SharedDelayQueues names one set of delay queues, <name>.<milliseconds>ms, for every transport of the virtual host that sets the same name; left out, the transport declares its own. QueueSuffixes.Delay is refused beside it; see the README. */
    SharedDelayQueues string
    /* CallTimeout bounds each of a send's turn wait and write, its confirmation when ConfirmationTimeout is left out, and the publish join of a close; a connection's close is CloseTimeout's. */
    CallTimeout bound.Duration
    /* ConfirmationTimeout bounds the confirmation wait after the write: CallTimeout when left out, at least 1ms and at most CallTimeout; running out fails the send as an infrastructure failure, the broker holding the message or not. */
    ConfirmationTimeout bound.Duration
    /* DialTimeout bounds a dial the transport runs on its own, 30s by default; see the README. */
    DialTimeout bound.Duration
    /* CloseTimeout bounds each close stretch that cannot observe its signal, the close of an owned connection and of a dial that lands after the close began included: 30s by default, at least 1ms. */
    CloseTimeout bound.Duration
    /* Headers bounds the envelope headers one publish writes; a refusal is answered before any write and is not an outage. */
    Headers melodymessagebus.HeaderLimitsConfig
}

type Transport struct {
    connection        *amqp091.Connection
    connectedOnce     bool
    dialer            Dialer
    shared            *SharedConnection
    queue             string
    exchange          string
    exchangeKind      string
    queueSuffixes     QueueSuffixConfig
    sharedDelayQueues string
    republishAttempts int
    routingKey        string
    prefetch          int
    registry          *MessageRegistry
    serializer        serializercontract.Serializer
    deadLetter        bool
    /* the x-max-length and x-message-ttl the .dlq queue is declared with; nil declares it without arguments */
    deadLetterQueueArgs amqp091.Table

    publishReturnBuffer int
    reconnect           bound.ResolvedBackoff
    delayBuckets        []time.Duration
    callTimeout         time.Duration
    dialTimeout         time.Duration
    confirmationTimeout time.Duration
    /* deadLetterReplayed runs after each dead letter a replay republished; nil outside the tests that move a message back meanwhile */
    deadLetterReplayed func()
    /* deadLetterRepublishing runs before each republish of a replay; nil outside the tests that interrupt one */
    deadLetterRepublishing func()
    /* answers in place of the replay's ack; nil outside the tests that fail the ack */
    deadLetterAcking    func() error
    headerLimits        melodymessagebus.HeaderLimits
    headerMaxCount      int
    headerMaxBytes      int
    headerMaxNameLength int

    mutex          sync.Mutex
    publishChannel *amqp091.Channel
    publishReturns <-chan amqp091.Return
    /* the connection publishChannel rides, so an abandon cuts the one the wedged write is on */
    publishConnection *amqp091.Connection
    consumeChannel    *amqp091.Channel
    /* the connection consumeChannel was opened on, which a neighbour on a shared one may have cut since */
    consumeConnection *amqp091.Connection
    consumeGeneration uint64
    consumerSequence  atomic.Uint64
    closing           bool
    reconnecting      bool
    /* closed when the dial in flight ends, so a caller arriving during it waits for its outcome */
    dialDone       chan struct{}
    ownsConnection bool
    publishHalf
    closeSignal chan struct{}
    closeOnce   sync.Once

    wait sync.WaitGroup

    consumeMutex sync.Mutex

    channelOpens channelOpenGate

    plaintextDial dialJournalHolder
}

func (instance *Transport) Send(
    runtimeInstance containercontract.Runtime,
    envelopeInstance messagebuscontract.Envelope,
) error {
    if refusal := containercontract.RefuseNilRuntime(runtimeInstance, "amqp.Transport.Send"); nil != refusal {
        return refusal
    }

    instance.plaintextDial.remember(runtimeInstance)

    publishing, buildErr := instance.buildPublishing(envelopeInstance, "", false)
    if nil != buildErr {
        return buildErr
    }

    exchange, routingKey := instance.mainTarget()

    return instance.publish(runtimeInstance.Context(), exchange, routingKey, publishing)
}

/* Receive answers a subscription whose Err names why the consume loop ended for good, nil for a context end or a close. */
func (instance *Transport) Receive(
    runtimeInstance containercontract.Runtime,
) (messagebuscontract.Subscription, error) {
    if refusal := containercontract.RefuseNilRuntime(runtimeInstance, "amqp.Transport.Receive"); nil != refusal {
        return nil, refusal
    }

    instance.plaintextDial.remember(runtimeInstance)

    channel, generation, consumerTag, deliveries, subscribeErr := instance.subscribeWithRetry(runtimeInstance)
    if nil != subscribeErr {
        return nil, subscribeErr
    }

    subscriptionInstance := &subscription{envelopes: make(chan messagebuscontract.Envelope)}

    if false == instance.startConsumeLoop(runtimeInstance, channel, generation, consumerTag, deliveries, subscriptionInstance) {
        /* bounded like every other channel close: a broker that stopped answering must not hold the caller; the close in progress reports the connection */
        _ = closeChannelsWithin(instance.joinBound, channel)

        return nil, exception.NewError("amqp transport is closing", nil, melodymessagebus.ErrTransportClosing)
    }

    return subscriptionInstance, nil
}

/* subscription is written by its consume loop alone: the reason is set before the envelopes are closed, and read after */
type subscription struct {
    envelopes chan messagebuscontract.Envelope
    mutex     sync.Mutex
    err       error
}

func (instance *subscription) Envelopes() <-chan messagebuscontract.Envelope {
    return instance.envelopes
}

func (instance *subscription) Err() error {
    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    return instance.err
}

func (instance *subscription) end(endErr error) {
    instance.mutex.Lock()
    instance.err = endErr
    instance.mutex.Unlock()

    close(instance.envelopes)
}

var _ messagebuscontract.Subscription = (*subscription)(nil)

func (instance *Transport) subscribeWithRetry(
    runtimeInstance containercontract.Runtime,
) (*amqp091.Channel, uint64, string, <-chan amqp091.Delivery, error) {
    return instance.retrySubscribe(runtimeInstance, newReconnectAttempts(instance.reconnect), true, "amqp initial subscribe failed, retrying")
}

func (instance *Transport) Ack(
    runtimeInstance containercontract.Runtime,
    envelopeInstance messagebuscontract.Envelope,
) error {
    if refusal := containercontract.RefuseNilRuntime(runtimeInstance, "amqp.Transport.Ack"); nil != refusal {
        return refusal
    }

    stamp, exists := melodymessagebus.LastStampOfType[DeliveryStamp](envelopeInstance)
    if false == exists {
        return exception.NewError("envelope has no amqp delivery stamp", nil, nil)
    }

    channel, generation := instance.consumeChannelForAck()

    /* an older generation answers success: the broker already re-owns the delivery and redelivers it, whether or not a channel is open now */
    if stamp.Generation != generation {
        return nil
    }

    if nil == channel {
        return exception.NewError("amqp consume channel is not open", map[string]any{"queue": instance.queue}, nil)
    }

    return instance.ackChannel(channel, stamp.Tag)
}

func (instance *Transport) Nack(
    runtimeInstance containercontract.Runtime,
    envelopeInstance messagebuscontract.Envelope,
    options messagebuscontract.NackOptions,
) error {
    if refusal := containercontract.RefuseNilRuntime(runtimeInstance, "amqp.Transport.Nack"); nil != refusal {
        return refusal
    }

    stamp, exists := melodymessagebus.LastStampOfType[DeliveryStamp](envelopeInstance)
    if false == exists {
        return exception.NewError("envelope has no amqp delivery stamp", nil, nil)
    }

    channel, generation := instance.consumeChannelForAck()

    /* an older generation's delivery is already the broker's again */
    if stamp.Generation != generation {
        return nil
    }

    if nil == channel {
        return exception.NewError("amqp consume channel is not open", map[string]any{"queue": instance.queue}, nil)
    }

    if false == options.Requeue {
        return instance.nackChannel(channel, stamp.Tag, false)
    }

    return instance.republish(runtimeInstance, channel, stamp, envelopeInstance)
}

const closeJoinTimeout = 30 * time.Second

/* CloseWithContext bounds the consume join, the channel closes and an owned connection's close by CloseTimeout, the publish join by CallTimeout, all within the caller's deadline. */
func (instance *Transport) CloseWithContext(closeContext context.Context) error {
    if nil == closeContext {
        closeContext = context.Background()
    }

    instance.mutex.Lock()
    instance.closing = true
    instance.closeOnce.Do(func() {
        close(instance.closeSignal)
    })
    instance.mutex.Unlock()

    instance.awaitConsumeLoopWithin(teardownStretchWithin(closeContext, instance.joinBound))

    join := instance.joinPublishWithin(closeContext, instance.callTimeout)
    if true == join.joined {
        defer instance.publishMutex.Unlock()
    }

    instance.mutex.Lock()
    consumeChannel := instance.consumeChannel
    publishChannel := instance.publishChannel
    publishConnection := instance.publishConnection
    ownsConnection := instance.ownsConnection
    connection := instance.connection
    instance.consumeChannel = nil
    instance.publishChannel = nil
    instance.publishReturns = nil
    instance.publishConnection = nil
    if true == ownsConnection {
        instance.connection = nil
    }
    instance.mutex.Unlock()

    var closeErrs []error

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
        /* a caller-owned connection cannot be cut here, and a channel close would block behind the wedged write */
        closeErrs = append(closeErrs, exception.NewError(
            "amqp transport close left a publish write blocked on a caller-owned connection; the channels were not closed and end with that connection",
            map[string]any{"queue": instance.queue},
            nil,
        ))
    case true == ownsConnection && nil == connection && true == join.wedgedWrite():
        /* already cut and let go of with its channels; the pending write ends when the operating system fails it */
        closeErrs = append(closeErrs, exception.NewError(
            "amqp transport close left a publish write blocked on the owned connection, already cut; it ends when that write returns",
            map[string]any{"queue": instance.queue},
            nil,
        ))
    case false == connectionCloseReturned:
        /* the connection's close is stalled, and a channel close would queue behind the same send lock */
    default:
        /* bounded either way: a close that returned at once may answer for an earlier cut whose write holds the mutex */
        closeErrs = append(closeErrs, closeChannelsWithin(teardownStretchWithin(closeContext, instance.joinBound), consumeChannel, publishChannel)...)
    }

    return errors.Join(closeErrs...)
}

func ignoringAlreadyClosed(closeErr error) error {
    if true == exception.ChainIs(closeErr, amqp091.ErrClosed) {
        return nil
    }

    return closeErr
}

func lockWithin(mutex *sync.Mutex, limit time.Duration) bool {
    /* a free mutex is taken even at a zero limit, whose timer is ready before the goroutine runs */
    if true == mutex.TryLock() {
        return true
    }

    locked := make(chan struct{})
    abandoned := make(chan struct{})

    go func() {
        mutex.Lock()

        select {
        case locked <- struct{}{}:
        case <-abandoned:
            mutex.Unlock()
        }
    }()

    timer := time.NewTimer(limit)
    defer timer.Stop()

    select {
    case <-locked:
        return true
    case <-timer.C:
        close(abandoned)

        return false
    }
}

/* closeChannels treats ErrClosed as closed: a channel already torn down is the state a close reaches. */
func closeChannels(channels ...*amqp091.Channel) []error {
    var closeErrs []error

    for _, channel := range channels {
        if nil == channel {
            continue
        }

        closeErrs = append(closeErrs, ignoringAlreadyClosed(channel.Close()))
    }

    return closeErrs
}

func closeChannelsWithin(limit time.Duration, channels ...*amqp091.Channel) []error {
    /* counted here, not in the goroutine: a zero limit's timer is ready before the goroutine runs */
    openChannels := 0

    for _, channel := range channels {
        if nil != channel {
            openChannels = openChannels + 1
        }
    }

    if 0 == openChannels {
        return nil
    }

    outcome := make(chan []error, 1)

    go func() {
        outcome <- closeChannels(channels...)
    }()

    /* a zero bound fires before the goroutine runs, so it is not reported; a positive one that ran out is */
    if 0 >= limit {
        return nil
    }

    timer := time.NewTimer(limit)
    defer timer.Stop()

    select {
    case closeErrs := <-outcome:
        return closeErrs
    case <-timer.C:
        /* the closes and the timer can be ready at once and select picks at random */
        select {
        case closeErrs := <-outcome:
            return closeErrs
        default:
        }

        return []error{exception.NewError(
            "amqp channel close did not return within the bound; the channels end with their connection",
            map[string]any{"bound": limit.String()},
            nil,
        )}
    }
}

/* the join runs with instance.mutex released: the consume goroutine's helpers take it */
func (instance *Transport) awaitConsumeLoopWithin(limit time.Duration) {
    joined := make(chan struct{})

    go func() {
        instance.wait.Wait()

        close(joined)
    }()

    timer := time.NewTimer(limit)
    defer timer.Stop()

    select {
    case <-joined:
    case <-timer.C:
        /* the waiter ends with the loop: no Add can follow once closing is set */
    }
}

/* connect dials under the caller's context, so a caller whose context ends is answered at once, the dial abandoned and drained */
func (instance *Transport) connect(ctx context.Context) (*amqp091.Connection, error) {
    for {
        connection, dialDone, err := instance.connectOrJoin(ctx)
        if nil == dialDone {
            return connection, err
        }

        select {
        case <-dialDone:
        case <-instance.closeSignal:
            return nil, exception.NewError("amqp transport is closing", nil, melodymessagebus.ErrTransportClosing)
        case <-ctx.Done():
            return nil, exception.NewError("amqp dial in progress left by the caller's context", map[string]any{"queue": instance.queue}, errors.Join(errReconnectInProgress, ctx.Err()))
        }
    }
}

/* connectOrJoin answers the open connection, the outcome of a dial it ran, or the signal of the dial already in flight */
func (instance *Transport) connectOrJoin(ctx context.Context) (*amqp091.Connection, <-chan struct{}, error) {
    instance.mutex.Lock()

    if true == instance.closing {
        instance.mutex.Unlock()

        return nil, nil, exception.NewError("amqp transport is closing", nil, melodymessagebus.ErrTransportClosing)
    }

    existing := instance.connection
    if true == instance.shared.carries(existing) {
        instance.mutex.Unlock()

        return existing, nil, nil
    }

    if nil == instance.dialer {
        instance.mutex.Unlock()

        return nil, nil, exception.NewError("amqp connection is closed and no dialer is configured", map[string]any{"queue": instance.queue}, nil)
    }

    if true == instance.reconnecting {
        dialDone := instance.dialDone
        instance.mutex.Unlock()

        return nil, dialDone, nil
    }

    instance.reconnecting = true
    instance.dialDone = make(chan struct{})
    instance.mutex.Unlock()

    connection, err := instance.dialInterruptibly(ctx)

    return connection, nil, err
}

/* under the caller's context values but not its cancellation, so the dial a caller stopped waiting for still installs the connection */
func (instance *Transport) dialInterruptibly(ctx context.Context) (*amqp091.Connection, error) {
    /* a caller whose context already ended is answered before any dial, so no connection is opened only to be drained */
    if nil != ctx.Err() {
        instance.mutex.Lock()
        instance.endDialLocked()
        instance.mutex.Unlock()

        return nil, exception.NewError("amqp dial left by the caller's context", map[string]any{"queue": instance.queue}, ctx.Err())
    }

    detachedContext := instance.plaintextDial.dialContext(context.WithoutCancel(ctx))
    /* the dial timeout is at least 1ms and never unlimited, so every dial is bounded */
    dialContext, cancelDial := context.WithTimeout(detachedContext, instance.dialTimeout)
    outcome := make(chan dialOutcome, 1)
    go func() {
        defer cancelDial()

        go func() {
            select {
            case <-instance.closeSignal:
                cancelDial()
            case <-dialContext.Done():
            }
        }()

        result := runDialer(dialContext, instance.dialer, "amqp dialer panicked", map[string]any{"queue": instance.queue})
        outcome <- instance.installDialed(result)
    }()

    select {
    case result := <-outcome:
        return result.connection, result.err
    case <-instance.closeSignal:
        return nil, exception.NewError("amqp transport is closing", nil, melodymessagebus.ErrTransportClosing)
    case <-ctx.Done():
        return nil, exception.NewError("amqp dial left by the caller's context", map[string]any{"queue": instance.queue, "dialContinues": true}, ctx.Err())
    }
}

/* endDialLocked ends the dial in flight and wakes the callers waiting on it */
func (instance *Transport) endDialLocked() {
    instance.reconnecting = false
    if nil != instance.dialDone {
        close(instance.dialDone)
        instance.dialDone = nil
    }
}

/* installDialed takes the dial's outcome under the transport's lock: the connection becomes the transport's unless the close began, when it is closed on its own goroutine */
func (instance *Transport) installDialed(result dialOutcome) dialOutcome {
    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    instance.endDialLocked()

    if nil != result.err {
        return dialOutcome{err: exception.NewError("amqp "+instance.dialAttempt()+" dial failed", map[string]any{"queue": instance.queue, "attempt": instance.dialAttempt()}, result.err)}
    }

    closeSignalled := false
    select {
    case <-instance.closeSignal:
        closeSignalled = true
    default:
    }

    if true == instance.closing || true == closeSignalled {
        if nil == instance.shared {
            /* a late dial is closed on its own goroutine: under instance.mutex the close would hold CloseWithContext */
            closeAbandonedConnection(result.connection, time.Now().Add(instance.joinBound))
        }

        return dialOutcome{err: exception.NewError("amqp transport is closing", nil, melodymessagebus.ErrTransportClosing)}
    }

    instance.connection = result.connection
    instance.connectedOnce = true
    instance.ownsConnection = nil == instance.shared
    instance.publishChannel = nil
    instance.publishReturns = nil
    instance.publishConnection = nil
    instance.consumeChannel = nil

    return dialOutcome{connection: result.connection}
}

func (instance *Transport) ackChannel(channel *amqp091.Channel, tag uint64) error {
    instance.consumeMutex.Lock()
    defer instance.consumeMutex.Unlock()

    return channel.Ack(tag, false)
}

func (instance *Transport) nackChannel(channel *amqp091.Channel, tag uint64, requeue bool) error {
    instance.consumeMutex.Lock()
    defer instance.consumeMutex.Unlock()

    return channel.Nack(tag, false, requeue)
}

func drainPublishReturn(returns <-chan amqp091.Return) (amqp091.Return, bool) {
    return drainMatchingReturn(returns, func(amqp091.Return) bool { return true })
}

/* takePublishReturn drains every queued return and answers the one of this publish: a publish whose confirmation timed out leaves the channel open, and its return may arrive during the next one */
func takePublishReturn(returns <-chan amqp091.Return, exchange string, routingKey string, messageId string) (amqp091.Return, bool) {
    return drainMatchingReturn(returns, func(returned amqp091.Return) bool {
        return exchange == returned.Exchange && routingKey == returned.RoutingKey && messageId == returned.MessageId
    })
}

func drainMatchingReturn(returns <-chan amqp091.Return, matches func(returned amqp091.Return) bool) (amqp091.Return, bool) {
    if nil == returns {
        return amqp091.Return{}, false
    }

    var lastReturned amqp091.Return
    drained := false

    for {
        select {
        case returned, open := <-returns:
            if false == open {
                return lastReturned, drained
            }

            if true == matches(returned) {
                lastReturned = returned
                drained = true
            }
        default:
            return lastReturned, drained
        }
    }
}

func (instance *Transport) mainTarget() (string, string) {
    if "" == instance.exchange {
        return "", instance.queue
    }

    return instance.exchange, instance.routingKey
}

func (instance *Transport) buildPublishing(
    envelopeInstance messagebuscontract.Envelope,
    expiration string,
    received bool,
) (amqp091.Publishing, error) {
    message := envelopeInstance.Message()

    typeName, registered := instance.registry.NameFor(message)
    if false == registered {
        return amqp091.Publishing{}, exception.NewError(
            "message type is not registered with the amqp transport",
            map[string]any{"messageType": messageTypeName(message)},
            nil,
        )
    }

    applicationHeaders := melodymessagebus.Headers(envelopeInstance)
    limits := instance.headerLimits
    if true == received {
        applicationHeaders, _ = writableHeaders(applicationHeaders, instance.requeueHeaderNameLength(envelopeInstance))

        requeueLimits, requeueLimitsErr := instance.requeueHeaderLimits(envelopeInstance)
        if nil != requeueLimitsErr {
            return amqp091.Publishing{}, requeueLimitsErr
        }
        limits = requeueLimits
    }
    if headersErr := melodymessagebus.ValidateHeaders(applicationHeaders, limits); nil != headersErr {
        return amqp091.Publishing{}, headersErr
    }

    body, serializeErr := instance.serializer.Serialize(message)
    if nil != serializeErr {
        return amqp091.Publishing{}, serializeErr
    }

    headers := amqp091.Table{
        HeaderMessageType:            typeName,
        HeaderRedeliveryCount:        int64(melodymessagebus.RedeliveryCount(envelopeInstance)),
        HeaderDeadLetterAttemptCount: int64(melodymessagebus.DeadLetterAttemptCount(envelopeInstance)),
    }

    if count := melodymessagebus.OutageRetryCount(envelopeInstance); 0 < count {
        headers[HeaderOutageRetryCount] = int64(count)
        if since, carried := melodymessagebus.OutageRetrySince(envelopeInstance); true == carried {
            headers[HeaderOutageRetrySince] = since.UnixMilli()
        }
    }

    for name, value := range applicationHeaders {
        headers[ApplicationHeaderPrefix+name] = value
    }

    publishing := amqp091.Publishing{
        ContentType:  instance.serializer.ContentType(),
        DeliveryMode: amqp091.Persistent,
        Expiration:   expiration,
        Headers:      headers,
        Body:         body,
    }

    if messageId, hasMessageId := melodymessagebus.MessageId(envelopeInstance); true == hasMessageId {
        publishing.MessageId = messageId
    }

    return publishing, nil
}

/* requeueHeaderLimits bounds a requeue by the larger of the transport's limits and what the delivery arrived with, so a handler cannot grow it past both. */
func (instance *Transport) requeueHeaderLimits(envelopeInstance messagebuscontract.Envelope) (melodymessagebus.HeaderLimits, error) {
    maxCount := instance.headerMaxCount
    maxBytes := instance.headerMaxBytes
    if 0 == maxCount {
        maxCount = melodymessagebus.DefaultHeaderMaxCount
        maxBytes = melodymessagebus.DefaultHeaderMaxBytes
    }

    if stamp, exists := melodymessagebus.LastStampOfType[DeliveryStamp](envelopeInstance); true == exists {
        maxCount = max(maxCount, stamp.receivedHeaderCount)
        maxBytes = max(maxBytes, stamp.receivedHeaderBytes)
    }

    maxNameLength := instance.requeueHeaderNameLength(envelopeInstance)

    return melodymessagebus.ResolveHeaderLimits(
        melodymessagebus.HeaderLimitsConfig{MaxCount: bound.Of(maxCount), MaxBytes: bound.Of(maxBytes), MaxNameLength: bound.Of(maxNameLength)},
        transportHeadersField,
    )
}

func (instance *Transport) requeueHeaderNameLength(envelopeInstance messagebuscontract.Envelope) int {
    maxNameLength := instance.headerMaxNameLength
    if 0 == maxNameLength {
        maxNameLength = melodymessagebus.DefaultHeaderMaxNameLength
    }

    if stamp, exists := melodymessagebus.LastStampOfType[DeliveryStamp](envelopeInstance); true == exists {
        maxNameLength = max(maxNameLength, stamp.receivedHeaderNameLength)
    }

    return maxNameLength
}

func writableHeaders(headers map[string]string, maxNameLength int) (map[string]string, []string) {
    kept := make(map[string]string, len(headers))
    dropped := []string{}

    for name, value := range headers {
        if maxNameLength >= len(name) && true == melodymessagebus.IsWritableHeader(name, value) {
            kept[name] = value

            continue
        }

        dropped = append(dropped, name)
    }
    sort.Strings(dropped)

    return kept, dropped
}

/* warnDroppedRequeueHeaders names each header the handler added that the write rule refuses, never its value; the requeue drops it so it still carries its counts. */
func (instance *Transport) warnDroppedRequeueHeaders(runtimeInstance containercontract.Runtime, envelopeInstance messagebuscontract.Envelope) {
    _, dropped := writableHeaders(melodymessagebus.Headers(envelopeInstance), instance.requeueHeaderNameLength(envelopeInstance))
    if 0 == len(dropped) {
        return
    }

    for _, name := range dropped {
        instance.logWarning(
            runtimeInstance,
            "amqp requeue header fails the header rule, dropped",
            map[string]any{"queue": instance.queue, "header": ApplicationHeaderPrefix + name},
        )
    }
}

func (instance *Transport) publish(
    ctx context.Context,
    exchange string,
    routingKey string,
    publishing amqp091.Publishing,
) error {
    _, publishErr := instance.publishRecoverable(ctx, exchange, routingKey, publishing)

    return instance.markTransportUnavailable(ctx, publishErr)
}

/* markTransportUnavailable marks every failure an outage but a broker verdict, the caller's context and a closing transport or shared connection. */
func (instance *Transport) markTransportUnavailable(ctx context.Context, publishErr error) error {
    if nil == publishErr || nil != ctx.Err() || true == instance.isClosing() || true == exception.ChainIs(publishErr, errBrokerVerdict) || true == exception.ChainIs(publishErr, melodymessagebus.ErrTransportClosing) {
        return publishErr
    }

    return exception.MarkInfrastructureFailure(publishErr)
}

type publishDisposition struct {
    channelFaulted           bool
    furtherAttemptMayRecover bool
}

type publishOutcome struct {
    disposition publishDisposition
    err         error
}

func (instance *Transport) publishRecoverable(
    ctx context.Context,
    exchange string,
    routingKey string,
    publishing amqp091.Publishing,
) (bool, error) {
    usedChannel, disposition, publishErr := instance.publishOnce(ctx, exchange, routingKey, publishing)
    if nil == publishErr {
        return false, nil
    }

    /* a failure the caller's context explains leaves the shared channel alone and is not retried */
    if nil != ctx.Err() {
        return false, publishErr
    }

    if false == instance.publishRetryable() {
        return false, publishErr
    }

    if false == disposition.channelFaulted {
        return disposition.furtherAttemptMayRecover, publishErr
    }

    instance.resetPublishChannel(usedChannel)

    _, retryDisposition, retryErr := instance.publishOnce(ctx, exchange, routingKey, publishing)
    if nil == retryErr {
        return false, nil
    }

    return true == retryDisposition.furtherAttemptMayRecover && true == instance.publishRetryable(), retryErr
}

/* confirm mode, the write on its own goroutine: the amqp client discards the write's context */
func (instance *Transport) publishOnce(
    ctx context.Context,
    exchange string,
    routingKey string,
    publishing amqp091.Publishing,
) (*amqp091.Channel, publishDisposition, error) {
    channel, returns, channelConnection, channelErr := instance.ensurePublishChannel(ctx)
    if nil != channelErr {
        /* not a channel fault: a retry meets the same refusal, and the write blocks a connection this transport cannot cut */
        recoverable := false == exception.ChainIs(channelErr, errPublishTimedOut) && false == exception.ChainIs(channelErr, errChannelOpenTimedOut) && false == exception.ChainIs(channelErr, ErrChannelOpenPending)

        return nil, publishDisposition{channelFaulted: recoverable, furtherAttemptMayRecover: recoverable}, channelErr
    }

    budget := instance.callTimeout
    outcome := make(chan publishOutcome, 1)
    attempt := instance.beginPublish(budget)

    var confirmation *amqp091.DeferredConfirmation
    var publishErr error

    attempt.run(func() {
        _, _ = drainPublishReturn(returns)

        confirmation, publishErr = channel.PublishWithDeferredConfirmWithContext(ctx, exchange, routingKey, true, false, publishing)
    }, func() {
        if nil != publishErr {
            outcome <- publishOutcome{disposition: publishDisposition{channelFaulted: true, furtherAttemptMayRecover: true}, err: exception.NewError("amqp publish failed", map[string]any{"queue": instance.queue, "exchange": exchange, "routingKey": routingKey}, publishErr)}

            return
        }

        confirmationContext, cancelConfirmation := context.WithTimeout(ctx, instance.confirmationTimeout)
        defer cancelConfirmation()

        acked, waitErr := confirmation.WaitContext(confirmationContext)
        if nil != waitErr {
            /* not retried: the message may already be accepted, so a retry could publish it twice */
            confirmationRetryable := true
            if nil == ctx.Err() && true == errors.Is(waitErr, context.DeadlineExceeded) {
                confirmationRetryable = false
            }

            outcome <- publishOutcome{disposition: publishDisposition{channelFaulted: confirmationRetryable, furtherAttemptMayRecover: confirmationRetryable}, err: exception.NewError("amqp publish confirmation wait failed", map[string]any{"queue": instance.queue, "exchange": exchange, "routingKey": routingKey, "confirmationTimeout": instance.confirmationTimeout.String()}, waitErr)}

            return
        }

        /* an unroutable return is the broker's verdict: a retry would silently re-drop it on a fresh channel */
        if returned, wasReturned := takePublishReturn(returns, exchange, routingKey, publishing.MessageId); true == wasReturned {
            outcome <- publishOutcome{err: exception.NewError(
                "amqp publish was returned as unroutable",
                map[string]any{
                    "queue":      instance.queue,
                    "exchange":   exchange,
                    "routingKey": routingKey,
                    "replyCode":  returned.ReplyCode,
                    "replyText":  returned.ReplyText,
                },
                errBrokerVerdict,
            )}

            return
        }

        if false == acked {
            outcome <- unackedPublishOutcome(true == channel.IsClosed(), nil != channelConnection && false == channelConnection.IsClosed(), instance.queue)

            return
        }

        outcome <- publishOutcome{}
    })

    if true == attempt.awaitTurn(ctx) {
        /* only the turn wait ran out, so nothing is torn down and a further attempt is worth making */
        return channel, publishDisposition{furtherAttemptMayRecover: true}, exception.NewError(
            "amqp publish did not reach the socket within the call timeout while earlier publishes on this transport still held it",
            map[string]any{"queue": instance.queue, "exchange": exchange, "routingKey": routingKey, "callTimeout": budget.String()},
            errPublishTimedOut,
        )
    }

    if true == attempt.awaitWrite() {
        result := <-outcome

        return channel, result.disposition, result.err
    }

    disposition, expiredErr := instance.resolveExpiredWrite(exchange, routingKey, channelConnection, attempt.written, outcome)

    return channel, disposition, expiredErr
}

/* unackedPublishOutcome tells a nack, an outage, from a channel death, which the client answers alike. */
func unackedPublishOutcome(channelClosed bool, connectionOpen bool, queue string) publishOutcome {
    if true == channelClosed {
        var verdict error
        if true == connectionOpen {
            verdict = errBrokerVerdict
        }

        return publishOutcome{
            disposition: publishDisposition{furtherAttemptMayRecover: true},
            err:         exception.NewError("amqp publish channel closed before the confirmation; the broker may hold the message, not retried in line", map[string]any{"queue": queue, "connectionOpen": connectionOpen}, verdict),
        }
    }

    return publishOutcome{
        disposition: publishDisposition{furtherAttemptMayRecover: true},
        err:         exception.NewError("amqp publish was nacked by the broker", map[string]any{"queue": queue}, errBrokerNack),
    }
}

func (instance *Transport) resolveExpiredWrite(
    exchange string,
    routingKey string,
    channelConnection *amqp091.Connection,
    written <-chan struct{},
    outcome <-chan publishOutcome,
) (publishDisposition, error) {
    if true == writeReturned(written) {
        result := <-outcome

        return result.disposition, result.err
    }

    return instance.abandonWedgedPublish(exchange, routingKey, channelConnection, written)
}

func (instance *Transport) abandonWedgedPublish(exchange string, routingKey string, channelConnection *amqp091.Connection, written <-chan struct{}) (publishDisposition, error) {
    verdict := instance.abandonWedgedWrite(&instance.mutex, func() publishOwnerState {
        return publishOwnerState{closing: instance.closing, ownsConnection: instance.ownsConnection || nil != instance.shared, connection: instance.connection}
    }, func() {
        instance.shared.letGo(instance.connection)

        /* let go of so the retry dials; closing the channels would park on the wedged write's mutex */
        instance.connection = nil
        instance.publishChannel = nil
        instance.publishReturns = nil
        instance.publishConnection = nil
        instance.consumeChannel = nil
    }, channelConnection, written)

    errorContext := map[string]any{
        "queue":       instance.queue,
        "exchange":    exchange,
        "routingKey":  routingKey,
        "callTimeout": instance.callTimeout.String(),
    }

    if nil != instance.shared {
        errorContext["connection"] = "shared"
    }

    switch verdict {
    case wedgedWriteWhileClosing:
        return publishDisposition{}, exception.NewError(
            "amqp publish did not return within the call timeout while the transport was closing",
            errorContext,
            errPublishTimedOut,
        )
    case wedgedWriteCut:
        return publishDisposition{channelFaulted: true, furtherAttemptMayRecover: true}, exception.NewError(
            "amqp publish did not return within the call timeout; the owned connection the write rode was torn down and is redialed on retry",
            errorContext,
            errPublishTimedOut,
        )
    case wedgedWriteCutUnfreed:
        /* not a channel fault: a reset would park on the mutex the write still holds */
        return publishDisposition{furtherAttemptMayRecover: true}, exception.NewError(
            "amqp publish did not return within the call timeout; the owned connection the write rides is being torn down but the write has not returned, the channel is left to end with it",
            errorContext,
            errPublishTimedOut,
        )
    }

    return publishDisposition{}, exception.NewError(
        "amqp publish did not return within the call timeout on a caller-owned connection; sends are refused until that write returns",
        errorContext,
        errPublishTimedOut,
    )
}

/* closes the cached channel only when it is the failed one, so a concurrent reopen survives */
func (instance *Transport) resetPublishChannel(failed *amqp091.Channel) {
    instance.mutex.Lock()

    if nil == instance.publishChannel || nil == failed || instance.publishChannel != failed {
        instance.mutex.Unlock()

        return
    }

    detached := instance.publishChannel
    instance.publishChannel = nil
    instance.publishReturns = nil
    instance.publishConnection = nil
    instance.mutex.Unlock()

    /* closed with the mutex released and under the join bound: the close is a socket RPC */
    _ = closeChannelsWithin(instance.joinBound, detached)
}

/* resetConsumeChannel closes only the lost channel, or two Receive loops would tear down each other's subscriptions. */
func (instance *Transport) resetConsumeChannel(failed *amqp091.Channel) {
    instance.mutex.Lock()

    if nil == instance.consumeChannel || nil == failed || instance.consumeChannel != failed {
        instance.mutex.Unlock()

        return
    }

    detached := instance.consumeChannel
    instance.consumeChannel = nil
    instance.mutex.Unlock()

    _ = closeChannelsWithin(instance.joinBound, detached)
}

/* subscribe returns the channel even when Consume refuses, so the retry resets exactly that one. */
func (instance *Transport) subscribe(ctx context.Context) (*amqp091.Channel, uint64, string, <-chan amqp091.Delivery, error) {
    channel, generation, channelErr := instance.ensureConsumeChannel(ctx)
    if nil != channelErr {
        return nil, 0, "", nil, channelErr
    }

    consumerTag := ConsumerTagPrefix + strconv.FormatUint(instance.consumerSequence.Add(1), 10)

    /* basic.consume waits on the broker's answer, so it is bounded as the open is; an unanswered one leaves the channel in an unknown state, so it is reset */
    start := startConsumer
    deliveries, timedOut, consumeErr := callWithinContext(ctx, instance.callTimeout, func() (<-chan amqp091.Delivery, error) {
        return start(channel, instance.queue, consumerTag)
    }, nil)
    var contextEnded *callContextEndedError
    if true == timedOut || true == errors.As(consumeErr, &contextEnded) {
        instance.resetConsumeChannel(channel)

        if true == timedOut {
            consumeErr = errConsumerCallTimedOut
        }

        return channel, generation, "", nil, exception.NewError("amqp consume was not answered", map[string]any{"queue": instance.queue, "callTimeout": instance.callTimeout.String()}, consumeErr)
    }

    if nil != consumeErr {
        return channel, generation, "", nil, exception.NewError("amqp consume failed", map[string]any{"queue": instance.queue}, consumeErr)
    }

    return channel, generation, consumerTag, deliveries, nil
}

/* releaseConsumer cancels the broker consumer of a subscription its runtime ended and requeues every delivery it pulled and never handed out, which the shared channel would otherwise hold unacked until the process exits. */
func (instance *Transport) releaseConsumer(
    runtimeInstance containercontract.Runtime,
    channel *amqp091.Channel,
    consumerTag string,
    deliveries <-chan amqp091.Delivery,
) {
    if nil == channel || "" == consumerTag {
        return
    }

    cancel := cancelConsumer
    _, timedOut, cancelErr := callWithin(instance.callTimeout, func() (struct{}, error) {
        return struct{}{}, cancel(channel, consumerTag)
    }, nil)
    if true == timedOut {
        cancelErr = errConsumerCallTimedOut
    }

    if nil != cancelErr {
        instance.logError(runtimeInstance, "amqp consumer cancel failed, closing its channel so the broker requeues its deliveries", exception.NewError("amqp consumer cancel failed", map[string]any{"queue": instance.queue, "consumerTag": consumerTag}, cancelErr))

        instance.resetConsumeChannel(channel)

        return
    }

    for delivery := range deliveries {
        instance.requeueWithheld(runtimeInstance, channel, delivery.DeliveryTag)
    }
}

func (instance *Transport) requeueWithheld(runtimeInstance containercontract.Runtime, channel *amqp091.Channel, tag uint64) {
    if nil == channel || true == instance.isClosing() {
        return
    }

    if nackErr := instance.nackChannel(channel, tag, true); nil != nackErr {
        instance.logError(runtimeInstance, "amqp requeue of a withheld delivery failed", nackErr)
    }
}

/* the Add is taken under the mutex closing is set under, so no loop starts after the join counted */
func (instance *Transport) startConsumeLoop(
    runtimeInstance containercontract.Runtime,
    channel *amqp091.Channel,
    generation uint64,
    consumerTag string,
    deliveries <-chan amqp091.Delivery,
    subscriptionInstance *subscription,
) bool {
    instance.mutex.Lock()

    if true == instance.closing {
        instance.mutex.Unlock()

        return false
    }

    instance.wait.Add(1)

    instance.mutex.Unlock()

    go func() {
        defer instance.wait.Done()

        instance.consumeLoop(runtimeInstance, channel, generation, consumerTag, deliveries, subscriptionInstance)
    }()

    return true
}

func (instance *Transport) consumeLoop(
    runtimeInstance containercontract.Runtime,
    channel *amqp091.Channel,
    generation uint64,
    consumerTag string,
    deliveries <-chan amqp091.Delivery,
    subscriptionInstance *subscription,
) {
    var endErr error
    defer func() {
        subscriptionInstance.end(endErr)
    }()

    out := subscriptionInstance.envelopes

    attempts := newReconnectAttempts(instance.reconnect)

    for {
        startedAt := time.Now()
        if forwardDone == instance.forwardDeliveries(runtimeInstance, channel, generation, deliveries, out) {
            if nil != runtimeInstance.Context().Err() && false == instance.isClosing() {
                instance.releaseConsumer(runtimeInstance, channel, consumerTag, deliveries)
            }

            return
        }

        if nil != runtimeInstance.Context().Err() || true == instance.isClosing() {
            return
        }

        if false == instance.subscribeRetryable() {
            if nil == runtimeInstance.Context().Err() && false == instance.isClosing() {
                reason := "the connection is gone with no dialer"
                if nil != instance.shared {
                    reason = "the shared connection is closed"
                }

                endErr = exception.NewError("amqp deliveries channel closed and "+reason, map[string]any{"queue": instance.queue}, nil)

                instance.logError(
                    runtimeInstance,
                    "amqp deliveries channel closed and "+reason+", consumer is stopping",
                    exception.NewError("amqp deliveries channel closed", map[string]any{"queue": instance.queue}, nil),
                )
            }

            return
        }

        instance.logError(
            runtimeInstance,
            "amqp deliveries channel closed, reconnecting",
            exception.NewError("amqp deliveries channel closed", map[string]any{"queue": instance.queue}, nil),
        )

        instance.resetConsumeChannel(channel)

        wait, waits := attempts.afterSubscription(time.Since(startedAt))
        if true == waits && false == instance.waitForRetry(runtimeInstance, wait) {
            return
        }

        reopenedChannel, reopenedGeneration, reopenedConsumerTag, reopenedDeliveries, reopenErr := instance.reopenConsume(runtimeInstance, attempts)
        if nil != reopenErr {
            if nil == runtimeInstance.Context().Err() && false == instance.isClosing() {
                endErr = reopenErr

                instance.logError(runtimeInstance, "amqp consumer failed to reopen its channel and is stopping", reopenErr)
            }

            return
        }

        channel = reopenedChannel
        generation = reopenedGeneration
        consumerTag = reopenedConsumerTag
        deliveries = reopenedDeliveries
    }
}

var transportDeadLetterMaxLengthRule = bound.Rule[int]{
    Name:             "TransportConfig.DeadLetterMaxLength",
    DefaultUnlimited: true,
    Minimum:          1,
}

var transportDeadLetterTtlRule = bound.Rule[time.Duration]{
    Name:             "TransportConfig.DeadLetterTtl",
    DefaultUnlimited: true,
    Minimum:          time.Millisecond,
    Maximum:          time.Duration(maxDelayExpirationMilliseconds) * time.Millisecond,
}

func resolveDeadLetterQueueArguments(config TransportConfig) (amqp091.Table, error) {
    maxLength, maxLengthErr := bound.Resolve(config.DeadLetterMaxLength, transportDeadLetterMaxLengthRule)
    if nil != maxLengthErr {
        return nil, maxLengthErr
    }

    ttl, ttlErr := bound.Resolve(config.DeadLetterTtl, transportDeadLetterTtlRule)
    if nil != ttlErr {
        return nil, ttlErr
    }

    if true == maxLength.Unlimited && true == ttl.Unlimited {
        return nil, nil
    }

    for _, capField := range []struct {
        name      string
        unlimited bool
    }{{transportDeadLetterMaxLengthRule.Name, maxLength.Unlimited}, {transportDeadLetterTtlRule.Name, ttl.Unlimited}} {
        if false == capField.unlimited && true == config.DeadLetterDisabled {
            return nil, exception.NewError(
                "amqp transport caps a dead-letter queue it does not declare",
                exceptioncontract.Context{"field": capField.name, "door": "TransportConfig.DeadLetterDisabled"},
                nil,
            )
        }
    }

    arguments := amqp091.Table{}

    if false == maxLength.Unlimited {
        arguments["x-max-length"] = int64(maxLength.Value)
    }

    if false == ttl.Unlimited {
        if 0 != ttl.Value%time.Millisecond {
            return nil, exception.NewError(
                "amqp transport dead-letter ttl is not a whole number of milliseconds",
                exceptioncontract.Context{"field": transportDeadLetterTtlRule.Name, "value": ttl.Value.String()},
                nil,
            )
        }

        arguments["x-message-ttl"] = ttl.Value.Milliseconds()
    }

    return arguments, nil
}

/* RabbitMQ parses the expiration as a 32-bit millisecond count */
const maxDelayExpirationMilliseconds = int64(math.MaxUint32)

var defaultDelayBuckets = []time.Duration{5 * time.Second, 1 * time.Minute, 10 * time.Minute, 1 * time.Hour}

/* each tier is broker topology a deployment migrates; eight tiers ten times apart span 1ms to about three hours */
const maxDelayBuckets = 8

func resolveDelayBuckets(buckets []time.Duration) []time.Duration {
    if 0 == len(buckets) {
        return append([]time.Duration(nil), defaultDelayBuckets...)
    }

    if maxDelayBuckets < len(buckets) {
        exception.Panic(
            exception.NewError(
                "amqp transport delay buckets exceed the maximum",
                map[string]any{
                    "buckets": len(buckets),
                    "maximum": maxDelayBuckets,
                },
                nil,
            ),
        )
    }

    resolved := make([]time.Duration, 0, len(buckets))
    previous := time.Duration(0)
    for _, bucket := range buckets {
        if 0 >= bucket || bucket <= previous {
            exception.Panic(
                exception.NewError(
                    "amqp transport delay buckets must be positive and strictly ascending",
                    map[string]any{
                        "bucket": bucket.String(),
                    },
                    nil,
                ),
            )
        }

        /* refused: the ttl clamps at 32 bits while the name keeps the full milliseconds */
        if time.Millisecond > bucket || bucket.Milliseconds() > maxDelayExpirationMilliseconds {
            exception.Panic(
                exception.NewError(
                    "amqp transport delay buckets must be between 1ms and the 32-bit millisecond wire limit",
                    map[string]any{
                        "bucket":              bucket.String(),
                        "maximumMilliseconds": maxDelayExpirationMilliseconds,
                    },
                    nil,
                ),
            )
        }

        /* a queue is named and its ttl written in whole milliseconds, so 1.2ms and 1.7ms would share one queue */
        if 0 != bucket%time.Millisecond {
            exception.Panic(
                exception.NewError(
                    "amqp transport delay buckets must be whole milliseconds",
                    map[string]any{"bucket": bucket.String()},
                    nil,
                ),
            )
        }

        resolved = append(resolved, bucket)
        previous = bucket
    }

    return resolved
}

/* delayBucketFor answers false below the smallest bucket, so a delay is never over-delayed. */
func delayBucketFor(buckets []time.Duration, delay time.Duration) (time.Duration, bool) {
    selected := time.Duration(0)
    found := false

    for _, bucket := range buckets {
        if bucket > delay {
            break
        }

        selected = bucket
        found = true
    }

    return selected, found
}

func delayBucketQueueName(delayQueue string, bucket time.Duration) string {
    return delayQueue + "." + strconv.FormatInt(bucket.Milliseconds(), 10) + "ms"
}

/* sharedPreciseDelayName carries the smallest bucket, the longest expiration the queue holds: under one name, a transport with a longer smallest bucket would stall the short delays of the others. The dash keeps it apart from every bucket queue of any set. */
func sharedPreciseDelayName(sharedDelayQueues string, smallestBucket time.Duration) string {
    return sharedDelayQueues + ".below-" + strconv.FormatInt(smallestBucket.Milliseconds(), 10) + "ms"
}

/* delayTarget answers the exchange, the routing key and the per-message expiration that park a message for a delay; a bucket queue carries a queue-level ttl, so its message takes no expiration. */
func (instance *Transport) delayTarget(delay time.Duration) (string, string, string) {
    bucket, hasBucket := delayBucketFor(instance.delayBuckets, delay)

    expiration := ""
    if false == hasBucket {
        expiration = strconv.FormatInt(delayExpirationMilliseconds(delay), 10)
    }

    if "" != instance.sharedDelayQueues {
        /* the routing key is the way back: the tier's queue dead-letters to the default exchange under the key the message was published with */
        if true == hasBucket {
            return delayBucketQueueName(instance.sharedDelayQueues, bucket), instance.queue, expiration
        }

        return sharedPreciseDelayName(instance.sharedDelayQueues, instance.delayBuckets[0]), instance.queue, expiration
    }

    delayQueue := instance.queue + instance.queueSuffixes.Delay
    if true == hasBucket {
        return "", delayBucketQueueName(delayQueue, bucket), expiration
    }

    return "", delayQueue, expiration
}

func delayExpirationMilliseconds(delay time.Duration) int64 {
    milliseconds := delay.Milliseconds()
    if 0 >= milliseconds {
        return 1
    }

    if milliseconds > maxDelayExpirationMilliseconds {
        return maxDelayExpirationMilliseconds
    }

    return milliseconds
}

func (instance *Transport) waitForRetry(
    runtimeInstance containercontract.Runtime,
    backoff time.Duration,
) bool {
    timer := time.NewTimer(backoff)
    defer timer.Stop()

    select {
    case <-timer.C:
        return true
    case <-runtimeInstance.Context().Done():
        return false
    case <-instance.closeSignal:
        return false
    }
}

func (instance *Transport) retrySubscribe(
    runtimeInstance containercontract.Runtime,
    attempts *reconnectAttempts,
    resetEachAttempt bool,
    logMessage string,
) (*amqp091.Channel, uint64, string, <-chan amqp091.Delivery, error) {
    for {
        channel, generation, consumerTag, deliveries, subscribeErr := instance.subscribe(runtimeInstance.Context())
        if nil == subscribeErr {
            return channel, generation, consumerTag, deliveries, nil
        }

        if nil != runtimeInstance.Context().Err() || true == instance.isClosing() {
            return nil, 0, "", nil, subscribeErr
        }

        if false == instance.subscribeRetryable() {
            return nil, 0, "", nil, subscribeErr
        }

        instance.logError(runtimeInstance, logMessage, subscribeErr)

        if true == resetEachAttempt {
            instance.resetConsumeChannel(channel)
        }

        if false == instance.waitForRetry(runtimeInstance, attempts.afterFailure()) {
            return nil, 0, "", nil, subscribeErr
        }
    }
}

func (instance *Transport) reopenConsume(
    runtimeInstance containercontract.Runtime,
    attempts *reconnectAttempts,
) (*amqp091.Channel, uint64, string, <-chan amqp091.Delivery, error) {
    return instance.retrySubscribe(runtimeInstance, attempts, true, "amqp reconnect attempt failed, backing off")
}

func (instance *Transport) republish(
    runtimeInstance containercontract.Runtime,
    channel *amqp091.Channel,
    stamp DeliveryStamp,
    envelopeInstance messagebuscontract.Envelope,
) error {
    /* through the default exchange to the queue itself, as the delayed requeue and the replay go: another queue bound to the transport's exchange must not receive the retry */
    expiration := ""
    exchange, routingKey := "", instance.queue

    if delayStamp, hasDelay := melodymessagebus.LastStampOfType[melodymessagebus.DelayStamp](envelopeInstance); true == hasDelay && 0 < delayStamp.Delay {
        exchange, routingKey, expiration = instance.delayTarget(delayStamp.Delay)
    }

    instance.warnDroppedRequeueHeaders(runtimeInstance, envelopeInstance)

    publishing, buildErr := instance.buildPublishing(envelopeInstance, expiration, true)
    if nil != buildErr {
        /* a serialization failure is deterministic, so it is not retried */
        return instance.rejectUncountedRequeue(runtimeInstance, channel, stamp, "amqp requeue re-publish build failed", buildErr, true)
    }

    if publishErr := instance.publishRequeue(runtimeInstance, exchange, routingKey, publishing); nil != publishErr {
        return instance.rejectUncountedRequeue(runtimeInstance, channel, stamp, "amqp requeue re-publish failed", publishErr, false)
    }

    if stamp.Generation != instance.currentGeneration() {
        return nil
    }

    return instance.ackChannel(channel, stamp.Tag)
}

func (instance *Transport) publishRequeue(
    runtimeInstance containercontract.Runtime,
    exchange string,
    routingKey string,
    publishing amqp091.Publishing,
) error {
    var lastErr error

    for attempt := 0; attempt < instance.republishAttempts; attempt++ {
        if 0 < attempt {
            if false == instance.waitForRetry(runtimeInstance, instance.reconnect.Delay(attempt)) {
                return lastErr
            }
        }

        recoverable, publishErr := instance.publishRecoverable(runtimeInstance.Context(), exchange, routingKey, publishing)
        if nil == publishErr {
            return nil
        }

        lastErr = publishErr

        if false == recoverable {
            return lastErr
        }

        if attempt+1 < instance.republishAttempts {
            instance.logError(runtimeInstance, "amqp requeue re-publish failed, retrying with the advanced retry counters", publishErr)
        }
    }

    return lastErr
}

func (instance *Transport) rejectUncountedRequeue(
    runtimeInstance containercontract.Runtime,
    channel *amqp091.Channel,
    stamp DeliveryStamp,
    message string,
    cause error,
    deterministic bool,
) error {
    if true == instance.isClosing() || nil != runtimeInstance.Context().Err() {
        instance.logError(runtimeInstance, message+", leaving the delivery unacked for redelivery", cause)

        return cause
    }

    /* with a dead-letter queue the delivery is routed there; without one it goes back, at the cost of its counts, unless the failure is one every redelivery would meet again */
    requeue := requeueOnRejectedRepublish(instance.deadLetter, deterministic)

    rejectMessage := message + ", dead-lettering rather than returning it uncounted"
    if true == requeue {
        rejectMessage = message + ", returning it to the queue with the counts it arrived with (no dead-letter queue configured, so refusing it outright would destroy it)"
    } else if false == instance.deadLetter {
        rejectMessage = message + ", discarding it: every redelivery would fail the same build without advancing its counts, and no dead-letter queue is configured"
    }

    instance.logError(runtimeInstance, rejectMessage, cause)

    if stamp.Generation != instance.currentGeneration() {
        return cause
    }

    if nackErr := instance.nackChannel(channel, stamp.Tag, requeue); nil != nackErr {
        return nackErr
    }

    if true == requeue {
        return nil
    }

    return exception.NewError("amqp requeue was not performed, the delivery was rejected without requeue", map[string]any{"deadLettered": instance.deadLetter}, cause)
}

/* requeueOnRejectedRepublish requeues without a dead-letter exchange, where a reject would discard the message, unless the failure is deterministic, where a requeue would only loop it uncounted. */
func requeueOnRejectedRepublish(deadLetter bool, deterministic bool) bool {
    return false == deadLetter && false == deterministic
}

func (instance *Transport) consumeChannelForAck() (*amqp091.Channel, uint64) {
    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    /* a closed channel counts as absent, so the message redelivers on the next generation */
    if nil != instance.consumeChannel && true == instance.consumeChannel.IsClosed() {
        return nil, instance.consumeGeneration
    }

    return instance.consumeChannel, instance.consumeGeneration
}

func (instance *Transport) isClosing() bool {
    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    return instance.closing
}

func (instance *Transport) connectionAlive() bool {
    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    return nil != instance.connection && false == instance.connection.IsClosed()
}

/* rides answers whether a cached channel's connection may take another write; only a neighbour's cut of a shared connection ends one before the client closes the channel */
func (instance *Transport) rides(connection *amqp091.Connection) bool {
    return nil == instance.shared || true == instance.shared.carries(connection)
}

func (instance *Transport) publishRetryable() bool {
    if true == instance.isClosing() {
        return false
    }

    if nil != instance.shared {
        return false == instance.shared.isClosed()
    }

    if nil != instance.dialer {
        return true
    }

    return instance.connectionAlive()
}

/* a lost channel on a live static connection is recoverable; only a gone connection with no dialer is terminal */
func (instance *Transport) subscribeRetryable() bool {
    if true == instance.isClosing() {
        return false
    }

    if nil != instance.shared {
        return false == instance.shared.isClosed()
    }

    if nil != instance.dialer {
        return true
    }

    return instance.connectionAlive()
}

func (instance *Transport) currentGeneration() uint64 {
    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    return instance.consumeGeneration
}

/* stamped with the carrying channel's generation: a closing channel still drains deliveries after a reconnect */
func (instance *Transport) forwardDeliveries(
    runtimeInstance containercontract.Runtime,
    channel *amqp091.Channel,
    generation uint64,
    deliveries <-chan amqp091.Delivery,
    out chan messagebuscontract.Envelope,
) forwardReason {
    for {
        select {
        case <-runtimeInstance.Context().Done():
            return forwardDone
        case <-instance.closeSignal:
            return forwardDone
        case delivery, open := <-deliveries:
            if false == open {
                return forwardChannelLost
            }

            envelopeInstance, decodeErr := instance.decode(delivery, generation)
            if nil != decodeErr {
                poisonMessage := "amqp message decode failed, dead-lettering"
                if false == instance.deadLetter {
                    poisonMessage = "amqp message decode failed, dropping (no dead-letter queue configured)"
                }
                instance.logError(runtimeInstance, poisonMessage, decodeErr)

                nackErr := instance.nackChannel(channel, delivery.DeliveryTag, false)
                if nil != nackErr {
                    instance.logError(runtimeInstance, "amqp nack failed", nackErr)
                }

                continue
            }

            instance.warnSkippedApplicationHeaders(runtimeInstance, delivery.Headers)

            select {
            case out <- envelopeInstance:
            case <-runtimeInstance.Context().Done():
                instance.requeueWithheld(runtimeInstance, channel, delivery.DeliveryTag)

                return forwardDone
            case <-instance.closeSignal:
                return forwardDone
            }
        }
    }
}

/* messageTypeHeader reads a long string or, from a foreign producer, a byte array. */
func messageTypeHeader(headers amqp091.Table) string {
    switch value := headers[HeaderMessageType].(type) {
    case string:
        return value
    case []byte:
        return string(value)
    default:
        return ""
    }
}

/* decode answers a serializer panic as a decode error rather than ending the process. */
func (instance *Transport) decode(delivery amqp091.Delivery, generation uint64) (envelopeInstance messagebuscontract.Envelope, decodeErr error) {
    defer func() {
        if recovered := recover(); nil != recovered {
            envelopeInstance = nil
            decodeErr = exception.NewError(
                "amqp message decode panicked",
                map[string]any{"queue": instance.queue, "messageType": messageTypeHeader(delivery.Headers), "panic": fmt.Sprint(recovered)},
                exception.PanicCause(recovered),
            )
        }
    }()

    typeName := messageTypeHeader(delivery.Headers)
    if "" == typeName {
        return nil, exception.NewError(
            "amqp delivery is missing the message type header",
            map[string]any{"queue": instance.queue, "headerType": fmt.Sprintf("%T", delivery.Headers[HeaderMessageType])},
            nil,
        )
    }

    target, exists := instance.registry.New(typeName)
    if false == exists {
        return nil, exception.NewError(
            "amqp message type is not registered",
            map[string]any{"messageType": typeName, "queue": instance.queue},
            nil,
        )
    }

    deserializeErr := instance.serializer.Deserialize(delivery.Body, target)
    if nil != deserializeErr {
        return nil, deserializeErr
    }

    message := reflect.ValueOf(target).Elem().Interface()

    applicationHeaders := applicationHeadersFromDelivery(delivery.Headers)
    receivedHeaderBytes := 0
    receivedHeaderNameLength := 0
    for name, value := range applicationHeaders {
        receivedHeaderBytes += len(name) + len(value)
        receivedHeaderNameLength = max(receivedHeaderNameLength, len(name))
    }

    stamps := []messagebuscontract.Stamp{
        DeliveryStamp{
            Tag:                      delivery.DeliveryTag,
            Redelivered:              delivery.Redelivered,
            Generation:               generation,
            receivedHeaderCount:      len(applicationHeaders),
            receivedHeaderBytes:      receivedHeaderBytes,
            receivedHeaderNameLength: receivedHeaderNameLength,
        },
        melodymessagebus.ReceivedStamp{TransportName: instance.queue},
    }

    if count := redeliveryCountFromHeader(delivery.Headers); 0 < count {
        stamps = append(stamps, melodymessagebus.RedeliveryStamp{Count: count})
    }

    if count := deadLetterAttemptCountFromHeader(delivery.Headers); 0 < count {
        stamps = append(stamps, melodymessagebus.DeadLetterAttemptStamp{Count: count})
    }

    if count := intFromHeader(delivery.Headers, HeaderOutageRetryCount); 0 < count {
        stamps = append(stamps, melodymessagebus.OutageRetryStamp{Count: count, Since: outageRetrySinceFromHeader(delivery.Headers)})
    }

    if "" != delivery.MessageId {
        stamps = append(stamps, melodymessagebus.MessageIdStamp{MessageId: delivery.MessageId})
    }

    if 0 < len(applicationHeaders) {
        stamps = append(stamps, melodymessagebus.HeadersStamp{Headers: applicationHeaders})
    }

    return melodymessagebus.NewEnvelope(message, stamps), nil
}

/* reads every prefixed string header the write rule admits, so a requeue never meets one it cannot write */
func applicationHeadersFromDelivery(headers amqp091.Table) map[string]string {
    applicationHeaders := map[string]string{}

    for key, value := range headers {
        name, prefixed := strings.CutPrefix(key, ApplicationHeaderPrefix)
        if false == prefixed {
            continue
        }

        if text, isText := value.(string); true == isText && true == melodymessagebus.IsWritableHeader(name, text) {
            applicationHeaders[name] = text
        }
    }

    return applicationHeaders
}

/* warnSkippedApplicationHeaders names each prefixed header it skipped, of another amqp type or failing the write rule, never its value. */
func (instance *Transport) warnSkippedApplicationHeaders(runtimeInstance containercontract.Runtime, headers amqp091.Table) {
    for key, value := range headers {
        name, prefixed := strings.CutPrefix(key, ApplicationHeaderPrefix)
        if false == prefixed {
            continue
        }

        text, isText := value.(string)
        if true == isText && true == melodymessagebus.IsWritableHeader(name, text) {
            continue
        }

        if false == isText {
            instance.logWarning(
                runtimeInstance,
                "amqp delivery header is not a string, skipped",
                map[string]any{"queue": instance.queue, "header": key, "headerType": fmt.Sprintf("%T", value)},
            )

            continue
        }

        instance.logWarning(
            runtimeInstance,
            "amqp delivery header fails the header rule, skipped",
            map[string]any{"queue": instance.queue, "header": key},
        )
    }
}

func redeliveryCountFromHeader(headers amqp091.Table) int {
    return intFromHeader(headers, HeaderRedeliveryCount)
}

func deadLetterAttemptCountFromHeader(headers amqp091.Table) int {
    return intFromHeader(headers, HeaderDeadLetterAttemptCount)
}

/* outageRetrySinceFromHeader answers the zero time for a value the transport does not write, which the consumer anchors at its own clock. */
func outageRetrySinceFromHeader(headers amqp091.Table) time.Time {
    milliseconds, isInteger := headers[HeaderOutageRetrySince].(int64)
    if false == isInteger || 0 >= milliseconds {
        return time.Time{}
    }

    return time.UnixMilli(milliseconds).UTC()
}

/* intFromHeader clamps rather than converts: a wrapped foreign count would read as zero and reset the retry accounting. */
func intFromHeader(headers amqp091.Table, key string) int {
    raw, exists := headers[key]
    if false == exists {
        return 0
    }

    switch typed := raw.(type) {
    case int:
        return clampHeaderCount(int64(typed))
    case int8:
        return clampHeaderCount(int64(typed))
    case int16:
        return clampHeaderCount(int64(typed))
    case int32:
        return clampHeaderCount(int64(typed))
    case int64:
        return clampHeaderCount(typed)
    case uint:
        return clampHeaderUnsigned(uint64(typed))
    case uint8:
        return clampHeaderCount(int64(typed))
    case uint16:
        return clampHeaderCount(int64(typed))
    case uint32:
        return clampHeaderCount(int64(typed))
    case uint64:
        return clampHeaderUnsigned(typed)
    case float32:
        return clampHeaderFloat(float64(typed))
    case float64:
        return clampHeaderFloat(typed)
    case string:
        return countFromHeaderText(typed)
    case []byte:
        return countFromHeaderText(string(typed))
    case amqp091.Decimal:
        value := int64(typed.Value)
        for scale := uint8(0); scale < typed.Scale; scale = scale + 1 {
            value = value / 10
        }

        return clampHeaderCount(value)
    case nil:
        return 0
    default:
        return math.MaxInt
    }
}

func countFromHeaderText(text string) int {
    parsed, parseErr := strconv.ParseInt(strings.TrimSpace(text), 10, 64)
    if nil != parseErr {
        return math.MaxInt
    }

    return clampHeaderCount(parsed)
}

func clampHeaderCount(value int64) int {
    if 0 > value {
        return 0
    }

    if value > int64(math.MaxInt) {
        return math.MaxInt
    }

    return int(value)
}

func clampHeaderUnsigned(value uint64) int {
    if value > uint64(math.MaxInt) {
        return math.MaxInt
    }

    return int(value)
}

/* a NaN fails both range checks and reads as zero */
func clampHeaderFloat(value float64) int {
    if false == (0 <= value) {
        return 0
    }

    if value >= float64(math.MaxInt) {
        return math.MaxInt
    }

    return int(value)
}

func (instance *Transport) ensurePublishChannel(ctx context.Context) (*amqp091.Channel, <-chan amqp091.Return, *amqp091.Connection, error) {
    instance.mutex.Lock()
    closing := instance.closing
    wedged := instance.wedged
    existing := instance.publishChannel
    existingReturns := instance.publishReturns
    existingConnection := instance.publishConnection
    instance.mutex.Unlock()

    if true == closing {
        return nil, nil, nil, exception.NewError("amqp transport is closing", nil, melodymessagebus.ErrTransportClosing)
    }

    if true == wedged {
        return nil, nil, nil, exception.NewError(
            "amqp publish is refused: an earlier write is still blocked on this connection",
            map[string]any{"queue": instance.queue},
            errPublishTimedOut,
        )
    }

    if nil != existing && false == existing.IsClosed() && true == instance.rides(existingConnection) {
        return existing, existingReturns, existingConnection, nil
    }

    connection, connectErr := instance.connect(ctx)
    if nil != connectErr {
        return nil, nil, nil, connectErr
    }

    channel, channelErr := instance.openChannelWithin(ctx, connection, func(channel *amqp091.Channel) error {
        if topologyErr := instance.declareTopology(channel); nil != topologyErr {
            return topologyErr
        }

        if confirmErr := channel.Confirm(false); nil != confirmErr {
            return exception.NewError("amqp confirm mode failed", map[string]any{"queue": instance.queue}, confirmErr)
        }

        return nil
    })
    if nil != channelErr {
        return nil, nil, nil, channelErr
    }

    returns := channel.NotifyReturn(make(chan amqp091.Return, instance.publishReturnBuffer))

    instance.mutex.Lock()

    if true == instance.closing {
        instance.mutex.Unlock()
        instance.closeSurplusChannel(channel)

        return nil, nil, nil, exception.NewError("amqp transport is closing", nil, melodymessagebus.ErrTransportClosing)
    }

    if nil != instance.publishChannel && false == instance.publishChannel.IsClosed() && true == instance.rides(instance.publishConnection) {
        cached := instance.publishChannel
        cachedReturns := instance.publishReturns
        cachedConnection := instance.publishConnection
        instance.mutex.Unlock()

        /* closed with the mutex released: the close is a socket RPC */
        instance.closeSurplusChannel(channel)

        return cached, cachedReturns, cachedConnection, nil
    }

    instance.publishChannel = channel
    instance.publishReturns = returns
    instance.publishConnection = connection
    instance.mutex.Unlock()

    return channel, returns, connection, nil
}

/* the client's channel calls take no context and wait on a broker that may not be reading the connection */
func (instance *Transport) openChannelWithin(ctx context.Context, connection *amqp091.Connection, setup func(*amqp091.Channel) error) (*amqp091.Channel, error) {
    channel, verdict, openErr := instance.channelOpens.openWithin(ctx, instance.callTimeout, connection, func() (*amqp091.Channel, error) {
        return openReadiedChannel(connection, setup, func(channelErr error) error {
            return exception.NewError("amqp channel open failed", map[string]any{"queue": instance.queue}, channelErr)
        })
    })

    switch verdict {
    case channelOpenRefused:
        return nil, exception.NewError("amqp channel open is refused: an earlier open on this connection is still unanswered", map[string]any{"queue": instance.queue}, ErrChannelOpenPending)
    case channelOpenTimedOut:
        return nil, exception.NewError("amqp channel open was not answered within the call timeout", map[string]any{"queue": instance.queue, "callTimeout": instance.callTimeout.String()}, errChannelOpenTimedOut)
    case channelOpenLeft:
        return nil, exception.NewError("amqp channel open was left by the caller's context", map[string]any{"queue": instance.queue}, openErr)
    }

    return channel, openErr
}

/* a broker that does not answer the close is left to the close's own goroutine */
func (instance *Transport) closeSurplusChannel(channel *amqp091.Channel) {
    _ = closeChannelsWithin(instance.callTimeout, channel)
}

func openReadiedChannel(connection *amqp091.Connection, setup func(*amqp091.Channel) error, channelOpenFailed func(error) error) (*amqp091.Channel, error) {
    channel, channelErr := connection.Channel()
    if nil != channelErr {
        return nil, channelOpenFailed(channelErr)
    }

    if setupErr := setup(channel); nil != setupErr {
        _ = channel.Close()

        return nil, setupErr
    }

    return channel, nil
}

/* the generation is read in the channel's own hold, since a later read could be a newer channel's */
func (instance *Transport) ensureConsumeChannel(ctx context.Context) (*amqp091.Channel, uint64, error) {
    instance.mutex.Lock()
    closing := instance.closing
    existing := instance.consumeChannel
    existingConnection := instance.consumeConnection
    existingGeneration := instance.consumeGeneration
    instance.mutex.Unlock()

    if true == closing {
        return nil, 0, exception.NewError("amqp transport is closing", nil, melodymessagebus.ErrTransportClosing)
    }

    if nil != existing && false == existing.IsClosed() && true == instance.rides(existingConnection) {
        return existing, existingGeneration, nil
    }

    connection, connectErr := instance.connect(ctx)
    if nil != connectErr {
        return nil, 0, connectErr
    }

    channel, channelErr := instance.openChannelWithin(ctx, connection, func(channel *amqp091.Channel) error {
        if topologyErr := instance.declareTopology(channel); nil != topologyErr {
            return topologyErr
        }

        if qosErr := channel.Qos(instance.prefetch, 0, false); nil != qosErr {
            return exception.NewError("amqp qos failed", map[string]any{"queue": instance.queue}, qosErr)
        }

        return nil
    })
    if nil != channelErr {
        return nil, 0, channelErr
    }

    instance.mutex.Lock()

    if true == instance.closing {
        instance.mutex.Unlock()
        instance.closeSurplusChannel(channel)

        return nil, 0, exception.NewError("amqp transport is closing", nil, melodymessagebus.ErrTransportClosing)
    }

    if nil != instance.consumeChannel && false == instance.consumeChannel.IsClosed() && true == instance.rides(instance.consumeConnection) {
        cached := instance.consumeChannel
        cachedGeneration := instance.consumeGeneration
        instance.mutex.Unlock()

        instance.closeSurplusChannel(channel)

        return cached, cachedGeneration, nil
    }

    instance.consumeChannel = channel
    instance.consumeConnection = connection
    instance.consumeGeneration++
    generation := instance.consumeGeneration
    instance.mutex.Unlock()

    return channel, generation, nil
}

func (instance *Transport) declareTopology(channel *amqp091.Channel) error {
    queueArgs := amqp091.Table{}

    if true == instance.deadLetter {
        deadLetterExchange := instance.queue + instance.queueSuffixes.DeadLetterExchange
        deadLetterQueue := instance.queue + instance.queueSuffixes.DeadLetterQueue

        exchangeErr := channel.ExchangeDeclare(deadLetterExchange, "fanout", true, false, false, false, nil)
        if nil != exchangeErr {
            return exception.NewError("amqp dead-letter exchange declare failed", map[string]any{"queue": instance.queue, "exchange": deadLetterExchange}, exchangeErr)
        }

        _, queueErr := channel.QueueDeclare(deadLetterQueue, true, false, false, false, instance.deadLetterQueueArgs)
        if nil != queueErr {
            queueContext := map[string]any{"queue": deadLetterQueue}

            var brokerErr *amqp091.Error
            if true == errors.As(queueErr, &brokerErr) && amqp091.PreconditionFailed == brokerErr.Code {
                queueContext["fields"] = []string{transportDeadLetterMaxLengthRule.Name, transportDeadLetterTtlRule.Name}
            }

            return exception.NewError("amqp dead-letter queue declare failed", queueContext, queueErr)
        }

        bindErr := channel.QueueBind(deadLetterQueue, "", deadLetterExchange, false, nil)
        if nil != bindErr {
            return exception.NewError("amqp dead-letter queue bind failed", map[string]any{"queue": deadLetterQueue, "exchange": deadLetterExchange}, bindErr)
        }

        queueArgs["x-dead-letter-exchange"] = deadLetterExchange
    }

    if "" != instance.exchange {
        exchangeErr := channel.ExchangeDeclare(instance.exchange, instance.exchangeKind, true, false, false, false, nil)
        if nil != exchangeErr {
            return exception.NewError("amqp exchange declare failed", map[string]any{"exchange": instance.exchange}, exchangeErr)
        }
    }

    _, queueErr := channel.QueueDeclare(instance.queue, true, false, false, false, queueArgs)
    if nil != queueErr {
        queueContext := map[string]any{"queue": instance.queue}

        /* a queue declared earlier without the dead-letter argument answers 406 to the default declare */
        var brokerErr *amqp091.Error
        if true == instance.deadLetter && true == errors.As(queueErr, &brokerErr) && amqp091.PreconditionFailed == brokerErr.Code {
            queueContext["door"] = "TransportConfig.DeadLetterDisabled"
        }

        return exception.NewError("amqp queue declare failed", queueContext, queueErr)
    }

    if delayErr := instance.declareDelayTopology(channel); nil != delayErr {
        return delayErr
    }

    if "" != instance.exchange {
        bindErr := channel.QueueBind(instance.queue, instance.routingKey, instance.exchange, false, nil)
        if nil != bindErr {
            return exception.NewError("amqp queue bind failed", map[string]any{"queue": instance.queue, "exchange": instance.exchange, "routingKey": instance.routingKey}, bindErr)
        }
    }

    return nil
}

func (instance *Transport) declareDelayTopology(channel *amqp091.Channel) error {
    if "" != instance.sharedDelayQueues {
        return instance.declareSharedDelayTopology(channel)
    }

    delayQueue := instance.queue + instance.queueSuffixes.Delay
    _, delayQueueErr := channel.QueueDeclare(delayQueue, true, false, false, false, amqp091.Table{
        "x-dead-letter-exchange":    "",
        "x-dead-letter-routing-key": instance.queue,
    })
    if nil != delayQueueErr {
        return exception.NewError("amqp delay queue declare failed", map[string]any{"queue": delayQueue}, delayQueueErr)
    }

    /* one queue per bucket: RabbitMQ expires only a queue's head, so mixed ttls would stall short delays */
    for _, bucket := range instance.delayBuckets {
        bucketQueue := delayBucketQueueName(instance.queue+instance.queueSuffixes.Delay, bucket)

        bucketTtl := delayExpirationMilliseconds(bucket)

        _, bucketQueueErr := channel.QueueDeclare(bucketQueue, true, false, false, false, amqp091.Table{
            "x-message-ttl":             bucketTtl,
            "x-dead-letter-exchange":    "",
            "x-dead-letter-routing-key": instance.queue,
        })
        if nil != bucketQueueErr {
            return exception.NewError("amqp delay bucket queue declare failed", map[string]any{"queue": bucketQueue}, bucketQueueErr)
        }
    }

    return nil
}

/* every name carries the ttl its queue is declared with, so transports with different buckets add tiers to one set and never declare one queue two ways */
func (instance *Transport) declareSharedDelayTopology(channel *amqp091.Channel) error {
    declareErr := declareSharedDelayTier(channel, sharedPreciseDelayName(instance.sharedDelayQueues, instance.delayBuckets[0]), amqp091.Table{
        "x-dead-letter-exchange": "",
    })
    if nil != declareErr {
        return declareErr
    }

    for _, bucket := range instance.delayBuckets {
        bucketErr := declareSharedDelayTier(channel, delayBucketQueueName(instance.sharedDelayQueues, bucket), amqp091.Table{
            "x-message-ttl":          delayExpirationMilliseconds(bucket),
            "x-dead-letter-exchange": "",
        })
        if nil != bucketErr {
            return bucketErr
        }
    }

    return nil
}

/* the exchange is a fanout of the queue's own name: a publish straight to the queue would carry the tier's name as its routing key, and the way back would be lost */
func declareSharedDelayTier(channel *amqp091.Channel, name string, arguments amqp091.Table) error {
    if exchangeErr := channel.ExchangeDeclare(name, amqp091.ExchangeFanout, true, false, false, false, nil); nil != exchangeErr {
        return exception.NewError("amqp shared delay exchange declare failed", map[string]any{"exchange": name, "field": sharedDelayQueuesField}, exchangeErr)
    }

    if _, queueErr := channel.QueueDeclare(name, true, false, false, false, arguments); nil != queueErr {
        return exception.NewError("amqp shared delay queue declare failed", map[string]any{"queue": name, "field": sharedDelayQueuesField}, queueErr)
    }

    if bindErr := channel.QueueBind(name, "", name, false, nil); nil != bindErr {
        return exception.NewError("amqp shared delay queue bind failed", map[string]any{"queue": name, "exchange": name, "field": sharedDelayQueuesField}, bindErr)
    }

    return nil
}

func messageTypeName(message any) string {
    messageType := reflect.TypeOf(message)
    if nil == messageType {
        return "<nil>"
    }

    return messageType.String()
}

func (instance *Transport) logWarning(runtimeInstance containercontract.Runtime, message string, warningContext map[string]any) {
    defer containLoggerPanic("amqp transport")

    logger := logging.LoggerFromRuntime(runtimeInstance)

    logger.Warning(message, warningContext)
}

func (instance *Transport) logError(runtimeInstance containercontract.Runtime, message string, err error) {
    defer containLoggerPanic("amqp transport")

    logger := logging.LoggerFromRuntime(runtimeInstance)

    logger.Error(message, exception.LogContext(err, exception.LogContextOptions{}))
}

/* teardownStretchWithin answers the smaller of the remaining deadline and the stretch's bound, never a pre-divided share. */
func teardownStretchWithin(closeContext context.Context, packageBound time.Duration) time.Duration {
    if nil != closeContext.Err() {
        return 0
    }

    deadline, hasDeadline := closeContext.Deadline()
    if false == hasDeadline {
        return packageBound
    }

    remaining := time.Until(deadline)
    if 0 >= remaining {
        return 0
    }

    return min(remaining, packageBound)
}

/* CarriesOutageRetry answers true: a requeue writes the outage retry state as headers. */
func (instance *Transport) CarriesOutageRetry() bool {
    return true
}

var (
    _ messagebuscontract.Transport          = (*Transport)(nil)
    _ messagebuscontract.OutageRetryCarrier = (*Transport)(nil)
)

func (instance *Transport) dialAttempt() string {
    if true == instance.connectedOnce {
        return "reconnect"
    }

    return "first"
}
