package application

import (
    "context"
    "errors"
    "fmt"
    "io/fs"
    "net"
    nethttp "net/http"
    "os"
    "reflect"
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
    httpcontract "github.com/precision-soft/melody/v4/http/contract"
    "github.com/precision-soft/melody/v4/http/static"
    "github.com/precision-soft/melody/v4/internal"
    "github.com/precision-soft/melody/v4/internal/bootseam"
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
    booting bool
    /* set while HttpHandler boots, so a refused boot is answered to it as an error rather than exiting the host's process; bootRefusal is that refusal, which a later Boot names */
    bootRefusalAnswered bool
    bootRefusal         error
    /* the module hook running before the framework registers its own services, named in the refusal of a framework service resolved too early */
    bootHookPhase string
    /* set once every module's RegisterBootWarnings returned */
    bootWarningRegistrarsSealed          bool
    httpRouteBootWarningRegistrarsSealed bool
    ctx                                  context.Context
    applicationConfig                    ApplicationConfig
    consumeCommand                       *messagebus.ConsumeCommand
    configuration                        configcontract.Configuration
    runtimeFlags                         *RuntimeFlags
    kernel                               kernelcontract.Kernel
    /* NewApplication builds it; an Application built by literal gets one over the kernel's router at its first use */
    httpKernel          *http.Kernel
    embeddedPublicFiles fs.FS
    modules             []applicationcontract.Module
    /* each registered module's identity, its name folded to lower case, to the spelling registered first. Populated lazily, since tests assemble a bare Application without the constructor. */
    registeredModuleNames map[string]string
    cliCommands           []clicontract.Command
    httpRouteRegistrars   []routeRegistrar
    httpMiddlewares       *httpMiddlewareRegistry
    httpHandlerDecorators []applicationcontract.HttpHandlerDecorator
    httpShutdownHooks     []func(shutdownContext context.Context)
    /* guards the handler HttpHandler builds once and answers on every call, or the refusal it answers instead, and Run's claim while a build decides it */
    httpHandlerMutex sync.Mutex
    httpHandlerBuilt bool
    httpHandler      nethttp.Handler
    httpHandlerErr   error
    /* published once the handler is out, read without the build's mutex, so a close running inside a build that dies never waits on it */
    httpHandlerHandedOut atomic.Pointer[handedOutHttpHandler]
    /* a listener a test bound, served instead of the configured address, so no other process takes the port between its bind and the serve */
    httpListener net.Listener
    /* starts the shutdown hooks of a handed-out handler once, from BeginHttpShutdown or from the close */
    httpShutdownHooksOnce sync.Once
    httpShutdownHookSet   httpShutdownHookSet
    securityConfiguration *security.CompiledConfiguration
    bootWarnings          []internal.BootWarning
    /* the run writes the boot warnings when it starts and an exit handler when the process dies before that, so the two never write them twice */
    bootWarningsWritten bool
    /* builtValueClaims are this application's shares of the kinds of value the boot warns of, released at the close */
    builtValueClaims          map[string]*internal.BuiltValueClaim
    lateTeardownCollaborators lateTeardownCollaborators
    bootWarningRegistry       *internal.BootWarningRegistry
    /* the module that declared each code, so a second declaration names both owners */
    bootWarningOwners    map[string]string
    routeRegistry        httpcontract.RouteRegistry
    moduleConfigurations map[string]any
    bootCollisions       []bootCollision
    unappliedSecretMarks []string
    optionalSecretMarks  []string
    unmatchedPublicMarks []string
    /* set when the framework supplied the session storage; with an unbounded session ttl it grows from the request path */
    defaultInMemorySessionStorage bool
    defaultInMemoryCacheBackend   bool
    /* two concurrent closes both see the container open, so one Once performs the teardown; the zero value works for a literal Application */
    closePerformerOnce sync.Once
    /* finishes the boot runtime once: at the tail of Boot, or at the teardown of a refused boot */
    finishBoot func() error
    /* sealed before the boot-built services and middleware factories run, so neither registers what the boot never builds */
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

    instance.claimBuiltValues()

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

    instance.bootWarnings = append(instance.bootWarnings, ignoredProcessEnvironmentBootWarnings(configuration, os.Environ())...)
    instance.collectGeneratedSecretWarning()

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
    instance.sealContainerBootDeclarations()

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

    instance.sealContainerBootTeardownIdentities()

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

/* notRegisteredServiceName walks the chain, joins included, with a bound and a visited set, so a chain whose Unwrap reaches itself ends */
func notRegisteredServiceName(cause error) (string, bool) {
    visited := make(map[error]struct{})
    pending := []error{cause}

    for walked := 0; 0 < len(pending) && walked < notRegisteredChainLinkLimit; walked++ {
        current := pending[len(pending)-1]
        pending = pending[:len(pending)-1]

        if nil == current {
            continue
        }

        if true == reflect.ValueOf(current).Comparable() {
            if _, seen := visited[current]; true == seen {
                continue
            }

            visited[current] = struct{}{}
        }

        if exceptionErr, isException := current.(*exception.Error); true == isException && nil != exceptionErr && container.ErrServiceNotRegistered == exceptionErr.CauseErr() {
            serviceName, isString := exceptionErr.Context()["serviceName"].(string)

            return serviceName, true == isString
        }

        /* the members are stacked last first, so the first member is walked first, whole */
        if joined, isJoined := current.(interface{ Unwrap() []error }); true == isJoined {
            members := joined.Unwrap()
            for index := len(members) - 1; 0 <= index; index-- {
                pending = append(pending, members[index])
            }

            continue
        }

        pending = append(pending, errors.Unwrap(current))
    }

    return "", false
}

const notRegisteredChainLinkLimit = 4096

func (instance *Application) RegisterParameter(
    name string,
    value any,
) {
    instance.registerParameter(name, value, false)
}

/* RegisterSecretParameter declares a parameter holding a credential, rendered redacted in the configuration listing. */
func (instance *Application) RegisterSecretParameter(
    name string,
    value any,
) {
    instance.registerParameter(name, value, true)
}

/* MarkParameterSecret marks a parameter, by its name, as holding a credential; a name still matching nothing at the end of the boot refuses it, and MarkParameterSecretOptional marks one this environment may not define. */
func (instance *Application) MarkParameterSecret(name string) {
    instance.markParameterSecret(name, false)
}

/* MarkParameterSecretOptional marks a parameter as MarkParameterSecret does, and a name that still matches nothing at the end of the boot is dropped without a word: the door for a parameter that exists in some environments only. */
func (instance *Application) MarkParameterSecretOptional(name string) {
    instance.markParameterSecret(name, true)
}

/* MarkParameterPublic exempts a parameter and its environment key from ApplicationConfig.SecretNamePatterns. */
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

/* runs before the configuration resolves, so a retried marking propagates into the templates that read the secret */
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

    /* a duplicate is recorded for the aggregated boot report; the first registration wins until the report ends the boot. Names, not Get, which warns on the name of a loaded environment key */
    if "" != name && true == slices.Contains(instance.configuration.Names(), name) {
        instance.recordBootCollision(bootCollisionKindParameter, name)
        return
    }

    if true == isSecret {
        instance.configuration.RegisterRuntimeSecret(name, value)

        return
    }

    instance.configuration.RegisterRuntime(name, value)
}

/* Configuration exposes the loaded configuration before boot, for the composition root. */
func (instance *Application) Configuration() configcontract.Configuration {
    return instance.configuration
}

/* Environment is the kernel environment of the loaded configuration, the ServiceRegistrar and ScopedServiceRegistrar door a module reads at registration. */
func (instance *Application) Environment() string {
    return instance.configuration.Kernel().Environment()
}

/* ProcessRole is the resolved process role: --role wins over MELODY_PROCESS_ROLE, all by default; melody gates nothing on it. */
func (instance *Application) ProcessRole() string {
    return instance.runtimeFlags.Role()
}

/* Mode is the resolved runtime mode, config.ModeHttp or config.ModeCli; see .documentation/package/APPLICATION.md. */
func (instance *Application) Mode() string {
    return instance.runtimeFlags.Mode()
}

/* Run serves the application once; a second call, or one after HttpHandler, panics. */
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

    /* Run owns the process, so a boot HttpHandler saw refused exits through the record a refused boot writes, where a later Boot panics for its host */
    if nil != instance.bootRefusal {
        defer instance.logOnRecoverAndExit()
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
        /* recorded for the aggregated boot report; the first registration wins until the report ends the boot. Names, not Get, which warns on the name of a loaded environment key */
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

/* liveness is asked of the logger itself, since the container keeps serving built instances after Close */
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

/* runs before the shield, so every failure answers the emergency logger instead of raising */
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

/* under the exit-step shield, so one Close that never returns cannot park the process */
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

/* evaluated before the shield, so a failed read, a panic included, answers the default rather than raising */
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

    /* armed even when a warning's write panics, so a later pair is not queued for good */
    defer func() {
        instance.lateTeardownCollaborators.arm(logger, slices.Contains(ignored, internal.BootWarningNameTeardownCollaboratorFiledAfterBoot))
    }()

    if nil != instance.configuration && false == exception.IsNil(instance.configuration.Kernel()) {
        ignored = instance.configuration.Kernel().BootWarningsIgnored()

        instance.collectBuiltValueWarnings()
        defer instance.armBuiltValueWarningsAfterBoot(logger, ignored)
    }

    for _, bootWarning := range instance.bootWarnings {
        if true == slices.Contains(ignored, bootWarning.Name) {
            continue
        }

        internal.WriteBootWarning(logger, bootWarning)
    }

}

/* judged at boot so the limits surface before the boot-built services are built; Run and HttpHandler judge them again */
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
        if staticErr := static.VerifyConfig(bootseam.NewToken(), instance.httpMiddlewares.staticConfig); nil != staticErr {
            exception.Panic(exception.FromError(staticErr))
        }
    }
}

/* a generated secret differs per process, so a second replica or a restart refuses every csrf token derived before it */
func (instance *Application) collectGeneratedSecretWarning() {
    if false == instance.configuration.Kernel().SecretGenerated() {
        return
    }

    /* only the http process derives csrf tokens from the secret */
    if nil != instance.runtimeFlags && config.ModeCli == instance.runtimeFlags.Mode() {
        return
    }

    instance.bootWarnings = append(instance.bootWarnings, internal.BootWarning{
        Name:    internal.BootWarningNameKernelSecretGenerated,
        Message: "`" + config.SecretKey + "` is unset, so the framework secret is a random value of this process: a second replica or a restart derives other csrf tokens; set it to at least 32 random bytes",
        Context: loggingcontract.Context{"environmentKey": config.SecretKey, "environment": instance.configuration.Kernel().Environment()},
    })
}

/* every built-in parameter has a development default, so such a binary would serve in dev with the debug tooling on */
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

/* MELODY_ENV defaults to dev, so a production process would silently run on the development files with the debug tooling on */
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

/* a later Describe is refused at its door instead of writing under the spec handler's readers */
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
