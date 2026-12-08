package storage

import (
    "testing"

    "github.com/precision-soft/melody/v4/container"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/internal/testhelper"
    storagecontract "github.com/precision-soft/melody/v4/storage/contract"
)

func TestStorageServiceName_IsTheRegisteredName(t *testing.T) {
    if "service.storage.storage" != ServiceStorage {
        t.Fatalf("expected the registered service name, got %q", ServiceStorage)
    }
}

func TestStorageMustFromResolver_AnswerTheRegisteredService(t *testing.T) {
    serviceContainer := container.NewContainer(container.ContainerConfig{})

    expected := NewLocalStorage(t.TempDir(), LocalStorageConfig{})

    serviceContainer.MustRegister(
        ServiceStorage,
        func(resolver containercontract.Resolver) (storagecontract.Storage, error) {
            return expected, nil
        },
        container.RegisterOptions{},
    )

    if expected != StorageMustFromResolver(t.Context(), serviceContainer) {
        t.Fatalf("expected the registered service from the container")
    }

    if expected != StorageMustFromResolver(t.Context(), serviceContainer.NewScope()) {
        t.Fatalf("expected the registered service through a scope")
    }
}

func TestStorageMustFromResolver_PanicWhenUnregistered(t *testing.T) {
    for _, probe := range []struct {
        name string
        read func()
    }{
        {name: "container", read: func() { _ = StorageMustFromResolver(t.Context(), container.NewContainer(container.ContainerConfig{})) }},
        {name: "resolver", read: func() { _ = StorageMustFromResolver(t.Context(), container.NewContainer(container.ContainerConfig{}).NewScope()) }},
    } {
        t.Run(probe.name, func(t *testing.T) {
            testhelper.AssertPanicsWithError(t, probe.read, "service is not registered")
        })
    }
}
