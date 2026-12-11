package event

import (
    "context"
    "encoding/json"
    "errors"
    "fmt"
    "reflect"
    "strings"
    "sync"
    "sync/atomic"
    "testing"
    "time"

    "github.com/precision-soft/melody/v4/clock"
    clockcontract "github.com/precision-soft/melody/v4/clock/contract"
    "github.com/precision-soft/melody/v4/container"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/container/runtime"
    eventcontract "github.com/precision-soft/melody/v4/event/contract"
    "github.com/precision-soft/melody/v4/exception"
    "github.com/precision-soft/melody/v4/internal/eventseam"
    "github.com/precision-soft/melody/v4/internal/testhelper"
    "github.com/precision-soft/melody/v4/logging"
    loggingcontract "github.com/precision-soft/melody/v4/logging/contract"
)

func TestEventDispatcherStableOrderingForEqualPriorities(t *testing.T) {
    dispatcher, _ := testNewEventDispatcher()

    invoked := make([]string, 0)
    _ = dispatcher.AddListener(
        "test",
        func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
            invoked = append(invoked, "a")
            return nil
        },
        eventcontract.ListenerConfig{Priority: 100},
    )
    _ = dispatcher.AddListener(
        "test",
        func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
            invoked = append(invoked, "b")
            return nil
        },
        eventcontract.ListenerConfig{Priority: 100},
    )
    _ = dispatcher.AddListener(
        "test",
        func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
            invoked = append(invoked, "c")
            return nil
        },
        eventcontract.ListenerConfig{Priority: 100},
    )

    runtimeInstance := newEventDispatcherAdapterTestRuntime(t)

    _, err := dispatcher.DispatchName(runtimeInstance, "test", nil)
    if nil != err {
        t.Fatalf("expected nil error, got: %v", err)
    }

    if 3 != len(invoked) {
        t.Fatalf("expected 3 listeners invoked, got: %d", len(invoked))
    }

    if "a" != invoked[0] {
        t.Fatalf("expected first listener to be 'a', got: %s", invoked[0])
    }

    if "b" != invoked[1] {
        t.Fatalf("expected second listener to be 'b', got: %s", invoked[1])
    }

    if "c" != invoked[2] {
        t.Fatalf("expected third listener to be 'c', got: %s", invoked[2])
    }
}

func TestEventDispatcher_AddListener_SortsByPriorityDescending(t *testing.T) {
    dispatcher, clockInstance := testNewEventDispatcher()

    order := make([]int, 0)
    _ = dispatcher.AddListener(
        "e",
        func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
            order = append(order, 10)
            return nil
        },
        eventcontract.ListenerConfig{Priority: 10},
    )
    _ = dispatcher.AddListener(
        "e",
        func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
            order = append(order, 30)
            return nil
        },
        eventcontract.ListenerConfig{Priority: 30},
    )
    _ = dispatcher.AddListener(
        "e",
        func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
            order = append(order, 20)
            return nil
        },
        eventcontract.ListenerConfig{Priority: 20},
    )

    runtimeInstance := newEventDispatcherAdapterTestRuntime(t)

    _, err := dispatcher.Dispatch(runtimeInstance, NewEvent("e", nil, clockInstance.Now()))
    if nil != err {
        t.Fatalf("unexpected error: %v", err)
    }

    if 3 != len(order) {
        t.Fatalf("expected 3 calls, got %d", len(order))
    }
    if 30 != order[0] || 20 != order[1] || 10 != order[2] {
        t.Fatalf("unexpected order: %+v", order)
    }
}

func TestEventDispatcher_AddListener_PanicsOnInvalidInput(t *testing.T) {
    dispatcher, _ := testNewEventDispatcher()

    testhelper.AssertPanicsWithError(t, func() {
        _ = dispatcher.AddListener("", func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error { return nil }, eventcontract.ListenerConfig{})
    }, "event name is required to add a listener")

    testhelper.AssertPanicsWithError(t, func() {
        _ = dispatcher.AddListener("e", nil, eventcontract.ListenerConfig{})
    }, "event listener is required to add a listener")
}

func TestEventDispatcher_Dispatch_PanicsOnNilEvent(t *testing.T) {
    dispatcher, _ := testNewEventDispatcher()

    runtimeInstance := newEventDispatcherAdapterTestRuntime(t)

    testhelper.AssertPanicsWithError(
        t,
        func() {
            _, _ = dispatcher.Dispatch(runtimeInstance, nil)
        },
        "event may not be nil",
    )
}

type emptyNameEvent struct{}

func (instance *emptyNameEvent) Name() string {
    return ""
}

func (instance *emptyNameEvent) Payload() any {
    return nil
}

func (instance *emptyNameEvent) Timestamp() time.Time {
    return time.Now()
}

func (instance *emptyNameEvent) StopPropagation() {}

func (instance *emptyNameEvent) IsPropagationStopped() bool { return false }

func TestEventDispatcher_Dispatch_PanicsOnEmptyName(t *testing.T) {
    dispatcher, _ := testNewEventDispatcher()

    runtimeInstance := newEventDispatcherAdapterTestRuntime(t)

    testhelper.AssertPanicsWithError(
        t,
        func() {
            _, _ = dispatcher.Dispatch(runtimeInstance, &emptyNameEvent{})
        },
        "event name may not be empty",
    )
}

func TestEventDispatcher_DispatchName_PanicsOnEmptyName(t *testing.T) {
    dispatcher, _ := testNewEventDispatcher()

    runtimeInstance := newEventDispatcherAdapterTestRuntime(t)

    testhelper.AssertPanicsWithError(
        t,
        func() {
            _, _ = dispatcher.DispatchName(runtimeInstance, "", nil)
        },
        "event name may not be empty",
    )
}

func TestEventDispatcher_DispatchName_PayloadIsPreserved(t *testing.T) {
    dispatcher := NewEventDispatcher(EventDispatcherConfig{Clock: clock.NewSystemClock()})

    var receivedPayload any

    dispatcher.AddListener(
        "e",
        func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
            receivedPayload = eventValue.Payload()
            return nil
        },
        eventcontract.ListenerConfig{},
    )

    payload := map[string]any{"a": 1}

    runtimeInstance := newEventDispatcherAdapterTestRuntime(t)

    _, err := dispatcher.DispatchName(runtimeInstance, "e", payload)
    if nil != err {
        t.Fatalf("unexpected error: %v", err)
    }

    if nil == receivedPayload {
        t.Fatalf("expected payload")
    }
}

func TestEventDispatcher_StopPropagation_SkipsRemainingListeners(t *testing.T) {
    dispatcher, clockInstance := testNewEventDispatcher()

    calls := 0
    _ = dispatcher.AddListener(
        "e",
        func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
            calls++
            eventValue.StopPropagation()
            return nil
        },
        eventcontract.ListenerConfig{Priority: 100},
    )
    _ = dispatcher.AddListener(
        "e",
        func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
            calls++
            return nil
        },
        eventcontract.ListenerConfig{},
    )

    runtimeInstance := newEventDispatcherAdapterTestRuntime(t)

    _, err := dispatcher.Dispatch(runtimeInstance, NewEvent("e", nil, clockInstance.Now()))
    if nil != err {
        t.Fatalf("unexpected error: %v", err)
    }

    if 1 != calls {
        t.Fatalf("expected 1 call, got %d", calls)
    }
}

func TestEventDispatcher_StopBeforeRequiredListener_FailsClosed(t *testing.T) {
    dispatcher, clockInstance := testNewEventDispatcher()

    requiredRan := false

    _ = dispatcher.AddListener(
        "e",
        func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
            eventValue.StopPropagation()
            return nil
        },
        eventcontract.ListenerConfig{Priority: 100},
    )
    dispatcher.AddListener(
        "e",
        func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
            requiredRan = true
            return nil
        },
        eventcontract.ListenerConfig{Failure: eventcontract.ListenerFailureConfig{Required: true}},
    )

    runtimeInstance := newEventDispatcherAdapterTestRuntime(t)

    _, err := dispatcher.Dispatch(runtimeInstance, NewEvent("e", nil, clockInstance.Now()))
    if nil == err {
        t.Fatalf("expected a fail-closed error when propagation stopped before a required listener")
    }
    if true == requiredRan {
        t.Fatalf("the required listener must not have run")
    }
}

func TestEventDispatcher_MaySkipRequiredListeners_RestoresProceed(t *testing.T) {
    dispatcher, clockInstance := testNewEventDispatcher()

    dispatcher.AddListener(
        "e",
        func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
            eventValue.StopPropagation()
            return nil
        },
        eventcontract.ListenerConfig{Priority: 100, Failure: eventcontract.ListenerFailureConfig{MaySkipRequiredListeners: true}},
    )

    dispatcher.AddListener(
        "e",
        func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
            return nil
        },
        eventcontract.ListenerConfig{Failure: eventcontract.ListenerFailureConfig{Required: true}},
    )

    runtimeInstance := newEventDispatcherAdapterTestRuntime(t)

    _, err := dispatcher.Dispatch(runtimeInstance, NewEvent("e", nil, clockInstance.Now()))
    if nil != err {
        t.Fatalf("a stopping listener marked may-skip must not fail closed, got %v", err)
    }
}

func TestEventDispatcher_StopAfterRequiredListener_DoesNotFail(t *testing.T) {
    dispatcher, clockInstance := testNewEventDispatcher()

    dispatcher.AddListener(
        "e",
        func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
            return nil
        },
        eventcontract.ListenerConfig{Priority: 100, Failure: eventcontract.ListenerFailureConfig{Required: true}},
    )

    _ = dispatcher.AddListener(
        "e",
        func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
            eventValue.StopPropagation()
            return nil
        },
        eventcontract.ListenerConfig{Priority: 50},
    )

    runtimeInstance := newEventDispatcherAdapterTestRuntime(t)

    _, err := dispatcher.Dispatch(runtimeInstance, NewEvent("e", nil, clockInstance.Now()))
    if nil != err {
        t.Fatalf("stopping propagation after a required listener already ran must not fail, got %v", err)
    }
}

func TestEventDispatcher_ListenerError_IsWrappedWithContext(t *testing.T) {
    dispatcher, clockInstance := testNewEventDispatcher()

    expectedErr := errors.New("listener error")
    _ = dispatcher.AddListener(
        "e",
        func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
            return expectedErr
        },
        eventcontract.ListenerConfig{},
    )

    runtimeInstance := newEventDispatcherAdapterTestRuntime(t)

    _, err := dispatcher.Dispatch(runtimeInstance, NewEvent("e", nil, clockInstance.Now()))
    if nil == err {
        t.Fatalf("expected error")
    }

    exceptionValue, ok := err.(*exception.Error)
    if false == ok {
        t.Fatalf("expected *exception.Error, got %T", err)
    }

    if "event listener returned error" != exceptionValue.Message() {
        t.Fatalf("unexpected message: %q", exceptionValue.Message())
    }

    if nil == exceptionValue.Context() {
        t.Fatalf("expected context")
    }

    if "e" != exceptionValue.Context()["eventName"] {
        t.Fatalf("expected eventName in context")
    }
}

func TestEventDispatcher_TheWrapperInheritsTheAlreadyLoggedMarkOfTheListenerFailure(t *testing.T) {
    dispatcher, clockInstance := testNewEventDispatcher()

    _ = dispatcher.AddListener(
        "e",
        func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
            return exception.MarkLogged(exception.NewError("failed and already logged", nil, nil))
        },
        eventcontract.ListenerConfig{},
    )

    runtimeInstance := newEventDispatcherAdapterTestRuntime(t)

    _, err := dispatcher.Dispatch(runtimeInstance, NewEvent("e", nil, clockInstance.Now()))
    if nil == err {
        t.Fatalf("expected error")
    }

    if false == exception.IsAlreadyLogged(err) {
        t.Fatalf("expected the dispatch wrapper to inherit the mark of the failure it carries")
    }
}

func TestEventDispatcher_TheWrapperOfAnUnmarkedFailureStaysUnmarked(t *testing.T) {
    dispatcher, clockInstance := testNewEventDispatcher()

    _ = dispatcher.AddListener(
        "e",
        func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
            return errors.New("failed and never logged")
        },
        eventcontract.ListenerConfig{},
    )

    runtimeInstance := newEventDispatcherAdapterTestRuntime(t)

    _, err := dispatcher.Dispatch(runtimeInstance, NewEvent("e", nil, clockInstance.Now()))
    if nil == err {
        t.Fatalf("expected error")
    }

    if true == exception.IsAlreadyLogged(err) {
        t.Fatalf("expected the wrapper of an unmarked failure to stay unmarked")
    }
}

func TestEventDispatcher_ListenerPanic_IsConvertedToErrorWithContext(t *testing.T) {
    dispatcher, clockInstance := testNewEventDispatcher()
    _ = dispatcher.AddListener(
        "e",
        func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
            panic("boom")
        },
        eventcontract.ListenerConfig{},
    )

    runtimeInstance := newEventDispatcherAdapterTestRuntime(t)

    _, err := dispatcher.Dispatch(runtimeInstance, NewEvent("e", nil, clockInstance.Now()))
    if nil == err {
        t.Fatalf("expected error")
    }

    exceptionValue, ok := err.(*exception.Error)
    if false == ok {
        t.Fatalf("expected *exception.Error, got %T", err)
    }

    if "event listener panicked" != exceptionValue.Message() {
        t.Fatalf("unexpected message: %q", exceptionValue.Message())
    }

    if nil == exceptionValue.Context() {
        t.Fatalf("expected context")
    }

    if "e" != exceptionValue.Context()["eventName"] {
        t.Fatalf("expected eventName in context")
    }

    panicStackAny := exceptionValue.Context()["panicStack"]
    panicStack, ok := panicStackAny.(string)
    if false == ok {
        t.Fatalf("expected panicStack to be string, got %T", panicStackAny)
    }

    if "" == panicStack {
        t.Fatalf("expected panicStack in context")
    }
}

func TestEventDispatcher_ListenerPanicWithError_CarriesItAsCause(t *testing.T) {
    dispatcher, clockInstance := testNewEventDispatcher()

    rootCause := exception.NewError("redis dial failed", nil, nil)
    panicErr := exception.NewError(
        "cache write failed",
        map[string]any{"backend": "redis:6379"},
        rootCause,
    )

    _ = dispatcher.AddListener(
        "e",
        func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
            exception.Panic(panicErr)
            return nil
        },
        eventcontract.ListenerConfig{},
    )

    runtimeInstance := newEventDispatcherAdapterTestRuntime(t)

    _, err := dispatcher.Dispatch(runtimeInstance, NewEvent("e", nil, clockInstance.Now()))
    if nil == err {
        t.Fatalf("expected error")
    }

    if false == errors.Is(err, panicErr) {
        t.Fatalf("expected the panic error to travel as the cause of the returned wrapper")
    }

    if false == errors.Is(err, rootCause) {
        t.Fatalf("expected the panic error's own cause chain to stay reachable")
    }
}

func TestEventDispatcher_ListenerPanicWithTypedNilError_YieldsNoCause(t *testing.T) {
    dispatcher, clockInstance := testNewEventDispatcher()

    _ = dispatcher.AddListener(
        "e",
        func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
            var typedNil *exception.Error
            panic(typedNil)
        },
        eventcontract.ListenerConfig{},
    )

    runtimeInstance := newEventDispatcherAdapterTestRuntime(t)

    _, err := dispatcher.Dispatch(runtimeInstance, NewEvent("e", nil, clockInstance.Now()))
    if nil == err {
        t.Fatalf("expected error")
    }

    exceptionValue, ok := err.(*exception.Error)
    if false == ok {
        t.Fatalf("expected *exception.Error, got %T", err)
    }

    if "event listener panicked" != exceptionValue.Message() {
        t.Fatalf("unexpected message: %q", exceptionValue.Message())
    }

    if nil != exceptionValue.Unwrap() {
        t.Fatalf("expected no cause for a typed-nil panic value, got %v", exceptionValue.Unwrap())
    }
}

func TestEventDispatcher_AddSubscriber_HappyPathRegistersListeners(t *testing.T) {
    dispatcher, clockInstance := testNewEventDispatcher()

    calls := 0

    subscriber := &testSubscriber{
        events: map[string][]eventcontract.SubscribedEvent{
            "e": {
                NewSubscribedEvent(
                    func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
                        calls++
                        return nil
                    },
                    eventcontract.ListenerConfig{Priority: 10},
                ),
            },
        },
    }

    dispatcher.AddSubscriber(subscriber)

    runtimeInstance := newEventDispatcherAdapterTestRuntime(t)

    _, err := dispatcher.Dispatch(runtimeInstance, NewEvent("e", nil, clockInstance.Now()))
    if nil != err {
        t.Fatalf("unexpected error: %v", err)
    }

    if 1 != calls {
        t.Fatalf("expected 1 call, got %d", calls)
    }
}

func TestEventDispatcher_AddSubscriber_PanicsOnInvalidDefinitions(t *testing.T) {
    dispatcher, _ := testNewEventDispatcher()

    testhelper.AssertPanicsWithError(t, func() {
        dispatcher.AddSubscriber(nil)
    }, "event subscriber may not be nil")

    testhelper.AssertPanicsWithError(t, func() {
        dispatcher.AddSubscriber(&testSubscriber{events: nil})
    }, "subscribed events may not be nil")

    testhelper.AssertPanicsWithError(t, func() {
        dispatcher.AddSubscriber(
            &testSubscriber{
                events: map[string][]eventcontract.SubscribedEvent{
                    "": {
                        NewSubscribedEvent(func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error { return nil }, eventcontract.ListenerConfig{}),
                    },
                },
            },
        )
    }, "event name may not be empty")

    testhelper.AssertPanicsWithError(t, func() {
        dispatcher.AddSubscriber(
            &testSubscriber{
                events: map[string][]eventcontract.SubscribedEvent{
                    "e": nil,
                },
            },
        )
    }, "subscribed event list may not be nil")

    testhelper.AssertPanicsWithError(t, func() {
        dispatcher.AddSubscriber(
            &testSubscriber{
                events: map[string][]eventcontract.SubscribedEvent{
                    "e": {nil},
                },
            },
        )
    }, "subscribed event may not be nil")

    testhelper.AssertPanicsWithError(t, func() {
        dispatcher.AddSubscriber(
            &testSubscriber{
                events: map[string][]eventcontract.SubscribedEvent{
                    "e": {NewSubscribedEvent(nil, eventcontract.ListenerConfig{})},
                },
            },
        )
    }, "subscribed event listener is required")
}

func TestEventDispatcher_RemoveListener_RemovesListenerAndKeepsOthers(t *testing.T) {
    dispatcher, clockInstance := testNewEventDispatcher()

    invoked := make([]string, 0)

    listenerA := func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
        invoked = append(invoked, "a")
        return nil
    }

    listenerB := func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
        invoked = append(invoked, "b")
        return nil
    }
    listenerARegistration := dispatcher.AddListener(
        "e",
        listenerA,
        eventcontract.ListenerConfig{},
    )
    _ = dispatcher.AddListener(
        "e",
        listenerB,
        eventcontract.ListenerConfig{},
    )

    removed := dispatcher.RemoveListener(listenerARegistration)
    if false == removed {
        t.Fatalf("expected listener to be removed")
    }

    runtimeInstance := newEventDispatcherAdapterTestRuntime(t)

    _, err := dispatcher.Dispatch(runtimeInstance, NewEvent("e", nil, clockInstance.Now()))
    if nil != err {
        t.Fatalf("unexpected error: %v", err)
    }

    if 1 != len(invoked) {
        t.Fatalf("expected 1 listener invoked, got: %d", len(invoked))
    }

    if "b" != invoked[0] {
        t.Fatalf("expected remaining listener to be 'b', got: %s", invoked[0])
    }
}

func TestEventDispatcher_RemoveSubscriber_RemovesAllSubscriberListeners(t *testing.T) {
    dispatcher, clockInstance := testNewEventDispatcher()

    invoked := make([]string, 0)

    listenerA := func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
        invoked = append(invoked, "a")
        return nil
    }

    listenerB := func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
        invoked = append(invoked, "b")
        return nil
    }

    subscriber := &testSubscriber{
        events: map[string][]eventcontract.SubscribedEvent{
            "e": {
                NewSubscribedEvent(listenerA, eventcontract.ListenerConfig{}),
                NewSubscribedEvent(listenerB, eventcontract.ListenerConfig{}),
            },
        },
    }

    registration := dispatcher.AddSubscriber(subscriber)

    removedCount := dispatcher.RemoveSubscriber(registration)
    if 2 != removedCount {
        t.Fatalf("expected 2 removed listeners, got: %d", removedCount)
    }

    runtimeInstance := newEventDispatcherAdapterTestRuntime(t)

    _, err := dispatcher.Dispatch(runtimeInstance, NewEvent("e", nil, clockInstance.Now()))
    if nil != err {
        t.Fatalf("unexpected error: %v", err)
    }

    if 0 != len(invoked) {
        t.Fatalf("expected no listeners invoked, got: %d", len(invoked))
    }
}

func TestEventDispatcher_Dispatch_UsesListenerSnapshot(t *testing.T) {
    serviceContainer := container.NewContainer(container.ContainerConfig{})

    registerLoggerErr := serviceContainer.Register(
        logging.ServiceLogger,
        func(resolver containercontract.Resolver) (loggingcontract.Logger, error) {
            return logging.NewNopLogger(), nil
        },
        container.RegisterOptions{},
    )
    if nil != registerLoggerErr {
        t.Fatalf("unexpected register error: %v", registerLoggerErr)
    }

    scope := serviceContainer.NewScope()

    runtimeInstance := runtime.NewRun(
        context.Background(),
        scope,
)

    dispatcher := NewEventDispatcher(EventDispatcherConfig{Clock: clock.NewSystemClock()})

    started := make(chan struct{})
    startedOnce := sync.Once{}
    continueDispatch := make(chan struct{})

    firstListener := func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
        startedOnce.Do(func() {
            close(started)
        })
        <-continueDispatch

        return nil
    }

    var secondListenerCalled int32
    secondListener := func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
        atomic.AddInt32(&secondListenerCalled, 1)

        return nil
    }

    dispatcher.AddListener("test.event", firstListener, eventcontract.ListenerConfig{})

    dispatchDone := make(chan struct{})
    go func() {
        defer close(dispatchDone)

        _, dispatchErr := dispatcher.DispatchName(runtimeInstance, "test.event", nil)
        if nil != dispatchErr {
            t.Errorf("unexpected dispatch error: %v", dispatchErr)
        }
    }()

    <-started

    dispatcher.AddListener("test.event", secondListener, eventcontract.ListenerConfig{})

    close(continueDispatch)
    <-dispatchDone

    if 0 != atomic.LoadInt32(&secondListenerCalled) {
        t.Fatalf("expected listener added during dispatch to not be called in the same dispatch")
    }

    _, secondDispatchErr := dispatcher.DispatchName(runtimeInstance, "test.event", nil)
    if nil != secondDispatchErr {
        t.Fatalf("unexpected dispatch error: %v", secondDispatchErr)
    }

    if 1 != atomic.LoadInt32(&secondListenerCalled) {
        t.Fatalf("expected listener to be called in subsequent dispatch")
    }

    closeErr := scope.CloseWithContext(context.Background())
    if nil != closeErr {
        t.Fatalf("unexpected scope close error: %v", closeErr)
    }

    containerCloseErr := serviceContainer.CloseWithContext(context.Background())
    if nil != containerCloseErr {
        t.Fatalf("unexpected container close error: %v", containerCloseErr)
    }
}

type firstZeroSizeSubscriber struct{}

func (instance *firstZeroSizeSubscriber) SubscribedEvents() map[string][]eventcontract.SubscribedEvent {
    return map[string][]eventcontract.SubscribedEvent{
        "zero.size.first": {
            NewSubscribedEvent(
                func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
                    return nil
                },
                eventcontract.ListenerConfig{},
            ),
        },
    }
}

type secondZeroSizeSubscriber struct{}

func (instance *secondZeroSizeSubscriber) SubscribedEvents() map[string][]eventcontract.SubscribedEvent {
    return map[string][]eventcontract.SubscribedEvent{
        "zero.size.second": {
            NewSubscribedEvent(
                func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
                    return nil
                },
                eventcontract.ListenerConfig{},
            ),
        },
    }
}

func TestEventDispatcher_RemoveSubscriber_DistinctZeroSizeSubscribersKeepTheirOwnListeners(t *testing.T) {
    dispatcher, _ := testNewEventDispatcher()

    first := &firstZeroSizeSubscriber{}
    second := &secondZeroSizeSubscriber{}

    firstRegistration := dispatcher.AddSubscriber(first)
    dispatcher.AddSubscriber(second)

    removedCount := dispatcher.RemoveSubscriber(firstRegistration)
    if 1 != removedCount {
        t.Fatalf("expected 1 removed listener, got: %d", removedCount)
    }

    registeredEvents := dispatcher.RegisteredEvents()

    if true == testHasRegisteredEventWithListeners(registeredEvents, "zero.size.first") {
        t.Fatalf("expected the removed subscriber to lose its listener")
    }

    if false == testHasRegisteredEventWithListeners(registeredEvents, "zero.size.second") {
        t.Fatalf("expected the other zero size subscriber to keep its listener")
    }
}

func TestEventDispatcher_StoppingListenerThatAlsoFails_StillReportsTheSkippedRequiredListener(t *testing.T) {
    dispatcher, clockInstance := testNewEventDispatcher()

    requiredRan := false

    _ = dispatcher.AddListener(
        "e",
        func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
            eventValue.StopPropagation()

            return errors.New("the listener's own failure")
        },
        eventcontract.ListenerConfig{Priority: 100},
    )
    dispatcher.AddListener(
        "e",
        func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
            requiredRan = true

            return nil
        },
        eventcontract.ListenerConfig{Failure: eventcontract.ListenerFailureConfig{Required: true}},
    )

    runtimeInstance := newEventDispatcherAdapterTestRuntime(t)

    _, err := dispatcher.Dispatch(runtimeInstance, NewEvent("e", nil, clockInstance.Now()))

    if true == requiredRan {
        t.Fatalf("the required listener must not have run")
    }

    if _, ok := err.(*RequiredListenerSkippedError); false == ok {
        t.Fatalf("expected a RequiredListenerSkippedError, got: %T (%v)", err, err)
    }

    chain := ""
    for current := err; nil != current; current = errors.Unwrap(current) {
        chain = chain + current.Error() + "\n"
    }

    if false == strings.Contains(chain, "the listener's own failure") {
        t.Fatalf("expected the listener's failure in the refusal's cause chain, got %q", chain)
    }
}

func TestEventDispatcher_StoppingListenerThatAlsoFails_ReportsItsOwnFailureWhenNothingRequiredWasSkipped(t *testing.T) {
    dispatcher, clockInstance := testNewEventDispatcher()

    _ = dispatcher.AddListener(
        "e",
        func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
            eventValue.StopPropagation()

            return errors.New("the listener's own failure")
        },
        eventcontract.ListenerConfig{Priority: 100},
    )
    _ = dispatcher.AddListener(
        "e",
        func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
            return nil
        },
        eventcontract.ListenerConfig{},
    )

    runtimeInstance := newEventDispatcherAdapterTestRuntime(t)

    _, err := dispatcher.Dispatch(runtimeInstance, NewEvent("e", nil, clockInstance.Now()))
    if nil == err {
        t.Fatalf("expected the listener's own failure")
    }

    if _, ok := err.(*RequiredListenerSkippedError); true == ok {
        t.Fatalf("expected the listener's own failure, not a skipped-required-listener report")
    }
}

func TestEventDispatcher_EventThatArrivedStopped_RunsNoListener(t *testing.T) {
    dispatcher, clockInstance := testNewEventDispatcher()

    firstRan := false

    _ = dispatcher.AddListener(
        "e",
        func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
            firstRan = true

            return nil
        },
        eventcontract.ListenerConfig{Priority: 100},
    )

    runtimeInstance := newEventDispatcherAdapterTestRuntime(t)

    eventValue := NewEvent("e", nil, clockInstance.Now())
    eventValue.StopPropagation()

    _, err := dispatcher.Dispatch(runtimeInstance, eventValue)
    if nil != err {
        t.Fatalf("unexpected error: %v", err)
    }

    if true == firstRan {
        t.Fatalf("an event that arrived stopped must run no listener")
    }
}

func TestEventDispatcher_EventThatArrivedStopped_ReportsTheSkippedRequiredListener(t *testing.T) {
    dispatcher, clockInstance := testNewEventDispatcher()

    dispatcher.AddListener(
        "e",
        func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
            return nil
        },
        eventcontract.ListenerConfig{Failure: eventcontract.ListenerFailureConfig{Required: true}},
    )

    runtimeInstance := newEventDispatcherAdapterTestRuntime(t)

    eventValue := NewEvent("e", nil, clockInstance.Now())
    eventValue.StopPropagation()

    _, err := dispatcher.Dispatch(runtimeInstance, eventValue)

    if _, ok := err.(*RequiredListenerSkippedError); false == ok {
        t.Fatalf("expected a RequiredListenerSkippedError, got: %T (%v)", err, err)
    }
}

func TestEventDispatcher_TypedNilListenerError_ReadsAsTheSuccessItMeans(t *testing.T) {
    dispatcher, clockInstance := testNewEventDispatcher()

    secondRan := false

    _ = dispatcher.AddListener(
        "e",
        func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
            var typedNilErr *testTypedNilError

            return typedNilErr
        },
        eventcontract.ListenerConfig{Priority: 100},
    )
    _ = dispatcher.AddListener(
        "e",
        func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
            secondRan = true

            return nil
        },
        eventcontract.ListenerConfig{},
    )

    runtimeInstance := newEventDispatcherAdapterTestRuntime(t)

    _, err := dispatcher.Dispatch(runtimeInstance, NewEvent("e", nil, clockInstance.Now()))
    if nil != err {
        t.Fatalf("unexpected error: %v", err)
    }

    if false == secondRan {
        t.Fatalf("expected the dispatch to continue past a listener that reported success")
    }
}

type testTypedNilError struct {
}

func (instance *testTypedNilError) Error() string {
    return "typed nil"
}

func TestEventDispatcher_ListenerError_TravelsUnmarkedWithItsCause(t *testing.T) {
    dispatcher, clockInstance := testNewEventDispatcher()

    listenerErr := errors.New("the database is down")

    _ = dispatcher.AddListener(
        "e",
        func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
            return listenerErr
        },
        eventcontract.ListenerConfig{},
    )

    runtimeInstance := newEventDispatcherAdapterTestRuntime(t)

    _, err := dispatcher.Dispatch(runtimeInstance, NewEvent("e", nil, clockInstance.Now()))
    if nil == err {
        t.Fatalf("expected the listener failure")
    }

    exceptionErr, ok := err.(*exception.Error)
    if false == ok {
        t.Fatalf("expected an exception error, got: %T", err)
    }

    if true == exceptionErr.AlreadyLogged() {
        t.Fatalf("the listener failure must reach the caller's logging unmarked")
    }

    if false == errors.Is(err, listenerErr) {
        t.Fatalf("the listener's own error must survive as the cause")
    }
}

func TestEventDispatcher_RegisteredEvents_ReportsTheRequiredListenerMarks(t *testing.T) {
    dispatcher, _ := testNewEventDispatcher()

    dispatcher.AddListener(
        "e",
        func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
            return nil
        },
        eventcontract.ListenerConfig{Failure: eventcontract.ListenerFailureConfig{Required: true}},
    )

    registeredEvents := dispatcher.RegisteredEvents()
    if 1 != len(registeredEvents) {
        t.Fatalf("expected 1 registered event, got: %d", len(registeredEvents))
    }

    if 1 != len(registeredEvents[0].Listeners) {
        t.Fatalf("expected 1 registered listener, got: %d", len(registeredEvents[0].Listeners))
    }

    if false == registeredEvents[0].Listeners[0].Config.Failure.Required {
        t.Fatalf("expected the required mark to be reported")
    }

    if true == registeredEvents[0].Listeners[0].Config.Failure.MaySkipRequiredListeners {
        t.Fatalf("expected the may-skip mark to be absent")
    }
}

func TestEventDispatcher_AddSubscriber_SecondRegistrationOfTheSameIdentityIsItsOwnInstallation(t *testing.T) {
    dispatcher, _ := testNewEventDispatcher()

    firstRegistration := dispatcher.AddSubscriber(&firstZeroSizeSubscriber{})
    secondRegistration := dispatcher.AddSubscriber(&firstZeroSizeSubscriber{})

    if firstRegistration.SubscriberId == secondRegistration.SubscriberId {
        t.Fatalf("expected two installations of one zero size type to receive distinct ids, got %d twice", firstRegistration.SubscriberId)
    }

    registeredEvents := dispatcher.RegisteredEvents()
    if 1 != len(registeredEvents) || 2 != len(registeredEvents[0].Listeners) {
        t.Fatalf("expected both installations to be live, got %#v", registeredEvents)
    }

    removedCount := dispatcher.RemoveSubscriber(firstRegistration)
    if 1 != removedCount {
        t.Fatalf("expected 1 removed listener, got: %d", removedCount)
    }

    registeredEvents = dispatcher.RegisteredEvents()
    if false == testHasRegisteredEventWithListeners(registeredEvents, "zero.size.first") {
        t.Fatalf("expected the second installation to keep its listener after the first was removed")
    }
}

func TestEventDispatcher_AddSubscriber_RegistersNothingWhenALaterEventIsMalformed(t *testing.T) {
    dispatcher, _ := testNewEventDispatcher()

    subscriber := &testSubscriber{
        events: map[string][]eventcontract.SubscribedEvent{
            "a.event": {
                NewSubscribedEvent(
                    func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
                        return nil
                    },
                    eventcontract.ListenerConfig{},
                ),
            },
            "b.event": nil,
        },
    }

    testhelper.AssertPanicsWithError(
        t,
        func() {
            dispatcher.AddSubscriber(subscriber)
        },
        "subscribed event list may not be nil",
    )

    if 0 != len(dispatcher.RegisteredEvents()) {
        t.Fatalf("a refused subscriber must leave no listener registered")
    }
}

func TestEventDispatcher_AddSubscriber_RefusesAnEmptySubscribedEventList(t *testing.T) {
    dispatcher, _ := testNewEventDispatcher()

    subscriber := &testSubscriber{
        events: map[string][]eventcontract.SubscribedEvent{
            "a.event": {},
        },
    }

    testhelper.AssertPanicsWithError(
        t,
        func() {
            dispatcher.AddSubscriber(subscriber)
        },
        "subscribed event list may not be empty",
    )
}

func TestEventDispatcher_AddSubscriber_RefusesASubscriberWithNoSubscribedEvents(t *testing.T) {
    dispatcher, _ := testNewEventDispatcher()

    subscriber := &testSubscriber{
        events: map[string][]eventcontract.SubscribedEvent{},
    }

    testhelper.AssertPanicsWithError(
        t,
        func() {
            dispatcher.AddSubscriber(subscriber)
        },
        "event subscriber declares no subscribed events",
    )
}

func TestEventDispatcher_AddSubscriber_RefusesATypedNilSubscriber(t *testing.T) {
    dispatcher, _ := testNewEventDispatcher()

    var subscriber *testSubscriber

    testhelper.AssertPanicsWithError(
        t,
        func() {
            dispatcher.AddSubscriber(subscriber)
        },
        "event subscriber may not be nil",
    )
}

func TestEventDispatcher_RemoveSubscriber_AnUnknownRegistrationRemovesNothing(t *testing.T) {
    dispatcher, _ := testNewEventDispatcher()

    if 0 != dispatcher.RemoveSubscriber(eventcontract.SubscriberRegistration{}) {
        t.Fatalf("expected the zero registration to remove nothing")
    }

    registration := dispatcher.AddSubscriber(&firstZeroSizeSubscriber{})

    if 1 != dispatcher.RemoveSubscriber(registration) {
        t.Fatalf("expected the first removal to remove the listener")
    }

    if 0 != dispatcher.RemoveSubscriber(registration) {
        t.Fatalf("expected the second removal of one registration to remove nothing")
    }
}

func TestEventDispatcher_Dispatch_RefusesATypedNilEvent(t *testing.T) {
    dispatcher, _ := testNewEventDispatcher()

    runtimeInstance := newEventDispatcherAdapterTestRuntime(t)

    var eventValue *Event

    testhelper.AssertPanicsWithError(
        t,
        func() {
            _, _ = dispatcher.Dispatch(runtimeInstance, eventValue)
        },
        "event may not be nil",
    )
}

func TestNewEventDispatcher_RefusesATypedNilClock(t *testing.T) {
    var clockInstance *testTypedNilClock

    testhelper.AssertPanicsWithError(
        t,
        func() {
            _ = NewEventDispatcher(EventDispatcherConfig{Clock: clockInstance})
        },
        "event dispatcher clock is a typed nil",
    )
}

type testTypedNilClock struct {
}

func (instance *testTypedNilClock) Now() time.Time {
    return time.Time{}
}

func (instance *testTypedNilClock) NewTicker(interval time.Duration) clockcontract.Ticker {
    return nil
}

func (instance *testTypedNilClock) NewTimer(duration time.Duration) clockcontract.Timer {
    return clock.NewSystemClock().NewTimer(duration)
}

func TestEventDispatcher_ListenerExit_TravelsToTheProcessBoundary(t *testing.T) {
    dispatcher, clockInstance := testNewEventDispatcher()

    _ = dispatcher.AddListener(
        "e",
        func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
            exception.Exit(
                exception.NewExitError(
                    7,
                    exception.NewError("the command is done", nil, nil),
                ),
            )

            return nil
        },
        eventcontract.ListenerConfig{},
    )

    runtimeInstance := newEventDispatcherAdapterTestRuntime(t)

    recoveredValue := func() (recoveredValue any) {
        defer func() {
            recoveredValue = recover()
        }()

        _, _ = dispatcher.Dispatch(runtimeInstance, NewEvent("e", nil, clockInstance.Now()))

        return nil
    }()

    exitErr, ok := recoveredValue.(*exception.ExitError)
    if false == ok {
        t.Fatalf("expected the exit to reach the process boundary, got: %T (%v)", recoveredValue, recoveredValue)
    }

    if 7 != exitErr.ExitCode() {
        t.Fatalf("expected exit code 7, got: %d", exitErr.ExitCode())
    }
}

func TestEventDispatcher_AnExitFromATaggedListenerFilesTheFailuresCollectedSoFar(t *testing.T) {
    for _, testCase := range []struct {
        name            string
        firstLogged     bool
        expectedRecords []string
    }{
        {name: "an unfiled failure", firstLogged: false, expectedRecords: []string{"event listener returned error"}},
        {name: "a failure its producer filed", firstLogged: true, expectedRecords: []string{}},
    } {
        t.Run(testCase.name, func(t *testing.T) {
            dispatcher, clockInstance := testNewEventDispatcher()

            firstFailure := exception.NewError("the first failure", nil, nil)
            if true == testCase.firstLogged {
                _ = exception.MarkLogged(firstFailure)
            }

            behindRan := false

            dispatcher.DeclareEvent("e", eventcontract.EventConfig{TagsToRunAfterFailure: []string{"cleanup"}})
            dispatcher.AddListener("e", func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
                return firstFailure
            }, eventcontract.ListenerConfig{Priority: 30})
            dispatcher.AddListener("e", func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
                exception.Exit(exception.NewExitError(3, exception.NewError("the command is done", nil, nil)))

                return nil
            }, eventcontract.ListenerConfig{Priority: 20, Tags: []string{"cleanup"}})
            dispatcher.AddListener("e", func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
                behindRan = true

                return nil
            }, eventcontract.ListenerConfig{Priority: 10, Tags: []string{"cleanup"}})

            logger := &testRecordingLogger{}
            runtimeInstance := testRuntimeWithLogger(t, logger)

            recoveredValue := func() (recoveredValue any) {
                defer func() {
                    recoveredValue = recover()
                }()

                _, _ = dispatcher.Dispatch(runtimeInstance, NewEvent("e", nil, clockInstance.Now()))

                return nil
            }()

            exitErr, isExit := recoveredValue.(*exception.ExitError)
            if false == isExit || 3 != exitErr.ExitCode() {
                t.Fatalf("expected the exit to pass through, got %T (%v)", recoveredValue, recoveredValue)
            }

            if true == behindRan {
                t.Fatalf("expected the tagged listener behind the exit not to run")
            }

            if strings.Join(testCase.expectedRecords, ",") != strings.Join(logger.errorRecords, ",") {
                t.Fatalf("expected the records %v, got %v", testCase.expectedRecords, logger.errorRecords)
            }
        })
    }
}

func TestEventDispatcher_APanicFromATaggedListenerJoinsTheAnswerAndThePassGoesOn(t *testing.T) {
    dispatcher, clockInstance := testNewEventDispatcher()

    firstFailure := errors.New("the first failure")
    behindRan := false

    dispatcher.DeclareEvent("e", eventcontract.EventConfig{TagsToRunAfterFailure: []string{"cleanup"}})
    dispatcher.AddListener("e", func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
        return firstFailure
    }, eventcontract.ListenerConfig{Priority: 30})
    dispatcher.AddListener("e", func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
        panic("the cleanup broke")
    }, eventcontract.ListenerConfig{Priority: 20, Tags: []string{"cleanup"}})
    dispatcher.AddListener("e", func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
        behindRan = true

        return nil
    }, eventcontract.ListenerConfig{Priority: 10, Tags: []string{"cleanup"}})

    logger := &testRecordingLogger{}

    _, err := dispatcher.Dispatch(testRuntimeWithLogger(t, logger), NewEvent("e", nil, clockInstance.Now()))

    if false == behindRan {
        t.Fatalf("expected the tagged listener behind the panic to run")
    }

    joined, isJoined := err.(interface{ Unwrap() []error })
    if false == isJoined || 2 != len(joined.Unwrap()) || false == errors.Is(joined.Unwrap()[0], firstFailure) {
        t.Fatalf("expected the first failure and the panic joined, got %v", err)
    }

    var panicErr *exception.Error
    if false == errors.As(joined.Unwrap()[1], &panicErr) || "event listener panicked" != panicErr.Message() {
        t.Fatalf("expected the panic as the second failure, got %v", joined.Unwrap()[1])
    }

    if "event listener panicked" != strings.Join(logger.errorRecords, ",") {
        t.Fatalf("expected the panic filed once, got %v", logger.errorRecords)
    }
}

func TestEventDispatcher_ListenerPanic_IsNotLoggedTwiceWhenTheValueReportsItselfLogged(t *testing.T) {
    dispatcher, clockInstance := testNewEventDispatcher()

    _ = dispatcher.AddListener(
        "e",
        func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
            panicErr := exception.NewError("already reported by its author", nil, nil)
            _ = exception.MarkLogged(panicErr)

            exception.Panic(panicErr)

            return nil
        },
        eventcontract.ListenerConfig{},
    )

    logger := &testRecordingLogger{}
    runtimeInstance := testRuntimeWithLogger(t, logger)

    _, err := dispatcher.Dispatch(runtimeInstance, NewEvent("e", nil, clockInstance.Now()))
    if nil == err {
        t.Fatalf("expected the panic to travel as an error")
    }

    if 0 != len(logger.errorRecords) {
        t.Fatalf("expected no second record, got: %v", logger.errorRecords)
    }
}

func TestEventDispatcher_ListenerPanic_IsNotLoggedTwiceWhenTheMarkIsOneLinkDown(t *testing.T) {
    dispatcher, clockInstance := testNewEventDispatcher()

    _ = dispatcher.AddListener(
        "e",
        func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
            panicErr := exception.NewError("already reported by its author", nil, nil)
            _ = exception.MarkLogged(panicErr)

            panic(errors.Join(panicErr))
        },
        eventcontract.ListenerConfig{},
    )

    logger := &testRecordingLogger{}
    runtimeInstance := testRuntimeWithLogger(t, logger)

    _, err := dispatcher.Dispatch(runtimeInstance, NewEvent("e", nil, clockInstance.Now()))
    if nil == err {
        t.Fatalf("expected the panic to travel as an error")
    }

    if 0 != len(logger.errorRecords) {
        t.Fatalf("expected no second record, got: %v", logger.errorRecords)
    }
}

func TestEventDispatcher_ListenerPanic_IsLoggedWhenNobodyReportedIt(t *testing.T) {
    dispatcher, clockInstance := testNewEventDispatcher()

    _ = dispatcher.AddListener(
        "e",
        func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
            panic("nobody reported this")
        },
        eventcontract.ListenerConfig{},
    )

    logger := &testRecordingLogger{}
    runtimeInstance := testRuntimeWithLogger(t, logger)

    _, err := dispatcher.Dispatch(runtimeInstance, NewEvent("e", nil, clockInstance.Now()))
    if nil == err {
        t.Fatalf("expected the panic to travel as an error")
    }

    if 1 != len(logger.errorRecords) {
        t.Fatalf("expected exactly one record, got: %d", len(logger.errorRecords))
    }
}

func testRuntimeWithLogger(t *testing.T, logger loggingcontract.Logger) containercontract.Runtime {
    serviceContainer := container.NewContainer(container.ContainerConfig{})
    scope := serviceContainer.NewScope()

    err := serviceContainer.Register(
        logging.ServiceLogger,
        func(resolver containercontract.Resolver) (loggingcontract.Logger, error) {
            return logger, nil
        },
        container.RegisterOptions{},
    )
    if nil != err {
        t.Fatalf("unexpected error: %v", err)
    }

    return runtime.NewRun(context.Background(), scope)
}

type testRecordingLogger struct {
    errorRecords []string
}

func (instance *testRecordingLogger) Emergency(message string, context loggingcontract.Context) {
}

func (instance *testRecordingLogger) Enabled(level loggingcontract.Level) bool {
    return true
}

func (instance *testRecordingLogger) CauseChainDepth() int {
    return 8
}

func (instance *testRecordingLogger) Alert(message string, context loggingcontract.Context) {
}

func (instance *testRecordingLogger) Critical(message string, context loggingcontract.Context) {
}

func (instance *testRecordingLogger) Error(message string, context loggingcontract.Context) {
    instance.errorRecords = append(instance.errorRecords, message)
}

func (instance *testRecordingLogger) Warning(message string, context loggingcontract.Context) {
}

func (instance *testRecordingLogger) Notice(message string, context loggingcontract.Context) {
}

func (instance *testRecordingLogger) Info(message string, context loggingcontract.Context) {
}

func (instance *testRecordingLogger) Debug(message string, context loggingcontract.Context) {
}

/* logging.LogError writes a melody error through Log at its own level, so an error-level Log counts as one through Error */
func (instance *testRecordingLogger) Log(level loggingcontract.Level, message string, context loggingcontract.Context) {
    if loggingcontract.LevelError == level {
        instance.errorRecords = append(instance.errorRecords, message)
    }
}

func (instance *testRecordingLogger) CloseWithContext(closeContext context.Context) error {
    return nil
}

func (instance *testRecordingLogger) Closed() bool {
    return false
}

type testPanickingPropagationEvent struct {
    panicValue any
}

func (instance *testPanickingPropagationEvent) Name() string {
    return "e"
}

func (instance *testPanickingPropagationEvent) Payload() any {
    return nil
}

func (instance *testPanickingPropagationEvent) Timestamp() time.Time {
    return time.Time{}
}

func (instance *testPanickingPropagationEvent) StopPropagation() {
}

func (instance *testPanickingPropagationEvent) IsPropagationStopped() bool {
    panic(instance.panicValue)
}

func TestEventDispatcher_DispatchPanic_IsDescribedWithTheEventAndTheStack(t *testing.T) {
    dispatcher, _ := testNewEventDispatcher()

    runtimeInstance := newEventDispatcherAdapterTestRuntime(t)

    eventValue := &testPanickingPropagationEvent{panicValue: "propagation probe exploded"}

    recoveredValue := func() (recovered any) {
        defer func() {
            recovered = recover()
        }()

        _, _ = dispatcher.Dispatch(runtimeInstance, eventValue)

        return nil
    }()

    if nil == recoveredValue {
        t.Fatalf("expected the dispatch panic to travel to the caller")
    }

    exceptionValue, isException := recoveredValue.(*exception.Error)
    if false == isException {
        t.Fatalf("expected the panic to be described by a melody error, got %T (%v)", recoveredValue, recoveredValue)
    }

    if "event dispatch panicked" != exceptionValue.Message() {
        t.Fatalf("unexpected message: %q", exceptionValue.Message())
    }

    context := exceptionValue.Context()

    if "e" != context["eventName"] {
        t.Fatalf("expected the event name in the context, got %v", context["eventName"])
    }
    if "*event.testPanickingPropagationEvent" != context["eventType"] {
        t.Fatalf("expected the event type in the context, got %v", context["eventType"])
    }
    if "propagation probe exploded" != context["recoveredValue"] {
        t.Fatalf("expected the recovered value in the context, got %v", context["recoveredValue"])
    }

    panicStack, isString := context["panicStack"].(string)
    if false == isString || "" == panicStack {
        t.Fatalf("expected a panic stack in the context, got %v", context["panicStack"])
    }
}

func TestEventDispatcher_RemoveListener_RefusesAnUnusableRegistration(t *testing.T) {
    dispatcher, _ := testNewEventDispatcher()

    registration := dispatcher.AddListener(
        "e",
        func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
            return nil
        },
        eventcontract.ListenerConfig{},
    )

    testhelper.AssertPanicsWithError(
        t,
        func() {
            _ = dispatcher.RemoveListener(
                eventcontract.ListenerRegistration{EventName: "", ListenerId: registration.ListenerId},
            )
        },
        "event name is required to remove a listener",
    )

    testhelper.AssertPanicsWithError(
        t,
        func() {
            _ = dispatcher.RemoveListener(
                eventcontract.ListenerRegistration{EventName: "e", ListenerId: 0},
            )
        },
        "event listener id is required to remove a listener",
    )
}

func TestEventDispatcher_RemoveListener_ScrubsOnlyTheRemovedEntryFromTheSubscriberRecord(t *testing.T) {
    dispatcher, _ := testNewEventDispatcher()

    subscriber := &testTwoEventSubscriber{}

    subscriberRegistrationValue := dispatcher.AddSubscriber(subscriber)

    dispatcher.subscribers.mutex.RLock()
    registrations := append([]subscriberRegistration(nil), dispatcher.subscribers.registrations[subscriberRegistrationValue.SubscriberId]...)
    dispatcher.subscribers.mutex.RUnlock()

    if 2 != len(registrations) {
        t.Fatalf("expected the subscriber to hold two registrations, got %d", len(registrations))
    }

    removed := dispatcher.RemoveListener(
        eventcontract.ListenerRegistration{
            EventName:  registrations[0].eventName,
            ListenerId: registrations[0].listenerId,
        },
    )
    if false == removed {
        t.Fatalf("expected the listener to be removed")
    }

    dispatcher.subscribers.mutex.RLock()
    remaining := append([]subscriberRegistration(nil), dispatcher.subscribers.registrations[subscriberRegistrationValue.SubscriberId]...)
    dispatcher.subscribers.mutex.RUnlock()

    if 1 != len(remaining) {
        t.Fatalf("expected exactly the removed entry to be scrubbed, got %d remaining", len(remaining))
    }
    if registrations[1].listenerId != remaining[0].listenerId {
        t.Fatalf("expected the surviving entry to be the one not removed, got %d", remaining[0].listenerId)
    }

    removed = dispatcher.RemoveListener(
        eventcontract.ListenerRegistration{
            EventName:  remaining[0].eventName,
            ListenerId: remaining[0].listenerId,
        },
    )
    if false == removed {
        t.Fatalf("expected the last listener to be removed")
    }

    dispatcher.subscribers.mutex.RLock()
    _, keyExists := dispatcher.subscribers.registrations[subscriberRegistrationValue.SubscriberId]
    dispatcher.subscribers.mutex.RUnlock()

    if true == keyExists {
        t.Fatalf("expected the subscriber key to be dropped once its last registration went")
    }

    dispatcher.AddSubscriber(subscriber)
}

func TestEventDispatcher_AddSubscriber_ASubscriberThatIsNotAPointerInstalls(t *testing.T) {
    dispatcher, _ := testNewEventDispatcher()

    registration := dispatcher.AddSubscriber(testValueSubscriber{})
    if 0 == registration.SubscriberId {
        t.Fatalf("expected a value subscriber to receive a registration")
    }

    if 1 != dispatcher.RemoveSubscriber(registration) {
        t.Fatalf("expected the value subscriber's listener to be removed through its registration")
    }
}

func TestEventDispatcher_AFailingListenerAheadOfARequiredListenerIsRefused(t *testing.T) {
    dispatcher, clockInstance := testNewEventDispatcher()

    listenerFailure := errors.New("the listener's own failure")
    requiredRan := false
    behindRan := false

    dispatcher.AddListener(
        "e",
        func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
            return listenerFailure
        },
        eventcontract.ListenerConfig{Priority: 100},
    )
    dispatcher.AddListener(
        "e",
        func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
            behindRan = true

            return nil
        },
        eventcontract.ListenerConfig{Priority: 50},
    )
    dispatcher.AddListener(
        "e",
        func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
            requiredRan = true

            return nil
        },
        eventcontract.ListenerConfig{Failure: eventcontract.ListenerFailureConfig{Required: true}},
    )

    _, err := dispatcher.Dispatch(newEventDispatcherAdapterTestRuntime(t), NewEvent("e", nil, clockInstance.Now()))

    if true == behindRan || true == requiredRan {
        t.Fatalf("expected no listener behind the failing one to run")
    }

    if _, ok := err.(*RequiredListenerSkippedError); false == ok {
        t.Fatalf("expected a RequiredListenerSkippedError, got: %T (%v)", err, err)
    }

    if false == errors.Is(err, listenerFailure) {
        t.Fatalf("expected the listener's failure to travel as the cause, got: %v", err)
    }

    var exceptionErr *exception.Error
    if false == errors.As(err, &exceptionErr) {
        t.Fatalf("expected an exception error in the chain, got: %T", err)
    }

    stoppedByListener, _ := exceptionErr.Context()["stoppedByListener"].(string)
    if false == strings.Contains(stoppedByListener, "AFailingListenerAheadOfARequiredListenerIsRefused") {
        t.Fatalf("expected the refusal to name the failing listener, got %q", stoppedByListener)
    }
}

func TestEventDispatcher_FailingListenerWithMaySkip_StillReportsTheSkippedRequiredListener(t *testing.T) {
    dispatcher, clockInstance := testNewEventDispatcher()

    listenerFailure := errors.New("the listener's own failure")

    dispatcher.AddListener(
        "e",
        func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
            eventValue.StopPropagation()

            return listenerFailure
        },
        eventcontract.ListenerConfig{Priority: 100, Failure: eventcontract.ListenerFailureConfig{MaySkipRequiredListeners: true}},
    )

    dispatcher.AddListener(
        "e",
        func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
            return nil
        },
        eventcontract.ListenerConfig{Failure: eventcontract.ListenerFailureConfig{Required: true}},
    )

    runtimeInstance := newEventDispatcherAdapterTestRuntime(t)

    _, err := dispatcher.Dispatch(runtimeInstance, NewEvent("e", nil, clockInstance.Now()))

    if _, ok := err.(*RequiredListenerSkippedError); false == ok {
        t.Fatalf("expected the skipped required listener to be reported for a failing listener marked may-skip, got: %v", err)
    }

    if false == errors.Is(err, listenerFailure) {
        t.Fatalf("expected the listener's own failure to travel as the cause, got: %v", err)
    }
}

func TestEventDispatcher_FailingListenerAfterTheRequiredListenerRan_ReportsItsOwnFailure(t *testing.T) {
    dispatcher, clockInstance := testNewEventDispatcher()

    listenerFailure := errors.New("the listener's own failure")
    requiredRan := false

    dispatcher.AddListener(
        "e",
        func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
            requiredRan = true

            return nil
        },
        eventcontract.ListenerConfig{Priority: 100, Failure: eventcontract.ListenerFailureConfig{Required: true}},
    )

    _ = dispatcher.AddListener(
        "e",
        func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
            return listenerFailure
        },
        eventcontract.ListenerConfig{},
    )

    runtimeInstance := newEventDispatcherAdapterTestRuntime(t)

    _, err := dispatcher.Dispatch(runtimeInstance, NewEvent("e", nil, clockInstance.Now()))

    if false == requiredRan {
        t.Fatalf("expected the required listener to have run before the failing one")
    }

    if _, ok := err.(*RequiredListenerSkippedError); true == ok {
        t.Fatalf("nothing required was skipped, the dispatch must report the listener's own failure, got: %v", err)
    }

    if false == errors.Is(err, listenerFailure) {
        t.Fatalf("expected the listener's own failure, got: %v", err)
    }
}

func TestEventDispatcher_ConcurrentSubscriberRegistrationStaysAtomic(t *testing.T) {
    for round := 0; 100 > round; round++ {
        dispatcher, clockInstance := testNewEventDispatcher()

        calls := 0

        subscriber := &testSubscriber{
            events: map[string][]eventcontract.SubscribedEvent{
                "e": {
                    NewSubscribedEvent(
                        func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
                            calls++
                            return nil
                        },
                        eventcontract.ListenerConfig{Priority: 10},
                    ),
                },
            },
        }

        registrationIdSet := make(map[uint64]struct{})

        var panicMutex sync.Mutex
        var registrations sync.WaitGroup

        start := make(chan struct{})

        for attempt := 0; 4 > attempt; attempt++ {
            registrations.Add(1)

            go func() {
                defer registrations.Done()
                <-start

                registration := dispatcher.AddSubscriber(subscriber)

                panicMutex.Lock()
                registrationIdSet[registration.SubscriberId] = struct{}{}
                panicMutex.Unlock()
            }()
        }

        close(start)
        registrations.Wait()

        if 4 != len(registrationIdSet) {
            t.Fatalf("round %d: expected four distinct registration ids, got %d", round, len(registrationIdSet))
        }

        runtimeInstance := newEventDispatcherAdapterTestRuntime(t)

        _, err := dispatcher.Dispatch(runtimeInstance, NewEvent("e", nil, clockInstance.Now()))
        if nil != err {
            t.Fatalf("round %d: unexpected error: %v", round, err)
        }

        if 4 != calls {
            t.Fatalf("round %d: expected one whole installation per call, got %d calls", round, calls)
        }
    }
}

/* answers against a threshold like a configured journal, so a dispatch gating on the wrong level fails */
type debugGateLogger struct {
    debugMessages []string
    debugContexts []loggingcontract.Context
    minLevel      loggingcontract.Level
}

func debugGateLevelPriority(level loggingcontract.Level) int {
    switch level {
    case loggingcontract.LevelDebug:
        return 0
    case loggingcontract.LevelInfo:
        return 1
    case loggingcontract.LevelWarning:
        return 2
    case loggingcontract.LevelError:
        return 3
    case loggingcontract.LevelEmergency:
        return 4
    }

    return 0
}

func (instance *debugGateLogger) Log(level loggingcontract.Level, message string, context loggingcontract.Context) {
}

func (instance *debugGateLogger) Debug(message string, context loggingcontract.Context) {
    instance.debugMessages = append(instance.debugMessages, message)
    instance.debugContexts = append(instance.debugContexts, context)
}

func (instance *debugGateLogger) Info(message string, context loggingcontract.Context) {}

func (instance *debugGateLogger) Warning(message string, context loggingcontract.Context) {}

func (instance *debugGateLogger) Error(message string, context loggingcontract.Context) {}

func (instance *debugGateLogger) Emergency(message string, context loggingcontract.Context) {}

func (instance *debugGateLogger) CauseChainDepth() int {
    return 8
}

func (instance *debugGateLogger) Enabled(level loggingcontract.Level) bool {
    return debugGateLevelPriority(level) >= debugGateLevelPriority(instance.minLevel)
}

var _ loggingcontract.Logger = (*debugGateLogger)(nil)

func TestEventDispatcher_DoesNotBuildDebugRecordsTheJournalWouldDiscard(t *testing.T) {
    for _, testCase := range []struct {
        name            string
        minLevel        loggingcontract.Level
        expectedRecords int
    }{
        {"the journal discards debug", loggingcontract.LevelError, 0},
        {"the journal keeps debug", loggingcontract.LevelDebug, 3},
    } {
        t.Run(testCase.name, func(t *testing.T) {
            logger := &debugGateLogger{minLevel: testCase.minLevel}

            dispatcher := NewEventDispatcher(EventDispatcherConfig{Clock: clock.NewSystemClock()})

            _ = dispatcher.AddListener(
                "gate.event",
                func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
                    return nil
                },
                eventcontract.ListenerConfig{Priority: 100},
            )

            _, dispatchErr := dispatcher.DispatchName(testRuntimeWithLogger(t, logger), "gate.event", nil)
            if nil != dispatchErr {
                t.Fatalf("unexpected error: %v", dispatchErr)
            }

            if testCase.expectedRecords != len(logger.debugMessages) {
                t.Fatalf(
                    "expected %d debug records under a %q journal, got %d: %v",
                    testCase.expectedRecords,
                    testCase.minLevel,
                    len(logger.debugMessages),
                    logger.debugMessages,
                )
            }
        })
    }
}

func TestEventDispatcher_TheAfterFailurePassWritesAStartedRecordPerTaggedListener(t *testing.T) {
    logger := &debugGateLogger{minLevel: loggingcontract.LevelDebug}

    dispatcher := NewEventDispatcher(EventDispatcherConfig{Clock: clock.NewSystemClock()})

    dispatcher.DeclareEvent("e", eventcontract.EventConfig{TagsToRunAfterFailure: []string{"cleanup"}})
    dispatcher.AddListener("e", func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
        return errors.New("failure")
    }, eventcontract.ListenerConfig{Priority: 30, Name: "failing"})
    dispatcher.AddListener("e", func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
        return nil
    }, eventcontract.ListenerConfig{Priority: 20, Name: "skipped"})
    dispatcher.AddListener("e", func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
        return nil
    }, eventcontract.ListenerConfig{Priority: 10, Name: "cleanup", Tags: []string{"cleanup"}})

    _, _ = dispatcher.DispatchName(testRuntimeWithLogger(t, logger), "e", nil)

    startedNames := make([]string, 0)
    for index, message := range logger.debugMessages {
        if "event listener started" != message {
            continue
        }

        afterFailure, _ := logger.debugContexts[index]["afterFailure"].(bool)
        startedNames = append(startedNames, fmt.Sprintf("%v:%t", logger.debugContexts[index]["listenerName"], afterFailure))
    }

    if "failing:false,cleanup:true" != strings.Join(startedNames, ",") {
        t.Fatalf("expected a started record for the failing listener and the tagged one after it, got %v", startedNames)
    }
}

func TestEventDispatcher_DebugRecordNamesTheListenerItIsAbout(t *testing.T) {
    logger := &debugGateLogger{minLevel: loggingcontract.LevelDebug}

    dispatcher := NewEventDispatcher(EventDispatcherConfig{Clock: clock.NewSystemClock()})

    _ = dispatcher.AddListener(
        "gate.named",
        failingGateListener,
        eventcontract.ListenerConfig{Priority: 100},
    )

    _, _ = dispatcher.DispatchName(testRuntimeWithLogger(t, logger), "gate.named", nil)

    named := false
    for index, message := range logger.debugMessages {
        if "event listener started" != message {
            continue
        }

        listenerName, ok := logger.debugContexts[index]["listenerName"].(string)
        if false == ok {
            t.Fatalf("expected the started record to carry the listener name, got %#v", logger.debugContexts[index])
        }

        if "-" == listenerName {
            t.Fatalf("expected the started record to name the listener, got the dash")
        }

        if false == strings.Contains(listenerName, "failingGateListener") {
            t.Fatalf("expected the listener's own name in the started record, got %q", listenerName)
        }

        named = true
    }

    if false == named {
        t.Fatalf("expected a started record under a journal that keeps debug, got %v", logger.debugMessages)
    }
}

func TestEventDispatcher_NamesTheListenerOnTheFailurePathWithDebugOff(t *testing.T) {
    logger := &debugGateLogger{minLevel: loggingcontract.LevelError}

    dispatcher := NewEventDispatcher(EventDispatcherConfig{Clock: clock.NewSystemClock()})

    _ = dispatcher.AddListener(
        "gate.failure",
        failingGateListener,
        eventcontract.ListenerConfig{Priority: 100},
    )

    _, dispatchErr := dispatcher.DispatchName(testRuntimeWithLogger(t, logger), "gate.failure", nil)
    if nil == dispatchErr {
        t.Fatalf("expected the listener failure to be reported")
    }

    if 0 != len(logger.debugMessages) {
        t.Fatalf("expected no debug record under a journal that discards them, got %v", logger.debugMessages)
    }

    var exceptionErr *exception.Error
    if false == errors.As(dispatchErr, &exceptionErr) {
        t.Fatalf("expected an exception error, got %T", dispatchErr)
    }

    listenerName, ok := exceptionErr.Context()["listenerName"].(string)
    if false == ok {
        t.Fatalf("expected the failure context to name the listener, got %#v", exceptionErr.Context()["listenerName"])
    }

    if false == strings.Contains(listenerName, "failingGateListener") {
        t.Fatalf("expected the listener's own name in the failure, got %q", listenerName)
    }
}

func failingGateListener(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
    return errors.New("the listener refused")
}

func TestEventDispatcher_NamesTheStoppingListenerInTheRequiredRefusalWithDebugOff(t *testing.T) {
    logger := &debugGateLogger{minLevel: loggingcontract.LevelError}

    dispatcher := NewEventDispatcher(EventDispatcherConfig{Clock: clock.NewSystemClock()})

    _ = dispatcher.AddListener("gate.stop", stoppingGateListener, eventcontract.ListenerConfig{Priority: 200})

    dispatcher.AddListener(
        "gate.stop",
        func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
            return nil
        },
        eventcontract.ListenerConfig{Priority: 100, Failure: eventcontract.ListenerFailureConfig{Required: true}},
    )

    _, dispatchErr := dispatcher.DispatchName(testRuntimeWithLogger(t, logger), "gate.stop", nil)
    if nil == dispatchErr {
        t.Fatalf("expected the skipped required listener to be refused")
    }

    var exceptionErr *exception.Error
    if false == errors.As(dispatchErr, &exceptionErr) {
        t.Fatalf("expected an exception error, got %T", dispatchErr)
    }

    stoppedBy, ok := exceptionErr.Context()["stoppedByListener"].(string)
    if false == ok {
        t.Fatalf("expected the refusal to name the stopping listener, got %#v", exceptionErr.Context())
    }

    if false == strings.Contains(stoppedBy, "stoppingGateListener") {
        t.Fatalf("expected the stopping listener's own name, got %q", stoppedBy)
    }
}

func stoppingGateListener(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
    eventValue.StopPropagation()

    return nil
}

func TestEventDispatcher_AddSubscriber_InstallsOnePointerTwice(t *testing.T) {
    dispatcher, _ := testNewEventDispatcher()

    subscriber := &testTwoEventSubscriber{}
    firstRegistration := dispatcher.AddSubscriber(subscriber)
    secondRegistration := dispatcher.AddSubscriber(subscriber)

    if firstRegistration == secondRegistration {
        t.Fatalf("expected two installations of one subscriber to answer two registrations")
    }

    if 2 != dispatcher.RemoveSubscriber(firstRegistration) {
        t.Fatalf("expected the first registration to remove its own installation")
    }

    if 2 != dispatcher.RemoveSubscriber(secondRegistration) {
        t.Fatalf("expected the second registration to survive the first's removal")
    }

    testhelper.AssertPanicsWithError(t, func() {
        dispatcher.AddSubscriber(nil)
    }, "event subscriber may not be nil")
}

func TestEventDispatcher_RemoveSubscriber_RemovesEveryListenerOfTheRegistration(t *testing.T) {
    dispatcher, clockInstance := testNewEventDispatcher()

    calls := 0
    listener := func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
        calls++
        return nil
    }

    subscriber := &testSubscriber{
        events: map[string][]eventcontract.SubscribedEvent{
            "e": {
                NewSubscribedEvent(listener, eventcontract.ListenerConfig{}),
                NewSubscribedEvent(listener, eventcontract.ListenerConfig{Priority: 1}),
            },
        },
    }
    otherSubscriber := &testSubscriber{
        events: map[string][]eventcontract.SubscribedEvent{
            "e": {
                NewSubscribedEvent(listener, eventcontract.ListenerConfig{}),
            },
        },
    }

    registration := dispatcher.AddSubscriber(subscriber)
    dispatcher.AddSubscriber(otherSubscriber)

    if 2 != dispatcher.RemoveSubscriber(registration) {
        t.Fatalf("expected both listeners of the subscriber to be removed")
    }

    if 0 != dispatcher.RemoveSubscriber(registration) {
        t.Fatalf("expected a second removal of the registration to remove nothing")
    }

    _, dispatchErr := dispatcher.Dispatch(newEventDispatcherAdapterTestRuntime(t), NewEvent("e", nil, clockInstance.Now()))
    if nil != dispatchErr {
        t.Fatalf("unexpected error: %v", dispatchErr)
    }

    if 1 != calls {
        t.Fatalf("expected only the other subscriber's listener to run, got %d calls", calls)
    }
}

func TestEventDispatcher_RemoveListener_DropsAnEmptiedInstallation(t *testing.T) {
    dispatcher, _ := testNewEventDispatcher()

    subscriberRegistrationValue := dispatcher.AddSubscriber(&testTwoEventSubscriber{})

    dispatcher.subscribers.mutex.RLock()
    registrations := append([]subscriberRegistration(nil), dispatcher.subscribers.registrations[subscriberRegistrationValue.SubscriberId]...)
    dispatcher.subscribers.mutex.RUnlock()

    for _, registration := range registrations {
        if false == dispatcher.RemoveListener(eventcontract.ListenerRegistration{EventName: registration.eventName, ListenerId: registration.listenerId}) {
            t.Fatalf("expected the listener to be removed")
        }
    }

    dispatcher.subscribers.mutex.RLock()
    installationCount := len(dispatcher.subscribers.registrations)
    dispatcher.subscribers.mutex.RUnlock()

    if 0 != installationCount {
        t.Fatalf("expected the emptied installation dropped, %d remain", installationCount)
    }

    if 0 != dispatcher.RemoveSubscriber(subscriberRegistrationValue) {
        t.Fatalf("expected the registration of the emptied installation to remove nothing")
    }
}

func TestEventDispatcher_DispatchPanicWithAnError_CarriesItAsCause(t *testing.T) {
    dispatcher, _ := testNewEventDispatcher()

    runtimeInstance := newEventDispatcherAdapterTestRuntime(t)

    panicErr := errors.New("propagation probe failed")
    eventValue := &testPanickingPropagationEvent{panicValue: panicErr}

    recoveredValue := func() (recovered any) {
        defer func() {
            recovered = recover()
        }()

        _, _ = dispatcher.Dispatch(runtimeInstance, eventValue)

        return nil
    }()

    exceptionValue, isException := recoveredValue.(*exception.Error)
    if false == isException {
        t.Fatalf("expected the panic to be described by a melody error, got %T (%v)", recoveredValue, recoveredValue)
    }

    if panicErr != exceptionValue.CauseErr() {
        t.Fatalf("expected the panic value as the cause, got %v", exceptionValue.CauseErr())
    }
}

func TestEventDispatcher_DispatchPanicWithAnHttpException_KeepsItReachable(t *testing.T) {
    dispatcher, _ := testNewEventDispatcher()

    runtimeInstance := newEventDispatcherAdapterTestRuntime(t)

    eventValue := &testPanickingPropagationEvent{panicValue: exception.NotFound("event says not found")}

    recoveredValue := func() (recovered any) {
        defer func() {
            recovered = recover()
        }()

        _, _ = dispatcher.Dispatch(runtimeInstance, eventValue)

        return nil
    }()

    exceptionValue, isException := recoveredValue.(*exception.Error)
    if false == isException {
        t.Fatalf("expected the panic to be described by a melody error, got %T (%v)", recoveredValue, recoveredValue)
    }

    httpException := exception.AsHttpException(exceptionValue)
    if nil == httpException || 404 != httpException.StatusCode() {
        t.Fatalf("expected the panicked http exception to stay reachable through the cause, got %v", httpException)
    }
}

type emptyNameTestEvent struct {
    eventcontract.Event
}

func (instance *emptyNameTestEvent) Name() string {
    return ""
}

func TestEventDispatcher_RefusalsOfASubscriberAndOfAnEmptyNameCarryTheType(t *testing.T) {
    dispatcher, _ := testNewEventDispatcher()

    subscriberType := reflect.TypeOf(&testSubscriber{}).String()

    cases := map[string]map[string][]eventcontract.SubscribedEvent{
        "nil subscribed events":     nil,
        "empty event name":          {"": {NewSubscribedEvent(func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error { return nil }, eventcontract.ListenerConfig{})}},
        "nil subscribed event list": {"evt": nil},
    }

    for name, events := range cases {
        t.Run(name, func(t *testing.T) {
            defer func() {
                melodyErr, isMelodyErr := recover().(*exception.Error)
                if false == isMelodyErr || nil == melodyErr {
                    t.Fatalf("expected the subscriber to be refused with an exception error")
                }

                if subscriberType != melodyErr.Context()["subscriberType"] {
                    t.Fatalf("expected the refusal to carry the subscriber type, got %v", melodyErr.Context())
                }
            }()

            dispatcher.AddSubscriber(&testSubscriber{events: events})
        })
    }

    t.Run("dispatch of an empty name", func(t *testing.T) {
        defer func() {
            melodyErr, isMelodyErr := recover().(*exception.Error)
            if false == isMelodyErr || nil == melodyErr {
                t.Fatalf("expected the empty name to be refused with an exception error")
            }

            if "*event.emptyNameTestEvent" != melodyErr.Context()["eventType"] {
                t.Fatalf("expected the refusal to carry the event type, got %v", melodyErr.Context())
            }
        }()

        _, _ = dispatcher.Dispatch(newEventDispatcherAdapterTestRuntime(t), &emptyNameTestEvent{})
    })
}

type testStoppingPayload struct {
    stopped bool
}

func (instance *testStoppingPayload) IsPropagationStopped() bool {
    return instance.stopped
}

func TestEventDispatcher_APayloadThatReportsItsStopEndsTheDispatch(t *testing.T) {
    dispatcher, _ := testNewEventDispatcher()
    runtimeInstance := testRuntimeWithLogger(t, logging.NewNopLogger())

    secondRan := 0

    dispatcher.AddListener(
        "payload.stop",
        func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
            eventValue.Payload().(*testStoppingPayload).stopped = true

            return nil
        },
        eventcontract.ListenerConfig{Priority: 10},
    )
    dispatcher.AddListener(
        "payload.stop",
        func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
            secondRan++

            return nil
        },
        eventcontract.ListenerConfig{},
    )

    if _, dispatchErr := dispatcher.DispatchName(runtimeInstance, "payload.stop", &testStoppingPayload{}); nil != dispatchErr {
        t.Fatalf("unexpected dispatch error: %v", dispatchErr)
    }

    if 0 != secondRan {
        t.Fatalf("expected the payload's stop to end the dispatch, the second listener ran %d times", secondRan)
    }

    if _, dispatchErr := dispatcher.Dispatch(runtimeInstance, NewEvent("payload.stop", &testStoppingPayload{}, clock.NewSystemClock().Now())); nil != dispatchErr {
        t.Fatalf("unexpected dispatch error: %v", dispatchErr)
    }

    if 0 != secondRan {
        t.Fatalf("expected the payload's stop to end Dispatch too, the second listener ran %d times", secondRan)
    }
}

func TestEventDispatcher_APayloadStopBeforeARequiredListenerIsRefused(t *testing.T) {
    dispatcher, _ := testNewEventDispatcher()
    runtimeInstance := testRuntimeWithLogger(t, logging.NewNopLogger())

    dispatcher.AddListener(
        "payload.required",
        func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
            eventValue.Payload().(*testStoppingPayload).stopped = true

            return nil
        },
        eventcontract.ListenerConfig{Priority: 10},
    )
    dispatcher.AddListener(
        "payload.required",
        func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
            return nil
        },
        eventcontract.ListenerConfig{Failure: eventcontract.ListenerFailureConfig{Required: true}},
    )

    _, dispatchErr := dispatcher.DispatchName(runtimeInstance, "payload.required", &testStoppingPayload{})
    if _, isRefusal := dispatchErr.(*RequiredListenerSkippedError); false == isRefusal {
        t.Fatalf("expected the required listener's refusal, got %v", dispatchErr)
    }
}

func TestEventDispatcher_ATypedNilPayloadDoesNotStopTheDispatch(t *testing.T) {
    dispatcher, _ := testNewEventDispatcher()
    runtimeInstance := testRuntimeWithLogger(t, logging.NewNopLogger())

    ran := 0

    dispatcher.AddListener(
        "payload.nil",
        func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
            ran++

            return nil
        },
        eventcontract.ListenerConfig{},
    )

    if _, dispatchErr := dispatcher.DispatchName(runtimeInstance, "payload.nil", (*testStoppingPayload)(nil)); nil != dispatchErr {
        t.Fatalf("unexpected dispatch error: %v", dispatchErr)
    }

    if 1 != ran {
        t.Fatalf("expected the listener to run over a typed-nil payload, it ran %d times", ran)
    }
}

func TestEventDispatcher_AListenerAtOrBelowAFloorIsRefusedByName(t *testing.T) {
    for _, priority := range []int{-100, -101} {
        dispatcher, _ := testNewEventDispatcher()

        dispatcher.InstallFloorListener("floor.event", testNoopEventListener, eventcontract.ListenerConfig{Priority: -100})

        var recovered any
        func() {
            defer func() { recovered = recover() }()

            dispatcher.AddListener("floor.event", testNoopEventListener, eventcontract.ListenerConfig{Priority: priority})
        }()

        var melodyError *exception.Error
        recoveredErr, isError := recovered.(error)
        if false == isError || false == errors.As(recoveredErr, &melodyError) {
            t.Fatalf("expected a melody error for priority %d, got %v", priority, recovered)
        }

        if "floor.event" != melodyError.Context()["eventName"] || priority != melodyError.Context()["priority"] || -100 != melodyError.Context()["reservedPriority"] {
            t.Fatalf("expected the refusal to name the event and the priorities, got %v", melodyError.Context())
        }
    }
}

func TestEventDispatcher_AFloorLeavesAHigherListenerAndOtherEventsAlone(t *testing.T) {
    dispatcher, _ := testNewEventDispatcher()

    dispatcher.InstallFloorListener("floor.event", testNoopEventListener, eventcontract.ListenerConfig{Priority: -100})

    var recovered any
    func() {
        defer func() { recovered = recover() }()

        dispatcher.AddListener("floor.event", testNoopEventListener, eventcontract.ListenerConfig{Priority: -100})
    }()
    if nil == recovered {
        t.Fatal("expected a listener at the floor refused")
    }

    higher := dispatcher.AddListener("floor.event", testNoopEventListener, eventcontract.ListenerConfig{Priority: -99})
    other := dispatcher.AddListener("other.event", testNoopEventListener, eventcontract.ListenerConfig{Priority: -100})
    if 0 == higher.ListenerId || 0 == other.ListenerId {
        t.Fatalf("expected both registrations to stand, got %v and %v", higher, other)
    }

    if 2 != len(dispatcher.listeners["floor.event"]) || 1 != len(dispatcher.listeners["other.event"]) {
        t.Fatalf("expected the floor and the higher listener on the event and one on the other, got %d and %d", len(dispatcher.listeners["floor.event"]), len(dispatcher.listeners["other.event"]))
    }
}

func TestEventDispatcher_RemovingTheFloorListenerLiftsTheReservation(t *testing.T) {
    dispatcher, _ := testNewEventDispatcher()

    registration, installed := dispatcher.InstallFloorListener("floor.event", testNoopEventListener, eventcontract.ListenerConfig{Priority: -100})
    if false == installed || false == dispatcher.RemoveListener(registration) {
        t.Fatal("expected the floor listener installed and removed")
    }

    dispatcher.AddListener("floor.event", testNoopEventListener, eventcontract.ListenerConfig{Priority: -100})

    if _, installedAgain := dispatcher.InstallFloorListener("floor.event", testNoopEventListener, eventcontract.ListenerConfig{Priority: -200}); false == installedAgain {
        t.Fatal("expected a new floor installed once the first was removed")
    }
}

func TestEventDispatcher_AListenerRegisteredBeforeTheFloorStands(t *testing.T) {
    dispatcher, _ := testNewEventDispatcher()
    runtimeInstance := testRuntimeWithLogger(t, logging.NewNopLogger())

    order := make([]string, 0, 2)

    dispatcher.AddListener(
        "floor.event",
        func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
            order = append(order, "earlier")

            return nil
        },
        eventcontract.ListenerConfig{Priority: -100},
    )

    registration, installed := dispatcher.InstallFloorListener(
        "floor.event",
        func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
            order = append(order, "floor")

            return nil
        },
        eventcontract.ListenerConfig{Priority: -100},
    )
    if false == installed || "floor.event" != registration.EventName {
        t.Fatalf("expected the floor listener installed, got %+v, %v", registration, installed)
    }

    if _, dispatchErr := dispatcher.DispatchName(runtimeInstance, "floor.event", nil); nil != dispatchErr {
        t.Fatalf("unexpected dispatch error: %v", dispatchErr)
    }

    if false == reflect.DeepEqual([]string{"earlier", "floor"}, order) {
        t.Fatalf("expected the earlier listener first, got %v", order)
    }
}

func TestEventDispatcher_ASecondFloorInstallationAddsNothing(t *testing.T) {
    dispatcher, _ := testNewEventDispatcher()

    if _, installed := dispatcher.InstallFloorListener("floor.event", testNoopEventListener, eventcontract.ListenerConfig{Priority: -100}); false == installed {
        t.Fatalf("expected the first installation to install")
    }

    if _, installed := dispatcher.InstallFloorListener("floor.event", testNoopEventListener, eventcontract.ListenerConfig{Priority: -100}); true == installed {
        t.Fatalf("expected the second installation to add nothing")
    }

    registeredListeners := 0
    for _, registeredEvent := range dispatcher.RegisteredEvents() {
        if "floor.event" == registeredEvent.EventName {
            registeredListeners = len(registeredEvent.Listeners)
        }
    }

    if 1 != registeredListeners {
        t.Fatalf("expected one listener, got %d", registeredListeners)
    }
}

func TestEventDispatcher_InstallFloorListener_RefusesAnEmptyNameAndANilListener(t *testing.T) {
    dispatcher, _ := testNewEventDispatcher()

    testhelper.AssertPanicsWithError(t, func() { dispatcher.InstallFloorListener("", testNoopEventListener, eventcontract.ListenerConfig{}) }, "event name is required to install a floor listener")
    testhelper.AssertPanicsWithError(t, func() { dispatcher.InstallFloorListener("floor.event", nil, eventcontract.ListenerConfig{}) }, "event listener is required to install a floor listener")
}

type testFloorStraddlingSubscriber struct{}

func (instance testFloorStraddlingSubscriber) SubscribedEvents() map[string][]eventcontract.SubscribedEvent {
    return map[string][]eventcontract.SubscribedEvent{
        "floor.event": {
            NewSubscribedEvent(testNoopEventListener, eventcontract.ListenerConfig{Priority: 10}),
            NewSubscribedEvent(testNoopEventListener, eventcontract.ListenerConfig{Priority: -100}),
        },
    }
}

func TestEventDispatcher_ASubscriberRefusedByAFloorIsNotHalfInstalled(t *testing.T) {
    for name, install := range map[string]func(dispatcher *EventDispatcher) func(){
        "dispatcher": func(dispatcher *EventDispatcher) func() {
            return func() { dispatcher.AddSubscriber(testFloorStraddlingSubscriber{}) }
        },
        "adapter": func(dispatcher *EventDispatcher) func() {
            adapter := NewEventDispatcherAdapter(dispatcher)

            return func() { adapter.AddSubscriber(testFloorStraddlingSubscriber{}) }
        },
    } {
        dispatcher, _ := testNewEventDispatcher()

        dispatcher.InstallFloorListener("floor.event", testNoopEventListener, eventcontract.ListenerConfig{Priority: -100})

        testhelper.AssertPanicsWithError(
            t,
            install(dispatcher),
            "an event listener at or below the event's reserved priority can never run, so it is refused; register it above that priority",
        )

        for _, registeredEvent := range dispatcher.RegisteredEvents() {
            if "floor.event" == registeredEvent.EventName && 1 != len(registeredEvent.Listeners) {
                t.Fatalf("%s: expected only the floor listener left, got %d", name, len(registeredEvent.Listeners))
            }
        }
    }
}

func TestEventDispatcher_DispatchName_StampsTheEventWithItsClock(t *testing.T) {
    instant := time.Date(2026, 11, 19, 1, 20, 0, 0, time.UTC)
    dispatcher := NewEventDispatcher(EventDispatcherConfig{Clock: clock.NewFrozenClock(instant)})

    dispatched, err := dispatcher.DispatchName(newEventDispatcherAdapterTestRuntime(t), "e", nil)
    if nil != err || false == instant.Equal(dispatched.Timestamp()) {
        t.Fatalf("expected the event stamped with the dispatcher's clock, got %v (%v)", dispatched, err)
    }
}

func TestNewEvent_KeepsTheTimestampItWasHanded(t *testing.T) {
    instant := time.Date(2026, 11, 19, 1, 20, 0, 0, time.UTC)

    if false == instant.Equal(NewEvent("e", nil, instant).Timestamp()) {
        t.Fatal("expected the event stamped with the timestamp handed")
    }
}

func TestEventDispatcher_AFailingListenerEndsTheDispatch(t *testing.T) {
    dispatcher, clockInstance := testNewEventDispatcher()

    secondFailure := errors.New("the second listener's failure")
    firstRan := false
    thirdRan := false

    dispatcher.AddListener(
        "e",
        func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
            firstRan = true

            return nil
        },
        eventcontract.ListenerConfig{Priority: 30},
    )
    dispatcher.AddListener("e", func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error { return secondFailure }, eventcontract.ListenerConfig{Priority: 20})
    dispatcher.AddListener(
        "e",
        func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
            thirdRan = true

            return nil
        },
        eventcontract.ListenerConfig{Priority: 10},
    )

    _, err := dispatcher.Dispatch(newEventDispatcherAdapterTestRuntime(t), NewEvent("e", nil, clockInstance.Now()))

    if false == firstRan {
        t.Fatalf("expected the listener ahead of the failing one to run")
    }

    if true == thirdRan {
        t.Fatalf("expected the listener behind the failing one not to run")
    }

    if false == errors.Is(err, secondFailure) {
        t.Fatalf("expected the answer to carry the second listener's failure, got %v", err)
    }

    exceptionErr, isException := err.(*exception.Error)
    if false == isException || "event listener returned error" != exceptionErr.Message() {
        t.Fatalf("expected the failure itself as the answer, got %T (%v)", err, err)
    }
}

func TestEventDispatcher_APanickingListenerEndsTheDispatchAsOneFailure(t *testing.T) {
    dispatcher, clockInstance := testNewEventDispatcher()

    behindRan := false

    dispatcher.AddListener("e", func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error { panic("the listener broke") }, eventcontract.ListenerConfig{Priority: 20})
    dispatcher.AddListener(
        "e",
        func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
            behindRan = true

            return nil
        },
        eventcontract.ListenerConfig{Priority: 10},
    )

    _, err := dispatcher.Dispatch(newEventDispatcherAdapterTestRuntime(t), NewEvent("e", nil, clockInstance.Now()))

    if true == behindRan {
        t.Fatalf("expected the listener behind the panicking one not to run")
    }

    exceptionErr, isException := err.(*exception.Error)
    if false == isException || "event listener panicked" != exceptionErr.Message() {
        t.Fatalf("expected the panic folded into one failure as the answer, got %T (%v)", err, err)
    }
}

func TestJoinListenerErrors_AnswersNothingTheOneFailureOrTheJoinInRunOrder(t *testing.T) {
    if nil != joinListenerErrors(nil) || nil != joinListenerErrors([]error{}) {
        t.Fatalf("expected no failure to answer nil")
    }

    firstFailure := exception.NewError("first failure", nil, nil)
    secondFailure := exception.NewError("second failure", nil, nil)

    if error(firstFailure) != joinListenerErrors([]error{firstFailure}) {
        t.Fatalf("expected one failure to answer itself")
    }

    failureList := []error{firstFailure, secondFailure}
    joinedErr := joinListenerErrors(failureList)

    joined, isJoined := joinedErr.(interface{ Unwrap() []error })
    if false == isJoined || 2 != len(joined.Unwrap()) {
        t.Fatalf("expected the two failures joined, got %T", joinedErr)
    }

    if error(firstFailure) != joined.Unwrap()[0] || error(secondFailure) != joined.Unwrap()[1] {
        t.Fatalf("expected the failures in run order, got %v", joined.Unwrap())
    }

    failureList[0] = nil
    if error(firstFailure) != joined.Unwrap()[0] {
        t.Fatalf("expected the join to hold its own copy of the failures")
    }

    if false == errors.Is(joinedErr, firstFailure) || false == errors.Is(joinedErr, secondFailure) {
        t.Fatalf("expected both failures reachable, got %v", joinedErr)
    }
}

func TestJoinListenerErrors_TheJoinReadsLoggedOnlyWhenEveryFailureDoes(t *testing.T) {
    loggedFailure := exception.NewError("logged failure", nil, nil)
    _ = exception.MarkLogged(loggedFailure)
    unloggedFailure := exception.NewError("unlogged failure", nil, nil)

    joinedErr := joinListenerErrors([]error{loggedFailure, unloggedFailure})

    if true == exception.IsAlreadyLogged(joinedErr) {
        t.Fatalf("expected a join holding an unlogged failure not to read logged")
    }

    _ = exception.MarkLogged(joinedErr)

    if false == exception.IsAlreadyLogged(unloggedFailure) || false == exception.IsAlreadyLogged(joinedErr) {
        t.Fatalf("expected marking the join to mark each failure")
    }
}

func TestEventDispatcher_RegisteredEventsReportsTheListenerConfig(t *testing.T) {
    dispatcher, _ := testNewEventDispatcher()
    adapter := NewEventDispatcherAdapter(dispatcher)

    adapter.AddListener("e", testNoopEventListener, eventcontract.ListenerConfig{Priority: 5, Name: "x", Failure: eventcontract.ListenerFailureConfig{Required: true}})

    for _, registeredEvents := range [][]eventcontract.RegisteredEvent{dispatcher.RegisteredEvents(), adapter.RegisteredEvents()} {
        if 1 != len(registeredEvents) || 1 != len(registeredEvents[0].Listeners) {
            t.Fatalf("expected one registered listener, got %+v", registeredEvents)
        }

        listener := registeredEvents[0].Listeners[0]
        if "x" != listener.ListenerName || 5 != listener.Config.Priority || false == listener.Config.Failure.Required || true == listener.Config.Failure.MaySkipRequiredListeners {
            t.Fatalf("expected the declared config reported, got %+v", listener)
        }
    }
}

func TestNewEventDispatcher_AConfigWithNoClockStampsWithTheSystemClock(t *testing.T) {
    before := time.Now()

    dispatched, _ := NewEventDispatcher(EventDispatcherConfig{}).DispatchName(newEventDispatcherAdapterTestRuntime(t), "e", nil)

    if dispatched.Timestamp().Before(before) || dispatched.Timestamp().After(time.Now()) {
        t.Fatalf("expected the system clock's instant, got %v", dispatched.Timestamp())
    }

    frozenInstant := time.Date(2026, time.November, 21, 10, 0, 0, 0, time.UTC)
    frozen, _ := NewEventDispatcher(EventDispatcherConfig{Clock: clock.NewFrozenClock(frozenInstant)}).DispatchName(newEventDispatcherAdapterTestRuntime(t), "e", nil)

    if false == frozen.Timestamp().Equal(frozenInstant) {
        t.Fatalf("expected the frozen clock's instant, got %v", frozen.Timestamp())
    }
}

type configuredSubscriber struct {
    order *[]string
}

func (instance *configuredSubscriber) SubscribedEvents() map[string][]eventcontract.SubscribedEvent {
    return map[string][]eventcontract.SubscribedEvent{
        "e": {
            NewSubscribedEvent(
                func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
                    *instance.order = append(*instance.order, "low")

                    return nil
                },
                eventcontract.ListenerConfig{Priority: 1, Failure: eventcontract.ListenerFailureConfig{Required: true}},
            ),
            NewSubscribedEvent(
                func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
                    *instance.order = append(*instance.order, "high")
                    eventValue.StopPropagation()

                    return nil
                },
                eventcontract.ListenerConfig{Priority: 9},
            ),
        },
    }
}

func TestEventDispatcher_ASubscribersConfigReachesItsListener(t *testing.T) {
    dispatcher, clockInstance := testNewEventDispatcher()

    order := make([]string, 0)
    dispatcher.AddSubscriber(&configuredSubscriber{order: &order})

    _, err := dispatcher.Dispatch(newEventDispatcherAdapterTestRuntime(t), NewEvent("e", nil, clockInstance.Now()))

    if 1 != len(order) || "high" != order[0] {
        t.Fatalf("expected the higher priority first and the stop to end the dispatch, got %v", order)
    }

    if _, isRefusal := err.(*RequiredListenerSkippedError); false == isRefusal {
        t.Fatalf("expected the subscriber's required listener refused as skipped, got %v", err)
    }
}

type tagsTestRecorder struct {
    ran           []string
    priorFailures map[string]error
}

func (instance *tagsTestRecorder) listener(name string, answer error) eventcontract.EventListener {
    return func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
        instance.ran = append(instance.ran, name)
        instance.priorFailures[name] = PriorFailureOf(runtimeInstance)

        return answer
    }
}

func (instance *tagsTestRecorder) ranList() string {
    return strings.Join(instance.ran, ",")
}

func TestEventDispatcher_ATaggedListenerBehindTheFailureRunsWhenTheEventDeclaresItsTag(t *testing.T) {
    dispatcher, clockInstance := testNewEventDispatcher()
    recorder := newTagsTestRecorder()

    failure := errors.New("the first failure")

    dispatcher.DeclareEvent("e", eventcontract.EventConfig{TagsToRunAfterFailure: []string{"cache"}})
    dispatcher.AddListener("e", recorder.listener("failing", failure), eventcontract.ListenerConfig{Priority: 30})
    dispatcher.AddListener("e", recorder.listener("untagged", nil), eventcontract.ListenerConfig{Priority: 20})
    dispatcher.AddListener("e", recorder.listener("otherTag", nil), eventcontract.ListenerConfig{Priority: 15, Tags: []string{"audit"}})
    dispatcher.AddListener("e", recorder.listener("cache", nil), eventcontract.ListenerConfig{Priority: 10, Tags: []string{"audit", "cache"}})

    _, err := dispatcher.Dispatch(newEventDispatcherAdapterTestRuntime(t), NewEvent("e", nil, clockInstance.Now()))

    if "failing,cache" != recorder.ranList() {
        t.Fatalf("expected only the listener carrying a declared tag to run behind the failure, ran %s", recorder.ranList())
    }

    if false == errors.Is(err, failure) {
        t.Fatalf("expected the first failure as the answer, got %v", err)
    }
}

func TestEventDispatcher_AListenerCarryingTagRunsAfterFailureRunsBehindAFailureAndItsFailureIsJoined(t *testing.T) {
    dispatcher, clockInstance := testNewEventDispatcher()
    recorder := newTagsTestRecorder()

    firstFailure := errors.New("the cache is down")
    secondFailure := errors.New("the token store is down")

    dispatcher.DeclareEvent("user.deleted", eventcontract.EventConfig{TagsToRunAfterFailure: []string{TagRunsAfterFailure}})
    dispatcher.AddListener("user.deleted", recorder.listener("cache", firstFailure), eventcontract.ListenerConfig{Priority: 30, Tags: []string{TagRunsAfterFailure}})
    dispatcher.AddListener("user.deleted", recorder.listener("tokens", secondFailure), eventcontract.ListenerConfig{Priority: 20, Tags: []string{TagRunsAfterFailure}})
    dispatcher.AddListener("user.deleted", recorder.listener("untagged", nil), eventcontract.ListenerConfig{Priority: 15})
    dispatcher.AddListener("user.deleted", recorder.listener("twoFactor", nil), eventcontract.ListenerConfig{Priority: 10, Tags: []string{TagRunsAfterFailure}})

    _, err := dispatcher.Dispatch(newEventDispatcherAdapterTestRuntime(t), NewEvent("user.deleted", nil, clockInstance.Now()))

    if "cache,tokens,twoFactor" != recorder.ranList() {
        t.Fatalf("expected every listener carrying the tag to run behind the failure, ran %s", recorder.ranList())
    }

    if false == errors.Is(recorder.priorFailures["twoFactor"], firstFailure) || false == errors.Is(recorder.priorFailures["twoFactor"], secondFailure) {
        t.Fatalf("expected the last listener to read both failures ahead of it, got %v", recorder.priorFailures["twoFactor"])
    }

    joined, isJoined := err.(interface{ Unwrap() []error })
    if false == isJoined || 2 != len(joined.Unwrap()) || false == errors.Is(joined.Unwrap()[0], firstFailure) || false == errors.Is(joined.Unwrap()[1], secondFailure) {
        t.Fatalf("expected the two failures joined in run order, got %T (%v)", err, err)
    }
}

func TestEventDispatcher_TagRunsAfterFailure_ADeliberateStopStillEndsIt(t *testing.T) {
    dispatcher, clockInstance := testNewEventDispatcher()
    recorder := newTagsTestRecorder()

    dispatcher.DeclareEvent("e", eventcontract.EventConfig{TagsToRunAfterFailure: []string{TagRunsAfterFailure}})
    dispatcher.AddListener("e", func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
        recorder.ran = append(recorder.ran, "stopping")
        eventValue.StopPropagation()

        return nil
    }, eventcontract.ListenerConfig{Priority: 30, Tags: []string{TagRunsAfterFailure}})
    dispatcher.AddListener("e", recorder.listener("behind", nil), eventcontract.ListenerConfig{Priority: 10, Tags: []string{TagRunsAfterFailure}})

    _, err := dispatcher.Dispatch(newEventDispatcherAdapterTestRuntime(t), NewEvent("e", nil, clockInstance.Now()))
    if nil != err {
        t.Fatalf("unexpected error: %v", err)
    }

    if "stopping" != recorder.ranList() {
        t.Fatalf("expected a deliberate stop to end the dispatch whatever the tag, ran %s", recorder.ranList())
    }
}

func TestEventDispatcher_TagRunsAfterFailure_TheZeroValueStillEndsAtTheFirstFailure(t *testing.T) {
    dispatcher, clockInstance := testNewEventDispatcher()
    recorder := newTagsTestRecorder()

    failure := errors.New("failure")

    dispatcher.DeclareEvent("e", eventcontract.EventConfig{})
    dispatcher.AddListener("e", recorder.listener("failing", failure), eventcontract.ListenerConfig{Priority: 30})
    dispatcher.AddListener("e", recorder.listener("behind", nil), eventcontract.ListenerConfig{Priority: 10, Tags: []string{TagRunsAfterFailure}})

    _, err := dispatcher.Dispatch(newEventDispatcherAdapterTestRuntime(t), NewEvent("e", nil, clockInstance.Now()))

    if "failing" != recorder.ranList() || false == errors.Is(err, failure) {
        t.Fatalf("expected the zero declaration to end the dispatch at the first failure, ran %s, got %v", recorder.ranList(), err)
    }
}

func TestEventDispatcher_TagRunsAfterFailure_ARequiredListenerBehindAFailureRunsAndIsNotReportedSkipped(t *testing.T) {
    dispatcher, clockInstance := testNewEventDispatcher()
    recorder := newTagsTestRecorder()

    failure := errors.New("failure")

    dispatcher.DeclareEvent("e", eventcontract.EventConfig{TagsToRunAfterFailure: []string{TagRunsAfterFailure}})
    dispatcher.AddListener("e", recorder.listener("failing", failure), eventcontract.ListenerConfig{Priority: 30})
    dispatcher.AddListener("e", recorder.listener("required", nil), eventcontract.ListenerConfig{Priority: 10, Tags: []string{TagRunsAfterFailure}, Failure: eventcontract.ListenerFailureConfig{Required: true}})

    _, err := dispatcher.Dispatch(newEventDispatcherAdapterTestRuntime(t), NewEvent("e", nil, clockInstance.Now()))

    if "failing,required" != recorder.ranList() {
        t.Fatalf("expected the required listener carrying the tag to run behind the failure, ran %s", recorder.ranList())
    }

    var skipped *RequiredListenerSkippedError
    if true == errors.As(err, &skipped) {
        t.Fatalf("expected no required listener reported skipped, got %v", err)
    }

    if false == errors.Is(err, failure) {
        t.Fatalf("expected the failure as the answer, got %v", err)
    }
}

func TestEventDispatcher_AnUndeclaredEventRunsNoTaggedListenerAfterAFailure(t *testing.T) {
    dispatcher, clockInstance := testNewEventDispatcher()
    recorder := newTagsTestRecorder()

    dispatcher.AddListener("e", recorder.listener("failing", errors.New("failure")), eventcontract.ListenerConfig{Priority: 30})
    dispatcher.AddListener("e", recorder.listener("cache", nil), eventcontract.ListenerConfig{Priority: 10, Tags: []string{"cache"}})

    _, _ = dispatcher.Dispatch(newEventDispatcherAdapterTestRuntime(t), NewEvent("e", nil, clockInstance.Now()))

    if "failing" != recorder.ranList() {
        t.Fatalf("expected no listener behind the failure on an undeclared event, ran %s", recorder.ranList())
    }
}

func TestEventDispatcher_ATaggedListenerAheadOfTheFailureRunsOnce(t *testing.T) {
    dispatcher, clockInstance := testNewEventDispatcher()
    recorder := newTagsTestRecorder()

    dispatcher.DeclareEvent("e", eventcontract.EventConfig{TagsToRunAfterFailure: []string{"cache"}})
    dispatcher.AddListener("e", recorder.listener("aheadCache", nil), eventcontract.ListenerConfig{Priority: 40, Tags: []string{"cache"}})
    dispatcher.AddListener("e", recorder.listener("failing", errors.New("failure")), eventcontract.ListenerConfig{Priority: 30})
    dispatcher.AddListener("e", recorder.listener("behindCache", nil), eventcontract.ListenerConfig{Priority: 10, Tags: []string{"cache"}})

    _, _ = dispatcher.Dispatch(newEventDispatcherAdapterTestRuntime(t), NewEvent("e", nil, clockInstance.Now()))

    if "aheadCache,failing,behindCache" != recorder.ranList() {
        t.Fatalf("expected the tagged listener ahead of the failure to run once, ran %s", recorder.ranList())
    }
}

func TestEventDispatcher_TheAnswerJoinsTheTaggedFailuresInRunOrderAndThePassGoesOn(t *testing.T) {
    dispatcher, clockInstance := testNewEventDispatcher()
    recorder := newTagsTestRecorder()

    firstFailure := errors.New("first failure")
    secondFailure := errors.New("second failure")
    thirdFailure := errors.New("third failure")

    dispatcher.DeclareEvent("e", eventcontract.EventConfig{TagsToRunAfterFailure: []string{"cleanup"}})
    dispatcher.AddListener("e", recorder.listener("first", firstFailure), eventcontract.ListenerConfig{Priority: 30})
    dispatcher.AddListener("e", recorder.listener("second", secondFailure), eventcontract.ListenerConfig{Priority: 20, Tags: []string{"cleanup"}})
    dispatcher.AddListener("e", recorder.listener("third", thirdFailure), eventcontract.ListenerConfig{Priority: 10, Tags: []string{"cleanup"}})
    dispatcher.AddListener("e", recorder.listener("fourth", nil), eventcontract.ListenerConfig{Priority: 5, Tags: []string{"cleanup"}})

    _, err := dispatcher.Dispatch(newEventDispatcherAdapterTestRuntime(t), NewEvent("e", nil, clockInstance.Now()))

    if "first,second,third,fourth" != recorder.ranList() {
        t.Fatalf("expected a failing tagged listener not to end the pass, ran %s", recorder.ranList())
    }

    joined, isJoined := err.(interface{ Unwrap() []error })
    if false == isJoined || 3 != len(joined.Unwrap()) {
        t.Fatalf("expected the three failures joined, got %T (%v)", err, err)
    }

    for index, expected := range []error{firstFailure, secondFailure, thirdFailure} {
        if false == errors.Is(joined.Unwrap()[index], expected) {
            t.Fatalf("expected %v at index %d, got %v", expected, index, joined.Unwrap())
        }
    }
}

func TestEventDispatcher_PriorFailureIsWhatFailedAheadOfTheListener(t *testing.T) {
    dispatcher, clockInstance := testNewEventDispatcher()
    recorder := newTagsTestRecorder()

    firstFailure := errors.New("first failure")
    secondFailure := errors.New("second failure")

    dispatcher.DeclareEvent("e", eventcontract.EventConfig{TagsToRunAfterFailure: []string{"cleanup"}})
    dispatcher.AddListener("e", recorder.listener("clean", nil), eventcontract.ListenerConfig{Priority: 40, Tags: []string{"cleanup"}})
    dispatcher.AddListener("e", recorder.listener("first", firstFailure), eventcontract.ListenerConfig{Priority: 30})
    dispatcher.AddListener("e", recorder.listener("second", secondFailure), eventcontract.ListenerConfig{Priority: 20, Tags: []string{"cleanup"}})
    dispatcher.AddListener("e", recorder.listener("third", nil), eventcontract.ListenerConfig{Priority: 10, Tags: []string{"cleanup"}})

    eventValue := NewEvent("e", nil, clockInstance.Now())

    callerRuntime := newEventDispatcherAdapterTestRuntime(t)

    dispatched, _ := dispatcher.Dispatch(callerRuntime, eventValue)

    if eventcontract.Event(eventValue) != dispatched {
        t.Fatalf("expected Dispatch to answer the caller's own event, got %T", dispatched)
    }

    if nil != recorder.priorFailures["clean"] || nil != recorder.priorFailures["first"] {
        t.Fatalf("expected no prior failure ahead of the failure, got %v", recorder.priorFailures)
    }

    if false == errors.Is(recorder.priorFailures["second"], firstFailure) {
        t.Fatalf("expected the first tagged listener to read the first failure, got %v", recorder.priorFailures["second"])
    }

    thirdPrior := recorder.priorFailures["third"]
    if false == errors.Is(thirdPrior, firstFailure) || false == errors.Is(thirdPrior, secondFailure) {
        t.Fatalf("expected the second tagged listener to read the join, got %v", thirdPrior)
    }

    if nil != PriorFailureOf(callerRuntime) {
        t.Fatalf("expected the caller's runtime to carry no prior failure")
    }
}

func TestEventDispatcher_PriorFailureIsNilOnACleanDispatch(t *testing.T) {
    dispatcher, clockInstance := testNewEventDispatcher()
    recorder := newTagsTestRecorder()

    dispatcher.DeclareEvent("e", eventcontract.EventConfig{TagsToRunAfterFailure: []string{"cleanup"}})
    dispatcher.AddListener("e", recorder.listener("first", nil), eventcontract.ListenerConfig{Priority: 20})
    dispatcher.AddListener("e", recorder.listener("second", nil), eventcontract.ListenerConfig{Priority: 10, Tags: []string{"cleanup"}})

    _, err := dispatcher.Dispatch(newEventDispatcherAdapterTestRuntime(t), NewEvent("e", nil, clockInstance.Now()))
    if nil != err {
        t.Fatalf("expected a clean dispatch, got %v", err)
    }

    if "first,second" != recorder.ranList() || nil != recorder.priorFailures["first"] || nil != recorder.priorFailures["second"] {
        t.Fatalf("expected every listener to run with no prior failure, ran %s, read %v", recorder.ranList(), recorder.priorFailures)
    }
}

func TestEventDispatcher_ADeliberateStopRunsNoTaggedListener(t *testing.T) {
    dispatcher, clockInstance := testNewEventDispatcher()
    recorder := newTagsTestRecorder()

    dispatcher.DeclareEvent("e", eventcontract.EventConfig{TagsToRunAfterFailure: []string{"cleanup"}})
    dispatcher.AddListener(
        "e",
        func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
            eventValue.StopPropagation()

            return nil
        },
        eventcontract.ListenerConfig{Priority: 30},
    )
    dispatcher.AddListener("e", recorder.listener("cleanup", nil), eventcontract.ListenerConfig{Priority: 10, Tags: []string{"cleanup"}})

    _, err := dispatcher.Dispatch(newEventDispatcherAdapterTestRuntime(t), NewEvent("e", nil, clockInstance.Now()))

    if nil != err || "" != recorder.ranList() {
        t.Fatalf("expected a stop to run no tagged listener, ran %s, got %v", recorder.ranList(), err)
    }
}

func TestEventDispatcher_AListenerThatFailsAndStopsStillRunsTheTaggedListeners(t *testing.T) {
    dispatcher, clockInstance := testNewEventDispatcher()
    recorder := newTagsTestRecorder()

    dispatcher.DeclareEvent("e", eventcontract.EventConfig{TagsToRunAfterFailure: []string{"cleanup"}})
    dispatcher.AddListener(
        "e",
        func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
            eventValue.StopPropagation()

            return errors.New("failed and stopped")
        },
        eventcontract.ListenerConfig{Priority: 30},
    )
    dispatcher.AddListener(
        "e",
        func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
            recorder.ran = append(recorder.ran, "stoppingCleanup")
            eventValue.StopPropagation()

            return nil
        },
        eventcontract.ListenerConfig{Priority: 20, Tags: []string{"cleanup"}},
    )
    dispatcher.AddListener("e", recorder.listener("lastCleanup", nil), eventcontract.ListenerConfig{Priority: 10, Tags: []string{"cleanup"}})

    _, _ = dispatcher.Dispatch(newEventDispatcherAdapterTestRuntime(t), NewEvent("e", nil, clockInstance.Now()))

    if "stoppingCleanup,lastCleanup" != recorder.ranList() {
        t.Fatalf("expected neither the failed listener's stop nor a tagged listener's stop to skip the cleanup, ran %s", recorder.ranList())
    }
}

func TestEventDispatcher_ARequiredListenerThatRanAfterTheFailureIsNotRefused(t *testing.T) {
    dispatcher, clockInstance := testNewEventDispatcher()
    recorder := newTagsTestRecorder()

    failure := errors.New("failure")

    dispatcher.DeclareEvent("e", eventcontract.EventConfig{TagsToRunAfterFailure: []string{"cleanup"}})
    dispatcher.AddListener("e", recorder.listener("failing", failure), eventcontract.ListenerConfig{Priority: 30})
    dispatcher.AddListener("e", recorder.listener("required", nil), eventcontract.ListenerConfig{Priority: 10, Tags: []string{"cleanup"}, Failure: eventcontract.ListenerFailureConfig{Required: true}})

    _, err := dispatcher.Dispatch(newEventDispatcherAdapterTestRuntime(t), NewEvent("e", nil, clockInstance.Now()))

    if _, isRefusal := err.(*RequiredListenerSkippedError); true == isRefusal {
        t.Fatalf("expected a required listener that ran after the failure to be satisfied, got %v", err)
    }

    if false == errors.Is(err, failure) || "failing,required" != recorder.ranList() {
        t.Fatalf("expected the failure answered with the required listener run, ran %s, got %v", recorder.ranList(), err)
    }
}

func TestEventDispatcher_AnUntaggedRequiredListenerBehindTheFailureIsRefusedWithTheJoin(t *testing.T) {
    dispatcher, clockInstance := testNewEventDispatcher()
    recorder := newTagsTestRecorder()

    firstFailure := errors.New("first failure")
    taggedFailure := errors.New("tagged failure")

    dispatcher.DeclareEvent("e", eventcontract.EventConfig{TagsToRunAfterFailure: []string{"cleanup"}})
    dispatcher.AddListener("e", recorder.listener("failing", firstFailure), eventcontract.ListenerConfig{Priority: 30})
    dispatcher.AddListener("e", recorder.listener("tagged", taggedFailure), eventcontract.ListenerConfig{Priority: 20, Tags: []string{"cleanup"}})
    dispatcher.AddListener("e", recorder.listener("required", nil), eventcontract.ListenerConfig{Priority: 10, Failure: eventcontract.ListenerFailureConfig{Required: true}})

    _, err := dispatcher.Dispatch(newEventDispatcherAdapterTestRuntime(t), NewEvent("e", nil, clockInstance.Now()))

    if _, isRefusal := err.(*RequiredListenerSkippedError); false == isRefusal {
        t.Fatalf("expected the untagged required listener's refusal, got %T (%v)", err, err)
    }

    if false == errors.Is(err, firstFailure) || false == errors.Is(err, taggedFailure) {
        t.Fatalf("expected the join as the refusal's cause, got %v", err)
    }

    if "failing,tagged" != recorder.ranList() {
        t.Fatalf("expected the required listener not to run, ran %s", recorder.ranList())
    }
}

func TestEventDispatcher_TheLoggedMarkOfTheAnswerNeedsEveryFailureLogged(t *testing.T) {
    for _, testCase := range []struct {
        name           string
        taggedLogged   bool
        expectedLogged bool
    }{
        {name: "an unlogged tagged failure", taggedLogged: false, expectedLogged: false},
        {name: "every failure logged", taggedLogged: true, expectedLogged: true},
    } {
        dispatcher, clockInstance := testNewEventDispatcher()

        taggedFailure := exception.NewError("tagged failure", nil, nil)
        if true == testCase.taggedLogged {
            _ = exception.MarkLogged(taggedFailure)
        }

        dispatcher.DeclareEvent("e", eventcontract.EventConfig{TagsToRunAfterFailure: []string{"cleanup"}})
        dispatcher.AddListener("e", func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error { panic("the listener broke") }, eventcontract.ListenerConfig{Priority: 30})
        dispatcher.AddListener("e", func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error { return taggedFailure }, eventcontract.ListenerConfig{Priority: 10, Tags: []string{"cleanup"}})

        _, err := dispatcher.Dispatch(newEventDispatcherAdapterTestRuntime(t), NewEvent("e", nil, clockInstance.Now()))

        if testCase.expectedLogged != exception.IsAlreadyLogged(err) {
            t.Fatalf("%s: expected the answer to read logged %t, got %v", testCase.name, testCase.expectedLogged, err)
        }
    }
}

func TestEventDispatcher_DeclareEventIsRefusedASecondTimeAndForAnEmptyName(t *testing.T) {
    dispatcher, _ := testNewEventDispatcher()

    dispatcher.DeclareEvent("e", eventcontract.EventConfig{TagsToRunAfterFailure: []string{"cleanup"}})

    for _, config := range []eventcontract.EventConfig{{TagsToRunAfterFailure: []string{"cleanup"}}, {}} {
        refusal := requireTagsTestPanic(t, func() { dispatcher.DeclareEvent("e", config) })
        if "the event is already declared; an event's config has one owner" != refusal.Message() || "e" != refusal.Context()["eventName"] {
            t.Fatalf("expected the second declaration refused by name, got %s %v", refusal.Message(), refusal.Context())
        }
    }

    refusal := requireTagsTestPanic(t, func() { dispatcher.DeclareEvent("", eventcontract.EventConfig{}) })
    if "event name is required to declare an event" != refusal.Message() {
        t.Fatalf("expected the empty name refused, got %s", refusal.Message())
    }
}

func TestEventDispatcher_ADeclarationMadeAfterTheListenersAppliesToTheNextDispatch(t *testing.T) {
    dispatcher, clockInstance := testNewEventDispatcher()
    recorder := newTagsTestRecorder()

    dispatcher.AddListener("e", recorder.listener("failing", errors.New("failure")), eventcontract.ListenerConfig{Priority: 30})
    dispatcher.AddListener("e", recorder.listener("cleanup", nil), eventcontract.ListenerConfig{Priority: 10, Tags: []string{"cleanup"}})

    runtimeInstance := newEventDispatcherAdapterTestRuntime(t)

    _, _ = dispatcher.Dispatch(runtimeInstance, NewEvent("e", nil, clockInstance.Now()))

    dispatcher.DeclareEvent("e", eventcontract.EventConfig{TagsToRunAfterFailure: []string{"cleanup"}})

    _, _ = dispatcher.Dispatch(runtimeInstance, NewEvent("e", nil, clockInstance.Now()))

    if "failing,failing,cleanup" != recorder.ranList() {
        t.Fatalf("expected the declaration to apply from the next dispatch, ran %s", recorder.ranList())
    }
}

func TestEventDispatcher_RegisteredEventsReportsTheDeclarationAndTheTags(t *testing.T) {
    dispatcher, _ := testNewEventDispatcher()
    adapter := NewEventDispatcherAdapter(dispatcher)

    adapter.DeclareEvent("e", eventcontract.EventConfig{TagsToRunAfterFailure: []string{"cleanup"}})
    adapter.DeclareEvent("empty.declared", eventcontract.EventConfig{TagsToRunAfterFailure: []string{"audit"}})
    adapter.AddListener("e", testNoopEventListener, eventcontract.ListenerConfig{Priority: 20, Name: "tagged", Tags: []string{"cleanup"}})
    adapter.AddListener("e", testNoopEventListener, eventcontract.ListenerConfig{Priority: 10, Name: "otherTag", Tags: []string{"audit"}})
    adapter.AddListener("u", testNoopEventListener, eventcontract.ListenerConfig{Name: "untagged"})

    for _, registeredEvents := range [][]eventcontract.RegisteredEvent{dispatcher.RegisteredEvents(), adapter.RegisteredEvents()} {
        if 3 != len(registeredEvents) {
            t.Fatalf("expected three events, the declared one with no listener among them, got %+v", registeredEvents)
        }

        declared, emptyDeclared, undeclared := registeredEvents[0], registeredEvents[1], registeredEvents[2]

        if "e" != declared.EventName || false == declared.Declared || 1 != len(declared.Config.TagsToRunAfterFailure) || "cleanup" != declared.Config.TagsToRunAfterFailure[0] {
            t.Fatalf("expected the declaration reported, got %+v", declared)
        }

        if false == declared.Listeners[0].RunsAfterFailure || "cleanup" != declared.Listeners[0].Config.Tags[0] || true == declared.Listeners[1].RunsAfterFailure {
            t.Fatalf("expected only the listener carrying a declared tag to run after a failure, got %+v", declared.Listeners)
        }

        if "empty.declared" != emptyDeclared.EventName || false == emptyDeclared.Declared || 0 != len(emptyDeclared.Listeners) || "audit" != emptyDeclared.Config.TagsToRunAfterFailure[0] {
            t.Fatalf("expected the declared event with no listener listed, got %+v", emptyDeclared)
        }

        if "u" != undeclared.EventName || true == undeclared.Declared || nil == undeclared.Config.TagsToRunAfterFailure || 0 != len(undeclared.Config.TagsToRunAfterFailure) || nil == undeclared.Listeners[0].Config.Tags || 0 != len(undeclared.Listeners[0].Config.Tags) {
            t.Fatalf("expected an undeclared event with empty, non-nil tag lists, got %+v", undeclared)
        }
    }
}

func TestEventDispatcher_AForwardedEventCarriesNoPriorFailureIntoAnotherDispatch(t *testing.T) {
    first, clockInstance := testNewEventDispatcher()
    second, _ := testNewEventDispatcher()

    var readByTheSecond error = errors.New("not read")
    second.AddListener("e", func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
        readByTheSecond = PriorFailureOf(runtimeInstance)

        return nil
    }, eventcontract.ListenerConfig{})

    first.DeclareEvent("e", eventcontract.EventConfig{TagsToRunAfterFailure: []string{"forward"}})
    first.AddListener("e", func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
        return errors.New("the first failure")
    }, eventcontract.ListenerConfig{Priority: 20})
    first.AddListener("e", func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
        _, forwardErr := second.Dispatch(runtimeInstance, eventValue)

        return forwardErr
    }, eventcontract.ListenerConfig{Priority: 10, Tags: []string{"forward"}})

    _, _ = first.Dispatch(newEventDispatcherAdapterTestRuntime(t), NewEvent("e", nil, clockInstance.Now()))

    if nil != readByTheSecond {
        t.Fatalf("expected the second dispatch's listener to read no prior failure, got %v", readByTheSecond)
    }
}

func TestEventDispatcher_AnEventDispatchedAlreadyStoppedNamesTheStopBeforeTheDispatch(t *testing.T) {
    dispatcher, clockInstance := testNewEventDispatcher()

    requiredRan := false
    dispatcher.AddListener(
        "e",
        func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
            requiredRan = true

            return nil
        },
        eventcontract.ListenerConfig{Failure: eventcontract.ListenerFailureConfig{Required: true}},
    )

    stoppedEvent := NewEvent("e", nil, clockInstance.Now())
    stoppedEvent.StopPropagation()

    _, err := dispatcher.Dispatch(newEventDispatcherAdapterTestRuntime(t), stoppedEvent)
    if true == requiredRan {
        t.Fatalf("expected no listener to run for an event dispatched already stopped")
    }

    var exceptionErr *exception.Error
    if _, ok := err.(*RequiredListenerSkippedError); false == ok || false == errors.As(err, &exceptionErr) {
        t.Fatalf("expected a RequiredListenerSkippedError, got: %T (%v)", err, err)
    }

    if StoppedBeforeDispatch != exceptionErr.Context()["stoppedByListener"] {
        t.Fatalf("expected the stop named as before the dispatch, got %#v", exceptionErr.Context()["stoppedByListener"])
    }
}

type guardRecordingPayload struct {
    steps []string
}

func (instance *guardRecordingPayload) EnterAfterFailureListener(token eventseam.Token, listener eventseam.AfterFailureListener) func() {
    door := "closed"
    if true == listener.ReplacesResponse {
        door = "open"
    }

    instance.steps = append(instance.steps, "enter "+listener.EventName+" "+listener.ListenerName+" "+door)

    return func() {
        instance.steps = append(instance.steps, "leave "+listener.ListenerName)
    }
}

func recordingListener(payload *guardRecordingPayload, name string, err error) eventcontract.EventListener {
    return func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
        payload.steps = append(payload.steps, "run "+name)

        return err
    }
}

func TestDispatch_AnnouncesEachAfterFailureListenerToAGuardingPayload(t *testing.T) {
    dispatcher, clockInstance := testNewEventDispatcher()
    payload := &guardRecordingPayload{}

    dispatcher.DeclareEvent("e", eventcontract.EventConfig{TagsToRunAfterFailure: []string{"t"}})
    dispatcher.AddListener("e", recordingListener(payload, "ahead", nil), eventcontract.ListenerConfig{Priority: 50, Name: "ahead", Tags: []string{"t"}})
    dispatcher.AddListener("e", recordingListener(payload, "failing", errors.New("failure")), eventcontract.ListenerConfig{Priority: 40, Name: "failing"})
    dispatcher.AddListener("e", recordingListener(payload, "A", nil), eventcontract.ListenerConfig{Priority: 30, Name: "A", Tags: []string{"t"}, Failure: eventcontract.ListenerFailureConfig{ReplacesResponseAfterFailure: true}})
    dispatcher.AddListener("e", recordingListener(payload, "untagged", nil), eventcontract.ListenerConfig{Priority: 20, Name: "untagged"})
    dispatcher.AddListener("e", recordingListener(payload, "B", nil), eventcontract.ListenerConfig{Priority: 10, Name: "B", Tags: []string{"t"}})

    _, _ = dispatcher.Dispatch(newEventDispatcherAdapterTestRuntime(t), NewEvent("e", payload, clockInstance.Now()))

    expected := "run ahead|run failing|enter e A open|run A|leave A|enter e B closed|run B|leave B"
    if expected != strings.Join(payload.steps, "|") {
        t.Fatalf("expected %q, got %q", expected, strings.Join(payload.steps, "|"))
    }

    clean := &guardRecordingPayload{}
    cleanDispatcher, _ := testNewEventDispatcher()
    cleanDispatcher.DeclareEvent("e", eventcontract.EventConfig{TagsToRunAfterFailure: []string{"t"}})
    cleanDispatcher.AddListener("e", recordingListener(clean, "A", nil), eventcontract.ListenerConfig{Name: "A", Tags: []string{"t"}, Failure: eventcontract.ListenerFailureConfig{ReplacesResponseAfterFailure: true}})

    _, _ = cleanDispatcher.Dispatch(newEventDispatcherAdapterTestRuntime(t), NewEvent("e", clean, clockInstance.Now()))

    if "run A" != strings.Join(clean.steps, "|") {
        t.Fatalf("expected no announcement in a clean dispatch, got %q", strings.Join(clean.steps, "|"))
    }
}

func TestDispatch_LeavesTheGuardWhenAnAfterFailureListenerPanicsOrExits(t *testing.T) {
    dispatcher, clockInstance := testNewEventDispatcher()
    payload := &guardRecordingPayload{}

    dispatcher.DeclareEvent("e", eventcontract.EventConfig{TagsToRunAfterFailure: []string{"t"}})
    dispatcher.AddListener("e", recordingListener(payload, "failing", errors.New("failure")), eventcontract.ListenerConfig{Priority: 20, Name: "failing"})
    dispatcher.AddListener("e", func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
        panic("the tagged listener panicked")
    }, eventcontract.ListenerConfig{Priority: 10, Name: "panicking", Tags: []string{"t"}})

    _, err := dispatcher.Dispatch(newEventDispatcherAdapterTestRuntime(t), NewEvent("e", payload, clockInstance.Now()))

    if nil == err || "run failing|enter e panicking closed|leave panicking" != strings.Join(payload.steps, "|") {
        t.Fatalf("expected the panicking listener left and its failure joined, got %q and %v", strings.Join(payload.steps, "|"), err)
    }

    exiting := &guardRecordingPayload{}
    exitingDispatcher, _ := testNewEventDispatcher()
    exitingDispatcher.DeclareEvent("e", eventcontract.EventConfig{TagsToRunAfterFailure: []string{"t"}})
    exitingDispatcher.AddListener("e", recordingListener(exiting, "failing", errors.New("failure")), eventcontract.ListenerConfig{Priority: 20, Name: "failing"})
    exitingDispatcher.AddListener("e", func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
        exception.Exit(exception.NewExitError(3, exception.NewError("the command is done", nil, nil)))

        return nil
    }, eventcontract.ListenerConfig{Priority: 10, Name: "exiting", Tags: []string{"t"}})

    func() {
        defer func() {
            recoveredValue := recover()
            if _, isExit := recoveredValue.(*exception.ExitError); false == isExit {
                t.Fatalf("expected the exit to pass through, got %v", recoveredValue)
            }
        }()

        _, _ = exitingDispatcher.Dispatch(newEventDispatcherAdapterTestRuntime(t), NewEvent("e", exiting, clockInstance.Now()))
    }()

    if "run failing|enter e exiting closed|leave exiting" != strings.Join(exiting.steps, "|") {
        t.Fatalf("expected the exiting listener left, got %q", strings.Join(exiting.steps, "|"))
    }
}

func TestDispatch_APayloadThatGuardsNothingIsDispatchedUnchanged(t *testing.T) {
    for name, payload := range map[string]any{"plain": "payload", "nil": nil, "typed nil guard": (*guardRecordingPayload)(nil)} {
        dispatcher, clockInstance := testNewEventDispatcher()
        dispatcher.DeclareEvent("e", eventcontract.EventConfig{TagsToRunAfterFailure: []string{"t"}})
        dispatcher.AddListener("e", func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
            return errors.New("failure")
        }, eventcontract.ListenerConfig{Priority: 20})

        ran := false
        dispatcher.AddListener("e", func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
            ran = true

            return nil
        }, eventcontract.ListenerConfig{Priority: 10, Tags: []string{"t"}, Failure: eventcontract.ListenerFailureConfig{ReplacesResponseAfterFailure: true}})

        if _, err := dispatcher.Dispatch(newEventDispatcherAdapterTestRuntime(t), NewEvent("e", payload, clockInstance.Now())); nil == err || false == ran {
            t.Fatalf("%s: expected the tagged listener to run and the failure answered, got ran %v and %v", name, ran, err)
        }
    }
}

func TestRegisteredEvents_ReportsReplacesResponseAfterFailure(t *testing.T) {
    for _, door := range []bool{true, false} {
        dispatcher, _ := testNewEventDispatcher()
        adapter := NewEventDispatcherAdapter(dispatcher)

        adapter.AddListener("e", func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
            return nil
        }, eventcontract.ListenerConfig{Tags: []string{"t"}, Failure: eventcontract.ListenerFailureConfig{ReplacesResponseAfterFailure: door}})

        for name, registeredEvents := range map[string][]eventcontract.RegisteredEvent{"dispatcher": dispatcher.RegisteredEvents(), "adapter": adapter.RegisteredEvents()} {
            if 1 != len(registeredEvents) || 1 != len(registeredEvents[0].Listeners) || door != registeredEvents[0].Listeners[0].Config.Failure.ReplacesResponseAfterFailure {
                t.Fatalf("%s: expected the door reported as %v, got %+v", name, door, registeredEvents)
            }
        }
    }
}

func fullListenerConfig(priority int, name string) eventcontract.ListenerConfig {
    return eventcontract.ListenerConfig{
        Priority: priority,
        Name:     name,
        Tags:     []string{"cache"},
        Failure: eventcontract.ListenerFailureConfig{
            Required:                     true,
            MaySkipRequiredListeners:     true,
            ReplacesResponseAfterFailure: true,
        },
    }
}

func registeredListenersOf(registeredEvents []eventcontract.RegisteredEvent, eventName string) []eventcontract.RegisteredListener {
    for _, registeredEvent := range registeredEvents {
        if eventName == registeredEvent.EventName {
            return registeredEvent.Listeners
        }
    }

    return nil
}

func TestRegisteredEvents_CarryTheConfigEachRegistrationDeclared(t *testing.T) {
    for _, adapted := range []bool{false, true} {
        dispatcher, _ := testNewEventDispatcher()
        var target eventcontract.EventDispatcher = dispatcher
        if true == adapted {
            target = NewEventDispatcherAdapter(dispatcher)
        }

        target.AddListener("added", testNoopEventListener, fullListenerConfig(7, "named"))
        target.InstallFloorListener("floored", testNoopEventListener, fullListenerConfig(-100, ""))
        target.AddSubscriber(&testSubscriber{events: map[string][]eventcontract.SubscribedEvent{
            "subscribed": {NewSubscribedEvent(testNoopEventListener, fullListenerConfig(3, ""))},
        }})

        registeredEvents := target.RegisteredEvents()
        for eventName, expected := range map[string]eventcontract.ListenerConfig{
            "added":      fullListenerConfig(7, "named"),
            "floored":    fullListenerConfig(-100, ""),
            "subscribed": fullListenerConfig(3, ""),
        } {
            listeners := registeredListenersOf(registeredEvents, eventName)
            if 1 != len(listeners) {
                t.Fatalf("adapted %v %s: expected one listener, got %+v", adapted, eventName, listeners)
            }

            reported := listeners[0].Config
            if expected.Priority != reported.Priority || expected.Name != reported.Name || "cache" != strings.Join(reported.Tags, ",") || expected.Failure != reported.Failure {
                t.Fatalf("adapted %v %s: expected %+v, got %+v", adapted, eventName, expected, reported)
            }

            if "" == listeners[0].ListenerName || ("" == expected.Name && "named" == listeners[0].ListenerName) {
                t.Fatalf("adapted %v %s: expected the resolved name beside the declared one, got %q", adapted, eventName, listeners[0].ListenerName)
            }
        }
    }
}

func TestRegisteredEvents_TheReportedConfigIsACopy(t *testing.T) {
    for _, adapted := range []bool{false, true} {
        dispatcher, _ := testNewEventDispatcher()
        var target eventcontract.EventDispatcher = dispatcher
        if true == adapted {
            target = NewEventDispatcherAdapter(dispatcher)
        }

        target.AddListener("e", testNoopEventListener, eventcontract.ListenerConfig{Tags: []string{"cache"}})
        target.DeclareEvent("e", eventcontract.EventConfig{TagsToRunAfterFailure: []string{"cache"}})

        first := target.RegisteredEvents()
        first[0].Listeners[0].Config.Tags[0] = "changed"
        first[0].Config.TagsToRunAfterFailure[0] = "changed"

        second := target.RegisteredEvents()
        if "cache" != second[0].Listeners[0].Config.Tags[0] || "cache" != second[0].Config.TagsToRunAfterFailure[0] || false == second[0].Listeners[0].RunsAfterFailure {
            t.Fatalf("adapted %v: expected a write to a report to reach no later report, got %+v", adapted, second)
        }
    }
}

func TestRegisteredEvents_AnUndeclaredEventReportsEmptyTagLists(t *testing.T) {
    dispatcher, _ := testNewEventDispatcher()
    dispatcher.AddListener("e", testNoopEventListener, eventcontract.ListenerConfig{})

    encoded, encodeErr := json.Marshal(dispatcher.RegisteredEvents())
    if nil != encodeErr {
        t.Fatalf("unexpected encode error: %v", encodeErr)
    }

    if false == strings.Contains(string(encoded), `"config":{"tagsToRunAfterFailure":[]}`) || false == strings.Contains(string(encoded), `"tags":[]`) {
        t.Fatalf("expected empty lists, not null, got %s", encoded)
    }
}
