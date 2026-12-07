package amqp

import (
    "context"
    "fmt"
    "io"
    "os"
    "os/signal"
    "syscall"

    "github.com/precision-soft/melody/v4/bound"
    clicontract "github.com/precision-soft/melody/v4/cli/contract"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/container/runtime"
    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
    melodymessagebus "github.com/precision-soft/melody/v4/messagebus"
    messagebuscontract "github.com/precision-soft/melody/v4/messagebus/contract"
)

const DeadLetterReplayCommandName = "melody:amqp:dead-letter:replay"

const (
    DeadLetterReplayLimitFlagName       = "limit"
    DeadLetterReplayHoldLimitFlagName   = "hold-limit"
    DeadLetterReplayMessageTypeFlagName = "message-type"
    DeadLetterReplayDryRunFlagName      = "dry-run"
)

/* DeadLetterReplayCommandConfig configures the melody:amqp:dead-letter:replay command; the zero value registers it. */
type DeadLetterReplayCommandConfig struct {
    /* Disabled keeps the module from registering the command; NewDeadLetterReplayCommand itself builds it either way, as a command handed to the application by hand is meant to run. */
    Disabled bool
}

type deadLetterReplayer interface {
    ReplayDeadLetters(runtimeInstance containercontract.Runtime, options ReplayDeadLettersOptions) (ReplayDeadLettersResult, error)
}

/* NewDeadLetterReplayCommand takes a transport's service name or its name in messagebus.RegisterTransports, resolved at run time, so registering it dials nothing; --limit and --hold-limit are a count or unlimited. */
func NewDeadLetterReplayCommand(config DeadLetterReplayCommandConfig) *DeadLetterReplayCommand {
    return &DeadLetterReplayCommand{}
}

type DeadLetterReplayCommand struct{}

func (instance *DeadLetterReplayCommand) Name() string {
    return DeadLetterReplayCommandName
}

func (instance *DeadLetterReplayCommand) Description() string {
    return "republish a transport's dead letters to its queue, its service name or message bus transport name the one argument"
}

func (instance *DeadLetterReplayCommand) Flags() []clicontract.Flag {
    return []clicontract.Flag{
        &clicontract.StringFlag{
            Name:      DeadLetterReplayLimitFlagName,
            Usage:     "the most dead letters replayed, skipped ones not counted, a count or unlimited; 100 when left out",
            Validator: replayLimitValue,
        },
        &clicontract.StringFlag{
            Name:      DeadLetterReplayHoldLimitFlagName,
            Usage:     "the most dead letters held unreplayed, skipped by type or counted by a dry run, a count or unlimited; 1000 when left out",
            Validator: replayHoldLimitValue,
        },
        &clicontract.StringSliceFlag{
            Name:  DeadLetterReplayMessageTypeFlagName,
            Usage: "replay only this message type; repeatable",
        },
        &clicontract.BoolFlag{
            Name:  DeadLetterReplayDryRunFlagName,
            Usage: "count what a replay would take, publishing nothing",
        },
    }
}

func (instance *DeadLetterReplayCommand) Run(
    runtimeInstance containercontract.Runtime,
    commandContext *clicontract.CommandContext,
) error {
    arguments := commandContext.Args().Slice()
    if 1 != len(arguments) || "" == arguments[0] {
        return exception.NewError(
            "amqp dead-letter replay takes the transport's service name or message bus transport name as its one argument",
            exceptioncontract.Context{"arguments": len(arguments)},
            nil,
        )
    }

    options := ReplayDeadLettersOptions{
        MessageTypes: commandContext.StringSlice(DeadLetterReplayMessageTypeFlagName),
        DryRun:       commandContext.Bool(DeadLetterReplayDryRunFlagName),
    }

    if true == commandContext.IsSet(DeadLetterReplayLimitFlagName) {
        _ = options.Limit.UnmarshalText([]byte(commandContext.String(DeadLetterReplayLimitFlagName)))
    }

    if true == commandContext.IsSet(DeadLetterReplayHoldLimitFlagName) {
        _ = options.HoldLimit.UnmarshalText([]byte(commandContext.String(DeadLetterReplayHoldLimitFlagName)))
    }

    replayer, resolveErr := resolveDeadLetterReplayer(runtimeInstance, arguments[0])
    if nil != resolveErr {
        return resolveErr
    }

    runContext, stop := signal.NotifyContext(runtimeInstance.Context(), os.Interrupt, syscall.SIGTERM)
    defer stop()

    result, replayErr := replayer.ReplayDeadLetters(runtime.WithContext(runtimeInstance, runContext), options)

    writer := commandContext.Writer
    if nil == writer {
        writer = io.Discard
    }

    if nil != replayErr && nil != runContext.Err() && (true == exception.ChainIs(replayErr, context.Canceled) || true == exception.ChainIs(replayErr, context.DeadlineExceeded)) {
        _, _ = fmt.Fprintf(writer, "interrupted: replayed %d, skipped %d, remaining %d dead letters of %s\n", result.Replayed, result.Skipped, result.Remaining, arguments[0])

        return exception.NewError("amqp dead-letter replay interrupted", exceptioncontract.Context{"transport": arguments[0], "replayed": result.Replayed}, replayErr)
    }

    /* a failed run read no depth to report, so its line carries what it did and no remaining count */
    if nil != replayErr {
        _, _ = fmt.Fprintf(writer, "failed: replayed %d, skipped %d dead letters of %s\n", result.Replayed, result.Skipped, arguments[0])

        return replayErr
    }

    _, _ = fmt.Fprintf(writer, "replayed %d, skipped %d, remaining %d dead letters of %s\n", result.Replayed, result.Skipped, result.Remaining, arguments[0])

    return nil
}

/* a container service or a transport of messagebus.RegisterTransports; a name that is both is refused naming both, whatever the service is */
func resolveDeadLetterReplayer(runtimeInstance containercontract.Runtime, name string) (deadLetterReplayer, error) {
    isService := runtimeInstance.Scope().Has(name)

    var busTransport messagebuscontract.Transport
    isBusTransport := false
    if true == runtimeInstance.Scope().Has(melodymessagebus.ServiceTransports) {
        transports, transportsErr := melodymessagebus.TransportsFromRuntime(runtimeInstance)
        if nil != transportsErr {
            return nil, transportsErr
        }

        busTransport, isBusTransport = transports[name]
    }

    if true == isService && true == isBusTransport {
        return nil, exception.NewError(
            "amqp dead-letter replay names both a container service and a message bus transport",
            exceptioncontract.Context{"transport": name, "service": name, "messageBusTransport": name, "messageBusService": melodymessagebus.ServiceTransports},
            nil,
        )
    }

    if true == isService {
        return runtime.FromRuntime[deadLetterReplayer](runtimeInstance, name)
    }

    if true == isBusTransport {
        replayer, isReplayer := busTransport.(deadLetterReplayer)
        if false == isReplayer {
            return nil, exception.NewError("amqp dead-letter replay names a message bus transport that is not an amqp transport", exceptioncontract.Context{"transport": name}, nil)
        }

        return replayer, nil
    }

    return nil, exception.NewError("amqp dead-letter replay names neither a service nor a message bus transport", exceptioncontract.Context{"transport": name}, nil)
}

func replayLimitValue(value string) error {
    return replayCountValue(DeadLetterReplayLimitFlagName, value, replayDeadLettersLimitRule)
}

func replayHoldLimitValue(value string) error {
    return replayCountValue(DeadLetterReplayHoldLimitFlagName, value, replayDeadLettersHoldLimitRule)
}

func replayCountValue(flagName string, value string, rule bound.Rule[int]) error {
    var limit bound.Count
    if parseErr := limit.UnmarshalText([]byte(value)); nil != parseErr {
        return exception.NewError("dead-letter replay "+flagName+" must be a count or unlimited", exceptioncontract.Context{"flag": flagName, "value": value}, parseErr)
    }

    if _, resolveErr := bound.Resolve(limit, rule); nil != resolveErr {
        return resolveErr
    }

    return nil
}

var _ clicontract.Command = (*DeadLetterReplayCommand)(nil)
