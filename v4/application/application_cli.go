package application

import (
    "context"
    "fmt"
    "io"
    "os"
    "reflect"
    "sort"
    "strings"
    "time"

    "github.com/precision-soft/melody/v4/cli"
    clicontract "github.com/precision-soft/melody/v4/cli/contract"
    "github.com/precision-soft/melody/v4/cli/output"
    clockcontract "github.com/precision-soft/melody/v4/clock/contract"
    "github.com/precision-soft/melody/v4/config"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/container/runtime"
    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
    "github.com/precision-soft/melody/v4/http"
    httpcontract "github.com/precision-soft/melody/v4/http/contract"
    middlewarepipeline "github.com/precision-soft/melody/v4/http/middleware/pipeline"
    "github.com/precision-soft/melody/v4/internal"
    "github.com/precision-soft/melody/v4/internal/debugcommand"
    kernelcontract "github.com/precision-soft/melody/v4/kernel/contract"
    "github.com/precision-soft/melody/v4/logging"
    loggingcontract "github.com/precision-soft/melody/v4/logging/contract"
    "github.com/precision-soft/melody/v4/messagebus"
    "github.com/precision-soft/melody/v4/openapi"
    "github.com/precision-soft/melody/v4/security"
)

type commandSuggestion struct {
    Name        string
    Description string
}

func (instance *Application) RegisterCliCommand(command clicontract.Command) {
    if true == instance.registrationClosed() {
        exception.Panic(
            exception.NewError(
                "cannot register cli commands after boot",
                nil,
                nil,
            ),
        )
    }

    /* read through the interface: a typed nil passes a plain comparison and reaches command.Name() below */
    if true == exception.IsNil(command) {
        exception.Panic(
            exception.NewError(
                "cli command may not be nil",
                nil,
                nil,
            ),
        )
    }

    /* the name is judged trimmed, the spelling the cli registration dispatches under, so two names differing only in padding cannot both pass */
    commandName := strings.TrimSpace(command.Name())
    if "" == commandName {
        exception.Panic(
            exception.NewError(
                "cli command name may not be empty",
                exceptioncontract.Context{
                    "commandType": reflect.TypeOf(command).String(),
                },
                nil,
            ),
        )
    }

    for _, existingCommand := range instance.cliCommands {
        if commandName == strings.TrimSpace(existingCommand.Name()) {
            /* recorded for the aggregated boot report; the first registration wins until the report ends the boot */
            instance.recordBootCollision(bootCollisionKindCliCommand, commandName)
            return
        }
    }

    instance.cliCommands = append(instance.cliCommands, command)
}

/* bootCli registers the debug commands through RegisterCliCommand, so an application command under a debug name refuses the boot as a duplicate, while the core commands are defaults an application command of the same name replaces. */
func (instance *Application) bootCli() {
    debugCommands := []clicontract.Command{
        &debugcommand.RouterCommand{},
    }

    if config.EnvironmentDevelopment == instance.configuration.Kernel().Environment() || true == instance.applicationConfig.DebugCommandsEnabled {
        debugCommands = append(
            debugCommands,
            debugcommand.NewContainerCommand(instance.kernel.ServiceContainer()),
            &debugcommand.ParameterCommand{},
            debugcommand.NewEventCommand(instance.servingProcessListeners),
            debugcommand.NewMiddlewareCommand(
                func() ([]middlewarepipeline.MiddlewareDescription, *middlewarepipeline.MiddlewareBuildReport, error) {
                    return instance.httpMiddlewares.describe(instance.kernel)
                },
                func() ([]httpcontract.Middleware, error) {
                    return instance.httpMiddlewares.buildForInspection(instance.kernel)
                },
            ),
            &debugcommand.VersionCommand{},
        )
    }

    for _, commandInstance := range debugCommands {
        instance.RegisterCliCommand(commandInstance)
    }

    instance.registerCoreCliCommands()
}

func (instance *Application) registerCoreCliCommands() {
    serviceContainer := instance.kernel.ServiceContainer()

    instance.registerCoreCliCommandIfAbsent(http.NewRouteManifestCommand())

    if true == serviceContainer.Has(openapi.ServiceOpenApiRegistry) {
        instance.registerCoreCliCommandIfAbsent(openapi.NewGenerateCommand())
    }

    hasBus := true == serviceContainer.Has(messagebus.ServiceConsumeBus) || true == serviceContainer.Has(messagebus.ServiceBus)
    if true == serviceContainer.Has(messagebus.ServiceTransports) && true == hasBus {
        registered := instance.registerCoreCliCommandIfAbsent(instance.consumeCommand)
        if false == registered && (MessageBusConfig{}) != instance.applicationConfig.MessageBus {
            instance.bootWarnings = append(instance.bootWarnings, internal.BootWarning{
                Name:    internal.BootWarningNameMessageBusConfigIgnored,
                Message: "the application registers its own consume command, so ApplicationConfig.MessageBus, which only the framework's consume command reads, changes nothing",
                Context: loggingcontract.Context{
                    "commandName": strings.TrimSpace(instance.consumeCommand.Name()),
                    "field":       "ApplicationConfig.MessageBus",
                },
            })
        }
    }
}

/* registerCoreCliCommandIfAbsent answers false when a command the application registered already holds the name, judged trimmed as the cli dispatches it */
func (instance *Application) registerCoreCliCommandIfAbsent(command clicontract.Command) bool {
    commandName := strings.TrimSpace(command.Name())

    for _, existingCommand := range instance.cliCommands {
        if strings.TrimSpace(existingCommand.Name()) == commandName {
            return false
        }
    }

    instance.RegisterCliCommand(command)

    return true
}

/* a console dispatcher names the listeners only the serving process wires, instead of rendering an absence */
func (instance *Application) servingProcessListeners() []debugcommand.DeferredListener {
    if config.ModeHttp == instance.runtimeFlags.Mode() {
        return nil
    }

    deferredNote := "registered only in the http serving process"

    deferredListeners := []debugcommand.DeferredListener{
        {
            EventName:    kernelcontract.EventKernelException,
            Priority:     http.BuiltInExceptionListenerPriority,
            ListenerName: "built-in exception listener",
            Note:         deferredNote,
        },
    }

    if nil == instance.securityConfiguration {
        return deferredListeners
    }

    return append(
        deferredListeners,
        debugcommand.DeferredListener{
            EventName:    kernelcontract.EventKernelRequest,
            Priority:     security.KernelFirewallListenerPriority,
            ListenerName: "security resolution listener",
            Note:         deferredNote,
        },
        debugcommand.DeferredListener{
            EventName:    kernelcontract.EventKernelRequest,
            Priority:     security.KernelAccessControlListenerPriority,
            ListenerName: "security access control listener",
            Note:         deferredNote,
        },
    )
}

/* cliRootConfig is what the tree the application dispatches from is built with: its version, the process's streams and the error line's cause chain depth. */
func (instance *Application) cliRootConfig() cli.RootConfig {
    return cli.RootConfig{
        Version:              instance.applicationConfig.Version,
        Writer:               os.Stdout,
        ErrorWriter:          os.Stderr,
        ErrorCauseChainDepth: instance.applicationConfig.CliErrorCauseChainDepth,
    }
}

func (instance *Application) runCli() error {
    kernelInstance := instance.kernel
    configuration := instance.configuration

    serviceContainer := kernelInstance.ServiceContainer()

    scope := serviceContainer.NewScope()

    /* a last-resort net for a panic between the scope's creation and the action dispatch; a run that reaches the action has its scope closed there */
    defer func() {
        scopeCloseErr := closeRunScope(scope)
        if nil != scopeCloseErr {
            logging.EmergencyLogger().Error("failed to close service container scope", exception.LogContext(scopeCloseErr, exception.LogContextOptions{}))
        }
    }()

    runtimeInstance := runtime.NewRun(instance.ctx, scope)

    /* through the run's scope, before the process logger is installed over it, so a logger first built here reads KindRun */
    logger := logging.LoggerMustFromRuntime(runtimeInstance)

    processId := logging.GenerateProcessId()
    loggerWithProcess := logging.NewProcessLogger(logger, processId, "processId")

    scope.MustOverrideProtectedInstance(logging.ServiceLogger, loggerWithProcess, containercontract.OverrideOptions{})

    /* the console counterpart of the request context the http kernel installs, so a scoped service can resolve the run's identity; the instant comes from the kernel's clock */
    scope.MustOverrideProtectedInstance(ServiceProcessContext, NewProcessContext(processId, kernelInstance.Clock().Now()), containercontract.OverrideOptions{})

    instance.writeBootWarnings(loggerWithProcess)

    loggerWithProcess.Info("starting cli application", nil)

    rootCli := cli.NewRoot(configuration.Cli().Name(), configuration.Cli().Description(), instance.cliRootConfig())

    availableCommands := make([]commandSuggestion, 0, len(instance.cliCommands))

    for _, command := range instance.cliCommands {
        availableCommands = append(
            availableCommands,
            commandSuggestion{
                /* trimmed to the dispatched spelling, which the suggestion gate compares against */
                Name:        strings.TrimSpace(command.Name()),
                Description: command.Description(),
            },
        )

        rootCli.Register(command, runtimeInstance)
    }

    /* the host's arguments are stripped here, os.Args already was in Run */
    dispatchedArguments := os.Args
    if nil != instance.applicationConfig.Arguments {
        dispatchedArguments = stripRuntimeFlags(instance.applicationConfig.Arguments)
    }

    normalizedArguments := rootCli.NormalizeVerbosityArguments(dispatchedArguments)

    suggestCliCommandErr := suggestCliCommand(os.Stderr, normalizedArguments, availableCommands, kernelInstance.Clock())
    if nil != suggestCliCommandErr {
        return suggestCliCommandErr
    }

    return rootCli.Run(instance.ctx, normalizedArguments)
}

/* closeRunScope closes a scope nothing closed yet; over one already closing it answers what that close answered and waits for none, since a panicked command's close may have been abandoned */
func closeRunScope(scope containercontract.Scope) error {
    closeContext := context.Background()

    if closer, isCloser := scope.(interface{ Closed() bool }); true == isCloser && true == closer.Closed() {
        spentContext, cancel := context.WithCancel(closeContext)
        cancel()

        closeContext = spentContext
    }

    return scope.CloseWithContext(closeContext)
}

/* CliSuggestCommandName is the command the envelope of an unknown command's suggestions names */
const CliSuggestCommandName = "cli:suggest"

/* requestedOutputFormat reads the standard --format flag from the arguments the parser never reaches for an unknown command, `--format=json` or `--format json`, one dash or two, up to a `--`; an absent or unsupported value reads as the table */
func requestedOutputFormat(arguments []string) output.Format {
    for index := 0; index < len(arguments); index = index + 1 {
        argument := arguments[index]
        if "--" == argument {
            break
        }

        name := strings.TrimLeft(argument, "-")
        if name == argument {
            continue
        }

        value := ""
        if output.FormatFlagName == name {
            if index+1 < len(arguments) {
                value = arguments[index+1]
            }
        } else if true == strings.HasPrefix(name, output.FormatFlagName+"=") {
            value = strings.TrimPrefix(name, output.FormatFlagName+"=")
        } else {
            continue
        }

        if format := output.Format(strings.TrimSpace(value)); true == output.IsJsonFormat(format) {
            return format
        }

        return output.FormatTable
    }

    return output.FormatTable
}

func suggestCliCommand(
    writer io.Writer,
    arguments []string,
    availableCommands []commandSuggestion,
    clockInstance clockcontract.Clock,
) error {
    if 2 > len(arguments) {
        return nil
    }

    commandName := strings.TrimSpace(arguments[1])
    if "" == commandName {
        return nil
    }

    if true == strings.HasPrefix(commandName, "-") {
        return nil
    }

    lowercaseCommandName := strings.ToLower(commandName)

    if "help" == lowercaseCommandName || "h" == lowercaseCommandName {
        return nil
    }

    for _, availableCommand := range availableCommands {
        if availableCommand.Name == commandName {
            return nil
        }
    }

    startedAt := clockInstance.Now()

    option := output.Options{
        Format:  requestedOutputFormat(arguments[2:]),
        NoColor: true,
        Quiet:   true,
    }

    meta := output.NewMeta(
        CliSuggestCommandName,
        output.MetaConfig{
            Arguments: []string{commandName},
            Options:   option,
            StartedAt: startedAt,
        },
    )

    envelope := output.NewEnvelope(meta)

    matchingCommands := make([]commandSuggestion, 0, len(availableCommands))

    for _, availableCommand := range availableCommands {
        if strings.Contains(strings.ToLower(availableCommand.Name), lowercaseCommandName) {
            matchingCommands = append(matchingCommands, availableCommand)
        }
    }

    sort.Slice(matchingCommands, func(leftIndex int, rightIndex int) bool {
        return matchingCommands[leftIndex].Name < matchingCommands[rightIndex].Name
    })

    builder := output.NewTableBuilder()

    const maxMatchesToPrint = 50

    if 0 == len(matchingCommands) {
        envelope.SetError(
            "cli.commandNotFound",
            "cli command not found",
            output.ErrorConfig{
                Details: map[string]any{
                    "command": commandName,
                },
            },
        )

        builder.AddSummaryLine("MATCHES: 0")

        block := builder.AddBlock(
            "AVAILABLE COMMANDS",
            []string{"command", "description"},
        )

        for _, availableCommand := range availableCommands {
            description := strings.TrimSpace(availableCommand.Description)
            if "" == description {
                description = "-"
            }

            block.AddRow([]string{
                availableCommand.Name,
                description,
            })
        }

        envelope.Table = builder.Build()

        envelope.Meta.DurationMilliseconds = clockInstance.Now().Sub(startedAt).Milliseconds()

        /* a json reader gets the envelope alone */
        if false == output.IsJsonFormat(option.Format) {
            printCliCommandNotFoundHeader(writer, commandName, startedAt)
        }

        _ = output.Render(writer, envelope, option)

        /* returned unmarked so the exit path writes it to the application log; the rendered table lives only on stderr */
        commandNotFoundErr := exception.NewError(
            "cli command not found",
            exceptioncontract.Context{
                "command": commandName,
            },
            nil,
        )

        return exception.NewExitError(2, commandNotFoundErr)
    }

    matchesToPrint := matchingCommands
    if maxMatchesToPrint < len(matchingCommands) {
        matchesToPrint = matchingCommands[:maxMatchesToPrint]
    }

    envelope.SetError(
        "cli.commandNotFound",
        "cli command not found, matches found",
        output.ErrorConfig{
            Details: map[string]any{
                "command":        commandName,
                "matchesTotal":   len(matchingCommands),
                "matchesPrinted": len(matchesToPrint),
            },
        },
    )

    builder.AddSummaryLine(
        fmt.Sprintf(
            "MATCHES: %d total | %d shown",
            len(matchingCommands),
            len(matchesToPrint),
        ),
    )

    block := builder.AddBlock(
        "SUGGESTED COMMANDS",
        []string{"command", "description"},
    )

    for _, match := range matchesToPrint {
        description := strings.TrimSpace(match.Description)
        if "" == description {
            description = "-"
        }

        block.AddRow([]string{
            match.Name,
            description,
        })
    }

    if maxMatchesToPrint < len(matchingCommands) {
        builder.AddSummaryLine(
            fmt.Sprintf(
                "... and %d more",
                len(matchingCommands)-maxMatchesToPrint,
            ),
        )
    }

    envelope.Table = builder.Build()

    envelope.Meta.DurationMilliseconds = clockInstance.Now().Sub(startedAt).Milliseconds()

    /* a json reader gets the envelope alone */
    if false == output.IsJsonFormat(option.Format) {
        printCliCommandNotFoundHeader(writer, commandName, startedAt)
    }

    _ = output.Render(writer, envelope, option)

    /* returned unmarked so the exit path writes it to the application log; the rendered table lives only on stderr */
    matchesFoundErr := exception.NewError(
        "cli command not found, matches found",
        exceptioncontract.Context{
            "command":        commandName,
            "matchesTotal":   len(matchingCommands),
            "matchesPrinted": len(matchesToPrint),
        },
        nil,
    )

    return exception.NewExitError(2, matchesFoundErr)
}

/* the command name comes from argv, escaped so an embedded carriage return or escape sequence cannot repaint the line */
func printCliCommandNotFoundHeader(writer io.Writer, commandName string, startedAt time.Time) {
    const logFiller = "======================================"

    _, _ = fmt.Fprintf(
        writer,
        "%s [command not found] [%s] [%s] %s\n",
        logFiller,
        internal.EscapeDiagnosticText(commandName),
        startedAt.Format(time.DateTime),
        logFiller,
    )
}
