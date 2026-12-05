package messagebus

import (
    "context"
    "errors"
    "sync"
    "sync/atomic"
    "time"

    "github.com/precision-soft/melody/v4/bound"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/container/runtime"
    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
    "github.com/precision-soft/melody/v4/internal"
    "github.com/precision-soft/melody/v4/logging"
    loggingcontract "github.com/precision-soft/melody/v4/logging/contract"
    messagebuscontract "github.com/precision-soft/melody/v4/messagebus/contract"
)

/* InMemoryTransportConfig configures the in-process transport; the zero value is the framework's. */
type InMemoryTransportConfig struct {
    /* BufferSize is the queue's capacity; 64 when left out, 0 an unbuffered queue where a send waits for a receiver, unlimited refused. */
    BufferSize bound.Count

    /* SendTimeout bounds how long a send waits for room in a full queue: unlimited when left out, the caller's context alone then; at least 1ms. A send that waits past it fails with ErrInMemoryTransportSendTimedOut in its chain, so a request dispatching into a full queue is not held for its whole budget. */
    SendTimeout bound.Duration

    /* Logger journals a requeue dropped at close when the runtime carries no logger; nil is the emergency logger, a typed nil is refused. */
    Logger loggingcontract.Logger

    /* Headers bounds the envelope headers one send carries, as a broker transport bounds them. */
    Headers HeaderLimitsConfig
}

var inMemoryTransportBufferSizeRule = bound.Rule[int]{
    Name:    "InMemoryTransportConfig.BufferSize",
    Default: 64,
    Minimum: 0,
}

var inMemoryTransportSendTimeoutRule = bound.Rule[time.Duration]{
    Name:             "InMemoryTransportConfig.SendTimeout",
    DefaultUnlimited: true,
    Minimum:          time.Millisecond,
}

/* ErrInMemoryTransportSendTimedOut is in the chain of a send that waited past InMemoryTransportConfig.SendTimeout for room in the queue. */
var ErrInMemoryTransportSendTimedOut = errors.New("in-memory transport send timed out waiting for room in the queue")

/* NewInMemoryTransport builds a transport over a queue of BufferSize messages, refusing a size below 0 or unlimited by name. An unbuffered queue makes a send wait for a receiver, and a requeue, which the consumer asks for while it is the receiver, is handed to a goroutine that waits for the next receive the same way, or for the transport's close, which journals the drop. */
func NewInMemoryTransport(config InMemoryTransportConfig) *InMemoryTransport {
    bufferSize, bufferSizeErr := bound.Resolve(config.BufferSize, inMemoryTransportBufferSizeRule)
    if nil != bufferSizeErr {
        exception.Panic(exception.FromError(bufferSizeErr))
    }

    sendTimeout, sendTimeoutErr := bound.Resolve(config.SendTimeout, inMemoryTransportSendTimeoutRule)
    if nil != sendTimeoutErr {
        exception.Panic(exception.FromError(sendTimeoutErr))
    }

    logger, loggerErr := logging.ResolveOptionalLogger(config.Logger, "in-memory transport", "InMemoryTransportConfig.Logger")
    if nil != loggerErr {
        exception.Panic(exception.FromError(loggerErr))
    }

    headerLimits, headerLimitsErr := ResolveHeaderLimits(config.Headers, "InMemoryTransportConfig.Headers")
    if nil != headerLimitsErr {
        exception.Panic(exception.FromError(headerLimitsErr))
    }

    return &InMemoryTransport{
        queue:        make(chan messagebuscontract.Envelope, bufferSize.Value),
        done:         make(chan struct{}),
        logger:       logger,
        headerLimits: headerLimits,
        sendTimeout:  sendTimeout.Value,
    }
}

/* InMemoryTransportName is the transport name the in-memory transport stamps on an envelope it receives without one. */
const InMemoryTransportName = "in_memory"

type InMemoryTransport struct {
    queue     chan messagebuscontract.Envelope
    done      chan struct{}
    closeOnce sync.Once

    /* sendMutex lets CloseWithContext close the queue without racing a send: every send holds it as a reader across its closed-check and the send, and CloseWithContext holds it as the writer around close(queue), after closing done. The queue is closed so every subscription's stream sees the end of stream. */
    sendMutex sync.RWMutex

    /* requeues counts the delayed requeues and the hand-backs still waiting on a goroutine, each added under sendMutex as a reader after the closed check, so CloseWithContext, which takes the writer after closing done, waits for every one it can see */
    requeues sync.WaitGroup
    /* pendingRequeues mirrors requeues as a count CloseWithContext can read, so a close with nothing pending answers nil even under a context that already ended */
    pendingRequeues atomic.Int64

    logger loggingcontract.Logger

    headerLimits HeaderLimits

    /* the resolved send timeout; zero is unlimited */
    sendTimeout time.Duration
}

/* Send refuses headers above the limits before the envelope is queued, so a test on it meets the refusal a broker transport answers. */
func (instance *InMemoryTransport) Send(
    runtimeInstance containercontract.Runtime,
    envelopeInstance messagebuscontract.Envelope,
) error {
    if refuseErr := containercontract.RefuseNilRuntime(runtimeInstance, "messagebus.InMemoryTransport.Send"); nil != refuseErr {
        return refuseErr
    }

    if headersErr := ValidateHeaders(Headers(envelopeInstance), instance.headerLimits); nil != headersErr {
        return headersErr
    }

    if _, received := LastStampOfType[ReceivedStamp](envelopeInstance); false == received {
        envelopeInstance = envelopeInstance.WithStamps([]messagebuscontract.Stamp{ReceivedStamp{TransportName: InMemoryTransportName}})
    }

    /* held across the two-step send, so CloseWithContext cannot close the queue between the closed-check and the send */
    instance.sendMutex.RLock()
    defer instance.sendMutex.RUnlock()

    select {
    case <-instance.done:
        return exception.NewError("in-memory transport is closed", nil, nil)
    default:
    }

    select {
    case instance.queue <- envelopeInstance:
        return nil
    default:
    }

    /* a nil channel never fires, so an unlimited send waits on the queue, the close and the caller's context alone */
    var sendTimedOut <-chan time.Time
    if 0 < instance.sendTimeout {
        sendTimer := time.NewTimer(instance.sendTimeout)
        defer sendTimer.Stop()

        sendTimedOut = sendTimer.C
    }

    select {
    case instance.queue <- envelopeInstance:
        return nil
    case <-instance.done:
        return exception.NewError("in-memory transport is closed", nil, nil)
    case <-runtimeInstance.Context().Done():
        return runtimeInstance.Context().Err()
    case <-sendTimedOut:
        return exception.NewError(
            "in-memory transport send timed out waiting for room in the queue",
            exceptioncontract.Context{
                "field":   "InMemoryTransportConfig.SendTimeout",
                "timeout": instance.sendTimeout.String(),
            },
            ErrInMemoryTransportSendTimedOut,
        )
    }
}

/* Receive answers a subscription of its own over the shared queue: its stream closes when the runtime handed to Receive ends or the transport closes, so each subscription ends alone and the queue stays open for the others; its Err is always nil. A delivery taken from the queue when the runtime ends is handed back to it. */
func (instance *InMemoryTransport) Receive(
    runtimeInstance containercontract.Runtime,
) (messagebuscontract.Subscription, error) {
    if refuseErr := containercontract.RefuseNilRuntime(runtimeInstance, "messagebus.InMemoryTransport.Receive"); nil != refuseErr {
        return nil, refuseErr
    }

    subscription := &inMemorySubscription{envelopes: make(chan messagebuscontract.Envelope)}

    go instance.forward(runtimeInstance.Context(), subscription.envelopes, instance.resolveLogger(runtimeInstance))

    return subscription, nil
}

/* forward hands the queue's deliveries to one subscription's stream until its runtime's context ends or the queue closes, then closes the stream */
func (instance *InMemoryTransport) forward(
    runtimeContext context.Context,
    envelopes chan messagebuscontract.Envelope,
    logger loggingcontract.Logger,
) {
    defer close(envelopes)

    for {
        select {
        case <-runtimeContext.Done():
            return
        case envelopeInstance, open := <-instance.queue:
            if false == open {
                return
            }

            select {
            case envelopes <- envelopeInstance:
            case <-runtimeContext.Done():
                /* the delivery was taken for a consumer that stopped, so it goes back to the queue for the other subscribers instead of being lost: at once where a buffered queue has room, otherwise once a receiver or room arrives */
                if 0 < cap(instance.queue) && nil == instance.requeue(envelopeInstance) {
                    return
                }

                instance.startHandBack(envelopeInstance, logger)

                return
            }
        }
    }
}

/* startHandBack counts the hand-back like a delayed requeue, under the read lock after the closed check, so CloseWithContext waits for it to journal its drop; once the transport is closed the drop is journaled at once */
func (instance *InMemoryTransport) startHandBack(envelopeInstance messagebuscontract.Envelope, logger loggingcontract.Logger) {
    instance.sendMutex.RLock()

    select {
    case <-instance.done:
        instance.sendMutex.RUnlock()
        instance.handBack(envelopeInstance, logger)

        return
    default:
    }

    instance.addRequeue()
    instance.sendMutex.RUnlock()

    go func() {
        defer instance.doneRequeue()

        instance.handBack(envelopeInstance, logger)
    }()
}

func (instance *InMemoryTransport) addRequeue() {
    instance.pendingRequeues.Add(1)
    instance.requeues.Add(1)
}

func (instance *InMemoryTransport) doneRequeue() {
    instance.pendingRequeues.Add(-1)
    instance.requeues.Done()
}

/* handBack returns a delivery no consumer received to the queue, waiting for room or for the transport's close, which journals the drop */
func (instance *InMemoryTransport) handBack(envelopeInstance messagebuscontract.Envelope, logger loggingcontract.Logger) {
    if requeueErr := instance.requeueWhenReceived(envelopeInstance); nil != requeueErr {
        if true == internal.IsNilInterface(logger) {
            logger = logging.EmergencyLogger()
        }

        logger.Error("in-memory transport dropped a delivery its stopped subscription took", exception.LogContext(requeueErr, exception.LogContextOptions{}))
    }
}

type inMemorySubscription struct {
    envelopes chan messagebuscontract.Envelope
}

func (instance *inMemorySubscription) Envelopes() <-chan messagebuscontract.Envelope {
    return instance.envelopes
}

func (instance *inMemorySubscription) Err() error {
    return nil
}

/* CloseWithContext ends the transport at once: a parked send leaves through its done case, and the queue closes once the sends in flight release their lock, which none holds past a send. It then waits, under closeContext, for the delayed requeues it dropped to journal their drop, answering the context's cause when it ends first; a nil context waits without a deadline. */
func (instance *InMemoryTransport) CloseWithContext(closeContext context.Context) error {
    instance.closeOnce.Do(func() {
        /* done is closed first, outside the write lock, so a send parked on the queue leaves through its done case and releases its read lock; the write lock then waits for every in-flight send before the queue is closed */
        close(instance.done)

        instance.sendMutex.Lock()
        close(instance.queue)
        instance.sendMutex.Unlock()
    })

    if nil == closeContext {
        closeContext = context.Background()
    }

    /* no requeue is counted once done is closed, so a zero here is final */
    if 0 == instance.pendingRequeues.Load() {
        return nil
    }

    requeuesDone := make(chan struct{})
    go func() {
        instance.requeues.Wait()
        close(requeuesDone)
    }()

    select {
    case <-requeuesDone:
        return nil
    case <-closeContext.Done():
        if 0 == instance.pendingRequeues.Load() {
            return nil
        }

        return exception.NewError("in-memory transport closed before its delayed requeues journaled their drop", nil, context.Cause(closeContext))
    }
}

func (instance *InMemoryTransport) Ack(
    runtimeInstance containercontract.Runtime,
    envelopeInstance messagebuscontract.Envelope,
) error {
    return nil
}

func (instance *InMemoryTransport) Nack(
    runtimeInstance containercontract.Runtime,
    envelopeInstance messagebuscontract.Envelope,
    options messagebuscontract.NackOptions,
) error {
    if false == options.Requeue {
        return nil
    }

    /* on an unbuffered queue the consumer asking for the requeue is the receiver it would need, so the requeue waits for the next receive on a goroutine of its own */
    if 0 == cap(instance.queue) {
        delay := time.Duration(0)
        if delayStamp, hasDelay := LastStampOfType[DelayStamp](envelopeInstance); true == hasDelay && 0 < delayStamp.Delay {
            delay = delayStamp.Delay
        }

        return instance.startRequeueAfter(envelopeInstance, delay, instance.resolveLogger(runtimeInstance))
    }

    if delayStamp, hasDelay := LastStampOfType[DelayStamp](envelopeInstance); true == hasDelay && 0 < delayStamp.Delay {
        /* the requeue runs after the Nack answered, on a goroutine the caller cannot observe, so the logger is captured now from the Nack's runtime */
        return instance.startRequeueAfter(envelopeInstance, delayStamp.Delay, instance.resolveLogger(runtimeInstance))
    }

    return instance.requeue(envelopeInstance)
}

func (instance *InMemoryTransport) requeue(envelopeInstance messagebuscontract.Envelope) error {
    /* held across both selects for the reason Send holds it */
    instance.sendMutex.RLock()
    defer instance.sendMutex.RUnlock()

    /* the closed check runs on its own first, since one select picks at random between a ready queue slot and a closed transport */
    select {
    case <-instance.done:
        return exception.NewError("in-memory transport is closed", nil, nil)
    default:
    }

    select {
    case instance.queue <- envelopeInstance:
        return nil
    case <-instance.done:
        return exception.NewError("in-memory transport is closed", nil, nil)
    default:
        return exception.NewError("in-memory transport queue is full, dropped the requeued message", nil, nil)
    }
}

/* requeueWhenReceived is the requeue of an unbuffered queue and of a delivery handed back: it waits for a receiver or for room, or for the transport's close */
func (instance *InMemoryTransport) requeueWhenReceived(envelopeInstance messagebuscontract.Envelope) error {
    /* held across both selects for the reason Send holds it */
    instance.sendMutex.RLock()
    defer instance.sendMutex.RUnlock()

    select {
    case <-instance.done:
        return exception.NewError("in-memory transport is closed", nil, nil)
    default:
    }

    select {
    case instance.queue <- envelopeInstance:
        return nil
    case <-instance.done:
        return exception.NewError("in-memory transport is closed", nil, nil)
    }
}

/* startRequeueAfter refuses a requeue once the transport is closed, and otherwise counts it before its goroutine starts, under the read lock CloseWithContext must take after closing done, so the close waits for it */
func (instance *InMemoryTransport) startRequeueAfter(
    envelopeInstance messagebuscontract.Envelope,
    delay time.Duration,
    logger loggingcontract.Logger,
) error {
    instance.sendMutex.RLock()
    defer instance.sendMutex.RUnlock()

    select {
    case <-instance.done:
        return exception.NewError("in-memory transport is closed", nil, nil)
    default:
    }

    instance.addRequeue()

    go func() {
        defer instance.doneRequeue()

        instance.requeueAfter(envelopeInstance, delay, logger)
    }()

    return nil
}

func (instance *InMemoryTransport) requeueAfter(
    envelopeInstance messagebuscontract.Envelope,
    delay time.Duration,
    logger loggingcontract.Logger,
) {
    timer := time.NewTimer(delay)
    defer timer.Stop()

    /* a drop is journaled on the logger captured at the Nack, or on the emergency logger where that runtime carried none */
    if true == internal.IsNilInterface(logger) {
        logger = logging.EmergencyLogger()
    }

    select {
    case <-timer.C:
        requeue := instance.requeue
        if 0 == cap(instance.queue) {
            requeue = instance.requeueWhenReceived
        }

        if requeueErr := requeue(envelopeInstance); nil != requeueErr {
            logger.Error("in-memory transport dropped a delayed requeue", exception.LogContext(requeueErr, exception.LogContextOptions{}))
        }
    case <-instance.done:
        /* the transport closed while the message waited out its delay, so the requeue is dropped and the loss is journaled */
        logger.Error("in-memory transport dropped a delayed requeue: the transport was closed before its delay ran out", map[string]any{"delay": delay.String()})
    }
}

func (instance *InMemoryTransport) resolveLogger(runtimeInstance containercontract.Runtime) loggingcontract.Logger {
    /* resolved without logging.LoggerFromRuntime, which writes an emergency line per runtime without a logger; this runs on every delayed Nack, and a line is owed only for a drop */
    if logger, resolveErr := runtime.FromRuntime[loggingcontract.Logger](runtimeInstance, logging.ServiceLogger); nil == resolveErr && false == internal.IsNilInterface(logger) {
        return logger
    }

    return instance.logger
}

var _ messagebuscontract.Transport = (*InMemoryTransport)(nil)
