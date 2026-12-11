package debug

import (

    clicontract "github.com/precision-soft/melody/v4/cli/contract"
    "github.com/precision-soft/melody/v4/cli/output"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
)

/* VersionCommand answers three rows: the application's version, melody's and the Go runtime's. The application row reads ApplicationConfig.Version, declared on the root of the command tree. */
type VersionCommand struct{}

/* VersionCommandName is the name the command registers under */
const VersionCommandName = "debug:version"

func (instance *VersionCommand) Name() string {
    return VersionCommandName
}

func (instance *VersionCommand) Description() string {
    return "display application, Melody, and Go runtime versions"
}

func (instance *VersionCommand) Flags() []clicontract.Flag {
    return output.DebugFlags()
}

func (instance *VersionCommand) Run(
    runtimeInstance containercontract.Runtime,
    commandContext *clicontract.CommandContext,
) error {
    commandClock := clockOfRuntime(runtimeInstance)
    startedAt := commandClock.Now()

    option, normalizeOptionErr := output.NormalizeOptions(output.ParseOptionsFromCommand(commandContext))
    if nil != normalizeOptionErr {
        return normalizeOptionErr
    }

    meta := output.NewMeta(
        instance.Name(),
        output.MetaConfig{
            Arguments: commandContext.Args().Slice(),
            Options:    option,
            StartedAt: startedAt,
        },
    )

    envelope := output.NewEnvelope(meta)

    if output.FormatTable == option.Format {
        builder := output.NewTableBuilder()

        builder.AddSummaryLine("VERSIONS")

        block := builder.AddBlock(
            "DETAILS",
            []string{"component", "version"},
        )

        if "" != envelope.Meta.Version.Application {
            block.AddRow([]string{"application", envelope.Meta.Version.Application})
        } else {
            block.AddRow([]string{"application", output.UnknownApplicationVersion})
        }

        block.AddRow([]string{"melody", envelope.Meta.Version.Melody})
        block.AddRow([]string{"go", envelope.Meta.Version.Go})

        envelope.Table = builder.Build()
    } else {
        envelope.Data = map[string]string{
            "application": envelope.Meta.Version.Application,
            "melody":      envelope.Meta.Version.Melody,
            "go":          envelope.Meta.Version.Go,
        }
    }

    envelope.Meta.DurationMilliseconds = commandClock.Now().Sub(startedAt).Milliseconds()

    return output.Render(commandContext.Writer, envelope, option)
}

var _ clicontract.Command = (*VersionCommand)(nil)
