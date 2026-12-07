package rueidis

import (
    "reflect"
    "context"
    "errors"
    "fmt"
    "strings"
    "testing"
    "time"

    "github.com/redis/rueidis"

    applicationcontract "github.com/precision-soft/melody/v4/application/contract"
    "github.com/precision-soft/melody/v4/bound"
    melodyclock "github.com/precision-soft/melody/v4/clock"
    clockcontract "github.com/precision-soft/melody/v4/clock/contract"
    melodyconfig "github.com/precision-soft/melody/v4/config"
    configcontract "github.com/precision-soft/melody/v4/config/contract"
    "github.com/precision-soft/melody/v4/container"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/container/runtime"
    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
    melodylock "github.com/precision-soft/melody/v4/lock"
    lockcontract "github.com/precision-soft/melody/v4/lock/contract"
    "github.com/precision-soft/melody/v4/logging"
    loggingcontract "github.com/precision-soft/melody/v4/logging/contract"
    securitycontract "github.com/precision-soft/melody/v4/security/contract"
    "github.com/precision-soft/melody/v4/session"
    sessioncontract "github.com/precision-soft/melody/v4/session/contract"
)

type recordingRegistrar struct {
    names []string
}

func (instance *recordingRegistrar) RegisterService(serviceName string, provider any, options containercontract.RegisterOptions) {
    instance.names = append(instance.names, serviceName)
}

func (instance *recordingRegistrar) has(serviceName string) bool {
    for _, name := range instance.names {
        if serviceName == name {
            return true
        }
    }

    return false
}

func TestRegisterServices_UseTheConnectionLockerAndTokenStoreNames(t *testing.T) {
    registrar := &recordingRegistrar{}

    registerConnectionService(registrar, connectionOver(fakeClient{}), containercontract.RegisterOptions{})
    registerLockerService(registrar, LockerConfig{})
    registerTokenStoreService(registrar, TokenStoreConfig{})

    for _, name := range []string{ServiceConnection, melodylock.ServiceLocker, ServiceTokenStore} {
        if false == registrar.has(name) {
            t.Fatalf("expected %q to be registered, got %v", name, registrar.names)
        }
    }
}

func TestRegisterLockerAndTokenStoreService_ANoConnectionIsRefusedAtTheResolve(t *testing.T) {
    serviceContainer := container.NewContainer(container.ContainerConfig{})
    registrar := &containerRegistrar{target: serviceContainer}

    registerLockerService(registrar, LockerConfig{})
    registerTokenStoreService(registrar, TokenStoreConfig{})

    if _, lockerErr := container.FromResolver[any](t.Context(), serviceContainer, melodylock.ServiceLocker); nil == lockerErr {
        t.Fatal("expected a locker with no connection service refused")
    }

    if _, storeErr := container.FromResolver[any](t.Context(), serviceContainer, ServiceTokenStore); nil == storeErr {
        t.Fatal("expected a token store with no connection service refused")
    }
}

type closeSpyClient struct {
    rueidis.Client
    closed bool
}

func (instance *closeSpyClient) Close() {
    instance.closed = true
}

type containerRegistrar struct {
    target containercontract.Container
}

func (instance *containerRegistrar) Environment() string {
    return melodyconfig.EnvironmentDevelopment
}

func (instance *containerRegistrar) RegisterService(serviceName string, provider any, options containercontract.RegisterOptions) {
    instance.target.MustRegister(serviceName, provider, options)
}

func (instance *containerRegistrar) Register(serviceName string, provider any, options containercontract.RegisterOptions) error {
    return instance.target.Register(serviceName, provider, options)
}

func (instance *containerRegistrar) MustRegister(serviceName string, provider any, options containercontract.RegisterOptions) {
    instance.target.MustRegister(serviceName, provider, options)
}

func TestRegisterConnectionService_TeardownClosesTheClientOnceTheClientWasResolved(t *testing.T) {
    client := &closeSpyClient{}
    serviceContainer := container.NewContainer(container.ContainerConfig{})
    registrar := &containerRegistrar{target: serviceContainer}

    registerConnectionService(registrar, connectionOver(client), containercontract.RegisterOptions{})

    resolvedClient := ClientMustFromResolver(t.Context(), serviceContainer)
    if nil == resolvedClient {
        t.Fatalf("expected the client to resolve")
    }

    if closeErr := serviceContainer.CloseWithContext(context.Background()); nil != closeErr {
        t.Fatalf("container close: %v", closeErr)
    }

    if false == client.closed {
        t.Fatalf("expected the teardown to close the client through the owning connection")
    }
}

func TestRegisterConnectionService_TeardownLeavesAnUnresolvedConnectionOpen(t *testing.T) {
    client := &closeSpyClient{}
    serviceContainer := container.NewContainer(container.ContainerConfig{})
    registrar := &containerRegistrar{target: serviceContainer}

    registerConnectionService(registrar, connectionOver(client), containercontract.RegisterOptions{})

    if closeErr := serviceContainer.CloseWithContext(context.Background()); nil != closeErr {
        t.Fatalf("container close: %v", closeErr)
    }

    if true == client.closed {
        t.Fatalf("expected an unresolved connection to stay the composition root's to close")
    }
}

func TestRegisterLockerService_HandsTheConfigToTheLocker(t *testing.T) {
    serviceContainer := container.NewContainer(container.ContainerConfig{})
    registrar := &containerRegistrar{target: serviceContainer}

    registerConnectionService(registrar, connectionOver(fakeClient{}), containercontract.RegisterOptions{})
    registerLockerService(registrar, LockerConfig{CallTimeout: bound.Of(750 * time.Millisecond)})

    locker, ok := melodylock.LockerMustFromResolver(t.Context(), serviceContainer).(*Locker)
    if false == ok {
        t.Fatalf("expected the registered locker to be this package's, got %T", melodylock.LockerMustFromResolver(t.Context(), serviceContainer))
    }

    if 750*time.Millisecond != locker.callTimeout {
        t.Fatalf("expected the config to reach the registered locker, got call timeout %v", locker.callTimeout)
    }
}

func TestRegisterLockerService_KeepsTheDefaultCallTimeout(t *testing.T) {
    serviceContainer := container.NewContainer(container.ContainerConfig{})
    registrar := &containerRegistrar{target: serviceContainer}

    registerConnectionService(registrar, connectionOver(fakeClient{}), containercontract.RegisterOptions{})
    registerLockerService(registrar, LockerConfig{})

    locker := melodylock.LockerMustFromResolver(t.Context(), serviceContainer).(*Locker)
    if defaultLockerCallTimeout != locker.callTimeout {
        t.Fatalf("expected the option-less registration to keep the default call timeout, got %v", locker.callTimeout)
    }
}

func TestRegisterTokenStoreService_TheContainerClockFillsOnlyAnAbsentConfigClock(t *testing.T) {
    containerClock := melodyclock.NewFrozenClock(time.Unix(1000, 0))
    configClock := melodyclock.NewFrozenClock(time.Unix(2000, 0))

    for name, testCase := range map[string]struct {
        config   TokenStoreConfig
        expected clockcontract.Clock
    }{
        "absent": {config: TokenStoreConfig{}, expected: containerClock},
        "named":  {config: TokenStoreConfig{Clock: configClock}, expected: configClock},
    } {
        serviceContainer := container.NewContainer(container.ContainerConfig{})
        serviceContainer.MustRegister(
            melodyclock.ServiceClock,
            func(containercontract.Resolver) (clockcontract.Clock, error) {
                return containerClock, nil
            },
            container.RegisterOptions{},
        )

        NewModule(ModuleConfig{Connection: connectionOver(fakeClient{}), TokenStore: &testCase.config}).RegisterServices(&containerRegistrar{target: serviceContainer})

        store := TokenStoreMustFromResolver(t.Context(), serviceContainer).(*RedisTokenStore)
        if testCase.expected != store.clock {
            t.Fatalf("%s: expected the store's clock to be %v, got %v", name, testCase.expected, store.clock)
        }
    }
}

func TestRegisterTokenStoreService_HandsTheConfigToTheStore(t *testing.T) {
    config := TokenStoreConfig{Prefix: "app:token", ScanCount: bound.Of(64), CallTimeout: bound.Of(750 * time.Millisecond), MaximumClockSkew: bound.Of(time.Second)}

    for name, register := range map[string]func(serviceContainer containercontract.Container){
        "door": func(serviceContainer containercontract.Container) {
            registrar := &containerRegistrar{target: serviceContainer}
            registerConnectionService(registrar, connectionOver(fakeClient{}), containercontract.RegisterOptions{})
            registerTokenStoreService(registrar, config)
        },
        "module": func(serviceContainer containercontract.Container) {
            NewModule(ModuleConfig{Connection: connectionOver(fakeClient{}), TokenStore: &config}).RegisterServices(&containerRegistrar{target: serviceContainer})
        },
    } {
        serviceContainer := container.NewContainer(container.ContainerConfig{})
        register(serviceContainer)

        store := TokenStoreMustFromResolver(t.Context(), serviceContainer).(*RedisTokenStore)
        if "app:token" != store.prefix || 64 != store.scanCount || 750*time.Millisecond != store.callTimeout || time.Second != store.maximumClockSkew {
            t.Fatalf("%s: expected the config on the registered store, got prefix %q, scan %d, timeout %s, skew %s", name, store.prefix, store.scanCount, store.callTimeout, store.maximumClockSkew)
        }
    }
}

func (instance *containerRegistrar) ReservePhaseService(serviceName string, kind containercontract.Kind) error {
    return nil
}

func (instance *containerRegistrar) ReservePhaseServiceType(serviceName string, serviceType reflect.Type) error {
    return nil
}

func TestRegisterServices_TheRegisteredLockerAndTokenStoreDeriveTheirNamesFromTheConnection(t *testing.T) {
    serviceContainer := container.NewContainer(container.ContainerConfig{})
    shopConnection := func(resolver containercontract.Resolver) (*Connection, error) {
        return NewConnection(fakeClient{}, "shop"), nil
    }

    NewModule(ModuleConfig{Connection: shopConnection, Locker: &LockerConfig{}, TokenStore: &TokenStoreConfig{}}).RegisterServices(&containerRegistrar{target: serviceContainer})

    lock := mustCreateLock(melodylock.LockerMustFromResolver(t.Context(), serviceContainer).CreateLock("x", lockcontract.CreateLockOptions{Ttl: bound.Of(time.Minute)}))
    if key := lock.(*redisLock).key; "shop:lock:x" != key {
        t.Fatalf("expected the registered locker to key shop:lock:x, got %q", key)
    }

    if store := TokenStoreMustFromResolver(t.Context(), serviceContainer).(*RedisTokenStore); "shop:token" != store.prefix {
        t.Fatalf("expected the registered token store under shop:token, got %q", store.prefix)
    }
}

type twinClient struct{ rueidis.Client }

type twinContextKey struct{}

func TestClientMustFromRuntime_AnswersTheSiblingsInstanceThroughTheRuntimesScope(t *testing.T) {
    first := &twinClient{}
    second := &twinClient{}

    seen := any(nil)

    serviceContainer := container.NewContainer(container.ContainerConfig{})
    container.MustRegister[*Connection](serviceContainer, ServiceConnection, func(resolver containercontract.Resolver) (*Connection, error) {
        seen = resolver.Runtime().Context().Value(twinContextKey{})

        return NewConnection(first, "melody"), nil
    }, containercontract.RegisterOptions{})

    runtimeInstance := runtime.NewRequest(context.WithValue(t.Context(), twinContextKey{}, "the caller's"), serviceContainer.NewScope())
    if first != ClientMustFromRuntime(runtimeInstance) || first != ClientMustFromResolver(runtimeInstance.Context(), runtimeInstance.Scope()) {
        t.Fatalf("expected the runtime form to answer the resolver form's instance")
    }

    if "the caller's" != seen {
        t.Fatalf("expected the provider to run under the runtime's context, read %v", seen)
    }

    overridden := serviceContainer.NewScope()
    overridden.MustOverrideProtectedInstance(ServiceConnection, NewConnection(second, "melody"), containercontract.OverrideOptions{})

    if second != ClientMustFromRuntime(runtime.NewRun(t.Context(), overridden)) {
        t.Fatalf("expected the runtime form to resolve through the runtime's scope")
    }
}

func TestClientMustFromRuntime_PanicsOnANilRuntimeAndAnUnregisteredService(t *testing.T) {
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

            _ = ClientMustFromRuntime(probe.runtime)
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

func TestRegisterTokenStoreService_RefusesAContainerClockThatFailsToResolve(t *testing.T) {
    serviceContainer := container.NewContainer(container.ContainerConfig{})
    serviceContainer.MustRegister(
        melodyclock.ServiceClock,
        func(containercontract.Resolver) (clockcontract.Clock, error) {
            return nil, errors.New("the clock could not be built")
        },
        container.RegisterOptions{},
    )

    NewModule(ModuleConfig{Connection: connectionOver(fakeClient{}), TokenStore: &TokenStoreConfig{}}).RegisterServices(&containerRegistrar{target: serviceContainer})

    if _, resolveErr := container.FromResolver[securitycontract.RevocableTokenStore](t.Context(), serviceContainer, ServiceTokenStore); nil == resolveErr || false == strings.Contains(fmt.Sprintf("%v", exception.LogContext(resolveErr, exception.LogContextOptions{})), "the clock could not be built") {
        t.Fatalf("expected the clock's failure to refuse the token store, got %v", resolveErr)
    }
}

func TestRegisterTokenStoreService_AContainerWithNoClockLeavesTheStoresDefault(t *testing.T) {
    serviceContainer := container.NewContainer(container.ContainerConfig{})

    NewModule(ModuleConfig{Connection: connectionOver(fakeClient{}), TokenStore: &TokenStoreConfig{}}).RegisterServices(&containerRegistrar{target: serviceContainer})

    if store := TokenStoreMustFromResolver(t.Context(), serviceContainer).(*RedisTokenStore); nil == store.clock {
        t.Fatal("expected the store's own default clock with no container clock registered")
    }
}

func TestConnectionMustFromResolver_AnswersTheRegisteredConnection(t *testing.T) {
    connection := NewConnection(fakeClient{}, "melody")

    serviceContainer := container.NewContainer(container.ContainerConfig{})
    registerConnectionService(&containerRegistrar{target: serviceContainer}, func(containercontract.Resolver) (*Connection, error) {
        return connection, nil
    }, containercontract.RegisterOptions{})

    if connection != ConnectionMustFromResolver(t.Context(), serviceContainer) {
        t.Fatal("expected the registered connection from the resolver")
    }

    if connection != ConnectionMustFromRuntime(runtime.NewRun(t.Context(), serviceContainer.NewScope())) {
        t.Fatal("expected the registered connection through the runtime's scope")
    }
}

func resolveSessionRoleStorage(t *testing.T, values map[string]string, sessionConfig SessionStorageConfig) (*SessionStorage, *capturingLogger) {
    t.Helper()

    logger := &capturingLogger{}
    serviceContainer := container.NewContainer(container.ContainerConfig{})
    container.MustRegister[loggingcontract.Logger](serviceContainer, logging.ServiceLogger, func(resolver containercontract.Resolver) (loggingcontract.Logger, error) {
        return logger, nil
    }, container.RegisterOptions{})

    environment, environmentErr := melodyconfig.NewEnvironment(context.Background(), &plaintextAddressEnvironmentSource{values: values})
    if nil != environmentErr {
        t.Fatalf("environment: %v", environmentErr)
    }

    configuration, configurationErr := melodyconfig.NewConfiguration(environment, t.TempDir(), melodyconfig.ConfigurationConfig{})
    if nil != configurationErr {
        t.Fatalf("configuration: %v", configurationErr)
    }

    container.MustRegister[configcontract.Configuration](serviceContainer, melodyconfig.ServiceConfig, func(resolver containercontract.Resolver) (configcontract.Configuration, error) {
        return configuration, nil
    }, container.RegisterOptions{})

    NewModule(ModuleConfig{Connection: connectionOver(fakeClient{}), Session: &sessionConfig}).RegisterServices(&containerRegistrar{target: serviceContainer})

    return container.MustFromResolver[sessioncontract.Storage](t.Context(), serviceContainer, session.ServiceSessionStorage).(*SessionStorage), logger
}

func TestRegisterSessionStorageService_TheContainerLoggerFillsOnlyAnAbsentConfigLogger(t *testing.T) {
    filled, containerLogger := resolveSessionRoleStorage(t, map[string]string{}, SessionStorageConfig{})
    if containerLogger != filled.logger {
        t.Fatalf("expected the container's logger handed to the storage, got %v", filled.logger)
    }

    ownLogger := &capturingLogger{}
    kept, _ := resolveSessionRoleStorage(t, map[string]string{}, SessionStorageConfig{Logger: ownLogger})
    if ownLogger != kept.logger {
        t.Fatalf("expected the config's own logger kept, got %v", kept.logger)
    }
}

func TestRegisterSessionStorageService_WarnsOfAnUnboundedSessionTtlUnlessIgnored(t *testing.T) {
    cases := []struct {
        values   map[string]string
        warnings int
    }{
        {values: map[string]string{melodyconfig.HttpSessionTtlKey: "unlimited"}, warnings: 1},
        {values: map[string]string{}, warnings: 0},
        {values: map[string]string{melodyconfig.HttpSessionTtlKey: "unlimited", melodyconfig.BootWarningsIgnoredKey: SessionUnboundedTtlBootWarningName}, warnings: 0},
    }

    for _, testCase := range cases {
        _, logger := resolveSessionRoleStorage(t, testCase.values, SessionStorageConfig{})

        warnings := 0
        for _, record := range logger.records {
            if SessionUnboundedTtlBootWarningName == record.context[applicationcontract.BootWarningContextKey] {
                warnings++

                if loggingcontract.LevelWarning != record.level || melodyconfig.HttpSessionTtlKey != record.context["configurationKey"] {
                    t.Fatalf("expected a warning naming the ttl key, got %+v", record)
                }
            }
        }

        if testCase.warnings != warnings {
            t.Fatalf("expected %d warnings for %v, got %d", testCase.warnings, testCase.values, warnings)
        }
    }
}
