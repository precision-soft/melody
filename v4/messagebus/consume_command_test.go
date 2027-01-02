package messagebus

import (
    "context"
    "database/sql/driver"
    "errors"
    "io"
    "math"
    "strings"
    "sync"
    "sync/atomic"
    "testing"
    "time"

    "github.com/precision-soft/melody/v4/bound"
    clicontract "github.com/precision-soft/melody/v4/cli/contract"

    "github.com/precision-soft/melody/v4/clock"
    clockcontract "github.com/precision-soft/melody/v4/clock/contract"
    "github.com/precision-soft/melody/v4/container"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/container/runtime"
    "github.com/precision-soft/melody/v4/exception"
    "github.com/precision-soft/melody/v4/internal/testhelper"
    "github.com/precision-soft/melody/v4/logging"
    loggingcontract "github.com/precision-soft/melody/v4/logging/contract"
    messagebuscontract "github.com/precision-soft/melody/v4/messagebus/contract"
)

type closedQueueTransport struct {
    streamErr error
    queue     chan messagebuscontract.Envelope
}

func (instance *closedQueueTransport) Send(runtimeInstance containercontract.Runtime, envelope messagebuscontract.Envelope) error {
    return nil
}

func (instance *closedQueueTransport) Receive(runtimeInstance containercontract.Runtime) (messagebuscontract.Subscription, error) {
    return &queueSubscription{queue: instance.queue, err: instance.streamErr}, nil
}

func (instance *closedQueueTransport) Ack(runtimeInstance containercontract.Runtime, envelope messagebuscontract.Envelope) error {
    return nil
}

func (instance *closedQueueTransport) Nack(runtimeInstance containercontract.Runtime, envelope messagebuscontract.Envelope, options messagebuscontract.NackOptions) error {
    return nil
}

func (instance *closedQueueTransport) CloseWithContext(closeContext context.Context) error {
    return nil
}

func TestConsumeFrom_StopsAtLimitAndHandlesMessages(t *testing.T) {
    serviceContainer := container.NewContainer(container.ContainerConfig{})
    runtimeInstance := runtime.NewRun(context.Background(), serviceContainer.NewScope())

    transport := NewInMemoryTransport(InMemoryTransportConfig{BufferSize: bound.Of(8)})

    firstSendErr := transport.Send(runtimeInstance, NewEnvelope(consumeTestMessage{Value: 1}, nil))
    secondSendErr := transport.Send(runtimeInstance, NewEnvelope(consumeTestMessage{Value: 2}, nil))
    if nil != firstSendErr || nil != secondSendErr {
        t.Fatalf("unexpected send error: %v %v", firstSendErr, secondSendErr)
    }

    locator := NewHandlerLocator()
    var sum int
    RegisterHandler(locator, func(runtimeInstance containercontract.Runtime, message consumeTestMessage, envelope messagebuscontract.Envelope) error {
        sum += message.Value
        return nil
    })

    bus := NewManager("default", []messagebuscontract.Middleware{NewHandleMessageMiddleware(locator, HandleMiddlewareConfig{})}, ManagerConfig{})
    command := newConsumeCommandOver(bus, ConsumeCommandConfig{})

    consumeErr := mustConsumeSession(command, runtimeInstance).consumeFrom(runtimeInstance, transport, 2, 1)
    if nil != consumeErr {
        t.Fatalf("unexpected consume error: %v", consumeErr)
    }

    if 3 != sum {
        t.Fatalf("expected handlers to sum to 3, got %d", sum)
    }
}

func TestConsumeFrom_DoesNotOvershootLimitWithConcurrency(t *testing.T) {
    serviceContainer := container.NewContainer(container.ContainerConfig{})
    runtimeInstance := runtime.NewRun(context.Background(), serviceContainer.NewScope())

    transport := NewInMemoryTransport(InMemoryTransportConfig{BufferSize: bound.Of(16)})

    for value := 0; value < 8; value++ {
        if sendErr := transport.Send(runtimeInstance, NewEnvelope(consumeTestMessage{Value: 1}, nil)); nil != sendErr {
            t.Fatalf("unexpected send error: %v", sendErr)
        }
    }

    locator := NewHandlerLocator()
    var handled int64
    RegisterHandler(locator, func(runtimeInstance containercontract.Runtime, message consumeTestMessage, envelope messagebuscontract.Envelope) error {
        atomic.AddInt64(&handled, 1)
        return nil
    })

    bus := NewManager("default", []messagebuscontract.Middleware{NewHandleMessageMiddleware(locator, HandleMiddlewareConfig{})}, ManagerConfig{})
    command := newConsumeCommandOver(bus, ConsumeCommandConfig{})

    consumeErr := mustConsumeSession(command, runtimeInstance).consumeFrom(runtimeInstance, transport, 2, 8)
    if nil != consumeErr {
        t.Fatalf("unexpected consume error: %v", consumeErr)
    }

    if 2 != atomic.LoadInt64(&handled) {
        t.Fatalf("expected exactly 2 messages handled with limit 2 and concurrency 8, got %d", atomic.LoadInt64(&handled))
    }
}

func TestConsume_ExhaustsRetriesAndRoutesToFailureTransport(t *testing.T) {
    serviceContainer := container.NewContainer(container.ContainerConfig{})
    runtimeInstance := runtime.NewRun(context.Background(), serviceContainer.NewScope())

    source := NewInMemoryTransport(InMemoryTransportConfig{BufferSize: bound.Of(8)})
    failure := NewInMemoryTransport(InMemoryTransportConfig{BufferSize: bound.Of(8)})

    if sendErr := source.Send(runtimeInstance, NewEnvelope(consumeTestMessage{Value: 7}, nil)); nil != sendErr {
        t.Fatalf("unexpected send error: %v", sendErr)
    }

    var attempts int
    locator := NewHandlerLocator()
    RegisterHandler(locator, func(runtimeInstance containercontract.Runtime, message consumeTestMessage, envelope messagebuscontract.Envelope) error {
        attempts++
        return exception.NewError("handler always fails", nil, nil)
    })

    bus := NewManager("default", []messagebuscontract.Middleware{NewHandleMessageMiddleware(locator, HandleMiddlewareConfig{})}, ManagerConfig{})
    command := newConsumeCommandOverTransports(bus, ConsumeCommandConfig{Retry: RetryPolicy{MaxRetries: bound.Of(2), FailureTransportName: "failed", Backoff: bound.Backoff{Initial: bound.Of(time.Millisecond)}, MaxDeadLetterAttempts: bound.UnlimitedCount()}}, map[string]messagebuscontract.Transport{"failed": failure})

    if consumeErr := mustConsumeSession(command, runtimeInstance).consumeFrom(runtimeInstance, source, 3, 1); nil != consumeErr {
        t.Fatalf("unexpected consume error: %v", consumeErr)
    }

    if 3 != attempts {
        t.Fatalf("expected exactly three handling attempts, got %d", attempts)
    }

    failureQueueSubscription, _ := failure.Receive(runtimeInstance)

    failureQueue := failureQueueSubscription.Envelopes()
    select {
    case deadLettered := <-failureQueue:
        if 0 != RedeliveryCount(deadLettered) {
            t.Fatalf("expected the dead-lettered envelope to carry no redelivery count, got %d", RedeliveryCount(deadLettered))
        }
        if _, delayed := LastStampOfType[DelayStamp](deadLettered); true == delayed {
            t.Fatalf("expected the dead-lettered envelope to carry no delay stamp")
        }
    case <-time.After(2 * time.Second):
        t.Fatalf("expected the exhausted message to be routed to the failure transport")
    }
}

func TestConsume_AMessageReplayedFromTheFailureTransportGetsItsFullRetryBudget(t *testing.T) {
    serviceContainer := container.NewContainer(container.ContainerConfig{})
    runtimeInstance := runtime.NewRun(context.Background(), serviceContainer.NewScope())

    source := NewInMemoryTransport(InMemoryTransportConfig{BufferSize: bound.Of(8)})
    failure := NewInMemoryTransport(InMemoryTransportConfig{BufferSize: bound.Of(8)})

    if sendErr := source.Send(runtimeInstance, NewEnvelope(consumeTestMessage{Value: 7}, nil)); nil != sendErr {
        t.Fatalf("unexpected send error: %v", sendErr)
    }

    var attempts int
    locator := NewHandlerLocator()
    RegisterHandler(locator, func(runtimeInstance containercontract.Runtime, message consumeTestMessage, envelope messagebuscontract.Envelope) error {
        attempts++
        return exception.NewError("handler always fails", nil, nil)
    })

    bus := NewManager("default", []messagebuscontract.Middleware{NewHandleMessageMiddleware(locator, HandleMiddlewareConfig{})}, ManagerConfig{})
    command := newConsumeCommandOverTransports(bus, ConsumeCommandConfig{Retry: RetryPolicy{MaxRetries: bound.Of(2), FailureTransportName: "failed", Backoff: bound.Backoff{Initial: bound.Of(time.Millisecond)}, MaxDeadLetterAttempts: bound.UnlimitedCount()}}, map[string]messagebuscontract.Transport{"failed": failure})

    if consumeErr := mustConsumeSession(command, runtimeInstance).consumeFrom(runtimeInstance, source, 3, 1); nil != consumeErr {
        t.Fatalf("unexpected consume error: %v", consumeErr)
    }

    attempts = 0
    replayContext, cancelReplay := context.WithTimeout(context.Background(), 2*time.Second)
    defer cancelReplay()
    replayRuntime := runtime.NewRun(replayContext, serviceContainer.NewScope())
    _ = mustConsumeSession(command, replayRuntime).consumeFrom(replayRuntime, failure, 3, 1)

    if 3 != attempts {
        t.Fatalf("expected the replayed message handled three times, its full retry budget, got %d", attempts)
    }
}

func TestConsume_AMessageExhaustedOnTheFailureTransportItselfIsNotSentBackToIt(t *testing.T) {
    serviceContainer := container.NewContainer(container.ContainerConfig{})
    runtimeInstance := runtime.NewRun(context.Background(), serviceContainer.NewScope())

    failure := NewInMemoryTransport(InMemoryTransportConfig{BufferSize: bound.Of(8)})

    exhausted := NewEnvelope(consumeTestMessage{Value: 7}, []messagebuscontract.Stamp{RedeliveryStamp{Count: 2}})
    if sendErr := failure.Send(runtimeInstance, exhausted); nil != sendErr {
        t.Fatalf("unexpected send error: %v", sendErr)
    }

    var attempts int
    locator := NewHandlerLocator()
    RegisterHandler(locator, func(runtimeInstance containercontract.Runtime, message consumeTestMessage, envelope messagebuscontract.Envelope) error {
        attempts++
        return exception.NewError("handler always fails", nil, nil)
    })

    bus := NewManager("default", []messagebuscontract.Middleware{NewHandleMessageMiddleware(locator, HandleMiddlewareConfig{})}, ManagerConfig{})
    command := newConsumeCommandOverTransports(bus, ConsumeCommandConfig{Retry: RetryPolicy{MaxRetries: bound.Of(2), FailureTransportName: "failed", Backoff: bound.Backoff{Initial: bound.Of(time.Millisecond)}, MaxDeadLetterAttempts: bound.UnlimitedCount()}}, map[string]messagebuscontract.Transport{"failed": failure})

    if consumeErr := mustConsumeSession(command, runtimeInstance).consumeFrom(runtimeInstance, failure, 1, 1); nil != consumeErr {
        t.Fatalf("unexpected consume error: %v", consumeErr)
    }

    if 1 != attempts {
        t.Fatalf("expected the exhausted message handled once and not cycled through its own transport, got %d attempts", attempts)
    }

    failureQueueSubscription, _ := failure.Receive(runtimeInstance)

    failureQueue := failureQueueSubscription.Envelopes()
    select {
    case leftover := <-failureQueue:
        t.Fatalf("expected the message not sent back to the failure transport, found %v", leftover.Message())
    case <-time.After(100 * time.Millisecond):
    }
}

func TestConsume_ExhaustedWithoutFailureTransportDropsMessage(t *testing.T) {
    serviceContainer := container.NewContainer(container.ContainerConfig{})
    runtimeInstance := runtime.NewRun(context.Background(), serviceContainer.NewScope())

    source := NewInMemoryTransport(InMemoryTransportConfig{BufferSize: bound.Of(8)})

    if sendErr := source.Send(runtimeInstance, NewEnvelope(consumeTestMessage{Value: 9}, nil)); nil != sendErr {
        t.Fatalf("unexpected send error: %v", sendErr)
    }

    var attempts int
    locator := NewHandlerLocator()
    RegisterHandler(locator, func(runtimeInstance containercontract.Runtime, message consumeTestMessage, envelope messagebuscontract.Envelope) error {
        attempts++
        return exception.NewError("handler always fails", nil, nil)
    })

    bus := NewManager("default", []messagebuscontract.Middleware{NewHandleMessageMiddleware(locator, HandleMiddlewareConfig{})}, ManagerConfig{})
    command := newConsumeCommandOver(bus, ConsumeCommandConfig{Retry: RetryPolicy{MaxRetries: bound.Of(2), Backoff: bound.Backoff{Initial: bound.Of(time.Millisecond)}, MaxDeadLetterAttempts: bound.UnlimitedCount()}})

    if consumeErr := mustConsumeSession(command, runtimeInstance).consumeFrom(runtimeInstance, source, 3, 1); nil != consumeErr {
        t.Fatalf("unexpected consume error: %v", consumeErr)
    }

    if 3 != attempts {
        t.Fatalf("expected exactly three handling attempts, got %d", attempts)
    }

    sourceQueueSubscription, _ := source.Receive(runtimeInstance)

    sourceQueue := sourceQueueSubscription.Envelopes()
    select {
    case leftover := <-sourceQueue:
        t.Fatalf("expected the exhausted message to be dropped, found %v still queued", leftover.Message())
    case <-time.After(100 * time.Millisecond):
    }
}

type recordingNackTransport struct {
    nackCount    int
    nackRequeue  bool
    nackEnvelope messagebuscontract.Envelope
}

func (instance *recordingNackTransport) Send(runtimeInstance containercontract.Runtime, envelope messagebuscontract.Envelope) error {
    return nil
}

func (instance *recordingNackTransport) Receive(runtimeInstance containercontract.Runtime) (messagebuscontract.Subscription, error) {
    return nil, nil
}

func (instance *recordingNackTransport) Ack(runtimeInstance containercontract.Runtime, envelope messagebuscontract.Envelope) error {
    return nil
}

func (instance *recordingNackTransport) Nack(runtimeInstance containercontract.Runtime, envelope messagebuscontract.Envelope, options messagebuscontract.NackOptions) error {
    instance.nackCount++
    instance.nackRequeue = options.Requeue
    instance.nackEnvelope = envelope
    return nil
}

func (instance *recordingNackTransport) CloseWithContext(closeContext context.Context) error {
    return nil
}

type alwaysFailingTransport struct{}

func (instance *alwaysFailingTransport) Send(runtimeInstance containercontract.Runtime, envelope messagebuscontract.Envelope) error {
    return exception.NewError("failure transport is down", nil, nil)
}

func (instance *alwaysFailingTransport) Receive(runtimeInstance containercontract.Runtime) (messagebuscontract.Subscription, error) {
    return nil, nil
}

func (instance *alwaysFailingTransport) Ack(runtimeInstance containercontract.Runtime, envelope messagebuscontract.Envelope) error {
    return nil
}

func (instance *alwaysFailingTransport) Nack(runtimeInstance containercontract.Runtime, envelope messagebuscontract.Envelope, options messagebuscontract.NackOptions) error {
    return nil
}

func (instance *alwaysFailingTransport) CloseWithContext(closeContext context.Context) error {
    return nil
}

func newAlwaysFailingConsumeCommand(t *testing.T, policy RetryPolicy) (*consumeCommandOverBus, containercontract.Runtime) {
    t.Helper()

    serviceContainer := container.NewContainer(container.ContainerConfig{})
    runtimeInstance := runtime.NewRun(context.Background(), serviceContainer.NewScope())

    locator := NewHandlerLocator()
    RegisterHandler(locator, func(runtimeInstance containercontract.Runtime, message consumeTestMessage, envelope messagebuscontract.Envelope) error {
        return exception.NewError("handler always fails", nil, nil)
    })

    return newConsumeCommandOverTransports(NewManager("default", []messagebuscontract.Middleware{NewHandleMessageMiddleware(locator, HandleMiddlewareConfig{})}, ManagerConfig{}), ConsumeCommandConfig{Retry: policy}, map[string]messagebuscontract.Transport{"failed": &alwaysFailingTransport{}}), runtimeInstance
}

func TestConsume_BoundedDeadLetterStopsRequeueAfterMax(t *testing.T) {
    command, runtimeInstance := newAlwaysFailingConsumeCommand(t, RetryPolicy{
        MaxRetries:            bound.Of(0),
        FailureTransportName:  "failed",
        MaxDeadLetterAttempts: bound.Of(2),
        Backoff:               bound.Backoff{Initial: bound.Of(time.Millisecond)},
    })

    source := &recordingNackTransport{}

    mustConsumeSession(command, runtimeInstance).consumeRecovered(runtimeInstance, source, NewEnvelope(consumeTestMessage{Value: 1}, nil).WithStamps([]messagebuscontract.Stamp{DeadLetterAttemptStamp{Count: 0}}))
    if 1 != source.nackCount || false == source.nackRequeue {
        t.Fatalf("expected the first failed dead-letter routing to requeue, got nackCount=%d requeue=%v", source.nackCount, source.nackRequeue)
    }
    if 1 != DeadLetterAttemptCount(source.nackEnvelope) {
        t.Fatalf("expected the requeued envelope to carry dead-letter attempt 1, got %d", DeadLetterAttemptCount(source.nackEnvelope))
    }

    source.nackCount = 0
    mustConsumeSession(command, runtimeInstance).consumeRecovered(runtimeInstance, source, NewEnvelope(consumeTestMessage{Value: 1}, nil).WithStamps([]messagebuscontract.Stamp{DeadLetterAttemptStamp{Count: 1}}))
    if 1 != source.nackCount || true == source.nackRequeue {
        t.Fatalf("expected a nack without requeue once the dead-letter bound is reached, got nackCount=%d requeue=%v", source.nackCount, source.nackRequeue)
    }
}

type recoveringFailureTransport struct {
    alwaysFailingTransport
    sends    int
    failures int
    sent     messagebuscontract.Envelope
}

func (instance *recoveringFailureTransport) Send(runtimeInstance containercontract.Runtime, envelope messagebuscontract.Envelope) error {
    instance.sends++
    if instance.sends <= instance.failures {
        return exception.NewError("failure transport is down", nil, nil)
    }

    instance.sent = envelope

    return nil
}

func TestConsume_AMessageRequeuedAfterARefusedDeadLetterRoutingIsRoutedAgainWithoutRunningItsHandlers(t *testing.T) {
    serviceContainer := container.NewContainer(container.ContainerConfig{})
    runtimeInstance := runtime.NewRun(context.Background(), serviceContainer.NewScope())

    handled := 0
    locator := NewHandlerLocator()
    RegisterHandler(locator, func(runtimeInstance containercontract.Runtime, message consumeTestMessage, envelope messagebuscontract.Envelope) error {
        handled++
        return exception.NewError("handler always fails", nil, nil)
    })

    failureTransport := &recoveringFailureTransport{failures: 2}
    command := newConsumeCommandOverTransports(
        NewManager("default", []messagebuscontract.Middleware{NewHandleMessageMiddleware(locator, HandleMiddlewareConfig{})}, ManagerConfig{}),
        ConsumeCommandConfig{Retry: RetryPolicy{MaxRetries: bound.Of(0), FailureTransportName: "failed", Backoff: bound.Backoff{Initial: bound.Of(time.Millisecond)}}},
        map[string]messagebuscontract.Transport{"failed": failureTransport},
    )

    source := &recordingNackTransport{}
    envelope := messagebuscontract.Envelope(NewEnvelope(consumeTestMessage{Value: 1}, nil))

    for round := 1; round <= 2; round++ {
        mustConsumeSession(command, runtimeInstance).consumeRecovered(runtimeInstance, source, envelope)
        if round != source.nackCount || false == source.nackRequeue || round != DeadLetterAttemptCount(source.nackEnvelope) {
            t.Fatalf("round %d: expected the refused routing requeued with attempt %d, got nacks=%d requeue=%v attempt=%d", round, round, source.nackCount, source.nackRequeue, DeadLetterAttemptCount(source.nackEnvelope))
        }

        envelope = source.nackEnvelope
    }

    mustConsumeSession(command, runtimeInstance).consumeRecovered(runtimeInstance, source, envelope)

    if 1 != handled {
        t.Fatalf("expected the handlers run once, before the dead-letter routing, got %d runs", handled)
    }

    if 3 != failureTransport.sends || nil == failureTransport.sent || 0 != DeadLetterAttemptCount(failureTransport.sent) {
        t.Fatalf("expected the third routing to land without its dead-letter attempt stamp, got %d sends", failureTransport.sends)
    }
}

func TestConsume_AMessageCarryingADeadLetterAttemptLogsWhyItsHandlersDoNotRun(t *testing.T) {
    runtimeInstance, logger := newTestRuntimeWithRecordingLogger()

    handled := 0
    locator := NewHandlerLocator()
    RegisterHandler(locator, func(runtimeInstance containercontract.Runtime, message consumeTestMessage, envelope messagebuscontract.Envelope) error {
        handled++
        return nil
    })

    failureTransport := &recoveringFailureTransport{}
    command := newConsumeCommandOverTransports(
        NewManager("default", []messagebuscontract.Middleware{NewHandleMessageMiddleware(locator, HandleMiddlewareConfig{})}, ManagerConfig{}),
        ConsumeCommandConfig{Retry: RetryPolicy{FailureTransportName: "failed"}},
        map[string]messagebuscontract.Transport{"failed": failureTransport},
    )

    envelope := withReplacedStamp(NewEnvelope(consumeTestMessage{Value: 1}, nil), DeadLetterAttemptStamp{Count: 1})
    mustConsumeSession(command, runtimeInstance).consumeRecovered(runtimeInstance, &recordingNackTransport{}, envelope)

    if 0 != handled || 1 != failureTransport.sends {
        t.Fatalf("expected the message routed without its handlers, got %d runs and %d sends", handled, failureTransport.sends)
    }

    if false == logger.hasMessageContaining("routed to the failure transport without running its handlers") {
        t.Fatalf("expected the routing without the handlers logged, got %v", logger.messages)
    }

    if true == logger.hasMessageContaining("exhausted") {
        t.Fatalf("expected no message called exhausted, got %v", logger.messages)
    }
}

func TestConsume_UnlimitedDeadLetterAttemptsKeepRequeueing(t *testing.T) {
    command, runtimeInstance := newAlwaysFailingConsumeCommand(t, RetryPolicy{
        MaxRetries:            bound.Of(0),
        FailureTransportName:  "failed",
        Backoff:               bound.Backoff{Initial: bound.Of(time.Millisecond)},
        MaxDeadLetterAttempts: bound.UnlimitedCount(),
    })

    source := &recordingNackTransport{}

    mustConsumeSession(command, runtimeInstance).consumeRecovered(runtimeInstance, source, NewEnvelope(consumeTestMessage{Value: 1}, nil).WithStamps([]messagebuscontract.Stamp{DeadLetterAttemptStamp{Count: 99}}))
    if 1 != source.nackCount || false == source.nackRequeue {
        t.Fatalf("expected an unlimited policy to keep requeueing, got nackCount=%d requeue=%v", source.nackCount, source.nackRequeue)
    }
}

func TestNewConsumeCommand_AbsentRetryPolicyResolvesTheDefaults(t *testing.T) {
    for name, command := range map[string]*ConsumeCommand{
        "over a bus": newConsumeCommandOver(NewManager("test", nil, ManagerConfig{}), ConsumeCommandConfig{}).ConsumeCommand,
        "container":  NewConsumeCommand(ConsumeCommandConfig{}),
    } {
        policy := command.retryPolicy
        if 3 != policy.MaxRetries || (bound.ResolvedBackoff{Initial: time.Second, Max: time.Hour, Factor: 2}) != policy.Backoff || 5*time.Second != policy.FailureRequeueDelay || 5 != policy.MaxDeadLetterAttempts || true == policy.MaxDeadLetterAttemptsUnlimited {
            t.Fatalf("%s: expected the default retry policy, got %+v", name, policy)
        }
        if 30*time.Second != command.shutdownTimeout {
            t.Fatalf("%s: expected the default shutdown timeout 30s, got %v", name, command.shutdownTimeout)
        }
    }
}

func TestNewConsumeCommand_ZeroMaxRetriesIsNoRetry(t *testing.T) {
    command := newConsumeCommandOver(NewManager("test", nil, ManagerConfig{}), ConsumeCommandConfig{Retry: RetryPolicy{MaxRetries: bound.Of(0)}})
    if 0 != command.retryPolicy.MaxRetries {
        t.Fatalf("expected MaxRetries 0 to be no retry, got %d", command.retryPolicy.MaxRetries)
    }
}

func TestNewConsumeCommand_UnlimitedMaxDeadLetterAttemptsIsAdmitted(t *testing.T) {
    command := newConsumeCommandOver(NewManager("test", nil, ManagerConfig{}), ConsumeCommandConfig{Retry: RetryPolicy{MaxDeadLetterAttempts: bound.UnlimitedCount()}})
    if false == command.retryPolicy.MaxDeadLetterAttemptsUnlimited {
        t.Fatalf("expected an unlimited MaxDeadLetterAttempts to be kept")
    }
}

func TestNewConsumeCommand_RefusesAFieldOutsideItsRuleByName(t *testing.T) {
    cases := map[string]struct {
        config  ConsumeCommandConfig
        message string
        field   string
    }{
        "max retries unlimited":           {ConsumeCommandConfig{Retry: RetryPolicy{MaxRetries: bound.UnlimitedCount()}}, "the limit does not admit unlimited", "RetryPolicy.MaxRetries"},
        "max retries negative":            {ConsumeCommandConfig{Retry: RetryPolicy{MaxRetries: bound.Of(-1)}}, "the limit is below its minimum", "RetryPolicy.MaxRetries"},
        "initial backoff below 1ms":       {ConsumeCommandConfig{Retry: RetryPolicy{Backoff: bound.Backoff{Initial: bound.Of(time.Microsecond)}}}, "the limit is below its minimum", "RetryPolicy.Backoff.Initial"},
        "initial backoff unlimited":       {ConsumeCommandConfig{Retry: RetryPolicy{Backoff: bound.Backoff{Initial: bound.UnlimitedDuration()}}}, "the limit does not admit unlimited", "RetryPolicy.Backoff.Initial"},
        "max backoff below 1ms":           {ConsumeCommandConfig{Retry: RetryPolicy{Backoff: bound.Backoff{Max: bound.Of(time.Microsecond)}}}, "the limit is below its minimum", "RetryPolicy.Backoff.Max"},
        "max backoff below initial":       {ConsumeCommandConfig{Retry: RetryPolicy{Backoff: bound.Backoff{Initial: bound.Of(2 * time.Hour)}}}, "the initial backoff exceeds the maximum backoff", "RetryPolicy.Backoff.Initial"},
        "backoff factor below 1":          {ConsumeCommandConfig{Retry: RetryPolicy{Backoff: bound.Backoff{Factor: 0.5}}}, "the backoff factor is below 1", "RetryPolicy.Backoff.Factor"},
        "failure requeue delay below 1ms": {ConsumeCommandConfig{Retry: RetryPolicy{FailureRequeueDelay: bound.Of(time.Microsecond)}}, "the limit is below its minimum", "RetryPolicy.FailureRequeueDelay"},
        "dead letter attempts zero":       {ConsumeCommandConfig{Retry: RetryPolicy{MaxDeadLetterAttempts: bound.Of(0)}}, "the limit is below its minimum", "RetryPolicy.MaxDeadLetterAttempts"},
        "shutdown timeout below 1ms":      {ConsumeCommandConfig{ShutdownTimeout: bound.Of(time.Microsecond)}, "the limit is below its minimum", "ConsumeCommandConfig.ShutdownTimeout"},
        "shutdown timeout unlimited":      {ConsumeCommandConfig{ShutdownTimeout: bound.UnlimitedDuration()}, "the limit does not admit unlimited", "ConsumeCommandConfig.ShutdownTimeout"},
        "padded failure transport name":   {ConsumeCommandConfig{Retry: RetryPolicy{FailureTransportName: " failed"}}, "retry policy failure transport name has surrounding whitespace", "RetryPolicy.FailureTransportName"},
        "trailing padded failure name":    {ConsumeCommandConfig{Retry: RetryPolicy{FailureTransportName: "failed "}}, "retry policy failure transport name has surrounding whitespace", "RetryPolicy.FailureTransportName"},
        "tab padded failure name":         {ConsumeCommandConfig{Retry: RetryPolicy{FailureTransportName: "\tfailed"}}, "retry policy failure transport name has surrounding whitespace", "RetryPolicy.FailureTransportName"},
        "blank failure name":              {ConsumeCommandConfig{Retry: RetryPolicy{FailureTransportName: " "}}, "retry policy failure transport name has surrounding whitespace", "RetryPolicy.FailureTransportName"},
    }

    for name, testCase := range cases {
        t.Run(name, func(t *testing.T) {
            testhelper.AssertPanicsWithError(t, func() {
                NewConsumeCommand(testCase.config)
            }, testCase.message)

            context := recoveredPanicContext(func() {
                NewConsumeCommand(testCase.config)
            })
            if testCase.field != context["field"] {
                t.Fatalf("expected the refusal to name %s, got %v", testCase.field, context)
            }
        })
    }
}

func TestConsume_AbsentDeadLetterAttemptsStopRequeueAtFive(t *testing.T) {
    command, runtimeInstance := newAlwaysFailingConsumeCommand(t, RetryPolicy{
        MaxRetries:           bound.Of(0),
        Backoff:              bound.Backoff{Initial: bound.Of(time.Millisecond)},
        FailureTransportName: "failed",
    })

    source := &recordingNackTransport{}

    mustConsumeSession(command, runtimeInstance).consumeRecovered(runtimeInstance, source, NewEnvelope(consumeTestMessage{Value: 1}, nil).WithStamps([]messagebuscontract.Stamp{DeadLetterAttemptStamp{Count: 3}}))
    if 1 != source.nackCount || false == source.nackRequeue {
        t.Fatalf("expected the fourth failed dead-letter routing to requeue, got nackCount=%d requeue=%v", source.nackCount, source.nackRequeue)
    }

    source.nackCount = 0
    mustConsumeSession(command, runtimeInstance).consumeRecovered(runtimeInstance, source, NewEnvelope(consumeTestMessage{Value: 1}, nil).WithStamps([]messagebuscontract.Stamp{DeadLetterAttemptStamp{Count: 4}}))
    if 1 != source.nackCount || true == source.nackRequeue {
        t.Fatalf("expected the fifth failed dead-letter routing to nack without requeue, got nackCount=%d requeue=%v", source.nackCount, source.nackRequeue)
    }
}

func TestConsumeFrom_AbnormalChannelCloseReturnsError(t *testing.T) {
    serviceContainer := container.NewContainer(container.ContainerConfig{})
    runtimeInstance := runtime.NewRun(context.Background(), serviceContainer.NewScope())

    queue := make(chan messagebuscontract.Envelope)
    close(queue)

    bus := NewManager("default", []messagebuscontract.Middleware{NewHandleMessageMiddleware(NewHandlerLocator(), HandleMiddlewareConfig{})}, ManagerConfig{})
    command := newConsumeCommandOver(bus, ConsumeCommandConfig{})

    consumeErr := mustConsumeSession(command, runtimeInstance).consumeFrom(runtimeInstance, &closedQueueTransport{queue: queue}, 0, 1)
    if nil == consumeErr {
        t.Fatalf("expected an error when the delivery channel closes without a cancelled context")
    }
}

func TestConsumeFrom_AStreamThatEndsWithAReasonAnswersIt(t *testing.T) {
    serviceContainer := container.NewContainer(container.ContainerConfig{})
    runtimeInstance := runtime.NewRun(context.Background(), serviceContainer.NewScope())

    queue := make(chan messagebuscontract.Envelope)
    close(queue)

    streamErr := errors.New("the broker connection is gone")

    bus := NewManager("default", []messagebuscontract.Middleware{NewHandleMessageMiddleware(NewHandlerLocator(), HandleMiddlewareConfig{})}, ManagerConfig{})
    command := newConsumeCommandOver(bus, ConsumeCommandConfig{})

    consumeErr := mustConsumeSession(command, runtimeInstance).consumeFrom(runtimeInstance, &closedQueueTransport{queue: queue, streamErr: streamErr}, 0, 1)
    if false == errors.Is(consumeErr, streamErr) {
        t.Fatalf("expected the stream's reason in the error, got %v", consumeErr)
    }

    if false == strings.Contains(consumeErr.Error(), "transport delivery channel closed") {
        t.Fatalf("expected the error to name the closed channel, got %v", consumeErr)
    }
}

func TestConsumeFrom_AStreamThatEndsAfterTheStopAnswersNilWhateverItsReason(t *testing.T) {
    serviceContainer := container.NewContainer(container.ContainerConfig{})
    consumeContext, cancel := context.WithCancel(context.Background())
    cancel()
    runtimeInstance := runtime.NewRun(consumeContext, serviceContainer.NewScope())

    queue := make(chan messagebuscontract.Envelope)
    close(queue)

    bus := NewManager("default", []messagebuscontract.Middleware{NewHandleMessageMiddleware(NewHandlerLocator(), HandleMiddlewareConfig{})}, ManagerConfig{})
    command := newConsumeCommandOver(bus, ConsumeCommandConfig{})

    consumeErr := mustConsumeSession(command, runtimeInstance).consumeFrom(runtimeInstance, &closedQueueTransport{queue: queue, streamErr: errors.New("ignored after the stop")}, 0, 1)
    if nil != consumeErr {
        t.Fatalf("expected no error for a stream that ended after the stop, got %v", consumeErr)
    }
}

func TestClosedStreamError_AStreamClosedAfterTheStopIsNoErrorWhateverItsReason(t *testing.T) {
    reason := errors.New("the connection is gone")

    stoppedContext, stop := context.WithCancel(context.Background())
    stop()

    if closedErr := closedStreamError(stoppedContext, &queueSubscription{err: reason}); nil != closedErr {
        t.Fatalf("expected no error for a stream closed after the stop, got %v", closedErr)
    }

    if closedErr := closedStreamError(context.Background(), &queueSubscription{err: reason}); false == errors.Is(closedErr, reason) {
        t.Fatalf("expected the reason as the cause of a closure without the stop, got %v", closedErr)
    }

    if closedErr := closedStreamError(context.Background(), &queueSubscription{}); nil == closedErr || false == strings.Contains(closedErr.Error(), "closed unexpectedly") {
        t.Fatalf("expected a closure with no reason and no stop named unexpected, got %v", closedErr)
    }
}

func TestConsumeFrom_ATransportThatAnswersNoSubscriptionIsRefused(t *testing.T) {
    serviceContainer := container.NewContainer(container.ContainerConfig{})
    runtimeInstance := runtime.NewRun(context.Background(), serviceContainer.NewScope())

    bus := NewManager("default", []messagebuscontract.Middleware{}, ManagerConfig{})
    command := newConsumeCommandOver(bus, ConsumeCommandConfig{})

    consumeErr := mustConsumeSession(command, runtimeInstance).consumeFrom(runtimeInstance, &recordingNackTransport{}, 0, 1)
    if nil == consumeErr || false == strings.Contains(consumeErr.Error(), "the transport answered no subscription") {
        t.Fatalf("expected the absent subscription refused, got %v", consumeErr)
    }
}

func TestConsumeFrom_ShutdownTimeoutTimesOutWedgedHandler(t *testing.T) {
    serviceContainer := container.NewContainer(container.ContainerConfig{})
    consumeContext, cancel := context.WithCancel(context.Background())
    defer cancel()
    runtimeInstance := runtime.NewRun(consumeContext, serviceContainer.NewScope())

    transport := NewInMemoryTransport(InMemoryTransportConfig{BufferSize: bound.Of(1)})
    if sendErr := transport.Send(runtimeInstance, NewEnvelope(consumeTestMessage{Value: 1}, nil)); nil != sendErr {
        t.Fatalf("unexpected send error: %v", sendErr)
    }

    started := make(chan struct{})
    release := make(chan struct{})
    defer close(release)

    locator := NewHandlerLocator()
    RegisterHandler(locator, func(runtimeInstance containercontract.Runtime, message consumeTestMessage, envelope messagebuscontract.Envelope) error {
        close(started)
        <-release
        return nil
    })
    bus := NewManager("default", []messagebuscontract.Middleware{NewHandleMessageMiddleware(locator, HandleMiddlewareConfig{})}, ManagerConfig{})

    command := newConsumeCommandOver(bus, ConsumeCommandConfig{ShutdownTimeout: bound.Of(50 * time.Millisecond)})

    done := make(chan error, 1)
    go func() {
        done <- mustConsumeSession(command, runtimeInstance).consumeFrom(runtimeInstance, transport, 0, 1)
    }()

    select {
    case <-started:
    case <-time.After(2 * time.Second):
        t.Fatalf("the handler never started")
    }

    cancel()

    select {
    case consumeErr := <-done:
        if nil == consumeErr {
            t.Fatalf("expected a shutdown-timeout error for a wedged handler")
        }
        if false == strings.Contains(consumeErr.Error(), "timed out") {
            t.Fatalf("expected a shutdown-timeout error, got: %v", consumeErr)
        }
    case <-time.After(2 * time.Second):
        t.Fatalf("consumeFrom did not return within the grace window after the context was cancelled")
    }
}

type contextAwareTransport struct {
    streamErr error
    queue     chan messagebuscontract.Envelope

    ackCalls     int
    ackErr       error
    nackCalls    int
    nackRequeue  bool
    nackEnvelope messagebuscontract.Envelope
    nackErr      error
}

func (instance *contextAwareTransport) Send(runtimeInstance containercontract.Runtime, envelope messagebuscontract.Envelope) error {
    return nil
}

func (instance *contextAwareTransport) Receive(runtimeInstance containercontract.Runtime) (messagebuscontract.Subscription, error) {
    return &queueSubscription{queue: instance.queue, err: instance.streamErr}, nil
}

func (instance *contextAwareTransport) Ack(runtimeInstance containercontract.Runtime, envelope messagebuscontract.Envelope) error {
    instance.ackCalls++
    instance.ackErr = runtimeInstance.Context().Err()

    return instance.ackErr
}

func (instance *contextAwareTransport) Nack(runtimeInstance containercontract.Runtime, envelope messagebuscontract.Envelope, options messagebuscontract.NackOptions) error {
    instance.nackCalls++
    instance.nackRequeue = options.Requeue
    instance.nackEnvelope = envelope
    instance.nackErr = runtimeInstance.Context().Err()

    return instance.nackErr
}

func (instance *contextAwareTransport) CloseWithContext(closeContext context.Context) error {
    return nil
}

func TestConsumeFrom_ShutdownTimeoutKeepsTheHandlerAndAckContextAlive(t *testing.T) {
    serviceContainer := container.NewContainer(container.ContainerConfig{})
    parentContext, cancel := context.WithCancel(context.Background())
    defer cancel()
    runtimeInstance := runtime.NewRun(parentContext, serviceContainer.NewScope())

    transport := &contextAwareTransport{queue: make(chan messagebuscontract.Envelope, 1)}
    transport.queue <- NewEnvelope(consumeTestMessage{Value: 1}, nil)

    started := make(chan struct{})
    release := make(chan struct{})

    var handlerContextErr error
    locator := NewHandlerLocator()
    RegisterHandler(locator, func(handlerRuntime containercontract.Runtime, message consumeTestMessage, envelope messagebuscontract.Envelope) error {
        close(started)
        <-release
        handlerContextErr = handlerRuntime.Context().Err()

        return nil
    })

    bus := NewManager("default", []messagebuscontract.Middleware{NewHandleMessageMiddleware(locator, HandleMiddlewareConfig{})}, ManagerConfig{})
    command := newConsumeCommandOver(bus, ConsumeCommandConfig{ShutdownTimeout: bound.Of(5 * time.Second)})

    done := make(chan error, 1)
    go func() {
        done <- mustConsumeSession(command, runtimeInstance).consumeFrom(runtimeInstance, transport, 1, 1)
    }()

    select {
    case <-started:
    case <-time.After(2 * time.Second):
        t.Fatalf("the handler never started")
    }

    cancel()
    close(release)

    select {
    case consumeErr := <-done:
        if nil != consumeErr {
            t.Fatalf("unexpected consume error: %v", consumeErr)
        }
    case <-time.After(10 * time.Second):
        t.Fatalf("consumeFrom did not return after the in-flight handler finished")
    }

    if nil != handlerContextErr {
        t.Fatalf("the shutdown signal cancelled the in-flight handler instead of letting the grace cover it: %v", handlerContextErr)
    }

    if 1 != transport.ackCalls {
        t.Fatalf("expected exactly one ack, got %d", transport.ackCalls)
    }

    if nil != transport.ackErr {
        t.Fatalf("the ack of a message whose side effects already committed ran on a cancelled context, so the broker redelivers it: %v", transport.ackErr)
    }
}

func TestConsumeFrom_ShutdownTimeoutKeepsTheNackContextAlive(t *testing.T) {
    serviceContainer := container.NewContainer(container.ContainerConfig{})
    parentContext, cancel := context.WithCancel(context.Background())
    defer cancel()
    runtimeInstance := runtime.NewRun(parentContext, serviceContainer.NewScope())

    transport := &contextAwareTransport{queue: make(chan messagebuscontract.Envelope, 1)}
    transport.queue <- NewEnvelope(consumeTestMessage{Value: 1}, nil)

    started := make(chan struct{})
    release := make(chan struct{})

    locator := NewHandlerLocator()
    RegisterHandler(locator, func(handlerRuntime containercontract.Runtime, message consumeTestMessage, envelope messagebuscontract.Envelope) error {
        close(started)
        <-release

        return exception.NewError("handler always fails", nil, nil)
    })

    bus := NewManager("default", []messagebuscontract.Middleware{NewHandleMessageMiddleware(locator, HandleMiddlewareConfig{})}, ManagerConfig{})
    command := newConsumeCommandOver(bus, ConsumeCommandConfig{Retry: RetryPolicy{MaxRetries: bound.Of(2), Backoff: bound.Backoff{Initial: bound.Of(time.Millisecond)}, MaxDeadLetterAttempts: bound.UnlimitedCount()}, ShutdownTimeout: bound.Of(5 * time.Second)})

    done := make(chan error, 1)
    go func() {
        done <- mustConsumeSession(command, runtimeInstance).consumeFrom(runtimeInstance, transport, 1, 1)
    }()

    select {
    case <-started:
    case <-time.After(2 * time.Second):
        t.Fatalf("the handler never started")
    }

    cancel()
    close(release)

    select {
    case consumeErr := <-done:
        if nil != consumeErr {
            t.Fatalf("unexpected consume error: %v", consumeErr)
        }
    case <-time.After(10 * time.Second):
        t.Fatalf("consumeFrom did not return after the in-flight handler finished")
    }

    if 1 != transport.nackCalls || false == transport.nackRequeue {
        t.Fatalf("expected exactly one requeueing nack, got nackCalls=%d requeue=%v", transport.nackCalls, transport.nackRequeue)
    }

    if nil != transport.nackErr {
        t.Fatalf("the requeue ran on a cancelled context, so the redelivery count never reaches the broker and MaxRetries never converges: %v", transport.nackErr)
    }

    if 1 != RedeliveryCount(transport.nackEnvelope) {
        t.Fatalf("expected the requeued envelope to carry a redelivery count of 1, got %d", RedeliveryCount(transport.nackEnvelope))
    }
}

func TestRetryDelay_IsCappedAndOverflowSafe(t *testing.T) {
    capped := newConsumeCommandOver(NewManager("test", nil, ManagerConfig{}), ConsumeCommandConfig{Retry: RetryPolicy{MaxRetries: bound.Of(5), Backoff: bound.Backoff{Initial: bound.Of(time.Hour)}, MaxDeadLetterAttempts: bound.UnlimitedCount()}})
    if retryBackoffRule.MaxDefault != mustConsumeSession(capped, nil).retryDelay(100) {
        t.Fatalf("expected the delay to be capped at %v, got %v", retryBackoffRule.MaxDefault, mustConsumeSession(capped, nil).retryDelay(100))
    }

    huge := newConsumeCommandOver(NewManager("test", nil, ManagerConfig{}), ConsumeCommandConfig{Retry: RetryPolicy{MaxRetries: bound.Of(5), Backoff: bound.Backoff{Initial: bound.Of(time.Hour), Factor: 1 << 60}, MaxDeadLetterAttempts: bound.UnlimitedCount()}})
    delay := mustConsumeSession(huge, nil).retryDelay(64)
    if 0 > delay || delay > retryBackoffRule.MaxDefault {
        t.Fatalf("expected a non-negative, capped delay, got %v", delay)
    }

    linear := newConsumeCommandOver(NewManager("test", nil, ManagerConfig{}), ConsumeCommandConfig{Retry: RetryPolicy{MaxRetries: bound.Of(3), Backoff: bound.Backoff{Initial: bound.Of(time.Millisecond)}, MaxDeadLetterAttempts: bound.UnlimitedCount()}})
    if 2*time.Millisecond != mustConsumeSession(linear, nil).retryDelay(2) {
        t.Fatalf("expected the delay doubled after the first retry, got %v", mustConsumeSession(linear, nil).retryDelay(2))
    }
}

func TestRetryDelay_TheDefaultBackoffDoublesFromOneSecond(t *testing.T) {
    session := mustConsumeSession(newConsumeCommandOver(NewManager("test", nil, ManagerConfig{}), ConsumeCommandConfig{}), nil)

    for attempt, expected := range map[int]time.Duration{0: 0, 1: time.Second, 2: 2 * time.Second, 3: 4 * time.Second, 13: time.Hour} {
        if expected != session.retryDelay(attempt) {
            t.Fatalf("attempt %d: expected %s, got %s", attempt, expected, session.retryDelay(attempt))
        }
    }
}

func TestFailureRequeueDelay_IsTheConfiguredDelayWhateverTheBackoff(t *testing.T) {
    absent := newConsumeCommandOver(NewManager("test", nil, ManagerConfig{}), ConsumeCommandConfig{Retry: RetryPolicy{Backoff: bound.Backoff{Initial: bound.Of(time.Hour)}}})
    if retryFailureRequeueDelayRule.Default != mustConsumeSession(absent, nil).failureRequeueDelay() {
        t.Fatalf("expected the default failure requeue delay beside a long backoff, got %v", mustConsumeSession(absent, nil).failureRequeueDelay())
    }

    configured := newConsumeCommandOver(NewManager("test", nil, ManagerConfig{}), ConsumeCommandConfig{Retry: RetryPolicy{Backoff: bound.Backoff{Initial: bound.Of(time.Second)}, FailureRequeueDelay: bound.Of(time.Minute)}})
    if time.Minute != mustConsumeSession(configured, nil).failureRequeueDelay() {
        t.Fatalf("expected the configured failure requeue delay, got %v", mustConsumeSession(configured, nil).failureRequeueDelay())
    }
}

func TestRetryDelay_MaxBackoffOverride(t *testing.T) {
    command := newConsumeCommandOver(NewManager("test", nil, ManagerConfig{}), ConsumeCommandConfig{Retry: RetryPolicy{MaxRetries: bound.Of(5), Backoff: bound.Backoff{Initial: bound.Of(time.Minute), Max: bound.Of(10 * time.Minute)}, MaxDeadLetterAttempts: bound.UnlimitedCount()}})

    if 10*time.Minute != mustConsumeSession(command, nil).retryDelay(100) {
        t.Fatalf("expected the delay to be capped at the overridden Backoff.Max 10m, got %v", mustConsumeSession(command, nil).retryDelay(100))
    }
}

func TestFailureRequeueDelay_Override(t *testing.T) {
    command := newConsumeCommandOver(NewManager("test", nil, ManagerConfig{}), ConsumeCommandConfig{Retry: RetryPolicy{MaxRetries: bound.Of(3), FailureRequeueDelay: bound.Of(7 * time.Second), Backoff: bound.Backoff{Initial: bound.Of(time.Millisecond)}, MaxDeadLetterAttempts: bound.UnlimitedCount()}})

    if 7*time.Second != mustConsumeSession(command, nil).failureRequeueDelay() {
        t.Fatalf("expected the overridden failure requeue delay 7s, got %v", mustConsumeSession(command, nil).failureRequeueDelay())
    }
}

func TestConsume_PanickingHandlerFlowsIntoRetryPipeline(t *testing.T) {
    serviceContainer := container.NewContainer(container.ContainerConfig{})
    runtimeInstance := runtime.NewRun(context.Background(), serviceContainer.NewScope())

    source := NewInMemoryTransport(InMemoryTransportConfig{BufferSize: bound.Of(8)})
    failure := NewInMemoryTransport(InMemoryTransportConfig{BufferSize: bound.Of(8)})

    if sendErr := source.Send(runtimeInstance, NewEnvelope(consumeTestMessage{Value: 13}, nil)); nil != sendErr {
        t.Fatalf("unexpected send error: %v", sendErr)
    }

    var attempts int
    locator := NewHandlerLocator()
    RegisterHandler(locator, func(runtimeInstance containercontract.Runtime, message consumeTestMessage, envelope messagebuscontract.Envelope) error {
        attempts++
        panic("poison message handler")
    })

    bus := NewManager("default", []messagebuscontract.Middleware{NewHandleMessageMiddleware(locator, HandleMiddlewareConfig{})}, ManagerConfig{})
    command := newConsumeCommandOverTransports(bus, ConsumeCommandConfig{Retry: RetryPolicy{MaxRetries: bound.Of(2), FailureTransportName: "failed", Backoff: bound.Backoff{Initial: bound.Of(time.Millisecond)}, MaxDeadLetterAttempts: bound.UnlimitedCount()}}, map[string]messagebuscontract.Transport{"failed": failure})

    if consumeErr := mustConsumeSession(command, runtimeInstance).consumeFrom(runtimeInstance, source, 3, 1); nil != consumeErr {
        t.Fatalf("unexpected consume error: %v", consumeErr)
    }

    if 3 != attempts {
        t.Fatalf("expected the panicking handler to be retried like an erroring one (three attempts), got %d", attempts)
    }

    failureQueueSubscription, _ := failure.Receive(runtimeInstance)

    failureQueue := failureQueueSubscription.Envelopes()
    select {
    case deadLettered := <-failureQueue:
        if 0 != RedeliveryCount(deadLettered) {
            t.Fatalf("expected the dead-lettered envelope to start a fresh retry budget, got a redelivery count of %d", RedeliveryCount(deadLettered))
        }
    case <-time.After(2 * time.Second):
        t.Fatalf("expected the poison message to reach the failure transport instead of crashing the consumer")
    }
}

func TestDispatchSafely_ConvertsErrorPanicIntoDispatchError(t *testing.T) {
    serviceContainer := container.NewContainer(container.ContainerConfig{})
    runtimeInstance := runtime.NewRun(context.Background(), serviceContainer.NewScope())

    locator := NewHandlerLocator()
    RegisterHandler(locator, func(runtimeInstance containercontract.Runtime, message consumeTestMessage, envelope messagebuscontract.Envelope) error {
        panic(exception.NewError("handler exploded", nil, nil))
    })

    bus := NewManager("default", []messagebuscontract.Middleware{NewHandleMessageMiddleware(locator, HandleMiddlewareConfig{})}, ManagerConfig{})
    command := newConsumeCommandOver(bus, ConsumeCommandConfig{})

    dispatchErr := mustConsumeSession(command, runtimeInstance).dispatchSafely(runtimeInstance, NewEnvelope(consumeTestMessage{Value: 1}, nil))
    if nil == dispatchErr {
        t.Fatalf("expected the panic to surface as a dispatch error")
    }

    if false == strings.Contains(dispatchErr.Error(), "message handler panicked") {
        t.Fatalf("expected the dispatch error to identify the handler panic, got %v", dispatchErr)
    }
}

type consumeNilPanicError struct {
    reason string
}

func (instance *consumeNilPanicError) Error() string {
    return instance.reason
}

func TestDispatchSafely_ATypedNilPanicIsAnsweredWithoutACause(t *testing.T) {
    serviceContainer := container.NewContainer(container.ContainerConfig{})
    runtimeInstance := runtime.NewRun(context.Background(), serviceContainer.NewScope())

    locator := NewHandlerLocator()
    RegisterHandler(locator, func(runtimeInstance containercontract.Runtime, message consumeTestMessage, envelope messagebuscontract.Envelope) error {
        var typedNil *consumeNilPanicError

        panic(typedNil)
    })

    bus := NewManager("default", []messagebuscontract.Middleware{NewHandleMessageMiddleware(locator, HandleMiddlewareConfig{})}, ManagerConfig{})
    command := newConsumeCommandOver(bus, ConsumeCommandConfig{})

    dispatchErr := mustConsumeSession(command, runtimeInstance).dispatchSafely(runtimeInstance, NewEnvelope(consumeTestMessage{Value: 1}, nil))
    melodyErr, isMelodyErr := dispatchErr.(*exception.Error)
    if false == isMelodyErr || "message handler panicked" != melodyErr.Message() {
        t.Fatalf("expected the panic to surface as a dispatch error, got %v", dispatchErr)
    }

    if nil != melodyErr.Unwrap() {
        t.Fatalf("expected no cause for a typed-nil panic, got %#v", melodyErr.Unwrap())
    }

    if _, carried := melodyErr.Context()["recoveredValue"]; false == carried {
        t.Fatalf("expected the recovered value carried as for a non-error panic, got %v", melodyErr.Context())
    }

    _ = exception.LogContext(dispatchErr, exception.LogContextOptions{})
}

type typedNilAckPanickingTransport struct {
    recordingNackTransport
}

func (instance *typedNilAckPanickingTransport) Ack(runtimeInstance containercontract.Runtime, envelope messagebuscontract.Envelope) error {
    var typedNil *consumeNilPanicError

    panic(typedNil)
}

type panicRecordCapturingLogger struct {
    messageRecordingLogger
    panicContext loggingcontract.Context
}

func (instance *panicRecordCapturingLogger) Error(message string, context loggingcontract.Context) {
    instance.record(message)

    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    if "message processing panicked outside the handler" == message {
        instance.panicContext = context
    }
}

func TestConsumeRecovered_ATypedNilPanicOutsideTheHandlerIsLoggedWithoutACause(t *testing.T) {
    serviceContainer := container.NewContainer(container.ContainerConfig{})
    scope := serviceContainer.NewScope()
    logger := &panicRecordCapturingLogger{}
    scope.MustOverrideProtectedInstance(logging.ServiceLogger, logger, container.OverrideOptions{})
    runtimeInstance := runtime.NewRun(context.Background(), scope)

    locator := NewHandlerLocator()
    RegisterHandler(locator, func(runtimeInstance containercontract.Runtime, message consumeTestMessage, envelope messagebuscontract.Envelope) error {
        return nil
    })

    bus := NewManager("default", []messagebuscontract.Middleware{NewHandleMessageMiddleware(locator, HandleMiddlewareConfig{})}, ManagerConfig{})
    command := newConsumeCommandOver(bus, ConsumeCommandConfig{})

    mustConsumeSession(command, runtimeInstance).consumeRecovered(runtimeInstance, &typedNilAckPanickingTransport{}, NewEnvelope(consumeTestMessage{Value: 1}, nil))

    logger.mutex.Lock()
    defer logger.mutex.Unlock()

    if nil == logger.panicContext {
        t.Fatalf("expected the panic outside the handler logged")
    }

    if _, hasCause := logger.panicContext["cause"]; true == hasCause {
        t.Fatalf("expected no cause for a typed-nil panic, got %v", logger.panicContext)
    }
}

type stampsPanickingOnceEnvelope struct {
    messagebuscontract.Envelope
    reads int
}

func (instance *stampsPanickingOnceEnvelope) Stamps() []messagebuscontract.Stamp {
    instance.reads = instance.reads + 1
    if 1 == instance.reads {
        panic("the scope setup failed")
    }

    return instance.Envelope.Stamps()
}

func TestConsumeRecovered_APanicBeforeTheSettlementRequeuesTheDeliveryWithItsRedeliveryCounted(t *testing.T) {
    runtimeInstance, _ := newTestRuntimeWithRecordingLogger()

    handled := 0
    locator := NewHandlerLocator()
    RegisterHandler(locator, func(runtimeInstance containercontract.Runtime, message consumeTestMessage, envelope messagebuscontract.Envelope) error {
        handled = handled + 1
        return nil
    })

    command := newConsumeCommandOver(
        NewManager("default", []messagebuscontract.Middleware{NewHandleMessageMiddleware(locator, HandleMiddlewareConfig{})}, ManagerConfig{}),
        ConsumeCommandConfig{},
    )

    transport := &recordingNackTransport{}
    mustConsumeSession(command, runtimeInstance).consumeRecovered(runtimeInstance, transport, &stampsPanickingOnceEnvelope{Envelope: NewEnvelope(consumeTestMessage{Value: 1}, nil)})

    if 0 != handled {
        t.Fatalf("expected no handler run before the panic, got %d", handled)
    }

    if 1 != transport.nackCount || false == transport.nackRequeue {
        t.Fatalf("expected the delivery requeued once, got %d nacks, requeue %v", transport.nackCount, transport.nackRequeue)
    }

    if 1 != RedeliveryCount(transport.nackEnvelope) {
        t.Fatalf("expected the redelivery counted, got %d", RedeliveryCount(transport.nackEnvelope))
    }
}

func TestConsume_MessagesGetIsolatedScopes(t *testing.T) {
    serviceContainer := container.NewContainer(container.ContainerConfig{})
    runtimeInstance := runtime.NewRun(context.Background(), serviceContainer.NewScope())

    transport := NewInMemoryTransport(InMemoryTransportConfig{BufferSize: bound.Of(8)})

    if sendErr := transport.Send(runtimeInstance, NewEnvelope(consumeTestMessage{Value: 1}, nil)); nil != sendErr {
        t.Fatalf("unexpected send error: %v", sendErr)
    }
    if sendErr := transport.Send(runtimeInstance, NewEnvelope(consumeTestMessage{Value: 2}, nil)); nil != sendErr {
        t.Fatalf("unexpected send error: %v", sendErr)
    }

    var leaked int64
    locator := NewHandlerLocator()
    RegisterHandler(locator, func(handlerRuntime containercontract.Runtime, message consumeTestMessage, envelope messagebuscontract.Envelope) error {
        if true == handlerRuntime.Scope().Has("service.ambient") {
            atomic.AddInt64(&leaked, 1)
        }

        handlerRuntime.Scope().MustOverrideProtectedInstance("service.ambient", &consumeTestMessage{Value: message.Value}, container.OverrideOptions{})

        return nil
    })

    bus := NewManager("default", []messagebuscontract.Middleware{NewHandleMessageMiddleware(locator, HandleMiddlewareConfig{})}, ManagerConfig{})
    command := newConsumeCommandOver(bus, ConsumeCommandConfig{})

    if consumeErr := mustConsumeSession(command, runtimeInstance).consumeFrom(runtimeInstance, transport, 2, 1); nil != consumeErr {
        t.Fatalf("unexpected consume error: %v", consumeErr)
    }

    if 0 != atomic.LoadInt64(&leaked) {
        t.Fatalf("expected scope-based ambient state not to leak across messages, got %d leaks", atomic.LoadInt64(&leaked))
    }
}

type contextCapturingLogger struct {
    mutex    sync.Mutex
    contexts []loggingcontract.Context
}

func (instance *contextCapturingLogger) Log(level loggingcontract.Level, message string, context loggingcontract.Context) {
}

func (instance *contextCapturingLogger) Debug(message string, context loggingcontract.Context) {}

func (instance *contextCapturingLogger) Info(message string, context loggingcontract.Context) {
    instance.mutex.Lock()
    instance.contexts = append(instance.contexts, context)
    instance.mutex.Unlock()
}

func (instance *contextCapturingLogger) Warning(message string, context loggingcontract.Context) {}

func (instance *contextCapturingLogger) Error(message string, context loggingcontract.Context) {}

func (instance *contextCapturingLogger) Emergency(message string, context loggingcontract.Context) {
}

func (instance *contextCapturingLogger) Enabled(level loggingcontract.Level) bool {
    return true
}

func (instance *contextCapturingLogger) CauseChainDepth() int {
    return 8
}

func TestConsume_MessageScopeCarriesMessageIdLogger(t *testing.T) {
    serviceContainer := container.NewContainer(container.ContainerConfig{})

    capturing := &contextCapturingLogger{}

    baseScope := serviceContainer.NewScope()
    baseScope.MustOverrideProtectedInstance(logging.ServiceLogger, capturing, container.OverrideOptions{})

    runtimeInstance := runtime.NewRun(context.Background(), baseScope)

    transport := NewInMemoryTransport(InMemoryTransportConfig{BufferSize: bound.Of(8)})

    envelope := NewEnvelope(consumeTestMessage{Value: 9}, []messagebuscontract.Stamp{MessageIdStamp{MessageId: "msg-e2e-9"}})
    if sendErr := transport.Send(runtimeInstance, envelope); nil != sendErr {
        t.Fatalf("unexpected send error: %v", sendErr)
    }

    locator := NewHandlerLocator()
    RegisterHandler(locator, func(handlerRuntime containercontract.Runtime, message consumeTestMessage, envelope messagebuscontract.Envelope) error {
        handlerLogger := logging.LoggerFromRuntime(handlerRuntime)
        if nil != handlerLogger {
            handlerLogger.Info("handled", nil)
        }

        return nil
    })

    bus := NewManager("default", []messagebuscontract.Middleware{NewHandleMessageMiddleware(locator, HandleMiddlewareConfig{})}, ManagerConfig{})
    command := newConsumeCommandOver(bus, ConsumeCommandConfig{})

    if consumeErr := mustConsumeSession(command, runtimeInstance).consumeFrom(runtimeInstance, transport, 1, 1); nil != consumeErr {
        t.Fatalf("unexpected consume error: %v", consumeErr)
    }

    capturing.mutex.Lock()
    defer capturing.mutex.Unlock()

    if 1 != len(capturing.contexts) {
        t.Fatalf("expected exactly one handler log line, got %d", len(capturing.contexts))
    }

    if "msg-e2e-9" != capturing.contexts[0]["messageId"] {
        t.Fatalf("expected the handler log context to carry the message id, got %v", capturing.contexts[0])
    }
}

func TestRun_OverlappingRunsShareNoMutableState(t *testing.T) {
    serviceContainer := container.NewContainer(container.ContainerConfig{})

    locator := NewHandlerLocator()
    RegisterHandler(locator, func(runtimeInstance containercontract.Runtime, message consumeTestMessage, envelope messagebuscontract.Envelope) error {
        return nil
    })
    consumeBus := NewManager("consume", []messagebuscontract.Middleware{NewHandleMessageMiddleware(locator, HandleMiddlewareConfig{})}, ManagerConfig{})

    serviceContainer.MustRegister(ServiceConsumeBus, func(containercontract.Resolver) (messagebuscontract.Bus, error) {
        return consumeBus, nil
    }, container.RegisterOptions{})

    transport := NewInMemoryTransport(InMemoryTransportConfig{BufferSize: bound.Of(8)})
    RegisterTransports(
        transportRegistrarAdapter{serviceContainer: serviceContainer},
        map[string]messagebuscontract.Transport{"async": transport},
    )

    runtimeInstance := runtime.NewRun(context.Background(), serviceContainer.NewScope())

    for message := 0; message < 4; message++ {
        if sendErr := transport.Send(runtimeInstance, NewEnvelope(consumeTestMessage{Value: message}, nil)); nil != sendErr {
            t.Fatalf("unexpected send error: %v", sendErr)
        }
    }

    command := NewConsumeCommand(ConsumeCommandConfig{})

    var wait sync.WaitGroup
    for overlap := 0; overlap < 2; overlap++ {
        wait.Add(1)
        go func() {
            defer wait.Done()

            session := mustConsumeSession(command, runtimeInstance)
            if runErr := session.consumeFrom(runtimeInstance, session.transports["async"], 2, 2); nil != runErr {
                t.Errorf("unexpected consume error: %v", runErr)
            }
        }()
    }

    wait.Wait()
}

func countStampsNamed(envelopeInstance messagebuscontract.Envelope, stampName string) int {
    count := 0
    for _, stamp := range envelopeInstance.Stamps() {
        if stampName == stamp.StampName() {
            count++
        }
    }

    return count
}

func TestConsume_AMessageRequeuedForEverCarriesOneStampPerCounter(t *testing.T) {
    command, runtimeInstance := newAlwaysFailingConsumeCommand(t, RetryPolicy{
        MaxRetries:            bound.Of(0),
        FailureTransportName:  "failed",
        Backoff:               bound.Backoff{Initial: bound.Of(time.Millisecond)},
        MaxDeadLetterAttempts: bound.UnlimitedCount(),
    })

    source := &recordingNackTransport{}
    envelopeInstance := NewEnvelope(consumeTestMessage{Value: 1}, nil)
    for cycle := 0; cycle < 100; cycle++ {
        mustConsumeSession(command, runtimeInstance).consumeRecovered(runtimeInstance, source, envelopeInstance)
        envelopeInstance = source.nackEnvelope
    }

    if 100 != DeadLetterAttemptCount(envelopeInstance) {
        t.Fatalf("expected dead-letter attempt 100, got %d", DeadLetterAttemptCount(envelopeInstance))
    }

    if 1 != countStampsNamed(envelopeInstance, StampNameDeadLetterAttempt) || 1 != countStampsNamed(envelopeInstance, StampNameDelay) {
        t.Fatalf("expected one dead-letter and one delay stamp, got %d and %d", countStampsNamed(envelopeInstance, StampNameDeadLetterAttempt), countStampsNamed(envelopeInstance, StampNameDelay))
    }
}

func TestConsume_AMessageRetriedManyTimesCarriesOneRedeliveryStamp(t *testing.T) {
    command, runtimeInstance := newAlwaysFailingConsumeCommand(t, RetryPolicy{MaxRetries: bound.Of(50), Backoff: bound.Backoff{Initial: bound.Of(time.Millisecond)}, MaxDeadLetterAttempts: bound.UnlimitedCount()})

    source := &recordingNackTransport{}
    envelopeInstance := NewEnvelope(consumeTestMessage{Value: 1}, nil)
    for cycle := 0; cycle < 50; cycle++ {
        mustConsumeSession(command, runtimeInstance).consumeRecovered(runtimeInstance, source, envelopeInstance)
        envelopeInstance = source.nackEnvelope
    }

    if 50 != RedeliveryCount(envelopeInstance) || 1 != countStampsNamed(envelopeInstance, StampNameRedelivery) {
        t.Fatalf("expected one redelivery stamp counting 50, got %d stamps counting %d", countStampsNamed(envelopeInstance, StampNameRedelivery), RedeliveryCount(envelopeInstance))
    }

    if 1 < countStampsNamed(envelopeInstance, StampNameDelay) {
        t.Fatalf("expected at most one delay stamp, got %d", countStampsNamed(envelopeInstance, StampNameDelay))
    }
}

type foreignStampedEnvelope struct {
    stamps []messagebuscontract.Stamp
}

func (instance *foreignStampedEnvelope) Message() any {
    return nil
}

func (instance *foreignStampedEnvelope) Stamps() []messagebuscontract.Stamp {
    return instance.stamps
}

func (instance *foreignStampedEnvelope) WithStamps(stamps []messagebuscontract.Stamp) messagebuscontract.Envelope {
    return &foreignStampedEnvelope{stamps: append(append([]messagebuscontract.Stamp{}, instance.stamps...), stamps...)}
}

func TestWithReplacedStamp_KeepsTheOtherStampsAndAppendsOnAForeignEnvelope(t *testing.T) {
    replaced := withReplacedStamp(NewEnvelope(consumeTestMessage{Value: 1}, []messagebuscontract.Stamp{HandledStamp{HandlerName: "a"}, DelayStamp{Delay: time.Second}}), DelayStamp{Delay: time.Minute})
    if 1 != countStampsNamed(replaced, StampNameHandled) || 1 != countStampsNamed(replaced, StampNameDelay) {
        t.Fatalf("expected the handled stamp kept and one delay stamp, got %v", replaced.Stamps())
    }

    if delayStamp, _ := LastStampOfType[DelayStamp](replaced); time.Minute != delayStamp.Delay {
        t.Fatalf("expected the replacing delay, got %v", delayStamp.Delay)
    }

    foreign := withReplacedStamp(&foreignStampedEnvelope{stamps: []messagebuscontract.Stamp{DelayStamp{Delay: time.Second}}}, DelayStamp{Delay: time.Minute})
    if 2 != countStampsNamed(foreign, StampNameDelay) {
        t.Fatalf("expected the stamp appended on a foreign envelope, got %v", foreign.Stamps())
    }
}

func TestConsumeCommand_IntegerFlagsParseInBaseTen(t *testing.T) {
    for _, flagName := range []string{"limit", "concurrency"} {
        for spelling, expected := range map[string]int{"010": 10, "08": 8} {
            observed := -1

            engineCommand := &clicontract.CommandContext{
                Name:  "probe",
                Flags: (&ConsumeCommand{}).Flags(),
                ExitErrHandler: func(context.Context, *clicontract.CommandContext, error) {
                },
                Action: func(_ context.Context, actionCommand *clicontract.CommandContext) error {
                    observed = actionCommand.Int(flagName)

                    return nil
                },
            }

            if runErr := engineCommand.Run(context.Background(), []string{"probe", "--" + flagName + "=" + spelling}); nil != runErr {
                t.Fatalf("expected --%s=%s to parse, got %v", flagName, spelling, runErr)
            }

            if expected != observed {
                t.Fatalf("expected --%s=%s to read as %d, got %d", flagName, spelling, expected, observed)
            }
        }
    }
}

func TestConsumeFrom_AStoppedWorkerTakesNoFurtherDelivery(t *testing.T) {
    for run := 0; run < 20; run++ {
        serviceContainer := container.NewContainer(container.ContainerConfig{})
        cancelledContext, cancel := context.WithCancel(context.Background())
        cancel()
        runtimeInstance := runtime.NewRun(cancelledContext, serviceContainer.NewScope())

        queue := make(chan messagebuscontract.Envelope, 64)
        for value := 0; value < 64; value++ {
            queue <- NewEnvelope(consumeTestMessage{Value: value}, nil)
        }

        locator := NewHandlerLocator()
        var handled int64
        RegisterHandler(locator, func(runtimeInstance containercontract.Runtime, message consumeTestMessage, envelope messagebuscontract.Envelope) error {
            atomic.AddInt64(&handled, 1)
            return nil
        })

        command := newConsumeCommandOver(NewManager("default", []messagebuscontract.Middleware{NewHandleMessageMiddleware(locator, HandleMiddlewareConfig{})}, ManagerConfig{}), ConsumeCommandConfig{})

        _ = mustConsumeSession(command, runtimeInstance).consumeFrom(runtimeInstance, &closedQueueTransport{queue: queue}, 0, 1)

        if 0 != atomic.LoadInt64(&handled) {
            t.Fatalf("run %d: expected no delivery taken after the stop, got %d", run, atomic.LoadInt64(&handled))
        }
    }
}

func TestConsume_MessageRuntimeOpensAChildScopeAndKeepsTheRunsWhenItsScopeClosed(t *testing.T) {
    serviceContainer := container.NewContainer(container.ContainerConfig{})
    baseScope := serviceContainer.NewScope()
    runtimeInstance := runtime.NewRun(context.Background(), baseScope)

    bus := NewManager("default", []messagebuscontract.Middleware{}, ManagerConfig{})
    session := mustConsumeSession(newConsumeCommandOver(bus, ConsumeCommandConfig{}), runtimeInstance)
    envelope := NewEnvelope(consumeTestMessage{Value: 1}, nil)

    messageRuntime, closeScope := session.messageRuntime(runtimeInstance, envelope)
    if baseScope == messageRuntime.Scope() {
        t.Fatalf("expected the delivery to hold a scope of its own")
    }
    closeScope()

    _ = baseScope.CloseWithContext(context.Background())

    closedRuntime, closeClosed := session.messageRuntime(runtimeInstance, envelope)
    defer closeClosed()

    if runtimeInstance != closedRuntime {
        t.Fatalf("expected the run's runtime kept once its scope closed")
    }
}

type consumeNonSpawningScope struct {
    containercontract.Scope
}

func TestConsume_AMessageScopeRefusedForAnotherReasonThanItsCloseIsJournaled(t *testing.T) {
    serviceContainer := container.NewContainer(container.ContainerConfig{})
    baseScope := serviceContainer.NewScope()
    logger := &messageRecordingLogger{}
    baseScope.MustOverrideProtectedInstance(logging.ServiceLogger, logger, container.OverrideOptions{})
    runtimeInstance := runtime.NewRun(context.Background(), &consumeNonSpawningScope{Scope: baseScope})

    session := mustConsumeSession(newConsumeCommandOver(NewManager("default", []messagebuscontract.Middleware{}, ManagerConfig{}), ConsumeCommandConfig{}), runtimeInstance)

    messageRuntime, closeScope := session.messageRuntime(runtimeInstance, NewEnvelope(consumeTestMessage{Value: 1}, nil))
    defer closeScope()

    if runtimeInstance != messageRuntime {
        t.Fatalf("expected the run's runtime kept when no child scope opens")
    }

    if false == logger.hasMessageContaining("failed to open message scope; the delivery runs on the run scope") {
        t.Fatalf("expected the refused child scope journaled, got %v", logger.messages)
    }
}

func TestConsume_AFailureTransportNameNoTransportCarriesRefusesTheRun(t *testing.T) {
    command := newConsumeCommandOverTransports(
        NewManager("default", nil, ManagerConfig{}),
        ConsumeCommandConfig{Retry: RetryPolicy{FailureTransportName: "failed"}},
        map[string]messagebuscontract.Transport{"orders": NewInMemoryTransport(InMemoryTransportConfig{})},
    )

    session, sessionErr := command.newConsumeSession(nil)
    if nil != session || nil == sessionErr {
        t.Fatalf("expected the run refused, got session %v and error %v", session, sessionErr)
    }

    refusal, _ := sessionErr.(*exception.Error)
    if nil == refusal || "the retry policy's failure transport names no registered transport" != refusal.Message() || "RetryPolicy.FailureTransportName" != refusal.Context()["field"] || "failed" != refusal.Context()["transport"] {
        t.Fatalf("expected the refusal to name the field and the transport, got %v", sessionErr)
    }
}

func TestConsume_TheFailureTransportIsTheRegisteredTransportItsNameNames(t *testing.T) {
    failure := NewInMemoryTransport(InMemoryTransportConfig{})
    command := newConsumeCommandOverTransports(
        NewManager("default", nil, ManagerConfig{}),
        ConsumeCommandConfig{Retry: RetryPolicy{FailureTransportName: "failed"}},
        map[string]messagebuscontract.Transport{"orders": NewInMemoryTransport(InMemoryTransportConfig{}), "failed": failure},
    )

    session, sessionErr := command.newConsumeSession(nil)
    if nil != sessionErr || true != isSameTransport(failure, session.failureTransport) {
        t.Fatalf("expected the session to hold the named transport, got %v %v", session, sessionErr)
    }

    none, noneErr := newConsumeCommandOver(NewManager("default", nil, ManagerConfig{}), ConsumeCommandConfig{}).newConsumeSession(nil)
    if nil != noneErr || nil != none.failureTransport {
        t.Fatalf("expected no failure transport without a name, got %v %v", none, noneErr)
    }
}

func TestConsume_ARunReadingTheFailureTransportByNameDoesNotSendItBack(t *testing.T) {
    command, runtimeInstance := newAlwaysFailingConsumeCommand(t, RetryPolicy{
        MaxRetries:            bound.Of(0),
        FailureTransportName:  "failed",
        MaxDeadLetterAttempts: bound.UnlimitedCount(),
        Backoff:               bound.Backoff{Initial: bound.Of(time.Millisecond)},
    })

    session := mustConsumeSession(command, runtimeInstance)
    session.consumedTransportName = "failed"

    source := &recordingNackTransport{}
    session.consumeRecovered(runtimeInstance, source, NewEnvelope(consumeTestMessage{Value: 1}, nil))
    if 1 != source.nackCount || true == source.nackRequeue {
        t.Fatalf("expected the message nacked without requeue on the failure transport itself, got nackCount=%d requeue=%v", source.nackCount, source.nackRequeue)
    }
}

type valueTransport struct {
    inner *InMemoryTransport
    sent  *atomic.Int64
}

func (instance valueTransport) Send(runtimeInstance containercontract.Runtime, envelope messagebuscontract.Envelope) error {
    instance.sent.Add(1)

    return instance.inner.Send(runtimeInstance, envelope)
}

func (instance valueTransport) Receive(runtimeInstance containercontract.Runtime) (messagebuscontract.Subscription, error) {
    return instance.inner.Receive(runtimeInstance)
}

func (instance valueTransport) Ack(runtimeInstance containercontract.Runtime, envelope messagebuscontract.Envelope) error {
    return instance.inner.Ack(runtimeInstance, envelope)
}

func (instance valueTransport) Nack(runtimeInstance containercontract.Runtime, envelope messagebuscontract.Envelope, options messagebuscontract.NackOptions) error {
    return instance.inner.Nack(runtimeInstance, envelope, options)
}

func (instance valueTransport) CloseWithContext(closeContext context.Context) error {
    return instance.inner.CloseWithContext(closeContext)
}

func TestConsumeCommand_ARunOfTheFailureTransportOfValueKindDoesNotSendItBack(t *testing.T) {
    failure := valueTransport{inner: NewInMemoryTransport(InMemoryTransportConfig{BufferSize: bound.Of(8)}), sent: &atomic.Int64{}}

    locator := NewHandlerLocator()
    RegisterHandler(locator, func(runtimeInstance containercontract.Runtime, message consumeTestMessage, envelope messagebuscontract.Envelope) error {
        return exception.NewError("handler always fails", nil, nil)
    })

    serviceContainer := container.NewContainer(container.ContainerConfig{})
    serviceContainer.MustRegister(ServiceBus, func(resolver containercontract.Resolver) (messagebuscontract.Bus, error) {
        return NewManager("default", []messagebuscontract.Middleware{NewHandleMessageMiddleware(locator, HandleMiddlewareConfig{})}, ManagerConfig{}), nil
    }, container.RegisterOptions{})
    serviceContainer.MustRegister(ServiceTransports, func(resolver containercontract.Resolver) (map[string]messagebuscontract.Transport, error) {
        return map[string]messagebuscontract.Transport{"failed": failure}, nil
    }, container.RegisterOptions{})

    runtimeInstance := runtime.NewRun(context.Background(), serviceContainer.NewScope())
    if sendErr := failure.inner.Send(runtimeInstance, NewEnvelope(consumeTestMessage{Value: 7}, nil)); nil != sendErr {
        t.Fatalf("send: %v", sendErr)
    }

    command := NewConsumeCommand(ConsumeCommandConfig{Retry: RetryPolicy{MaxRetries: bound.Of(0), FailureTransportName: "failed"}})

    var runErr error
    engineCommand := &clicontract.CommandContext{
        Name:           command.Name(),
        Flags:          command.Flags(),
        Writer:         io.Discard,
        ErrWriter:      io.Discard,
        ExitErrHandler: func(context.Context, *clicontract.CommandContext, error) {},
        Action: func(_ context.Context, actionCommand *clicontract.CommandContext) error {
            runErr = command.Run(runtimeInstance, actionCommand)

            return runErr
        },
    }
    _ = engineCommand.Run(context.Background(), []string{command.Name(), "--transport=failed", "--limit=1"})

    if nil != runErr {
        t.Fatalf("unexpected run error: %v", runErr)
    }

    if 0 != failure.sent.Load() {
        t.Fatalf("expected nothing sent back to the failure transport, got %d sends", failure.sent.Load())
    }
}

func TestConsumeCommand_ASessionWithoutABusOrTransportsAnswersTheResolutionError(t *testing.T) {
    withTransports := container.NewContainer(container.ContainerConfig{})
    RegisterTransports(
        transportRegistrarAdapter{serviceContainer: withTransports},
        map[string]messagebuscontract.Transport{"async": NewInMemoryTransport(InMemoryTransportConfig{BufferSize: bound.Of(8)})},
    )

    withBus := container.NewContainer(container.ContainerConfig{})
    withBus.MustRegister(ServiceBus, func(containercontract.Resolver) (messagebuscontract.Bus, error) {
        return NewManager("dispatch", nil, ManagerConfig{}), nil
    }, container.RegisterOptions{})

    for name, serviceContainer := range map[string]containercontract.Container{"no bus": withTransports, "no transports": withBus} {
        session, sessionErr := NewConsumeCommand(ConsumeCommandConfig{}).newConsumeSession(runtime.NewRun(context.Background(), serviceContainer.NewScope()))
        if nil != session || false == errors.Is(sessionErr, container.ErrServiceNotRegistered) {
            t.Fatalf("%s: expected no session and the not-registered error, got %v %v", name, session, sessionErr)
        }
    }

    if bus, busErr := ConsumeBusFromResolver(context.Background(), nil); nil != bus || nil == busErr {
        t.Fatalf("expected a nil resolver refused, got %v %v", bus, busErr)
    }
}

func TestConsumeCommand_RefusesANegativeLimitOrConcurrencyNamingTheFlag(t *testing.T) {
    transport := NewInMemoryTransport(InMemoryTransportConfig{BufferSize: bound.Of(8)})

    serviceContainer := container.NewContainer(container.ContainerConfig{})
    serviceContainer.MustRegister(ServiceBus, func(resolver containercontract.Resolver) (messagebuscontract.Bus, error) {
        return NewManager("default", nil, ManagerConfig{}), nil
    }, container.RegisterOptions{})
    serviceContainer.MustRegister(ServiceTransports, func(resolver containercontract.Resolver) (map[string]messagebuscontract.Transport, error) {
        return map[string]messagebuscontract.Transport{"async": transport}, nil
    }, container.RegisterOptions{})

    runtimeInstance := runtime.NewRun(context.Background(), serviceContainer.NewScope())
    command := NewConsumeCommand(ConsumeCommandConfig{})

    for flag, argument := range map[string]string{ConsumeCommandLimitFlagName: "--limit=-1", ConsumeCommandConcurrencyFlagName: "--concurrency=-2"} {
        var runErr error
        engineCommand := &clicontract.CommandContext{
            Name:           command.Name(),
            Flags:          command.Flags(),
            Writer:         io.Discard,
            ErrWriter:      io.Discard,
            ExitErrHandler: func(context.Context, *clicontract.CommandContext, error) {},
            Action: func(_ context.Context, actionCommand *clicontract.CommandContext) error {
                runErr = command.Run(runtimeInstance, actionCommand)

                return runErr
            },
        }
        _ = engineCommand.Run(context.Background(), []string{command.Name(), "--transport=async", argument})

        if nil == runErr || flag != exception.LogContext(runErr, exception.LogContextOptions{})["flag"] {
            t.Fatalf("%s: expected the negative value refused naming the flag, got %v", flag, runErr)
        }
    }
}

func TestConsumeCommand_ANilOrTypedNilTransportUnderTheConsumedNameIsRefusedAsUnknown(t *testing.T) {
    var typedNil *InMemoryTransport

    for name, transport := range map[string]messagebuscontract.Transport{"nil": nil, "typed nil": typedNil} {
        serviceContainer := container.NewContainer(container.ContainerConfig{})
        serviceContainer.MustRegister(ServiceBus, func(resolver containercontract.Resolver) (messagebuscontract.Bus, error) {
            return NewManager("default", nil, ManagerConfig{}), nil
        }, container.RegisterOptions{})
        serviceContainer.MustRegister(ServiceTransports, func(resolver containercontract.Resolver) (map[string]messagebuscontract.Transport, error) {
            return map[string]messagebuscontract.Transport{"async": transport}, nil
        }, container.RegisterOptions{})

        runtimeInstance := runtime.NewRun(context.Background(), serviceContainer.NewScope())
        command := NewConsumeCommand(ConsumeCommandConfig{})

        var runErr error
        engineCommand := &clicontract.CommandContext{
            Name:           command.Name(),
            Flags:          command.Flags(),
            Writer:         io.Discard,
            ErrWriter:      io.Discard,
            ExitErrHandler: func(context.Context, *clicontract.CommandContext, error) {},
            Action: func(_ context.Context, actionCommand *clicontract.CommandContext) error {
                runErr = command.Run(runtimeInstance, actionCommand)

                return runErr
            },
        }
        _ = engineCommand.Run(context.Background(), []string{command.Name(), "--transport=async", "--limit=1"})

        if nil == runErr || false == strings.Contains(runErr.Error(), "unknown transport") {
            t.Fatalf("%s: expected the transport refused as unknown, got %v", name, runErr)
        }
    }
}

type closeWritingUnit struct {
    pending  int
    written  *int
    failures *int
}

func (instance *closeWritingUnit) CloseWithContext(context.Context) error {
    if 0 < *instance.failures {
        *instance.failures--

        return errors.New("the database went away")
    }

    *instance.written += instance.pending

    return nil
}

type ackObservingTransport struct {
    *InMemoryTransport
    written      *int
    writtenAtAck []int
}

func (instance *ackObservingTransport) Ack(runtimeInstance containercontract.Runtime, envelopeInstance messagebuscontract.Envelope) error {
    instance.writtenAtAck = append(instance.writtenAtAck, *instance.written)

    return instance.InMemoryTransport.Ack(runtimeInstance, envelopeInstance)
}

func TestConsume_TheMessageIsAcknowledgedOnlyOnceItsScopeClosed(t *testing.T) {
    written, failures := 0, 1

    serviceContainer := container.NewContainer(container.ContainerConfig{})
    serviceContainer.MustRegisterScoped(
        "unit",
        func(resolver containercontract.Resolver) (*closeWritingUnit, error) {
            return &closeWritingUnit{written: &written, failures: &failures}, nil
        },
        container.RegisterOptions{},
    )
    ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
    defer cancel()
    runtimeInstance := runtime.NewRun(ctx, serviceContainer.NewScope())

    locator := NewHandlerLocator()
    RegisterHandler(locator, func(handlerRuntime containercontract.Runtime, message consumeTestMessage, envelopeInstance messagebuscontract.Envelope) error {
        runtime.MustFromRuntime[*closeWritingUnit](handlerRuntime, "unit").pending = message.Value

        return nil
    })

    transport := &ackObservingTransport{InMemoryTransport: NewInMemoryTransport(InMemoryTransportConfig{BufferSize: bound.Of(4)}), written: &written}
    if sendErr := transport.Send(runtimeInstance, NewEnvelope(consumeTestMessage{Value: 7}, nil)); nil != sendErr {
        t.Fatalf("send: %v", sendErr)
    }

    command := newConsumeCommandOver(NewManager("default", []messagebuscontract.Middleware{NewHandleMessageMiddleware(locator, HandleMiddlewareConfig{})}, ManagerConfig{}), ConsumeCommandConfig{Retry: RetryPolicy{Backoff: bound.Backoff{Initial: bound.Of(time.Millisecond)}}})
    if consumeErr := mustConsumeSession(command, runtimeInstance).consumeFrom(runtimeInstance, transport, 2, 1); nil != consumeErr {
        t.Fatalf("consume: %v", consumeErr)
    }

    if 7 != written || 1 != len(transport.writtenAtAck) || 7 != transport.writtenAtAck[0] {
        t.Fatalf("expected the failed close retried and one ack after the write, got written=%d at the acks %v", written, transport.writtenAtAck)
    }
}

type ackLoggingTransport struct {
    *InMemoryTransport
}

func (instance *ackLoggingTransport) Ack(runtimeInstance containercontract.Runtime, envelopeInstance messagebuscontract.Envelope) error {
    logging.LoggerFromRuntime(runtimeInstance).Info("acknowledged", nil)

    return instance.InMemoryTransport.Ack(runtimeInstance, envelopeInstance)
}

func TestConsume_TheAckLogsTheMessageIdAfterTheMessageScopeClosed(t *testing.T) {
    capturing := &contextCapturingLogger{}

    baseScope := container.NewContainer(container.ContainerConfig{}).NewScope()
    baseScope.MustOverrideProtectedInstance(logging.ServiceLogger, capturing, container.OverrideOptions{})
    runtimeInstance := runtime.NewRun(context.Background(), baseScope)

    transport := &ackLoggingTransport{InMemoryTransport: NewInMemoryTransport(InMemoryTransportConfig{BufferSize: bound.Of(8)})}
    if sendErr := transport.Send(runtimeInstance, NewEnvelope(consumeTestMessage{Value: 9}, []messagebuscontract.Stamp{MessageIdStamp{MessageId: "msg-ack-1"}})); nil != sendErr {
        t.Fatalf("send: %v", sendErr)
    }

    locator := NewHandlerLocator()
    RegisterHandler(locator, func(containercontract.Runtime, consumeTestMessage, messagebuscontract.Envelope) error {
        return nil
    })

    command := newConsumeCommandOver(NewManager("default", []messagebuscontract.Middleware{NewHandleMessageMiddleware(locator, HandleMiddlewareConfig{})}, ManagerConfig{}), ConsumeCommandConfig{})
    if consumeErr := mustConsumeSession(command, runtimeInstance).consumeFrom(runtimeInstance, transport, 1, 1); nil != consumeErr {
        t.Fatalf("consume: %v", consumeErr)
    }

    capturing.mutex.Lock()
    defer capturing.mutex.Unlock()

    if 1 != len(capturing.contexts) || "msg-ack-1" != capturing.contexts[0]["messageId"] {
        t.Fatalf("expected the ack's one log line to carry the message id, got %v", capturing.contexts)
    }
}

type typedNilHandlerError struct{}

func (instance *typedNilHandlerError) Error() string { return "typed nil" }

func TestConsume_ATypedNilHandlerErrorIsAMessageHandled(t *testing.T) {
    runtimeInstance, _ := newTestRuntimeWithRecordingLogger()
    transport := NewInMemoryTransport(InMemoryTransportConfig{BufferSize: bound.Of(8)})
    if sendErr := transport.Send(runtimeInstance, NewEnvelope(consumeTestMessage{Value: 7}, nil)); nil != sendErr {
        t.Fatalf("send: %v", sendErr)
    }

    runs := 0
    locator := NewHandlerLocator()
    RegisterHandler(locator, func(containercontract.Runtime, consumeTestMessage, messagebuscontract.Envelope) error {
        runs++
        var failure *typedNilHandlerError

        return failure
    })

    command := newConsumeCommandOver(NewManager("default", []messagebuscontract.Middleware{NewHandleMessageMiddleware(locator, HandleMiddlewareConfig{})}, ManagerConfig{}), ConsumeCommandConfig{})
    if consumeErr := mustConsumeSession(command, runtimeInstance).consumeFrom(runtimeInstance, transport, 1, 1); nil != consumeErr {
        t.Fatalf("consume: %v", consumeErr)
    }

    if 1 != runs || 0 != len(transport.queue) || 0 != transport.pendingRequeues.Load() {
        t.Fatalf("expected one run and no retry, got %d runs, %d queued", runs, len(transport.queue))
    }
}

type brokenErrorLogger struct{ loggingcontract.Logger }

func (instance brokenErrorLogger) Error(string, loggingcontract.Context) { panic("logger broke") }

func TestConsume_ALoggerThatPanicsDoesNotEndTheConsumer(t *testing.T) {
    serviceContainer := container.NewContainer(container.ContainerConfig{})
    serviceContainer.MustRegister(
        logging.ServiceLogger,
        func(containercontract.Resolver) (loggingcontract.Logger, error) {
            return brokenErrorLogger{logging.NewNopLogger()}, nil
        },
        container.RegisterOptions{},
    )
    ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
    defer cancel()
    runtimeInstance := runtime.NewRun(ctx, serviceContainer.NewScope())

    transport := NewInMemoryTransport(InMemoryTransportConfig{BufferSize: bound.Of(8)})
    if sendErr := transport.Send(runtimeInstance, NewEnvelope(consumeTestMessage{Value: 7}, nil)); nil != sendErr {
        t.Fatalf("send: %v", sendErr)
    }

    runs := 0
    locator := NewHandlerLocator()
    RegisterHandler(locator, func(containercontract.Runtime, consumeTestMessage, messagebuscontract.Envelope) error {
        runs++
        if 1 == runs {
            return errors.New("the first attempt fails")
        }

        return nil
    })

    command := newConsumeCommandOver(NewManager("default", []messagebuscontract.Middleware{NewHandleMessageMiddleware(locator, HandleMiddlewareConfig{})}, ManagerConfig{}), ConsumeCommandConfig{Retry: RetryPolicy{Backoff: bound.Backoff{Initial: bound.Of(time.Millisecond)}}})
    if consumeErr := mustConsumeSession(command, runtimeInstance).consumeFrom(runtimeInstance, transport, 2, 1); nil != consumeErr {
        t.Fatalf("consume: %v", consumeErr)
    }

    if 2 != runs {
        t.Fatalf("expected the failed message retried, got %d runs", runs)
    }
}

type channellessSubscription struct{}

func (instance channellessSubscription) Envelopes() <-chan messagebuscontract.Envelope { return nil }

func (instance channellessSubscription) Err() error { return nil }

type channellessTransport struct{ *InMemoryTransport }

func (instance channellessTransport) Receive(containercontract.Runtime) (messagebuscontract.Subscription, error) {
    return channellessSubscription{}, nil
}

func TestConsume_ASubscriptionWithNoChannelIsRefused(t *testing.T) {
    runtimeInstance, _ := newTestRuntimeWithRecordingLogger()
    ctx, cancel := context.WithTimeout(runtimeInstance.Context(), time.Second)
    defer cancel()

    command := newConsumeCommandOver(NewManager("default", nil, ManagerConfig{}), ConsumeCommandConfig{})
    consumeErr := mustConsumeSession(command, runtimeInstance).consumeFrom(runtime.WithContext(runtimeInstance, ctx), channellessTransport{NewInMemoryTransport(InMemoryTransportConfig{})}, 0, 1)
    if nil == consumeErr || false == strings.Contains(consumeErr.Error(), "no envelopes channel") {
        t.Fatalf("expected the refusal, got %v", consumeErr)
    }
}

type settlementCountingTransport struct {
    *InMemoryTransport
    acks       int
    nacks      int
    sends      int
    sendAnswer error
}

func (instance *settlementCountingTransport) Send(runtimeInstance containercontract.Runtime, envelopeInstance messagebuscontract.Envelope) error {
    instance.sends++
    _ = instance.InMemoryTransport.Send(runtimeInstance, envelopeInstance)

    return instance.sendAnswer
}

func (instance *settlementCountingTransport) Ack(runtimeInstance containercontract.Runtime, envelopeInstance messagebuscontract.Envelope) error {
    instance.acks++

    return instance.InMemoryTransport.Ack(runtimeInstance, envelopeInstance)
}

func (instance *settlementCountingTransport) Nack(runtimeInstance containercontract.Runtime, envelopeInstance messagebuscontract.Envelope, options messagebuscontract.NackOptions) error {
    instance.nacks++

    return instance.InMemoryTransport.Nack(runtimeInstance, envelopeInstance, options)
}

type brokenWarningLogger struct{ brokenErrorLogger }

func (instance brokenWarningLogger) Warning(string, loggingcontract.Context) { panic("logger broke") }

func TestConsume_AnExhaustedMessageIsSettledOnceUnderABrokenLoggerOrATypedNilFailureTransport(t *testing.T) {
    var typedNil *typedNilHandlerError
    failure := &settlementCountingTransport{InMemoryTransport: NewInMemoryTransport(InMemoryTransportConfig{BufferSize: bound.Of(8)}), sendAnswer: typedNil}

    for name, testCase := range map[string]struct {
        logger  loggingcontract.Logger
        failure messagebuscontract.Transport
        acks    int
        nacks   int
    }{
        "broken logger":               {logger: brokenWarningLogger{brokenErrorLogger{logging.NewNopLogger()}}, nacks: 1},
        "typed nil failure transport": {logger: logging.NewNopLogger(), failure: failure, acks: 1},
    } {
        serviceContainer := container.NewContainer(container.ContainerConfig{})
        serviceContainer.MustRegister(
            logging.ServiceLogger,
            func(containercontract.Resolver) (loggingcontract.Logger, error) {
                return testCase.logger, nil
            },
            container.RegisterOptions{},
        )
        runtimeInstance := runtime.NewRun(context.Background(), serviceContainer.NewScope())

        transport := &settlementCountingTransport{InMemoryTransport: NewInMemoryTransport(InMemoryTransportConfig{BufferSize: bound.Of(8)})}
        if sendErr := transport.Send(runtimeInstance, NewEnvelope(consumeTestMessage{Value: 7}, nil)); nil != sendErr {
            t.Fatalf("send: %v", sendErr)
        }

        locator := NewHandlerLocator()
        RegisterHandler(locator, func(containercontract.Runtime, consumeTestMessage, messagebuscontract.Envelope) error {
            return errors.New("always")
        })

        session := mustConsumeSession(newConsumeCommandOver(NewManager("default", []messagebuscontract.Middleware{NewHandleMessageMiddleware(locator, HandleMiddlewareConfig{})}, ManagerConfig{}), ConsumeCommandConfig{}), runtimeInstance)
        session.retryPolicy.MaxRetries = 0
        session.failureTransport = testCase.failure
        if consumeErr := session.consumeFrom(runtimeInstance, transport, 1, 1); nil != consumeErr {
            t.Fatalf("%s: consume: %v", name, consumeErr)
        }

        if testCase.acks != transport.acks || testCase.nacks != transport.nacks {
            t.Fatalf("%s: expected %d acks and %d nacks, got %d and %d", name, testCase.acks, testCase.nacks, transport.acks, transport.nacks)
        }
    }

    if 1 != failure.sends {
        t.Fatalf("expected the message routed once, got %d", failure.sends)
    }
}

/* outageCarryingTransport records its nacks and carries the outage retry state. */
type outageCarryingTransport struct {
    recordingNackTransport
}

func (instance *outageCarryingTransport) CarriesOutageRetry() bool {
    return true
}

/* decliningOutageTransport declares the door and answers that it carries nothing. */
type decliningOutageTransport struct {
    recordingNackTransport
}

func (instance *decliningOutageTransport) CarriesOutageRetry() bool {
    return false
}

type panickingNackTransport struct {
    outageCarryingTransport
    nackCalls int
}

func (instance *panickingNackTransport) Nack(containercontract.Runtime, messagebuscontract.Envelope, messagebuscontract.NackOptions) error {
    instance.nackCalls++
    panic("the channel is gone")
}

type levelledRecord struct {
    level   loggingcontract.Level
    message string
    context loggingcontract.Context
}

type levelRecordingLogger struct {
    messageRecordingLogger
    records []levelledRecord
}

func (instance *levelRecordingLogger) Log(level loggingcontract.Level, message string, context loggingcontract.Context) {
    instance.records = append(instance.records, levelledRecord{level: level, message: message, context: context})
}

func (instance *levelRecordingLogger) Warning(message string, context loggingcontract.Context) {
    instance.Log(loggingcontract.LevelWarning, message, context)
}

func (instance *levelRecordingLogger) Error(message string, context loggingcontract.Context) {
    instance.Log(loggingcontract.LevelError, message, context)
}

func (instance *levelRecordingLogger) count(level loggingcontract.Level, fragment string) int {
    found := 0
    for _, record := range instance.records {
        if level == record.level && true == strings.Contains(record.message, fragment) {
            found++
        }
    }

    return found
}

const outageRequeueMessage = "message handling failed on an infrastructure outage, requeueing outside the retry count"

var outageFixtureStart = time.Date(2027, time.January, 5, 10, 0, 0, 123_000_000, time.UTC)

/* outageFixture is a session whose handler answers handle, over a frozen clock. */
type outageFixture struct {
    runtimeInstance containercontract.Runtime
    session         *consumeSession
    clock           *clock.FrozenClock
    logger          *levelRecordingLogger
    failed          *InMemoryTransport
    handle          func() error
}

func newOutageFixture(t *testing.T, policy RetryPolicy) *outageFixture {
    t.Helper()

    serviceContainer := container.NewContainer(container.ContainerConfig{})
    fixture := &outageFixture{
        clock:  clock.NewFrozenClock(outageFixtureStart),
        logger: &levelRecordingLogger{},
        failed: NewInMemoryTransport(InMemoryTransportConfig{}),
    }
    serviceContainer.MustRegister(clock.ServiceClock, func(resolver containercontract.Resolver) (clockcontract.Clock, error) {
        return fixture.clock, nil
    }, containercontract.RegisterOptions{})

    scope := serviceContainer.NewScope()
    scope.MustOverrideProtectedInstance(logging.ServiceLogger, fixture.logger, container.OverrideOptions{})
    fixture.runtimeInstance = runtime.NewRun(context.Background(), scope)

    locator := NewHandlerLocator()
    RegisterHandler(locator, func(runtimeInstance containercontract.Runtime, message consumeTestMessage, envelope messagebuscontract.Envelope) error {
        return fixture.handle()
    })

    bus := NewManager("default", []messagebuscontract.Middleware{NewHandleMessageMiddleware(locator, HandleMiddlewareConfig{})}, ManagerConfig{})
    command := newConsumeCommandOverTransports(bus, ConsumeCommandConfig{Retry: policy}, map[string]messagebuscontract.Transport{"failed": fixture.failed})
    fixture.session = mustConsumeSession(command, fixture.runtimeInstance)

    return fixture
}

func (instance *outageFixture) fail(transport messagebuscontract.Transport, envelopeInstance messagebuscontract.Envelope, handleErr error) {
    instance.handle = func() error { return handleErr }
    instance.session.consumeRecovered(instance.runtimeInstance, transport, envelopeInstance)
}

func outageError() error {
    return exception.MarkInfrastructureFailure(errors.New("the database does not answer"))
}

func expectOutageState(t *testing.T, transport *recordingNackTransport, nackCount int, expected OutageRetryStamp, delay time.Duration, redeliveries int) {
    t.Helper()

    if nackCount != transport.nackCount || false == transport.nackRequeue {
        t.Fatalf("expected nack %d with a requeue, got nack %d requeue %v", nackCount, transport.nackCount, transport.nackRequeue)
    }

    stamp, _ := LastStampOfType[OutageRetryStamp](transport.nackEnvelope)
    if expected.Count != stamp.Count || false == expected.Since.Equal(stamp.Since) {
        t.Fatalf("expected the outage state %+v, got %+v", expected, stamp)
    }

    if delayStamp, _ := LastStampOfType[DelayStamp](transport.nackEnvelope); delay != delayStamp.Delay {
        t.Fatalf("expected the delay %s, got %s", delay, delayStamp.Delay)
    }

    if redeliveries != RedeliveryCount(transport.nackEnvelope) {
        t.Fatalf("expected %d redeliveries counted, got %d", redeliveries, RedeliveryCount(transport.nackEnvelope))
    }
}

func TestConsume_AnOutageFailureIsRequeuedOutsideMaxRetriesOnItsOwnBackoff(t *testing.T) {
    fixture := newOutageFixture(t, RetryPolicy{Backoff: bound.Backoff{Initial: bound.Of(7 * time.Second)}})
    transport := &outageCarryingTransport{}

    envelopeInstance := NewEnvelope(consumeTestMessage{Value: 1}, nil)
    for index, delay := range []time.Duration{5 * time.Second, 10 * time.Second, 20 * time.Second, 40 * time.Second, time.Minute, time.Minute} {
        fixture.fail(transport, envelopeInstance, outageError())
        expectOutageState(t, &transport.recordingNackTransport, index+1, OutageRetryStamp{Count: index + 1, Since: outageFixtureStart}, delay, 0)

        envelopeInstance = transport.nackEnvelope
        fixture.clock.Advance(delay)
    }

    if 1 != countStampsNamed(envelopeInstance, StampNameOutageRetry) || 0 != countStampsNamed(envelopeInstance, StampNameRedelivery) {
        t.Fatalf("expected one outage stamp and no redelivery stamp, got %v", envelopeInstance.Stamps())
    }

    if errorCount, warningCount := fixture.logger.count(loggingcontract.LevelError, outageRequeueMessage), fixture.logger.count(loggingcontract.LevelWarning, outageRequeueMessage); 1 != errorCount || 5 != warningCount {
        t.Fatalf("expected the first retry at error and five at warning, got %d and %d", errorCount, warningCount)
    }
}

func TestConsume_AnOutageRetryIsExhaustedAtTheEndOfItsWindow(t *testing.T) {
    stamped := NewEnvelope(consumeTestMessage{Value: 1}, []messagebuscontract.Stamp{
        OutageRetryStamp{Count: 9, Since: outageFixtureStart},
        RedeliveryStamp{Count: 2},
        DelayStamp{Delay: time.Minute},
    })

    fixture := newOutageFixture(t, RetryPolicy{FailureTransportName: "failed"})
    transport := &outageCarryingTransport{}

    fixture.clock.Advance(59*time.Minute + 59*time.Second)
    fixture.fail(transport, stamped, outageError())
    expectOutageState(t, &transport.recordingNackTransport, 1, OutageRetryStamp{Count: 10, Since: outageFixtureStart}, time.Minute, 2)

    fixture.clock.Advance(time.Second)
    fixture.fail(transport, stamped, outageError())
    if 1 != transport.nackCount || 1 != fixture.logger.count(loggingcontract.LevelError, "message handling exhausted the outage retry window") {
        t.Fatalf("expected the message exhausted at the window's end, got %d nacks and %v", transport.nackCount, fixture.logger.records)
    }

    subscription, receiveErr := fixture.failed.Receive(fixture.runtimeInstance)
    if nil != receiveErr {
        t.Fatalf("receive: %v", receiveErr)
    }

    select {
    case deadLettered := <-subscription.Envelopes():
        for _, stampName := range []string{StampNameOutageRetry, StampNameRedelivery, StampNameDelay, StampNameDeadLetterAttempt} {
            if 0 != countStampsNamed(deadLettered, stampName) {
                t.Fatalf("expected no %s stamp on the dead-lettered message, got %v", stampName, deadLettered.Stamps())
            }
        }
    case <-time.After(2 * time.Second):
        t.Fatalf("expected the exhausted message on the failure transport")
    }

    withoutFailureTransport := newOutageFixture(t, RetryPolicy{})
    withoutFailureTransport.clock.Advance(time.Hour)
    refused := &outageCarryingTransport{}
    withoutFailureTransport.fail(refused, stamped, outageError())
    if 1 != refused.nackCount || true == refused.nackRequeue {
        t.Fatalf("expected a nack without requeue, got %d requeue %v", refused.nackCount, refused.nackRequeue)
    }
}

func TestConsume_ADisabledOutageRetryCountsAgainstMaxRetriesAndMaxRetriesZeroDoesNotDisableIt(t *testing.T) {
    envelopeInstance := NewEnvelope(consumeTestMessage{Value: 1}, nil)

    enabled := newOutageFixture(t, RetryPolicy{MaxRetries: bound.Of(0)})
    requeued := &outageCarryingTransport{}
    enabled.fail(requeued, envelopeInstance, outageError())
    expectOutageState(t, &requeued.recordingNackTransport, 1, OutageRetryStamp{Count: 1, Since: outageFixtureStart}, 5*time.Second, 0)

    disabled := newOutageFixture(t, RetryPolicy{MaxRetries: bound.Of(0), Outage: OutageRetryPolicy{Disabled: true}})
    refused := &outageCarryingTransport{}
    disabled.fail(refused, envelopeInstance, outageError())
    if 1 != refused.nackCount || true == refused.nackRequeue {
        t.Fatalf("expected the disabled outage retry dead-lettered at once, got %d requeue %v", refused.nackCount, refused.nackRequeue)
    }

    if 0 != disabled.logger.count(loggingcontract.LevelWarning, "does not carry the outage retry state") {
        t.Fatalf("expected no carrier warning with the outage retry disabled, got %v", disabled.logger.records)
    }
}

func TestConsume_TheOutageAndTheApplicationCountsLiveSideBySide(t *testing.T) {
    fixture := newOutageFixture(t, RetryPolicy{})
    transport := &outageCarryingTransport{}
    applicationErr := errors.New("the order is invalid")

    fixture.fail(transport, NewEnvelope(consumeTestMessage{Value: 1}, nil), outageError())
    fixture.clock.Advance(time.Minute)
    fixture.fail(transport, transport.nackEnvelope, outageError())
    fixture.fail(transport, transport.nackEnvelope, applicationErr)
    expectOutageState(t, &transport.recordingNackTransport, 3, OutageRetryStamp{Count: 2, Since: outageFixtureStart}, time.Second, 1)

    fixture.fail(transport, transport.nackEnvelope, outageError())
    expectOutageState(t, &transport.recordingNackTransport, 4, OutageRetryStamp{Count: 3, Since: outageFixtureStart}, 20*time.Second, 1)

    fixture.fail(transport, transport.nackEnvelope, applicationErr)
    fixture.fail(transport, transport.nackEnvelope, applicationErr)
    expectOutageState(t, &transport.recordingNackTransport, 6, OutageRetryStamp{Count: 3, Since: outageFixtureStart}, 4*time.Second, 3)

    fixture.fail(transport, transport.nackEnvelope, outageError())
    expectOutageState(t, &transport.recordingNackTransport, 7, OutageRetryStamp{Count: 4, Since: outageFixtureStart}, 40*time.Second, 3)

    fixture.fail(transport, transport.nackEnvelope, applicationErr)
    if 8 != transport.nackCount || true == transport.nackRequeue {
        t.Fatalf("expected the fourth application failure dead-lettered, got %d requeue %v", transport.nackCount, transport.nackRequeue)
    }
}

func TestConsume_OnlyAFailureAnsweredAsUnavailableIsAnOutage(t *testing.T) {
    for name, testCase := range map[string]struct {
        err    error
        outage bool
    }{
        "an unmarked driver error":              {driver.ErrBadConn, false},
        "a mark under the application's answer": {exception.NewHttpError(409, exception.HttpErrorConfig{Message: "conflict", Cause: outageError()}), false},
        "an unmarked 503":                       {exception.ServiceUnavailable("closed for maintenance"), false},
        "a mark wrapped by a framework error":   {exception.NewError("could not save the order", nil, outageError()), true},
    } {
        t.Run(name, func(t *testing.T) {
            fixture := newOutageFixture(t, RetryPolicy{})
            transport := &outageCarryingTransport{}
            fixture.fail(transport, NewEnvelope(consumeTestMessage{Value: 1}, nil), testCase.err)

            if isOutage := 1 == OutageRetryCount(transport.nackEnvelope); testCase.outage != isOutage || testCase.outage == (1 == RedeliveryCount(transport.nackEnvelope)) {
                t.Fatalf("expected outage %v, got outage retries %d and redeliveries %d", testCase.outage, OutageRetryCount(transport.nackEnvelope), RedeliveryCount(transport.nackEnvelope))
            }
        })
    }
}

func TestConsume_AHandlerPanicIsClassifiedByItsCause(t *testing.T) {
    fixture := newOutageFixture(t, RetryPolicy{})
    transport := &outageCarryingTransport{}

    fixture.handle = func() error { panic(outageError()) }
    fixture.session.consumeRecovered(fixture.runtimeInstance, transport, NewEnvelope(consumeTestMessage{Value: 1}, nil))
    expectOutageState(t, &transport.recordingNackTransport, 1, OutageRetryStamp{Count: 1, Since: outageFixtureStart}, 5*time.Second, 0)

    fixture.handle = func() error { panic("a poison message") }
    fixture.session.consumeRecovered(fixture.runtimeInstance, transport, NewEnvelope(consumeTestMessage{Value: 1}, nil))
    expectOutageState(t, &transport.recordingNackTransport, 2, OutageRetryStamp{}, time.Second, 1)
}

func TestConsume_ATransportThatDoesNotCarryTheOutageStateCountsAgainstMaxRetriesAndWarnsOnce(t *testing.T) {
    fixture := newOutageFixture(t, RetryPolicy{})
    transport := &recordingNackTransport{}

    envelopeInstance := NewEnvelope(consumeTestMessage{Value: 1}, nil)
    for attempt := 1; attempt <= 3; attempt++ {
        fixture.fail(transport, envelopeInstance, outageError())
        if attempt != RedeliveryCount(transport.nackEnvelope) || 0 != OutageRetryCount(transport.nackEnvelope) {
            t.Fatalf("expected redelivery %d and no outage retry, got %d and %d", attempt, RedeliveryCount(transport.nackEnvelope), OutageRetryCount(transport.nackEnvelope))
        }
        envelopeInstance = transport.nackEnvelope
    }

    if warnings := fixture.logger.count(loggingcontract.LevelWarning, "does not carry the outage retry state"); 1 != warnings {
        t.Fatalf("expected one warning over the run, got %d", warnings)
    }
}

func TestConsume_ATransportThatDeclinesTheOutageStateCountsAgainstMaxRetries(t *testing.T) {
    fixture := newOutageFixture(t, RetryPolicy{})
    transport := &decliningOutageTransport{}

    fixture.fail(transport, NewEnvelope(consumeTestMessage{Value: 1}, nil), outageError())
    if 1 != RedeliveryCount(transport.nackEnvelope) || 0 != OutageRetryCount(transport.nackEnvelope) {
        t.Fatalf("expected one redelivery and no outage retry, got %d and %d", RedeliveryCount(transport.nackEnvelope), OutageRetryCount(transport.nackEnvelope))
    }
}

func TestConsume_AnOutageSettlementThatPanicsIsNotSettledAgain(t *testing.T) {
    for name, stamps := range map[string][]messagebuscontract.Stamp{
        "the requeue":    nil,
        "the exhaustion": {OutageRetryStamp{Count: 1, Since: outageFixtureStart.Add(-2 * time.Hour)}},
    } {
        t.Run(name, func(t *testing.T) {
            fixture := newOutageFixture(t, RetryPolicy{})
            transport := &panickingNackTransport{}

            fixture.fail(transport, NewEnvelope(consumeTestMessage{Value: 1}, stamps), outageError())
            if 1 != transport.nackCalls {
                t.Fatalf("expected the delivery settled once, got %d", transport.nackCalls)
            }
        })
    }
}

func TestConsume_AnOutageWithoutAClockServiceIsTimedByTheSystem(t *testing.T) {
    fixture := newOutageFixture(t, RetryPolicy{})
    fixture.handle = outageError

    runtimeInstance := runtime.NewRun(context.Background(), container.NewContainer(container.ContainerConfig{}).NewScope())
    command := newConsumeCommandOverTransports(fixture.session.bus, ConsumeCommandConfig{}, nil)
    transport := &outageCarryingTransport{}

    before := time.Now()
    mustConsumeSession(command, runtimeInstance).consumeRecovered(runtimeInstance, transport, NewEnvelope(consumeTestMessage{Value: 1}, nil))

    since, _ := OutageRetrySince(transport.nackEnvelope)
    if 1 != OutageRetryCount(transport.nackEnvelope) || time.Minute < since.Sub(before).Abs() {
        t.Fatalf("expected one outage retry started now, got %d since %s", OutageRetryCount(transport.nackEnvelope), since)
    }
}

func TestConsume_TheOutageWindowIsAnchoredAtTheConsumersClockWhenItsStartCannotBeRead(t *testing.T) {
    fixture := newOutageFixture(t, RetryPolicy{})
    transport := &outageCarryingTransport{}

    ahead := NewEnvelope(consumeTestMessage{Value: 1}, []messagebuscontract.Stamp{OutageRetryStamp{Count: 1, Since: outageFixtureStart.Add(time.Minute)}})
    fixture.fail(transport, ahead, outageError())
    expectOutageState(t, &transport.recordingNackTransport, 1, OutageRetryStamp{Count: 2, Since: outageFixtureStart}, 10*time.Second, 0)

    missing := NewEnvelope(consumeTestMessage{Value: 1}, []messagebuscontract.Stamp{&OutageRetryStamp{Count: 3}})
    fixture.fail(transport, missing, outageError())
    expectOutageState(t, &transport.recordingNackTransport, 2, OutageRetryStamp{Count: 4, Since: outageFixtureStart}, 40*time.Second, 0)

    foreign := NewEnvelope(consumeTestMessage{Value: 1}, []messagebuscontract.Stamp{OutageRetryStamp{Count: math.MaxInt, Since: outageFixtureStart}})
    fixture.fail(transport, foreign, outageError())
    expectOutageState(t, &transport.recordingNackTransport, 3, OutageRetryStamp{Count: math.MaxInt, Since: outageFixtureStart}, time.Minute, 0)

    short := newOutageFixture(t, RetryPolicy{Outage: OutageRetryPolicy{Window: bound.Of(time.Second)}})
    retried := &outageCarryingTransport{}
    short.fail(retried, NewEnvelope(consumeTestMessage{Value: 1}, nil), outageError())
    expectOutageState(t, &retried.recordingNackTransport, 1, OutageRetryStamp{Count: 1, Since: outageFixtureStart}, 5*time.Second, 0)

    short.clock.Advance(5 * time.Second)
    short.fail(retried, retried.nackEnvelope, outageError())
    if 2 != retried.nackCount || true == retried.nackRequeue {
        t.Fatalf("expected one retry, then the message exhausted, got %d requeue %v", retried.nackCount, retried.nackRequeue)
    }
}

func TestConsume_AFirstOutageFailureIsRetriedWhateverTheStaleStart(t *testing.T) {
    fixture := newOutageFixture(t, RetryPolicy{})
    transport := &outageCarryingTransport{}

    uncounted := NewEnvelope(consumeTestMessage{Value: 1}, []messagebuscontract.Stamp{OutageRetryStamp{Count: 0, Since: outageFixtureStart.Add(-2 * time.Hour)}})
    fixture.fail(transport, uncounted, outageError())
    if 1 != transport.nackCount || false == transport.nackRequeue || 1 != OutageRetryCount(transport.nackEnvelope) {
        t.Fatalf("expected a first outage retry, got %d requeue %v", transport.nackCount, transport.nackRequeue)
    }
}

func TestConsume_AnOutageExhaustedOnTheFailureTransportItselfIsNackedWithoutRequeue(t *testing.T) {
    fixture := newOutageFixture(t, RetryPolicy{FailureTransportName: "failed"})
    fixture.session.consumedTransportName = "failed"
    fixture.clock.Advance(time.Hour)
    transport := &outageCarryingTransport{}

    fixture.fail(transport, NewEnvelope(consumeTestMessage{Value: 1}, []messagebuscontract.Stamp{OutageRetryStamp{Count: 1, Since: outageFixtureStart}}), outageError())
    if 1 != transport.nackCount || true == transport.nackRequeue || 1 != fixture.logger.count(loggingcontract.LevelWarning, "dead-lettered on the failure transport it was consumed from") {
        t.Fatalf("expected a warning and a nack without requeue, got %d requeue %v", transport.nackCount, transport.nackRequeue)
    }
}

func TestConsume_AnOutageRequeueComesBackOverTheInMemoryTransport(t *testing.T) {
    fixture := newOutageFixture(t, RetryPolicy{Outage: OutageRetryPolicy{Backoff: bound.Backoff{Initial: bound.Of(time.Millisecond)}}})
    source := NewInMemoryTransport(InMemoryTransportConfig{})
    if sendErr := source.Send(fixture.runtimeInstance, NewEnvelope(consumeTestMessage{Value: 1}, nil)); nil != sendErr {
        t.Fatalf("send: %v", sendErr)
    }

    fixture.handle = outageError
    if consumeErr := fixture.session.consumeFrom(fixture.runtimeInstance, source, 5, 1); nil != consumeErr {
        t.Fatalf("consume: %v", consumeErr)
    }

    if warnings := fixture.logger.count(loggingcontract.LevelWarning, outageRequeueMessage); 4 != warnings {
        t.Fatalf("expected five outage retries of the one message, past MaxRetries, got %d warnings", warnings)
    }
}

func TestResolveRetryPolicy_ResolvesTheOutageRetryInEitherState(t *testing.T) {
    resolved, resolveErr := resolveRetryPolicy(RetryPolicy{})
    if nil != resolveErr {
        t.Fatalf("unexpected error: %v", resolveErr)
    }

    if true == resolved.OutageDisabled || time.Hour != resolved.OutageWindow || (bound.ResolvedBackoff{Initial: 5 * time.Second, Max: time.Minute, Factor: 2}) != resolved.OutageBackoff {
        t.Fatalf("expected the outage retry on, 1h, 5s doubling to 1m, got %+v", resolved)
    }

    for _, disabled := range []bool{false, true} {
        for field, outage := range map[string]OutageRetryPolicy{
            "RetryPolicy.Outage.Window":          {Disabled: disabled, Window: bound.UnlimitedDuration()},
            "RetryPolicy.Outage.Backoff.Initial": {Disabled: disabled, Backoff: bound.Backoff{Max: bound.Of(time.Second)}},
        } {
            _, refusedErr := resolveRetryPolicy(RetryPolicy{Outage: outage})
            var refused *exception.Error
            if false == errors.As(refusedErr, &refused) || field != refused.Context()["field"] {
                t.Fatalf("expected a refusal naming %s with disabled %v, got %v", field, disabled, refusedErr)
            }
        }
    }
}
