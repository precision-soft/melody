package cli

import (
    "context"
    "io"

    clicontract "github.com/precision-soft/melody/v4/cli/contract"
    "github.com/precision-soft/melody/v4/cli/output"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/exception"
)

/* DispatchOptions.ApplicationVersion is what the dispatched command reads as the application's version, "" undeclared. */
type DispatchOptions struct {
    ApplicationVersion string
}

/* DispatchCommand parses one command line against a command's own flags and runs it, with no banner, scope close or exit handling. */
func DispatchCommand(
    ctx context.Context,
    command clicontract.Command,
    runtimeInstance containercontract.Runtime,
    arguments []string,
    writer io.Writer,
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

    if true == exception.IsNil(writer) {
        writer = io.Discard
    }

    flags := prepareCommandFlags(command.Flags())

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

    return engineCommand.Run(ctx, NormalizeVerbosityArguments(arguments, flags))
}
