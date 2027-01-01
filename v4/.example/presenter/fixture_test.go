package presenter

import (
    "context"
    "io"
    "testing"

    melodyconfig "github.com/precision-soft/melody/v4/config"
    melodyconfigcontract "github.com/precision-soft/melody/v4/config/contract"
    melodycontainer "github.com/precision-soft/melody/v4/container"
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
    melodyruntime "github.com/precision-soft/melody/v4/container/runtime"
    melodyhttpcontract "github.com/precision-soft/melody/v4/http/contract"
)

type stubEnvironmentSource struct {
    values map[string]string
}

func (instance *stubEnvironmentSource) Load(ctx context.Context) (map[string]string, error) {
    return instance.values, nil
}

type containerRuntime struct {
    melodycontainercontract.Runtime
    serviceContainer melodycontainercontract.Container
}

func runtimeForEnvironment(t *testing.T, environmentName string) *containerRuntime {
    t.Helper()

    return runtimeForEnvironmentValues(t, map[string]string{
        melodyconfig.EnvironmentNameKey: environmentName,
        melodyconfig.SecretKey:          "example-test-framework-secret-0123456789",
    })
}

func runtimeForEnvironmentValues(t *testing.T, values map[string]string) *containerRuntime {
    t.Helper()

    source := &stubEnvironmentSource{values: values}

    environment, environmentErr := melodyconfig.NewEnvironment(context.Background(), source)
    if nil != environmentErr {
        t.Fatalf("new environment: %v", environmentErr)
    }

    configuration, configurationErr := melodyconfig.NewConfiguration(environment, "/tmp/melody", melodyconfig.ConfigurationConfig{})
    if nil != configurationErr {
        t.Fatalf("new configuration: %v", configurationErr)
    }

    containerInstance := melodycontainer.NewContainer(melodycontainer.ContainerConfig{})

    registerErr := melodycontainer.Register[melodyconfigcontract.Configuration](
        containerInstance,
        melodyconfig.ServiceConfig,
        func(resolver melodycontainercontract.Resolver) (melodyconfigcontract.Configuration, error) {
            return configuration, nil
        },
        melodycontainer.RegisterOptions{},
    )
    if nil != registerErr {
        t.Fatalf("register configuration: %v", registerErr)
    }

    return &containerRuntime{
        Runtime:          melodyruntime.NewRequest(context.Background(), containerInstance.NewScope()),
        serviceContainer: containerInstance,
    }
}

func responseBodyOf(t *testing.T, response melodyhttpcontract.Response) string {
    t.Helper()

    reader := response.BodyReader()
    if nil == reader {
        return ""
    }

    body, readErr := io.ReadAll(reader)
    if nil != readErr {
        t.Fatalf("read body: %v", readErr)
    }

    return string(body)
}
