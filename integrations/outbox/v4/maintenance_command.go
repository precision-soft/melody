package outbox

import (
    "context"
    "fmt"
    "io"

    clicontract "github.com/precision-soft/melody/v4/cli/contract"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/container/runtime"
    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
)

/* MaintenanceStoreFlagName names the store's service id on melody:outbox:requeue-dead and melody:outbox:prune-sent, ServiceStore when left out. */
const MaintenanceStoreFlagName = "store"

func maintenanceStoreFlag() clicontract.Flag {
    return &clicontract.StringFlag{
        Name:  MaintenanceStoreFlagName,
        Usage: "the service id of the outbox store",
        Value: ServiceStore,
    }
}

/* resolved at run time, so registering a command opens no database */
func maintenanceRepository(runtimeInstance containercontract.Runtime, commandContext *clicontract.CommandContext) (Repository, error) {
    return runtime.FromRuntime[Repository](runtimeInstance, commandContext.String(MaintenanceStoreFlagName))
}

func commandWriter(commandContext *clicontract.CommandContext) io.Writer {
    if nil == commandContext.Writer {
        return io.Discard
    }

    return commandContext.Writer
}

/* a pass the run's own cancellation ended is reported as interrupted, with its count, and fails the command */
func reportPass(commandContext *clicontract.CommandContext, runContext context.Context, report string, count int, passErr error, interruptedMessage string) error {
    writer := commandWriter(commandContext)

    if nil != passErr && nil != runContext.Err() && (true == exception.ChainIs(passErr, context.Canceled) || true == exception.ChainIs(passErr, context.DeadlineExceeded)) {
        _, _ = fmt.Fprintf(writer, "interrupted: "+report+"\n", count)

        return exception.NewError(interruptedMessage, exceptioncontract.Context{"count": count}, passErr)
    }

    _, _ = fmt.Fprintf(writer, report+"\n", count)

    return passErr
}
