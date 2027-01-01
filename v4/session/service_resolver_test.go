package session

import (
    "context"
    "testing"
    "time"

    "github.com/precision-soft/melody/v4/bound"
    "github.com/precision-soft/melody/v4/container"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/container/runtime"
    sessioncontract "github.com/precision-soft/melody/v4/session/contract"
)

func TestSessionServiceResolvers_ResolveTheDeclaredServiceNames(t *testing.T) {
    if "service.session.manager" != ServiceSessionManager {
        t.Fatalf("the session manager service name is a cross-package contract, got %q", ServiceSessionManager)
    }

    if "service.session.storage" != ServiceSessionStorage {
        t.Fatalf("the session storage service name is a cross-package contract, got %q", ServiceSessionStorage)
    }

    serviceContainer := container.NewContainer(container.ContainerConfig{})

    storage := NewInMemoryStorage(InMemoryStorageConfig{})
    defer storage.CloseWithContext(context.Background())

    managerInstance := NewManager(storage, ManagerConfig{Ttl: bound.Of(time.Hour)})

    registerErr := serviceContainer.Register(
        ServiceSessionStorage,
        func(resolver containercontract.Resolver) (sessioncontract.Storage, error) {
            return storage, nil
        },
        container.RegisterOptions{},
    )
    if nil != registerErr {
        t.Fatalf("unexpected storage register error: %v", registerErr)
    }

    registerErr = serviceContainer.Register(
        ServiceSessionManager,
        func(resolver containercontract.Resolver) (sessioncontract.Manager, error) {
            return managerInstance, nil
        },
        container.RegisterOptions{},
    )
    if nil != registerErr {
        t.Fatalf("unexpected manager register error: %v", registerErr)
    }

    if managerInstance != SessionManagerMustFromResolver(t.Context(), serviceContainer) {
        t.Fatalf("expected the manager door to resolve the declared service")
    }

    if storage != SessionStorageMustFromResolver(t.Context(), serviceContainer) {
        t.Fatalf("expected the storage resolver door to resolve the declared service")
    }

    if managerInstance != SessionManagerMustFromRuntime(runtime.NewRequest(t.Context(), serviceContainer.NewScope())) {
        t.Fatalf("expected the manager runtime door to resolve the declared service")
    }
}

func TestSessionServiceResolvers_PanicWhenNothingIsRegistered(t *testing.T) {
    serviceContainer := container.NewContainer(container.ContainerConfig{})

    defer func() {
        if nil == recover() {
            t.Fatalf("expected the missing session storage to panic")
        }
    }()

    _ = SessionStorageMustFromResolver(t.Context(), serviceContainer)
}
