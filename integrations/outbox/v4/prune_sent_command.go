package outbox

import (
    "os"
    "os/signal"
    "syscall"
    "time"

    "github.com/precision-soft/melody/v4/bound"
    "github.com/precision-soft/melody/v4/clock"
    clicontract "github.com/precision-soft/melody/v4/cli/contract"
    "github.com/precision-soft/melody/v4/cli/output"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/container/runtime"
    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
)

const PruneSentCommandName = "melody:outbox:prune-sent"

const (
    PruneSentOlderThanFlagName = "older-than"
    PruneSentLimitFlagName     = "limit"
)

/* a cut-off closer to now reads as a typo, not a retention */
var pruneSentMinimumAgeRule = bound.Rule[time.Duration]{
    Name:    "PruneSentCommandConfig.MinimumAge",
    Default: time.Minute,
}

/* PruneSentCommandConfig configures the melody:outbox:prune-sent command; the zero value registers it. */
type PruneSentCommandConfig struct {
    Disabled bool

    /* MinimumAge is the smallest --older-than admitted: 1m when left out, bound.Of(0) turning the check off, unlimited and a negative value refused. */
    MinimumAge bound.Duration
}

/* NewPruneSentCommand deletes the rows sent before now minus --older-than, which has no default; a MinimumAge outside its rule panics naming it. A SIGINT or SIGTERM lets the batch in flight finish and ends the pass. */
func NewPruneSentCommand(config PruneSentCommandConfig) *PruneSentCommand {
    minimumAge, minimumAgeErr := bound.Resolve(config.MinimumAge, pruneSentMinimumAgeRule)
    if nil != minimumAgeErr {
        exception.Panic(exception.FromError(minimumAgeErr))
    }

    return &PruneSentCommand{minimumAge: minimumAge.Value}
}

type PruneSentCommand struct {
    minimumAge time.Duration
}

func (instance *PruneSentCommand) Name() string {
    return PruneSentCommandName
}

func (instance *PruneSentCommand) Description() string {
    return "delete the outbox rows sent before a cut-off, in batches"
}

func (instance *PruneSentCommand) Flags() []clicontract.Flag {
    return []clicontract.Flag{
        &clicontract.DurationFlag{
            Name:        PruneSentOlderThanFlagName,
            Usage:       "prune the rows sent longer ago than this (Go duration, at least the command's minimum age, 1m by default, required)",
            Validator:   instance.atLeastMinimumAge,
            HideDefault: true,
        },
        &clicontract.IntFlag{
            Name:      PruneSentLimitFlagName,
            Usage:     "the rows of one batch; at least 1 and at most 100000",
            Value:     DefaultMaintenanceBatchSize,
            Config:    output.DecimalIntegerConfig(),
            Validator: batchSizeFlag(PruneSentLimitFlagName),
        },
        maintenanceStoreFlag(),
    }
}

func (instance *PruneSentCommand) Run(
    runtimeInstance containercontract.Runtime,
    commandContext *clicontract.CommandContext,
) error {
    if false == commandContext.IsSet(PruneSentOlderThanFlagName) {
        return exception.NewError(
            "outbox prune-sent has no cut-off",
            exceptioncontract.Context{"flag": "--" + PruneSentOlderThanFlagName},
            nil,
        )
    }

    clockInstance, clockErr := clock.ClockFromRuntime(runtimeInstance)
    if nil != clockErr {
        return clockErr
    }

    sentBefore := clockInstance.Now().Add(-commandContext.Duration(PruneSentOlderThanFlagName))

    repository, resolveErr := maintenanceRepository(runtimeInstance, commandContext)
    if nil != resolveErr {
        return resolveErr
    }

    runContext, stop := signal.NotifyContext(runtimeInstance.Context(), os.Interrupt, syscall.SIGTERM)
    defer stop()

    pruned, pruneErr := repository.PruneSent(runtime.WithContext(runtimeInstance, runContext), PruneSentOptions{SentBefore: sentBefore, Limit: bound.Of(commandContext.Int(PruneSentLimitFlagName))})

    return reportPass(commandContext, runContext, "pruned %d sent outbox rows", pruned, pruneErr, "outbox prune-sent interrupted")
}

func (instance *PruneSentCommand) atLeastMinimumAge(value time.Duration) error {
    if instance.minimumAge > value {
        return exception.NewError(
            "outbox prune-sent cut-off is below its minimum",
            exceptioncontract.Context{"flag": PruneSentOlderThanFlagName, "value": value.String(), "minimum": instance.minimumAge.String(), "door": pruneSentMinimumAgeRule.Name},
            nil,
        )
    }

    return nil
}

var _ clicontract.Command = (*PruneSentCommand)(nil)
