package openapi

import (
    "errors"
    "testing"

    "github.com/precision-soft/melody/v4/container"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/exception"
)

func TestInfoFromResolver_ReturnsEmptyWhenUnregistered(t *testing.T) {
    serviceContainer := container.NewContainer(container.ContainerConfig{})

    info, infoErr := InfoFromResolver(t.Context(), serviceContainer)

    if nil != infoErr || (Info{}) != info {
        t.Fatalf("expected an empty Info when none is registered, got %+v", info)
    }
}

func TestInfoFromResolver_ReturnsRegisteredInfo(t *testing.T) {
    serviceContainer := container.NewContainer(container.ContainerConfig{})

    expected := Info{Title: "Example API", Version: "1.2.3"}
    serviceContainer.MustRegister(ServiceOpenApiInfo, func(containercontract.Resolver) (Info, error) {
        return expected, nil
    }, container.RegisterOptions{})

    if info, infoErr := InfoFromResolver(t.Context(), serviceContainer); nil != infoErr || expected != info {
        t.Fatalf("expected the registered Info to be resolved, got %+v and %v", info, infoErr)
    }
}

func TestInfoFromResolver_AnswersTheErrorOfAnInfoThatCannotBeBuilt(t *testing.T) {
    serviceContainer := container.NewContainer(container.ContainerConfig{})

    providerFailure := errors.New("the info source is down")
    serviceContainer.MustRegister(ServiceOpenApiInfo, func(containercontract.Resolver) (Info, error) {
        return Info{}, providerFailure
    }, container.RegisterOptions{})

    info, infoErr := InfoFromResolver(t.Context(), serviceContainer)
    if false == exception.ChainIs(infoErr, providerFailure) || (Info{}) != info {
        t.Fatalf("expected the provider's failure answered, got %+v and %v", info, infoErr)
    }
}
