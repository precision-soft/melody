package application

import (
    "context"
    "errors"
    "fmt"
    "io/fs"
    "net"
    nethttp "net/http"
    "os"
    "slices"
    "sync"
    "sync/atomic"

    applicationcontract "github.com/precision-soft/melody/v4/application/contract"
    "github.com/precision-soft/melody/v4/bound"
    clicontract "github.com/precision-soft/melody/v4/cli/contract"
    "github.com/precision-soft/melody/v4/clock"
    "github.com/precision-soft/melody/v4/config"
    configcontract "github.com/precision-soft/melody/v4/config/contract"
    "github.com/precision-soft/melody/v4/container"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/container/runtime"
    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
    "github.com/precision-soft/melody/v4/http"
    "github.com/precision-soft/melody/v4/http/static"
    httpcontract "github.com/precision-soft/melody/v4/http/contract"
    "github.com/precision-soft/melody/v4/internal"
    "github.com/precision-soft/melody/v4/internal/configseam"
    "github.com/precision-soft/melody/v4/internal/kernelseam"
    "github.com/precision-soft/melody/v4/internal/openapiseam"
    kernelcontract "github.com/precision-soft/melody/v4/kernel/contract"
    "github.com/precision-soft/melody/v4/logging"
    loggingcontract "github.com/precision-soft/melody/v4/logging/contract"
    "github.com/precision-soft/melody/v4/messagebus"
    "github.com/precision-soft/melody/v4/openapi"
    "github.com/precision-soft/melody/v4/security"
)

type routeRegistrar func(kernelInstance kernelcontract.Kernel)

const secretMarkUnmatchedMessage = "a secret marking matched no parameter, so the credential it meant stays in clear; the name may be misspelled or name an environment key, which is declared Secret rather than marked; a parameter this environment may not define is marked with MarkParameterSecretOptional"

const publicMarkUnmatchedMessage = "a public marking named no parameter and no environment key, so the value it meant stays redacted; the name may be misspelled or differ in case; a name this environment may not define is marked with MarkParameterPublicOptional"

const (
    servingClaimNone int32 = iota
    servingClaimRun
    servingClaimHttpHandler
)

type Application struct {
    booted bool
    /* the one claim Run and HttpHandler race for: whichever takes it first owns the serving */
    servingClaim atomic.Int32
    /* raised for the boot window so the module doors refuse a registration from inside a module boot hook: the phase loops iterate a snapshot, so such a module would receive only the hooks of the phases not yet run */
    booting             bool
    /* set while HttpHandler boots, so a refused boot is answered to it as an error rather than exiting the host's process; bootRefusal is that refusal, which a later Boot names */
    bootRefusalAnswered bool
    bootRefusal         error
    /* the module hook running before the framework registers its own services, named in the refusal of a framework service resolved too early */
    bootHookPhase string
    /* set once every module's RegisterBootWarnings returned */
    bootWarningRegistrarsSealed bool
    httpRouteBootWarningRegistrarsSealed bool
    ctx                 context.Context
    applicationConfig   ApplicationConfig
    consumeCommand      *messagebus.ConsumeCommand
    configuration       configcontract.Configuration
    runtimeFlags        *RuntimeFlags
    kernel              kernelcontract.Kernel
    /* NewApplication builds it; an Application built by literal gets one over the kernel's router at its first use */
    httpKernel          *http.Kernel
    embeddedPublicFiles fs.FS
    modules             []applicationcontract.Module
    /* each registered module's identity, its name folded to lower case, to the spelling registered first. Populated lazily, since tests assemble a bare Application without the constructor. */
    registeredModuleNames     map[string]string
    cliCommands               []clicontract.Command
    httpRouteRegistrars       []routeRegistrar
    httpMiddlewares           *httpMiddlewareRegistry
    httpHandlerDecorators     []applicationcontract.HttpHandlerDecorator
    httpShutdownHooks         []func(shutdownContext context.Context)
    /* guards the handler HttpHandler builds once and answers on every call, or the refusal it answers instead, and Run's claim while a build decides it */
    httpHandlerMutex          sync.Mutex
    httpHandlerBuilt          bool
    httpHandler               nethttp.Handler
    httpHandlerErr            error
    /* published once the handler is out, read without the build's mutex, so a close running inside a build that dies never waits on it */
    httpHandlerHandedOut      atomic.Pointer[handedOutHttpHandler]
    /* a listener a test bound, served instead of the configured address, so no other process takes the port between its bind and the serve */
    httpListener              net.Listener
    /* starts the shutdown hooks of a handed-out handler once, from BeginHttpShutdown or from the close */
    httpShutdownHooksOnce     sync.Once
    httpShutdownHookSet       httpShutdownHookSet
    securityConfiguration     *security.CompiledConfiguration
    bootWarnings              []internal.BootWarning
    /* the run writes the boot warnings when it starts and an exit handler when the process dies before that, so the two never write them twice */
    bootWarningsWritten       bool
    /* disarmLogTransportWarning takes back the hook armLogTransportWarningAfterBoot installed, at the close */
    disarmLogTransportWarning func()
    bootWarningRegistry       *internal.BootWarningRegistry
    /* the module that declared each code, so a second declaration names both owners */
    bootWarningOwners         map[string]string
    routeRegistry             httpcontract.RouteRegistry
    moduleConfigurations      map[string]any
    bootCollisions            []bootCollision
    unappliedSecretMarks      []string
    optionalSecretMarks       []string
    unmatchedPublicMarks      []string
    /* set when the framework supplied the session storage; with an unbounded session ttl it grows from the request path */
    defaultInMemorySessionStorage bool
    defaultInMemoryCacheBackend   bool
    /* two concurrent closes both see the container open, so one Once performs the teardown; the zero value works for a literal Application */
    closePerformerOnce sync.Once
    /* finishes the boot runtime once: at the tail of Boot, or at the teardown of a refused boot */
    finishBoot func() error
    /* set once every registration is in, before the services built at boot and the middleware factories run, so neither can register what the boot would never build or install */
    registrationsSealed bool
}

func (instance *Application) registrationClosed() bool {
    return true == instance.booted || true == instance.registrationsSealed
}

func (instance *Application) Boot() kernelcontract.Kernel {
    if true == instance.booted {
        return instance.kernel
    }

    if nil != instance.bootRefusal {
        exception.Panic(exception.NewError("the application's boot was refused earlier and the application closed", nil, instance.bootRefusal))
    }

    /* a module hook calling Boot would re-enter the phase loops */
    if true == instance.booting {
        exception.Panic(
            exception.NewError(
                "may not call Boot from inside a module boot hook",
                nil,
                nil,
            ),
        )
    }

    instance.booting = true

    defer instance.logOnRecoverAndExit()

    installer, installs := instance.kernel.(kernelseam.BootRuntimeInstaller)
    if false == installs {
        exception.Panic(exception.NewError("the kernel cannot hold the boot runtime", exceptioncontract.Context{"kernel": fmt.Sprintf("%T", instance.kernel)}, nil))
    }

    bootRuntime, finishBoot := runtime.NewBoot(instance.ctx, instance.kernel.ServiceContainer())
    installer.InstallBootRuntime(kernelseam.NewToken(), bootRuntime)

    /* the teardown finishes it too: a refused boot exits through closeBeforeExit, after its exit record and before the container closes */
    instance.finishBoot = finishBoot

    instance.reservePhaseServices()

    instance.refuseDuplicateModules()

    configuration := instance.configuration

    instance.bootModuleEnvironmentKeys()

    /* after the declarations, the last that could consume an override */
    instance.refuseUnappliedParameterOverrides()

    /* after the declarations, which carry the modules' retired spellings, and before any hook reads a value */
    instance.refuseRetiredEnvironmentKeys()

    /* after the retired spellings, so a renamed key is named by its successor first */
    instance.refuseOverriddenEnvironmentKeys()

    instance.bootModulesPreConfigurationResolve()

    instance.bootModuleBootWarnings()

    /* the retry runs before the resolve: the marking must be on the parameter when the templates that read it resolve */
    instance.applyUnappliedSecretMarks()

    resolveErr := configuration.Resolve()
    if nil != resolveErr {
        /* a binary run from elsewhere derives another project directory, so the failure names it */
        projectDirectory := ""
        if projectDirectoryParameter := configuration.Get(config.KernelProjectDirectory); nil != projectDirectoryParameter {
            if projectDirectoryText, textErr := projectDirectoryParameter.Text(); nil == textErr {
                projectDirectory = projectDirectoryText
            }
        }

        exception.Panic(
            exception.NewError(
                "could not resolve the config parameters on boot"+missingEnvironmentFileHint(projectDirectory),
                exceptioncontract.Context{
                    "projectDirectory": projectDirectory,
                },
                resolveErr,
            ),
        )
    }

    instance.refuseHttpBootWithoutEnvironment()
    instance.refuseBootWithDefaultedEnvironment()
    instance.refuseHttpServingLimitsAtBoot()
    instance.refuseUnknownBootWarningCodes()
    instance.refuseUndeclaredEnvironmentKeys()
    instance.collectIgnoredStaticCacheMaxAge()
    instance.refuseModuleEnvironmentKeys()

    instance.ensureRuntimeDirectories()

    /* after the runtime directories exist: a cache kept in the kernel's cache or logs directory is usable once the boot made it */
    instance.collectUnavailableStaticCompressedCache()

    /* armed before the first route registers and disarmed after the aggregated report had its chance to raise, so every duplicate route lands in that report */
    instance.armRouteCollisionRecorder()

    /* the application's own routes register before any module's: the router breaks a dispatch tie on registration order, and the composition root wrote its route against the application */
    instance.bootHttp()

    instance.runBeforeFrameworkServices(instance.bootModulesPostConfigurationResolve)

    instance.bootContainer()

    instance.checkDefaultSessionStorageBound()
    instance.collectDefaultInMemoryBackendWarnings()
    instance.collectTotpInMemoryReplayGuardOutsideDevelopment()
    instance.collectHmacInMemoryNonceGuardOutsideDevelopment()

    instance.bootWarnings = append(instance.bootWarnings, ignoredProcessEnvironmentBootWarnings(configuration, os.Environ())...)

    instance.bootCli()

    instance.recordFirewallDoorRouteCollisions()

    instance.panicOnBootCollisions()

    instance.disarmRouteCollisionRecorder()

    instance.registerKernelHttpListeners()

    /* after the collisions are reported and every registration is in: an optional feature built for its teardown, not for a caller */
    instance.buildMessageBusTransportsCloser()

    instance.refuseUnappliedSecretMarks()
    instance.refuseUnmatchedPublicMarks()

    instance.collectIgnoredRetryPolicyService()

    instance.verifyDeclaredTeardownDependencies()

    instance.registrationsSealed = true

    instance.buildServicesBuiltAtBoot(bootRuntime)

    /* only an http process serves: a cli run builds no pipeline, so no factory dials what it would install */
    if config.ModeCli != instance.runtimeFlags.Mode() {
        instance.bootHttpPipeline(bootRuntime)
    }

    instance.verifyRequestTypes(bootRuntime)

    instance.verifyOpenApiDescriptors(bootRuntime)

    /* after the services built at boot, so a lazy handle a factory or a boot-built service created is verified too */
    instance.verifyLazyHandles()

    if finishErr := finishBoot(); nil != finishErr {
        exception.Panic(
            exception.NewError("the boot scope could not be closed", nil, finishErr),
        )
    }

    instance.booted = true
    instance.booting = false

    return instance.kernel
}

func (instance *Application) runBeforeFrameworkServices(run func()) {
    defer func() {
        recoveredValue := recover()
        if nil == recoveredValue {
            instance.bootHookPhase = ""

            return
        }

        if refusal := instance.frameworkServiceResolvedTooEarly(exception.PanicCause(recoveredValue)); nil != refusal {
            exception.Panic(refusal)
        }

        panic(recoveredValue)
    }()

    run()
}

/* frameworkServiceResolvedTooEarly answers the refusal naming the hook and the framework service when the cause chain holds a resolution of a framework service nothing has registered yet */
func (instance *Application) frameworkServiceResolvedTooEarly(cause error) *exception.Error {
    serviceName, found := notRegisteredServiceName(cause)
    if false == found || false == slices.Contains(frameworkServiceNames, serviceName) {
        return nil
    }

    return exception.NewError(
        fmt.Sprintf("the framework service %q is resolved in %s, before the framework registers it after every module boot hook", serviceName, instance.bootHookPhase),
        exceptioncontract.Context{
            "phase":       instance.bootHookPhase,
            "serviceName": serviceName,
        },
        cause,
    )
}

func notRegisteredServiceName(cause error) (string, bool) {
    if nil == cause {
        return "", false
    }

    if exceptionErr, isException := cause.(*exception.Error); true == isException && container.ErrServiceNotRegistered == exceptionErr.CauseErr() {
        serviceName, isString := exceptionErr.Context()["serviceName"].(string)

        return serviceName, true == isString
    }

    if joined, isJoined := cause.(interface{ Unwrap() []error }); true == isJoined {
        for _, member := range joined.Unwrap() {
            if serviceName, found := notRegisteredServiceName(member); true == found {
                return serviceName, true
            }
        }

        return "", false
    }

    return notRegisteredServiceName(errors.Unwrap(cause))
}

func (instance *Application) RegisterParameter(
    name string,
    value any,
) {
    instance.registerParameter(name, value, false)
}

/* RegisterSecretParameter declares a parameter holding a credential. It is registered and resolved like any other; the marking only has it, and every parameter whose template reads it, rendered with its value redacted in the configuration listing. */
func (instance *Application) RegisterSecretParameter(
    name string,
    value any,
) {
    instance.registerParameter(name, value, true)
}

/* MarkParameterSecret marks a parameter, by its name, as holding a credential; an environment key is no parameter and is marked by declaring it Secret. A name that matches nothing does not fail at the call, since a module may register the parameter later; it is retried before the configuration resolves and at the end of the boot, and what still matches nothing refuses the boot naming it, since a misspelled mark leaves the credential in clear. A parameter this environment may not define is marked with MarkParameterSecretOptional. */
func (instance *Application) MarkParameterSecret(name string) {
    instance.markParameterSecret(name, false)
}

/* MarkParameterSecretOptional marks a parameter as MarkParameterSecret does, and a name that still matches nothing at the end of the boot is dropped without a word: the door for a parameter that exists in some environments only. */
func (instance *Application) MarkParameterSecretOptional(name string) {
    instance.markParameterSecret(name, true)
}

/* MarkParameterPublic exempts a parameter, by its name, and the declared environment key feeding it from ApplicationConfig.SecretNamePatterns, for a name a pattern matches that holds no credential; a module's key declared later at Boot is exempted at its declaration. An explicit mark, or one carried from a secret the parameter reads, stands. A name that names no parameter and no environment key at the end of the boot, matched exactly as written, refuses the boot naming it; a name this environment may not define is marked with MarkParameterPublicOptional. */
func (instance *Application) MarkParameterPublic(name string) {
    instance.markParameterPublic(name, false)
}

/* MarkParameterPublicOptional exempts a name as MarkParameterPublic does, and a name that still names nothing at the end of the boot is dropped without a word: the door for a parameter or a key that exists in some environments only. */
func (instance *Application) MarkParameterPublicOptional(name string) {
    instance.markParameterPublic(name, true)
}

func (instance *Application) markParameterPublic(name string, optional bool) {
    if true == instance.registrationClosed() {
        exception.Panic(
            exception.NewError(
                "cannot mark a parameter public after application boot",
                exceptioncontract.Context{
                    "parameterName": name,
                },
                nil,
            ),
        )
    }

    /* the name stays in the public set either way, so an optional name declared later is exempted at its declaration */
    if false == instance.configuration.MarkPublic(name) && false == optional {
        instance.unmatchedPublicMarks = append(instance.unmatchedPublicMarks, name)
    }
}

func (instance *Application) markParameterSecret(name string, optional bool) {
    if true == instance.registrationClosed() {
        exception.Panic(
            exception.NewError(
                "cannot mark a parameter secret after application boot",
                exceptioncontract.Context{
                    "parameterName": name,
                },
                nil,
            ),
        )
    }

    if true == instance.configuration.MarkSecret(name) {
        return
    }

    if true == optional {
        instance.optionalSecretMarks = append(instance.optionalSecretMarks, name)

        return
    }

    instance.unappliedSecretMarks = append(instance.unappliedSecretMarks, name)
}

/* applyUnappliedSecretMarks retries the markings that matched nothing when declared. It runs after every module registered its parameters and before the configuration resolves, so a retried marking propagates into the templates that read the secret; what still matches nothing stays queued. */
func (instance *Application) applyUnappliedSecretMarks() {
    instance.unappliedSecretMarks = instance.retrySecretMarks(instance.unappliedSecretMarks)
    instance.optionalSecretMarks = instance.retrySecretMarks(instance.optionalSecretMarks)
}

func (instance *Application) retrySecretMarks(names []string) []string {
    remaining := make([]string, 0, len(names))

    for _, name := range names {
        if false == instance.configuration.MarkSecret(name) {
            remaining = append(remaining, name)
        }
    }

    return remaining
}

/* refuseUnappliedSecretMarks runs when every phase that can register a parameter has finished: a marking that still matches nothing is a misspelled name or a key name, and the credential it meant stays in clear. */
func (instance *Application) refuseUnappliedSecretMarks() {
    unmatched := instance.retrySecretMarks(instance.unappliedSecretMarks)
    instance.retrySecretMarks(instance.optionalSecretMarks)

    instance.unappliedSecretMarks = nil
    instance.optionalSecretMarks = nil

    if 0 == len(unmatched) {
        return
    }

    exception.Panic(exception.NewError(
        secretMarkUnmatchedMessage,
        exceptioncontract.Context{"parameterNames": unmatched},
        nil,
    ))
}

/* refuseUnmatchedPublicMarks runs with refuseUnappliedSecretMarks: a public marking that still names nothing is a misspelled name, and the value it meant stays redacted. */
func (instance *Application) refuseUnmatchedPublicMarks() {
    unmatched := make([]string, 0, len(instance.unmatchedPublicMarks))
    for _, name := range instance.unmatchedPublicMarks {
        if false == instance.configuration.MarkPublic(name) {
            unmatched = append(unmatched, name)
        }
    }

    instance.unmatchedPublicMarks = nil

    if 0 == len(unmatched) {
        return
    }

    exception.Panic(exception.NewError(
        publicMarkUnmatchedMessage,
        exceptioncontract.Context{"names": unmatched},
        nil,
    ))
}

func (instance *Application) registerParameter(
    name string,
    value any,
    isSecret bool,
) {
    if true == instance.registrationClosed() {
        exception.Panic(
            exception.NewError(
                "cannot register parameter after application boot",
                exceptioncontract.Context{
                    "parameterName": name,
                },
                nil,
            ),
        )
    }

    /* a duplicate is recorded for the aggregated boot report; the first registration wins until the report ends the boot */
    if "" != name && nil != instance.configuration.Get(name) {
        instance.recordBootCollision(bootCollisionKindParameter, name)
        return
    }

    if true == isSecret {
        instance.configuration.RegisterRuntimeSecret(name, value)

        return
    }

    instance.configuration.RegisterRuntime(name, value)
}

/* Configuration exposes the loaded configuration before boot, so wiring code in the composition root can read parameters, the ones melody registers from the .env files included, without os.Getenv. A service resolved from the container reads config through the resolver. */
func (instance *Application) Configuration() configcontract.Configuration {
    return instance.configuration
}

/* Environment is the kernel environment of the loaded configuration, the ServiceRegistrar and ScopedServiceRegistrar door a module reads at registration. */
func (instance *Application) Environment() string {
    return instance.configuration.Kernel().Environment()
}

/* ProcessRole is the resolved process role (config.RoleWeb, config.RoleWorker or config.RoleAll): an explicit --role flag wins over the MELODY_PROCESS_ROLE parameter, which defaults to all. Melody gates nothing on it; wiring code queries it to decide whether to register background runners on this process, and services resolve it through ServiceProcessRole. Nothing waits for those runners: when Run returns the container closes, so a runner that must finish observes the run context and drains before its handler returns. */
func (instance *Application) ProcessRole() string {
    return instance.runtimeFlags.Role()
}

/* Mode is the resolved runtime mode, config.ModeHttp or config.ModeCli: an explicit --mode flag wins, any other non-runtime argument implies cli, otherwise the MELODY_DEFAULT_MODE parameter applies. It answers the same before Boot, since NewApplication parses the flags. A worker is a process role of either mode, read through ProcessRole, not a third mode. */
func (instance *Application) Mode() string {
    return instance.runtimeFlags.Mode()
}

/* Run serves the application once: a second call, or one after HttpHandler handed the handler out, panics naming the misuse, before anything is booted or marked serving. A handler build in progress is waited for, so a build that hands nothing out leaves Run to serve. */
func (instance *Application) Run() {
    /* the build holds the mutex until it decided whether the handler is out, so the claim read here is never one a build may still release */
    instance.httpHandlerMutex.Lock()
    claimed := instance.servingClaim.CompareAndSwap(servingClaimNone, servingClaimRun)
    instance.httpHandlerMutex.Unlock()

    if false == claimed {
        if servingClaimHttpHandler == instance.servingClaim.Load() {
            exception.Panic(exception.NewError("application run called after its http handler was handed out", nil, nil))
        }

        exception.Panic(exception.NewError("application run called twice", nil, nil))
    }

    _ = instance.Boot()

    /* from here the wiring is done and a late Resolve is an error instead of a silent rewrite under readers that already read their values */
    markConfigurationServing(instance.configuration)
    markOpenApiRegistryServing(instance.ctx, instance.kernel.ServiceContainer())

    /* os.Exit runs no defer, so the record is written, then the teardown, then the exit */
    defer func() {
        recoveredValue := recover()
        if nil == recoveredValue {
            instance.closeAndExitOnFailure()

            return
        }

        exitLogger := instance.resolveExitLogger()
        instance.writeBootWarningsBeforeExit(exitLogger)

        logging.LogOnRecoverAndExit(exitLogger, recoveredValue, 1, instance.exitConfig())
    }()

    if config.ModeCli == instance.runtimeFlags.Mode() {
        if nil == instance.applicationConfig.Arguments {
            stripRuntimeFlagsFromOsArgs()
        }

        runCliErr := instance.runCli()
        if nil != runCliErr {
            exitError, isExitRequested := resolveCliExitError(runCliErr)
            if true == isExitRequested {
                exception.Exit(exitError)
            }

            exception.Panic(
                exception.FromError(runCliErr),
            )
        }

        return
    }

    runHttpErr := instance.runHttp(instance.ctx)
    if nil != runHttpErr {
        exception.Panic(
            exception.FromError(runHttpErr),
        )
    }
}

/* resolveCliExitError answers the exit error a failed cli run ends the process with, or nil when the failure carries none. The cause chain is walked, since the cli action folds a command's error together with the shutdown-close failures. */
func resolveCliExitError(runCliErr error) (*exception.ExitError, bool) {
    /* a typed-nil link is answered as absent, so the run falls through to the ordinary panic that carries its real error */
    return internal.ExitErrorInChain(runCliErr)
}

func (instance *Application) RegisterConfiguration(name string, configuration any) {
    if true == instance.registrationClosed() {
        exception.Panic(
            exception.NewError(
                "cannot register configuration after application boot",
                exceptioncontract.Context{
                    "configurationName": name,
                },
                nil,
            ),
        )
    }

    if "" == name {
        exception.Panic(
            exception.NewError("cannot register configuration with empty name", nil, nil),
        )
    }

    /* only the logging configuration is ever read, so another name is refused rather than stored */
    if loggingcontract.LoggingConfigurationName != name {
        exception.Panic(
            exception.NewError(
                "unknown configuration name: nothing in this major consumes it",
                exceptioncontract.Context{
                    "configurationName": name,
                    "supportedNames":    []string{loggingcontract.LoggingConfigurationName},
                },
                nil,
            ),
        )
    }

    _, exists := instance.moduleConfigurations[name]
    if true == exists {
        /* recorded for the aggregated boot report; the first registration wins until the report ends the boot */
        instance.recordBootCollision(bootCollisionKindConfiguration, name)
        return
    }

    instance.moduleConfigurations[name] = configuration
}

func (instance *Application) ensureRuntimeDirectories() {
    configuration := instance.configuration

    projectDirectory := configuration.Kernel().ProjectDirectory()
    logsDirectory := configuration.Kernel().LogsDirectory()
    cacheDirectory := configuration.Kernel().CacheDirectory()

    ensureRuntimeDirectoriesErr := ensureRuntimeDirectories(
        projectDirectory,
        logsDirectory,
        cacheDirectory,
        configuration.Kernel().LogDirectoryMode(),
        configuration.Kernel().CacheDirectoryMode(),
    )
    if nil != ensureRuntimeDirectoriesErr {
        exception.Panic(
            exception.NewError(
                "failed to create runtime directories",
                exceptioncontract.Context{
                    "projectDirectory": projectDirectory,
                    "logsDirectory":    logsDirectory,
                    "cacheDirectory":   cacheDirectory,
                },
                ensureRuntimeDirectoriesErr,
            ),
        )
    }
}

func (instance *Application) logOnRecoverAndExit() {
    recoveredValue := recover()
    if nil == recoveredValue {
        return
    }

    /* HttpHandler answers the refusal itself: the process is the host's */
    if true == instance.bootRefusalAnswered {
        panic(recoveredValue)
    }

    /* a boot that dies after the container was built closes it before os.Exit, as Run's hook does */
    exitLogger := instance.resolveExitLogger()
    instance.writeBootWarningsBeforeExit(exitLogger)

    logging.LogOnRecoverAndExit(exitLogger, recoveredValue, 1, instance.exitConfig())
}

/* writeBootWarningsBeforeExit writes the boot warnings a process dying before its run wrote none of, since the hazard they name may be what killed it; a failure writing them gives way to the exit record */
func (instance *Application) writeBootWarningsBeforeExit(logger loggingcontract.Logger) {
    defer func() {
        _ = recover()
    }()

    instance.writeBootWarnings(logger)
}

/* resolveExitLogger picks the logger the final fatal record is written through: the container logger while it still writes, else a last-resort logger on the configured destination, else the emergency logger. Liveness is asked of the logger itself, since the container keeps serving built instances after Close and a closed file logger drops every write. An Application assembled without NewApplication answers the emergency logger. */
func (instance *Application) resolveExitLogger() loggingcontract.Logger {
    logger := logging.EmergencyLogger()

    /* read through the interface: this runs as an argument, before the exit handler's shield begins, so a nil receiver here would replace the reported panic with a bare traceback */
    if true == exception.IsNil(instance.kernel) {
        return instance.exitFileLogger(logger)
    }

    containerLogger, loggerErr := logging.LoggerFromResolver(instance.ctx, instance.kernel.ServiceContainer())
    if nil != loggerErr || true == exception.IsNil(containerLogger) {
        /* the typed-nil clause keeps the Closed probe below off a nil receiver in the one handler that must not panic */
        return instance.exitFileLogger(logger)
    }

    closedChecker, isChecker := containerLogger.(interface{ Closed() bool })
    if true == isChecker && true == closedChecker.Closed() {
        return instance.exitFileLogger(logger)
    }

    return containerLogger
}

/* exitFileLogger builds the last-resort logger for a process dying without a live container logger, on the destination the configuration names, resolved and created as the container provider does. It runs as an argument to the exit handler, before the shield begins, so every failure answers the emergency logger instead of raising. The descriptor is surrendered to os.Exit. */
func (instance *Application) exitFileLogger(emergencyLogger loggingcontract.Logger) (logger loggingcontract.Logger) {
    logger = emergencyLogger

    defer func() {
        _ = recover()
    }()

    if nil == instance.configuration {
        return logger
    }

    kernelView := instance.configuration.Kernel()
    if nil == kernelView {
        return logger
    }

    mode := config.ModeHttp
    if nil != instance.runtimeFlags {
        mode = instance.runtimeFlags.Mode()
    }

    return newContainerLogger(
        config.AnchorPath(kernelView.LogPath(), kernelView.ProjectDirectory()),
        kernelLogFileConfig(kernelView),
        kernelView.LogLevel(),
        instance.moduleConfigurations,
        clock.NewSystemClock(),
        false,
        consoleLogWriter(mode),
    )
}

/* applicationExit terminates the process when the teardown of a normally-returning Run reports a failure; tests replace it to observe the exit code without stopping the test binary, the way signalContextExit is replaced */
var applicationExit = os.Exit

/* shieldedCloseStep is the door the clean-shutdown teardown runs through; tests replace it to drive the abandoned branch without waiting out the real budget, the way they replace applicationExit to observe an exit code */
var shieldedCloseStep = logging.RunShieldedStep

/* closeAndExitOnFailure is Run's non-panic return: a teardown failure this call discovered becomes a non-zero exit. The teardown runs under the exit-step shield, so one Close that never returns cannot park the process; an abandoned teardown exits non-zero, and the error the step was writing is not read, since the step still runs on its own goroutine. */
func (instance *Application) closeAndExitOnFailure() {
    var closeErr error

    completed := shieldedCloseStep("closing the application", logging.ShieldedStepOptions{Budget: instance.teardownBudget()}, func(closeContext context.Context) {
        closeErr = instance.close(closeContext)
    })

    if false == completed {
        applicationExit(1)

        return
    }

    if nil == closeErr {
        return
    }

    applicationExit(1)
}

/* teardownBudget answers the budget the clean shutdown's teardown runs under, from the operator's parameter or the configured default, unlimited for no deadline. It is evaluated before the shield begins, so every failure of the read, a panic included, answers the default rather than raising. */
func (instance *Application) teardownBudget() (teardownBudget bound.Duration) {
    teardownBudget = bound.Of(config.DefaultTeardownTimeout)

    defer func() {
        if nil != recover() {
            teardownBudget = bound.Of(config.DefaultTeardownTimeout)
        }
    }()

    if true == exception.IsNil(instance.configuration) {
        return bound.Of(config.DefaultTeardownTimeout)
    }

    resolved, resolveErr := resolveTeardownTimeout(instance.configuration, instance.applicationConfig)
    if nil != resolveErr {
        return bound.Of(config.DefaultTeardownTimeout)
    }

    return resolved.Limit()
}

/* exitConfig answers the panic path's step before os.Exit, the teardown under its configured budget; an unlimited budget is left out, so the hook runs under the exit handler's default, since this path must still reach os.Exit. */
func (instance *Application) exitConfig() logging.ExitOptions {
    beforeExitBudget := instance.teardownBudget()
    if true == beforeExitBudget.IsUnlimited() {
        beforeExitBudget = bound.Duration{}
    }

    return logging.ExitOptions{
        BeforeExit:       instance.closeBeforeExit,
        BeforeExitBudget: beforeExitBudget,
    }
}

/* both process shapes read the one key, so a .env the http and the cli process share silences a code in each */
func (instance *Application) writeBootWarnings(logger loggingcontract.Logger) {
    if true == instance.bootWarningsWritten {
        return
    }

    instance.bootWarningsWritten = true

    ignored := make([]string, 0)

    if nil != instance.configuration && false == exception.IsNil(instance.configuration.Kernel()) {
        ignored = instance.configuration.Kernel().BootWarningsIgnored()

        instance.collectLogTransportOutsideDevelopment()
        defer instance.armLogTransportWarningAfterBoot(logger, ignored)
    }

    for _, bootWarning := range instance.bootWarnings {
        if true == slices.Contains(ignored, bootWarning.Name) {
            continue
        }

        internal.WriteBootWarning(logger, bootWarning)
    }
}

/* refuseHttpServingLimitsAtBoot fails the boot of an http process over the limits its server would refuse, a server limit outside its rule, a scope teardown outlasting the http shutdown and a static range, precompressed or compressed cache door the file server would refuse, so they surface at boot rather than once every boot-built service is built; a cli process serves no http, so neither applies to it. Run and HttpHandler judge them again as they build the handler. */
func (instance *Application) refuseHttpServingLimitsAtBoot() {
    if config.ModeHttp != instance.runtimeFlags.Mode() {
        return
    }

    if _, serverLimitsErr := resolveHttpServerLimits(instance.configuration, instance.applicationConfig); nil != serverLimitsErr {
        exception.Panic(exception.FromError(serverLimitsErr))
    }

    if refusedErr := refuseScopeTeardownOutlastingHttpShutdown(instance.configuration, instance.applicationConfig); nil != refusedErr {
        exception.Panic(exception.FromError(refusedErr))
    }

    /* the static doors the built-in file server reads, refused here rather than when the static middleware is built */
    if nil != instance.httpMiddlewares {
        if staticErr := static.VerifyConfig(instance.httpMiddlewares.staticConfig); nil != staticErr {
            exception.Panic(exception.FromError(staticErr))
        }
    }
}

/* refuseHttpBootWithoutEnvironment fails the boot of an http process whose .env artifacts contributed no keys: every built-in parameter has a development default, so such a binary would serve in the dev environment with debug tooling on. It runs before refuseBootWithDefaultedEnvironment, so an http process with no environment file is told that, not only that its name is missing. */
func (instance *Application) refuseHttpBootWithoutEnvironment() {
    if config.ModeHttp != instance.runtimeFlags.Mode() {
        return
    }

    counter, isCounter := instance.configuration.(environmentKeyCounter)
    if false == isCounter {
        return
    }

    if 0 < counter.EnvironmentKeyCount() {
        return
    }

    projectDirectory := instance.configuration.Kernel().ProjectDirectory()

    exception.Panic(
        exception.NewError(
            "no environment keys were loaded from the .env artifacts and the process is booting in http mode; refusing to serve on development defaults"+missingEnvironmentFileHint(projectDirectory),
            exceptioncontract.Context{
                "projectDirectory": projectDirectory,
            },
            nil,
        ),
    )
}

/* refuseBootWithDefaultedEnvironment fails the boot, in every mode, of a process whose MELODY_ENV no .env artifact set: the name defaults to dev, which selects the .env.dev files and turns the debug tooling on, so a production process would run on the development files without a word. A process environment variable does not set it, since melody reads configuration only from the .env artifacts. */
func (instance *Application) refuseBootWithDefaultedEnvironment() {
    environmentParameter := instance.configuration.Get(config.KernelEnvironment)
    if nil != environmentParameter && false == environmentParameter.IsDefault() {
        return
    }

    projectDirectory := instance.configuration.Kernel().ProjectDirectory()

    exception.Panic(
        exception.NewError(
            "MELODY_ENV is not set in the .env artifacts; refusing to boot as dev on a defaulted environment name, which selected the .env.dev files; set it in .env, since a process environment variable is not read"+missingEnvironmentFileHint(projectDirectory),
            exceptioncontract.Context{
                "environmentKey":   config.EnvironmentNameKey,
                "projectDirectory": projectDirectory,
            },
            nil,
        ),
    )
}

/* environmentKeyCounter is the part of a configuration that can say how many keys the .env artifacts contributed; a configuration without it keeps the permissive behaviour. */
type environmentKeyCounter interface {
    EnvironmentKeyCount() int
}

func markConfigurationServing(configuration configcontract.Configuration) {
    marker, isMarker := configuration.(configseam.ServingMarker)
    if false == isMarker {
        return
    }

    marker.MarkServing(configseam.NewToken())
}

/* markOpenApiRegistryServing tells the openapi registry the wiring phase is over, so a later Describe is refused at its door instead of writing under the spec handler's readers. The registry is looked up by its published name, which runs its provider in every mode; a registry without the marker, or none, is left alone, and a failing provider leaves its failure to the first consumer. */
func markOpenApiRegistryServing(ctx context.Context, serviceContainer containercontract.Container) {
    if false == serviceContainer.Has(openapi.ServiceOpenApiRegistry) {
        return
    }

    registry, getErr := serviceContainer.Get(ctx, openapi.ServiceOpenApiRegistry)
    if nil != getErr {
        return
    }

    marker, isMarker := registry.(openapiseam.ServingMarker)
    if false == isMarker {
        return
    }

    marker.MarkServing(openapiseam.NewToken())
}

var _ applicationcontract.ParameterRegistrar = (*Application)(nil)
var _ applicationcontract.ConfigRegistrar = (*Application)(nil)
