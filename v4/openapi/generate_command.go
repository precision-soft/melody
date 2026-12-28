package openapi

import (
    "encoding/json"
    "fmt"

    clicontract "github.com/precision-soft/melody/v4/cli/contract"
    "github.com/precision-soft/melody/v4/cli/output"
    "github.com/precision-soft/melody/v4/config"
    configcontract "github.com/precision-soft/melody/v4/config/contract"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/container/runtime"
    "github.com/precision-soft/melody/v4/exception"
    melodyhttp "github.com/precision-soft/melody/v4/http"
    "github.com/precision-soft/melody/v4/internal"
    "github.com/precision-soft/melody/v4/logging"
    loggingcontract "github.com/precision-soft/melody/v4/logging/contract"
)

/* NewGenerateCommand builds the command so it resolves its Info and Registry from the run's scope, which lets the framework register it without the application wiring either. */
func NewGenerateCommand() *GenerateCommand {
    return &GenerateCommand{}
}

type GenerateCommand struct{}

/* GenerateCommandName is the name the command registers under */
const GenerateCommandName = "melody:openapi:generate"

func (instance *GenerateCommand) Name() string {
    return GenerateCommandName
}

func (instance *GenerateCommand) Description() string {
    return "generate an OpenAPI 3 document from the registered routes"
}

/* Flags declares the quiet flag beside the command's own, defaulting to true: the document is the command's output, so a document printed to stdout carries no run banner and its redirection writes a file a parser reads. */
func (instance *GenerateCommand) Flags() []clicontract.Flag {
    return []clicontract.Flag{
        &clicontract.StringFlag{
            Name:  "out",
            Usage: "path to write the OpenAPI document to; prints to stdout when empty",
        },
        &clicontract.BoolFlag{
            Name:  output.QuietFlagName,
            Usage: "suppress the run banner around the document (--quiet=false brings it back)",
            Value: true,
        },
        &clicontract.BoolFlag{
            Name:  output.NoColorFlagName,
            Usage: "disable ansi colors",
            Value: false,
        },
    }
}

func (instance *GenerateCommand) Run(
    runtimeInstance containercontract.Runtime,
    commandContext *clicontract.CommandContext,
) error {
    router := melodyhttp.RouterMustFromRuntime(runtimeInstance)

    out := commandContext.String("out")

    info, infoErr := InfoFromResolver(runtimeInstance.Context(), runtimeInstance.Scope())
    if nil != infoErr {
        return infoErr
    }
    registry := RegistryMustFromResolver(runtimeInstance.Context(), runtimeInstance.Scope())

    /* a container with the registry and no info service yields an empty Info; the document is still written and the run warns, on the writer when --out names a file and in the journal when the writer is the document itself */
    if false == runtimeInstance.Scope().Has(ServiceOpenApiInfo) {
        warning := "no openapi info service is registered; the document's info block is empty"

        if "" == out {
            instance.journal(runtimeInstance).Warning(warning, loggingcontract.Context{"command": instance.Name()})
        } else {
            fmt.Fprint(commandContext.Writer, warning+"\n")
        }
    }

    document, generateErr := Generate(GenerateOptions{Info: info, RouteDefinitions: router.RouteDefinitions(), Registry: registry})
    if nil != generateErr {
        return generateErr
    }

    payload, marshalErr := json.MarshalIndent(document, "", "  ")
    if nil != marshalErr {
        return exception.NewError(
            "could not marshal the openapi document",
            map[string]any{
                "out": commandContext.String("out"),
            },
            marshalErr,
        )
    }

    if "" == out {
        if _, writeErr := fmt.Fprintln(commandContext.Writer, string(payload)); nil != writeErr {
            return exception.NewError("could not write the openapi document", nil, writeErr)
        }

        return nil
    }

    /* a relative path is anchored at the project directory, as the wiring command anchors its --out, so the document lands in one tree whatever directory the process started in */
    out = config.AnchorPath(out, config.ConfigMustFromRuntime(runtimeInstance).MustGet(config.KernelProjectDirectory).MustString())

    if refusalErr := internal.RefuseNonJsonOutputTarget(out, "openapi document"); nil != refusalErr {
        return refusalErr
    }

    if writeErr := internal.WriteFileAtomically(out, payload, "openapi document"); nil != writeErr {
        return writeErr
    }

    fmt.Fprintln(commandContext.Writer, "wrote openapi document to", out)

    return nil
}

/* both answers keep the journal off stdout, where the document goes */
func (instance *GenerateCommand) journal(runtimeInstance containercontract.Runtime) loggingcontract.Logger {
    if true == journalSharesStdout(runtimeInstance) {
        return logging.EmergencyLogger()
    }

    logger, resolveErr := runtime.FromRuntime[loggingcontract.Logger](runtimeInstance, logging.ServiceLogger)
    if nil != resolveErr || nil == logger {
        return logging.EmergencyLogger()
    }

    return logger
}

func journalSharesStdout(runtimeInstance containercontract.Runtime) bool {
    configuration, resolveErr := runtime.FromRuntime[configcontract.Configuration](runtimeInstance, config.ServiceConfig)
    if nil != resolveErr || nil == configuration {
        return false
    }

    kernelConfiguration := configuration.Kernel()
    if true == exception.IsNil(kernelConfiguration) {
        return false
    }

    return "" == kernelConfiguration.LogPath()
}

var _ clicontract.Command = (*GenerateCommand)(nil)
