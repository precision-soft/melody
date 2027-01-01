package outbox

import (
    "os"
    "os/signal"
    "strconv"
    "syscall"

    "github.com/precision-soft/melody/v4/bound"

    clicontract "github.com/precision-soft/melody/v4/cli/contract"
    "github.com/precision-soft/melody/v4/cli/output"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/container/runtime"
    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
)

const RequeueDeadCommandName = "melody:outbox:requeue-dead"

const (
    RequeueDeadIdFlagName    = "id"
    RequeueDeadAllFlagName   = "all"
    RequeueDeadLimitFlagName = "limit"
)

/* RequeueDeadCommandConfig configures the melody:outbox:requeue-dead command; the zero value registers it. Disabled is the module's door, which then registers no command; NewRequeueDeadCommand builds the command whatever it says. */
type RequeueDeadCommandConfig struct {
    Disabled bool
}

/* NewRequeueDeadCommand requeues the rows named by --id, or every dead row under --all; naming neither or both is refused before the store is resolved. */
func NewRequeueDeadCommand(config RequeueDeadCommandConfig) *RequeueDeadCommand {
    return &RequeueDeadCommand{}
}

type RequeueDeadCommand struct{}

func (instance *RequeueDeadCommand) Name() string {
    return RequeueDeadCommandName
}

func (instance *RequeueDeadCommand) Description() string {
    return "return dead outbox rows to pending, with their attempt counters reset"
}

func (instance *RequeueDeadCommand) Flags() []clicontract.Flag {
    return []clicontract.Flag{
        &clicontract.StringSliceFlag{
            Name:      RequeueDeadIdFlagName,
            Usage:     "the id of a dead row to requeue; repeatable",
            Validator: positiveRowIds,
        },
        &clicontract.BoolFlag{
            Name:  RequeueDeadAllFlagName,
            Usage: "requeue every dead row, in one pass of --limit rows per batch",
        },
        &clicontract.IntFlag{
            Name:      RequeueDeadLimitFlagName,
            Usage:     "the rows of one batch under --all, and the most ids --id may name; at least 1 and at most 100000",
            Value:     DefaultMaintenanceBatchSize,
            Config:    output.DecimalIntegerConfig(),
            Validator: batchSizeFlag(RequeueDeadLimitFlagName),
        },
        maintenanceStoreFlag(),
    }
}

func (instance *RequeueDeadCommand) Run(
    runtimeInstance containercontract.Runtime,
    commandContext *clicontract.CommandContext,
) error {
    idValues := commandContext.StringSlice(RequeueDeadIdFlagName)
    all := commandContext.Bool(RequeueDeadAllFlagName)

    if 0 == len(idValues) && false == all {
        return exception.NewError(
            "outbox requeue-dead names neither ids nor every dead row",
            exceptioncontract.Context{"flags": "--" + RequeueDeadIdFlagName + ", --" + RequeueDeadAllFlagName},
            nil,
        )
    }

    if 0 < len(idValues) && true == all {
        return exception.NewError(
            "outbox requeue-dead names ids together with every dead row",
            exceptioncontract.Context{"flags": "--" + RequeueDeadIdFlagName + ", --" + RequeueDeadAllFlagName},
            nil,
        )
    }

    ids := make([]int64, 0, len(idValues))
    for _, idValue := range idValues {
        id, _ := strconv.ParseInt(idValue, 10, 64)
        ids = append(ids, id)
    }

    repository, resolveErr := maintenanceRepository(runtimeInstance, commandContext)
    if nil != resolveErr {
        return resolveErr
    }

    runContext, stop := signal.NotifyContext(runtimeInstance.Context(), os.Interrupt, syscall.SIGTERM)
    defer stop()

    requeued, requeueErr := repository.RequeueDead(runtime.WithContext(runtimeInstance, runContext), RequeueDeadOptions{Ids: ids, Limit: bound.Of(commandContext.Int(RequeueDeadLimitFlagName))})

    return reportPass(commandContext, runContext, "requeued %d dead outbox rows", requeued, requeueErr, "outbox requeue-dead interrupted")
}

func positiveRowIds(values []string) error {
    for _, value := range values {
        id, parseErr := strconv.ParseInt(value, 10, 64)
        if nil != parseErr || 0 >= id {
            return exception.NewError(
                "outbox row id must be a positive integer",
                exceptioncontract.Context{"flag": RequeueDeadIdFlagName, "value": value},
                nil,
            )
        }
    }

    return nil
}

func batchSizeFlag(flagName string) func(int) error {
    return func(value int) error {
        if 1 > value || maximumBatchSize < value {
            return exception.NewError(
                "batch size flag must be at least 1 and at most its maximum",
                exceptioncontract.Context{"flag": flagName, "value": strconv.Itoa(value), "maximum": strconv.Itoa(maximumBatchSize)},
                nil,
            )
        }

        return nil
    }
}

var _ clicontract.Command = (*RequeueDeadCommand)(nil)
