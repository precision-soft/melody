package event

import (
    "context"
    "errors"
    "testing"
    "time"

    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/container/runtime"
    eventcontract "github.com/precision-soft/melody/v4/event/contract"
    "github.com/precision-soft/melody/v4/exception"
)

func TestEventDispatcher_ATaggedListenersRecordNamesTheCallersEventTypeAndItsWritesReachTheCallersEvent(t *testing.T) {
    dispatcher, clockInstance := testNewEventDispatcher()

    payload := &tagsTestPayload{}

    dispatcher.DeclareEvent("e", eventcontract.EventConfig{TagsToRunAfterFailure: []string{"cleanup"}})
    dispatcher.AddListener("e", func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error { return errors.New("failure") }, eventcontract.ListenerConfig{Priority: 30})
    dispatcher.AddListener(
        "e",
        func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
            eventValue.Payload().(*tagsTestPayload).written = true
            eventValue.StopPropagation()

            return errors.New("tagged failure")
        },
        eventcontract.ListenerConfig{Priority: 10, Tags: []string{"cleanup"}},
    )

    eventValue := NewEvent("e", payload, clockInstance.Now())

    _, err := dispatcher.Dispatch(newEventDispatcherAdapterTestRuntime(t), eventValue)

    if false == payload.written || false == eventValue.IsPropagationStopped() {
        t.Fatalf("expected the tagged listener's writes to reach the caller's event")
    }

    joined, isJoined := err.(interface{ Unwrap() []error })
    if false == isJoined || 2 != len(joined.Unwrap()) {
        t.Fatalf("expected two failures joined, got %v", err)
    }

    var taggedErr *exception.Error
    if false == errors.As(joined.Unwrap()[1], &taggedErr) || "*event.Event" != taggedErr.Context()["eventType"] {
        t.Fatalf("expected the tagged listener's record to name the caller's event type, got %v", joined.Unwrap()[1])
    }
}

type tagsTestPayload struct {
    written bool
}

type priorFailureTestEvent struct {
    *Event
}

func TestPriorFailureOf_AnAfterFailureListenerAssertsItsOwnEventTypeAndReadsTheFailure(t *testing.T) {
    dispatcher, clockInstance := testNewEventDispatcher()

    firstFailure := errors.New("first failure")
    eventValue := &priorFailureTestEvent{Event: NewEvent("e", nil, clockInstance.Now())}

    var received *priorFailureTestEvent
    var readFailure error

    dispatcher.DeclareEvent("e", eventcontract.EventConfig{TagsToRunAfterFailure: []string{TagRunsAfterFailure}})
    dispatcher.AddListener("e", func(runtimeInstance containercontract.Runtime, dispatched eventcontract.Event) error { return firstFailure }, eventcontract.ListenerConfig{Priority: 20})
    dispatcher.AddListener(
        "e",
        func(runtimeInstance containercontract.Runtime, dispatched eventcontract.Event) error {
            own, isOwn := dispatched.(*priorFailureTestEvent)
            if true == isOwn {
                received = own
            }

            readFailure = PriorFailureOf(runtimeInstance)

            return nil
        },
        eventcontract.ListenerConfig{Priority: 10, Tags: []string{TagRunsAfterFailure}},
    )

    callerRuntime := newEventDispatcherAdapterTestRuntime(t)

    _, err := dispatcher.Dispatch(callerRuntime, eventValue)
    if false == errors.Is(err, firstFailure) {
        t.Fatalf("expected the dispatch to answer the first failure, got %v", err)
    }

    if eventValue != received {
        t.Fatalf("expected the after-failure listener to assert the caller's own event type")
    }

    if false == errors.Is(readFailure, firstFailure) || err != readFailure {
        t.Fatalf("expected the after-failure listener to read the first failure, got %v", readFailure)
    }

    if nil != PriorFailureOf(callerRuntime) {
        t.Fatalf("expected the caller's runtime to carry no prior failure")
    }
}

func TestPriorFailureOf_AnswersNilForARuntimeNoDispatchHandedAndForNil(t *testing.T) {
    if nil != PriorFailureOf(nil) {
        t.Fatalf("expected nil for a nil runtime")
    }

    if nil != PriorFailureOf(newEventDispatcherAdapterTestRuntime(t)) {
        t.Fatalf("expected nil for a runtime no dispatch handed")
    }
}

func TestPriorFailureOf_ANestedDispatchReadsOnlyItsOwnFailureAndTheOuterOneKeepsItsOwn(t *testing.T) {
    dispatcher, clockInstance := testNewEventDispatcher()

    outerFailure := errors.New("outer failure")
    innerFailure := errors.New("inner failure")

    read := make(map[string]error)

    dispatcher.DeclareEvent("inner", eventcontract.EventConfig{TagsToRunAfterFailure: []string{TagRunsAfterFailure}})
    dispatcher.AddListener("inner", func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
        read["innerFirst"] = PriorFailureOf(runtimeInstance)

        return innerFailure
    }, eventcontract.ListenerConfig{Priority: 20})
    dispatcher.AddListener("inner", func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
        read["innerAfter"] = PriorFailureOf(runtimeInstance)

        return nil
    }, eventcontract.ListenerConfig{Priority: 10, Tags: []string{TagRunsAfterFailure}})

    dispatcher.DeclareEvent("outer", eventcontract.EventConfig{TagsToRunAfterFailure: []string{TagRunsAfterFailure}})
    dispatcher.AddListener("outer", func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
        return outerFailure
    }, eventcontract.ListenerConfig{Priority: 30})
    dispatcher.AddListener("outer", func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
        _, innerErr := dispatcher.Dispatch(runtimeInstance, NewEvent("inner", nil, time.Now()))
        read["innerAnswer"] = innerErr
        read["outerAfterTheInner"] = PriorFailureOf(runtimeInstance)

        return nil
    }, eventcontract.ListenerConfig{Priority: 20, Tags: []string{TagRunsAfterFailure}})
    dispatcher.AddListener("outer", func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
        read["outerLast"] = PriorFailureOf(runtimeInstance)

        return nil
    }, eventcontract.ListenerConfig{Priority: 10, Tags: []string{TagRunsAfterFailure}})

    _, err := dispatcher.Dispatch(newEventDispatcherAdapterTestRuntime(t), NewEvent("outer", nil, clockInstance.Now()))
    if false == errors.Is(err, outerFailure) || true == errors.Is(err, innerFailure) {
        t.Fatalf("expected the outer dispatch to answer its own failure only, got %v", err)
    }

    if nil != read["innerFirst"] {
        t.Fatalf("expected the inner dispatch's first listener to read no prior failure, got %v", read["innerFirst"])
    }

    if false == errors.Is(read["innerAfter"], innerFailure) || true == errors.Is(read["innerAfter"], outerFailure) {
        t.Fatalf("expected the inner after-failure listener to read the inner failure alone, got %v", read["innerAfter"])
    }

    if false == errors.Is(read["innerAnswer"], innerFailure) || true == errors.Is(read["innerAnswer"], outerFailure) {
        t.Fatalf("expected the inner dispatch to answer the inner failure, got %v", read["innerAnswer"])
    }

    if false == errors.Is(read["outerAfterTheInner"], outerFailure) || true == errors.Is(read["outerAfterTheInner"], innerFailure) || false == errors.Is(read["outerLast"], outerFailure) || true == errors.Is(read["outerLast"], innerFailure) {
        t.Fatalf("expected the outer listeners to read the outer failure alone, got %v and %v", read["outerAfterTheInner"], read["outerLast"])
    }
}

func TestPriorFailureOf_ADispatchStartedOverACarryingRuntimeReadsNone(t *testing.T) {
    dispatcher, clockInstance := testNewEventDispatcher()

    carrying := runtimeWithPriorFailure(runtime.WithContext(newEventDispatcherAdapterTestRuntime(t), context.Background()), errors.New("enclosing failure"))

    var read error = errors.New("not read")
    dispatcher.AddListener("e", func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
        read = PriorFailureOf(runtimeInstance)

        return nil
    }, eventcontract.ListenerConfig{})

    _, _ = dispatcher.Dispatch(carrying, NewEvent("e", nil, clockInstance.Now()))

    if nil != read {
        t.Fatalf("expected the dispatch's listener to read no prior failure, got %v", read)
    }
}
