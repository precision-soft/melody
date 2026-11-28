package migrate

import (
    clicontract "github.com/precision-soft/melody/v4/cli/contract"
    "github.com/precision-soft/melody/v4/cli/output"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/uptrace/bun/migrate"
)

func NewUnlockCommand(migrations *migrate.Migrations, config CommandConfig) *UnlockCommand {
    return &UnlockCommand{base: newBaseCommand(migrations, config)}
}

type UnlockCommand struct {
    base baseCommand
}

func (instance *UnlockCommand) Name() string {
    return instance.base.config.CommandPrefix + ":unlock"
}

func (instance *UnlockCommand) Description() string {
    return "Unlock Bun migrations table after a migration process crashed; no migration may be running against this database"
}

func (instance *UnlockCommand) Flags() []clicontract.Flag {
    return output.MergeFlags(output.StandardFlags(), []clicontract.Flag{instance.base.managerFlag()})
}

func (instance *UnlockCommand) Run(runtimeInstance containercontract.Runtime, commandContext *clicontract.CommandContext) error {
    return instance.base.run(instance.Name(), runtimeInstance, commandContext, instance.runUnlock)
}

func (instance *UnlockCommand) runUnlock(
    runtimeInstance containercontract.Runtime,
    commandContext *clicontract.CommandContext,
    outputInstance *commandOutput,
) (runErr error) {
    /* the change this command makes is its result, so a report the writer lost after the change landed is journaled rather than failing a run the operator would then repeat */
    outputInstance.reportLostWritesTo(instance.base.journal(runtimeInstance))

    database, managerName, migrator, _, releaseDatabase, resolveErr := instance.base.resolveMigrator(runtimeInstance, commandContext, outputInstance)
    if nil != resolveErr {
        return resolveErr
    }
    defer releaseDatabase()

    if identityErr := instance.base.printDatabaseIdentity(runtimeInstance.Context(), database, outputInstance); nil != identityErr {
        return identityErr
    }

    unlockErr := migrator.Unlock(runtimeInstance.Context())
    if nil != unlockErr {
        return unlockErr
    }

    outputInstance.printSuccess("migrations table unlocked")

    if true == outputInstance.wantsDetail() {
        outputInstance.newline()
        outputInstance.printDetailsBlock(map[string]string{
            "manager": managerName,
            "status":  "unlocked",
        })
    }

    return nil
}

var _ clicontract.Command = (*UnlockCommand)(nil)
