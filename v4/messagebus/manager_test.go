package messagebus

import (
    "testing"
    "time"

    "github.com/precision-soft/melody/v4/bound"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/exception"
    "github.com/precision-soft/melody/v4/internal/testhelper"
    messagebuscontract "github.com/precision-soft/melody/v4/messagebus/contract"
)

func TestDispatch_RunsRegisteredHandler(t *testing.T) {
    locator := NewHandlerLocator()

    var handled int
    RegisterHandler(locator, func(runtimeInstance containercontract.Runtime, message taskCreated, envelope messagebuscontract.Envelope) error {
        handled = message.TaskId
        return nil
    })

    bus := NewManager("default", []messagebuscontract.Middleware{NewHandleMessageMiddleware(locator, HandleMiddlewareConfig{})}, ManagerConfig{})

    envelopeInstance, dispatchErr := bus.Dispatch(newTestRuntime(), taskCreated{TaskId: 42}, messagebuscontract.DispatchOptions{})
    if nil != dispatchErr {
        t.Fatalf("unexpected dispatch error: %v", dispatchErr)
    }

    if 42 != handled {
        t.Fatalf("expected handler to receive 42, got %d", handled)
    }

    _, hasHandledStamp := LastStampOfType[HandledStamp](envelopeInstance)
    if false == hasHandledStamp {
        t.Fatalf("expected handled stamp on envelope")
    }
}

func TestDispatch_NilMessageReturnsErrorInsteadOfPanicking(t *testing.T) {
    locator := NewHandlerLocator()

    bus := NewManager("default", []messagebuscontract.Middleware{NewHandleMessageMiddleware(locator, HandleMiddlewareConfig{})}, ManagerConfig{})

    if _, dispatchErr := bus.Dispatch(newTestRuntime(), nil, messagebuscontract.DispatchOptions{}); nil == dispatchErr {
        t.Fatalf("expected an error when dispatching a nil message")
    }
}

func TestDispatch_ATypedNilEnvelopeIsRefusedAsANilMessage(t *testing.T) {
    var typedNil *envelope

    bus := NewManager("default", []messagebuscontract.Middleware{NewHandleMessageMiddleware(NewHandlerLocator(), HandleMiddlewareConfig{})}, ManagerConfig{})

    _, dispatchErr := bus.Dispatch(newTestRuntime(), typedNil, messagebuscontract.DispatchOptions{})
    if nil == dispatchErr || "cannot dispatch a nil message" != dispatchErr.Error() {
        t.Fatalf("expected the typed-nil envelope refused as a nil message, got %v", dispatchErr)
    }
}

func TestDispatch_WarnsWhenNothingSentOrHandledTheMessage(t *testing.T) {
    routing := NewRouting()
    bus := NewManager("send-only", []messagebuscontract.Middleware{NewSendMessageMiddleware(routing)}, ManagerConfig{})

    runtimeInstance, logger := newTestRuntimeWithRecordingLogger()

    if _, dispatchErr := bus.Dispatch(runtimeInstance, taskCreated{TaskId: 1}, messagebuscontract.DispatchOptions{}); nil != dispatchErr {
        t.Fatalf("unexpected dispatch error: %v", dispatchErr)
    }

    if false == logger.hasMessageContaining("nothing sent or handled the message") {
        t.Fatalf("expected the untouched dispatch to be logged")
    }
}

func TestDispatch_DoesNotWarnWhenTheMessageWasSent(t *testing.T) {
    transport := NewInMemoryTransport(InMemoryTransportConfig{BufferSize: bound.Of(4)})

    routing := NewRouting()
    RouteType[taskCreated](routing, "async", transport)

    bus := NewManager("send-only", []messagebuscontract.Middleware{NewSendMessageMiddleware(routing)}, ManagerConfig{})

    runtimeInstance, logger := newTestRuntimeWithRecordingLogger()

    if _, dispatchErr := bus.Dispatch(runtimeInstance, taskCreated{TaskId: 1}, messagebuscontract.DispatchOptions{}); nil != dispatchErr {
        t.Fatalf("unexpected dispatch error: %v", dispatchErr)
    }

    if true == logger.hasMessageContaining("nothing sent or handled the message") {
        t.Fatalf("expected a routed dispatch not to be flagged as untouched")
    }
}

func TestDispatch_DoesNotWarnWhenTheMessageWasHandled(t *testing.T) {
    locator := NewHandlerLocator()
    RegisterHandler(locator, func(runtimeInstance containercontract.Runtime, message taskCreated, envelope messagebuscontract.Envelope) error {
        return nil
    })

    bus := NewManager("handling", []messagebuscontract.Middleware{NewHandleMessageMiddleware(locator, HandleMiddlewareConfig{})}, ManagerConfig{})

    runtimeInstance, logger := newTestRuntimeWithRecordingLogger()

    if _, dispatchErr := bus.Dispatch(runtimeInstance, taskCreated{TaskId: 1}, messagebuscontract.DispatchOptions{}); nil != dispatchErr {
        t.Fatalf("unexpected dispatch error: %v", dispatchErr)
    }

    if true == logger.hasMessageContaining("nothing sent or handled the message") {
        t.Fatalf("expected a handled dispatch not to be flagged as untouched")
    }
}

func TestDispatch_DoesNotWarnForAReceivedEnvelope(t *testing.T) {
    locator := NewHandlerLocator()

    bus := NewManager("consume", []messagebuscontract.Middleware{NewHandleMessageMiddleware(locator, HandleMiddlewareConfig{AllowMissingHandler: true})}, ManagerConfig{})

    runtimeInstance, logger := newTestRuntimeWithRecordingLogger()

    received := NewEnvelope(taskCreated{TaskId: 1}, nil).WithStamps([]messagebuscontract.Stamp{ReceivedStamp{TransportName: "async"}})
    if _, dispatchErr := bus.Dispatch(runtimeInstance, received, messagebuscontract.DispatchOptions{}); nil != dispatchErr {
        t.Fatalf("unexpected dispatch error: %v", dispatchErr)
    }

    if true == logger.hasMessageContaining("nothing sent or handled the message") {
        t.Fatalf("expected a received envelope not to be flagged as untouched")
    }
}

func TestNewManager_RefusesANilMiddlewareByItsIndex(t *testing.T) {
    middlewares := []messagebuscontract.Middleware{NewHandleMessageMiddleware(NewHandlerLocator(), HandleMiddlewareConfig{}), nil}

    testhelper.AssertPanicsWithError(t, func() {
        NewManager("default", middlewares, ManagerConfig{})
    }, "message bus middleware is nil")

    context := recoveredPanicContext(func() {
        NewManager("default", middlewares, ManagerConfig{})
    })
    if 1 != context["index"] || "default" != context["bus"] {
        t.Fatalf("expected the refusal to name the bus and index 1, got %v", context)
    }
}

func TestManager_DispatchAddsTheOptionsStampsInOrder(t *testing.T) {
    bus := NewManager("default", nil, ManagerConfig{})

    result, dispatchErr := bus.Dispatch(
        newTestRuntime(),
        taskCreated{TaskId: 1},
        messagebuscontract.DispatchOptions{Stamps: []messagebuscontract.Stamp{DelayStamp{Delay: time.Second}, MessageIdStamp{MessageId: "second"}}},
    )
    if nil != dispatchErr {
        t.Fatalf("unexpected dispatch error: %v", dispatchErr)
    }

    stamps := result.Stamps()
    if 3 != len(stamps) || StampNameDelay != stamps[0].StampName() || StampNameMessageId != stamps[1].StampName() || StampNameBusName != stamps[2].StampName() {
        t.Fatalf("expected the options' stamps in their order, then the bus name, got %v", stamps)
    }
}

func TestManager_DispatchAddsTheStampsAfterTheEnvelopeOwn(t *testing.T) {
    bus := NewManager("default", nil, ManagerConfig{})

    result, dispatchErr := bus.Dispatch(
        newTestRuntime(),
        NewEnvelope(taskCreated{TaskId: 1}, []messagebuscontract.Stamp{MessageIdStamp{MessageId: "own"}}),
        messagebuscontract.DispatchOptions{Stamps: []messagebuscontract.Stamp{DelayStamp{Delay: time.Second}}},
    )
    if nil != dispatchErr {
        t.Fatalf("unexpected dispatch error: %v", dispatchErr)
    }

    stamps := result.Stamps()
    if 3 != len(stamps) || StampNameMessageId != stamps[0].StampName() || StampNameDelay != stamps[1].StampName() {
        t.Fatalf("expected the envelope's own stamp, then the dispatched one, then the bus name, got %v", stamps)
    }
}

func TestDispatch_RefusesANilRuntimeNamingTheDoor(t *testing.T) {
    _, dispatchErr := NewManager("default", nil, ManagerConfig{}).Dispatch(nil, "payload", messagebuscontract.DispatchOptions{})
    if nil == dispatchErr || "messagebus.Manager.Dispatch" != exception.LogContext(dispatchErr, exception.LogContextOptions{})["door"] {
        t.Fatalf("expected a nil runtime refused naming the door, got %v", dispatchErr)
    }
}

func TestDispatch_ATypedNilErrorOfAMiddlewareIsASuccess(t *testing.T) {
    answersATypedNil := func(runtimeInstance containercontract.Runtime, envelope messagebuscontract.Envelope, next messagebuscontract.StackNext) (messagebuscontract.Envelope, error) {
        var failure *typedNilHandlerError

        return envelope, failure
    }
    manager := NewManager("default", []messagebuscontract.Middleware{answersATypedNil}, ManagerConfig{})

    runtimeInstance, _ := newTestRuntimeWithRecordingLogger()
    if _, dispatchErr := manager.Dispatch(runtimeInstance, consumeTestMessage{Value: 1}, messagebuscontract.DispatchOptions{}); nil != dispatchErr {
        t.Fatalf("expected no error, got %#v", dispatchErr)
    }
}
