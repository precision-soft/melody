package amqp

import (
    "reflect"
    "context"
    "errors"
    "fmt"
    "strings"
    "testing"
    "time"

    melodyconfig "github.com/precision-soft/melody/v4/config"
    amqp091 "github.com/rabbitmq/amqp091-go"

    "github.com/precision-soft/melody/v4/bound"
    "github.com/precision-soft/melody/v4/container"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/container/runtime"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
)

type recordingRegistrar struct {
    names   []string
    options []containercontract.RegisterOptions
}

func (instance *recordingRegistrar) RegisterService(serviceName string, provider any, options containercontract.RegisterOptions) {
    instance.names = append(instance.names, serviceName)
    instance.options = append(instance.options, options)
}

func (instance *recordingRegistrar) has(serviceName string) bool {
    for _, name := range instance.names {
        if serviceName == name {
            return true
        }
    }

    return false
}

func TestRegisterConnectionServiceUsesConnectionName(t *testing.T) {
    registrar := &recordingRegistrar{}

    registerConnectionService(registrar, nil, containercontract.RegisterOptions{})

    if false == registrar.has(ServiceConnection) {
        t.Fatalf("expected %q to be registered, got %v", ServiceConnection, registrar.names)
    }
}

func TestRegisterTransportServiceUsesGivenName(t *testing.T) {
    registrar := &recordingRegistrar{}

    registerTransportService(registrar, "async", nil)

    if false == registrar.has("async") {
        t.Fatalf("expected %q to be registered, got %v", "async", registrar.names)
    }
}

func TestRegisterConnectionAndTransportService_AreNotWalkedAndTheTransportClosesBeforeTheConnection(t *testing.T) {
    registrar := &recordingRegistrar{}

    registerConnectionService(registrar, nil, containercontract.RegisterOptions{})
    registerTransportService(registrar, "async", nil)

    if false == registrar.options[0].TeardownReflectionDisabled || false == registrar.options[1].TeardownReflectionDisabled {
        t.Fatalf("expected neither the connection nor the transport walked, got %+v", registrar.options)
    }

    if 1 != len(registrar.options[1].OptionalTeardownDependencyNames) || ServiceConnection != registrar.options[1].OptionalTeardownDependencyNames[0] {
        t.Fatalf("expected the transport ordered before the connection, got %v", registrar.options[1].OptionalTeardownDependencyNames)
    }
}

type containerRegistrar struct {
    serviceContainer containercontract.Container
}

func (instance *containerRegistrar) Environment() string {
    return melodyconfig.EnvironmentDevelopment
}

func (instance *containerRegistrar) RegisterService(serviceName string, provider any, options containercontract.RegisterOptions) {
    instance.serviceContainer.MustRegister(serviceName, provider, options)
}

func (instance *containerRegistrar) Register(serviceName string, provider any, options containercontract.RegisterOptions) error {
    return instance.serviceContainer.Register(serviceName, provider, options)
}

func (instance *containerRegistrar) MustRegister(serviceName string, provider any, options containercontract.RegisterOptions) {
    instance.serviceContainer.MustRegister(serviceName, provider, options)
}

func (instance *containerRegistrar) ReservePhaseService(serviceName string, kind containercontract.Kind) error {
    return instance.serviceContainer.ReservePhaseService(serviceName, kind)
}

func (instance *containerRegistrar) ReservePhaseServiceType(serviceName string, serviceType reflect.Type) error {
    return nil
}

func TestRegisterConnectionService_TheContainerClosesTheConnectionUnderItsDeadlineWhileTheClientShutdownIsStalled(t *testing.T) {
    wedge := wedgeAPublishOnAFakeBroker(t)
    wedge.beginClientShutdown(t)

    serviceContainer := container.NewContainer(container.ContainerConfig{})
    registerConnectionService(&containerRegistrar{serviceContainer: serviceContainer}, func(resolver containercontract.Resolver) (*Connection, error) {
        return NewConnection(wedge.connection, ConnectionConfig{}), nil
    }, containercontract.RegisterOptions{})

    if wedge.connection != ConnectionMustFromResolver(t.Context(), serviceContainer).Raw() {
        t.Fatal("expected the registered connection resolved as itself")
    }

    deadline := 300 * time.Millisecond
    closeContext, cancel := context.WithTimeout(context.Background(), deadline)
    defer cancel()

    closed := make(chan error, 1)
    go func() {
        closed <- serviceContainer.(containercontract.ContextCloser).CloseWithContext(closeContext)
    }()

    select {
    case closeErr := <-closed:
        if nil == closeErr || false == strings.Contains(closeErr.Error(), "failed to close container services") {
            t.Fatalf("expected the close that did not return reported as a failed close, got %v", closeErr)
        }
    case <-time.After(deadline + 2*time.Second):
        t.Fatalf("the container's close did not return within the deadline %s plus two seconds; the connection is closed through its plain Close", deadline)
    }
}

func TestRegisterConnectionService_TheConfiguredCloseTimeoutBoundsTheStretchUnderNoDeadline(t *testing.T) {
    wedge := wedgeAPublishOnAFakeBroker(t)
    wedge.beginClientShutdown(t)

    serviceContainer := container.NewContainer(container.ContainerConfig{})
    registerConnectionService(&containerRegistrar{serviceContainer: serviceContainer}, func(resolver containercontract.Resolver) (*Connection, error) {
        return NewConnection(wedge.connection, ConnectionConfig{CloseTimeout: bound.Of(100 * time.Millisecond)}), nil
    }, containercontract.RegisterOptions{})
    ConnectionMustFromResolver(t.Context(), serviceContainer)

    closed := make(chan error, 1)
    go func() {
        closed <- serviceContainer.(containercontract.ContextCloser).CloseWithContext(context.Background())
    }()

    select {
    case <-closed:
    case <-time.After(5 * time.Second):
        t.Fatal("the close under no deadline must end within the configured close timeout, not the 30s default")
    }
}

func TestConnectionMustFromRuntime_AnswersTheSiblingsInstanceThroughTheRuntimesScope(t *testing.T) {
    first := NewConnection(&amqp091.Connection{}, ConnectionConfig{})
    second := NewConnection(&amqp091.Connection{}, ConnectionConfig{})

    serviceContainer := container.NewContainer(container.ContainerConfig{})
    registerConnectionService(&containerRegistrar{serviceContainer: serviceContainer}, func(resolver containercontract.Resolver) (*Connection, error) {
        return first, nil
    }, containercontract.RegisterOptions{})

    runtimeInstance := runtime.NewRequest(t.Context(), serviceContainer.NewScope())
    if first != ConnectionMustFromRuntime(runtimeInstance) || first != ConnectionMustFromResolver(runtimeInstance.Context(), runtimeInstance.Scope()) {
        t.Fatalf("expected the runtime form to answer the resolver form's instance")
    }

    overridden := serviceContainer.NewScope()
    overridden.MustOverrideProtectedInstance(ServiceConnection, second, containercontract.OverrideOptions{})

    if second != ConnectionMustFromRuntime(runtime.NewRun(t.Context(), overridden)) {
        t.Fatalf("expected the runtime form to resolve through the runtime's scope")
    }
}

func TestConnectionMustFromRuntime_PanicsOnANilRuntimeAndAnUnregisteredService(t *testing.T) {
    for _, probe := range []struct {
        name     string
        runtime  containercontract.Runtime
        expected string
    }{
        {"nil runtime", nil, "runtime may not be nil"},
        {"unregistered", runtime.NewRequest(t.Context(), container.NewContainer(container.ContainerConfig{}).NewScope()), "service is not registered"},
        {"unregistered names the service", runtime.NewRequest(t.Context(), container.NewContainer(container.ContainerConfig{}).NewScope()), ServiceConnection},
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

            _ = ConnectionMustFromRuntime(probe.runtime)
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

        if contextual, ok := current.(interface{ Context() exceptioncontract.Context }); true == ok {
            builder.WriteString(fmt.Sprint(contextual.Context()))
        }

        builder.WriteString("\n")
        current = errors.Unwrap(current)
    }

    return builder.String()
}

type twinContextKey struct{}

func TestConnectionMustFromRuntime_ResolvesUnderTheRuntimesContext(t *testing.T) {
    serviceContainer := container.NewContainer(container.ContainerConfig{})

    var seen any
    connection := NewConnection(&amqp091.Connection{}, ConnectionConfig{})
    container.MustRegister[*Connection](serviceContainer, ServiceConnection, func(resolver containercontract.Resolver) (*Connection, error) {
        seen = resolver.Runtime().Context().Value(twinContextKey{})

        return connection, nil
    }, containercontract.RegisterOptions{TeardownReflectionDisabled: true})

    runtimeInstance := runtime.NewRun(context.WithValue(t.Context(), twinContextKey{}, "run"), serviceContainer.NewScope())
    if connection != ConnectionMustFromRuntime(runtimeInstance) || "run" != seen {
        t.Fatalf("expected the connection resolved under the runtime's context, the provider read %v", seen)
    }
}
