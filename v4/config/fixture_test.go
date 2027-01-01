package config

import (
    "context"
    "errors"
    "fmt"
    "os"
    "path/filepath"
    "strings"
    "testing"

    configcontract "github.com/precision-soft/melody/v4/config/contract"
    "github.com/precision-soft/melody/v4/container"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/container/runtime"
    "github.com/precision-soft/melody/v4/exception"
)

func frameworkParameter(key string) string {
    if declared, isFrameworkKey := frameworkEnvironmentKeyIndex[key]; true == isFrameworkKey {
        return declared.Parameter
    }

    return key
}

func newOverriddenConfiguration(values map[string]string, keys []configcontract.EnvironmentKey, overrides map[string]string) (*Configuration, error) {
    environment, environmentErr := NewEnvironment(context.Background(), &testEnvironmentSource{values: values})
    if nil != environmentErr {
        return nil, environmentErr
    }

    return NewConfiguration(environment, "/tmp/melody", ConfigurationConfig{EnvironmentKeys: keys, ParameterOverrides: overrides, SecretNamePatterns: []string{}})
}

func contextOfError(t *testing.T, err error) map[string]any {
    t.Helper()

    exceptionError, ok := err.(*exception.Error)
    if false == ok {
        t.Fatalf("expected an *exception.Error, got %T", err)
    }

    return exceptionError.Context()
}

func assertContextOmitsSecret(t *testing.T, context map[string]any, secret string) {
    t.Helper()

    if _, present := context["value"]; true == present {
        t.Fatalf("error context must not embed the raw parameter value")
    }

    if true == strings.Contains(fmt.Sprintf("%v", context), secret) {
        t.Fatalf("error context leaked the inline credential: %v", context)
    }
}

func causeChain(err error) string {
    messages := ""
    for cause := err; nil != cause; cause = errors.Unwrap(cause) {
        messages = messages + cause.Error() + "\n"
    }

    return messages
}

func switchKey(defaultText string) configcontract.EnvironmentKey {
    return configcontract.EnvironmentKey{
        Key:       "MELODY_X_SWITCH",
        Parameter: "melody.x.switch",
        Field:     "x.ModuleConfig.Switch",
        Default:   defaultText,
        Rule:      SwitchKeyRule(),
    }
}

func newResolvedConfiguration(
    t *testing.T,
    environmentValues map[string]string,
    declare func(configuration *Configuration),
) *Configuration {
    t.Helper()

    configuration, newConfigurationErr := NewConfiguration(
        &Environment{values: environmentValues},
        "/srv/app",
        ConfigurationConfig{},
    )
    if nil != newConfigurationErr {
        t.Fatalf("expected the configuration to build, got %v", newConfigurationErr)
    }

    declare(configuration)

    resolveErr := configuration.Resolve()
    if nil != resolveErr {
        t.Fatalf("expected the parameters to resolve, got %v", resolveErr)
    }

    return configuration
}

func countKey() configcontract.EnvironmentKey {
    return configcontract.EnvironmentKey{
        Key:       "MELODY_X_COUNT",
        Parameter: "melody.x.count",
        Field:     "x.ModuleConfig.Count",
        Rule:      LimitKeyRule(countKeyRule),
    }
}

func textKey(defaultText string) configcontract.EnvironmentKey {
    return configcontract.EnvironmentKey{
        Key:       "MELODY_X_TEXT",
        Parameter: "melody.x.text",
        Field:     "x.ModuleConfig.Text",
        Default:   defaultText,
    }
}

func secretKey() configcontract.EnvironmentKey {
    return configcontract.EnvironmentKey{
        Key:       "MELODY_X_PASSWORD",
        Parameter: "melody.x.password",
        Field:     "x.ModuleConfig.Password",
        Secret:    true,
    }
}

func mustDeclare(t *testing.T, configuration *Configuration, owner string, key configcontract.EnvironmentKey) {
    t.Helper()

    if declareErr := configuration.DeclareEnvironmentKey(owner, key); nil != declareErr {
        t.Fatalf("unexpected declaration error: %v", declareErr)
    }
}

func declarationRefusal(t *testing.T, err error, message string) *exception.Error {
    t.Helper()

    refusal, isRefusal := err.(*exception.Error)
    if false == isRefusal || message != refusal.Message() {
        t.Fatalf("expected %q, got %v", message, err)
    }

    return refusal
}

func mustResolve(t *testing.T, configuration *Configuration) {
    t.Helper()

    if resolveErr := configuration.Resolve(); nil != resolveErr {
        t.Fatalf("unexpected resolve error: %v", resolveErr)
    }
}

func refusalOfRead(read func()) (refusal *exception.Error) {
    defer func() {
        refusal, _ = recover().(*exception.Error)
    }()

    read()

    return nil
}

func newConfigurationWithApplicationKeys(values map[string]string, keys []configcontract.EnvironmentKey) (*Configuration, error) {
    environment, environmentErr := NewEnvironment(context.Background(), &testEnvironmentSource{values: values})
    if nil != environmentErr {
        return nil, environmentErr
    }

    return NewConfiguration(environment, "/tmp/melody", ConfigurationConfig{EnvironmentKeys: keys, SecretNamePatterns: []string{}})
}

func applicationKey(key string, parameter string, defaultText string) configcontract.EnvironmentKey {
    return configcontract.EnvironmentKey{
        Key:       key,
        Parameter: parameter,
        Field:     "ApplicationConfig.EnvironmentKeys",
        Default:   defaultText,
    }
}

func writeDotEnvFiles(t *testing.T, files map[string]string) *EnvironmentSource {
    t.Helper()

    directory := t.TempDir()

    for name, content := range files {
        writeErr := os.WriteFile(filepath.Join(directory, name), []byte(content), 0o600)
        if nil != writeErr {
            t.Fatalf("write %s: %s", name, writeErr.Error())
        }
    }

    return NewEnvironmentSource(os.DirFS(directory), EnvironmentSourceConfig{})
}

type testEnvironmentSource struct {
    values map[string]string
    err    error
}

func newConfigurationFromValues(values map[string]string) (*Configuration, error) {
    environment, err := NewEnvironment(context.Background(), &testEnvironmentSource{values: values})
    if nil != err {
        return nil, err
    }

    return NewConfiguration(environment, "/tmp/melody", ConfigurationConfig{})
}

func mustConfigurationFromValues(t *testing.T, values map[string]string) *Configuration {
    t.Helper()

    configuration, err := newConfigurationFromValues(values)
    if nil != err {
        t.Fatalf("new configuration error: %v", err)
    }

    return configuration
}

func assertLimitRefusal(t *testing.T, err error, environmentKey string, field string) {
    t.Helper()

    if nil == err {
        t.Fatalf("%s: expected a refusal", environmentKey)
    }

    foundKey, foundField := false, "" == field
    for current := err; nil != current; current = errors.Unwrap(current) {
        refusal, isRefusal := current.(*exception.Error)
        if false == isRefusal {
            continue
        }

        if environmentKey == refusal.Context()["environmentKey"] {
            foundKey = true
        }

        if "" != field && field == refusal.Context()["field"] {
            foundField = true
        }
    }

    if false == foundKey || false == foundField {
        t.Fatalf("%s: expected the refusal to name the key and the field %q, got %v", environmentKey, field, err)
    }
}

type kernelAnsweringConfiguration struct {
    configcontract.Configuration
    kernel configcontract.KernelConfiguration
}

func runtimeOverConfiguration(t *testing.T, configuration configcontract.Configuration) containercontract.Runtime {
    t.Helper()

    serviceContainer := container.NewContainer(container.ContainerConfig{})
    t.Cleanup(func() { _ = serviceContainer.CloseWithContext(context.Background()) })

    if nil != configuration {
        serviceContainer.MustRegister(
            ServiceConfig,
            func(resolver containercontract.Resolver) (configcontract.Configuration, error) {
                return configuration, nil
            },
            container.RegisterOptions{},
        )
    }

    return runtime.NewRun(context.Background(), serviceContainer.NewScope())
}

type typedNilConfigurationScope struct {
    containercontract.Scope
}

type foreignScopeRuntime struct {
    containercontract.Runtime
    scope containercontract.Scope
}
