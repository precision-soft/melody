package http

import (
    "context"
    "errors"
    "fmt"
    "reflect"
    "sync"
    "sync/atomic"

    "github.com/precision-soft/melody/v4/bound"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
    "github.com/precision-soft/melody/v4/internal"
    "github.com/precision-soft/melody/v4/logging"
    loggingcontract "github.com/precision-soft/melody/v4/logging/contract"
)

type ServerSentEventBackplane interface {
    /* Publish replicates one event to the other nodes under the caller's runtime: a done context is refused before the event is encoded, and the backplane's own call timeout caps the round trip within that context. */
    Publish(runtimeInstance containercontract.Runtime, topic string, event ServerSentEvent) error

    CloseWithContext(closeContext context.Context) error
}

/* ServerSentEventHubConfig is what the hub declares at construction; the zero value is the default. */
type ServerSentEventHubConfig struct {
    /* SubscriberBuffer is the capacity of every subscriber's channel, the events a slow reader can lag behind before the hub drops for it: 16 by default, at least 1, unlimited refused. */
    SubscriberBuffer bound.Count

    /* MaxSubscribers caps the subscribers of the whole hub: unlimited when left out, at least 1; a subscription past it answers ErrServerSentEventHubFull. The count that protects a process from one client is per account, which the application keeps. */
    MaxSubscribers bound.Count

    /* MaxSubscribersPerTopic caps the subscribers of one topic: unlimited when left out, at least 1; a subscription past it answers ErrServerSentEventHubFull. */
    MaxSubscribersPerTopic bound.Count

    /* Overflow is what a subscriber whose channel is full meets, ServerSentEventOverflowDrop when left out. */
    Overflow ServerSentEventOverflow

    /* Logger is the journal the hub files its own failures into: a failed backplane publish, a subscriber's first dropped event, a subscriber disconnected on overflow; nil is the emergency logger, a typed nil is refused. */
    Logger loggingcontract.Logger
}

/* ServerSentEventOverflow names what the hub does for a subscriber whose channel is full. */
type ServerSentEventOverflow string

const (
    /* ServerSentEventOverflowDrop drops the event for the full subscriber alone, counted, with one warning at its first drop. */
    ServerSentEventOverflowDrop ServerSentEventOverflow = "drop"

    /* ServerSentEventOverflowDisconnect closes the full subscriber's channel and removes it from the hub, with one warning, so its client reconnects instead of missing events without knowing. */
    ServerSentEventOverflowDisconnect ServerSentEventOverflow = "disconnect"
)

/* ErrServerSentEventHubFull is in the chain of a subscription refused at MaxSubscribers or MaxSubscribersPerTopic. */
var ErrServerSentEventHubFull = errors.New("server sent event hub is full")

var serverSentEventMaxSubscribersRule = bound.Rule[int]{
    Name:             "ServerSentEventHubConfig.MaxSubscribers",
    DefaultUnlimited: true,
    Minimum:          1,
}

var serverSentEventMaxSubscribersPerTopicRule = bound.Rule[int]{
    Name:             "ServerSentEventHubConfig.MaxSubscribersPerTopic",
    DefaultUnlimited: true,
    Minimum:          1,
}

func resolveServerSentEventOverflow(value ServerSentEventOverflow, parent ServerSentEventOverflow, field string) (ServerSentEventOverflow, error) {
    switch value {
    case "":
        return parent, nil
    case ServerSentEventOverflowDrop, ServerSentEventOverflowDisconnect:
        return value, nil
    default:
        return "", exception.NewError(
            "the server-sent event overflow policy is unknown",
            exceptioncontract.Context{
                "field": field,
                "value": string(value),
            },
            nil,
        )
    }
}

var serverSentEventSubscriberBufferRule = bound.Rule[int]{
    Name:    "ServerSentEventHubConfig.SubscriberBuffer",
    Default: defaultServerSentEventBufferSize,
    Minimum: 1,
}

/* NewServerSentEventHub resolves the configuration and builds the hub; a refused field panics naming it. */
func NewServerSentEventHub(config ServerSentEventHubConfig) *ServerSentEventHub {
    subscriberBuffer, subscriberBufferErr := bound.Resolve(config.SubscriberBuffer, serverSentEventSubscriberBufferRule)
    if nil != subscriberBufferErr {
        exception.Panic(exception.FromError(subscriberBufferErr))
    }

    maxSubscribers, maxSubscribersErr := bound.Resolve(config.MaxSubscribers, serverSentEventMaxSubscribersRule)
    if nil != maxSubscribersErr {
        exception.Panic(exception.FromError(maxSubscribersErr))
    }

    maxSubscribersPerTopic, maxSubscribersPerTopicErr := bound.Resolve(config.MaxSubscribersPerTopic, serverSentEventMaxSubscribersPerTopicRule)
    if nil != maxSubscribersPerTopicErr {
        exception.Panic(exception.FromError(maxSubscribersPerTopicErr))
    }

    overflow, overflowErr := resolveServerSentEventOverflow(config.Overflow, ServerSentEventOverflowDrop, "ServerSentEventHubConfig.Overflow")
    if nil != overflowErr {
        exception.Panic(exception.FromError(overflowErr))
    }

    logger, loggerErr := logging.ResolveOptionalLogger(config.Logger, "server sent event hub", "ServerSentEventHubConfig.Logger")
    if nil != loggerErr {
        exception.Panic(exception.FromError(loggerErr))
    }

    return &ServerSentEventHub{
        subscribersByTopic:     make(map[string]map[*ServerSentEventSubscriber]struct{}),
        subscriberBuffer:       subscriberBuffer.Value,
        maxSubscribers:         maxSubscribers.Value,
        maxSubscribersPerTopic: maxSubscribersPerTopic.Value,
        overflow:               overflow,
        logger:                 logger,
    }
}

/* the drop and failure counters are atomics read without the lock */
type ServerSentEventHub struct {
    mutex              sync.RWMutex
    subscribersByTopic map[string]map[*ServerSentEventSubscriber]struct{}
    closed             bool
    /* the installed backplane with the publishes holding it; nil when none is installed. Swapped whole under the write lock, so a clear or a close waits on the generation it removed alone. */
    generation *serverSentEventBackplaneGeneration
    logger     loggingcontract.Logger

    /* the resolved configuration; zero on the zero-value hub, read as the default: a zero cap is unlimited, an empty overflow is a drop */
    subscriberBuffer       int
    maxSubscribers         int
    maxSubscribersPerTopic int
    overflow               ServerSentEventOverflow

    /* the registered subscribers of every topic, under mutex */
    subscriberCount int

    dropped           atomic.Uint64
    backplaneFailures atomic.Uint64
}

/* the group belongs to the generation, so a publish on the next backplane never joins a group a waiter is still leaving, which WaitGroup refuses with a panic */
type serverSentEventBackplaneGeneration struct {
    backplane            ServerSentEventBackplane
    publishesInFlight    sync.WaitGroup
    publishesOutstanding atomic.Int64
}

type ServerSentEventSubscriber struct {
    topic   string
    channel chan ServerSentEvent

    /* atomic.Uint64, not a bare uint64: this field is not 64-bit aligned on a 32-bit build */
    dropped atomic.Uint64

    disconnectsOnOverflow bool
    overflowed            atomic.Bool
    /* serializes the deliveries to a subscriber that disconnects on overflow, so no event is sent after the one it dropped */
    deliveryMutex sync.Mutex
}

func (instance *ServerSentEventSubscriber) Events() <-chan ServerSentEvent {
    return instance.channel
}

func (instance *ServerSentEventSubscriber) DroppedCount() uint64 {
    return instance.dropped.Load()
}

func (instance *ServerSentEventSubscriber) Topic() string {
    return instance.topic
}

/* Overflowed reports whether the hub closed this subscriber's channel because it was full, which a closed channel alone cannot tell from an unsubscribe or the hub's close. */
func (instance *ServerSentEventSubscriber) Overflowed() bool {
    return instance.overflowed.Load()
}

/* SubscribeOptions is what one subscription declares beside its topic; the zero value takes the hub's configuration. */
type SubscribeOptions struct {
    /* Buffer is this subscriber's channel capacity: the hub's SubscriberBuffer when left out, at least 1, unlimited refused. */
    Buffer bound.Count

    /* Overflow is what this subscriber meets when its channel is full: the hub's Overflow when left out; any value no constant names is refused. */
    Overflow ServerSentEventOverflow
}

/* Subscribe registers a subscriber for a topic; past MaxSubscribers or MaxSubscribersPerTopic the error carries ErrServerSentEventHubFull; on a closed hub the subscriber comes back with its channel closed and no error, IsClosed telling it apart. */
func (instance *ServerSentEventHub) Subscribe(topic string, options SubscribeOptions) (*ServerSentEventSubscriber, error) {
    bufferSize := instance.subscriberBuffer
    if 0 == bufferSize {
        bufferSize = defaultServerSentEventBufferSize
    }

    subscriberBuffer, subscriberBufferErr := bound.Resolve(
        options.Buffer,
        bound.Rule[int]{
            Name:    "SubscribeOptions.Buffer",
            Default: bufferSize,
            Minimum: 1,
        },
    )
    if nil != subscriberBufferErr {
        return nil, subscriberBufferErr
    }
    bufferSize = subscriberBuffer.Value

    hubOverflow := instance.overflow
    if "" == hubOverflow {
        hubOverflow = ServerSentEventOverflowDrop
    }

    overflow, overflowErr := resolveServerSentEventOverflow(options.Overflow, hubOverflow, "SubscribeOptions.Overflow")
    if nil != overflowErr {
        return nil, overflowErr
    }

    subscriber := &ServerSentEventSubscriber{
        topic:                 topic,
        channel:               make(chan ServerSentEvent, bufferSize),
        disconnectsOnOverflow: ServerSentEventOverflowDisconnect == overflow,
    }

    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    if true == instance.closed {
        close(subscriber.channel)

        return subscriber, nil
    }

    if 0 != instance.maxSubscribers && instance.maxSubscribers <= instance.subscriberCount {
        return nil, serverSentEventHubFullError(topic, "ServerSentEventHubConfig.MaxSubscribers", instance.maxSubscribers)
    }

    if 0 != instance.maxSubscribersPerTopic && instance.maxSubscribersPerTopic <= len(instance.subscribersByTopic[topic]) {
        return nil, serverSentEventHubFullError(topic, "ServerSentEventHubConfig.MaxSubscribersPerTopic", instance.maxSubscribersPerTopic)
    }

    /* the zero-value hub is reachable, since the struct is exported, so its map is built here, under the lock that owns it */
    if nil == instance.subscribersByTopic {
        instance.subscribersByTopic = make(map[string]map[*ServerSentEventSubscriber]struct{})
    }

    subscribers, exists := instance.subscribersByTopic[topic]
    if false == exists {
        subscribers = make(map[*ServerSentEventSubscriber]struct{})
        instance.subscribersByTopic[topic] = subscribers
    }

    subscribers[subscriber] = struct{}{}
    instance.subscriberCount++

    return subscriber, nil
}

func serverSentEventHubFullError(topic string, field string, limit int) error {
    return exception.NewError(
        "server sent event hub refuses the subscription at its cap",
        exceptioncontract.Context{
            "topic": internal.BoundDiagnosticText(topic),
            "field": field,
            "limit": limit,
        },
        ErrServerSentEventHubFull,
    )
}

/* the default is the rule's and the zero-value hub's alike, which reads its unresolved zero field as it */
const defaultServerSentEventBufferSize = 16

func (instance *ServerSentEventHub) Unsubscribe(subscriber *ServerSentEventSubscriber) {
    if nil == subscriber {
        return
    }

    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    instance.removeSubscriberLocked(subscriber)
}

/* removeSubscriberLocked closes and removes a subscriber still registered, under the write lock held by the caller; one already removed is left alone, so its channel is closed once whichever door reaches it first. */
func (instance *ServerSentEventHub) removeSubscriberLocked(subscriber *ServerSentEventSubscriber) bool {
    subscribers, exists := instance.subscribersByTopic[subscriber.topic]
    if false == exists {
        return false
    }

    if _, found := subscribers[subscriber]; false == found {
        return false
    }

    delete(subscribers, subscriber)
    close(subscriber.channel)
    instance.subscriberCount--

    if 0 == len(subscribers) {
        delete(instance.subscribersByTopic, subscriber.topic)
    }

    return true
}

/* SetBackplane installs the cross-node fan-out; a nil backplane, a different one over a live one, or any into a closed hub is refused: clear first, close what was taken out, then install. */
func (instance *ServerSentEventHub) SetBackplane(backplane ServerSentEventBackplane) {
    if true == exception.IsNil(backplane) {
        exception.Panic(
            exception.NewError(
                "the server-sent event hub is handed a nil backplane",
                exceptioncontract.Context{"door": "ServerSentEventHub.SetBackplane", "clearDoor": "ServerSentEventHub.ClearBackplane"},
                nil,
            ),
        )
    }

    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    if true == instance.closed {
        exception.Panic(
            exception.NewError("server sent event hub is shut down and takes no backplane", nil, nil),
        )
    }

    if nil != instance.generation {
        if true == sameBackplane(instance.generation.backplane, backplane) {
            /* the very backplane already installed: nothing changes, the publishes holding it keep their generation */
            return
        }

        exception.Panic(
            exception.NewError(
                "server sent event hub already carries a backplane; clear it and close the previous one before installing another",
                nil,
                nil,
            ),
        )
    }

    instance.generation = &serverSentEventBackplaneGeneration{backplane: backplane}
}

/* ClearBackplane clears the backplane and waits, under the caller's deadline, for the publishes that read it, so the caller closes it with nothing inside; a deadline that ended the wait answers its error. */
func (instance *ServerSentEventHub) ClearBackplane(clearContext context.Context) error {
    if nil == clearContext {
        return exception.NewError("the clear context is nil", exceptioncontract.Context{"door": "ServerSentEventHub.ClearBackplane"}, nil)
    }

    _, clearErr := instance.clearBackplane(clearContext, nil)

    return clearErr
}

/* ClearBackplaneIfCurrent clears the backplane handed only while it is still the one installed. */
func (instance *ServerSentEventHub) ClearBackplaneIfCurrent(clearContext context.Context, backplane ServerSentEventBackplane) error {
    if nil == clearContext {
        return exception.NewError("the clear context is nil", exceptioncontract.Context{"door": "ServerSentEventHub.ClearBackplaneIfCurrent"}, nil)
    }

    if true == exception.IsNil(backplane) {
        return exception.NewError("the backplane to clear is nil", exceptioncontract.Context{"door": "ServerSentEventHub.ClearBackplaneIfCurrent"}, nil)
    }

    _, clearErr := instance.clearBackplane(clearContext, backplane)

    return clearErr
}

/* with no publish past the closed check nothing is waited for: a spent deadline would win the select against a waiter not yet scheduled */
func (instance *ServerSentEventHub) clearBackplane(clearContext context.Context, expected ServerSentEventBackplane) (*serverSentEventBackplaneGeneration, error) {
    instance.mutex.Lock()
    removed := instance.generation
    if nil != removed && nil != expected && false == sameBackplane(removed.backplane, expected) {
        instance.mutex.Unlock()

        return nil, nil
    }
    instance.generation = nil
    instance.mutex.Unlock()

    if nil == removed || 0 == removed.publishesOutstanding.Load() {
        return removed, nil
    }

    if true == awaitPublishesInFlight(clearContext, &removed.publishesInFlight) {
        return removed, nil
    }

    return removed, exception.NewError(
        "server sent event hub stopped waiting for the publishes holding the backplane it cleared when the deadline passed",
        exceptioncontract.Context{
            "reason": "backplane clear",
        },
        clearContext.Err(),
    )
}

/* sameBackplane compares identity only of values that carry one, since == panics on an incomparable dynamic type; a value with no identity is never the same, so re-installing it is refused. */
func sameBackplane(installed ServerSentEventBackplane, candidate ServerSentEventBackplane) bool {
    if false == reflect.ValueOf(installed).Comparable() || false == reflect.ValueOf(candidate).Comparable() {
        return false
    }

    return installed == candidate
}

/* Broadcast delivers the event to this node's subscribers and replicates it through the backplane under the caller's runtime, answering the local delivery count; a nil runtime panics naming the door, and a done context still delivers locally, the backplane's refusal counted as one failure. */
func (instance *ServerSentEventHub) Broadcast(runtimeInstance containercontract.Runtime, topic string, event ServerSentEvent) int {
    if refusal := containercontract.RefuseNilRuntime(runtimeInstance, "http.ServerSentEventHub.Broadcast"); nil != refusal {
        exception.Panic(exception.FromError(refusal))
    }

    if true == instance.refuseEvent(topic, event) {
        return 0
    }

    delivered := instance.deliver(topic, event)

    instance.replicate(runtimeInstance, topic, event)

    return delivered
}

/* once one event was dropped none is sent after it: a client resuming from a later id would miss the dropped one unknowingly */
func deliverUntilOverflow(subscriber *ServerSentEventSubscriber, event ServerSentEvent) (bool, bool) {
    subscriber.deliveryMutex.Lock()
    defer subscriber.deliveryMutex.Unlock()

    if true == subscriber.overflowed.Load() {
        subscriber.dropped.Add(1)

        return false, false
    }

    select {
    case subscriber.channel <- event:
        return true, false
    default:
        subscriber.dropped.Add(1)
        subscriber.overflowed.Store(true)

        return false, true
    }
}

func (instance *ServerSentEventHub) DeliverLocal(topic string, event ServerSentEvent) int {
    if true == instance.refuseEvent(topic, event) {
        return 0
    }

    return instance.deliver(topic, event)
}

/* refuseEvent drops an event the writer would refuse, whose handlers would each end their stream on it */
func (instance *ServerSentEventHub) refuseEvent(topic string, event ServerSentEvent) bool {
    refusal := validateServerSentEvent(event)
    if nil == refusal {
        return false
    }

    instance.mutex.RLock()
    logger := instance.logger
    instance.mutex.RUnlock()

    logServerSentEventHubError(logger, "server sent event refused; it reaches no subscriber", refusal, exceptioncontract.Context{"topic": internal.BoundDiagnosticText(topic)})

    return true
}

func (instance *ServerSentEventHub) deliver(topic string, event ServerSentEvent) int {
    instance.mutex.RLock()

    subscribers, exists := instance.subscribersByTopic[topic]
    if false == exists {
        instance.mutex.RUnlock()

        return 0
    }

    logger := instance.logger

    delivered := 0
    overflowed := make([]*ServerSentEventSubscriber, 0)
    disconnecting := make([]*ServerSentEventSubscriber, 0)

    for subscriber := range subscribers {
        if true == subscriber.disconnectsOnOverflow {
            sent, firstDrop := deliverUntilOverflow(subscriber, event)
            if true == sent {
                delivered = delivered + 1

                continue
            }

            instance.dropped.Add(1)
            if true == firstDrop {
                disconnecting = append(disconnecting, subscriber)
            }

            continue
        }

        select {
        case subscriber.channel <- event:
            delivered = delivered + 1
        default:
            instance.dropped.Add(1)
            dropCount := subscriber.dropped.Add(1)

            /* a record on a subscriber's first drop only: a consumer that stopped reading drops every event from then on */
            if 1 == dropCount {
                overflowed = append(overflowed, subscriber)
            }
        }
    }

    instance.mutex.RUnlock()

    /* the channel is closed under the write lock, taken once the read lock is released, so no send of a concurrent delivery can meet it closed */
    if 0 < len(disconnecting) {
        disconnected := make([]*ServerSentEventSubscriber, 0, len(disconnecting))

        instance.mutex.Lock()
        for _, subscriber := range disconnecting {
            if true == instance.removeSubscriberLocked(subscriber) {
                disconnected = append(disconnected, subscriber)
            }
        }
        instance.mutex.Unlock()

        for _, subscriber := range disconnected {
            logServerSentEventHubWarning(
                logger,
                "server sent event subscriber buffer is full; the subscriber is disconnected",
                loggingcontract.Context{
                    "topic": internal.BoundDiagnosticText(subscriber.topic),
                },
            )
        }
    }

    for _, subscriber := range overflowed {
        logServerSentEventHubWarning(
            logger,
            "server sent event subscriber buffer is full; events are being dropped",
            loggingcontract.Context{
                "topic": internal.BoundDiagnosticText(subscriber.topic),
            },
        )
    }

    return delivered
}

func (instance *ServerSentEventHub) BackplaneFailures() uint64 {
    return instance.backplaneFailures.Load()
}

func (instance *ServerSentEventHub) DroppedEventCount() uint64 {
    return instance.dropped.Load()
}

func (instance *ServerSentEventHub) SubscriberCount(topic string) int {
    instance.mutex.RLock()
    defer instance.mutex.RUnlock()

    return len(instance.subscribersByTopic[topic])
}

/* IsClosed reports whether the hub was closed, which a subscriber's closed channel alone cannot tell from an ordinary end of stream. */
func (instance *ServerSentEventHub) IsClosed() bool {
    instance.mutex.RLock()
    defer instance.mutex.RUnlock()

    return instance.closed
}

/* CloseWithContext closes every subscriber channel and the owned backplane; when the deadline expires with a publish still inside, the backplane is handed to a closer of its own and the error answered. */
func (instance *ServerSentEventHub) CloseWithContext(closeContext context.Context) error {
    if nil == closeContext {
        return exception.NewError("the close context is nil", exceptioncontract.Context{"door": "ServerSentEventHub.CloseWithContext"}, nil)
    }

    return instance.shutdownWithin(closeContext)
}

func (instance *ServerSentEventHub) shutdownWithin(closeContext context.Context) error {
    instance.mutex.Lock()

    if true == instance.closed {
        instance.mutex.Unlock()

        return nil
    }

    instance.closed = true

    for topic, subscribers := range instance.subscribersByTopic {
        for subscriber := range subscribers {
            close(subscriber.channel)
        }

        delete(instance.subscribersByTopic, topic)
    }

    instance.subscriberCount = 0

    generation := instance.generation
    logger := instance.logger
    instance.generation = nil

    instance.mutex.Unlock()

    if nil == generation {
        return nil
    }

    backplane := generation.backplane

    /* with no publish in flight a spent deadline would win the select against a waiter not yet scheduled */
    publishesEnded := 0 == generation.publishesOutstanding.Load()

    if false == publishesEnded {
        publishesEnded = awaitPublishesInFlight(closeContext, &generation.publishesInFlight)
    }

    if false == publishesEnded {
        instance.closeBackplaneWhenPublishesEnd(generation, logger)

        return exception.NewError(
            "server sent event hub stopped waiting for the publishes in flight when its close deadline passed; the backplane it owns is closed by a detached closer once they end",
            exceptioncontract.Context{
                "reason": "hub shutdown",
            },
            closeContext.Err(),
        )
    }

    closeServerSentEventBackplane(closeContext, backplane, logger, "hub shutdown")

    return nil
}

/* detached: the caller's deadline ran out first and the hub is the backplane's only holder */
func (instance *ServerSentEventHub) closeBackplaneWhenPublishesEnd(generation *serverSentEventBackplaneGeneration, logger loggingcontract.Logger) {
    go func() {
        defer func() {
            _ = recover()
        }()

        generation.publishesInFlight.Wait()

        closeServerSentEventBackplane(context.Background(), generation.backplane, logger, "hub shutdown, detached")
    }()
}

func awaitPublishesInFlight(closeContext context.Context, publishesInFlight *sync.WaitGroup) bool {
    waited := make(chan struct{})

    go func() {
        publishesInFlight.Wait()

        close(waited)
    }()

    select {
    case <-waited:
        return true
    case <-closeContext.Done():
    }

    /* a wait that ended in the same instant as the deadline ended; a select between two ready channels would pick at random */
    select {
    case <-waited:
        return true
    default:
    }

    return false
}

func closeServerSentEventBackplane(closeContext context.Context, backplane ServerSentEventBackplane, logger loggingcontract.Logger, reason string) {
    closeErr := recoverServerSentEventBackplaneClose(closeContext, backplane)
    if nil == closeErr {
        return
    }

    logServerSentEventHubError(
        logger,
        "server sent event backplane close failed",
        closeErr,
        exceptioncontract.Context{
            "reason": reason,
        },
    )
}

func recoverServerSentEventBackplaneClose(closeContext context.Context, backplane ServerSentEventBackplane) (closeErr error) {
    defer func() {
        recoveredValue := recover()
        if nil == recoveredValue {
            return
        }

        closeErr = internal.RecoverToError(recoveredValue)
    }()

    return backplane.CloseWithContext(closeContext)
}

/* the in-flight counter is raised under the read lock that reads the closed flag, so a close waits on the publish */
func (instance *ServerSentEventHub) replicate(runtimeInstance containercontract.Runtime, topic string, event ServerSentEvent) {
    instance.mutex.RLock()

    if true == instance.closed {
        instance.mutex.RUnlock()

        return
    }

    generation := instance.generation
    logger := instance.logger

    if nil == generation {
        instance.mutex.RUnlock()

        return
    }

    generation.publishesInFlight.Add(1)
    generation.publishesOutstanding.Add(1)
    instance.mutex.RUnlock()

    /* the count is lowered after the group, so nobody reads zero while the group still holds a waiter */
    defer generation.publishesOutstanding.Add(-1)
    defer generation.publishesInFlight.Done()

    publishErr := recoverServerSentEventBackplanePublish(generation.backplane, runtimeInstance, topic, event)
    if nil == publishErr {
        return
    }

    instance.backplaneFailures.Add(1)

    logServerSentEventHubError(
        logger,
        "server sent event backplane publish failed",
        publishErr,
        exceptioncontract.Context{
            "topic": internal.BoundDiagnosticText(topic),
        },
    )
}

func recoverServerSentEventBackplanePublish(
    backplane ServerSentEventBackplane,
    runtimeInstance containercontract.Runtime,
    topic string,
    event ServerSentEvent,
) (publishErr error) {
    defer func() {
        recoveredValue := recover()
        if nil == recoveredValue {
            return
        }

        publishErr = internal.RecoverToError(recoveredValue)
    }()

    return backplane.Publish(runtimeInstance, topic, event)
}

func logServerSentEventHubError(
    logger loggingcontract.Logger,
    message string,
    causeErr error,
    context exceptioncontract.Context,
) {
    if nil == logger {
        return
    }

    defer containHubLoggerPanic()

    logger.Error(message, exception.LogContext(causeErr, exception.LogContextOptions{Extra: context}))
}

func logServerSentEventHubWarning(logger loggingcontract.Logger, message string, context loggingcontract.Context) {
    if nil == logger {
        return
    }

    defer containHubLoggerPanic()

    logger.Warning(message, context)
}

/* containHubLoggerPanic keeps a logger that panics from ending the process: a backplane's listener, which delivers through the hub, has no caller to contain it */
func containHubLoggerPanic() {
    if recovered := recover(); nil != recovered {
        logging.EmergencyLogger().Error("the logger of the server-sent event hub panicked", loggingcontract.Context{"panic": fmt.Sprint(recovered)})
    }
}
