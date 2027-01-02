package application

import (
    "context"
    "io/fs"
    "os"
    "path/filepath"
    "strings"

    applicationcontract "github.com/precision-soft/melody/v4/application/contract"
    "github.com/precision-soft/melody/v4/bound"
    "github.com/precision-soft/melody/v4/cli"
    clicontract "github.com/precision-soft/melody/v4/cli/contract"
    "github.com/precision-soft/melody/v4/clock"
    "github.com/precision-soft/melody/v4/config"
    configcontract "github.com/precision-soft/melody/v4/config/contract"
    "github.com/precision-soft/melody/v4/container"
    "github.com/precision-soft/melody/v4/event"
    eventcontract "github.com/precision-soft/melody/v4/event/contract"
    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
    "github.com/precision-soft/melody/v4/http"
    "github.com/precision-soft/melody/v4/http/middleware"
    "github.com/precision-soft/melody/v4/http/static"
    "github.com/precision-soft/melody/v4/internal"
    "github.com/precision-soft/melody/v4/internal/kernelseam"
    "github.com/precision-soft/melody/v4/kernel"
    "github.com/precision-soft/melody/v4/logging"
    loggingcontract "github.com/precision-soft/melody/v4/logging/contract"
    "github.com/precision-soft/melody/v4/messagebus"
    serializercontract "github.com/precision-soft/melody/v4/serializer/contract"
)

/* ApplicationConfig is what an application is built from; see .documentation/package/APPLICATION.md. */
type ApplicationConfig struct {
    /* Version is the application's own version; empty is undeclared, <unknown> in a table and --version, "" in json. */
    Version string
    /* EnvironmentFiles is the embedded filesystem the .env artifacts are read from under melody_env_embedded. */
    EnvironmentFiles fs.FS
    /* EnvironmentMaxLineBytes bounds one .env line, handed to config.EnvironmentSourceConfig.MaxLineBytes: 1 MiB when left out, at least 1, unlimited refused, refused naming this field. */
    EnvironmentMaxLineBytes bound.Count
    /* PublicFiles is the embedded filesystem the file server serves under melody_static_embedded. */
    PublicFiles fs.FS
    /* HttpPublicUrl is the public base an absolute url is generated behind, the default of MELODY_HTTP_PUBLIC_URL. */
    HttpPublicUrl string
    /* HttpServer is the http server Run listens with; the zero value is the framework's. */
    HttpServer HttpServerConfig
    /* HttpKernel is what the http kernel is built with, its one source; see .documentation/package/APPLICATION.md. */
    HttpKernel http.KernelConfig
    /* TeardownTimeout budgets the whole ordered teardown of a clean stop: at least 1ms, unlimited admitted for a supervisor that grants no deadline. */
    TeardownTimeout bound.Duration
    /* ScopeTeardownTimeout bounds the close of a request's, a command's, a message's and a cron run's scope: 3s when left out, at least 1ms, unlimited admitted for no term. */
    ScopeTeardownTimeout bound.Duration

    /* Namespace is the application namespace, the default of MELODY_NAMESPACE, melody when left out. */
    Namespace string

    /* WeakSecretAdmitted boots outside development with MELODY_SECRET unset, a random value per process then, or under 32 bytes, which the boot refuses otherwise; see .documentation/package/CONFIG.md. */
    WeakSecretAdmitted bool

    /* SupportedFormatVersions is the format versions of the framework's payloads it reads back; see .documentation/package/APPLICATION.md. */
    SupportedFormatVersions []serializercontract.FormatVersion

    /* ContainerCreationWaiters bounds the resolutions that may wait on one in-flight creation: 1,024 when left out, at least 1, unlimited admitted. */
    ContainerCreationWaiters bound.Count
    /* ContainerTeardownSequential closes the container's services one after the other instead of in waves. */
    ContainerTeardownSequential bool
    /* ContainerTeardownWalk bounds the walk that infers the container's teardown edges. */
    ContainerTeardownWalk container.TeardownWalkConfig
    /* ContainerCloseFailureStackBytes bounds what one failed close contributes to the teardown error, handed to ContainerConfig.CloseFailureStackBytes: 2,048 when left out, at least 4, unlimited admitted. */
    ContainerCloseFailureStackBytes bound.Count

    /* CliErrorCauseChainDepth bounds the causes a failed command's [error] line carries, handed to cli.RootConfig.ErrorCauseChainDepth: 8 when left out, at least 0, unlimited refused, refused naming the RootConfig field. */
    CliErrorCauseChainDepth bound.Count

    /* EnvironmentKeys are the .env keys the application owns, outside the MELODY_ namespace; see .documentation/package/CONFIG.md. */
    EnvironmentKeys []configcontract.EnvironmentKey

    /* SecretNamePatterns mark as a credential every parameter and environment key whose name one of them matches; see .documentation/package/CONFIG.md. */
    SecretNamePatterns []string

    /* Events is what the application declares on the framework's own events, by event name. */
    Events map[string]eventcontract.EventConfig

    /* DebugCommandsEnabled registers the debug:* commands beyond debug:router in every environment. */
    DebugCommandsEnabled bool

    /* AccessLog is the request completed record the kernel.terminate listener writes for every request; the zero value writes it with every request-supplied field cut at 512 bytes, Disabled registers no listener. */
    AccessLog http.AccessLogConfig

    /* SecurityHeaders is the security headers every response carries, through a middleware outside the static file server and a kernel.response listener; the zero value sends the defaults, Disabled none. */
    SecurityHeaders middleware.SecurityHeadersConfig

    /* StaticRange is how the built-in file server answers a Range header, its static.Config.Range; the zero value honours it, Disabled ignores it and sends no Accept-Ranges. */
    StaticRange static.RangeConfig

    /* StaticPrecompressed is which precompressed siblings the built-in file server serves, its static.Config.Precompressed; the zero value serves <file>.br and <file>.gz, Disabled none. */
    StaticPrecompressed static.PrecompressedConfig

    /* StaticCompressedCache is the built-in file server's on-disk gzip cache, off by default; see .documentation/package/APPLICATION.md. */
    StaticCompressedCache static.CompressedCacheConfig

    /* MessageBus is what the framework hands the melody:messagebus:consume command it registers. */
    MessageBus MessageBusConfig

    /* RuntimeFlags is the mode and the role the process runs as, read from Arguments when nil. */
    RuntimeFlags *RuntimeFlags

    /* Arguments are the process arguments a cli run dispatches, os.Args when nil. */
    Arguments []string

    /* ParameterOverrides rewrites, by parameter name, the template of a kernel or module parameter; see .documentation/package/CONFIG.md. */
    ParameterOverrides map[string]string
}

/* HttpServerConfig is the http server Run listens with. Each field is the application's default of the key named beside it, which wins when a deployment sets it; a value outside its rule refuses NewApplication naming the field. */
type HttpServerConfig struct {
    /* ReadTimeout bounds reading one whole request, headers and body, the default of MELODY_HTTP_READ_TIMEOUT: 15s when left out, at least 1ms, unlimited refused. */
    ReadTimeout bound.Duration
    /* ReadHeaderTimeout bounds reading the request headers, the default of MELODY_HTTP_READ_HEADER_TIMEOUT: 5s when left out, at least 1ms, unlimited refused. */
    ReadHeaderTimeout bound.Duration
    /* WriteTimeout bounds writing one response, armed from the request line, the default of MELODY_HTTP_WRITE_TIMEOUT: 30s when left out, at least 1ms, unlimited refused. */
    WriteTimeout bound.Duration
    /* IdleTimeout bounds a keep-alive connection waiting for its next request, the default of MELODY_HTTP_IDLE_TIMEOUT: 60s when left out, at least 1ms, unlimited refused. */
    IdleTimeout bound.Duration
    /* MaxHeaderBytes caps the request line and headers, the default of MELODY_HTTP_MAX_HEADER_BYTES: 1 MiB when left out, at least 4 KiB, unlimited refused. */
    MaxHeaderBytes bound.Count
    /* ShutdownTimeout is how long a stopping http server waits for the requests it admitted, the default of MELODY_HTTP_SHUTDOWN_TIMEOUT: 5s when left out, at least 1ms, unlimited refused. */
    ShutdownTimeout bound.Duration
}

/* MessageBusConfig is the message bus configuration the application owns; the zero value is the framework's. */
type MessageBusConfig struct {
    /* Retry is the retry policy of the consume command the framework registers, its one source; a field outside its rule refuses NewApplication by name. */
    Retry messagebus.RetryPolicy
    /* ShutdownTimeout is how long an in-flight handler of the framework's consume command and its ack may run after the stop signal; 30s when left out, at least 1ms, unlimited refused. */
    ShutdownTimeout bound.Duration
}

func NewApplication(
    ctx context.Context,
    applicationConfig ApplicationConfig,
) *Application {
    /* nothing above NewApplication can log or answer the failure, so it takes the exit itself */
    defer func() {
        logging.LogOnRecoverAndExit(logging.EmergencyLogger(), recover(), 1, logging.ExitOptions{})
    }()

    return constructApplication(ctx, applicationConfig)
}

/* BuildApplication builds what NewApplication does and answers a refused configuration as an error, for a process that hosts several applications and must outlive one it cannot build. The application's modules are registered on what it answers, and a refusal of theirs still panics. */
func BuildApplication(ctx context.Context, applicationConfig ApplicationConfig) (application *Application, buildErr error) {
    defer func() {
        recovered := recover()
        if nil == recovered {
            return
        }

        /* a panic that is not an error carries no cause, so its value is kept in the context */
        var errorContext exceptioncontract.Context
        cause := exception.PanicCause(recovered)
        if nil == cause {
            errorContext = exceptioncontract.Context{"panicValue": internal.DescribeRecoveredValue(recovered)}
        }

        application = nil
        buildErr = exception.NewError("the application could not be built", errorContext, cause)
    }()

    return constructApplication(ctx, applicationConfig), nil
}

func constructApplication(ctx context.Context, applicationConfig ApplicationConfig) *Application {
    if nil == ctx {
        ctx = context.Background()
    }

    embeddedEnvironmentFiles := applicationConfig.EnvironmentFiles
    embeddedPublicFiles := applicationConfig.PublicFiles

    projectDirectory, projectDirectoryErr := computeProjectDirectory()
    if nil != projectDirectoryErr {
        exception.Panic(exception.NewError("failed to compute project directory", nil, projectDirectoryErr))
    }

    environmentMaxLineBytesRule := config.EnvironmentSourceMaxLineBytesRule()
    environmentMaxLineBytesRule.Name = "ApplicationConfig.EnvironmentMaxLineBytes"
    if _, environmentMaxLineBytesErr := bound.Resolve(applicationConfig.EnvironmentMaxLineBytes, environmentMaxLineBytesRule); nil != environmentMaxLineBytesErr {
        exception.Panic(exception.FromError(environmentMaxLineBytesErr))
    }

    environmentSource := newEnvironmentSource(
        projectDirectory,
        embeddedEnvironmentFiles,
        applicationConfig.EnvironmentMaxLineBytes,
    )

    environment, newEnvironmentErr := config.NewEnvironment(ctx, environmentSource)
    if nil != newEnvironmentErr {
        exception.Panic(
            exception.NewError("failed to create environment", nil, newEnvironmentErr),
        )
    }

    configuration, newConfigurationErr := config.NewConfiguration(environment, projectDirectory, config.ConfigurationConfig{EnvironmentKeys: applicationConfig.EnvironmentKeys, ParameterOverrides: applicationConfig.ParameterOverrides, HttpPublicUrl: applicationConfig.HttpPublicUrl, Namespace: applicationConfig.Namespace, SupportedFormatVersions: applicationConfig.SupportedFormatVersions, SecretNamePatterns: applicationConfig.SecretNamePatterns, WeakSecretAdmitted: applicationConfig.WeakSecretAdmitted})
    if nil != newConfigurationErr {
        /* the wrap names construction, not resolution: NewConfiguration also fails on validation and on building its views, and a resolve failure already carries its own message */
        exception.Panic(
            exception.NewError("could not initialize the configuration", nil, newConfigurationErr),
        )
    }

    if _, serverLimitsErr := resolveHttpServerLimits(configuration, applicationConfig); nil != serverLimitsErr {
        exception.Panic(exception.NewError("the http server limits are refused", nil, serverLimitsErr))
    }

    if _, httpShutdownTimeoutErr := resolveHttpShutdownTimeout(configuration, applicationConfig); nil != httpShutdownTimeoutErr {
        exception.Panic(exception.NewError("the http shutdown timeout is refused", nil, httpShutdownTimeoutErr))
    }

    if _, teardownTimeoutErr := resolveTeardownTimeout(configuration, applicationConfig); nil != teardownTimeoutErr {
        exception.Panic(exception.NewError("the teardown timeout is refused", nil, teardownTimeoutErr))
    }

    scopeTeardownTimeout, scopeTeardownTimeoutErr := resolveScopeTeardownTimeout(configuration, applicationConfig)
    if nil != scopeTeardownTimeoutErr {
        exception.Panic(exception.NewError("the scope teardown timeout is refused", nil, scopeTeardownTimeoutErr))
    }

    /* the tree is built at the cli run, so its depth is refused here, with the application's other configuration errors */
    if _, cliErrorCauseChainDepthErr := bound.Resolve(applicationConfig.CliErrorCauseChainDepth, cli.ErrorCauseChainDepthRule()); nil != cliErrorCauseChainDepthErr {
        exception.Panic(exception.FromError(cliErrorCauseChainDepthErr))
    }

    /* the listener registers at the end of Boot, so its cut is refused here, with the application's other configuration errors */
    if _, accessLogMaxFieldBytesErr := bound.Resolve(applicationConfig.AccessLog.MaxFieldBytes, http.AccessLogMaxFieldBytesRule()); nil != accessLogMaxFieldBytesErr {
        exception.Panic(exception.FromError(accessLogMaxFieldBytesErr))
    }

    containerCreationWaiters, containerCreationWaitersErr := resolveContainerCreationWaiters(configuration, applicationConfig)
    if nil != containerCreationWaitersErr {
        exception.Panic(exception.NewError("the container creation waiters are refused", nil, containerCreationWaitersErr))
    }

    unavailableRetryAfter, unavailableRetryAfterErr := resolveUnavailableRetryAfter(configuration, applicationConfig)
    if nil != unavailableRetryAfterErr {
        exception.Panic(exception.NewError("the unavailable retry after is refused", nil, unavailableRetryAfterErr))
    }

    forwardedHeadersPolicy, forwardedHeadersPolicyErr := resolveForwardedHeadersPolicy(configuration, applicationConfig)
    if nil != forwardedHeadersPolicyErr {
        exception.Panic(exception.FromError(forwardedHeadersPolicyErr))
    }

    if 0 != len(applicationConfig.HttpKernel.Middlewares) {
        exception.Panic(
            exception.NewError(
                "the application's http middlewares are registered through RegisterHttpMiddlewares",
                exceptioncontract.Context{
                    "field": "ApplicationConfig.HttpKernel.Middlewares",
                    "count": len(applicationConfig.HttpKernel.Middlewares),
                },
                nil,
            ),
        )
    }

    /* the key a deployment set wins over the field, so the kernel is built once with the value it serves */
    httpKernelConfig := applicationConfig.HttpKernel
    httpKernelConfig.UnavailableRetryAfter = bound.Of(unavailableRetryAfter)
    httpKernelConfig.SessionPolicy.EmptyOnOutage = resolveSessionEmptyOnOutage(configuration, applicationConfig)
    httpKernelConfig.SessionCookiePolicy.Secure = resolveSessionCookieSecure(configuration, applicationConfig)
    httpKernelConfig.SessionCookiePolicy.Domain = resolveSessionCookieDomain(configuration, applicationConfig)
    httpKernelConfig.ForwardedHeadersPolicy = forwardedHeadersPolicy

    routeRegistry := http.NewRouteRegistry()
    httpRouter := http.NewRouterWithRouteRegistry(routeRegistry)

    clockInstance := clock.NewSystemClock()

    /* declared before the kernel holds the dispatcher, so nothing can declare a framework event ahead of the framework */
    eventDispatcher := event.NewEventDispatcher(event.EventDispatcherConfig{Clock: clockInstance})
    if eventsErr := declareFrameworkEvents(eventDispatcher, applicationConfig.Events); nil != eventsErr {
        exception.Panic(exception.NewError("the events are refused", nil, eventsErr))
    }

    kernelInstance := kernel.NewKernel(
        kernelseam.NewToken(),
        configuration,
        container.NewContainer(container.ContainerConfig{
            ScopeTeardownTimeout:   scopeTeardownTimeout.Limit(),
            CreationWaiters:        containerCreationWaiters.Limit(),
            TeardownSequential:     resolveContainerTeardownSequential(configuration, applicationConfig),
            TeardownWalk:           applicationConfig.ContainerTeardownWalk,
            CloseFailureStackBytes: applicationConfig.ContainerCloseFailureStackBytes,
        }),
        httpRouter,
        eventDispatcher,
        clockInstance,
    )

    httpKernel := http.NewKernel(httpRouter, httpKernelConfig)

    runtimeFlags := applicationConfig.RuntimeFlags
    if nil == runtimeFlags {
        runtimeFlags = parseRuntimeFlagsFromArguments(applicationArguments(applicationConfig), RuntimeFlagsConfig{Mode: configuration.Kernel().DefaultMode(), Role: configuration.Kernel().ProcessRole()})
    } else if runtimeFlagsErr := validateRuntimeFlags(runtimeFlags, "ApplicationConfig.RuntimeFlags"); nil != runtimeFlagsErr {
        exception.Panic(exception.FromError(runtimeFlagsErr))
    }

    refuseAnUnservablePublicDirectory(configuration, runtimeFlags.Mode())

    httpMiddleware := newHttpMiddlewareRegistry(
        withStaticServingDoors(
            newStaticFileServerConfig(embeddedPublicFiles, configuration),
            applicationConfig,
            configuration.Kernel().ProjectDirectory(),
        ),
    )
    /* built when disabled too, so a malformed value is refused although nothing is sent */
    securityHeaders := middleware.NewSecurityHeaders(applicationConfig.SecurityHeaders)
    if false == applicationConfig.SecurityHeaders.Disabled {
        httpMiddleware.securityHeaders = securityHeaders
    }

    /* built here, so a retry policy outside its rule refuses the application before anything boots */
    consumeCommand := messagebus.NewConsumeCommand(messagebus.ConsumeCommandConfig{Retry: applicationConfig.MessageBus.Retry, ShutdownTimeout: applicationConfig.MessageBus.ShutdownTimeout})

    application := &Application{
        consumeCommand:       consumeCommand,
        ctx:                  ctx,
        applicationConfig:    applicationConfig,
        configuration:        configuration,
        runtimeFlags:         runtimeFlags,
        kernel:               kernelInstance,
        httpKernel:           httpKernel,
        embeddedPublicFiles:  embeddedPublicFiles,
        modules:              make([]applicationcontract.Module, 0),
        cliCommands:          make([]clicontract.Command, 0),
        httpRouteRegistrars:  make([]routeRegistrar, 0),
        httpMiddlewares:      httpMiddleware,
        routeRegistry:        routeRegistry,
        moduleConfigurations: make(map[string]any),
    }

    if false == environmentFilesEmbedded && false == exception.IsNil(embeddedEnvironmentFiles) {
        application.bootWarnings = append(application.bootWarnings, internal.BootWarning{
            Name:    internal.BootWarningNameEnvironmentFilesIgnored,
            Message: "ApplicationConfig.EnvironmentFiles is set in a binary built without the melody_env_embedded tag, so it is ignored: the .env files are read from the project directory",
            Context: loggingcontract.Context{
                "field":            "ApplicationConfig.EnvironmentFiles",
                "buildTag":         "melody_env_embedded",
                "projectDirectory": projectDirectory,
            },
        })
    }

    return application
}

func computeProjectDirectory() (string, error) {
    executablePath, executableErr := os.Executable()
    if nil != executableErr {
        return "",
            exception.NewError(
                "failed to get executable path",
                nil,
                executableErr,
            )
    }

    executablePath, resolveErr := resolveExecutablePath(executablePath)
    if nil != resolveErr {
        return "", resolveErr
    }

    executableDirectory := filepath.Dir(executablePath)

    if true == isGoRunExecutableDirectory(executableDirectory) {
        workingDirectory, getwdErr := os.Getwd()
        if nil != getwdErr {
            return "",
                exception.NewError(
                    "failed to get working directory",
                    nil,
                    getwdErr,
                )
        }

        if true == workingDirectoryHasEnvironmentFile(workingDirectory) {
            absoluteWorkingDirectory, filepathAbsErr := filepath.Abs(workingDirectory)
            if nil != filepathAbsErr {
                return "",
                    exception.NewError(
                        "failed to determine absolute working directory",
                        exceptioncontract.Context{
                            "workingDirectory": workingDirectory,
                        },
                        filepathAbsErr,
                    )
            }

            return absoluteWorkingDirectory, nil
        }

        projectDirectory, findProjectRootStartingFromErr := findProjectRootStartingFrom(workingDirectory)
        if nil == findProjectRootStartingFromErr {
            return projectDirectory, nil
        }

        absoluteWorkingDirectory, filepathAbsErr := filepath.Abs(workingDirectory)
        if nil != filepathAbsErr {
            return "",
                exception.NewError(
                    "failed to determine absolute working directory",
                    exceptioncontract.Context{
                        "workingDirectory": workingDirectory,
                    },
                    filepathAbsErr,
                )
        }

        return absoluteWorkingDirectory, nil
    }

    absoluteExecutableDirectory, filepathAbsErr := filepath.Abs(executableDirectory)
    if nil != filepathAbsErr {
        return "",
            exception.NewError(
                "failed to determine absolute executable directory",
                exceptioncontract.Context{
                    "executableDirectory": executableDirectory,
                },
                filepathAbsErr,
            )
    }

    return absoluteExecutableDirectory, nil
}

/* go run keeps the binary it linked at <GOCACHE>/<hh>/<hash>-d, and GOCACHE may have any name */
func isGoRunCacheEntry(executableDirectory string) bool {
    hash, isDirectoryEntry := strings.CutSuffix(filepath.Base(executableDirectory), "-d")
    if false == isDirectoryEntry || 64 != len(hash) || "" != strings.Trim(hash, "0123456789abcdef") {
        return false
    }

    return hash[:2] == filepath.Base(filepath.Dir(executableDirectory))
}

/* digits only, so /opt/go-builder/bin is not a go-build directory */
func isGoRunExecutableDirectory(executableDirectory string) bool {
    if true == isGoRunCacheEntry(executableDirectory) {
        return true
    }

    for _, segment := range strings.Split(executableDirectory, string(filepath.Separator)) {
        if false == strings.HasPrefix(segment, "go-build") {
            continue
        }

        suffix := segment[len("go-build"):]

        isNumericSuffix := true
        for _, character := range suffix {
            if character < '0' || character > '9' {
                isNumericSuffix = false
                break
            }
        }

        if true == isNumericSuffix {
            return true
        }
    }

    return false
}

func workingDirectoryHasEnvironmentFile(directoryPath string) bool {
    candidates := []string{
        ".env",
        ".env.local",
        ".env." + config.EnvironmentDevelopment,
        ".env." + config.EnvironmentDevelopment + ".local",
    }

    for _, candidate := range candidates {
        fileInfo, statErr := os.Stat(filepath.Join(directoryPath, candidate))
        if nil == statErr {
            if false == fileInfo.IsDir() {
                return true
            }

            continue
        }

        if false == os.IsNotExist(statErr) {
            return true
        }
    }

    return false
}

func findProjectRootStartingFrom(startDirectory string) (string, error) {
    currentDirectory := startDirectory

    for {
        goModPath := filepath.Join(currentDirectory, "go.mod")
        fileInfo, statErr := os.Stat(goModPath)
        if nil == statErr && false == fileInfo.IsDir() {
            return currentDirectory, nil
        }

        parentDirectory := filepath.Dir(currentDirectory)
        if currentDirectory == parentDirectory {
            break
        }

        currentDirectory = parentDirectory
    }

    return "",
        exception.NewError(
            "could not locate project root starting from directory",
            exceptioncontract.Context{
                "startDirectory":       startDirectory,
                "lastCheckedDirectory": currentDirectory,
            },
            nil,
        )
}

/* resolveExecutablePath follows the symlinks of the executable's path; the refusal carries the path handed in, since the resolved one is empty on a failure. */
func resolveExecutablePath(executablePath string) (string, error) {
    resolvedExecutablePath, evalSymlinksErr := filepath.EvalSymlinks(executablePath)
    if nil != evalSymlinksErr {
        return "",
            exception.NewError(
                "failed to resolve executable path",
                exceptioncontract.Context{
                    "executablePath": executablePath,
                },
                evalSymlinksErr,
            )
    }

    return resolvedExecutablePath, nil
}
