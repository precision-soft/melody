package amqp

import (
    "context"
    "errors"
    "slices"
    "strings"
    "time"

    "github.com/precision-soft/melody/v4/bound"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
    amqp091 "github.com/rabbitmq/amqp091-go"
)

/* HeaderDeath and the two prefixes name the broker's dead-lettering headers a replay removes. */
const (
    HeaderDeath            = "x-death"
    HeaderFirstDeathPrefix = "x-first-death-"
    HeaderLastDeathPrefix  = "x-last-death-"
)

var replayDeadLettersLimitRule = bound.Rule[int]{
    Name:              "ReplayDeadLettersOptions.Limit",
    Default:           100,
    Minimum:           1,
    UnlimitedAdmitted: true,
}

var replayDeadLettersHoldLimitRule = bound.Rule[int]{
    Name:              "ReplayDeadLettersOptions.HoldLimit",
    Default:           1000,
    Minimum:           1,
    UnlimitedAdmitted: true,
}

/* a plain sentinel: a shared *exception.Error would carry its already-logged mark process-wide */
var errReplayCallTimedOut = errors.New("amqp dead-letter replay call was not answered within the call timeout")

type ReplayDeadLettersOptions struct {
    /* Limit bounds the dead letters replayed, skipped ones not counted: 100 when left out, at least 1, unlimited admitted; the dead-letter queue's depth at the start bounds the run either way. */
    Limit bound.Count

    /* HoldLimit bounds the dead letters a run takes without replaying them, skipped by type or counted under DryRun, which it holds unacknowledged until it ends: 1000 when left out, at least 1, unlimited admitted; the run ends when it is reached. */
    HoldLimit bound.Count

    /* MessageTypes filters on HeaderMessageType, nil or empty replaying every type; a skipped dead letter stays queued. */
    MessageTypes []string

    /* DryRun publishes nothing and leaves every dead letter queued. */
    DryRun bool
}

/* ReplayDeadLettersResult: Replayed republished (under DryRun, would be), Skipped of another type, Remaining ready in the queue after the run. */
type ReplayDeadLettersResult struct {
    Replayed  int
    Skipped   int
    Remaining int
}

/* ReplayDeadLetters republishes the dead letters with their counters reset; see the README. */
func (instance *Transport) ReplayDeadLetters(runtimeInstance containercontract.Runtime, options ReplayDeadLettersOptions) (ReplayDeadLettersResult, error) {
    if refusal := containercontract.RefuseNilRuntime(runtimeInstance, "amqp.Transport.ReplayDeadLetters"); nil != refusal {
        return ReplayDeadLettersResult{}, refusal
    }

    if false == instance.deadLetter {
        return ReplayDeadLettersResult{}, exception.NewError(
            "amqp dead-letter replay on a transport declared without dead-lettering",
            exceptioncontract.Context{"queue": instance.queue, "field": "TransportConfig.DeadLetterDisabled"},
            nil,
        )
    }

    limit, limitErr := bound.Resolve(options.Limit, replayDeadLettersLimitRule)
    if nil != limitErr {
        return ReplayDeadLettersResult{}, limitErr
    }

    holdLimit, holdLimitErr := bound.Resolve(options.HoldLimit, replayDeadLettersHoldLimitRule)
    if nil != holdLimitErr {
        return ReplayDeadLettersResult{}, holdLimitErr
    }

    connection, connectErr := instance.connect(runtimeInstance.Context())
    if nil != connectErr {
        return ReplayDeadLettersResult{}, instance.markTransportUnavailable(runtimeInstance.Context(), connectErr)
    }

    replay := &deadLetterReplay{
        transport:       instance,
        runtimeInstance: runtimeInstance,
        queue:           instance.queue + instance.queueSuffixes.DeadLetterQueue,
        options:         options,
        holdLimit:       holdLimit,
    }

    if openErr := replay.openChannel(connection); nil != openErr {
        return ReplayDeadLettersResult{}, openErr
    }

    defer replay.closeChannel()

    if topologyErr := replay.call("topology declare", func() error { return instance.declareTopology(replay.channel) }); nil != topologyErr {
        return ReplayDeadLettersResult{}, topologyErr
    }

    depth, depthErr := replay.depth()
    if nil != depthErr {
        return ReplayDeadLettersResult{}, depthErr
    }

    replayLimit := depth
    if false == limit.Unlimited {
        replayLimit = min(depth, limit.Value)
    }

    runErr := replay.run(depth, replayLimit)

    if true == replay.abandoned {
        return ReplayDeadLettersResult{Replayed: replay.replayed, Skipped: replay.skipped, Remaining: replay.held}, runErr
    }

    /* read before the requeue: the broker's ready count lags a requeue */
    ready, readyErr := replay.depth()
    if nil == runErr {
        runErr = readyErr
    }

    if releaseErr := replay.releaseHeld(); nil != releaseErr && nil == runErr {
        runErr = releaseErr
    }

    return ReplayDeadLettersResult{Replayed: replay.replayed, Skipped: replay.skipped, Remaining: ready + replay.held}, runErr
}

type deadLetterReplay struct {
    transport       *Transport
    runtimeInstance containercontract.Runtime
    channel         *amqp091.Channel
    queue           string
    options         ReplayDeadLettersOptions
    holdLimit       bound.Resolved[int]
    replayed        int
    skipped         int
    /* heldTag is the highest held delivery tag, requeued with every tag below it at the end */
    held    int
    heldTag uint64
    /* abandoned is set once a channel call went unanswered past the call timeout; the channel then takes no further call */
    abandoned bool
}

type replayCallResult[T any] struct {
    value T
    err   error
}

/* callWithin answers timedOut when the call outlives the budget, handing what it answers late to abandon */
func callWithin[T any](budget time.Duration, call func() (T, error), abandon func(T)) (T, bool, error) {
    return callWithinContext(context.Background(), budget, call, abandon)
}

/* what the call answers after ctx ended is handed to abandon */
func callWithinContext[T any](ctx context.Context, budget time.Duration, call func() (T, error), abandon func(T)) (T, bool, error) {
    return callWithinContextSettling(ctx, budget, call, func(value T, callErr error) {
        if nil != abandon && nil == callErr {
            abandon(value)
        }
    })
}

/* callContextEndedError marks the answer of a call its context ended, so a caller tells it from the call's own failure without comparing a cause whose type may not be comparable */
type callContextEndedError struct {
    cause error
}

func (instance *callContextEndedError) Error() string {
    return instance.cause.Error()
}

func (instance *callContextEndedError) Unwrap() error {
    return instance.cause
}

/* past the budget or the context the call is left to settle on its own goroutine, settle receiving its answer whenever it comes */
func callWithinContextSettling[T any](ctx context.Context, budget time.Duration, call func() (T, error), settle func(T, error)) (T, bool, error) {
    answered := make(chan replayCallResult[T], 1)

    go func() {
        value, callErr := call()
        answered <- replayCallResult[T]{value: value, err: callErr}
    }()

    timer := time.NewTimer(budget)
    defer timer.Stop()

    timedOut := false
    var contextErr error

    select {
    case result := <-answered:
        return result.value, false, result.err
    case <-timer.C:
        timedOut = true
    case <-ctx.Done():
        contextErr = &callContextEndedError{cause: context.Cause(ctx)}
    }

    go func() {
        result := <-answered
        if nil != settle {
            settle(result.value, result.err)
        }
    }()

    var zero T

    return zero, timedOut, contextErr
}

func (instance *deadLetterReplay) timedOut(operation string) error {
    instance.abandoned = true

    return instance.transport.markTransportUnavailable(instance.runtimeInstance.Context(), exception.NewError(
        "amqp dead-letter replay call was not answered within the call timeout",
        exceptioncontract.Context{"queue": instance.queue, "call": operation, "callTimeout": instance.transport.callTimeout.String()},
        errReplayCallTimedOut,
    ))
}

func (instance *deadLetterReplay) call(operation string, call func() error) error {
    _, timedOut, callErr := callWithin(instance.transport.callTimeout, func() (struct{}, error) { return struct{}{}, call() }, nil)
    if true == timedOut {
        return instance.timedOut(operation)
    }

    return callErr
}

func (instance *deadLetterReplay) openChannel(connection *amqp091.Connection) error {
    channel, timedOut, channelErr := callWithin(instance.transport.callTimeout, connection.Channel, func(late *amqp091.Channel) {
        _ = late.Close()
    })
    if true == timedOut {
        return instance.timedOut("channel open")
    }

    if nil != channelErr {
        return instance.transport.markTransportUnavailable(instance.runtimeInstance.Context(), exception.NewError("amqp dead-letter replay channel open failed", exceptioncontract.Context{"queue": instance.transport.queue}, channelErr))
    }

    instance.channel = channel

    return nil
}

/* an abandoned channel is closed off the caller's path, since its close waits on the broker that stopped answering */
func (instance *deadLetterReplay) closeChannel() {
    channel := instance.channel
    if true == instance.abandoned {
        go func() {
            _ = channel.Close()
        }()

        return
    }

    _, _, _ = callWithin(instance.transport.callTimeout, func() (struct{}, error) { return struct{}{}, channel.Close() }, nil)
}

func (instance *deadLetterReplay) depth() (int, error) {
    var inspected amqp091.Queue
    inspectErr := instance.call("dead-letter queue inspect", func() error {
        var declareErr error
        inspected, declareErr = instance.channel.QueueDeclarePassive(instance.queue, true, false, false, false, nil)

        return declareErr
    })
    if true == instance.abandoned {
        return 0, inspectErr
    }

    if nil != inspectErr {
        return 0, exception.NewError("amqp dead-letter queue inspect failed", exceptioncontract.Context{"queue": instance.queue}, inspectErr)
    }

    return inspected.Messages, nil
}

func (instance *deadLetterReplay) get() (amqp091.Delivery, bool, error) {
    type taken struct {
        delivery amqp091.Delivery
        found    bool
    }

    result, timedOut, getErr := callWithin(instance.transport.callTimeout, func() (taken, error) {
        delivery, found, getErr := instance.channel.Get(instance.queue, false)

        return taken{delivery: delivery, found: found}, getErr
    }, nil)
    if true == timedOut {
        return amqp091.Delivery{}, false, instance.timedOut("get")
    }

    if nil != getErr {
        return amqp091.Delivery{}, false, instance.transport.markTransportUnavailable(instance.runtimeInstance.Context(), exception.NewError("amqp dead-letter get failed", exceptioncontract.Context{"queue": instance.queue}, getErr))
    }

    return result.delivery, result.found, nil
}

func (instance *deadLetterReplay) run(depth int, replayLimit int) error {
    for taken := 0; taken < depth && instance.replayed < replayLimit; taken++ {
        if contextErr := instance.runtimeInstance.Context().Err(); nil != contextErr {
            return contextErr
        }

        if false == instance.holdLimit.Unlimited && instance.held >= instance.holdLimit.Value {
            return nil
        }

        delivery, found, getErr := instance.get()
        if nil != getErr {
            return getErr
        }

        if false == found {
            return nil
        }

        if false == instance.selected(delivery) {
            instance.skipped++
            instance.hold(delivery)

            continue
        }

        if true == instance.options.DryRun {
            instance.replayed++
            instance.hold(delivery)

            continue
        }

        if replayErr := instance.replayOne(delivery); nil != replayErr {
            return replayErr
        }

        instance.replayed++

        if nil != instance.transport.deadLetterReplayed {
            instance.transport.deadLetterReplayed()
        }
    }

    return nil
}

func (instance *deadLetterReplay) selected(delivery amqp091.Delivery) bool {
    if 0 == len(instance.options.MessageTypes) {
        return true
    }

    messageType := messageTypeHeader(delivery.Headers)

    return "" != messageType && true == slices.Contains(instance.options.MessageTypes, messageType)
}

func (instance *deadLetterReplay) hold(delivery amqp091.Delivery) {
    instance.held++
    instance.heldTag = delivery.DeliveryTag
}

/* the default exchange reaches this transport's queue alone; a republish once begun is bounded by the call and confirmation timeouts, never cut by the run's cancellation, so a confirmed message is never left in both queues */
func (instance *deadLetterReplay) replayOne(delivery amqp091.Delivery) error {
    publishContext := context.WithoutCancel(instance.runtimeInstance.Context())

    if nil != instance.transport.deadLetterRepublishing {
        instance.transport.deadLetterRepublishing()
    }

    publishErr := instance.transport.publish(publishContext, "", instance.transport.queue, replayedPublishing(delivery))
    if nil != publishErr {
        instance.hold(delivery)

        return publishErr
    }

    ackErr := instance.call("ack", func() error {
        if nil != instance.transport.deadLetterAcking {
            if ackingErr := instance.transport.deadLetterAcking(); nil != ackingErr {
                return ackingErr
            }
        }

        return instance.channel.Ack(delivery.DeliveryTag, false)
    })
    if nil != ackErr {
        /* republished and still in the dead-letter queue, which takes it back with the channel */
        instance.replayed++
        instance.hold(delivery)
    }

    if true == instance.abandoned {
        return ackErr
    }

    if nil != ackErr {
        return instance.transport.markTransportUnavailable(publishContext, exception.NewError("amqp dead-letter ack failed after its republish was confirmed", exceptioncontract.Context{"queue": instance.queue}, ackErr))
    }

    return nil
}

func (instance *deadLetterReplay) releaseHeld() error {
    if 0 == instance.heldTag {
        return nil
    }

    nackErr := instance.call("requeue", func() error { return instance.channel.Nack(instance.heldTag, true, true) })
    if true == instance.abandoned {
        return nackErr
    }

    if nil != nackErr {
        return instance.transport.markTransportUnavailable(instance.runtimeInstance.Context(), exception.NewError("amqp dead-letter replay could not requeue the dead letters it held", exceptioncontract.Context{"queue": instance.queue}, nackErr))
    }

    return nil
}

const (
    senderSelectedDistributionCc  = "CC"
    senderSelectedDistributionBcc = "BCC"
)

/* the broker checks a user id against the publishing connection's user, so the replay leaves it out; a dead-lettered message carries no expiration */
func replayedPublishing(delivery amqp091.Delivery) amqp091.Publishing {
    headers := amqp091.Table{}
    for name, value := range delivery.Headers {
        if HeaderDeath == name || true == strings.HasPrefix(name, HeaderFirstDeathPrefix) || true == strings.HasPrefix(name, HeaderLastDeathPrefix) {
            continue
        }

        /* rabbitmq's sender-selected distribution routes a copy to every queue these name, through the default exchange too, so a replay keeping them would reach queues besides this transport's */
        if senderSelectedDistributionCc == name || senderSelectedDistributionBcc == name {
            continue
        }

        /* the replay gets a fresh outage window, as it gets a fresh retry budget */
        if HeaderOutageRetryCount == name || HeaderOutageRetrySince == name {
            continue
        }

        headers[name] = value
    }

    headers[HeaderRedeliveryCount] = int64(0)
    headers[HeaderDeadLetterAttemptCount] = int64(0)

    return amqp091.Publishing{
        ContentType:     delivery.ContentType,
        ContentEncoding: delivery.ContentEncoding,
        DeliveryMode:    amqp091.Persistent,
        Priority:        delivery.Priority,
        CorrelationId:   delivery.CorrelationId,
        ReplyTo:         delivery.ReplyTo,
        MessageId:       delivery.MessageId,
        Timestamp:       delivery.Timestamp,
        Type:            delivery.Type,
        AppId:           delivery.AppId,
        Headers:         headers,
        Body:            delivery.Body,
    }
}
