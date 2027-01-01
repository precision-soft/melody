package outbox

import (
    "context"
    "errors"
    "fmt"
    "strings"
    "testing"

    "github.com/precision-soft/melody/v4/container"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/container/runtime"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
)

func TestOutboxServiceNames_AreTheRegisteredNames(t *testing.T) {
    if "service.outbox.store" != ServiceStore {
        t.Fatalf("expected the registered store name, got %q", ServiceStore)
    }

    if "service.outbox.relay" != ServiceRelay {
        t.Fatalf("expected the registered relay name, got %q", ServiceRelay)
    }
}

func TestStoreAndRelayReaders_AnswerWhatTheRegistrarsRegistered(t *testing.T) {
    serviceContainer := container.NewContainer(container.ContainerConfig{})

    store := &Store{}
    relay := newModuleTestRelay()

    serviceContainer.MustRegister(ServiceStore, func(resolver containercontract.Resolver) (*Store, error) {
        return store, nil
    }, container.RegisterOptions{})
    serviceContainer.MustRegister(ServiceRelay, func(resolver containercontract.Resolver) (*Relay, error) {
        return relay, nil
    }, container.RegisterOptions{})

    if store != StoreMustFromResolver(t.Context(), serviceContainer) {
        t.Fatal("expected the registered store from the container")
    }

    if relay != RelayMustFromResolver(t.Context(), serviceContainer) {
        t.Fatal("expected the registered relay from the container")
    }

    scope := serviceContainer.NewScope()

    if store != StoreMustFromResolver(t.Context(), scope) {
        t.Fatal("expected the registered store through a scope")
    }

    if relay != RelayMustFromResolver(t.Context(), scope) {
        t.Fatal("expected the registered relay through a scope")
    }
}

func TestStoreAndRelayReaders_PanicWhenUnregistered(t *testing.T) {
    for _, probe := range []struct {
        name string
        read func()
    }{
        {name: "store container", read: func() { _ = StoreMustFromResolver(t.Context(), container.NewContainer(container.ContainerConfig{})) }},
        {name: "store resolver", read: func() { _ = StoreMustFromResolver(t.Context(), container.NewContainer(container.ContainerConfig{}).NewScope()) }},
        {name: "relay container", read: func() { _ = RelayMustFromResolver(t.Context(), container.NewContainer(container.ContainerConfig{})) }},
        {name: "relay resolver", read: func() { _ = RelayMustFromResolver(t.Context(), container.NewContainer(container.ContainerConfig{}).NewScope()) }},
    } {
        func() {
            defer func() {
                if nil == recover() {
                    t.Fatalf("%s: expected the strict reader to panic when nothing is registered", probe.name)
                }
            }()

            probe.read()
        }()
    }
}

type twinContextKey struct{}

func TestStoreMustFromRuntime_AnswersTheSiblingsInstanceThroughTheRuntimesScope(t *testing.T) {
    first := &Store{}
    second := &Store{}

    seen := any(nil)

    serviceContainer := container.NewContainer(container.ContainerConfig{})
    container.MustRegister[*Store](serviceContainer, ServiceStore, func(resolver containercontract.Resolver) (*Store, error) {
        seen = resolver.Runtime().Context().Value(twinContextKey{})

        return first, nil
    }, containercontract.RegisterOptions{})

    runtimeInstance := runtime.NewRequest(context.WithValue(t.Context(), twinContextKey{}, "the caller's"), serviceContainer.NewScope())
    if first != StoreMustFromRuntime(runtimeInstance) || first != StoreMustFromResolver(runtimeInstance.Context(), runtimeInstance.Scope()) {
        t.Fatalf("expected the runtime form to answer the resolver form's instance")
    }

    if "the caller's" != seen {
        t.Fatalf("expected the provider to run under the runtime's context, read %v", seen)
    }

    overridden := serviceContainer.NewScope()
    overridden.MustOverrideProtectedInstance(ServiceStore, second, containercontract.OverrideOptions{})

    if second != StoreMustFromRuntime(runtime.NewRun(t.Context(), overridden)) {
        t.Fatalf("expected the runtime form to resolve through the runtime's scope")
    }
}

func TestStoreMustFromRuntime_PanicsOnANilRuntimeAndAnUnregisteredService(t *testing.T) {
    for _, probe := range []struct {
        name     string
        runtime  containercontract.Runtime
        expected string
    }{
        {"nil runtime", nil, "runtime may not be nil"},
        {"unregistered", runtime.NewRequest(t.Context(), container.NewContainer(container.ContainerConfig{}).NewScope()), "service is not registered"},
        {"unregistered names the service", runtime.NewRequest(t.Context(), container.NewContainer(container.ContainerConfig{}).NewScope()), ServiceStore},
    } {
        func() {
            defer func() {
                recovered := recover()
                if nil == recovered {
                    t.Fatalf("%s: expected a panic", probe.name)
                }

                if _, isError := recovered.(error); false == isError || false == strings.Contains(twinRecoveredText(recovered), probe.expected) {
                    t.Fatalf("%s: expected a panic naming %q, got %v", probe.name, probe.expected, recovered)
                }
            }()

            _ = StoreMustFromRuntime(probe.runtime)
        }()
    }
}

func twinRecoveredText(value any) string {
    builder := strings.Builder{}

    current, isError := value.(error)
    if false == isError {
        return fmt.Sprint(value)
    }

    for nil != current {
        builder.WriteString(current.Error())

        if contextual, ok := current.(interface {
            Context() exceptioncontract.Context
        }); true == ok {
            builder.WriteString(fmt.Sprint(contextual.Context()))
        }

        builder.WriteString("\n")
        current = errors.Unwrap(current)
    }

    return builder.String()
}
