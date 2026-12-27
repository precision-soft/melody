package application

import (
    "context"
    "errors"
    "io"
    "os"
    "reflect"
    "slices"
    "strings"
    "syscall"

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
    "github.com/precision-soft/melody/v4/event"
    eventcontract "github.com/precision-soft/melody/v4/event/contract"
    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
    "github.com/precision-soft/melody/v4/http"
    httpcontract "github.com/precision-soft/melody/v4/http/contract"
    "github.com/precision-soft/melody/v4/internal"
    "github.com/precision-soft/melody/v4/internal/openapiseam"
    "github.com/precision-soft/melody/v4/logging"
    loggingcontract "github.com/precision-soft/melody/v4/logging/contract"
    "github.com/precision-soft/melody/v4/messagebus"
    "github.com/precision-soft/melody/v4/openapi"
    "github.com/precision-soft/melody/v4/security"
    securitycontract "github.com/precision-soft/melody/v4/security/contract"
    "github.com/precision-soft/melody/v4/serializer"
    serializercontract "github.com/precision-soft/melody/v4/serializer/contract"
    "github.com/precision-soft/melody/v4/session"
    sessioncontract "github.com/precision-soft/melody/v4/session/contract"
    "github.com/precision-soft/melody/v4/validation"
)

func (instance *Application) RegisterService(
    serviceName string,
    provider any,
    options containercontract.RegisterOptions,
) {
    instance.MustRegister(serviceName, provider, options)
}

/* Register makes the application a container registrar; a duplicate joins the aggregated boot report rather than being returned. */
func (instance *Application) Register(
    serviceName string,
    provider any,
    options containercontract.RegisterOptions,
) error {
    if true == instance.registrationClosed() {
        exception.Panic(exception.NewError("may not register services after boot", exceptioncontract.Context{"serviceName": serviceName}, nil))
    }

    registerErr := instance.kernel.ServiceContainer().Register(serviceName, provider, options)
    if nil == registerErr {
        return nil
    }

    if true == errors.Is(registerErr, container.ErrServiceIdAlreadyRegistered) {
        instance.recordBootCollision(bootCollisionKindService, serviceName)
        return nil
    }

    if true == errors.Is(registerErr, container.ErrServiceTypeAlreadyRegistered) {
        instance.recordBootCollision(bootCollisionKindServiceType, serviceName)
        return nil
    }

    if true == errors.Is(registerErr, container.ErrScopedServiceIdAlreadyRegistered) {
        instance.recordBootCollision(bootCollisionKindScopedService, serviceName)
        return nil
    }

    if true == errors.Is(registerErr, container.ErrScopedServiceTypeAlreadyRegistered) {
        instance.recordBootCollision(bootCollisionKindScopedServiceType, serviceName)
        return nil
    }

    return registerErr
}

func (instance *Application) MustRegister(
    serviceName string,
    provider any,
    options containercontract.RegisterOptions,
) {
    registerErr := instance.Register(serviceName, provider, options)
    if nil != registerErr {
        exception.Panic(exception.FromError(registerErr))
    }
}

/* ReservePhaseService reserves an application's own name for the phase that installs it; the framework's phase names are reserved by the application itself and refused here, and a reservation once the registrations are sealed is refused by panic, as a registration is. */
func (instance *Application) ReservePhaseService(serviceName string, kind containercontract.Kind) error {
    if true == instance.registrationClosed() {
        exception.Panic(exception.NewError("may not reserve phase services after boot", exceptioncontract.Context{"serviceName": serviceName}, nil))
    }

    if http.ServiceRequestContext == serviceName || securitycontract.ServiceSecurityContext == serviceName || ServiceProcessContext == serviceName {
        return exception.NewError("the framework reserves this phase service", exceptioncontract.Context{"serviceName": serviceName}, nil)
    }

    return instance.kernel.ServiceContainer().ReservePhaseService(serviceName, kind)
}

/* ReservePhaseServiceType binds a type to an application's own reserved name; the framework binds the types of its own phase names itself, and refuses them here */
func (instance *Application) ReservePhaseServiceType(serviceName string, serviceType reflect.Type) error {
    if true == instance.registrationClosed() {
        exception.Panic(exception.NewError("may not reserve phase services after boot", exceptioncontract.Context{"serviceName": serviceName}, nil))
    }

    if http.ServiceRequestContext == serviceName || securitycontract.ServiceSecurityContext == serviceName || ServiceProcessContext == serviceName {
        return exception.NewError("the framework reserves this phase service", exceptioncontract.Context{"serviceName": serviceName}, nil)
    }

    return instance.kernel.ServiceContainer().ReservePhaseServiceType(serviceName, serviceType)
}

/* RegisterScopedService declares a service the application's scopes own, one instance per http request or command run, closed with it. */
func (instance *Application) RegisterScopedService(
    serviceName string,
    provider any,
    options containercontract.RegisterOptions,
) {
    instance.MustRegisterScoped(serviceName, provider, options)
}

/* RegisterScoped declares a service the application's scopes own, one instance per http request or command run, closed with it. */
func (instance *Application) RegisterScoped(
    serviceName string,
    provider any,
    options containercontract.RegisterOptions,
) error {
    if true == instance.registrationClosed() {
        exception.Panic(exception.NewError("may not register scoped services after boot", exceptioncontract.Context{"serviceName": serviceName}, nil))
    }

    registerScopedErr := instance.kernel.ServiceContainer().RegisterScoped(serviceName, provider, options)
    if nil == registerScopedErr {
        return nil
    }

    if true == errors.Is(registerScopedErr, container.ErrScopedServiceIdAlreadyRegistered) {
        instance.recordBootCollision(bootCollisionKindScopedService, serviceName)
        return nil
    }

    if true == errors.Is(registerScopedErr, container.ErrScopedServiceTypeAlreadyRegistered) {
        instance.recordBootCollision(bootCollisionKindScopedServiceType, serviceName)
        return nil
    }

    if true == errors.Is(registerScopedErr, container.ErrServiceIdAlreadyRegistered) {
        instance.recordBootCollision(bootCollisionKindScopedService, serviceName)
        return nil
    }

    if true == errors.Is(registerScopedErr, container.ErrServiceTypeAlreadyRegistered) {
        instance.recordBootCollision(bootCollisionKindScopedServiceType, serviceName)
        return nil
    }

    return registerScopedErr
}

func (instance *Application) MustRegisterScoped(
    serviceName string,
    provider any,
    options containercontract.RegisterOptions,
) {
    registerScopedErr := instance.RegisterScoped(serviceName, provider, options)
    if nil != registerScopedErr {
        exception.Panic(exception.FromError(registerScopedErr))
    }
}

/* the names a phase installs into its scopes: a scope of another kind, the boot's among them, refuses them by name */
func (instance *Application) reservePhaseServices() {
    serviceContainer := instance.kernel.ServiceContainer()

    /* the security context is installed by a request's firewall and by a run that sets one, so it is reserved for both */
    for _, reservation := range []struct {
        serviceName string
        kind        containercontract.Kind
    }{
        {serviceName: http.ServiceRequestContext, kind: containercontract.KindRequest},
        {serviceName: securitycontract.ServiceSecurityContext, kind: containercontract.KindRequest},
        {serviceName: securitycontract.ServiceSecurityContext, kind: containercontract.KindRun},
        {serviceName: ServiceProcessContext, kind: containercontract.KindRun},
    } {
        if reserveErr := serviceContainer.ReservePhaseService(reservation.serviceName, reservation.kind); nil != reserveErr {
            exception.Panic(exception.NewError("could not reserve a phase service", exceptioncontract.Context{"serviceName": reservation.serviceName}, reserveErr))
        }
    }

    /* the concrete type each phase installs and its contract type, the install exposing the value under both */
    for serviceType, serviceName := range map[reflect.Type]string{
        reflect.TypeOf((*http.RequestContext)(nil)):                       http.ServiceRequestContext,
        reflect.TypeOf((*httpcontract.RequestContext)(nil)).Elem():        http.ServiceRequestContext,
        reflect.TypeOf((*security.SecurityContext)(nil)):                  securitycontract.ServiceSecurityContext,
        reflect.TypeOf((*ProcessContext)(nil)):                            ServiceProcessContext,
        reflect.TypeOf((*applicationcontract.ProcessContext)(nil)).Elem(): ServiceProcessContext,
    } {
        if reserveErr := serviceContainer.ReservePhaseServiceType(serviceName, serviceType); nil != reserveErr {
            exception.Panic(exception.NewError("could not reserve a phase service type", exceptioncontract.Context{"serviceName": serviceName}, reserveErr))
        }
    }
}

/* frameworkServiceNames are the services bootContainer registers after every module boot hook ran */
var frameworkServiceNames = []string{
    logging.ServiceLogger,
    config.ServiceConfig,
    ServiceProcessRole,
    http.ServiceRouteRegistry,
    http.ServiceUrlGenerator,
    http.ServiceRouter,
    event.ServiceEventDispatcher,
    serializer.ServiceSerializerManager,
    serializer.ServiceSerializer,
    validation.ServiceValidator,
    clock.ServiceClock,
    cache.ServiceCacheSerializer,
    cache.ServiceCacheBackend,
    cache.ServiceCache,
    session.ServiceSessionStorage,
    session.ServiceSessionManager,
    security.ServiceFirewallManager,
}

func (instance *Application) bootContainer() {
    kernelInstance := instance.kernel
    configuration := instance.configuration

    serviceContainer := kernelInstance.ServiceContainer()

    if false == serviceContainer.Has(logging.ServiceLogger) {
        instance.RegisterService(
            logging.ServiceLogger,
            func(resolver containercontract.Resolver) (loggingcontract.Logger, error) {
                resolutionContext := resolver.Runtime().Context()
                resolvedConfiguration, configurationErr := config.ConfigFromResolver(resolutionContext, resolver)
                if nil != configurationErr {
                    return nil, configurationErr
                }

                clockInstance, clockErr := clock.ClockFromResolver(resolutionContext, resolver)
                if nil != clockErr {
                    return nil, clockErr
                }

                return newContainerLogger(
                    config.AnchorPath(resolvedConfiguration.Kernel().LogPath(), resolvedConfiguration.Kernel().ProjectDirectory()),
                    kernelLogFileConfig(resolvedConfiguration.Kernel()),
                    resolvedConfiguration.Kernel().LogLevel(),
                    instance.moduleConfigurations,
                    clockInstance,
                    true,
                    consoleLogWriter(instance.runtimeFlags.Mode()),
                ), nil
            },
            container.RegisterOptions{},
        )
    }

    instance.RegisterService(
        config.ServiceConfig,
        func(resolver containercontract.Resolver) (configcontract.Configuration, error) {
            return configuration, nil
        },
        container.RegisterOptions{},
    )

    instance.RegisterService(
        ServiceProcessRole,
        func(resolver containercontract.Resolver) (string, error) {
            return instance.runtimeFlags.Role(), nil
        },
        container.RegisterOptions{},
    )

    instance.RegisterService(
        http.ServiceRouteRegistry,
        func(resolver containercontract.Resolver) (httpcontract.RouteRegistry, error) {
            return instance.routeRegistry, nil
        },
        container.RegisterOptions{},
    )

    if false == serviceContainer.Has(http.ServiceUrlGenerator) {
        instance.RegisterService(
            http.ServiceUrlGenerator,
            func(resolver containercontract.Resolver) (httpcontract.UrlGenerator, error) {
                routeRegistry, routeRegistryErr := container.FromResolver[httpcontract.RouteRegistry](resolver.Runtime().Context(), resolver, http.ServiceRouteRegistry)
                if nil != routeRegistryErr {
                    return nil, routeRegistryErr
                }

                return http.NewUrlGenerator(
                    routeRegistry,
                    http.UrlGeneratorConfig{PublicUrl: instance.configuration.Http().PublicUrl()},
                ), nil
            },
            container.RegisterOptions{},
        )
    }

    /* not gated: the kernel reads these directly, so a substitute would be ignored */

    instance.RegisterService(
        http.ServiceRouter,
        func(resolver containercontract.Resolver) (httpcontract.Router, error) {
            return kernelInstance.HttpRouter(), nil
        },
        container.RegisterOptions{},
    )

    instance.RegisterService(
        event.ServiceEventDispatcher,
        func(resolver containercontract.Resolver) (eventcontract.EventDispatcher, error) {
            return kernelInstance.EventDispatcher(), nil
        },
        container.RegisterOptions{},
    )

    if false == serviceContainer.Has(serializer.ServiceSerializerManager) {
        instance.RegisterService(
            serializer.ServiceSerializerManager,
            func(resolver containercontract.Resolver) (*serializer.SerializerManager, error) {
                return serializer.NewSerializerManager(
                    map[string]serializercontract.Serializer{
                        serializer.MimeApplicationJson: serializer.NewJsonSerializer(),
                        serializer.MimeTextPlain:       serializer.NewPlainTextSerializer(serializer.PlainTextSerializerConfig{}),
                    },
                    serializer.SerializerManagerConfig{},
                )
            },
            container.RegisterOptions{},
        )
    }

    if false == serviceContainer.Has(serializer.ServiceSerializer) {
        instance.RegisterService(
            serializer.ServiceSerializer,
            func(resolver containercontract.Resolver) (serializercontract.Serializer, error) {
                return serializer.NewJsonSerializer(), nil
            },
            container.RegisterOptions{},
        )
    }

    if false == serviceContainer.Has(validation.ServiceValidator) {
        instance.RegisterService(
            validation.ServiceValidator,
            func(resolver containercontract.Resolver) (*validation.Validator, error) {
                return validation.NewValidator(validation.ValidatorConfig{}), nil
            },
            container.RegisterOptions{},
        )
    }

    instance.RegisterService(
        clock.ServiceClock,
        func(resolver containercontract.Resolver) (clockcontract.Clock, error) {
            return kernelInstance.Clock(), nil
        },
        container.RegisterOptions{},
    )

    instance.registerCache()

    instance.registerHttpSession()

    instance.registerSecurity()

    /* resolved eagerly so a failing provider fails the boot step that owns it */
    bootRuntime := instance.kernel.BootRuntime()
    _, loggerProbeErr := runtime.FromRuntime[loggingcontract.Logger](bootRuntime, logging.ServiceLogger)
    if nil != loggerProbeErr {
        exception.Panic(
            exception.NewError(
                "the configured logger cannot be built",
                nil,
                loggerProbeErr,
            ),
        )
    }
}

/* a command logs on standard error, since its standard output carries what it prints */
func consoleLogWriter(mode string) io.Writer {
    if config.ModeCli == mode {
        return os.Stderr
    }

    return os.Stdout
}

func kernelLogFileConfig(kernelView configcontract.KernelConfiguration) logging.ReopenableFileWriterConfig {
    return logging.ReopenableFileWriterConfig{
        FileMode:      kernelView.LogFileMode(),
        DirectoryMode: kernelView.LogDirectoryMode(),
        Rotation: logging.RotationConfig{
            MaxBytes:       kernelView.LogRotateMaxBytes(),
            MaxAge:         kernelView.LogRotateMaxAge(),
            MaxGenerations: kernelView.LogRotateMaxGenerations(),
            Compress:       kernelView.LogRotateCompress(),
        },
    }
}

/* the configuration is read before the file is opened, since it panics and an opened file would have no owner */
func newContainerLogger(
    logPath string,
    logFileConfig logging.ReopenableFileWriterConfig,
    logLevel loggingcontract.Level,
    moduleConfigurations map[string]any,
    clockInstance clockcontract.Clock,
    armRotationReopen bool,
    consoleWriter io.Writer,
) loggingcontract.Logger {
    loggingConfigurationInstance := logging.LoggingConfigurationFromModules(moduleConfigurations)

    writer := consoleWriter

    if "" != logPath {
        fileWriter, openFileErr := logging.NewReopenableFileWriter(logPath, logFileConfig)
        if nil != openFileErr {
            exception.Panic(
                exception.NewError(
                    "failed to open log file",
                    exceptioncontract.Context{
                        "path": logPath,
                    },
                    openFileErr,
                ),
            )
        }

        if true == armRotationReopen {
            armErr := fileWriter.ArmReopenOnSignal([]os.Signal{syscall.SIGHUP})
            if nil != armErr {
                /* closed before the panic: the container does not memoize a creation failure, so each resolution would open another file */
                _ = fileWriter.CloseWithContext(context.Background())

                exception.Panic(
                    exception.NewError(
                        "failed to arm the log rotation signal watcher",
                        exceptioncontract.Context{
                            "path": logPath,
                        },
                        armErr,
                    ),
                )
            }
        }

        writer = fileWriter
    }

    return logging.NewJsonLogger(
        writer,
        logging.JsonLoggerConfig{
            MinLevel: logLevel,
            Labels:   loggingConfigurationInstance.LevelLabels(),
            Clock:    clockInstance,
        },
    )
}

func (instance *Application) registerCache() {
    serviceContainer := instance.kernel.ServiceContainer()

    /* the default backend is flagged only when the framework's cache reads it: a cache of the application's names its own backend */
    frameworkCache := false == serviceContainer.Has(cache.ServiceCache)

    if false == serviceContainer.Has(cache.ServiceCacheSerializer) {
        instance.RegisterService(
            cache.ServiceCacheSerializer,
            func(resolver containercontract.Resolver) (cachecontract.Serializer, error) {
                return cache.NewJsonSerializer(), nil
            },
            container.RegisterOptions{},
        )
    }

    if false == serviceContainer.Has(cache.ServiceCacheBackend) {
        instance.defaultInMemoryCacheBackend = frameworkCache

        instance.RegisterService(
            cache.ServiceCacheBackend,
            func(resolver containercontract.Resolver) (cachecontract.Backend, error) {
                clockInstance, clockErr := clock.ClockFromResolver(resolver.Runtime().Context(), resolver)
                if nil != clockErr {
                    return nil, clockErr
                }

                if false == frameworkCache {
                    instance.writeDefaultBuiltForApplicationReader(resolver, []internal.BootWarning{defaultInMemoryCacheBackendWarning()})
                }

                return cache.NewInMemoryBackend(
                    cache.InMemoryBackendConfig{
                        Clock: clockInstance,
                    },
                ), nil
            },
            container.RegisterOptions{},
        )
    }

    if false == serviceContainer.Has(cache.ServiceCache) {
        instance.RegisterService(
            cache.ServiceCache,
            func(resolver containercontract.Resolver) (cachecontract.Cache, error) {
                /* a backend or a serializer the application registered may refuse: its refusal is this provider's error, not a panic */
                backend, backendErr := container.FromResolver[cachecontract.Backend](resolver.Runtime().Context(), resolver, cache.ServiceCacheBackend)
                if nil != backendErr {
                    return nil, backendErr
                }

                serializerInstance, serializerErr := container.FromResolver[cachecontract.Serializer](resolver.Runtime().Context(), resolver, cache.ServiceCacheSerializer)
                if nil != serializerErr {
                    return nil, serializerErr
                }

                return cache.NewManager(
                    backend,
                    serializerInstance,
                    cache.ManagerConfig{},
                ), nil
            },
            container.RegisterOptions{},
        )
    }
}

func (instance *Application) registerHttpSession() {
    serviceContainer := instance.kernel.ServiceContainer()

    /* the default storage is flagged, warned of and bound-checked only when the framework's session manager reads it: a manager of the application's names its own storage */
    frameworkSessionManager := false == serviceContainer.Has(session.ServiceSessionManager)

    if false == serviceContainer.Has(session.ServiceSessionStorage) {
        instance.defaultInMemorySessionStorage = frameworkSessionManager

        instance.RegisterService(
            session.ServiceSessionStorage,
            func(resolver containercontract.Resolver) (sessioncontract.Storage, error) {
                clockInstance, clockErr := clock.ClockFromResolver(resolver.Runtime().Context(), resolver)
                if nil != clockErr {
                    return nil, clockErr
                }

                /* a manager of the application's reading the default storage is known only now: the bound the boot judges for the framework's manager is judged at this build */
                if false == frameworkSessionManager && config.ModeHttp == instance.runtimeFlags.Mode() {
                    warnings := []internal.BootWarning{defaultInMemorySessionStorageWarning()}
                    if true == instance.configuration.Http().SessionTtl().Unlimited {
                        if true == instance.configuration.Http().SessionMaxSessions().Unlimited {
                            return nil, instance.defaultSessionStorageUnboundedRefusal()
                        }

                        warnings = append(warnings, instance.defaultSessionStorageUnboundedTtlWarning())
                    }

                    instance.writeDefaultBuiltForApplicationReader(resolver, warnings)
                }

                return session.NewInMemoryStorage(
                    session.InMemoryStorageConfig{
                        MaxSessions: instance.configuration.Http().SessionMaxSessions().Limit(),
                        Clock:       clockInstance,
                    },
                ), nil
            },
            container.RegisterOptions{},
        )
    }

    if false == serviceContainer.Has(session.ServiceSessionManager) {
        instance.RegisterService(
            session.ServiceSessionManager,
            func(resolver containercontract.Resolver) (sessioncontract.Manager, error) {
                resolutionContext := resolver.Runtime().Context()
                /* a storage the application registered may refuse: its refusal is this provider's error, not a panic */
                storage, storageErr := container.FromResolver[sessioncontract.Storage](resolutionContext, resolver, session.ServiceSessionStorage)
                if nil != storageErr {
                    return nil, storageErr
                }

                resolvedConfiguration, configurationErr := config.ConfigFromResolver(resolutionContext, resolver)
                if nil != configurationErr {
                    return nil, configurationErr
                }

                /* the clock the storage resolves: the tombstone record and the entry expiry are two halves of one lifetime */
                clockInstance, clockErr := clock.ClockFromResolver(resolutionContext, resolver)
                if nil != clockErr {
                    return nil, clockErr
                }

                return session.NewManager(
                    storage,
                    session.ManagerConfig{
                        Ttl:                   resolvedConfiguration.Http().SessionTtl().Limit(),
                        TombstoneRetention:    resolvedConfiguration.Http().SessionTombstoneRetention().Limit(),
                        StorageTimeout:        resolvedConfiguration.Http().SessionStorageTimeout().Limit(),
                        Clock:                 clockInstance,
                        SlidingExpiry:         resolvedConfiguration.Http().SessionSlidingExpiry(),
                        TouchInterval:         resolvedConfiguration.Http().SessionTouchInterval(),
                        MaxSessionsPerAccount: resolvedConfiguration.Http().SessionMaxPerAccount().Limit(),
                        MaxSessionTtl:         resolvedConfiguration.Http().SessionMaxTtl(),
                        AbsoluteLifetime:      resolvedConfiguration.Http().SessionAbsoluteLifetime().Limit(),
                    },
                ), nil
            },
            container.RegisterOptions{},
        )
    }
}

/* the firewall manager is registered in every mode; the two kernel listeners are the enforcement and stay http-only */
func (instance *Application) registerSecurity() {
    if nil == instance.securityConfiguration {
        return
    }

    serviceContainer := instance.kernel.ServiceContainer()

    if false == serviceContainer.Has(security.ServiceFirewallManager) {
        instance.RegisterService(
            security.ServiceFirewallManager,
            func(resolver containercontract.Resolver) (securitycontract.FirewallManager, error) {
                return instance.securityConfiguration.FirewallManager(), nil
            },
            container.RegisterOptions{},
        )
    }

    if config.ModeHttp != instance.runtimeFlags.Mode() {
        return
    }

    kernelInstance := instance.kernel

    security.RegisterKernelSecurityResolutionListener(kernelInstance, instance.securityConfiguration)
    security.RegisterKernelAccessControlListener(kernelInstance, instance.securityConfiguration)
}

func (instance *Application) sealContainerBootDeclarations() {
    if sealer, seals := instance.kernel.ServiceContainer().(interface {
        SealBootDeclarations()
    }); true == seals {
        sealer.SealBootDeclarations()
    }
}

func (instance *Application) sealContainerBootTeardownIdentities() {
    if sealer, seals := instance.kernel.ServiceContainer().(interface {
        SealBootTeardownIdentities(onLateCollaborator func(closingServiceName string, holderServiceName string, collaboratorServiceName string))
    }); true == seals {
        sealer.SealBootTeardownIdentities(instance.lateTeardownCollaborators.record)
    }
}

/* verifyDeclaredTeardownDependencies refuses the boot when a declared teardown dependency names no single container service. */
func (instance *Application) verifyDeclaredTeardownDependencies() {
    verifier, verifies := instance.kernel.ServiceContainer().(interface {
        VerifyDeclaredTeardownDependencies() error
    })
    if false == verifies {
        return
    }

    if verifyErr := verifier.VerifyDeclaredTeardownDependencies(); nil != verifyErr {
        exception.Panic(exception.NewError("a declared teardown dependency does not name one container service", nil, verifyErr))
    }
}

func (instance *Application) verifyLazyHandles() {
    verifier, verifies := instance.kernel.ServiceContainer().(interface {
        VerifyLazyNames() error
    })
    if false == verifies {
        return
    }

    if verifyErr := verifier.VerifyLazyNames(); nil != verifyErr {
        exception.Panic(exception.NewError("a container.Lazy handle names no container service", nil, verifyErr))
    }
}

/* a bus routes through transport values its module captured, which no resolution records, so the teardown edge is declared */
func (instance *Application) buildMessageBusTransportsCloser() {
    serviceContainer := instance.kernel.ServiceContainer()

    if false == serviceContainer.Has(messagebus.ServiceTransportsCloser) {
        return
    }

    if declarer, declares := serviceContainer.(interface {
        DeclareTeardownDependency(serviceName string, dependencyNames []string) error
    }); true == declares {
        for _, busName := range []string{messagebus.ServiceBus, messagebus.ServiceConsumeBus} {
            if false == serviceContainer.Has(busName) {
                continue
            }

            declareErr := declarer.DeclareTeardownDependency(busName, []string{messagebus.ServiceTransportsCloser})
            if nil != declareErr {
                exception.Panic(
                    exception.NewError(
                        "could not order the message bus before its transports",
                        exceptioncontract.Context{"serviceName": busName},
                        declareErr,
                    ),
                )
            }
        }
    }

    bootRuntime := instance.kernel.BootRuntime()
    _, closerErr := runtime.FromRuntime[*messagebus.TransportsCloser](
        bootRuntime,
        messagebus.ServiceTransportsCloser,
    )
    if nil != closerErr {
        exception.Panic(
            exception.NewError(
                "could not build the message bus transports closer",
                exceptioncontract.Context{"serviceName": messagebus.ServiceTransportsCloser},
                closerErr,
            ),
        )
    }
}

var _ applicationcontract.ServiceRegistrar = (*Application)(nil)
var _ applicationcontract.ScopedServiceRegistrar = (*Application)(nil)

type declaredRequestType struct {
    route       string
    requestType reflect.Type
}

/* a validate tag no value can pass refuses the boot in every mode; with no request type declared, no validator is resolved */
func (instance *Application) verifyRequestTypes(bootRuntime containercontract.Runtime) {
    declared := instance.declaredRequestTypes(bootRuntime)
    if 0 == len(declared) {
        return
    }

    validator, resolveErr := runtime.FromRuntime[*validation.Validator](bootRuntime, validation.ServiceValidator)
    if nil != resolveErr {
        exception.Panic(
            exception.NewError(
                "the request types cannot be verified",
                exceptioncontract.Context{
                    "service": validation.ServiceValidator,
                },
                resolveErr,
            ),
        )
    }

    verified := make(map[reflect.Type]error)
    /* one label may carry several declarations, two unnamed routes of one pattern or a route and its descriptor, so every refused type is kept */
    refusedTypesByRoute := make(map[string][]string)
    var refusals []error

    for _, declaration := range declared {
        verifyErr, done := verified[declaration.requestType]
        if false == done {
            verifyErr = validator.VerifyType(declaration.requestType)
            verified[declaration.requestType] = verifyErr

            if nil != verifyErr {
                refusals = append(refusals, verifyErr)
            }
        }

        if nil != verifyErr && false == slices.Contains(refusedTypesByRoute[declaration.route], declaration.requestType.String()) {
            refusedTypesByRoute[declaration.route] = append(refusedTypesByRoute[declaration.route], declaration.requestType.String())
        }
    }

    if 0 == len(refusals) {
        return
    }

    routes := make(map[string]string, len(refusedTypesByRoute))
    for route, refusedTypes := range refusedTypesByRoute {
        slices.Sort(refusedTypes)
        routes[route] = strings.Join(refusedTypes, ", ")
    }

    exception.Panic(
        exception.NewError(
            "a route's request type declares a validate tag no value can pass",
            exceptioncontract.Context{
                "routes": routes,
            },
            errors.Join(refusals...),
        ),
    )
}

/* a descriptor the document generator would refuse refuses the boot in every mode; a registry that cannot be built is left to its first consumer */
func (instance *Application) verifyOpenApiDescriptors(bootRuntime containercontract.Runtime) {
    if false == instance.kernel.ServiceContainer().Has(openapi.ServiceOpenApiRegistry) {
        return
    }

    registry, registryErr := runtime.FromRuntime[*openapi.Registry](bootRuntime, openapi.ServiceOpenApiRegistry)
    if nil != registryErr {
        return
    }

    routeDefinitions := instance.kernel.HttpRouter().RouteDefinitions()

    if refusal := openapi.VerifyDescriptors(routeDefinitions, registry); nil != refusal {
        exception.Panic(exception.FromError(refusal))
    }

    for _, option := range openapiseam.UnreadableStringOptions(routeDefinitions, registry) {
        instance.bootWarnings = append(instance.bootWarnings, unreadableStringOptionWarning(option))
    }
}

/* a registry that cannot be built is left to its first consumer, as markOpenApiRegistryServing leaves it */
func (instance *Application) declaredRequestTypes(bootRuntime containercontract.Runtime) []declaredRequestType {
    var declared []declaredRequestType

    routeDefinitions := instance.kernel.HttpRouter().RouteDefinitions()

    for _, routeDefinition := range routeDefinitions {
        if nil == routeDefinition.RequestType() {
            continue
        }

        declared = append(declared, declaredRequestType{route: routeLabel(routeDefinition), requestType: routeDefinition.RequestType()})
    }

    if false == instance.kernel.ServiceContainer().Has(openapi.ServiceOpenApiRegistry) {
        return declared
    }

    registry, registryErr := runtime.FromRuntime[*openapi.Registry](bootRuntime, openapi.ServiceOpenApiRegistry)
    if nil != registryErr {
        return declared
    }

    for _, routeDefinition := range routeDefinitions {
        if "" == routeDefinition.Name() {
            continue
        }

        descriptor, described := registry.Get(routeDefinition.Name())
        if false == described || nil == descriptor.RequestType {
            continue
        }

        declared = append(declared, declaredRequestType{route: routeDefinition.Name(), requestType: descriptor.RequestType})
    }

    return declared
}

func routeLabel(routeDefinition httpcontract.RouteDefinition) string {
    if "" != routeDefinition.Name() {
        return routeDefinition.Name()
    }

    return routeDefinition.Pattern()
}
