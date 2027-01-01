package cli

import (
    "context"
    "io"

    clicontract "github.com/precision-soft/melody/v4/cli/contract"
    "github.com/precision-soft/melody/v4/cli/output"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/exception"
)

/* DispatchOptions is what one dispatch declares beside its command line. */
type DispatchOptions struct {
    /* ApplicationVersion is what the dispatched command reads as the application's version, "" undeclared. */
    ApplicationVersion string
    /* Writer receives the command's output and its errors, discarded when left out. */
    Writer io.Writer
}

/* DispatchCommand parses one command line against a command's own flags and runs it under the runtime's context, with no banner, scope close or exit handling. */
func DispatchCommand(
    runtimeInstance containercontract.Runtime,
    command clicontract.Command,
    arguments []string,
    options DispatchOptions,
) error {
    if true == exception.IsNil(command) {
        exception.Panic(
            exception.NewError("cli command may not be nil", nil, nil),
        )
    }

    if true == exception.IsNil(runtimeInstance) {
        exception.Panic(
            exception.NewError("runtime instance may not be nil in cli dispatch", nil, nil),
        )
    }

    if 0 == len(arguments) {
        exception.Panic(
            exception.NewError(
                "cli dispatch arguments may not be empty",
                map[string]any{
                    "commandName": command.Name(),
                },
                nil,
            ),
        )
    }

    flags := prepareCommandFlags(command.Flags())
    if refusedErr := refuseArgumentThatHidesTheRest(arguments, flags); nil != refusedErr {
        return refusedErr
    }

    writer := options.Writer
    if true == exception.IsNil(writer) {
        writer = io.Discard
    }

    engineCommand := &clicontract.CommandContext{
        Name:      arguments[0],
        Usage:     command.Description(),
        Flags:     flags,
        Writer:    writer,
        ErrWriter: writer,
        Action: func(actionContext context.Context, actionCommand *clicontract.CommandContext) error {
            return normalizeCliError(command.Run(runtimeInstance, actionCommand))
        },
        /* as in Register: a positional "help" or "h" reaches the command */
        HideHelpCommand: true,
        /* as in NewCommandContext: the engine's default would end the process on any error the command returns */
        ExitErrHandler: inertExitHandler,
        /* the dispatched command is the root of its own tree */
        Metadata: map[string]any{output.MetadataApplicationVersion: options.ApplicationVersion},
    }

    return engineCommand.Run(runtimeInstance.Context(), NormalizeVerbosityArguments(arguments, flags))
}
