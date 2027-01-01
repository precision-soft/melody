package messagebus

import (
    "bytes"
    "context"
    "errors"
    "os"
    "strings"
    "sync"
    "testing"
    "time"

    "github.com/precision-soft/melody/v4/bound"
    "github.com/precision-soft/melody/v4/container/runtime"
    "github.com/precision-soft/melody/v4/exception"
    "github.com/precision-soft/melody/v4/internal/testhelper"
    "github.com/precision-soft/melody/v4/logging"
    loggingcontract "github.com/precision-soft/melody/v4/logging/contract"
    messagebuscontract "github.com/precision-soft/melody/v4/messagebus/contract"
)

func TestInMemoryTransport_RequeueOnFullQueueDoesNotBlock(t *testing.T) {
    transport := NewInMemoryTransport(InMemoryTransportConfig{BufferSize: bound.Of(1)})
    runtimeInstance := newTestRuntime()

    if sendErr := transport.Send(runtimeInstance, NewEnvelope(taskCreated{TaskId: 1}, nil)); nil != sendErr {
        t.Fatalf("unexpected send error: %v", sendErr)
    }

    nackErr := transport.Nack(runtimeInstance, NewEnvelope(taskCreated{TaskId: 2}, nil), messagebuscontract.NackOptions{Requeue: true})
    if nil == nackErr {
        t.Fatalf("expected nack to report a dropped message when the queue is full")
    }
}

func TestInMemoryTransport_CloseRejectsFurtherSendsAndIsIdempotent(t *testing.T) {
    transport := NewInMemoryTransport(InMemoryTransportConfig{BufferSize: bound.Of(1)})
    runtimeInstance := newTestRuntime()

    if closeErr := transport.CloseWithContext(t.Context()); nil != closeErr {
        t.Fatalf("unexpected close error: %v", closeErr)
    }

    if closeErr := transport.CloseWithContext(t.Context()); nil != closeErr {
        t.Fatalf("unexpected second close error: %v", closeErr)
    }

    sendErr := transport.Send(runtimeInstance, NewEnvelope(taskCreated{TaskId: 1}, nil))
    if nil == sendErr {
        t.Fatalf("expected send to fail after close")
    }
}

func TestNewInMemoryTransport_RefusesANegativeBufferSize(t *testing.T) {
    testhelper.AssertPanicsWithError(t, func() {
        NewInMemoryTransport(InMemoryTransportConfig{BufferSize: bound.Of(-1)})
    }, "the limit is below its minimum")
}

func TestInMemoryTransport_RequeueAfterCloseIsRefusedDeterministically(t *testing.T) {
    transport := NewInMemoryTransport(InMemoryTransportConfig{BufferSize: bound.Of(8)})
    runtimeInstance := newTestRuntime()

    if closeErr := transport.CloseWithContext(t.Context()); nil != closeErr {
        t.Fatalf("unexpected close error: %v", closeErr)
    }

    for attempt := 0; attempt < 50; attempt++ {
        if nackErr := transport.Nack(runtimeInstance, NewEnvelope(taskCreated{TaskId: attempt}, nil), messagebuscontract.NackOptions{Requeue: true}); nil == nackErr {
            t.Fatalf("expected every post-close requeue to be refused, attempt %d landed", attempt)
        }
    }
}

func TestInMemoryTransport_ADelayedRequeueIntoAFullQueueWaitsForRoomInsteadOfDropping(t *testing.T) {
    transport := NewInMemoryTransport(InMemoryTransportConfig{BufferSize: bound.Of(1)})

    runtimeInstance, logger := newTestRuntimeWithRecordingLogger()

    if sendErr := transport.Send(runtimeInstance, NewEnvelope(taskCreated{TaskId: 1}, nil)); nil != sendErr {
        t.Fatalf("unexpected send error: %v", sendErr)
    }

    delayed := NewEnvelope(taskCreated{TaskId: 2}, nil).WithStamps([]messagebuscontract.Stamp{DelayStamp{Delay: 10 * time.Millisecond}})
    if nackErr := transport.Nack(runtimeInstance, delayed, messagebuscontract.NackOptions{Requeue: true}); nil != nackErr {
        t.Fatalf("unexpected nack error: %v", nackErr)
    }

    time.Sleep(60 * time.Millisecond)

    queueSubscription, receiveErr := transport.Receive(runtimeInstance)
    if nil != receiveErr {
        t.Fatalf("receive: %v", receiveErr)
    }

    receivedTaskIds := make([]int, 0, 2)
    for 2 > len(receivedTaskIds) {
        select {
        case envelopeInstance := <-queueSubscription.Envelopes():
            receivedTaskIds = append(receivedTaskIds, envelopeInstance.Message().(taskCreated).TaskId)
        case <-time.After(2 * time.Second):
            t.Fatalf("expected the delayed requeue delivered once the queue had room, got %v", receivedTaskIds)
        }
    }

    if 1 != receivedTaskIds[0] || 2 != receivedTaskIds[1] {
        t.Fatalf("expected tasks 1 then 2, got %v", receivedTaskIds)
    }

    if true == logger.hasMessageContaining("dropped a delayed requeue") {
        t.Fatalf("expected no drop journaled for a requeue that waited for room")
    }

    if closeErr := transport.CloseWithContext(t.Context()); nil != closeErr {
        t.Fatalf("unexpected close error: %v", closeErr)
    }
}

func TestInMemoryTransport_ADelayedRequeueWaitingOnAFullQueueIsDroppedAtCloseAndLogged(t *testing.T) {
    transport := NewInMemoryTransport(InMemoryTransportConfig{BufferSize: bound.Of(1)})

    runtimeInstance, logger := newTestRuntimeWithRecordingLogger()

    if sendErr := transport.Send(runtimeInstance, NewEnvelope(taskCreated{TaskId: 1}, nil)); nil != sendErr {
        t.Fatalf("unexpected send error: %v", sendErr)
    }

    delayed := NewEnvelope(taskCreated{TaskId: 2}, nil).WithStamps([]messagebuscontract.Stamp{DelayStamp{Delay: 10 * time.Millisecond}})
    if nackErr := transport.Nack(runtimeInstance, delayed, messagebuscontract.NackOptions{Requeue: true}); nil != nackErr {
        t.Fatalf("unexpected nack error: %v", nackErr)
    }

    time.Sleep(60 * time.Millisecond)

    if true == logger.hasMessageContaining("dropped a delayed requeue") {
        t.Fatalf("expected the delayed requeue still waiting for room, it was dropped")
    }

    if closeErr := transport.CloseWithContext(t.Context()); nil != closeErr {
        t.Fatalf("unexpected close error: %v", closeErr)
    }

    if false == logger.hasMessageContaining("dropped a delayed requeue") {
        t.Fatalf("expected the requeue waiting at close logged as dropped by the time the close answered")
    }
}

func TestInMemoryTransport_CloseClosesTheReceiveChannelSoAConsumerSeesEndOfStream(t *testing.T) {
    transport := NewInMemoryTransport(InMemoryTransportConfig{BufferSize: bound.Of(4)})

    queueSubscription, receiveErr := transport.Receive(newTestRuntime())

    queue := queueSubscription.Envelopes()
    if nil != receiveErr {
        t.Fatalf("receive: %v", receiveErr)
    }

    if closeErr := transport.CloseWithContext(t.Context()); nil != closeErr {
        t.Fatalf("close: %v", closeErr)
    }

    select {
    case _, open := <-queue:
        if true == open {
            t.Fatalf("expected the Receive channel to be closed after Close, got a live delivery")
        }
    case <-time.After(2 * time.Second):
        t.Fatalf("expected Close to close the Receive channel so a consumer ranging it ends; it stayed open")
    }
}

func TestInMemoryTransport_ASubscriptionEndsWithItsRuntimeAndTheQueueServesTheNextOne(t *testing.T) {
    for _, bufferSize := range []int{0, 4} {
        transport := NewInMemoryTransport(InMemoryTransportConfig{BufferSize: bound.Of(bufferSize)})
        runtimeInstance := newTestRuntime()

        stoppedContext, stop := context.WithCancel(context.Background())
        stoppedSubscription, receiveErr := transport.Receive(runtime.WithContext(runtimeInstance, stoppedContext))
        if nil != receiveErr {
            t.Fatalf("size %d: receive: %v", bufferSize, receiveErr)
        }

        go func() {
            _ = transport.Send(runtimeInstance, NewEnvelope(taskCreated{TaskId: 7}, nil))
        }()

        time.Sleep(20 * time.Millisecond)
        stop()

        select {
        case _, open := <-stoppedSubscription.Envelopes():
            for true == open {
                _, open = <-stoppedSubscription.Envelopes()
            }
        case <-time.After(2 * time.Second):
            t.Fatalf("size %d: expected the stream to close once its runtime ended, with the transport still open", bufferSize)
        }

        if nil != stoppedSubscription.Err() {
            t.Fatalf("size %d: expected no reason for a stop asked through the runtime, got %v", bufferSize, stoppedSubscription.Err())
        }

        nextSubscription, _ := transport.Receive(runtimeInstance)

        select {
        case envelopeInstance, open := <-nextSubscription.Envelopes():
            if false == open {
                t.Fatalf("size %d: expected the shared queue to stay open for the next subscription", bufferSize)
            }

            if 7 != envelopeInstance.Message().(taskCreated).TaskId {
                t.Fatalf("size %d: expected the delivery the stopped subscription did not hand on, got %v", bufferSize, envelopeInstance.Message())
            }
        case <-time.After(2 * time.Second):
            t.Fatalf("size %d: expected the next subscription to receive the delivery", bufferSize)
        }

        _ = transport.CloseWithContext(t.Context())
    }
}

func TestInMemoryTransport_AnIdleSubscriptionClosesItsStreamWhenItsRuntimeEnds(t *testing.T) {
    transport := NewInMemoryTransport(InMemoryTransportConfig{})
    defer func() {
        _ = transport.CloseWithContext(t.Context())
    }()

    stoppedContext, stop := context.WithCancel(context.Background())
    subscription, _ := transport.Receive(runtime.WithContext(newTestRuntime(), stoppedContext))

    stop()

    select {
    case _, open := <-subscription.Envelopes():
        if true == open {
            t.Fatalf("expected no delivery on an idle subscription")
        }
    case <-time.After(2 * time.Second):
        t.Fatalf("expected the idle subscription's stream to close once its runtime ended, with the transport still open")
    }
}

func TestInMemoryTransport_ReceiveRefusesANilRuntime(t *testing.T) {
    transport := NewInMemoryTransport(InMemoryTransportConfig{})

    subscription, receiveErr := transport.Receive(nil)
    if nil == receiveErr || nil != subscription {
        t.Fatalf("expected a nil runtime refused with no subscription, got %v and %v", subscription, receiveErr)
    }
}

func TestInMemoryTransport_ConcurrentSendsAndCloseAreRaceFreeAndNeverPanic(t *testing.T) {
    transport := NewInMemoryTransport(InMemoryTransportConfig{BufferSize: bound.Of(0)})
    runtimeInstance := newTestRuntime()

    var senders sync.WaitGroup
    for sender := 0; sender < 8; sender++ {
        senders.Add(1)
        go func() {
            defer senders.Done()
            for iteration := 0; iteration < 200; iteration++ {
                _ = transport.Send(runtimeInstance, NewEnvelope(taskCreated{TaskId: iteration}, nil))
            }
        }()
    }

    /* a reader drains so unbuffered sends can make progress until Close lands */
    stopReader := make(chan struct{})
    queueSubscription, _ := transport.Receive(runtimeInstance)
    queue := queueSubscription.Envelopes()
    go func() {
        for {
            select {
            case <-stopReader:
                return
            case _, open := <-queue:
                if false == open {
                    return
                }
            }
        }
    }()

    time.Sleep(2 * time.Millisecond)
    if closeErr := transport.CloseWithContext(t.Context()); nil != closeErr {
        t.Fatalf("close: %v", closeErr)
    }

    senders.Wait()
    close(stopReader)
}

func TestInMemoryTransport_ADelayedRequeueDroppedAtCloseIsLogged(t *testing.T) {
    transport := NewInMemoryTransport(InMemoryTransportConfig{BufferSize: bound.Of(4)})

    runtimeInstance, logger := newTestRuntimeWithRecordingLogger()

    delayed := NewEnvelope(taskCreated{TaskId: 3}, nil).WithStamps([]messagebuscontract.Stamp{DelayStamp{Delay: time.Hour}})
    if nackErr := transport.Nack(runtimeInstance, delayed, messagebuscontract.NackOptions{Requeue: true}); nil != nackErr {
        t.Fatalf("unexpected nack error: %v", nackErr)
    }

    if closeErr := transport.CloseWithContext(t.Context()); nil != closeErr {
        t.Fatalf("unexpected close error: %v", closeErr)
    }

    deadline := time.Now().Add(2 * time.Second)
    for time.Now().Before(deadline) {
        if true == logger.hasMessageContaining("the transport was closed before its delay ran out") {
            return
        }
        time.Sleep(5 * time.Millisecond)
    }

    t.Fatalf("expected the requeue dropped at close to be logged through the runtime's logger")
}

type emergencyJournalCapture struct {
    mutex    sync.Mutex
    written  bytes.Buffer
    finished chan struct{}
    restore  func()
}

func captureEmergencyJournal(t *testing.T) *emergencyJournalCapture {
    t.Helper()

    readEnd, writeEnd, pipeErr := os.Pipe()
    if nil != pipeErr {
        t.Fatalf("pipe: %v", pipeErr)
    }

    capture := &emergencyJournalCapture{finished: make(chan struct{})}

    savedStandardError := os.Stderr
    logging.CloseEmergencyLogger(context.Background())
    os.Stderr = writeEnd
    _ = logging.EmergencyLogger()
    os.Stderr = savedStandardError

    go func() {
        defer close(capture.finished)

        chunk := make([]byte, 4096)
        for {
            read, readErr := readEnd.Read(chunk)
            capture.mutex.Lock()
            capture.written.Write(chunk[:read])
            capture.mutex.Unlock()

            if nil != readErr {
                return
            }
        }
    }()

    capture.restore = func() {
        logging.CloseEmergencyLogger(context.Background())
        _ = writeEnd.Close()
        <-capture.finished
        _ = readEnd.Close()
    }

    return capture
}

func (instance *emergencyJournalCapture) text() string {
    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    return instance.written.String()
}

func TestInMemoryTransport_ADelayedNackOnARuntimeWithoutALoggerWritesNoEmergencyLine(t *testing.T) {
    capture := captureEmergencyJournal(t)

    transport := NewInMemoryTransport(InMemoryTransportConfig{BufferSize: bound.Of(4)})

    delayed := NewEnvelope(taskCreated{TaskId: 4}, nil).WithStamps([]messagebuscontract.Stamp{DelayStamp{Delay: time.Hour}})
    if nackErr := transport.Nack(newTestRuntime(), delayed, messagebuscontract.NackOptions{Requeue: true}); nil != nackErr {
        t.Fatalf("unexpected nack error: %v", nackErr)
    }

    /* the close waits for the dropped requeue to journal its drop, so its goroutine reads no global the next test swaps */
    if closeErr := transport.CloseWithContext(t.Context()); nil != closeErr {
        capture.restore()
        t.Fatalf("unexpected close error: %v", closeErr)
    }

    /* closed before it is read: closing waits for its reader to drain the pipe */
    capture.restore()
    written := capture.text()

    if false == strings.Contains(written, "the transport was closed before its delay ran out") {
        t.Fatalf("expected the drop journaled by the time the close answered, got %q", written)
    }

    if true == strings.Contains(written, "could not get the logger from runtime") {
        t.Fatalf("expected no emergency line for a Nack that lost nothing, got %q", written)
    }
}

func TestInMemoryTransport_ADropOnARuntimeWithoutALoggerIsJournaledOnTheEmergencyLogger(t *testing.T) {
    capture := captureEmergencyJournal(t)
    defer capture.restore()

    transport := NewInMemoryTransport(InMemoryTransportConfig{BufferSize: bound.Of(4)})

    delayed := NewEnvelope(taskCreated{TaskId: 5}, nil).WithStamps([]messagebuscontract.Stamp{DelayStamp{Delay: time.Hour}})
    if nackErr := transport.Nack(newTestRuntime(), delayed, messagebuscontract.NackOptions{Requeue: true}); nil != nackErr {
        t.Fatalf("unexpected nack error: %v", nackErr)
    }

    if closeErr := transport.CloseWithContext(t.Context()); nil != closeErr {
        t.Fatalf("unexpected close error: %v", closeErr)
    }

    deadline := time.Now().Add(2 * time.Second)
    for time.Now().Before(deadline) {
        if true == strings.Contains(capture.text(), "the transport was closed before its delay ran out") {
            return
        }
        time.Sleep(5 * time.Millisecond)
    }

    t.Fatalf("expected the drop journaled on the emergency logger, got %q", capture.text())
}

func TestInMemoryTransport_ARequeueOnAnUnbufferedQueueReachesTheNextReceive(t *testing.T) {
    for _, bufferSize := range []int{0, 8} {
        transport := NewInMemoryTransport(InMemoryTransportConfig{BufferSize: bound.Of(bufferSize)})
        runtimeInstance := newTestRuntime()

        receivedSubscription, _ := transport.Receive(runtimeInstance)

        received := receivedSubscription.Envelopes()

        go func() {
            _ = transport.Send(runtimeInstance, NewEnvelope(taskCreated{TaskId: 1}, nil))
        }()

        attempts := 0
        for attempts < 3 {
            select {
            case envelopeInstance := <-received:
                attempts++
                if 3 > attempts {
                    if nackErr := transport.Nack(runtimeInstance, envelopeInstance, messagebuscontract.NackOptions{Requeue: true}); nil != nackErr {
                        t.Fatalf("size %d: unexpected nack error on attempt %d: %v", bufferSize, attempts, nackErr)
                    }
                }
            case <-time.After(2 * time.Second):
                t.Fatalf("size %d: expected the requeued message received again, got %d attempts", bufferSize, attempts)
            }
        }

        _ = transport.CloseWithContext(t.Context())
    }
}

func TestInMemoryTransport_ARequeueWaitingOnAnUnbufferedQueueIsDroppedAtCloseAndLogged(t *testing.T) {
    transport := NewInMemoryTransport(InMemoryTransportConfig{BufferSize: bound.Of(0)})
    runtimeInstance, logger := newTestRuntimeWithRecordingLogger()

    if nackErr := transport.Nack(runtimeInstance, NewEnvelope(taskCreated{TaskId: 1}, nil), messagebuscontract.NackOptions{Requeue: true}); nil != nackErr {
        t.Fatalf("unexpected nack error: %v", nackErr)
    }

    if closeErr := transport.CloseWithContext(t.Context()); nil != closeErr {
        t.Fatalf("unexpected close error: %v", closeErr)
    }

    if false == logger.hasMessageContaining("dropped a delayed requeue") {
        t.Fatalf("expected the requeue waiting at close logged as dropped by the time the close answered")
    }
}

func TestNewInMemoryTransport_AnAbsentBufferSizeIsSixtyFour(t *testing.T) {
    transport := NewInMemoryTransport(InMemoryTransportConfig{})
    if 64 != cap(transport.queue) {
        t.Fatalf("expected a 64-slot queue, got %d", cap(transport.queue))
    }

    unbuffered := NewInMemoryTransport(InMemoryTransportConfig{BufferSize: bound.Of(0)})
    if 0 != cap(unbuffered.queue) {
        t.Fatalf("expected an unbuffered queue, got %d", cap(unbuffered.queue))
    }
}

func TestNewInMemoryTransport_RefusesAnUnlimitedBufferSizeAndATypedNilLogger(t *testing.T) {
    testhelper.AssertPanicsWithError(t, func() {
        NewInMemoryTransport(InMemoryTransportConfig{BufferSize: bound.UnlimitedCount()})
    }, "the limit does not admit unlimited")

    var typedNilLogger *messageRecordingLogger
    testhelper.AssertPanicsWithError(t, func() {
        NewInMemoryTransport(InMemoryTransportConfig{Logger: typedNilLogger})
    }, "in-memory transport logger is a typed nil")
}

func TestNewInMemoryTransport_AnAbsentLoggerIsTheEmergencyLogger(t *testing.T) {
    emergency, _ := logging.ResolveOptionalLogger(nil, "in-memory transport", "InMemoryTransportConfig.Logger")

    if emergency != NewInMemoryTransport(InMemoryTransportConfig{}).resolveLogger(newTestRuntime()) {
        t.Fatalf("expected an absent logger to be the emergency logger where the runtime carries none")
    }
}

func TestInMemoryTransport_TheConfiguredLoggerJournalsADropWhenTheRuntimeHasNone(t *testing.T) {
    logger := &messageRecordingLogger{}
    transport := NewInMemoryTransport(InMemoryTransportConfig{Logger: logger})

    if logger != transport.resolveLogger(newTestRuntime()) {
        t.Fatalf("expected the configured logger where the runtime carries none")
    }
}

func TestInMemoryTransport_RefusesHeadersAboveItsLimit(t *testing.T) {
    transport := NewInMemoryTransport(InMemoryTransportConfig{BufferSize: bound.Of(4), Headers: HeaderLimitsConfig{MaxCount: bound.Of(1)}})
    defer transport.CloseWithContext(context.Background())

    refused := NewEnvelope("payload", []messagebuscontract.Stamp{HeadersStamp{Headers: map[string]string{"a": "1", "b": "2"}}})
    sendErr := transport.Send(newTestRuntime(), refused)
    if false == errors.Is(sendErr, ErrHeadersRefused) {
        t.Fatalf("expected the send refused by ErrHeadersRefused, got %v", sendErr)
    }

    if "InMemoryTransportConfig.Headers.MaxCount" != exception.LogContext(sendErr, exception.LogContextOptions{})["field"] {
        t.Fatalf("expected the refusal to name the in-memory field, got %v", exception.LogContext(sendErr, exception.LogContextOptions{}))
    }

    if 0 != len(transport.queue) {
        t.Fatalf("expected nothing queued for a refused send, got %d", len(transport.queue))
    }

    admitted := NewEnvelope("payload", []messagebuscontract.Stamp{HeadersStamp{Headers: map[string]string{"a": "1"}}})
    if sendErr := transport.Send(newTestRuntime(), admitted); nil != sendErr {
        t.Fatalf("expected one header admitted, got %v", sendErr)
    }

    received := <-transport.queue
    if "1" != Headers(received)["a"] {
        t.Fatalf("expected the header to cross, got %v", Headers(received))
    }
}

func TestNewInMemoryTransport_RefusesUnlimitedHeaderLimitsNamingTheField(t *testing.T) {
    defer func() {
        recoveredErr, isError := recover().(error)
        if false == isError || "InMemoryTransportConfig.Headers.MaxBytes" != exception.LogContext(recoveredErr, exception.LogContextOptions{})["field"] {
            t.Fatalf("expected a refusal naming InMemoryTransportConfig.Headers.MaxBytes, got %v", recoveredErr)
        }
    }()

    NewInMemoryTransport(InMemoryTransportConfig{Headers: HeaderLimitsConfig{MaxBytes: bound.UnlimitedCount()}})
}

func TestInMemoryTransport_SendRefusesANilRuntimeNamingTheDoor(t *testing.T) {
    sendErr := NewInMemoryTransport(InMemoryTransportConfig{}).Send(nil, NewEnvelope("payload", nil))
    if nil == sendErr || "messagebus.InMemoryTransport.Send" != exception.LogContext(sendErr, exception.LogContextOptions{})["door"] {
        t.Fatalf("expected a nil runtime refused naming the door, got %v", sendErr)
    }
}

func TestInMemoryTransport_ADelayedRequeueAfterCloseIsRefused(t *testing.T) {
    for _, bufferSize := range []int{0, 4} {
        transport := NewInMemoryTransport(InMemoryTransportConfig{BufferSize: bound.Of(bufferSize)})
        _ = transport.CloseWithContext(t.Context())

        delayed := NewEnvelope(taskCreated{TaskId: 1}, nil).WithStamps([]messagebuscontract.Stamp{DelayStamp{Delay: time.Hour}})
        if nackErr := transport.Nack(newTestRuntime(), delayed, messagebuscontract.NackOptions{Requeue: true}); nil == nackErr {
            t.Fatalf("size %d: expected a delayed requeue after close refused", bufferSize)
        }
    }
}

func TestInMemoryTransport_CloseAnswersTheContextsCauseWhenARequeueOutlivesIt(t *testing.T) {
    transport := NewInMemoryTransport(InMemoryTransportConfig{BufferSize: bound.Of(4)})

    blocked := make(chan struct{})
    transport.addRequeue()
    go func() {
        <-blocked
        transport.doneRequeue()
    }()
    defer close(blocked)

    closeCause := errors.New("the shutdown budget ran out")
    closeContext, cancel := context.WithCancelCause(context.Background())
    cancel(closeCause)

    if closeErr := transport.CloseWithContext(closeContext); false == errors.Is(closeErr, closeCause) {
        t.Fatalf("expected the context's cause as the close's cause, got %v", closeErr)
    }
}

func TestInMemoryTransport_CloseUnderAnEndedContextWithNothingPendingAnswersNil(t *testing.T) {
    endedContext, cancel := context.WithCancel(context.Background())
    cancel()

    for attempt := 0; attempt < 500; attempt++ {
        transport := NewInMemoryTransport(InMemoryTransportConfig{BufferSize: bound.Of(4)})

        if closeErr := transport.CloseWithContext(endedContext); nil != closeErr {
            t.Fatalf("attempt %d: expected nil from a close with nothing pending, got %v", attempt, closeErr)
        }

        if closeErr := transport.CloseWithContext(endedContext); nil != closeErr {
            t.Fatalf("attempt %d: expected nil from a second close with nothing pending, got %v", attempt, closeErr)
        }
    }
}

func TestInMemoryTransport_AHandBackParkedAtCloseIsJournaledBeforeTheCloseAnswers(t *testing.T) {
    transport := NewInMemoryTransport(InMemoryTransportConfig{BufferSize: bound.Of(0)})
    runtimeInstance, logger := newTestRuntimeWithRecordingLogger()

    stoppedContext, stop := context.WithCancel(context.Background())
    if _, receiveErr := transport.Receive(runtime.WithContext(runtimeInstance, stoppedContext)); nil != receiveErr {
        t.Fatalf("receive: %v", receiveErr)
    }

    go func() {
        _ = transport.Send(runtimeInstance, NewEnvelope(taskCreated{TaskId: 7}, nil))
    }()

    time.Sleep(20 * time.Millisecond)
    stop()

    deadline := time.Now().Add(2 * time.Second)
    for 0 == transport.pendingRequeues.Load() {
        if time.Now().After(deadline) {
            t.Fatalf("expected the stopped subscription's delivery handed back and counted")
        }

        time.Sleep(time.Millisecond)
    }

    if closeErr := transport.CloseWithContext(t.Context()); nil != closeErr {
        t.Fatalf("unexpected close error: %v", closeErr)
    }

    if false == logger.hasMessageContaining("dropped a delivery its stopped subscription took") {
        t.Fatalf("expected the hand-back parked at close journaled by the time the close answered")
    }
}

func TestInMemoryTransport_ASendPastItsTimeoutIntoAFullQueueFailsNamed(t *testing.T) {
    transport := NewInMemoryTransport(InMemoryTransportConfig{BufferSize: bound.Of(1), SendTimeout: bound.Of(20 * time.Millisecond)})
    runtimeInstance := newTestRuntime()

    if sendErr := transport.Send(runtimeInstance, NewEnvelope(taskCreated{TaskId: 1}, nil)); nil != sendErr {
        t.Fatalf("unexpected send error: %v", sendErr)
    }

    startedAt := time.Now()
    sendErr := transport.Send(runtimeInstance, NewEnvelope(taskCreated{TaskId: 2}, nil))
    if false == errors.Is(sendErr, ErrInMemoryTransportSendTimedOut) {
        t.Fatalf("expected the send timeout error, got %v", sendErr)
    }

    if elapsed := time.Since(startedAt); 20*time.Millisecond > elapsed || 2*time.Second < elapsed {
        t.Fatalf("expected the send to wait its timeout, waited %s", elapsed)
    }
}

func TestInMemoryTransport_AnAbsentSendTimeoutStillWaitsForTheCallersContext(t *testing.T) {
    transport := NewInMemoryTransport(InMemoryTransportConfig{BufferSize: bound.Of(1)})

    if sendErr := transport.Send(newTestRuntime(), NewEnvelope(taskCreated{TaskId: 1}, nil)); nil != sendErr {
        t.Fatalf("unexpected send error: %v", sendErr)
    }

    callerContext, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
    defer cancel()

    sendErr := transport.Send(runtime.WithContext(newTestRuntime(), callerContext), NewEnvelope(taskCreated{TaskId: 2}, nil))
    if false == errors.Is(sendErr, context.DeadlineExceeded) || true == errors.Is(sendErr, ErrInMemoryTransportSendTimedOut) {
        t.Fatalf("expected the caller's deadline, got %v", sendErr)
    }
}

func TestInMemoryTransport_ASendWithinItsTimeoutIsQueued(t *testing.T) {
    transport := NewInMemoryTransport(InMemoryTransportConfig{BufferSize: bound.Of(1), SendTimeout: bound.Of(time.Second)})

    if sendErr := transport.Send(newTestRuntime(), NewEnvelope(taskCreated{TaskId: 1}, nil)); nil != sendErr {
        t.Fatalf("unexpected send error: %v", sendErr)
    }
}

func TestNewInMemoryTransport_RefusesASendTimeoutBelowAMillisecond(t *testing.T) {
    testhelper.AssertPanicsWithError(t, func() {
        NewInMemoryTransport(InMemoryTransportConfig{SendTimeout: bound.Of(time.Microsecond)})
    }, "the limit is below its minimum")
}

func TestInMemoryTransport_CloseJournalsOnceTheMessagesStillQueued(t *testing.T) {
    logger := &messageRecordingLogger{}
    transport := NewInMemoryTransport(InMemoryTransportConfig{BufferSize: bound.Of(4), Logger: logger})
    runtimeInstance := newTestRuntime()

    for taskId := 1; 3 >= taskId; taskId++ {
        if sendErr := transport.Send(runtimeInstance, NewEnvelope(taskCreated{TaskId: taskId}, nil)); nil != sendErr {
            t.Fatalf("unexpected send error: %v", sendErr)
        }
    }

    for range 2 {
        if closeErr := transport.CloseWithContext(t.Context()); nil != closeErr {
            t.Fatalf("unexpected close error: %v", closeErr)
        }
    }

    if 1 != len(logger.messages) || false == strings.Contains(logger.messages[0], "messages still queued") {
        t.Fatalf("expected one warning for the queued messages, got %q", logger.messages)
    }
}

func TestInMemoryTransport_CloseOfAnEmptyQueueJournalsNothing(t *testing.T) {
    logger := &messageRecordingLogger{}
    transport := NewInMemoryTransport(InMemoryTransportConfig{BufferSize: bound.Of(4), Logger: logger})

    if closeErr := transport.CloseWithContext(t.Context()); nil != closeErr {
        t.Fatalf("unexpected close error: %v", closeErr)
    }

    if 0 != len(logger.messages) {
        t.Fatalf("expected no record, got %q", logger.messages)
    }
}

type blockingLogger struct {
    messageRecordingLogger
    release chan struct{}
}

func (instance *blockingLogger) Warning(message string, context loggingcontract.Context) {
    <-instance.release
}

func TestInMemoryTransport_CloseIsBoundedByItsContextWhenTheLoggerBlocks(t *testing.T) {
    logger := &blockingLogger{release: make(chan struct{})}
    defer close(logger.release)

    transport := NewInMemoryTransport(InMemoryTransportConfig{BufferSize: bound.Of(1), Logger: logger})
    if sendErr := transport.Send(newTestRuntime(), NewEnvelope(taskCreated{TaskId: 1}, nil)); nil != sendErr {
        t.Fatalf("unexpected send error: %v", sendErr)
    }

    closeContext, cancel := context.WithCancel(t.Context())
    cancel()

    if closeErr := transport.CloseWithContext(closeContext); false == errors.Is(closeErr, context.Canceled) {
        t.Fatalf("expected the close to end with its context, got %v", closeErr)
    }
}

type panickingWarningLogger struct{ messageRecordingLogger }

func (instance *panickingWarningLogger) Warning(string, loggingcontract.Context) {
    panic("logger down")
}

func TestInMemoryTransport_ACloseSurvivesALoggerThatPanics(t *testing.T) {
    transport := NewInMemoryTransport(InMemoryTransportConfig{BufferSize: bound.Of(1), Logger: &panickingWarningLogger{}})
    if sendErr := transport.Send(newTestRuntime(), NewEnvelope(taskCreated{TaskId: 1}, nil)); nil != sendErr {
        t.Fatal(sendErr)
    }

    if closeErr := transport.CloseWithContext(t.Context()); nil != closeErr {
        t.Fatalf("expected the close to end, got %v", closeErr)
    }
}

func TestInMemoryTransport_ACloseUnderAnEndedContextStillJournalsTheQueuedMessages(t *testing.T) {
    ended, cancel := context.WithCancel(t.Context())
    cancel()

    for range 50 {
        logger := &messageRecordingLogger{}
        transport := NewInMemoryTransport(InMemoryTransportConfig{BufferSize: bound.Of(1), Logger: logger})
        if sendErr := transport.Send(newTestRuntime(), NewEnvelope(taskCreated{TaskId: 1}, nil)); nil != sendErr {
            t.Fatal(sendErr)
        }

        if closeErr := transport.CloseWithContext(ended); nil != closeErr || 1 != len(logger.messages) {
            t.Fatalf("expected the warning written before the close answered, got %v and %q", closeErr, logger.messages)
        }
    }
}

type panickingErrorLogger struct {
    messageRecordingLogger
    panicked chan struct{}
}

func (instance *panickingErrorLogger) Error(string, loggingcontract.Context) {
    close(instance.panicked)

    panic("logger down")
}

func TestInMemoryTransport_AHandBackAfterTheCloseSurvivesALoggerThatPanics(t *testing.T) {
    logger := &panickingErrorLogger{panicked: make(chan struct{})}
    transport := NewInMemoryTransport(InMemoryTransportConfig{BufferSize: bound.Of(1), Logger: logger})
    stopped, stop := context.WithCancel(t.Context())
    defer stop()

    subscription, receiveErr := transport.Receive(runtime.WithContext(newTestRuntime(), stopped))
    if nil != receiveErr {
        t.Fatal(receiveErr)
    }

    if sendErr := transport.Send(newTestRuntime(), NewEnvelope(taskCreated{TaskId: 1}, nil)); nil != sendErr {
        t.Fatal(sendErr)
    }

    for deadline := time.Now().Add(2 * time.Second); 0 < len(transport.queue); time.Sleep(time.Millisecond) {
        if true == time.Now().After(deadline) {
            t.Fatal("expected the subscription to take the delivery")
        }
    }

    if closeErr := transport.CloseWithContext(t.Context()); nil != closeErr {
        t.Fatal(closeErr)
    }

    stop()

    select {
    case <-logger.panicked:
    case <-time.After(2 * time.Second):
        t.Fatal("expected the drop handed to the logger")
    }

    for range subscription.Envelopes() {
    }
}
