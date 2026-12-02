package serializer

import (
    "errors"
    "context"
    "strings"
    "testing"

    "github.com/precision-soft/melody/v4/container"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/container/runtime"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
    serializercontract "github.com/precision-soft/melody/v4/serializer/contract"
)

func TestSoftResolvers_AnswerTheRegisteredServices(t *testing.T) {
    serviceContainer := container.NewContainer(container.ContainerConfig{})

    registeredSerializer := NewJsonSerializer()
    registerSerializerErr := serviceContainer.Register(
        ServiceSerializer,
        func(resolver containercontract.Resolver) (serializercontract.Serializer, error) {
            return registeredSerializer, nil
        },
        container.RegisterOptions{},
    )
    if nil != registerSerializerErr {
        t.Fatalf("unexpected register error: %v", registerSerializerErr)
    }

    registeredManager, managerErr := NewSerializerManager(map[string]serializercontract.Serializer{
        MimeApplicationJson: registeredSerializer,
    }, SerializerManagerConfig{})
    if nil != managerErr {
        t.Fatalf("unexpected manager error: %v", managerErr)
    }

    registerManagerErr := serviceContainer.Register(
        ServiceSerializerManager,
        func(resolver containercontract.Resolver) (*SerializerManager, error) {
            return registeredManager, nil
        },
        container.RegisterOptions{},
    )
    if nil != registerManagerErr {
        t.Fatalf("unexpected register error: %v", registerManagerErr)
    }

    runtimeInstance := runtime.NewRun(context.Background(), serviceContainer.NewScope())

    if resolved, resolveErr := SerializerFromRuntime(runtimeInstance); nil != resolveErr || registeredSerializer != resolved {
        t.Fatalf("expected the registered serializer to be handed back")
    }

    if resolved, resolveErr := SerializerManagerFromRuntime(runtimeInstance); nil != resolveErr || registeredManager != resolved {
        t.Fatalf("expected the registered serializer manager to be handed back")
    }
}

func TestMustResolvers_HandBackTheRegisteredServices(t *testing.T) {
    serviceContainer := container.NewContainer(container.ContainerConfig{})

    registeredSerializer := NewJsonSerializer()
    registerSerializerErr := serviceContainer.Register(
        ServiceSerializer,
        func(resolver containercontract.Resolver) (serializercontract.Serializer, error) {
            return registeredSerializer, nil
        },
        container.RegisterOptions{},
    )
    if nil != registerSerializerErr {
        t.Fatalf("unexpected register error: %v", registerSerializerErr)
    }

    registeredManager, managerErr := NewSerializerManager(map[string]serializercontract.Serializer{
        MimeApplicationJson: registeredSerializer,
    }, SerializerManagerConfig{})
    if nil != managerErr {
        t.Fatalf("unexpected manager error: %v", managerErr)
    }

    registerManagerErr := serviceContainer.Register(
        ServiceSerializerManager,
        func(resolver containercontract.Resolver) (*SerializerManager, error) {
            return registeredManager, nil
        },
        container.RegisterOptions{},
    )
    if nil != registerManagerErr {
        t.Fatalf("unexpected register error: %v", registerManagerErr)
    }

    runtimeInstance := runtime.NewRun(context.Background(), serviceContainer.NewScope())

    if registeredSerializer != SerializerMustFromRuntime(runtimeInstance) {
        t.Fatalf("expected the registered serializer to be handed back")
    }

    if registeredManager != SerializerManagerMustFromRuntime(runtimeInstance) {
        t.Fatalf("expected the registered serializer manager to be handed back")
    }
}

/* both doors panic with the same message, so the service name in the context is what is asserted */
func TestSerializerMustFromRuntime_PanicsNamingTheServiceItAskedFor(t *testing.T) {
    assertMustResolverPanicsForService(t, ServiceSerializer, func(runtimeInstance containercontract.Runtime) {
        _ = SerializerMustFromRuntime(runtimeInstance)
    })
}

func TestSerializerManagerMustFromRuntime_PanicsNamingTheServiceItAskedFor(t *testing.T) {
    assertMustResolverPanicsForService(t, ServiceSerializerManager, func(runtimeInstance containercontract.Runtime) {
        _ = SerializerManagerMustFromRuntime(runtimeInstance)
    })
}

func assertMustResolverPanicsForService(t *testing.T, expectedServiceName string, callback func(runtimeInstance containercontract.Runtime)) {
    t.Helper()

    serviceContainer := container.NewContainer(container.ContainerConfig{})
    runtimeInstance := runtime.NewRun(context.Background(), serviceContainer.NewScope())

    defer func() {
        t.Helper()

        recoveredValue := recover()
        if nil == recoveredValue {
            t.Fatalf("expected the missing service %q to panic", expectedServiceName)
        }

        recoveredErr, isContextual := recoveredValue.(interface {
            error
            Context() exceptioncontract.Context
        })
        if false == isContextual {
            t.Fatalf("expected a contextual error panic value, got %#v", recoveredValue)
        }

        if false == strings.Contains(recoveredErr.Error(), "service is not registered") {
            t.Fatalf("unexpected panic message: %q", recoveredErr.Error())
        }

        if expectedServiceName != recoveredErr.Context()["serviceName"] {
            t.Fatalf(
                "expected the panic to name %q, got %v",
                expectedServiceName,
                recoveredErr.Context()["serviceName"],
            )
        }
    }()

    callback(runtimeInstance)
}

func TestSoftResolvers_AnswerTheErrorFromAContainerThatHasNone(t *testing.T) {
    runtimeInstance := runtime.NewRun(context.Background(), container.NewContainer(container.ContainerConfig{}).NewScope())

    if resolved, resolveErr := SerializerFromRuntime(runtimeInstance); nil != resolved || false == errors.Is(resolveErr, container.ErrServiceNotRegistered) {
        t.Fatalf("expected no serializer and the not-registered error, got %v %v", resolved, resolveErr)
    }

    if resolved, resolveErr := SerializerManagerFromRuntime(runtimeInstance); nil != resolved || false == errors.Is(resolveErr, container.ErrServiceNotRegistered) {
        t.Fatalf("expected no serializer manager and the not-registered error, got %v %v", resolved, resolveErr)
    }
}

func TestSerializerFromRuntime_RefusesATypedNilSerializer(t *testing.T) {
    serviceContainer := container.NewContainer(container.ContainerConfig{})

    registerErr := serviceContainer.Register(
        ServiceSerializer,
        func(resolver containercontract.Resolver) (serializercontract.Serializer, error) {
            return (*JsonSerializer)(nil), nil
        },
        container.RegisterOptions{},
    )
    if nil != registerErr {
        t.Fatalf("unexpected register error: %v", registerErr)
    }

    runtimeInstance := runtime.NewRun(context.Background(), serviceContainer.NewScope())

    resolvedSerializer, resolveErr := SerializerFromRuntime(runtimeInstance)
    if nil != resolvedSerializer || nil == resolveErr {
        t.Fatalf("expected the typed-nil serializer to be refused, got %T", resolvedSerializer)
    }
}

