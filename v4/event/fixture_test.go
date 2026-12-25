package event

import (
    "context"
    "errors"
    "strings"
    "testing"

    "github.com/precision-soft/melody/v4/clock"
    clockcontract "github.com/precision-soft/melody/v4/clock/contract"
    "github.com/precision-soft/melody/v4/container"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/container/runtime"
    eventcontract "github.com/precision-soft/melody/v4/event/contract"
    "github.com/precision-soft/melody/v4/exception"
    "github.com/precision-soft/melody/v4/logging"
    loggingcontract "github.com/precision-soft/melody/v4/logging/contract"
)

func newEventDispatcherAdapterTestRuntime(t *testing.T) containercontract.Runtime {
    serviceContainer := container.NewContainer(container.ContainerConfig{})
    scope := serviceContainer.NewScope()

    err := serviceContainer.Register(
        logging.ServiceLogger,
        func(resolver containercontract.Resolver) (loggingcontract.Logger, error) {
            return logging.NewNopLogger(), nil
        },
        container.RegisterOptions{},
    )
    if nil != err {
        t.Fatalf("unexpected error: %v", err)
    }

    return runtime.NewRun(context.Background(), scope)
}

func newTagsTestRecorder() *tagsTestRecorder {
    return &tagsTestRecorder{
        ran:           make([]string, 0),
        priorFailures: make(map[string]error),
    }
}

func requireTagsTestPanic(t *testing.T, call func()) *exception.Error {
    t.Helper()

    var recovered any
    func() {
        defer func() { recovered = recover() }()

        call()
    }()

    var melodyError *exception.Error
    recoveredErr, isError := recovered.(error)
    if false == isError || false == errors.As(recoveredErr, &melodyError) {
        t.Fatalf("expected a melody error, got %v", recovered)
    }

    return melodyError
}

func testHasRegisteredEventWithListeners(registeredEvents []eventcontract.RegisteredEvent, eventName string) bool {
    for _, registeredEvent := range registeredEvents {
        if eventName == registeredEvent.EventName && 0 < len(registeredEvent.Listeners) {
            return true
        }
    }

    return false
}

func testNewEventDispatcher() (*EventDispatcher, clockcontract.Clock) {
    clockInstance := clock.NewSystemClock()
    dispatcher := NewEventDispatcher(EventDispatcherConfig{Clock: clockInstance})

    return dispatcher, clockInstance
}

func testNoopEventListener(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
    return nil
}

type testSubscriber struct {
    events map[string][]eventcontract.SubscribedEvent
}

func (instance *testSubscriber) SubscribedEvents() map[string][]eventcontract.SubscribedEvent {
    return instance.events
}

type testTwoEventSubscriber struct {
}

func (instance *testTwoEventSubscriber) SubscribedEvents() map[string][]eventcontract.SubscribedEvent {
    return map[string][]eventcontract.SubscribedEvent{
        "first": {
            NewSubscribedEvent(
                func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
                    return nil
                },
                eventcontract.ListenerConfig{},
            ),
        },
        "second": {
            NewSubscribedEvent(
                func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
                    return nil
                },
                eventcontract.ListenerConfig{},
            ),
        },
    }
}

type testValueSubscriber struct {
}

func (instance testValueSubscriber) SubscribedEvents() map[string][]eventcontract.SubscribedEvent {
    return map[string][]eventcontract.SubscribedEvent{
        "e": {
            NewSubscribedEvent(
                func(runtimeInstance containercontract.Runtime, eventValue eventcontract.Event) error {
                    return nil
                },
                eventcontract.ListenerConfig{},
            ),
        },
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
