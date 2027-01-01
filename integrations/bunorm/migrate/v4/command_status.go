package migrate

import (
    "strconv"

    clicontract "github.com/precision-soft/melody/v4/cli/contract"
    "github.com/precision-soft/melody/v4/cli/output"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/uptrace/bun/migrate"
)

func NewStatusCommand(migrations *migrate.Migrations, config CommandConfig) *StatusCommand {
    return &StatusCommand{base: newBaseCommand(migrations, config)}
}

type StatusCommand struct {
    base baseCommand
}

func (instance *StatusCommand) Name() string {
    return instance.base.config.CommandPrefix + ":status"
}

func (instance *StatusCommand) Description() string {
    return "Display Bun migrations status"
}

func (instance *StatusCommand) Flags() []clicontract.Flag {
    return output.MergeFlags(
        output.StandardFlags(),
        []clicontract.Flag{instance.base.managerFlag()},
    )
}

func (instance *StatusCommand) Run(runtimeInstance containercontract.Runtime, commandContext *clicontract.CommandContext) error {
    return instance.base.run(instance.Name(), runtimeInstance, commandContext, instance.runStatus)
}

func (instance *StatusCommand) runStatus(
    runtimeInstance containercontract.Runtime,
    commandContext *clicontract.CommandContext,
    outputInstance *commandOutput,
) (runErr error) {
    database, managerName, migrator, tables, releaseDatabase, resolveErr := instance.base.resolveMigrator(runtimeInstance, commandContext, outputInstance)
    if nil != resolveErr {
        return resolveErr
    }
    defer releaseDatabase()

    if identityErr := instance.base.printDatabaseIdentity(runtimeInstance.Context(), database, outputInstance); nil != identityErr {
        return identityErr
    }

    items, statusErr := migrator.MigrationsWithStatus(runtimeInstance.Context())
    if nil != statusErr {
        return statusErr
    }

    applied := items.Applied()
    unapplied := items.Unapplied()

    outputInstance.printDetailsBlock(map[string]string{
        "manager": managerName,
        "applied": strconv.Itoa(len(applied)),
        "status":  strconv.Itoa(len(unapplied)) + " pending",
    })

    if 0 < len(applied) {
        outputInstance.newline()
        appliedNames := make([]string, 0, len(applied))
        for _, migration := range applied {
            appliedNames = append(appliedNames, migration.Name)
        }
        outputInstance.printMigrationsBlock("applied", "APPLIED", appliedNames)
    }

    if 0 < len(unapplied) {
        outputInstance.newline()
        pendingNames := make([]string, 0, len(unapplied))
        for _, migration := range unapplied {
            pendingNames = append(pendingNames, migration.Name)
        }
        outputInstance.printMigrationsBlock("pending", "PENDING", pendingNames)
    }

    missing, missingErr := migrator.MissingMigrations(runtimeInstance.Context())
    if nil != missingErr {
        return missingErr
    }

    if 0 < len(missing) {
        outputInstance.newline()
        missingNames := make([]string, 0, len(missing))
        for _, migration := range missing {
            missingNames = append(missingNames, migration.Name)
        }
        outputInstance.printMigrationsBlock("unregistered", "APPLIED BUT NOT REGISTERED", missingNames)
    }

    markers, markersErr := readStandingMarkers(runtimeInstance.Context(), database, tables, managerName)
    if nil != markersErr {
        return markersErr
    }

    if 0 < len(markers.ranNotRecorded) {
        outputInstance.newline()
        outputInstance.printMigrationsBlock("ranNotRecorded", "RAN BUT NOT RECORDED", markers.ranNotRecorded)
    }

    if 0 < len(markers.rolledBackStillRecorded) {
        outputInstance.newline()
        outputInstance.printMigrationsBlock("rolledBackStillRecorded", "ROLLED BACK BUT STILL RECORDED", markers.rolledBackStillRecorded)
    }

    if false == markers.empty() {
        outputInstance.printWarning(markers.remedy(tables.migrations) + ", then clear the marker with --" + MigrateForceFlagName + " on the next migrate or rollback")
    }

    if 0 == len(applied) && 0 == len(unapplied) && 0 == len(missing) {
        outputInstance.newline()
        outputInstance.printWarning("no migrations found")
    }

    return nil
}

var _ clicontract.Command = (*StatusCommand)(nil)
