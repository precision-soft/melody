package messagebus

import (
    "reflect"
    "sync"
    "testing"

    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/exception"
    "github.com/precision-soft/melody/v4/internal/testhelper"
    messagebuscontract "github.com/precision-soft/melody/v4/messagebus/contract"
)

func TestHandlerLocator_ConcurrentRegisterAndLookup(t *testing.T) {
    locator := NewHandlerLocator()

    var waitGroup sync.WaitGroup

    for index := 0; index < 50; index++ {
        waitGroup.Add(1)
        go func() {
            defer waitGroup.Done()
            RegisterHandler(locator, func(runtimeInstance containercontract.Runtime, message taskCreated, envelope messagebuscontract.Envelope) error {
                return nil
            })
        }()
    }

    for index := 0; index < 50; index++ {
        waitGroup.Add(1)
        go func() {
            defer waitGroup.Done()
            for _, handler := range locator.HandlersFor(taskCreated{}) {
                _ = handler
            }
        }()
    }

    waitGroup.Wait()

    if 50 != len(locator.HandlersFor(taskCreated{})) {
        t.Fatalf("expected every concurrent registration kept, got %d handlers", len(locator.HandlersFor(taskCreated{})))
    }
}

func TestRegisterHandler_RefusesAnInterfaceMessageTypeTheLookupNeverReads(t *testing.T) {
    testhelper.AssertPanicsWithError(t, func() {
        RegisterHandler(NewHandlerLocator(), func(runtimeInstance containercontract.Runtime, message locatorInterfaceMessage, envelope messagebuscontract.Envelope) error {
            return nil
        })
    }, "message handler type is an interface")

    testhelper.AssertPanicsWithError(t, func() {
        RegisterHandler(NewHandlerLocator(), func(runtimeInstance containercontract.Runtime, message any, envelope messagebuscontract.Envelope) error {
            return nil
        })
    }, "message handler type is an interface")
}

type locatorNilPinMessage struct{}

func TestFunctionHandler_RefusesANilMessageWithoutPanicking(t *testing.T) {
    handler := &functionHandler[locatorNilPinMessage]{
        handle: func(runtimeInstance containercontract.Runtime, message locatorNilPinMessage, envelope messagebuscontract.Envelope) error { return nil },
    }

    handleErr := handler.Handle(nil, nil)
    melodyErr, isMelodyErr := handleErr.(*exception.Error)
    if false == isMelodyErr || "message handler received unexpected message type" != melodyErr.Message() {
        t.Fatalf("expected the nil message to be refused, got %v", handleErr)
    }

    if "<nil>" != melodyErr.Context()["actualType"] {
        t.Fatalf("expected the actual type spelled <nil>, got %v", melodyErr.Context())
    }
}

func TestRegisterHandler_RefusesANilHandlerFunction(t *testing.T) {
    defer func() {
        recoveredErr, isError := recover().(error)
        if false == isError || "message handler function is nil" != recoveredErr.Error() {
            t.Fatalf("expected the nil handler refused at registration, got %v", recoveredErr)
        }
    }()

    RegisterHandler[consumeTestMessage](NewHandlerLocator(), nil)
}

func TestRegisterHandler_RefusesANilLocatorByName(t *testing.T) {
    defer func() {
        recoveredErr, isError := recover().(error)
        if false == isError || "message handler locator is nil; build it with NewHandlerLocator" != recoveredErr.Error() {
            t.Fatalf("expected the nil locator refused at registration, got %v", recoveredErr)
        }
    }()

    RegisterHandler[consumeTestMessage](nil, func(containercontract.Runtime, consumeTestMessage, messagebuscontract.Envelope) error { return nil })
}

func TestRegisterHandler_HandsTheEnvelopeOfTheDeliveryToTheHandler(t *testing.T) {
    locator := NewHandlerLocator()

    var seenId string
    RegisterHandler(locator, func(runtimeInstance containercontract.Runtime, message taskCreated, envelope messagebuscontract.Envelope) error {
        seenId, _ = MessageId(envelope)

        return nil
    })

    envelope := NewEnvelope(taskCreated{}, []messagebuscontract.Stamp{MessageIdStamp{MessageId: "message-1"}})
    handlers := locator.HandlersFor(taskCreated{})
    if 1 != len(handlers) {
        t.Fatalf("expected one handler, got %d", len(handlers))
    }

    if handleErr := handlers[0].Handle(nil, envelope); nil != handleErr || "message-1" != seenId {
        t.Fatalf("expected the handler to read the delivery's message id, got %q (%v)", seenId, handleErr)
    }
}

func TestHandleMessageMiddleware_HandsTheDispatchedEnvelopeToTheHandler(t *testing.T) {
    locator := NewHandlerLocator()

    var seenId string
    RegisterHandler(locator, func(runtimeInstance containercontract.Runtime, message taskCreated, envelope messagebuscontract.Envelope) error {
        seenId, _ = MessageId(envelope)

        return nil
    })

    bus := NewManager("default", []messagebuscontract.Middleware{NewHandleMessageMiddleware(locator, HandleMiddlewareConfig{})}, ManagerConfig{})
    if _, dispatchErr := bus.Dispatch(newTestRuntime(), taskCreated{}, messagebuscontract.DispatchOptions{Stamps: []messagebuscontract.Stamp{MessageIdStamp{MessageId: "dispatched-1"}}}); nil != dispatchErr {
        t.Fatalf("dispatch: %v", dispatchErr)
    }

    if "dispatched-1" != seenId {
        t.Fatalf("expected the handler to read the dispatched envelope's message id, got %q", seenId)
    }
}

func TestHandlerLocator_RegisterRefusesANilTypeAndANilHandler(t *testing.T) {
    var typedNilHandler *functionHandler[taskCreated]

    for name, probe := range map[string]struct {
        register func()
        message  string
    }{
        "nil type":          {register: func() { NewHandlerLocator().Register(nil, &functionHandler[taskCreated]{}) }, message: "message handler type is nil"},
        "nil handler":       {register: func() { NewHandlerLocator().Register(reflect.TypeOf(taskCreated{}), nil) }, message: "message handler is nil"},
        "typed nil handler": {register: func() { NewHandlerLocator().Register(reflect.TypeOf(taskCreated{}), typedNilHandler) }, message: "message handler is nil"},
    } {
        t.Run(name, func(t *testing.T) {
            testhelper.AssertPanicsWithError(t, probe.register, probe.message)
        })
    }
}
