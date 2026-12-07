package rueidis

import (
    "reflect"
    "strings"
    "testing"
    "time"

    melodyconfig "github.com/precision-soft/melody/v4/config"
    "github.com/redis/rueidis"

    "github.com/precision-soft/melody/v4/bound"
    "github.com/precision-soft/melody/v4/container"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    melodylock "github.com/precision-soft/melody/v4/lock"
    serializercontract "github.com/precision-soft/melody/v4/serializer/contract"
    "github.com/precision-soft/melody/v4/session"
    sessioncontract "github.com/precision-soft/melody/v4/session/contract"
)

type fakeClient struct {
    rueidis.Client
}

type spyServiceRegistrar struct {
    names   []string
    options map[string]containercontract.RegisterOptions
}

func (instance *spyServiceRegistrar) Environment() string {
    return melodyconfig.EnvironmentDevelopment
}

func (instance *spyServiceRegistrar) RegisterService(serviceName string, provider any, options containercontract.RegisterOptions) {
    instance.names = append(instance.names, serviceName)

    if nil == instance.options {
        instance.options = map[string]containercontract.RegisterOptions{}
    }

    instance.options[serviceName] = options
}

func (instance *spyServiceRegistrar) Register(serviceName string, provider any, options containercontract.RegisterOptions) error {
    instance.RegisterService(serviceName, provider, options)

    return nil
}

func (instance *spyServiceRegistrar) MustRegister(serviceName string, provider any, options containercontract.RegisterOptions) {
    instance.RegisterService(serviceName, provider, options)
}

func containsName(names []string, want string) bool {
    for _, name := range names {
        if want == name {
            return true
        }
    }

    return false
}

func TestModule_NameAndDescription(t *testing.T) {
    module := NewModule(ModuleConfig{})

    if "rueidis" != module.Name() {
        t.Fatalf("Name() = %q, want %q", module.Name(), "rueidis")
    }

    if "" == module.Description() {
        t.Fatal("Description() must not be empty")
    }
}

func TestModule_AnEmptyConfigRegistersNothing(t *testing.T) {
    registrar := &spyServiceRegistrar{}
    NewModule(ModuleConfig{}).RegisterServices(registrar)
    if 0 != len(registrar.names) {
        t.Fatalf("expected no services from an empty module, got %v", registrar.names)
    }
}

func TestModule_ARoleWithoutAConnectionIsRefused(t *testing.T) {
    expectPanicNamingField(t, "ModuleConfig.Locker", func() {
        NewModule(ModuleConfig{Locker: &LockerConfig{}}).RegisterServices(&spyServiceRegistrar{})
    })

    expectPanicNamingField(t, "ModuleConfig.TokenStore", func() {
        NewModule(ModuleConfig{TokenStore: &TokenStoreConfig{}}).RegisterServices(&spyServiceRegistrar{})
    })
}

func TestModule_ABootModeWithoutAConnectionBuiltAtBootIsRefused(t *testing.T) {
    for _, testCase := range []struct {
        name     string
        config   ModuleConfig
        field    string
        requires string
    }{
        {"built at boot with no connection", ModuleConfig{ConnectionBuiltAtBoot: true}, "ModuleConfig.ConnectionBuiltAtBoot", "ModuleConfig.Connection"},
        {"a failure mode with no connection", ModuleConfig{ConnectionBootFailure: container.BootFailureFailsBoot}, "ModuleConfig.ConnectionBootFailure", "ModuleConfig.Connection"},
        {"a failure mode with a connection not built at boot", ModuleConfig{Connection: connectionOver(fakeClient{}), ConnectionBootFailure: container.BootFailureFailsBoot}, "ModuleConfig.ConnectionBootFailure", "ModuleConfig.ConnectionBuiltAtBoot"},
    } {
        t.Run(testCase.name, func(t *testing.T) {
            defer func() {
                recoveredErr, isError := recover().(error)
                if false == isError {
                    t.Fatal("expected the boot mode refused")
                }

                context := exceptionContextOf(recoveredErr)
                if testCase.field != context["field"] || testCase.requires != context["requires"] || false == strings.Contains(recoveredErr.Error(), "has no connection built at boot") {
                    t.Fatalf("expected the refusal to name %s and %s, got %v: %v", testCase.field, testCase.requires, context, recoveredErr)
                }
            }()

            NewModule(testCase.config).RegisterServices(&spyServiceRegistrar{})
        })
    }
}

func TestModule_TheConnectionIsBuiltAtBootUnderTheBootRuntime(t *testing.T) {
    registrar := &spyServiceRegistrar{}

    NewModule(ModuleConfig{
        Connection:            connectionOver(fakeClient{}),
        ConnectionBuiltAtBoot: true,
        ConnectionBootFailure: container.BootFailureFailsBoot,
    }).RegisterServices(registrar)

    options, registered := registrar.options[ServiceConnection]
    if false == registered || false == options.BuiltAtBoot || container.BootFailureFailsBoot != options.BootFailure {
        t.Fatalf("expected the connection registered built at boot with its mode, got %+v (registered %v)", options, registered)
    }

    plain := &spyServiceRegistrar{}
    NewModule(ModuleConfig{Connection: connectionOver(fakeClient{})}).RegisterServices(plain)
    if true == plain.options[ServiceConnection].BuiltAtBoot {
        t.Fatalf("expected a connection not asked at boot to be built at its first resolve")
    }

    serviceContainer := container.NewContainer(container.ContainerConfig{})
    NewModule(ModuleConfig{
        Connection:            connectionOver(fakeClient{}),
        ConnectionBuiltAtBoot: true,
        Locker:                &LockerConfig{},
        TokenStore:            &TokenStoreConfig{},
    }).RegisterServices(&containerRegistrar{target: serviceContainer})

    connection := container.MustFromResolver[*Connection](t.Context(), serviceContainer, ServiceConnection)
    locker := melodylock.LockerMustFromResolver(t.Context(), serviceContainer).(*Locker)
    store := TokenStoreMustFromResolver(t.Context(), serviceContainer).(*RedisTokenStore)

    if connection != locker.connection || connection != store.connection {
        t.Fatalf("expected the roles to run on the one owner's client")
    }
}

func TestModule_ANilRoleRegistersNothingAndAPointerRegistersIt(t *testing.T) {
    registrar := &spyServiceRegistrar{}
    NewModule(ModuleConfig{Connection: connectionOver(fakeClient{})}).RegisterServices(registrar)

    if false == containsName(registrar.names, ServiceConnection) {
        t.Fatalf("expected the connection service, got %v", registrar.names)
    }
    if true == containsName(registrar.names, melodylock.ServiceLocker) || true == containsName(registrar.names, ServiceTokenStore) {
        t.Fatalf("expected no role without its configuration, got %v", registrar.names)
    }

    registrar = &spyServiceRegistrar{}
    NewModule(ModuleConfig{Connection: connectionOver(fakeClient{}), Locker: &LockerConfig{}, TokenStore: &TokenStoreConfig{}}).RegisterServices(registrar)

    if false == containsName(registrar.names, melodylock.ServiceLocker) || false == containsName(registrar.names, ServiceTokenStore) {
        t.Fatalf("expected both roles behind their zero configuration, got %v", registrar.names)
    }
}

func TestModule_TheRoleConfigIsCopiedAtConstruction(t *testing.T) {
    lockerConfig := &LockerConfig{CallTimeout: bound.Of(750 * time.Millisecond)}
    tokenStoreConfig := &TokenStoreConfig{Prefix: "app:token"}

    module := NewModule(ModuleConfig{Connection: connectionOver(fakeClient{}), Locker: lockerConfig, TokenStore: tokenStoreConfig})

    lockerConfig.CallTimeout = bound.UnlimitedDuration()
    tokenStoreConfig.Prefix = "edited:"

    serviceContainer := container.NewContainer(container.ContainerConfig{})
    module.RegisterServices(&containerRegistrar{target: serviceContainer})

    locker := melodylock.LockerMustFromResolver(t.Context(), serviceContainer).(*Locker)
    if 750*time.Millisecond != locker.callTimeout {
        t.Fatalf("expected the locker config of the construction, got %v", locker.callTimeout)
    }

    store := TokenStoreMustFromResolver(t.Context(), serviceContainer).(*RedisTokenStore)
    if "app:token" != store.prefix {
        t.Fatalf("expected the token store config of the construction, got %q", store.prefix)
    }
}

func TestModule_ARefusedLockerOrTokenStoreConfigFailsRegistration(t *testing.T) {
    expectPanicNamingField(t, "LockerConfig.CallTimeout", func() {
        NewModule(ModuleConfig{Connection: connectionOver(fakeClient{}), Locker: &LockerConfig{CallTimeout: bound.UnlimitedDuration()}}).RegisterServices(&spyServiceRegistrar{})
    })

    expectPanicNamingField(t, "TokenStoreConfig.ScanCount", func() {
        NewModule(ModuleConfig{Connection: connectionOver(fakeClient{}), TokenStore: &TokenStoreConfig{ScanCount: bound.Of(0)}}).RegisterServices(&spyServiceRegistrar{})
    })
}

func TestModule_TheSessionRoleWithoutAConnectionRefusesTheBoot(t *testing.T) {
    expectPanicNamingField(t, "ModuleConfig.Session", func() {
        NewModule(ModuleConfig{Session: &SessionStorageConfig{}}).RegisterServices(&spyServiceRegistrar{})
    })
}

func TestModule_TheSessionRoleRegistersUnderTheFrameworksStorageName(t *testing.T) {
    sessionConfig := &SessionStorageConfig{KeyPrefix: "app:session:", SupportedFormatVersions: []serializercontract.FormatVersion{serializercontract.FormatVersionCurrent}}

    module := NewModule(ModuleConfig{Connection: connectionOver(fakeClient{}), Session: sessionConfig})

    sessionConfig.KeyPrefix = "edited:"
    sessionConfig.SupportedFormatVersions[0] = serializercontract.FormatVersion3

    serviceContainer := container.NewContainer(container.ContainerConfig{})
    module.RegisterServices(&containerRegistrar{target: serviceContainer})

    storage, isRedis := container.MustFromResolver[sessioncontract.Storage](t.Context(), serviceContainer, session.ServiceSessionStorage).(*SessionStorage)
    if false == isRedis {
        t.Fatal("expected the redis session storage under the framework's storage name")
    }

    if "app:session:" != storage.keyPrefix {
        t.Fatalf("expected the session config of the construction, got %q", storage.keyPrefix)
    }

    if 1 != len(storage.supportedFormatVersions) || serializercontract.FormatVersionCurrent != storage.supportedFormatVersions[0] {
        t.Fatalf("expected the supported versions of the construction, got %v", storage.supportedFormatVersions)
    }

    connection := container.MustFromResolver[*Connection](t.Context(), serviceContainer, ServiceConnection)
    if connection != storage.connection {
        t.Fatal("expected the storage to run on the module's connection")
    }
}

func TestModule_ARefusedSessionConfigFailsRegistration(t *testing.T) {
    expectPanicNamingField(t, "SessionStorageConfig.MaxValueBytes", func() {
        NewModule(ModuleConfig{Connection: connectionOver(fakeClient{}), Session: &SessionStorageConfig{MaxValueBytes: bound.Of(1023)}}).RegisterServices(&spyServiceRegistrar{})
    })
}

func (instance *spyServiceRegistrar) ReservePhaseService(serviceName string, kind containercontract.Kind) error {
    return nil
}

func (instance *spyServiceRegistrar) ReservePhaseServiceType(serviceName string, serviceType reflect.Type) error {
    return nil
}

func TestModule_TheSessionRoleCarriesMaxSessions(t *testing.T) {
    sessionConfig := &SessionStorageConfig{MaxSessions: bound.Of(7)}
    module := NewModule(ModuleConfig{Connection: connectionOver(fakeClient{}), Session: sessionConfig})

    sessionConfig.MaxSessions = bound.Of(9)

    serviceContainer := container.NewContainer(container.ContainerConfig{})
    module.RegisterServices(&containerRegistrar{target: serviceContainer})

    storage := container.MustFromResolver[sessioncontract.Storage](t.Context(), serviceContainer, session.ServiceSessionStorage).(*SessionStorage)
    if 7 != storage.maxSessions {
        t.Fatalf("expected the cap of the construction, got %d", storage.maxSessions)
    }

    expectPanicNamingField(t, "SessionStorageConfig.MaxSessions", func() {
        NewModule(ModuleConfig{Connection: connectionOver(fakeClient{}), Session: &SessionStorageConfig{MaxSessions: bound.Of(0)}}).RegisterServices(&spyServiceRegistrar{})
    })
}

func TestModule_NameIsTheExportedModuleName(t *testing.T) {
    if "rueidis" != ModuleName || ModuleName != (&Module{}).Name() {
        t.Fatalf("expected the module named by ModuleName, got %q", (&Module{}).Name())
    }
}
