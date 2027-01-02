package application

import (
    "context"
    "encoding/json"
    "errors"
    "io"
    nethttp "net/http"
    "os"
    "os/exec"
    "path/filepath"
    "reflect"
    "slices"
    "strconv"
    "strings"
    "sync/atomic"
    "syscall"
    "testing"
    "time"

    "github.com/precision-soft/melody/v4/bound"
    "github.com/precision-soft/melody/v4/exception"

    applicationcontract "github.com/precision-soft/melody/v4/application/contract"
    "github.com/precision-soft/melody/v4/cache"
    cachecontract "github.com/precision-soft/melody/v4/cache/contract"
    "github.com/precision-soft/melody/v4/clock"
    clockcontract "github.com/precision-soft/melody/v4/clock/contract"
    "github.com/precision-soft/melody/v4/config"
    configcontract "github.com/precision-soft/melody/v4/config/contract"
    "github.com/precision-soft/melody/v4/container"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/container/runtime"
    "github.com/precision-soft/melody/v4/http"
    httpcontract "github.com/precision-soft/melody/v4/http/contract"
    "github.com/precision-soft/melody/v4/internal"
    "github.com/precision-soft/melody/v4/internal/testhelper"
    kernelcontract "github.com/precision-soft/melody/v4/kernel/contract"
    "github.com/precision-soft/melody/v4/logging"
    loggingcontract "github.com/precision-soft/melody/v4/logging/contract"
    "github.com/precision-soft/melody/v4/messagebus"
    messagebuscontract "github.com/precision-soft/melody/v4/messagebus/contract"
    "github.com/precision-soft/melody/v4/openapi"
    "github.com/precision-soft/melody/v4/security"
    securityconfig "github.com/precision-soft/melody/v4/security/config"
    securitycontract "github.com/precision-soft/melody/v4/security/contract"
    "github.com/precision-soft/melody/v4/serializer"
    serializercontract "github.com/precision-soft/melody/v4/serializer/contract"
    "github.com/precision-soft/melody/v4/session"
    sessioncontract "github.com/precision-soft/melody/v4/session/contract"
    "github.com/precision-soft/melody/v4/validation"
    validationcontract "github.com/precision-soft/melody/v4/validation/contract"
)

var _ kernelcontract.Kernel = (*testKernel)(nil)

func TestApplicationRegisterService_RegistersInContainerBeforeBoot(t *testing.T) {
    kernelInstance := newTestKernel()

    applicationInstance := &Application{
        ctx:                 context.Background(),
        configuration:       nil,
        runtimeFlags:        NewRuntimeFlags(RuntimeFlagsConfig{Mode: config.ModeHttp}),
        kernel:              kernelInstance,
        embeddedPublicFiles: nil,
        modules:             nil,
        cliCommands:         nil,
        httpRouteRegistrars: nil,
        httpMiddlewares:     nil,
    }

    serviceName := "service.test"

    applicationInstance.RegisterService(
        serviceName,
        func(resolver containercontract.Resolver) (*os.File, error) {
            return nil, nil
        },
        container.RegisterOptions{
            Closer: container.NewCloser(func(closeContext context.Context, file *os.File) error {
                return file.Close()
            }),
        },
    )

    if false == kernelInstance.ServiceContainer().Has(serviceName) {
        t.Fatalf("expected service to be registered")
    }
}

func TestApplicationRegisterService_PanicsAfterBoot(t *testing.T) {
    applicationInstance := NewApplication(context.Background(), ApplicationConfig{EnvironmentFiles: testhelper.NewEmbeddedEnvironmentFs(), PublicFiles: testhelper.NewEmbeddedStaticFs()})

    applicationInstance.Boot()

    testhelper.AssertPanicsWithError(t, func() {
        applicationInstance.RegisterService(
            "service.test",
            func(resolver containercontract.Resolver) (*os.File, error) {
                return nil, nil
            },
            container.RegisterOptions{},
        )
    }, "may not register services after boot")
}

func TestApplicationReservePhaseService_PanicsAfterBoot(t *testing.T) {
    applicationInstance := NewApplication(context.Background(), ApplicationConfig{EnvironmentFiles: testhelper.NewEmbeddedEnvironmentFs(), PublicFiles: testhelper.NewEmbeddedStaticFs()})

    applicationInstance.Boot()

    testhelper.AssertPanicsWithError(t, func() {
        _ = applicationInstance.ReservePhaseService("service.test.phase", containercontract.KindRequest)
    }, "may not reserve phase services after boot")
}

type anonymousProbeTokenSource struct{}

func (instance *anonymousProbeTokenSource) Name() string {
    return "anonymous"
}

func (instance *anonymousProbeTokenSource) Stateless() bool {
    return false
}

func (instance *anonymousProbeTokenSource) Resolve(
    runtimeInstance containercontract.Runtime,
    request httpcontract.Request,
) (securitycontract.Token, error) {
    return security.NewAnonymousToken(), nil
}

var _ securitycontract.TokenSource = (*anonymousProbeTokenSource)(nil)

func newSecurityWiringApplication(t *testing.T, mode string) *Application {
    t.Helper()

    applicationInstance := newCollisionTestApplication(t)
    applicationInstance.runtimeFlags = NewRuntimeFlags(RuntimeFlagsConfig{Mode: mode})

    builder := securityconfig.NewBuilder()
    builder.AddFirewall(
        "api",
        security.NewPathPrefixMatcher("/api"),
        &anonymousProbeTokenSource{},
        securityconfig.FirewallConfig{Override: securityconfig.FirewallOverride{AccessControl: openAccessControl()}},
    )

    applicationInstance.securityConfiguration = builder.MustBuild()

    return applicationInstance
}

func registeredListenerCount(t *testing.T, applicationInstance *Application) int {
    t.Helper()

    inspector := applicationInstance.kernel.EventDispatcher()

    total := 0
    for _, registeredEvent := range inspector.RegisteredEvents() {
        total = total + len(registeredEvent.Listeners)
    }

    return total
}

func TestRegisterSecurity_WiresTheFirewallManagerAndTheKernelListeners(t *testing.T) {
    applicationInstance := newSecurityWiringApplication(t, config.ModeHttp)

    if nil == applicationInstance.securityConfiguration {
        t.Fatalf("the probe configuration did not compile, so the assertions below would be vacuous")
    }

    listenersBefore := registeredListenerCount(t, applicationInstance)

    applicationInstance.registerSecurity()

    if false == applicationInstance.kernel.ServiceContainer().Has(security.ServiceFirewallManager) {
        t.Fatalf("expected the firewall manager to be registered")
    }

    listenersAfter := registeredListenerCount(t, applicationInstance)
    if listenersBefore >= listenersAfter {
        t.Fatalf("expected the security listeners to reach the dispatcher, got %d listeners over %d", listenersAfter, listenersBefore)
    }
}

func TestRegisterSecurity_AConsoleProcessResolvesTheManagerAndWiresNoListeners(t *testing.T) {
    cliApplication := newSecurityWiringApplication(t, config.ModeCli)

    listenersBefore := registeredListenerCount(t, cliApplication)

    cliApplication.registerSecurity()

    if false == cliApplication.kernel.ServiceContainer().Has(security.ServiceFirewallManager) {
        t.Fatalf("expected a console process with security configured to resolve the firewall manager")
    }

    listenersAfter := registeredListenerCount(t, cliApplication)
    if listenersBefore != listenersAfter {
        t.Fatalf("expected a console process to wire no security listeners, got %d listeners over %d", listenersAfter, listenersBefore)
    }

    unconfiguredApplication := newCollisionTestApplication(t)
    unconfiguredApplication.runtimeFlags = NewRuntimeFlags(RuntimeFlagsConfig{Mode: config.ModeHttp})

    unconfiguredApplication.registerSecurity()

    if true == unconfiguredApplication.kernel.ServiceContainer().Has(security.ServiceFirewallManager) {
        t.Fatalf("expected an application that declared no security to wire no firewall manager")
    }
}

type ttlRecordingSessionStorage struct {
    saveCalls int
    savedTtl  bound.Duration
}

func (instance *ttlRecordingSessionStorage) Load(runtimeInstance containercontract.Runtime, sessionId string, options sessioncontract.LoadOptions) (sessioncontract.LoadResult, error) {
    return sessioncontract.LoadResult{}, nil
}

func (instance *ttlRecordingSessionStorage) Save(runtimeInstance containercontract.Runtime, sessionId string, data map[string]any, ttl bound.Duration, options sessioncontract.SaveOptions) error {
    instance.saveCalls = instance.saveCalls + 1
    instance.savedTtl = ttl

    return nil
}

func (instance *ttlRecordingSessionStorage) Delete(runtimeInstance containercontract.Runtime, sessionId string, options sessioncontract.DeleteOptions) error {
    return nil
}

func (instance *ttlRecordingSessionStorage) CloseWithContext(closeContext context.Context) error {
    return nil
}

var _ sessioncontract.Storage = (*ttlRecordingSessionStorage)(nil)

func newSessionTtlTestApplication(t *testing.T, sessionTtl string) *Application {
    t.Helper()

    return newSessionTestApplicationFromValues(t, map[string]string{config.HttpSessionTtlKey: sessionTtl})
}

func newSessionTestApplicationFromValues(t *testing.T, values map[string]string) *Application {
    t.Helper()

    environment, environmentErr := config.NewEnvironment(
        context.Background(),
        &mapEnvironmentSource{
            values: values,
        },
    )
    if nil != environmentErr {
        t.Fatalf("unexpected environment error: %v", environmentErr)
    }

    configuration, configurationErr := config.NewConfiguration(environment, t.TempDir(), config.ConfigurationConfig{})
    if nil != configurationErr {
        t.Fatalf("unexpected configuration error: %v", configurationErr)
    }

    return &Application{
        ctx:                  context.Background(),
        configuration:        configuration,
        runtimeFlags:         NewRuntimeFlags(RuntimeFlagsConfig{Mode: config.ModeHttp}),
        kernel:               newTestKernel(),
        moduleConfigurations: make(map[string]any),
    }
}

func TestApplicationRegisterHttpSession_HandsTheConfiguredTtlToTheManager(t *testing.T) {
    applicationInstance := newSessionTtlTestApplication(t, "30m")

    storage := &ttlRecordingSessionStorage{}

    applicationInstance.RegisterService(
        session.ServiceSessionStorage,
        func(resolver containercontract.Resolver) (sessioncontract.Storage, error) {
            return storage, nil
        },
        container.RegisterOptions{},
    )

    registerSessionCollaborators(applicationInstance)
    applicationInstance.registerHttpSession()

    manager := session.SessionManagerMustFromResolver(t.Context(), applicationInstance.kernel.ServiceContainer())

    sessionInstance := mustSession(manager.NewSession(sessionRuntime()))
    sessionInstance.Set("key", "value")

    saveErr := manager.SaveSession(sessionRuntime(), sessionInstance)
    if nil != saveErr {
        t.Fatalf("unexpected save session error: %v", saveErr)
    }

    if 1 != storage.saveCalls {
        t.Fatalf("expected the manager to store the session once, got %d", storage.saveCalls)
    }

    if bound.Of(30*time.Minute) != storage.savedTtl {
        t.Fatalf("expected the configured session ttl to reach the storage, got %v", storage.savedTtl)
    }
}

func TestApplicationRegisterHttpSession_HandsTheConfiguredTombstoneRetentionAndTheKernelClockToTheManager(t *testing.T) {
    environment, environmentErr := config.NewEnvironment(
        context.Background(),
        &mapEnvironmentSource{
            values: map[string]string{
                config.HttpSessionTombstoneRetentionKey: "1h",
            },
        },
    )
    if nil != environmentErr {
        t.Fatalf("unexpected environment error: %v", environmentErr)
    }

    configuration, configurationErr := config.NewConfiguration(environment, t.TempDir(), config.ConfigurationConfig{})
    if nil != configurationErr {
        t.Fatalf("unexpected configuration error: %v", configurationErr)
    }

    frozenClock := clock.NewFrozenClock(time.Date(2026, time.October, 3, 12, 0, 0, 0, time.UTC))

    kernelInstance := newTestKernel()
    kernelInstance.clock = frozenClock

    applicationInstance := &Application{
        ctx:                  context.Background(),
        configuration:        configuration,
        runtimeFlags:         NewRuntimeFlags(RuntimeFlagsConfig{Mode: config.ModeHttp}),
        kernel:               kernelInstance,
        moduleConfigurations: make(map[string]any),
    }

    registerSessionCollaborators(applicationInstance)
    applicationInstance.registerHttpSession()

    manager := session.SessionManagerMustFromResolver(t.Context(), applicationInstance.kernel.ServiceContainer())

    sessionInstance := mustSession(manager.NewSession(sessionRuntime()))
    sessionInstance.Set("identity", "alice")
    if saveErr := manager.SaveSession(sessionRuntime(), sessionInstance); nil != saveErr {
        t.Fatalf("unexpected save error: %v", saveErr)
    }

    inFlightView := mustSession(manager.Session(sessionRuntime(), sessionInstance.Id()))
    if nil == inFlightView {
        t.Fatalf("expected the session to load")
    }

    if deleteErr := manager.DeleteSession(sessionRuntime(), sessionInstance.Id()); nil != deleteErr {
        t.Fatalf("unexpected delete error: %v", deleteErr)
    }

    frozenClock.Advance(30 * time.Minute)

    inFlightView.Set("lastSeen", "half an hour later")

    if saveErr := manager.SaveSession(sessionRuntime(), inFlightView); false == errors.Is(saveErr, session.ErrSessionDeleted) {
        t.Fatalf("expected the write-back inside the configured one-hour window to be refused, got %v", saveErr)
    }

    frozenClock.Advance(31 * time.Minute)

    inFlightView.Set("lastSeen", "an hour and a minute later")

    /* past the window the refusal comes from the storage, not from the remembered deletion */
    saveErr := manager.SaveSession(sessionRuntime(), inFlightView)
    if false == errors.Is(saveErr, session.ErrSessionDeleted) || false == strings.Contains(saveErr.Error(), "no longer stored") {
        t.Fatalf("expected the configured window to have lapsed on the kernel's clock, got %v", saveErr)
    }
}

func TestApplicationRegisterHttpSession_HandsAnUnlimitedTtlToTheStorageAsNoExpiry(t *testing.T) {
    applicationInstance := newSessionTtlTestApplication(t, "unlimited")

    storage := &ttlRecordingSessionStorage{}

    applicationInstance.RegisterService(
        session.ServiceSessionStorage,
        func(resolver containercontract.Resolver) (sessioncontract.Storage, error) {
            return storage, nil
        },
        container.RegisterOptions{},
    )

    registerSessionCollaborators(applicationInstance)
    applicationInstance.registerHttpSession()

    manager := session.SessionManagerMustFromResolver(t.Context(), applicationInstance.kernel.ServiceContainer())

    sessionInstance := mustSession(manager.NewSession(sessionRuntime()))
    sessionInstance.Set("key", "value")

    saveErr := manager.SaveSession(sessionRuntime(), sessionInstance)
    if nil != saveErr {
        t.Fatalf("unexpected save session error: %v", saveErr)
    }

    if false == storage.savedTtl.IsUnlimited() {
        t.Fatalf("expected an unlimited session ttl to store without expiry, got %v", storage.savedTtl)
    }
}

func TestApplicationRegisterCache_TheFallbackBackendIsBoundedAtTheDefaultCeiling(t *testing.T) {
    applicationInstance := newSessionTtlTestApplication(t, "30m")

    applicationInstance.RegisterService(
        clock.ServiceClock,
        func(resolver containercontract.Resolver) (clockcontract.Clock, error) {
            return clock.NewSystemClock(), nil
        },
        container.RegisterOptions{},
    )

    applicationInstance.registerCache()

    backend := container.MustFromResolver[cachecontract.Backend](t.Context(), applicationInstance.kernel.ServiceContainer(), cache.ServiceCacheBackend)
    defer func() { _ = backend.CloseWithContext(context.Background()) }()

    runtimeInstance := runtime.NewRun(context.Background(), applicationInstance.kernel.ServiceContainer().NewScope())
    keys := make([]string, 0, 10_001)
    for index := 0; index <= 10_000; index++ {
        key := "key-" + strconv.Itoa(index)
        keys = append(keys, key)

        if setErr := backend.Set(runtimeInstance, key, []byte("1"), bound.UnlimitedDuration(), cachecontract.SetOptions{}); nil != setErr {
            t.Fatalf("set error: %v", setErr)
        }
    }

    stored := 0
    for _, key := range keys {
        if found, _ := backend.Has(runtimeInstance, key); true == found {
            stored++
        }
    }

    if 10_000 != stored {
        t.Fatalf("expected the fallback backend to hold 10,000 entries, got %d", stored)
    }
}

func TestApplicationRegisterCache_LeavesEveryApplicationSuppliedServiceAlone(t *testing.T) {
    applicationInstance := newSessionTtlTestApplication(t, "30m")

    suppliedSerializer := cache.NewJsonSerializer()
    suppliedBackend := cache.NewInMemoryBackend(cache.InMemoryBackendConfig{MaxItems: bound.Of(128), CleanupInterval: bound.Of(time.Hour), Clock: clock.NewSystemClock()})
    suppliedCache := cache.NewManager(suppliedBackend, suppliedSerializer, cache.ManagerConfig{})

    applicationInstance.RegisterService(
        cache.ServiceCacheSerializer,
        func(resolver containercontract.Resolver) (cachecontract.Serializer, error) {
            return suppliedSerializer, nil
        },
        container.RegisterOptions{},
    )
    applicationInstance.RegisterService(
        cache.ServiceCacheBackend,
        func(resolver containercontract.Resolver) (cachecontract.Backend, error) {
            return suppliedBackend, nil
        },
        container.RegisterOptions{},
    )
    applicationInstance.RegisterService(
        cache.ServiceCache,
        func(resolver containercontract.Resolver) (cachecontract.Cache, error) {
            return suppliedCache, nil
        },
        container.RegisterOptions{},
    )

    applicationInstance.registerCache()

    if 0 != len(applicationInstance.bootCollisions) {
        t.Fatalf("expected the framework to register nothing over the application's own services, got %+v", applicationInstance.bootCollisions)
    }

    resolvedCache := container.MustFromResolver[cachecontract.Cache](t.Context(), applicationInstance.kernel.ServiceContainer(), cache.ServiceCache)
    if suppliedCache != resolvedCache {
        t.Fatalf("expected the application's own cache to be the one consumers resolve")
    }
}

func TestNewContainerLogger_LeavesNoDescriptorBehindWhenTheModuleConfigurationIsInvalid(t *testing.T) {
    logPath := filepath.Join(t.TempDir(), "application.log")

    testhelper.AssertPanicsWithError(
        t,
        func() {
            _ = newContainerLogger(
                logPath,
                logging.ReopenableFileWriterConfig{},
                loggingcontract.LevelDebug,
                map[string]any{
                    loggingcontract.LoggingConfigurationName: "not a logging configuration",
                },
                clock.NewSystemClock(),
                false,
                os.Stdout,
            )
        },
        "invalid logging configuration",
    )

    _, statErr := os.Stat(logPath)
    if false == os.IsNotExist(statErr) {
        t.Fatalf("expected the log file never to be created when the module configuration is refused, stat answered %v", statErr)
    }
}

func TestNewContainerLogger_OpensTheLogFileWhenEverythingItNeedsIsSound(t *testing.T) {
    logPath := filepath.Join(t.TempDir(), "application.log")

    logger := newContainerLogger(logPath, logging.ReopenableFileWriterConfig{}, loggingcontract.LevelDebug, nil, clock.NewSystemClock(), false, os.Stdout)
    if nil == logger {
        t.Fatalf("expected a logger")
    }

    if _, statErr := os.Stat(logPath); nil != statErr {
        t.Fatalf("expected the log file to be created, got %v", statErr)
    }
}

func TestBootContainer_TheApplicationsOwnLoggerIsSubstitutedNotCollided(t *testing.T) {
    applicationInstance := NewApplication(context.Background(), ApplicationConfig{EnvironmentFiles: testhelper.NewEmbeddedEnvironmentFs(), PublicFiles: testhelper.NewEmbeddedStaticFs()})

    ownLogger := logging.NewNopLogger()

    applicationInstance.RegisterService(
        logging.ServiceLogger,
        func(resolver containercontract.Resolver) (loggingcontract.Logger, error) {
            return ownLogger, nil
        },
        container.RegisterOptions{},
    )

    kernelInstance := applicationInstance.Boot()

    resolved, resolveErr := logging.LoggerFromResolver(t.Context(), kernelInstance.ServiceContainer())
    if nil != resolveErr {
        t.Fatalf("unexpected resolve error: %v", resolveErr)
    }

    if ownLogger != resolved {
        t.Fatalf("expected the application's own logger to be served, got %T", resolved)
    }
}

func TestBootContainer_AFailingLoggerProviderFailsTheBoot(t *testing.T) {
    applicationInstance := NewApplication(context.Background(), ApplicationConfig{EnvironmentFiles: testhelper.NewEmbeddedEnvironmentFs(), PublicFiles: testhelper.NewEmbeddedStaticFs()})

    applicationInstance.RegisterService(
        logging.ServiceLogger,
        func(resolver containercontract.Resolver) (loggingcontract.Logger, error) {
            return nil, errors.New("logger backend unavailable")
        },
        container.RegisterOptions{},
    )

    testhelper.AssertPanicsWithError(t, func() {
        openBootRuntime(t, applicationInstance)
        applicationInstance.bootContainer()
    }, "the configured logger cannot be built")
}

func TestNewContainerLogger_CreatesTheLogDirectory(t *testing.T) {
    logPath := filepath.Join(t.TempDir(), "nested", "deep", "app.log")

    logger := newContainerLogger(logPath, logging.ReopenableFileWriterConfig{}, loggingcontract.LevelDebug, nil, clock.NewSystemClock(), false, os.Stdout)

    logger.Emergency("directory created", nil)

    fileInfo, statErr := os.Stat(logPath)
    if nil != statErr {
        t.Fatalf("expected the log file inside the created directory, got %v", statErr)
    }

    if 0 == fileInfo.Size() {
        t.Fatalf("expected the record inside the created file")
    }
}

func TestBootContainer_TheSerializerManagerIsSubstitutedNotCollided(t *testing.T) {
    applicationInstance := NewApplication(context.Background(), ApplicationConfig{EnvironmentFiles: testhelper.NewEmbeddedEnvironmentFs(), PublicFiles: testhelper.NewEmbeddedStaticFs()})

    ownManager, managerErr := serializer.NewSerializerManager(
        map[string]serializercontract.Serializer{
            "application/json": serializer.NewJsonSerializer(),
            "application/xml":  serializer.NewJsonSerializer(),
        },
        serializer.SerializerManagerConfig{},
    )
    if nil != managerErr {
        t.Fatalf("unexpected manager error: %v", managerErr)
    }

    applicationInstance.RegisterService(
        serializer.ServiceSerializerManager,
        func(resolver containercontract.Resolver) (*serializer.SerializerManager, error) {
            return ownManager, nil
        },
        container.RegisterOptions{},
    )

    kernelInstance := applicationInstance.Boot()

    resolved, resolveErr := container.FromResolver[*serializer.SerializerManager](
        t.Context(),
        kernelInstance.ServiceContainer(),
        serializer.ServiceSerializerManager,
    )
    if nil != resolveErr {
        t.Fatalf("unexpected resolve error: %v", resolveErr)
    }

    if ownManager != resolved {
        t.Fatalf("expected the application's own serializer manager to be served")
    }
}

func TestBootContainer_TheValidatorAndUrlGeneratorAreSubstitutedNotCollided(t *testing.T) {
    applicationInstance := NewApplication(context.Background(), ApplicationConfig{EnvironmentFiles: testhelper.NewEmbeddedEnvironmentFs(), PublicFiles: testhelper.NewEmbeddedStaticFs()})

    ownValidator := validation.NewValidator(validation.ValidatorConfig{})
    ownUrlGenerator := http.NewUrlGenerator(http.NewRouteRegistry(), http.UrlGeneratorConfig{})

    applicationInstance.RegisterService(
        validation.ServiceValidator,
        func(resolver containercontract.Resolver) (*validation.Validator, error) {
            return ownValidator, nil
        },
        container.RegisterOptions{},
    )

    applicationInstance.RegisterService(
        http.ServiceUrlGenerator,
        func(resolver containercontract.Resolver) (httpcontract.UrlGenerator, error) {
            return ownUrlGenerator, nil
        },
        container.RegisterOptions{},
    )

    kernelInstance := applicationInstance.Boot()

    resolvedValidator, validatorErr := container.FromResolver[*validation.Validator](
        t.Context(),
        kernelInstance.ServiceContainer(),
        validation.ServiceValidator,
    )
    if nil != validatorErr {
        t.Fatalf("unexpected validator resolve error: %v", validatorErr)
    }

    if ownValidator != resolvedValidator {
        t.Fatalf("expected the application's own validator to be served")
    }

    resolvedUrlGenerator, urlGeneratorErr := container.FromResolver[httpcontract.UrlGenerator](
        t.Context(),
        kernelInstance.ServiceContainer(),
        http.ServiceUrlGenerator,
    )
    if nil != urlGeneratorErr {
        t.Fatalf("unexpected url generator resolve error: %v", urlGeneratorErr)
    }

    if ownUrlGenerator != resolvedUrlGenerator {
        t.Fatalf("expected the application's own url generator to be served")
    }
}

func TestBootContainer_TheDefaultSerializerAnswersItsDocumentedResolvers(t *testing.T) {
    applicationInstance := NewApplication(context.Background(), ApplicationConfig{EnvironmentFiles: testhelper.NewEmbeddedEnvironmentFs(), PublicFiles: testhelper.NewEmbeddedStaticFs()})

    kernelInstance := applicationInstance.Boot()

    resolved, resolveErr := container.FromResolver[serializercontract.Serializer](
        t.Context(),
        kernelInstance.ServiceContainer(),
        serializer.ServiceSerializer,
    )
    if nil != resolveErr {
        t.Fatalf("unexpected resolve error: %v", resolveErr)
    }

    if nil == resolved {
        t.Fatalf("expected the default serializer to be registered")
    }

    if false == strings.HasPrefix(resolved.ContentType(), "application/json") {
        t.Fatalf("expected the json serializer as the default, got %q", resolved.ContentType())
    }
}

func TestBootContainer_TheApplicationsOwnDefaultSerializerIsSubstitutedNotCollided(t *testing.T) {
    applicationInstance := NewApplication(context.Background(), ApplicationConfig{EnvironmentFiles: testhelper.NewEmbeddedEnvironmentFs(), PublicFiles: testhelper.NewEmbeddedStaticFs()})

    ownSerializer := serializer.NewPlainTextSerializer(serializer.PlainTextSerializerConfig{})

    applicationInstance.RegisterService(
        serializer.ServiceSerializer,
        func(resolver containercontract.Resolver) (serializercontract.Serializer, error) {
            return ownSerializer, nil
        },
        container.RegisterOptions{},
    )

    kernelInstance := applicationInstance.Boot()

    resolved, resolveErr := container.FromResolver[serializercontract.Serializer](
        t.Context(),
        kernelInstance.ServiceContainer(),
        serializer.ServiceSerializer,
    )
    if nil != resolveErr {
        t.Fatalf("unexpected resolve error: %v", resolveErr)
    }

    if ownSerializer != resolved {
        t.Fatalf("expected the application's own default serializer to be served")
    }
}

func TestApplication_RegisterScopedAfterBootPanics(t *testing.T) {
    applicationInstance := NewApplication(context.Background(), ApplicationConfig{EnvironmentFiles: testhelper.NewEmbeddedEnvironmentFs(), PublicFiles: testhelper.NewEmbeddedStaticFs()})

    applicationInstance.Boot()

    testhelper.AssertPanicsWithError(t, func() {
        applicationInstance.RegisterScopedService(
            "app.request.probe",
            func(resolver containercontract.Resolver) (*os.File, error) {
                return nil, nil
            },
            container.RegisterOptions{},
        )
    }, "may not register scoped services after boot")
}

func TestApplication_AScopedNameCollidingWithAContainerServiceIsReportedAtBoot(t *testing.T) {
    kernelInstance := newTestKernel()
    applicationInstance := newScopedServiceApplication(kernelInstance)

    applicationInstance.RegisterService(
        "app.thing",
        func(resolver containercontract.Resolver) (*scopedRequestProbe, error) {
            return &scopedRequestProbe{value: "container"}, nil
        },
        container.RegisterOptions{TypeRegistrationDisabled: true},
    )

    applicationInstance.RegisterScopedService(
        "app.thing",
        func(resolver containercontract.Resolver) (*scopedRequestProbe, error) {
            return &scopedRequestProbe{value: "scoped"}, nil
        },
        container.RegisterOptions{TypeRegistrationDisabled: true},
    )

    if 1 != len(applicationInstance.bootCollisions) {
        t.Fatalf("expected exactly one recorded collision, got %d", len(applicationInstance.bootCollisions))
    }

    if bootCollisionKindScopedService != applicationInstance.bootCollisions[0].kind {
        t.Fatalf("expected the collision to name the scoped lifetime, got %q", applicationInstance.bootCollisions[0].kind)
    }

    testhelper.AssertPanicsWithError(t, func() {
        applicationInstance.panicOnBootCollisions()
    }, "duplicate registrations detected at boot")
}

func TestBoot_TheRegisteredTransportsAreClosedByAProcessThatNeverResolvesTheMap(t *testing.T) {
    applicationInstance := NewApplication(context.Background(), ApplicationConfig{EnvironmentFiles: testhelper.NewEmbeddedEnvironmentFs(), PublicFiles: testhelper.NewEmbeddedStaticFs()})

    transport := &recordingCloseTransport{}

    messagebus.RegisterTransports(
        applicationInstance,
        map[string]messagebuscontract.Transport{"async": transport},
    )

    kernelInstance := applicationInstance.Boot()

    if closeErr := kernelInstance.ServiceContainer().CloseWithContext(context.Background()); nil != closeErr {
        t.Fatalf("unexpected container close error: %v", closeErr)
    }

    if false == transport.closed.Load() {
        t.Fatalf("expected the boot-built closer to close the registered transport")
    }
}

func TestBoot_ResolvingTheTransportsMapStillOrdersTheTeardownAfterTheBootBuild(t *testing.T) {
    applicationInstance := NewApplication(context.Background(), ApplicationConfig{EnvironmentFiles: testhelper.NewEmbeddedEnvironmentFs(), PublicFiles: testhelper.NewEmbeddedStaticFs()})

    transport := &recordingCloseTransport{}

    messagebus.RegisterTransports(
        applicationInstance,
        map[string]messagebuscontract.Transport{"async": transport},
    )

    kernelInstance := applicationInstance.Boot()
    serviceContainer := kernelInstance.ServiceContainer()

    resolved := messagebus.TransportsMustFromResolver(t.Context(), serviceContainer)
    if transport != resolved["async"] {
        t.Fatalf("expected the registered transport to resolve")
    }

    if closeErr := serviceContainer.CloseWithContext(context.Background()); nil != closeErr {
        t.Fatalf("unexpected container close error: %v", closeErr)
    }

    if false == transport.closed.Load() {
        t.Fatalf("expected the resolved transports to still be closed")
    }
}

func TestBoot_NoTransportsRegisteredBuildsNoCloser(t *testing.T) {
    applicationInstance := NewApplication(context.Background(), ApplicationConfig{EnvironmentFiles: testhelper.NewEmbeddedEnvironmentFs(), PublicFiles: testhelper.NewEmbeddedStaticFs()})

    kernelInstance := applicationInstance.Boot()

    if true == kernelInstance.ServiceContainer().Has(messagebus.ServiceTransportsCloser) {
        t.Fatalf("expected no transports closer where no transports were registered")
    }
}

func TestBootContainer_TheJournalOfAConsoleProcessReopensOnSighup(t *testing.T) {
    directory := t.TempDir()
    logPath := filepath.Join(directory, "application.log")
    rotatedPath := filepath.Join(directory, "application.log.1")

    applicationInstance := newEnvironmentRefusalApplication(t, config.ModeCli, map[string]string{config.EnvironmentNameKey: "dev", config.LogPathKey: logPath})
    openBootRuntime(t, applicationInstance)
    applicationInstance.bootContainer()

    logger, resolveErr := logging.LoggerFromResolver(t.Context(), applicationInstance.kernel.ServiceContainer())
    if nil != resolveErr {
        t.Fatalf("unexpected resolve error: %v", resolveErr)
    }
    defer func() { _ = applicationInstance.kernel.ServiceContainer().CloseWithContext(context.Background()) }()

    logger.Emergency("before rotation", nil)

    renameErr := os.Rename(logPath, rotatedPath)
    if nil != renameErr {
        t.Fatalf("unexpected rename error: %v", renameErr)
    }

    killErr := syscall.Kill(os.Getpid(), syscall.SIGHUP)
    if nil != killErr {
        t.Fatalf("unexpected kill error: %v", killErr)
    }

    deadline := time.Now().Add(5 * time.Second)
    for {
        logger.Emergency("after rotation", nil)

        content, readErr := os.ReadFile(logPath)
        if nil == readErr && true == strings.Contains(string(content), "after rotation") {
            return
        }

        if true == time.Now().After(deadline) {
            t.Fatalf("the console journal was not reopened after the signal; the path answered %v", readErr)
        }

        time.Sleep(10 * time.Millisecond)
    }
}

func TestBootContainer_ARelativeLogPathIsAnchoredToTheProjectDirectoryUnderACreatedParent(t *testing.T) {
    relativePath := filepath.Join("var", "log", "nested", "application.log")

    applicationInstance := newEnvironmentRefusalApplication(t, config.ModeCli, map[string]string{config.EnvironmentNameKey: "dev", config.LogPathKey: relativePath})
    openBootRuntime(t, applicationInstance)
    applicationInstance.bootContainer()

    logger, resolveErr := logging.LoggerFromResolver(t.Context(), applicationInstance.kernel.ServiceContainer())
    if nil != resolveErr {
        t.Fatalf("unexpected resolve error: %v", resolveErr)
    }
    defer func() { _ = applicationInstance.kernel.ServiceContainer().CloseWithContext(context.Background()) }()

    logger.Emergency("anchored", nil)

    anchoredPath := filepath.Join(applicationInstance.Configuration().Kernel().ProjectDirectory(), relativePath)

    content, readErr := os.ReadFile(anchoredPath)
    if nil != readErr {
        t.Fatalf("expected the journal at %q under the project directory, got %v", anchoredPath, readErr)
    }

    if false == strings.Contains(string(content), "anchored") {
        t.Fatalf("expected the journal line under the project directory, got %q", string(content))
    }
}

func TestBoot_TheRegisteredBusesCloseBeforeTheTransportsTheyRouteTo(t *testing.T) {
    applicationInstance := NewApplication(context.Background(), ApplicationConfig{EnvironmentFiles: testhelper.NewEmbeddedEnvironmentFs(), PublicFiles: testhelper.NewEmbeddedStaticFs()})

    messagebus.RegisterTransports(
        applicationInstance,
        map[string]messagebuscontract.Transport{"async": &recordingCloseTransport{}},
    )

    for _, busName := range []string{messagebus.ServiceBus, messagebus.ServiceConsumeBus} {
        applicationInstance.RegisterService(
            busName,
            func(resolver containercontract.Resolver) (messagebuscontract.Bus, error) {
                return &teardownOrderProbeBus{}, nil
            },
            container.RegisterOptions{TypeRegistrationDisabled: true},
        )
    }

    serviceContainer := applicationInstance.Boot().ServiceContainer()
    defer func() { _ = serviceContainer.CloseWithContext(context.Background()) }()

    for _, busName := range []string{messagebus.ServiceBus, messagebus.ServiceConsumeBus} {
        _ = container.MustFromResolver[messagebuscontract.Bus](t.Context(), serviceContainer, busName)
    }

    plan := serviceContainer.(interface {
        TeardownPlan() []containercontract.TeardownPlanEntry
    }).TeardownPlan()

    for _, busName := range []string{messagebus.ServiceBus, messagebus.ServiceConsumeBus} {
        ordered := false
        for _, entry := range plan {
            if "service:"+busName == entry.NodeKey && true == slices.Contains(entry.Dependencies, "service:"+messagebus.ServiceTransportsCloser) {
                ordered = true
            }
        }

        if false == ordered {
            t.Fatalf("expected %s ordered before the transports closer, got %+v", busName, plan)
        }
    }
}

func TestBuildMessageBusTransportsCloser_FailsWhenTheBusCannotBeOrderedBeforeItsTransports(t *testing.T) {
    for _, busName := range []string{messagebus.ServiceBus, messagebus.ServiceConsumeBus} {
        t.Run(busName, func(t *testing.T) {
            applicationInstance := newEnvironmentRefusalApplication(t, config.ModeCli, map[string]string{config.EnvironmentNameKey: "dev"})

            applicationInstance.RegisterService(
                busName,
                func(resolver containercontract.Resolver) (messagebuscontract.Bus, error) {
                    return &teardownOrderProbeBus{}, nil
                },
                container.RegisterOptions{TypeRegistrationDisabled: true},
            )

            applicationInstance.RegisterService(
                messagebus.ServiceTransportsCloser,
                func(resolver containercontract.Resolver) (*messagebus.TransportsCloser, error) {
                    return &messagebus.TransportsCloser{}, nil
                },
                container.RegisterOptions{TeardownDependencyNames: []string{busName}},
            )

            defer func() {
                panicErr, isPanicErr := recover().(*exception.Error)
                if false == isPanicErr || "could not order the message bus before its transports" != panicErr.Message() {
                    t.Fatalf("expected the boot to be refused, got %v", panicErr)
                }

                if busName != panicErr.Context()["serviceName"] {
                    t.Fatalf("expected the refusal to name the bus, got %v", panicErr.Context())
                }

                if false == errors.Is(panicErr, container.ErrCircularDependency) {
                    t.Fatalf("expected the ring refusal in the chain, got %v", panicErr)
                }
            }()

            openBootRuntime(t, applicationInstance)

            applicationInstance.buildMessageBusTransportsCloser()
        })
    }
}

func TestBuildMessageBusTransportsCloser_FailsWhenTheTransportsCloserCannotBeBuilt(t *testing.T) {
    applicationInstance := newEnvironmentRefusalApplication(t, config.ModeCli, map[string]string{config.EnvironmentNameKey: "dev"})

    providerErr := errors.New("transports closer provider failed")

    applicationInstance.RegisterService(
        messagebus.ServiceTransportsCloser,
        func(resolver containercontract.Resolver) (*messagebus.TransportsCloser, error) {
            return nil, providerErr
        },
        container.RegisterOptions{},
    )

    defer func() {
        panicErr, isPanicErr := recover().(*exception.Error)
        if false == isPanicErr || "could not build the message bus transports closer" != panicErr.Message() {
            t.Fatalf("expected the boot to be refused, got %v", panicErr)
        }

        if messagebus.ServiceTransportsCloser != panicErr.Context()["serviceName"] {
            t.Fatalf("expected the refusal to name the closer, got %v", panicErr.Context())
        }

        if false == errors.Is(panicErr, providerErr) {
            t.Fatalf("expected the provider's error in the chain, got %v", panicErr)
        }
    }()

    openBootRuntime(t, applicationInstance)

    applicationInstance.buildMessageBusTransportsCloser()
}

func TestApplicationRegisterService_AfterBootRefusalNamesTheService(t *testing.T) {
    applicationInstance := NewApplication(context.Background(), ApplicationConfig{EnvironmentFiles: testhelper.NewEmbeddedEnvironmentFs(), PublicFiles: testhelper.NewEmbeddedStaticFs()})

    applicationInstance.Boot()

    for name, register := range map[string]func(){
        "service": func() {
            applicationInstance.RegisterService("service.late", func(resolver containercontract.Resolver) (*os.File, error) { return nil, nil }, container.RegisterOptions{})
        },
        "scoped service": func() {
            applicationInstance.RegisterScopedService("service.late", func(resolver containercontract.Resolver) (*os.File, error) { return nil, nil }, container.RegisterOptions{})
        },
    } {
        t.Run(name, func(t *testing.T) {
            defer func() {
                panicErr, isPanicErr := recover().(*exception.Error)
                if false == isPanicErr {
                    t.Fatalf("expected the late registration to be refused with an exception error")
                }

                if "service.late" != panicErr.Context()["serviceName"] {
                    t.Fatalf("expected the refusal to name the service, got %v", panicErr.Context())
                }
            }()

            register()
        })
    }
}

func TestNewContainerLogger_RefusesADirectoryItCannotCreateNamingTheDirectory(t *testing.T) {
    inTheWay := filepath.Join(t.TempDir(), "file")
    if writeErr := os.WriteFile(inTheWay, []byte("x"), 0o644); nil != writeErr {
        t.Fatalf("could not put a file in the way: %v", writeErr)
    }

    logPath := filepath.Join(inTheWay, "app.log")

    defer func() {
        panicErr, isPanicErr := recover().(*exception.Error)
        if false == isPanicErr || "failed to open log file" != panicErr.Message() {
            t.Fatalf("expected the log file to be refused, got %v", panicErr)
        }

        var directoryErr *exception.Error
        if false == errors.As(panicErr.Unwrap(), &directoryErr) || "failed to create the log directory" != directoryErr.Message() {
            t.Fatalf("expected the writer's directory refusal as the cause, got %v", panicErr.Unwrap())
        }

        if inTheWay != directoryErr.Context()["directory"] || logPath != directoryErr.Context()["path"] {
            t.Fatalf("expected the refusal to name the directory beside the file, got %v", directoryErr.Context())
        }
    }()

    _ = newContainerLogger(logPath, logging.ReopenableFileWriterConfig{}, loggingcontract.LevelDebug, nil, clock.NewSystemClock(), false, os.Stdout)
}

func TestBootContainer_TheConsoleJournalOfACommandIsStandardError(t *testing.T) {
    for _, testCase := range []struct {
        mode     string
        onStderr bool
    }{
        {mode: config.ModeCli, onStderr: true},
        {mode: config.ModeHttp, onStderr: false},
    } {
        stdoutRead, stdoutWrite, stdoutPipeErr := os.Pipe()
        stderrRead, stderrWrite, stderrPipeErr := os.Pipe()
        if nil != stdoutPipeErr || nil != stderrPipeErr {
            t.Fatalf("unexpected pipe error: %v %v", stdoutPipeErr, stderrPipeErr)
        }

        originalStdout, originalStderr := os.Stdout, os.Stderr
        os.Stdout, os.Stderr = stdoutWrite, stderrWrite

        applicationInstance := newEnvironmentRefusalApplication(t, testCase.mode, map[string]string{config.EnvironmentNameKey: "dev", config.LogPathKey: ""})
        openBootRuntime(t, applicationInstance)
        applicationInstance.bootContainer()

        logger, resolveErr := logging.LoggerFromResolver(t.Context(), applicationInstance.kernel.ServiceContainer())
        if nil == resolveErr {
            logger.Emergency("console journal probe", nil)
        }

        os.Stdout, os.Stderr = originalStdout, originalStderr
        _ = applicationInstance.kernel.ServiceContainer().CloseWithContext(context.Background())
        _ = stdoutWrite.Close()
        _ = stderrWrite.Close()

        if nil != resolveErr {
            t.Fatalf("%s: unexpected resolve error: %v", testCase.mode, resolveErr)
        }

        stdoutContent, _ := io.ReadAll(stdoutRead)
        stderrContent, _ := io.ReadAll(stderrRead)

        if testCase.onStderr != strings.Contains(string(stderrContent), "console journal probe") || testCase.onStderr == strings.Contains(string(stdoutContent), "console journal probe") {
            t.Fatalf("%s: expected the record on stderr=%v, got stdout %q and stderr %q", testCase.mode, testCase.onStderr, stdoutContent, stderrContent)
        }
    }
}

func TestBootContainer_TheFrameworkProvidersResolveTheirKernelValues(t *testing.T) {
    applicationInstance := NewApplication(context.Background(), ApplicationConfig{EnvironmentFiles: testhelper.NewEmbeddedEnvironmentFs(), PublicFiles: testhelper.NewEmbeddedStaticFs()})
    serviceContainer := applicationInstance.Boot().ServiceContainer()
    defer func() { _ = serviceContainer.CloseWithContext(context.Background()) }()

    expectedDependencies := map[string][]string{
        logging.ServiceLogger:         {clock.ServiceClock, config.ServiceConfig},
        http.ServiceUrlGenerator:      {http.ServiceRouteRegistry},
        session.ServiceSessionStorage: {clock.ServiceClock},
        session.ServiceSessionManager: {clock.ServiceClock, config.ServiceConfig, session.ServiceSessionStorage},
    }

    for serviceName := range expectedDependencies {
        if _, getErr := serviceContainer.Get(t.Context(), serviceName); nil != getErr {
            t.Fatalf("unexpected get error for %s: %v", serviceName, getErr)
        }
    }

    dependenciesByNode := make(map[string]map[string]struct{})
    for _, entry := range serviceContainer.(interface {
        TeardownPlan() []containercontract.TeardownPlanEntry
    }).TeardownPlan() {
        dependencies := make(map[string]struct{}, len(entry.Dependencies))
        for _, dependency := range entry.Dependencies {
            dependencies[dependency] = struct{}{}
        }

        dependenciesByNode[entry.NodeKey] = dependencies
        for _, alias := range entry.Aliases {
            dependenciesByNode[alias] = dependencies
        }
    }

    for serviceName, dependencyNames := range expectedDependencies {
        dependencies, listed := dependenciesByNode["service:"+serviceName]
        if false == listed {
            t.Fatalf("expected %s in the teardown plan", serviceName)
        }

        for _, dependencyName := range dependencyNames {
            if _, recorded := dependencies["service:"+dependencyName]; false == recorded {
                t.Fatalf("expected %s ordered before %s, got %v", serviceName, dependencyName, dependencies)
            }
        }
    }
}

func TestApplication_WiresTheSessionStorageTimeoutFromTheEnvironment(t *testing.T) {
    for _, row := range []struct {
        name   string
        values map[string]string
        check  func(resolved bound.Resolved[time.Duration]) bool
    }{
        {"declared", map[string]string{config.HttpSessionStorageTimeoutKey: "2s"}, func(resolved bound.Resolved[time.Duration]) bool { return 2*time.Second == resolved.Value && false == resolved.Unlimited }},
        {"unlimited", map[string]string{config.HttpSessionStorageTimeoutKey: "unlimited"}, func(resolved bound.Resolved[time.Duration]) bool { return true == resolved.Unlimited }},
        {"unset", map[string]string{}, func(resolved bound.Resolved[time.Duration]) bool { return 5*time.Second == resolved.Value && false == resolved.Unlimited }},
    } {
        t.Run(row.name, func(t *testing.T) {
            applicationInstance := newSessionTestApplicationFromValues(t, row.values)

            applicationInstance.RegisterService(
                session.ServiceSessionStorage,
                func(resolver containercontract.Resolver) (sessioncontract.Storage, error) {
                    return &ttlRecordingSessionStorage{}, nil
                },
                container.RegisterOptions{},
            )

            registerSessionCollaborators(applicationInstance)
            applicationInstance.registerHttpSession()

            manager := session.SessionManagerMustFromResolver(t.Context(), applicationInstance.kernel.ServiceContainer())

            resolved, resolveErr := session.ResolveStorageTimeout(manager)
            if nil != resolveErr || false == row.check(resolved) {
                t.Fatalf("unexpected storage timeout %+v, %v", resolved, resolveErr)
            }
        })
    }
}

type requestTypeUnknownRuleBody struct {
    Name string `json:"name" validate:"noSuchRule"`
}

type requestTypeBrokenPatternBody struct {
    Code string `json:"code" validate:"regex=^[a$"`
}

type requestTypeSoundBody struct {
    Name string `json:"name" validate:"notBlank"`
}

type requestTypeUnpassableRuleBody struct {
    At *time.Time `json:"at" validate:"notBlank"`
}

type requestTypeApplicationRuleBody struct {
    Name string `json:"name" validate:"applicationRule"`
}

type requestTypeApplicationConstraint struct{}

func (instance *requestTypeApplicationConstraint) Validate(validationContext validationcontract.ValidationContext, value any) validationcontract.ValidationError {
    return nil
}

func requestTypeTestHandler(runtimeInstance containercontract.Runtime, writer nethttp.ResponseWriter, request httpcontract.Request) (httpcontract.Response, error) {
    return http.EmptyResponse(nethttp.StatusNoContent), nil
}

func requestTypeRefusal(t *testing.T, applicationInstance *Application) (refusal *exception.Error) {
    t.Helper()

    defer func() {
        if recovered := recover(); nil != recovered {
            refusal, _ = recovered.(*exception.Error)
            if nil == refusal {
                t.Fatalf("expected an *exception.Error, got %v", recovered)
            }
        }
    }()

    applicationInstance.verifyRequestTypes(applicationInstance.kernel.BootRuntime())

    return nil
}

func newRequestTypeBootApplication(t *testing.T) *Application {
    t.Helper()

    applicationInstance := newEnvironmentKeyBootApplication(t, nil)
    applicationInstance.RegisterService(
        validation.ServiceValidator,
        func(resolver containercontract.Resolver) (*validation.Validator, error) {
            return validation.NewValidator(validation.ValidatorConfig{}), nil
        },
        container.RegisterOptions{},
    )
    openBootRuntime(t, applicationInstance)

    return applicationInstance
}

func TestApplicationBoot_RequestTypeWithAnUnknownRule_Refused(t *testing.T) {
    applicationInstance := newRequestTypeBootApplication(t)
    applicationInstance.kernel.HttpRouter().Handle("/items", requestTypeTestHandler, httpcontract.RouteOptions{Name: "items", RequestType: reflect.TypeFor[requestTypeUnknownRuleBody]()})
    applicationInstance.kernel.HttpRouter().Handle("/sound", requestTypeTestHandler, httpcontract.RouteOptions{RequestType: reflect.TypeFor[requestTypeSoundBody]()})

    refusal := requestTypeRefusal(t, applicationInstance)
    if nil == refusal || "a route's request type declares a validate tag no value can pass" != refusal.Message() || false == errors.Is(refusal, validation.ErrTypeDeclarationRefused) {
        t.Fatalf("expected the boot refused over the request type, got %v", refusal)
    }

    routes, _ := refusal.Context()["routes"].(map[string]string)
    if 1 != len(routes) || "application.requestTypeUnknownRuleBody" != routes["items"] {
        t.Fatalf("expected the refused route named with its type, got %#v", refusal.Context()["routes"])
    }
}

func TestApplicationBoot_RequestTypeWithARuleItsFieldCannotPass_Refused(t *testing.T) {
    applicationInstance := newRequestTypeBootApplication(t)
    applicationInstance.kernel.HttpRouter().Handle("/items", requestTypeTestHandler, httpcontract.RouteOptions{Name: "items", RequestType: reflect.TypeFor[requestTypeUnpassableRuleBody]()})

    refusal := requestTypeRefusal(t, applicationInstance)
    if nil == refusal || false == errors.Is(refusal, validation.ErrTypeDeclarationRefused) {
        t.Fatalf("expected the boot refused over the request type, got %v", refusal)
    }

    if routes, _ := refusal.Context()["routes"].(map[string]string); "application.requestTypeUnpassableRuleBody" != routes["items"] {
        t.Fatalf("expected the refused route named with its type, got %#v", refusal.Context()["routes"])
    }
}

func TestApplicationBoot_RequestTypeOfAnUnnamedRoute_NamedByItsPattern(t *testing.T) {
    applicationInstance := newRequestTypeBootApplication(t)
    applicationInstance.kernel.HttpRouter().Handle("/items", requestTypeTestHandler, httpcontract.RouteOptions{RequestType: reflect.TypeFor[requestTypeBrokenPatternBody]()})

    refusal := requestTypeRefusal(t, applicationInstance)
    if nil == refusal {
        t.Fatalf("expected the boot refused")
    }

    if routes, _ := refusal.Context()["routes"].(map[string]string); "application.requestTypeBrokenPatternBody" != routes["/items"] {
        t.Fatalf("expected the route named by its pattern, got %#v", refusal.Context()["routes"])
    }
}

func TestApplicationBoot_TwoRefusedRequestTypesUnderOneLabel_BothNamed(t *testing.T) {
    applicationInstance := newRequestTypeBootApplication(t)
    applicationInstance.kernel.HttpRouter().Handle("/items", requestTypeTestHandler, httpcontract.RouteOptions{Methods: []string{"POST"}, RequestType: reflect.TypeFor[requestTypeBrokenPatternBody]()})
    applicationInstance.kernel.HttpRouter().Handle("/items", requestTypeTestHandler, httpcontract.RouteOptions{Methods: []string{"PUT"}, RequestType: reflect.TypeFor[requestTypeUnknownRuleBody]()})

    refusal := requestTypeRefusal(t, applicationInstance)
    if nil == refusal {
        t.Fatalf("expected the boot refused")
    }

    if routes, _ := refusal.Context()["routes"].(map[string]string); "application.requestTypeBrokenPatternBody, application.requestTypeUnknownRuleBody" != routes["/items"] {
        t.Fatalf("expected both refused types named under the one label, got %#v", refusal.Context()["routes"])
    }
}

func TestApplicationBoot_TypeDescribedThroughOpenApi_Refused(t *testing.T) {
    applicationInstance := newRequestTypeBootApplication(t)
    registry := openapi.NewRegistry()
    registry.Describe("items", openapi.Descriptor{RequestType: reflect.TypeFor[requestTypeUnknownRuleBody]()})
    applicationInstance.RegisterService(
        openapi.ServiceOpenApiRegistry,
        func(resolver containercontract.Resolver) (*openapi.Registry, error) {
            return registry, nil
        },
        container.RegisterOptions{},
    )
    applicationInstance.kernel.HttpRouter().Handle("/items", requestTypeTestHandler, httpcontract.RouteOptions{Name: "items"})

    refusal := requestTypeRefusal(t, applicationInstance)
    if nil == refusal {
        t.Fatalf("expected the described type refused")
    }

    if routes, _ := refusal.Context()["routes"].(map[string]string); "application.requestTypeUnknownRuleBody" != routes["items"] {
        t.Fatalf("expected the described route named, got %#v", refusal.Context()["routes"])
    }
}

func TestApplicationBoot_DescriptorUnderAnEmptyName_ReachesNoUnnamedRoute(t *testing.T) {
    applicationInstance := newRequestTypeBootApplication(t)
    registry := openapi.NewRegistry()
    registry.Describe("", openapi.Descriptor{RequestType: reflect.TypeFor[requestTypeUnknownRuleBody]()})
    applicationInstance.RegisterService(
        openapi.ServiceOpenApiRegistry,
        func(resolver containercontract.Resolver) (*openapi.Registry, error) {
            return registry, nil
        },
        container.RegisterOptions{},
    )
    applicationInstance.kernel.HttpRouter().Handle("/items", requestTypeTestHandler, httpcontract.RouteOptions{})

    if refusal := requestTypeRefusal(t, applicationInstance); nil != refusal {
        t.Fatalf("expected an unnamed route to carry no described type, got %v", refusal)
    }
}

func openApiDescriptorRefusal(t *testing.T, applicationInstance *Application) (refusal *exception.Error) {
    t.Helper()

    defer func() {
        if recovered := recover(); nil != recovered {
            refusal, _ = recovered.(*exception.Error)
            if nil == refusal {
                t.Fatalf("expected an *exception.Error, got %v", recovered)
            }
        }
    }()

    applicationInstance.verifyOpenApiDescriptors(applicationInstance.kernel.BootRuntime())

    return nil
}

func TestApplicationBoot_OpenApiDescriptorTheGeneratorRefuses_RefusedAtBoot(t *testing.T) {
    for name, testCase := range map[string]struct {
        routeName  string
        descriptor openapi.Descriptor
        message    string
    }{
        "unknown route":            {routeName: "absent", descriptor: openapi.Descriptor{}, message: "an openapi descriptor names a route the router does not carry"},
        "body beside a route type": {routeName: "items", descriptor: openapi.Descriptor{RequestBody: &openapi.RequestBody{}}, message: "the openapi descriptor describes a request body beside a request type"},
    } {
        t.Run(name, func(t *testing.T) {
            applicationInstance := newRequestTypeBootApplication(t)
            registry := openapi.NewRegistry()
            registry.Describe(testCase.routeName, testCase.descriptor)
            applicationInstance.RegisterService(
                openapi.ServiceOpenApiRegistry,
                func(resolver containercontract.Resolver) (*openapi.Registry, error) {
                    return registry, nil
                },
                container.RegisterOptions{},
            )
            applicationInstance.kernel.HttpRouter().Handle("/items", requestTypeTestHandler, httpcontract.RouteOptions{Name: "items", RequestType: reflect.TypeFor[requestTypeSoundBody]()})

            refusal := openApiDescriptorRefusal(t, applicationInstance)
            if nil == refusal || testCase.message != refusal.Message() {
                t.Fatalf("expected the boot refused with %q, got %v", testCase.message, refusal)
            }
        })
    }
}

func TestApplicationBoot_OpenApiDescriptorOfARoute_Passes(t *testing.T) {
    applicationInstance := newRequestTypeBootApplication(t)
    registry := openapi.NewRegistry()
    registry.Describe("items", openapi.Descriptor{Summary: "items"})
    applicationInstance.RegisterService(
        openapi.ServiceOpenApiRegistry,
        func(resolver containercontract.Resolver) (*openapi.Registry, error) {
            return registry, nil
        },
        container.RegisterOptions{},
    )
    applicationInstance.kernel.HttpRouter().Handle("/items", requestTypeTestHandler, httpcontract.RouteOptions{Name: "items"})

    if refusal := openApiDescriptorRefusal(t, applicationInstance); nil != refusal {
        t.Fatalf("expected a descriptor of a carried route to pass, got %v", refusal)
    }
}

type unreadableStringOptionLevel int

func (instance *unreadableStringOptionLevel) UnmarshalText(text []byte) error { return nil }

type unreadableStringOptionBody struct {
    Level unreadableStringOptionLevel `json:"level,string"`
}

func TestApplicationBoot_AFieldThatRefusesWhatItWritesIsWarnedOfOnce(t *testing.T) {
    /* Go 1.27 hands the type's own reader the value as sent, so nothing is refused and nothing is warned of */
    refused := 0
    if nil != json.Unmarshal([]byte(`{"level":"5"}`), &unreadableStringOptionBody{}) {
        refused = 1
    }

    for name, testCase := range map[string]struct {
        ignored  string
        body     reflect.Type
        expected int
    }{
        "written":            {"", reflect.TypeFor[unreadableStringOptionBody](), refused},
        "ignored by its key": {applicationcontract.BootWarningNameOpenApiUnreadableStringOption, reflect.TypeFor[unreadableStringOptionBody](), 0},
        "a sound body":       {"", reflect.TypeFor[requestTypeSoundBody](), 0},
    } {
        t.Run(name, func(t *testing.T) {
            logger := &warningRecordingLogger{}
            applicationInstance := newCacheWarningTestApplicationOver(t, config.ModeHttp, map[string]string{config.BootWarningsIgnoredKey: testCase.ignored}, logger)
            openBootRuntime(t, applicationInstance)
            applicationInstance.refuseUnknownBootWarningCodes()

            registry := openapi.NewRegistry()
            for _, routeName := range []string{"items.create", "items.update"} {
                registry.Describe(routeName, openapi.Descriptor{RequestType: testCase.body, Responses: []openapi.ResponseDescription{{Status: 200, Type: testCase.body}}})
                applicationInstance.kernel.HttpRouter().Handle("/"+routeName, requestTypeTestHandler, httpcontract.RouteOptions{Name: routeName, Methods: []string{"POST"}})
            }
            applicationInstance.RegisterService(
                openapi.ServiceOpenApiRegistry,
                func(resolver containercontract.Resolver) (*openapi.Registry, error) {
                    return registry, nil
                },
                container.RegisterOptions{},
            )

            if refusal := openApiDescriptorRefusal(t, applicationInstance); nil != refusal {
                t.Fatalf("expected the boot to pass, got %v", refusal)
            }
            applicationInstance.writeBootWarnings(logger)

            warnings := logger.warningsContaining("cannot read what it writes")
            if testCase.expected != len(warnings) {
                t.Fatalf("expected %d warnings, got %+v", testCase.expected, warnings)
            }
            if 0 == testCase.expected {
                return
            }

            found := false
            for _, bootWarning := range applicationInstance.bootWarnings {
                if internal.BootWarningNameOpenApiUnreadableStringOption != bootWarning.Name {
                    continue
                }
                found = true
                if "items.create" != bootWarning.Context["route"] || "application.unreadableStringOptionBody" != bootWarning.Context["type"] || "Level" != bootWarning.Context["field"] {
                    t.Fatalf("expected the route, the type and the field named, got %+v", bootWarning.Context)
                }
            }
            if false == found {
                t.Fatalf("expected the warning under its code, got %+v", applicationInstance.bootWarnings)
            }
        })
    }
}

func TestApplicationBoot_EveryRefusedRequestTypeReportedAtOnce(t *testing.T) {
    applicationInstance := newRequestTypeBootApplication(t)
    applicationInstance.kernel.HttpRouter().Handle("/first", requestTypeTestHandler, httpcontract.RouteOptions{Name: "first", RequestType: reflect.TypeFor[requestTypeUnknownRuleBody]()})
    applicationInstance.kernel.HttpRouter().Handle("/again", requestTypeTestHandler, httpcontract.RouteOptions{Name: "again", RequestType: reflect.TypeFor[requestTypeUnknownRuleBody]()})
    applicationInstance.kernel.HttpRouter().Handle("/second", requestTypeTestHandler, httpcontract.RouteOptions{Name: "second", RequestType: reflect.TypeFor[requestTypeBrokenPatternBody]()})

    refusal := requestTypeRefusal(t, applicationInstance)
    if nil == refusal {
        t.Fatalf("expected the boot refused")
    }

    routes, _ := refusal.Context()["routes"].(map[string]string)
    if 3 != len(routes) || "" == routes["first"] || "" == routes["again"] || "" == routes["second"] {
        t.Fatalf("expected every refused route reported, got %#v", refusal.Context()["routes"])
    }

    joined, isJoined := refusal.Unwrap().(interface{ Unwrap() []error })
    if false == isJoined || 2 != len(joined.Unwrap()) {
        t.Fatalf("expected one cause per refused type, got %v", refusal.Unwrap())
    }
}

func TestApplicationBoot_VerifiesAgainstTheApplicationsValidator(t *testing.T) {
    applicationInstance := newEnvironmentKeyBootApplication(t, nil)
    applicationInstance.RegisterService(
        validation.ServiceValidator,
        func(resolver containercontract.Resolver) (*validation.Validator, error) {
            validatorInstance := validation.NewValidator(validation.ValidatorConfig{})
            validatorInstance.RegisterConstraint("applicationRule", &requestTypeApplicationConstraint{})

            return validatorInstance, nil
        },
        container.RegisterOptions{},
    )
    openBootRuntime(t, applicationInstance)
    applicationInstance.kernel.HttpRouter().Handle("/items", requestTypeTestHandler, httpcontract.RouteOptions{RequestType: reflect.TypeFor[requestTypeApplicationRuleBody]()})

    if refusal := requestTypeRefusal(t, applicationInstance); nil != refusal {
        t.Fatalf("expected the application's own constraint known, got %v", refusal)
    }
}

func TestApplicationBoot_ValidatorServiceOfAnotherType_Refused(t *testing.T) {
    applicationInstance := newEnvironmentKeyBootApplication(t, nil)
    applicationInstance.RegisterService(
        validation.ServiceValidator,
        func(resolver containercontract.Resolver) (*requestTypeApplicationConstraint, error) {
            return &requestTypeApplicationConstraint{}, nil
        },
        container.RegisterOptions{},
    )
    openBootRuntime(t, applicationInstance)
    applicationInstance.kernel.HttpRouter().Handle("/items", requestTypeTestHandler, httpcontract.RouteOptions{RequestType: reflect.TypeFor[requestTypeSoundBody]()})

    refusal := requestTypeRefusal(t, applicationInstance)
    if nil == refusal || "the request types cannot be verified" != refusal.Message() || validation.ServiceValidator != refusal.Context()["service"] {
        t.Fatalf("expected the validator service refused, got %v", refusal)
    }
}

func TestApplicationBoot_NoRequestTypeDeclared_ResolvesNoValidator(t *testing.T) {
    applicationInstance := newEnvironmentKeyBootApplication(t, nil)
    var resolved atomic.Int32
    applicationInstance.RegisterService(
        validation.ServiceValidator,
        func(resolver containercontract.Resolver) (*validation.Validator, error) {
            resolved.Add(1)

            return nil, errors.New("the validator may not be built")
        },
        container.RegisterOptions{},
    )
    openBootRuntime(t, applicationInstance)
    applicationInstance.kernel.HttpRouter().Handle("/items", requestTypeTestHandler, httpcontract.RouteOptions{Name: "items"})

    if refusal := requestTypeRefusal(t, applicationInstance); nil != refusal || 0 != resolved.Load() {
        t.Fatalf("expected nothing resolved with no type declared, got %v after %d resolutions", refusal, resolved.Load())
    }
}

func TestApplicationBoot_UndeclaredType_LeftToTheRequest(t *testing.T) {
    applicationInstance := newRequestTypeBootApplication(t)
    applicationInstance.kernel.HttpRouter().Handle("/items", http.JsonHandler(func(runtimeInstance containercontract.Runtime, request httpcontract.Request, body requestTypeUnknownRuleBody) (httpcontract.Response, error) {
        return http.EmptyResponse(nethttp.StatusNoContent), nil
    }, http.JsonHandlerConfig{}), httpcontract.RouteOptions{Name: "items"})

    if refusal := requestTypeRefusal(t, applicationInstance); nil != refusal {
        t.Fatalf("expected a type bound without a declaration left to the request, got %v", refusal)
    }
}

const requestTypeCliBootProbeMarker = "MELODY_TEST_REQUEST_TYPE_CLI_BOOT_PROBE"

func TestApplicationBoot_VerifiesRequestTypesInCliMode(t *testing.T) {
    if "" != os.Getenv(requestTypeCliBootProbeMarker) {
        applicationInstance := newEnvironmentKeyBootApplication(t, nil)
        if config.ModeCli != applicationInstance.runtimeFlags.Mode() {
            os.Exit(94)
        }

        applicationInstance.RegisterHttpRoute("/items", requestTypeTestHandler, httpcontract.RouteOptions{Name: "items", RequestType: reflect.TypeFor[requestTypeUnknownRuleBody]()})

        applicationInstance.Boot()

        os.Exit(93)
    }

    child := exec.Command(os.Args[0], "-test.run=^TestApplicationBoot_VerifiesRequestTypesInCliMode$")
    child.Env = append(os.Environ(), requestTypeCliBootProbeMarker+"=1")

    output, runErr := child.CombinedOutput()

    exitError, isExitError := runErr.(*exec.ExitError)
    if false == isExitError || 1 != exitError.ExitCode() || false == strings.Contains(string(output), "a route's request type declares a validate tag no value can pass") {
        t.Fatalf("expected the cli boot to exit 1 over the request type, got err %v with output: %s", runErr, string(output))
    }
}

func TestNewContainerLogger_HandsTheWriterTheKernelModes(t *testing.T) {
    previousUmask := syscall.Umask(0)
    defer syscall.Umask(previousUmask)

    logsDirectory := filepath.Join(t.TempDir(), "var", "log")
    logPath := filepath.Join(logsDirectory, "application.log")

    applicationInstance := newEnvironmentRefusalApplication(
        t,
        config.ModeCli,
        map[string]string{
            config.EnvironmentNameKey:  "dev",
            config.LogPathKey:          logPath,
            config.LogFileModeKey:      "0600",
            config.LogDirectoryModeKey: "0700",
        },
    )
    openBootRuntime(t, applicationInstance)
    applicationInstance.bootContainer()

    logger, resolveErr := logging.LoggerFromResolver(t.Context(), applicationInstance.kernel.ServiceContainer())
    if nil != resolveErr {
        t.Fatalf("unexpected resolve error: %v", resolveErr)
    }
    defer func() { _ = applicationInstance.kernel.ServiceContainer().CloseWithContext(context.Background()) }()

    logger.Emergency("moded", nil)

    for path, expected := range map[string]os.FileMode{logPath: 0o600, logsDirectory: 0o700, filepath.Dir(logsDirectory): 0o700} {
        information, statErr := os.Stat(path)
        if nil != statErr {
            t.Fatalf("unexpected stat error on %s: %v", path, statErr)
        }

        if expected != information.Mode().Perm() {
            t.Fatalf("expected %s at mode %o, got %o", path, expected, information.Mode().Perm())
        }
    }
}

func TestNewContainerLogger_HandsTheFourKeysToTheWriter(t *testing.T) {
    logPath := filepath.Join(t.TempDir(), "log", "application.log")

    applicationInstance := newEnvironmentRefusalApplication(
        t,
        config.ModeCli,
        map[string]string{
            config.EnvironmentNameKey:         "dev",
            config.LogPathKey:                 logPath,
            config.LogRotateMaxBytesKey:       "1048576",
            config.LogRotateMaxAgeKey:         "1h",
            config.LogRotateMaxGenerationsKey: "2",
            config.LogRotateCompressKey:       "true",
        },
    )

    rotation := kernelLogFileConfig(applicationInstance.configuration.Kernel()).Rotation
    if bound.Of(1048576) != rotation.MaxBytes || bound.Of(time.Hour) != rotation.MaxAge || bound.Of(2) != rotation.MaxGenerations || false == rotation.Compress {
        t.Fatalf("expected the four keys in the writer's rotation, got %+v", rotation)
    }

    openBootRuntime(t, applicationInstance)
    applicationInstance.bootContainer()

    logger, resolveErr := logging.LoggerFromResolver(t.Context(), applicationInstance.kernel.ServiceContainer())
    if nil != resolveErr {
        t.Fatalf("unexpected resolve error: %v", resolveErr)
    }
    defer func() { _ = applicationInstance.kernel.ServiceContainer().CloseWithContext(context.Background()) }()

    filler := strings.Repeat("r", 64*1024)
    for index := 0; 70 > index; index++ {
        logger.Emergency(filler, nil)
    }

    if _, statErr := os.Stat(logPath + ".1"); nil != statErr {
        t.Fatalf("expected the journal rotated past 1 MiB: %v", statErr)
    }

    for _, droppedPath := range []string{logPath + ".3", logPath + ".3" + logging.RotationCompressedSuffix} {
        if _, statErr := os.Stat(droppedPath); nil == statErr {
            t.Fatalf("expected two generations kept, found %s", droppedPath)
        }
    }
}

func TestExitFileLogger_HandsTheWriterTheKernelModes(t *testing.T) {
    previousUmask := syscall.Umask(0)
    defer syscall.Umask(previousUmask)

    logPath := filepath.Join(t.TempDir(), "log", "application.log")

    applicationInstance := newEnvironmentRefusalApplication(
        t,
        config.ModeCli,
        map[string]string{
            config.EnvironmentNameKey:  "dev",
            config.LogPathKey:          logPath,
            config.LogFileModeKey:      "0620",
            config.LogDirectoryModeKey: "0710",
        },
    )

    emergencyLogger := logging.NewNopLogger()
    if emergencyLogger == applicationInstance.exitFileLogger(emergencyLogger) {
        t.Fatalf("expected the exit logger built on the configured file")
    }

    for path, expected := range map[string]os.FileMode{logPath: 0o620, filepath.Dir(logPath): 0o710} {
        information, statErr := os.Stat(path)
        if nil != statErr {
            t.Fatalf("unexpected stat error on %s: %v", path, statErr)
        }

        if expected != information.Mode().Perm() {
            t.Fatalf("expected %s at mode %o, got %o", path, expected, information.Mode().Perm())
        }
    }
}

func TestApplicationRegisterHttpSession_AStorageThatRefusesIsTheManagersErrorNotAPanic(t *testing.T) {
    applicationInstance := newSessionTtlTestApplication(t, "30m")

    refusal := errors.New("the session file's format version is refused")
    applicationInstance.RegisterService(
        session.ServiceSessionStorage,
        func(resolver containercontract.Resolver) (sessioncontract.Storage, error) {
            return nil, refusal
        },
        container.RegisterOptions{},
    )

    registerSessionCollaborators(applicationInstance)
    applicationInstance.registerHttpSession()

    _, resolveErr := container.FromResolver[sessioncontract.Manager](t.Context(), applicationInstance.kernel.ServiceContainer(), session.ServiceSessionManager)
    if false == errors.Is(resolveErr, refusal) || true == strings.Contains(resolveErr.Error(), "panicked") {
        t.Fatalf("expected the storage's refusal answered as the manager's error, without a panic, got %v", resolveErr)
    }
}

func TestApplicationRegisterCache_ABackendOrASerializerThatRefusesIsTheCachesErrorNotAPanic(t *testing.T) {
    for _, refusingService := range []string{cache.ServiceCacheBackend, cache.ServiceCacheSerializer} {
        applicationInstance := newSessionTtlTestApplication(t, "30m")
        refusal := errors.New("refused: " + refusingService)

        applicationInstance.RegisterService(
            cache.ServiceCacheSerializer,
            func(resolver containercontract.Resolver) (cachecontract.Serializer, error) {
                if cache.ServiceCacheSerializer == refusingService {
                    return nil, refusal
                }

                return cache.NewJsonSerializer(), nil
            },
            container.RegisterOptions{},
        )
        applicationInstance.RegisterService(
            cache.ServiceCacheBackend,
            func(resolver containercontract.Resolver) (cachecontract.Backend, error) {
                if cache.ServiceCacheBackend == refusingService {
                    return nil, refusal
                }

                return cache.NewInMemoryBackend(cache.InMemoryBackendConfig{MaxItems: bound.Of(8), CleanupInterval: bound.Of(time.Hour), Clock: clock.NewSystemClock()}), nil
            },
            container.RegisterOptions{},
        )

        applicationInstance.registerCache()

        _, resolveErr := container.FromResolver[cachecontract.Cache](t.Context(), applicationInstance.kernel.ServiceContainer(), cache.ServiceCache)
        if false == errors.Is(resolveErr, refusal) || true == strings.Contains(resolveErr.Error(), "panicked") {
            t.Fatalf("%s: expected the refusal answered as the cache's error, without a panic, got %v", refusingService, resolveErr)
        }
    }
}

func TestApplicationFrameworkProviders_AClockThatRefusesIsTheirErrorNotAPanic(t *testing.T) {
    resolutions := map[string]func(applicationInstance *Application) error{
        session.ServiceSessionStorage: func(applicationInstance *Application) error {
            applicationInstance.registerHttpSession()
            _, resolveErr := container.FromResolver[sessioncontract.Storage](t.Context(), applicationInstance.kernel.ServiceContainer(), session.ServiceSessionStorage)

            return resolveErr
        },
        session.ServiceSessionManager: func(applicationInstance *Application) error {
            applicationInstance.RegisterService(
                session.ServiceSessionStorage,
                func(resolver containercontract.Resolver) (sessioncontract.Storage, error) {
                    return session.NewInMemoryStorage(session.InMemoryStorageConfig{MaxSessions: bound.Of(8), Clock: clock.NewSystemClock()}), nil
                },
                container.RegisterOptions{},
            )
            applicationInstance.registerHttpSession()
            _, resolveErr := container.FromResolver[sessioncontract.Manager](t.Context(), applicationInstance.kernel.ServiceContainer(), session.ServiceSessionManager)

            return resolveErr
        },
        cache.ServiceCacheBackend: func(applicationInstance *Application) error {
            applicationInstance.registerCache()
            _, resolveErr := container.FromResolver[cachecontract.Backend](t.Context(), applicationInstance.kernel.ServiceContainer(), cache.ServiceCacheBackend)

            return resolveErr
        },
    }

    for serviceName, resolve := range resolutions {
        applicationInstance := newSessionTtlTestApplication(t, "30m")
        refusal := errors.New("the clock is refused")

        applicationInstance.RegisterService(
            config.ServiceConfig,
            func(resolver containercontract.Resolver) (configcontract.Configuration, error) {
                return applicationInstance.configuration, nil
            },
            container.RegisterOptions{},
        )
        applicationInstance.RegisterService(
            clock.ServiceClock,
            func(resolver containercontract.Resolver) (clockcontract.Clock, error) {
                return nil, refusal
            },
            container.RegisterOptions{},
        )

        resolveErr := resolve(applicationInstance)
        if false == errors.Is(resolveErr, refusal) || true == strings.Contains(resolveErr.Error(), "panicked") {
            t.Fatalf("%s: expected the clock's refusal answered as the provider's error, without a panic, got %v", serviceName, resolveErr)
        }
    }
}

func (instance *ttlRecordingSessionStorage) Touch(runtimeInstance containercontract.Runtime, sessionId string, ttl bound.Duration, options sessioncontract.TouchOptions) (bool, error) {
    return false, nil
}

func (instance *ttlRecordingSessionStorage) Shorten(runtimeInstance containercontract.Runtime, sessionId string, ttl bound.Duration, options sessioncontract.ShortenOptions) (bool, error) {
    return false, nil
}

func (instance *ttlRecordingSessionStorage) Admit(runtimeInstance containercontract.Runtime, sessionId string, account string, options sessioncontract.AdmitOptions) (sessioncontract.AdmitResult, error) {
    return sessioncontract.AdmitResult{}, nil
}

type slidingRecordingSessionStorage struct {
    *session.InMemoryStorage
    touchIntervals []bound.Duration
    admitOptions   []sessioncontract.AdmitOptions
}

func (instance *slidingRecordingSessionStorage) Touch(runtimeInstance containercontract.Runtime, sessionId string, ttl bound.Duration, options sessioncontract.TouchOptions) (bool, error) {
    instance.touchIntervals = append(instance.touchIntervals, options.Interval)

    return instance.InMemoryStorage.Touch(runtimeInstance, sessionId, ttl, options)
}

func (instance *slidingRecordingSessionStorage) Admit(runtimeInstance containercontract.Runtime, sessionId string, account string, options sessioncontract.AdmitOptions) (sessioncontract.AdmitResult, error) {
    instance.admitOptions = append(instance.admitOptions, options)

    return instance.InMemoryStorage.Admit(runtimeInstance, sessionId, account, options)
}

func TestApplication_WiresSlidingExpiryAndTheCapPerAccountFromTheEnvironment(t *testing.T) {
    applicationInstance := newSessionTestApplicationFromValues(t, map[string]string{
        config.HttpSessionSlidingExpiryKey: "true",
        config.HttpSessionTouchIntervalKey: "7m",
        config.HttpSessionMaxPerAccountKey: "1",
    })

    storage := &slidingRecordingSessionStorage{InMemoryStorage: session.NewInMemoryStorage(session.InMemoryStorageConfig{})}
    applicationInstance.RegisterService(
        session.ServiceSessionStorage,
        func(resolver containercontract.Resolver) (sessioncontract.Storage, error) {
            return storage, nil
        },
        container.RegisterOptions{},
    )

    registerSessionCollaborators(applicationInstance)
    applicationInstance.registerHttpSession()

    manager := session.SessionManagerMustFromResolver(t.Context(), applicationInstance.kernel.ServiceContainer())
    if false == manager.SlidingExpiry() {
        t.Fatal("expected sliding expiry on")
    }

    signedIn := mustSession(manager.NewSession(sessionRuntime()))
    if admitErr := manager.AdmitSession(sessionRuntime(), signedIn, "account"); nil != admitErr {
        t.Fatalf("unexpected admit error: %v", admitErr)
    }

    if _, touchErr := manager.TouchSession(sessionRuntime(), mustSession(manager.Session(sessionRuntime(), signedIn.Id()))); nil != touchErr {
        t.Fatalf("unexpected touch error: %v", touchErr)
    }

    if 1 != len(storage.touchIntervals) || bound.Of(7*time.Minute) != storage.touchIntervals[0] {
        t.Fatalf("expected the configured touch interval handed to the storage, got %v", storage.touchIntervals)
    }

    /* the admission takes the pending mark out of the stored entry, so the read owes none */
    if 1 != len(storage.admitOptions) {
        t.Fatalf("expected the sign-in's admission alone, got %+v", storage.admitOptions)
    }

    for _, admitOptions := range storage.admitOptions {
        if limit, isSet := admitOptions.Limit.Value(); false == isSet || 1 != limit {
            t.Fatalf("expected the configured cap handed to the storage, got %+v", admitOptions)
        }
    }
}

type CatalogueCache interface {
    cachecontract.Cache
}

func TestApplicationRegisterService_TheDocumentedCacheNamespaceRegistersBesideTheApplicationsCache(t *testing.T) {
    applicationInstance := newSessionTtlTestApplication(t, "30m")

    applicationInstance.RegisterService(
        clock.ServiceClock,
        func(resolver containercontract.Resolver) (clockcontract.Clock, error) {
            return clock.NewSystemClock(), nil
        },
        container.RegisterOptions{},
    )

    applicationInstance.registerCache()

    registrar := applicationInstance

    registrar.RegisterService(
        "service.catalogue.cache",
        func(resolver containercontract.Resolver) (CatalogueCache, error) {
            backend, backendErr := container.FromResolver[cachecontract.Backend](resolver.Runtime().Context(), resolver, cache.ServiceCacheBackend)
            if nil != backendErr {
                return nil, backendErr
            }

            serializer, serializerErr := container.FromResolver[cachecontract.Serializer](resolver.Runtime().Context(), resolver, cache.ServiceCacheSerializer)
            if nil != serializerErr {
                return nil, serializerErr
            }

            namespaced, namespaceErr := cache.NewNamespacedBackend(backend, "catalogue", cache.NamespacedBackendConfig{})
            if nil != namespaceErr {
                return nil, namespaceErr
            }

            return cache.NewManager(namespaced, serializer, cache.ManagerConfig{OwnsBackend: true}), nil
        },
        container.RegisterOptions{},
    )

    if 0 != len(applicationInstance.bootCollisions) {
        t.Fatalf("expected the documented namespace registered beside the application's cache, got %+v", applicationInstance.bootCollisions)
    }

    serviceContainer := applicationInstance.kernel.ServiceContainer()
    backend := container.MustFromResolver[cachecontract.Backend](t.Context(), serviceContainer, cache.ServiceCacheBackend)
    defer func() { _ = backend.CloseWithContext(context.Background()) }()

    catalogue := container.MustFromResolver[CatalogueCache](t.Context(), serviceContainer, "service.catalogue.cache")
    runtimeInstance := runtime.NewRun(context.Background(), serviceContainer.NewScope())
    if setErr := catalogue.Set(runtimeInstance, "product", "value", bound.Of(time.Minute), cachecontract.SetOptions{}); nil != setErr {
        t.Fatalf("set error: %v", setErr)
    }

    if exists, hasErr := backend.Has(runtimeInstance, "catalogue:product"); nil != hasErr || false == exists {
        t.Fatalf("expected the entry under the catalogue namespace of the application's backend, got %v, %v", exists, hasErr)
    }

    if exists, hasErr := container.MustFromResolver[cachecontract.Cache](t.Context(), serviceContainer, cache.ServiceCache).Has(runtimeInstance, "product"); nil != hasErr || true == exists {
        t.Fatalf("expected the application's cache not to see the namespace's entry, got %v, %v", exists, hasErr)
    }
}

func TestApplication_WiresTheMaximumSessionTtlFromTheEnvironment(t *testing.T) {
    applicationInstance := newSessionTestApplicationFromValues(t, map[string]string{
        config.HttpSessionMaxTtlKey: "720h",
    })

    applicationInstance.RegisterService(
        session.ServiceSessionStorage,
        func(resolver containercontract.Resolver) (sessioncontract.Storage, error) {
            return session.NewInMemoryStorage(session.InMemoryStorageConfig{}), nil
        },
        container.RegisterOptions{},
    )

    registerSessionCollaborators(applicationInstance)
    applicationInstance.registerHttpSession()

    manager := session.SessionManagerMustFromResolver(t.Context(), applicationInstance.kernel.ServiceContainer())

    remembered := mustSession(manager.NewSession(sessionRuntime()))
    if setErr := manager.SetSessionTtl(remembered, bound.Of(720*time.Hour)); nil != setErr {
        t.Fatalf("expected a 720h ttl admitted under the configured maximum, got %v", setErr)
    }

    if setErr := manager.SetSessionTtl(remembered, bound.Of(721*time.Hour)); nil == setErr {
        t.Fatal("expected a ttl past the configured maximum refused")
    }
}

func TestApplication_WiresTheAbsoluteLifetimeFromTheEnvironment(t *testing.T) {
    applicationInstance := newSessionTestApplicationFromValues(t, map[string]string{
        config.HttpSessionAbsoluteLifetimeKey: "8h",
    })

    applicationInstance.RegisterService(
        session.ServiceSessionStorage,
        func(resolver containercontract.Resolver) (sessioncontract.Storage, error) {
            return session.NewInMemoryStorage(session.InMemoryStorageConfig{}), nil
        },
        container.RegisterOptions{},
    )

    registerSessionCollaborators(applicationInstance)
    applicationInstance.registerHttpSession()

    manager := session.SessionManagerMustFromResolver(t.Context(), applicationInstance.kernel.ServiceContainer())

    signedIn := mustSession(manager.NewSession(sessionRuntime()))
    if admitErr := manager.AdmitSession(sessionRuntime(), signedIn, "account-1"); nil != admitErr {
        t.Fatalf("unexpected admit error: %v", admitErr)
    }

    if storedTtl, _ := signedIn.(*session.Session).StoredTtl().Value(); storedTtl > 8*time.Hour || storedTtl < 7*time.Hour {
        t.Fatalf("expected the sign-in stored under the configured lifetime, got %s", storedTtl)
    }
}
