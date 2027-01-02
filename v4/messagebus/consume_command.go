package messagebus

import (
    "context"
    "errors"
    "math"
    "os"
    "os/signal"
    "reflect"
    "runtime/debug"
    "strings"
    "sync"
    "sync/atomic"
    "syscall"
    "time"

    "github.com/precision-soft/melody/v4/bound"
    clicontract "github.com/precision-soft/melody/v4/cli/contract"
    "github.com/precision-soft/melody/v4/cli/output"
    "github.com/precision-soft/melody/v4/clock"
    clockcontract "github.com/precision-soft/melody/v4/clock/contract"
    "github.com/precision-soft/melody/v4/container"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/container/runtime"
    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
    "github.com/precision-soft/melody/v4/logging"
    loggingcontract "github.com/precision-soft/melody/v4/logging/contract"
    messagebuscontract "github.com/precision-soft/melody/v4/messagebus/contract"
)

/* RetryPolicy is how the consume command treats a message whose handler failed. Every limit left out takes its default; MaxRetries 0, written explicitly, is no retry. */
type RetryPolicy struct {
    /* MaxRetries is how many times a failed message is re-handled before it is exhausted; 3 when left out, 0 for none, unlimited refused. */
    MaxRetries bound.Count

    /* Backoff is the delay before each retry: 1s before the first, doubled for every retry after it, capped at 1h, each field taking that default when left out. */
    Backoff bound.Backoff

    /* FailureTransportName names the registered transport an exhausted message is sent to, empty for none. */
    FailureTransportName string

    /* FailureRequeueDelay is the delay before an exhausted message the failure transport rejected is requeued; 5s when left out, at least 1ms, unlimited refused. */
    FailureRequeueDelay bound.Duration

    /* MaxDeadLetterAttempts is the failed routing to the failure transport at which the message is nacked without requeue. */
    MaxDeadLetterAttempts bound.Count

    /* Outage is how a message whose handling failed on an infrastructure outage is retried, outside MaxRetries. */
    Outage OutageRetryPolicy
}

/* OutageRetryPolicy is the retry of a failure answered as unavailable (exception.AnswersUnavailable): requeued without consuming RetryPolicy.MaxRetries, until the window that opened at the message's first such failure ends. */
type OutageRetryPolicy struct {
    /* Disabled counts an outage failure against MaxRetries, as any other failure. */
    Disabled bool

    /* Window is how long after its first outage failure a message is still requeued; 1h when left out, at least 1ms, unlimited refused. */
    Window bound.Duration

    /* Backoff is the delay before each outage retry: 5s before the first, doubled for every one after it, capped at 1m, each field taking that default when left out. */
    Backoff bound.Backoff
}

/* ConsumeCommandConfig is the configuration of the consume command; the zero value is the framework's. */
type ConsumeCommandConfig struct {
    /* Retry is the retry policy, its one source. */
    Retry RetryPolicy

    /* ShutdownTimeout is how long an in-flight handler and its ack may run after the stop signal; 30s when left out, at least 1ms, unlimited refused. */
    ShutdownTimeout bound.Duration
}

var retryMaxRetriesRule = bound.Rule[int]{
    Name:    "RetryPolicy.MaxRetries",
    Default: 3,
    Minimum: 0,
}

var retryBackoffRule = bound.BackoffRule{
    Name:           "RetryPolicy.Backoff",
    InitialDefault: time.Second,
    MaxDefault:     time.Hour,
    FactorDefault:  2,
}

var retryFailureRequeueDelayRule = bound.Rule[time.Duration]{
    Name:    "RetryPolicy.FailureRequeueDelay",
    Default: 5 * time.Second,
    Minimum: bound.TimeoutMinimum,
}

var retryMaxDeadLetterAttemptsRule = bound.Rule[int]{
    Name:              "RetryPolicy.MaxDeadLetterAttempts",
    Default:           5,
    Minimum:           1,
    UnlimitedAdmitted: true,
}

var outageRetryWindowRule = bound.Rule[time.Duration]{
    Name:    "RetryPolicy.Outage.Window",
    Default: time.Hour,
    Minimum: bound.TimeoutMinimum,
}

var outageRetryBackoffRule = bound.BackoffRule{
    Name:           "RetryPolicy.Outage.Backoff",
    InitialDefault: 5 * time.Second,
    MaxDefault:     time.Minute,
    FactorDefault:  2,
}

var consumeCommandShutdownTimeoutRule = bound.Rule[time.Duration]{
    Name:    "ConsumeCommandConfig.ShutdownTimeout",
    Default: 30 * time.Second,
    Minimum: bound.TimeoutMinimum,
}

/* NewConsumeCommand resolves the bus and the transport map from the run's scope at run time. */
func NewConsumeCommand(config ConsumeCommandConfig) *ConsumeCommand {
    retryPolicy, retryPolicyErr := resolveRetryPolicy(config.Retry)
    if nil != retryPolicyErr {
        exception.Panic(exception.FromError(retryPolicyErr))
    }

    shutdownTimeout, shutdownTimeoutErr := bound.Resolve(config.ShutdownTimeout, consumeCommandShutdownTimeoutRule)
    if nil != shutdownTimeoutErr {
        exception.Panic(exception.FromError(shutdownTimeoutErr))
    }

    return &ConsumeCommand{
        retryPolicy:     retryPolicy,
        shutdownTimeout: shutdownTimeout.Value,
    }
}

type resolvedRetryPolicy struct {
    MaxRetries                     int
    Backoff                        bound.ResolvedBackoff
    FailureTransportName           string
    FailureRequeueDelay            time.Duration
    MaxDeadLetterAttempts          int
    MaxDeadLetterAttemptsUnlimited bool
    OutageDisabled                 bool
    OutageWindow                   time.Duration
    OutageBackoff                  bound.ResolvedBackoff
}

func resolveRetryPolicy(retryPolicy RetryPolicy) (resolvedRetryPolicy, error) {
    if strings.TrimSpace(retryPolicy.FailureTransportName) != retryPolicy.FailureTransportName {
        return resolvedRetryPolicy{}, exception.NewError(
            "retry policy failure transport name has surrounding whitespace",
            exceptioncontract.Context{
                "field":     "RetryPolicy.FailureTransportName",
                "transport": retryPolicy.FailureTransportName,
            },
            nil,
        )
    }

    maxRetries, maxRetriesErr := bound.Resolve(retryPolicy.MaxRetries, retryMaxRetriesRule)
    if nil != maxRetriesErr {
        return resolvedRetryPolicy{}, maxRetriesErr
    }

    backoff, backoffErr := bound.ResolveBackoff(retryPolicy.Backoff, retryBackoffRule)
    if nil != backoffErr {
        return resolvedRetryPolicy{}, backoffErr
    }

    failureRequeueDelay, failureRequeueDelayErr := bound.Resolve(retryPolicy.FailureRequeueDelay, retryFailureRequeueDelayRule)
    if nil != failureRequeueDelayErr {
        return resolvedRetryPolicy{}, failureRequeueDelayErr
    }

    maxDeadLetterAttempts, maxDeadLetterAttemptsErr := bound.Resolve(retryPolicy.MaxDeadLetterAttempts, retryMaxDeadLetterAttemptsRule)
    if nil != maxDeadLetterAttemptsErr {
        return resolvedRetryPolicy{}, maxDeadLetterAttemptsErr
    }

    /* both are resolved for a disabled outage retry too, so a wrong value is refused in either state */
    outageWindow, outageWindowErr := bound.Resolve(retryPolicy.Outage.Window, outageRetryWindowRule)
    if nil != outageWindowErr {
        return resolvedRetryPolicy{}, outageWindowErr
    }

    outageBackoff, outageBackoffErr := bound.ResolveBackoff(retryPolicy.Outage.Backoff, outageRetryBackoffRule)
    if nil != outageBackoffErr {
        return resolvedRetryPolicy{}, outageBackoffErr
    }

    return resolvedRetryPolicy{
        MaxRetries:                     maxRetries.Value,
        Backoff:                        backoff,
        FailureTransportName:           retryPolicy.FailureTransportName,
        FailureRequeueDelay:            failureRequeueDelay.Value,
        MaxDeadLetterAttempts:          maxDeadLetterAttempts.Value,
        MaxDeadLetterAttemptsUnlimited: maxDeadLetterAttempts.Unlimited,
        OutageDisabled:                 retryPolicy.Outage.Disabled,
        OutageWindow:                   outageWindow.Value,
        OutageBackoff:                  outageBackoff,
    }, nil
}

const (
    /* ConsumeCommandName is the name the consume command registers under. */
    ConsumeCommandName = "melody:messagebus:consume"
    /* ConsumeCommandTransportFlagName names the flag of the transport the command consumes from. */
    ConsumeCommandTransportFlagName = "transport"
    /* ConsumeCommandLimitFlagName names the flag of the message count after which the command stops. */
    ConsumeCommandLimitFlagName = "limit"
    /* ConsumeCommandConcurrencyFlagName names the flag of the messages handled at once. */
    ConsumeCommandConcurrencyFlagName = "concurrency"
)

type ConsumeCommand struct {
    retryPolicy     resolvedRetryPolicy
    shutdownTimeout time.Duration
}

func (instance *ConsumeCommand) Name() string {
    return ConsumeCommandName
}

func (instance *ConsumeCommand) Description() string {
    return "consume messages from a transport and dispatch them to their handlers"
}

func (instance *ConsumeCommand) Flags() []clicontract.Flag {
    return []clicontract.Flag{
        &clicontract.StringFlag{
            Name:  ConsumeCommandTransportFlagName,
            Usage: "name of the registered transport to consume from",
        },
        &clicontract.IntFlag{
            Name:   ConsumeCommandLimitFlagName,
            Usage:  "stop after consuming this many messages; 0 means run until interrupted, a negative count is refused",
            Config: output.DecimalIntegerConfig(),
        },
        &clicontract.IntFlag{
            Name:   ConsumeCommandConcurrencyFlagName,
            Usage:  "number of messages handled concurrently; 0 or 1 means sequential, a negative count is refused",
            Config: output.DecimalIntegerConfig(),
        },
    }
}

func (instance *ConsumeCommand) Run(
    runtimeInstance containercontract.Runtime,
    commandContext *clicontract.CommandContext,
) error {
    /* the command is a singleton the cron runner can overlap with itself, so the state is run-local */
    session, sessionErr := instance.newConsumeSession(runtimeInstance)
    if nil != sessionErr {
        return sessionErr
    }

    transportName := commandContext.String(ConsumeCommandTransportFlagName)
    if "" == transportName {
        return exception.NewError("a transport name is required", nil, nil)
    }

    /* a nil or typed-nil entry names no transport, as for the failure transport, so it is refused here rather than panicking at its first Receive */
    transport, exists := session.transports[transportName]
    if false == exists || true == exception.IsNil(transport) {
        return exception.NewError(
            "unknown transport",
            map[string]any{"transport": transportName},
            nil,
        )
    }

    session.consumedTransportName = transportName

    limit := commandContext.Int(ConsumeCommandLimitFlagName)
    if 0 > limit {
        return exception.NewError("the message limit is negative", map[string]any{"flag": ConsumeCommandLimitFlagName, "value": limit}, nil)
    }

    concurrency := commandContext.Int(ConsumeCommandConcurrencyFlagName)
    if 0 > concurrency {
        return exception.NewError("the concurrency is negative", map[string]any{"flag": ConsumeCommandConcurrencyFlagName, "value": concurrency}, nil)
    }

    if 0 == concurrency {
        concurrency = 1
    }

    return session.consumeFrom(runtimeInstance, transport, int64(limit), concurrency)
}

/* consumeSession is the run-local view of one Run's collaborators, so a second overlapping Run of the same command instance shares nothing mutable with the first. */
type consumeSession struct {
    bus              messagebuscontract.Bus
    transports       map[string]messagebuscontract.Transport
    failureTransport messagebuscontract.Transport
    /* consumedTransportName is the name the run reads from, so the failure transport is told apart by name whatever its kind */
    consumedTransportName string
    retryPolicy           resolvedRetryPolicy
    shutdownTimeout       time.Duration
    clock                 clockcontract.Clock
    outageCarrierWarning  sync.Once
}

func (instance *ConsumeCommand) newConsumeSession(runtimeInstance containercontract.Runtime) (*consumeSession, error) {
    scope := runtimeInstance.Scope()

    consumeBus, consumeBusErr := ConsumeBusFromResolver(runtimeInstance.Context(), scope)
    if nil != consumeBusErr {
        return nil, consumeBusErr
    }

    transports, transportsErr := TransportsFromRuntime(runtimeInstance)
    if nil != transportsErr {
        return nil, transportsErr
    }

    return instance.sessionOver(runtimeInstance, consumeBus, transports)
}

func (instance *ConsumeCommand) sessionOver(
    runtimeInstance containercontract.Runtime,
    bus messagebuscontract.Bus,
    transports map[string]messagebuscontract.Transport,
) (*consumeSession, error) {
    failureTransport, failureTransportErr := failureTransportOf(instance.retryPolicy.FailureTransportName, transports)
    if nil != failureTransportErr {
        return nil, failureTransportErr
    }

    sessionClock, clockErr := clock.ClockFromRuntime(runtimeInstance)
    if nil != clockErr || true == exception.IsNil(sessionClock) {
        sessionClock = clock.NewSystemClock()
    }

    return &consumeSession{
        bus:              bus,
        transports:       transports,
        failureTransport: failureTransport,
        retryPolicy:      instance.retryPolicy,
        shutdownTimeout:  instance.shutdownTimeout,
        clock:            sessionClock,
    }, nil
}

/* failureTransportOf answers the transport the policy names, nil for none: one map entry, so the transport a run consumes from is the same instance when it is the failure transport itself */
func failureTransportOf(transportName string, transports map[string]messagebuscontract.Transport) (messagebuscontract.Transport, error) {
    if "" == transportName {
        return nil, nil
    }

    transport, exists := transports[transportName]
    if false == exists || true == exception.IsNil(transport) {
        return nil, exception.NewError(
            "the retry policy's failure transport names no registered transport",
            exceptioncontract.Context{
                "field":     "RetryPolicy.FailureTransportName",
                "transport": transportName,
            },
            nil,
        )
    }

    return transport, nil
}

func (instance *consumeSession) consumeFrom(
    runtimeInstance containercontract.Runtime,
    transport messagebuscontract.Transport,
    limit int64,
    concurrency int,
) error {
    signalContext, stop := signal.NotifyContext(runtimeInstance.Context(), os.Interrupt, syscall.SIGTERM)
    defer stop()

    /* an in-flight handler and its Ack or Nack run on a context that outlives the signal */
    handlerContext, cancelHandlers := context.WithCancel(context.WithoutCancel(runtimeInstance.Context()))
    defer cancelHandlers()

    signalRuntime := runtime.WithContext(runtimeInstance, signalContext)
    handlerRuntime := runtime.WithContext(runtimeInstance, handlerContext)

    subscription, receiveErr := transport.Receive(signalRuntime)
    if false == exception.IsNil(receiveErr) {
        return receiveErr
    }

    if true == exception.IsNil(subscription) {
        return exception.NewError("the transport answered no subscription", nil, nil)
    }

    queue := subscription.Envelopes()
    if nil == queue {
        return exception.NewError("the transport's subscription answered no envelopes channel", nil, nil)
    }

    workerContext, cancelWorkers := context.WithCancel(signalContext)
    defer cancelWorkers()

    var reserved int64
    var processed int64
    var loopErrOnce sync.Once
    var loopErr error
    var wait sync.WaitGroup

    for worker := 0; worker < concurrency; worker++ {
        wait.Add(1)

        go func() {
            defer wait.Done()

            for {
                /* read before the select, where a stop and a waiting delivery are both ready and Go picks between them at random, so a stopped worker would take on average one more delivery per turn */
                if nil != workerContext.Err() {
                    return
                }

                if limit > 0 && atomic.AddInt64(&reserved, 1) > limit {
                    return
                }

                select {
                case <-workerContext.Done():
                    return
                case envelopeInstance, open := <-queue:
                    if false == open {
                        if closedErr := closedStreamError(signalContext, subscription); nil != closedErr {
                            loopErrOnce.Do(func() {
                                loopErr = closedErr
                            })
                        }
                        cancelWorkers()
                        return
                    }

                    instance.consumeRecovered(handlerRuntime, transport, envelopeInstance)

                    if limit > 0 && atomic.AddInt64(&processed, 1) >= limit {
                        cancelWorkers()
                        return
                    }
                }
            }
        }()
    }

    drained := make(chan struct{})
    go func() {
        wait.Wait()
        close(drained)
    }()

    select {
    case <-drained:
        return loopErr
    case <-signalContext.Done():
    }

    select {
    case <-drained:
        return loopErr
    case <-time.After(instance.shutdownTimeout):
        /* returning runs the deferred cancelHandlers, so the grace is also the deadline for whatever is still in flight */
        return exception.NewError("consumer shutdown timed out waiting for in-flight handlers", nil, nil)
    }
}

/* nil once the stop was asked, since the stop closes the stream whatever reason the subscription gives */
func closedStreamError(signalContext context.Context, subscription messagebuscontract.Subscription) error {
    if nil != signalContext.Err() {
        return nil
    }

    streamErr := subscription.Err()
    if true == exception.IsNil(streamErr) {
        return exception.NewError("transport delivery channel closed unexpectedly", nil, nil)
    }

    return exception.NewError("transport delivery channel closed", nil, streamErr)
}

/* a panic after a settlement call leaves the delivery to the transport, since settling it twice is a fault of its own */
func (instance *consumeSession) consumeRecovered(
    runtimeInstance containercontract.Runtime,
    transport messagebuscontract.Transport,
    envelopeInstance messagebuscontract.Envelope,
) {
    settlement := &deliverySettlement{}

    defer func() {
        recoveredValue := recover()
        if nil == recoveredValue {
            return
        }

        panicErr := exception.NewError(
            "message processing panicked",
            exceptioncontract.Context{
                "recoveredValue": recoveredValue,
                "panicStack":     string(debug.Stack()),
            },
            exception.PanicCause(recoveredValue),
        )

        instance.logError(runtimeInstance, "message processing panicked outside the handler", panicErr)

        if false == settlement.attempted {
            instance.failDeliveryShielded(runtimeInstance, transport, envelopeInstance, panicErr)
        }
    }()

    instance.consumeSettling(runtimeInstance, transport, envelopeInstance, settlement)
}

/* deliverySettlement records whether a delivery's Ack, Nack or dead-letter routing was reached, so the panic barrier settles only a delivery nothing settled yet */
type deliverySettlement struct {
    attempted bool
}

/* failDeliveryShielded runs the failed-dispatch path under a recover of its own: a second panic there is logged and the delivery left to the transport */
func (instance *consumeSession) failDeliveryShielded(
    runtimeInstance containercontract.Runtime,
    transport messagebuscontract.Transport,
    envelopeInstance messagebuscontract.Envelope,
    failureErr error,
) {
    defer func() {
        recoveredValue := recover()
        if nil == recoveredValue {
            return
        }

        instance.logError(
            runtimeInstance,
            "the delivery could not be settled after a panic outside the handler",
            exception.NewError(
                "settling the delivery panicked",
                exceptioncontract.Context{
                    "recoveredValue": recoveredValue,
                },
                exception.PanicCause(recoveredValue),
            ),
        )
    }()

    instance.failDelivery(runtimeInstance, transport, envelopeInstance, failureErr, &deliverySettlement{})
}

func (instance *consumeSession) consumeSettling(
    runtimeInstance containercontract.Runtime,
    transport messagebuscontract.Transport,
    envelopeInstance messagebuscontract.Envelope,
    settlement *deliverySettlement,
) {
    messageRuntime, closeMessageScope := instance.messageRuntime(runtimeInstance, envelopeInstance)
    defer closeMessageScope()

    runRuntime := runtimeInstance
    runtimeInstance = messageRuntime

    /* a message carrying a dead-letter attempt is routed again, not dispatched: its handlers spent their retries already */
    if deadLetterAttempts := DeadLetterAttemptCount(envelopeInstance); 0 < deadLetterAttempts {
        logWarning(
            runtimeInstance,
            "the message carries a dead-letter attempt stamp; it is routed to the failure transport without running its handlers",
            loggingcontract.Context{"deadLetterAttempts": deadLetterAttempts},
        )

        settlement.attempted = true
        instance.deadLetter(runtimeInstance, transport, envelopeInstance)

        return
    }

    dispatchErr := instance.dispatchSafely(runtimeInstance, envelopeInstance)
    if nil == dispatchErr {
        /* closed before the ack: a scoped service that writes at its close and fails there leaves the message undone */
        closeErr := closeMessageScope()

        /* a scope of its own, so a settlement resolves and logs as the delivery did */
        settlementRuntime, closeSettlementScope := instance.messageRuntime(runRuntime, envelopeInstance)
        defer closeSettlementScope()

        if nil != closeErr {
            instance.failDelivery(settlementRuntime, transport, envelopeInstance, closeErr, settlement)

            return
        }

        settlement.attempted = true
        if ackErr := transport.Ack(settlementRuntime, envelopeInstance); false == exception.IsNil(ackErr) {
            instance.logError(settlementRuntime, "message ack failed", ackErr)
        }

        return
    }

    instance.failDelivery(runtimeInstance, transport, envelopeInstance, dispatchErr, settlement)
}

func (instance *consumeSession) failDelivery(
    runtimeInstance containercontract.Runtime,
    transport messagebuscontract.Transport,
    envelopeInstance messagebuscontract.Envelope,
    dispatchErr error,
    settlement *deliverySettlement,
) {
    if true == instance.failsOnAnOutage(runtimeInstance, transport, dispatchErr) {
        instance.failOutageDelivery(runtimeInstance, transport, envelopeInstance, dispatchErr, settlement)

        return
    }

    attempts := RedeliveryCount(envelopeInstance)
    if attempts < instance.retryPolicy.MaxRetries {
        instance.logError(runtimeInstance, "message handling failed, requeueing", dispatchErr)

        retried := withReplacedStamp(envelopeInstance, RedeliveryStamp{Count: attempts + 1})
        if delay := instance.retryDelay(attempts + 1); 0 < delay {
            retried = withReplacedStamp(retried, DelayStamp{Delay: delay})
        }

        settlement.attempted = true
        if nackErr := transport.Nack(runtimeInstance, retried, messagebuscontract.NackOptions{Requeue: true}); false == exception.IsNil(nackErr) {
            instance.logError(runtimeInstance, "message requeue failed", nackErr)
        }

        return
    }

    instance.logError(runtimeInstance, "message handling exhausted retries", dispatchErr)

    settlement.attempted = true
    instance.deadLetter(runtimeInstance, transport, envelopeInstance)
}

/* failsOnAnOutage answers whether the failure is retried outside MaxRetries; a transport that drops the state would make every outage failure look like the first, so its failures stay counted. */
func (instance *consumeSession) failsOnAnOutage(
    runtimeInstance containercontract.Runtime,
    transport messagebuscontract.Transport,
    dispatchErr error,
) bool {
    if true == instance.retryPolicy.OutageDisabled || false == exception.AnswersUnavailable(dispatchErr) {
        return false
    }

    if carrier, isCarrier := transport.(messagebuscontract.OutageRetryCarrier); true == isCarrier && true == carrier.CarriesOutageRetry() {
        return true
    }

    instance.outageCarrierWarning.Do(func() {
        logger := logging.LoggerFromRuntime(runtimeInstance)
        logger.Warning(
            "the consumed transport does not carry the outage retry state; an outage failure counts against RetryPolicy.MaxRetries",
            loggingcontract.Context{"transport": instance.consumedTransportName},
        )
    })

    return false
}

func (instance *consumeSession) failOutageDelivery(
    runtimeInstance containercontract.Runtime,
    transport messagebuscontract.Transport,
    envelopeInstance messagebuscontract.Envelope,
    dispatchErr error,
    settlement *deliverySettlement,
) {
    now := instance.clock.Now().UTC().Truncate(time.Millisecond)
    count := OutageRetryCount(envelopeInstance)

    /* a time ahead of this consumer's clock is another replica's: anchored here, so the window cannot be pushed out without end */
    since, carried := OutageRetrySince(envelopeInstance)
    if false == carried || true == since.After(now) {
        since = now
    }

    if 0 < count && instance.retryPolicy.OutageWindow <= now.Sub(since) {
        instance.logError(runtimeInstance, "message handling exhausted the outage retry window", dispatchErr)

        settlement.attempted = true
        instance.deadLetter(runtimeInstance, transport, envelopeInstance)

        return
    }

    /* a count a foreign publisher set at the integer's limit stays there: wrapped, it would read as none and reopen the window */
    retry := count
    if math.MaxInt > count {
        retry = count + 1
    }

    delay := instance.retryPolicy.OutageBackoff.Delay(retry)

    logger, loggerErr := runtime.FromRuntime[loggingcontract.Logger](runtimeInstance, logging.ServiceLogger)
    if nil != loggerErr || true == exception.IsNil(logger) {
        logger = logging.EmergencyLogger()
    }

    /* the first at error, the rest at warning: an outage is one error per message, not one per retry */
    level := loggingcontract.LevelError
    if 0 < count {
        level = loggingcontract.LevelWarning
    }

    logger.Log(
        level,
        "message handling failed on an infrastructure outage, requeueing outside the retry count",
        exception.LogContext(dispatchErr, exception.LogContextOptions{
            Extra: exceptioncontract.Context{
                "outageRetry": retry,
                "outageSince": since.Format(time.RFC3339Nano),
                "delay":       delay.String(),
            },
        }),
    )

    retried := withReplacedStamp(envelopeInstance, OutageRetryStamp{Count: retry, Since: since})
    retried = withReplacedStamp(retried, DelayStamp{Delay: delay})

    settlement.attempted = true
    if nackErr := transport.Nack(runtimeInstance, retried, messagebuscontract.NackOptions{Requeue: true}); nil != nackErr {
        instance.logError(runtimeInstance, "message requeue failed", nackErr)
    }
}

/* deadLetter routes an exhausted message to the failure transport, or nacks it without requeue where there is none to route it to; a refused routing requeues it with its dead-letter attempt counted, until MaxDeadLetterAttempts */
func (instance *consumeSession) deadLetter(
    runtimeInstance containercontract.Runtime,
    transport messagebuscontract.Transport,
    envelopeInstance messagebuscontract.Envelope,
) {
    /* a message dead-lettered on the failure transport itself is not sent back to it: it would be received and dead-lettered again, without end */
    if true == instance.consumesTheFailureTransport(transport) {
        logWarning(
            runtimeInstance,
            "the message is dead-lettered on the failure transport it was consumed from: it goes to that transport's own dead-letter queue, and is discarded where the transport has none",
            nil,
        )

        if nackErr := transport.Nack(runtimeInstance, envelopeInstance, messagebuscontract.NackOptions{}); false == exception.IsNil(nackErr) {
            instance.logError(runtimeInstance, "message dead-letter failed", nackErr)
        }

        return
    }

    if false == exception.IsNil(instance.failureTransport) {
        /* the replay from the failure transport starts a fresh retry budget, not the one this transport spent, and is dispatched */
        routed := withoutStamps(envelopeInstance, StampNameRedelivery, StampNameDelay, StampNameDeadLetterAttempt, StampNameOutageRetry)
        if sendErr := instance.failureTransport.Send(runtimeInstance, routed); false == exception.IsNil(sendErr) {
            instance.logError(runtimeInstance, "could not route the exhausted message to the failure transport", sendErr)

            deadLetterAttempts := DeadLetterAttemptCount(envelopeInstance)
            if false == instance.retryPolicy.MaxDeadLetterAttemptsUnlimited && deadLetterAttempts+1 >= instance.retryPolicy.MaxDeadLetterAttempts {
                instance.logError(runtimeInstance, "exhausted message dead-letter attempts; giving up requeue", sendErr)

                if nackErr := transport.Nack(runtimeInstance, envelopeInstance, messagebuscontract.NackOptions{}); false == exception.IsNil(nackErr) {
                    instance.logError(runtimeInstance, "message dead-letter failed", nackErr)
                }

                return
            }

            requeued := withReplacedStamp(
                withReplacedStamp(envelopeInstance, DeadLetterAttemptStamp{Count: deadLetterAttempts + 1}),
                DelayStamp{Delay: instance.failureRequeueDelay()},
            )
            if nackErr := transport.Nack(runtimeInstance, requeued, messagebuscontract.NackOptions{Requeue: true}); false == exception.IsNil(nackErr) {
                instance.logError(runtimeInstance, "message requeue failed after failure transport rejection", nackErr)
            }

            return
        }

        if ackErr := transport.Ack(runtimeInstance, envelopeInstance); false == exception.IsNil(ackErr) {
            instance.logError(runtimeInstance, "message ack failed", ackErr)
        }

        return
    }

    logWarning(
        runtimeInstance,
        "no failure transport configured; the dead-lettered message goes to its transport's own dead-letter queue, and is discarded where the transport has none",
        nil,
    )

    if nackErr := transport.Nack(runtimeInstance, envelopeInstance, messagebuscontract.NackOptions{}); false == exception.IsNil(nackErr) {
        instance.logError(runtimeInstance, "message dead-letter failed", nackErr)
    }
}

/* consumesTheFailureTransport answers whether the run reads the failure transport: by name for a run of the command, by identity for a session handed a transport directly */
func (instance *consumeSession) consumesTheFailureTransport(transport messagebuscontract.Transport) bool {
    if "" != instance.retryPolicy.FailureTransportName && instance.consumedTransportName == instance.retryPolicy.FailureTransportName {
        return true
    }

    return isSameTransport(instance.failureTransport, transport)
}

/* isSameTransport reports two transports that are one pointer; a transport of another kind is never read as the same. */
func isSameTransport(first messagebuscontract.Transport, second messagebuscontract.Transport) bool {
    if true == exception.IsNil(first) || true == exception.IsNil(second) {
        return false
    }

    firstValue := reflect.ValueOf(first)
    secondValue := reflect.ValueOf(second)
    if reflect.Pointer != firstValue.Kind() || reflect.Pointer != secondValue.Kind() {
        return false
    }

    return firstValue.Type() == secondValue.Type() && firstValue.Pointer() == secondValue.Pointer()
}

/* a scope per delivery, as the http kernel scopes a request, so scope state cannot leak between in-flight messages */
func (instance *consumeSession) messageRuntime(
    runtimeInstance containercontract.Runtime,
    envelopeInstance messagebuscontract.Envelope,
) (containercontract.Runtime, func() error) {
    noopClose := func() error { return nil }

    messageRuntime, childErr := runtime.NewChildRun(runtimeInstance.Context(), runtimeInstance)
    if nil != childErr {
        /* a closed run scope is the run ending, whose logger it cannot resolve: journaled on the emergency logger, and the delivery's first resolution refuses on it */
        if true == errors.Is(childErr, container.ErrScopeClosed) {
            logging.EmergencyLogger().Error(
                "failed to open message scope",
                exception.LogContext(childErr, exception.LogContextOptions{}),
            )

            return runtimeInstance, noopClose
        }

        /* any other refusal leaves the delivery on the run scope, shared with the deliveries in flight, so it is journaled */
        logger, loggerErr := runtime.FromRuntime[loggingcontract.Logger](runtimeInstance, logging.ServiceLogger)
        if nil != loggerErr || true == exception.IsNil(logger) {
            logger = logging.EmergencyLogger()
        }
        func() {
            defer containLoggerPanic()

            logger.Error(
                "failed to open message scope; the delivery runs on the run scope",
                exception.LogContext(childErr, exception.LogContextOptions{}),
            )
        }()

        return runtimeInstance, noopClose
    }

    messageScope := messageRuntime.Scope()

    baseLogger := logging.LoggerFromRuntime(runtimeInstance)

    messageId, hasMessageId := MessageId(envelopeInstance)
    if false == hasMessageId || "" == messageId {
        messageId = "-"
    }

    closed := false
    closeScope := func() error {
        if true == closed {
            return nil
        }
        closed = true

        scopeCloseErr := messageScope.CloseWithContext(context.Background())
        if nil != scopeCloseErr && false == exception.IsNil(baseLogger) {
            baseLogger.Error(
                "failed to close message scope",
                exception.LogContext(scopeCloseErr, exception.LogContextOptions{Extra: exceptioncontract.Context{"messageId": messageId}}),
            )
        }

        return scopeCloseErr
    }

    if false == exception.IsNil(baseLogger) {
        messageLogger := logging.NewRequestLogger(baseLogger, messageId, "messageId")

        overrideErr := messageScope.OverrideProtectedInstance(logging.ServiceLogger, messageLogger, containercontract.OverrideOptions{})
        if nil != overrideErr {
            baseLogger.Error(
                "failed to override message logger",
                exception.LogContext(overrideErr, exception.LogContextOptions{}),
            )
        }
    }

    return messageRuntime, closeScope
}

func (instance *consumeSession) dispatchSafely(
    runtimeInstance containercontract.Runtime,
    envelopeInstance messagebuscontract.Envelope,
) (dispatchErr error) {
    defer func() {
        recoveredValue := recover()
        if nil == recoveredValue {
            return
        }

        /* a panicking handler flows into the retry and dead-letter pipeline like a returned error, so a poison message cannot crash-loop every replica with an unchanged redelivery count */
        /* the cause is read as every other recovery boundary reads it: a typed nil answers no cause and takes the non-error path below */
        if recoveredErr := exception.PanicCause(recoveredValue); nil != recoveredErr {
            dispatchErr = exception.NewError(
                "message handler panicked",
                exceptioncontract.Context{
                    "panicStack": string(debug.Stack()),
                },
                recoveredErr,
            )

            return
        }

        dispatchErr = exception.NewError(
            "message handler panicked",
            exceptioncontract.Context{
                "recoveredValue": recoveredValue,
                "panicStack":     string(debug.Stack()),
            },
            nil,
        )
    }()

    _, err := instance.bus.Dispatch(runtimeInstance, envelopeInstance, messagebuscontract.DispatchOptions{})

    return err
}

func (instance *consumeSession) retryDelay(attempt int) time.Duration {
    if 0 >= attempt {
        return 0
    }

    return instance.retryPolicy.Backoff.Delay(attempt)
}

func (instance *consumeSession) failureRequeueDelay() time.Duration {
    return instance.retryPolicy.FailureRequeueDelay
}

/* logWarning is contained, since the settlement of the delivery follows the record */
func logWarning(runtimeInstance containercontract.Runtime, message string, context loggingcontract.Context) {
    defer containLoggerPanic()

    logger := logging.LoggerFromRuntime(runtimeInstance)
    logger.Warning(message, context)
}

func (instance *consumeSession) logError(
    runtimeInstance containercontract.Runtime,
    message string,
    err error,
) {
    logger, loggerErr := runtime.FromRuntime[loggingcontract.Logger](runtimeInstance, logging.ServiceLogger)
    if nil != loggerErr || true == exception.IsNil(logger) {
        /* these records include the only trace of a recovered panic outside the handler, so a runtime without a logger falls back rather than dropping them */
        logger = logging.EmergencyLogger()
    }

    defer containLoggerPanic()

    logger.Error(message, exception.LogContext(err, exception.LogContextOptions{}))
}

var _ clicontract.Command = (*ConsumeCommand)(nil)
