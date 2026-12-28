package cli

import (
    "context"
    "errors"
    "fmt"
    "io"
    "os"
    "sort"
    "strings"
    "time"

    clicontract "github.com/precision-soft/melody/v4/cli/contract"
    "github.com/precision-soft/melody/v4/cli/output"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/exception"
    "github.com/precision-soft/melody/v4/internal"
    urfavecli "github.com/urfave/cli/v3"
)

/* NewCommandContext builds the root command an application registers its commands on. The engine's exit handler is replaced with an inert one: its default calls os.Exit on any error a command returns, and melody owns the process exit. */
func NewCommandContext(applicationName string, applicationDescription string) *clicontract.CommandContext {
    commandContext := &clicontract.CommandContext{
        Name:           applicationName,
        Usage:          applicationDescription,
        ExitErrHandler: inertExitHandler,
    }

    return commandContext
}

/* Register appends a command to a root command with the root's streams, so a stream set on the root afterwards does not reach the command; a nil, repeated or empty-alias flag, or a default its validator refuses under ValidateDefaults, is refused. */
func Register(commandContext *clicontract.CommandContext, command clicontract.Command, runtimeInstance containercontract.Runtime) {
    if nil == commandContext {
        exception.Panic(
            exception.NewError("root cli command may not be nil", nil, nil),
        )
    }

    registerCommand(commandContext, command, runtimeInstance)
}

/* registerCommand is the registration Register and Root.Register share: the command is refused when nil, unnamed or named like one already registered, and its flags as prepareCommandFlags refuses them. */
func registerCommand(rootCommand *clicontract.CommandContext, command clicontract.Command, runtimeInstance containercontract.Runtime) {
    if true == exception.IsNil(command) {
        exception.Panic(
            exception.NewError("cli command may not be nil", nil, nil),
        )
    }

    if true == exception.IsNil(runtimeInstance) {
        exception.Panic(
            exception.NewError("runtime instance may not be nil in cli register", nil, nil),
        )
    }

    copied := command

    commandName := copied.Name()
    normalizedCommandName := strings.TrimSpace(commandName)

    if "" == normalizedCommandName {
        exception.Panic(
            exception.NewError(
                "cli command name may not be empty",
                map[string]any{
                    "commandName": commandName,
                },
                nil,
            ),
        )
    }

    /* a caller may append to the root's command list directly, so an entry may be nil */
    for _, existing := range rootCommand.Commands {
        if nil == existing {
            continue
        }

        if normalizedCommandName == strings.TrimSpace(existing.Name) {
            exception.Panic(
                exception.NewError(
                    "cli command name already registered",
                    map[string]any{
                        "commandName": normalizedCommandName,
                    },
                    nil,
                ),
            )
        }
    }

    flags := prepareCommandFlags(copied.Flags())

    rootCommand.Commands = append(
        rootCommand.Commands,
        &clicontract.CommandContext{
            Name:  normalizedCommandName,
            Usage: copied.Description(),
            Flags: flags,
            /* a positional "help" or "h" is the command's own argument, the --help flag still prints the usage */
            HideHelpCommand: true,
            Writer:          resolvedWriter(rootCommand.Writer),
            ErrWriter:       resolvedWriter(rootCommand.ErrWriter),
            Action: func(ctx context.Context, actionCommand *clicontract.CommandContext) error {
                return runCommandAction(actionCommand, copied, runtimeInstance, normalizedCommandName)
            },
        },
    )
}

/* runCommandAction is the action of every registered command: the banner framing it, the command itself, and the close of the scope it ran in, the three failures folded into the one error the tree answers. */
func runCommandAction(
    commandContext *clicontract.CommandContext,
    command clicontract.Command,
    runtimeInstance containercontract.Runtime,
    commandName string,
) error {
    /* the engine defaults the stream to standard output on every command it runs, so the guard is for an action invoked by hand on a context never run */
    var writer io.Writer = io.Discard
    if false == exception.IsNil(commandContext.Writer) {
        writer = commandContext.Writer
    }

    /* in json mode the output stream carries one document, so there is no banner */
    /* only the three choices the banner reads are taken: a command's own --limit, --offset or --table-width is its business, never refused here under the output rules */
    parsedOption := output.ParseOptionsFromCommand(commandContext)
    resolvedOption, normalizeOptionErr := output.NormalizeOptions(
        output.Options{
            Format:  parsedOption.Format,
            NoColor: parsedOption.NoColor,
            Quiet:   parsedOption.Quiet,
        },
    )
    if nil != normalizeOptionErr {
        return normalizeOptionErr
    }

    if true == output.IsJsonFormat(resolvedOption.Format) {
        writer = io.Discard
    }

    startedAt := time.Now()
    const logFiller = "======================================"

    /* the banner is decoration, which quiet governs: StandardFlags defaults it to true, DebugFlags to false, and a command declaring neither reads false */
    quiet := resolvedOption.Quiet

    banner := commandBanner{writer: writer, noColor: resolvedOption.NoColor}

    if false == quiet {
        banner.printFullLine()

        banner.printStatusLine(
            AnsiBackgroundGreen,
            fmt.Sprintf(
                "%s [%s] [started] [%s] %s",
                logFiller,
                commandName,
                startedAt.Format(time.DateTime),
                logFiller,
            ),
        )

        banner.printFullLine()
    }

    var commandErr error

    defer func() {
        if true == quiet {
            return
        }

        finishedAt := time.Now()
        duration := finishedAt.Sub(startedAt)

        durationSecondsString := fmt.Sprintf("%.3fs", duration.Seconds())

        banner.printFullLine()

        verdict := "[success]"
        failed := nil != commandErr
        if true == failed {
            verdict = "[failed]"
        }

        banner.printLine(
            AnsiBackgroundGreen,
            fmt.Sprintf("%s [%s] [finished] ", logFiller, commandName),
            verdict,
            failed,
            fmt.Sprintf(" [%s] [duration=%s] %s", finishedAt.Format(time.DateTime), durationSecondsString, logFiller),
        )

        banner.printFullLine()
    }()

    /* the panic is re-raised unchanged so an *exception.ExitError keeps its code */
    defer func() {
        recoveredValue := recover()
        if nil == recoveredValue {
            return
        }

        commandErr = exception.NewError(
            "cli command panicked",
            map[string]any{
                "commandName": commandName,
            },
            nil,
        )

        closeScopeOfPanickedCommand(commandContext, runtimeInstance, resolvedOption.NoColor)

        panic(recoveredValue)
    }()

    /* a concrete typed nil pointer is a non-nil interface */
    runErr := normalizeCliError(command.Run(runtimeInstance, commandContext))

    closeErrorByName := map[string]error{}

    /* the recover handler resolves the final record's logger through the container, so it closes it */
    scopeCloseErr := normalizeCliError(runtimeInstance.Scope().CloseWithContext(context.Background()))
    if nil != scopeCloseErr {
        closeErrorByName["scope"] = scopeCloseErr
    }

    aggregatedErr := aggregateCliErrors(runErr, closeErrorByName)
    if nil != aggregatedErr {
        commandErr = aggregatedErr
        /* for a failing command this line is its one answer on the terminal, so quiet does not silence it */
        errorBanner := commandBanner{writer: commandErrorWriter(commandContext), noColor: resolvedOption.NoColor}
        causeChainDepth := errorLineCauseChainDepth(commandContext)
        causeChain, _ := exception.LogContext(aggregatedErr, exception.LogContextOptions{CauseChainDepth: 2 * causeChainDepth})["causeChain"].([]string)
        /* the first link is redacted before its cut, which could split a credential from its "@" */
        firstLink := internal.BoundDiagnosticText(internal.EscapeDiagnosticText(internal.RedactUrlUserInfoInText(aggregatedErr.Error())))
        errorBanner.printStatusLine(AnsiBackgroundRed, internal.AppendCauseChain("[error] "+firstLink, causeChain, causeChainDepth))
        return aggregatedErr
    }

    return nil
}

/* the close of a panicked command's scope is bounded, below the ten seconds a supervisor gives a stopped process, since a service that never returns would hold back the exit code and the record of the panic */
var panickedScopeCloseTimeout = 5 * time.Second

/* panickedScopeCloseGrace lets a close that honours its context answer for itself */
const panickedScopeCloseGrace = 100 * time.Millisecond

/* closeScopeOfPanickedCommand closes the scope as a failed command's is closed; the panic stays the verdict, so a close that fails is named on the error stream alone */
func closeScopeOfPanickedCommand(commandContext *clicontract.CommandContext, runtimeInstance containercontract.Runtime, noColor bool) {
    closeContext, cancel := context.WithTimeout(context.Background(), panickedScopeCloseTimeout)
    defer cancel()

    closed := make(chan error, 1)
    go func() {
        var closeErr error

        defer func() {
            if recoveredValue := recover(); nil != recoveredValue {
                closeErr = exception.NewError("scope close panicked", map[string]any{"recoveredType": fmt.Sprintf("%T", recoveredValue)}, exception.PanicCause(recoveredValue))
            }

            closed <- closeErr
        }()

        closeErr = normalizeCliError(runtimeInstance.Scope().CloseWithContext(closeContext))
    }()

    var closeErr error
    select {
    case closeErr = <-closed:
    case <-time.After(panickedScopeCloseTimeout + panickedScopeCloseGrace):
        closeErr = exception.NewError("the scope close did not return within "+panickedScopeCloseTimeout.String()+" and is abandoned", nil, nil)
    }

    if nil == closeErr {
        return
    }

    errorBanner := commandBanner{writer: commandErrorWriter(commandContext), noColor: noColor}
    errorBanner.printStatusLine(AnsiBackgroundRed, "[error] "+internal.BoundDiagnosticText(internal.EscapeDiagnosticText(internal.RedactUrlUserInfoInText("the scope of the panicked command failed to close: "+closeErr.Error()))))
}

/* errorLineCauseChainDepth answers the causes a failed command's [error] line carries: what NewRoot resolved, the rule's default on a tree NewRoot did not build */
func errorLineCauseChainDepth(commandContext *clicontract.CommandContext) int {
    if nil != commandContext {
        if depth, isDepth := commandContext.Root().Metadata[MetadataErrorCauseChainDepth].(int); true == isDepth {
            return depth
        }
    }

    return rootErrorCauseChainDepthRule.Default
}

/* commandBanner prints the frame a registered command runs inside, on the stream its output goes to; under --no-color it carries no escape codes. */
type commandBanner struct {
    writer  io.Writer
    noColor bool
}

func (instance commandBanner) printFullLine() {
    if true == instance.noColor {
        return
    }

    _, _ = fmt.Fprintf(
        instance.writer,
        "%s%s%s\n",
        AnsiBackgroundGreen,
        AnsiEraseLine,
        AnsiReset,
    )
}

func (instance commandBanner) printStatusLine(background string, text string) {
    instance.printLine(background, text, "", false, "")
}

/* the text embeds the command's error, which may echo client-derived values, so it is escaped apart from the verdict's colour */
func (instance commandBanner) printLine(background string, textBeforeVerdict string, verdict string, failed bool, textAfterVerdict string) {
    escapedBefore := internal.EscapeDiagnosticText(textBeforeVerdict)
    escapedAfter := internal.EscapeDiagnosticText(textAfterVerdict)

    if true == instance.noColor {
        _, _ = fmt.Fprintf(instance.writer, "%s%s%s\n", escapedBefore, verdict, escapedAfter)

        return
    }

    colouredVerdict := verdict
    if true == failed {
        colouredVerdict = AnsiRed + verdict + AnsiWhite
    }

    _, _ = fmt.Fprintf(
        instance.writer,
        "%s%s\r%s%s%s%s%s\n",
        background,
        AnsiEraseLine,
        AnsiWhite,
        escapedBefore,
        colouredVerdict,
        escapedAfter,
        AnsiReset,
    )
}

/* the parser resolves a spelling to the first flag declaring it, silently, the engine's own help flag included */
func refuseRepeatedFlagSpellings(flags []clicontract.Flag) {
    declaredBy := map[string]string{}
    if nil != urfavecli.HelpFlag {
        for _, spelling := range urfavecli.HelpFlag.Names() {
            declaredBy[spelling] = urfavecli.HelpFlag.Names()[0]
        }
    }

    for _, flag := range flags {
        if true == exception.IsNil(flag) {
            exception.Panic(
                exception.NewError("cli flag may not be nil", nil, nil),
            )
        }

        spellingList := flag.Names()
        flagName := ""
        if 0 < len(spellingList) {
            flagName = spellingList[0]
        }

        for index, spelling := range spellingList {
            if "" == spelling && 0 < index {
                exception.Panic(
                    exception.NewError("cli flag alias is empty", map[string]any{"flagName": flagName}, nil),
                )
            }

            if firstFlagName, declared := declaredBy[spelling]; true == declared {
                exception.Panic(
                    exception.NewError(
                        "cli flag spelling declared twice",
                        map[string]any{"spelling": spelling, "flagName": flagName, "firstFlagName": firstFlagName},
                        nil,
                    ),
                )
            }

            declaredBy[spelling] = flagName
        }
    }
}

/* inertExitHandler replaces the engine's default, which calls os.Exit on any error a command returns: melody owns the process exit, and its recover handler writes the final record and closes the container before exiting. */
func inertExitHandler(handlerContext context.Context, handlerCommand *clicontract.CommandContext, handlerErr error) {
}

/* the engine replaces only an untyped nil with the process's own stream */
func resolvedWriter(writer io.Writer) io.Writer {
    if true == exception.IsNil(writer) {
        return nil
    }

    return writer
}

func commandErrorWriter(command *clicontract.CommandContext) io.Writer {
    if false == exception.IsNil(command.ErrWriter) {
        return command.ErrWriter
    }

    return os.Stderr
}

/* normalizeCliError reads the error through the interface: a command or a substituted runtime declared with a concrete error type hands back a typed nil in a non-nil interface, which is not a failure. */
func normalizeCliError(err error) error {
    if true == exception.IsNil(err) {
        return nil
    }

    return err
}

func aggregateCliErrors(runErr error, closeErrorByName map[string]error) error {
    if 0 == len(closeErrorByName) {
        return runErr
    }

    keys := make([]string, 0, len(closeErrorByName))
    for key := range closeErrorByName {
        if "" == key {
            continue
        }

        keys = append(keys, key)
    }

    sort.Strings(keys)

    failures := make([]map[string]string, 0, len(keys))
    failureErrors := make([]error, 0, len(keys))
    for _, key := range keys {
        err := closeErrorByName[key]
        if nil == err {
            continue
        }

        failureErrors = append(failureErrors, err)
        failures = append(
            failures,
            map[string]string{
                "name":    key,
                "message": err.Error(),
            },
        )
    }

    if 0 == len(failures) {
        return runErr
    }

    if nil == runErr {
        /* the close failure is the cause, so the [error] line names it, a ChainIs reaches it and its exit code survives */
        shutdownCause := failureErrors[0]
        if 1 < len(failureErrors) {
            shutdownCause = errors.Join(failureErrors...)
        }

        shutdownErr := exception.NewError(
            "failed to shutdown cli",
            map[string]any{
                "failures": failures,
            },
            shutdownCause,
        )

        if exitError, isExit := internal.ExitErrorInChain(shutdownCause); true == isExit {
            return exception.NewExitError(exitError.ExitCode(), shutdownErr)
        }

        return shutdownErr
    }

    aggregatedErr := exception.NewError(
        "cli command failed with shutdown errors",
        map[string]any{
            "runError":    runErr.Error(),
            "failures":    failures,
            "hasFailures": true,
        },
        runErr,
    )

    /* a typed-nil ExitError link would answer code 0, which NewExitError refuses */
    if exitError, isExit := internal.ExitErrorInChain(runErr); true == isExit {
        return exception.NewExitError(exitError.ExitCode(), aggregatedErr)
    }

    return aggregatedErr
}
