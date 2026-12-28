package migrate

import (
    "context"
    "sort"
    "strconv"
    "strings"
    "time"

    clicontract "github.com/precision-soft/melody/v4/cli/contract"
    "github.com/precision-soft/melody/v4/cli/output"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
    "github.com/uptrace/bun"
    "github.com/uptrace/bun/migrate"
)

func NewRollbackCommand(migrations *migrate.Migrations, config CommandConfig) *RollbackCommand {
    return &RollbackCommand{base: newBaseCommand(migrations, config)}
}

type RollbackCommand struct {
    base baseCommand
}

func (instance *RollbackCommand) Name() string {
    return instance.base.config.CommandPrefix + ":rollback"
}

func (instance *RollbackCommand) Description() string {
    return "Rollback last Bun migration group"
}

func (instance *RollbackCommand) Flags() []clicontract.Flag {
    return output.MergeFlags(
        output.StandardFlags(),
        []clicontract.Flag{
            instance.base.managerFlag(),
            &clicontract.BoolFlag{
                Name:  MigrateForceFlagName,
                Usage: "roll back although a migration of an earlier run stands as ran but not recorded, or as rolled back but still recorded, clearing its marker, or although the last group holds a migration this binary does not register: pass it once the migrations table and the schema agree again",
            },
        },
    )
}

func (instance *RollbackCommand) Run(runtimeInstance containercontract.Runtime, commandContext *clicontract.CommandContext) error {
    return instance.base.run(instance.Name(), runtimeInstance, commandContext, instance.runRollback)
}

func (instance *RollbackCommand) runRollback(
    runtimeInstance containercontract.Runtime,
    commandContext *clicontract.CommandContext,
    outputInstance *commandOutput,
) (runErr error) {
    /* the change this command makes is its result, so a report the writer lost after the change landed is journaled rather than failing a run the operator would then repeat */
    outputInstance.reportLostWritesTo(instance.base.journal(runtimeInstance))

    /* the per-query lines print through the command output's writer, so a write the report lost there is remembered by finish too */
    runnerOption := runnerOptionsForCommand(outputInstance.writer, outputInstance.options)
    ctx := withRunnerOptions(runtimeInstance.Context(), runnerOption)
    /* under --format=json the per-query lines are discarded, so an empty migration's warning goes to the document's warnings instead */
    if true == outputInstance.isJson() {
        ctx = withEmptyMigrationWarner(ctx, outputInstance.printWarning)
    }

    database, managerName, migrator, tables, releaseDatabase, resolveErr := instance.base.resolveMigrator(runtimeInstance, commandContext, outputInstance)
    if nil != resolveErr {
        return resolveErr
    }
    defer releaseDatabase()

    /* take the bun migration lock so two replicas rolling back concurrently cannot both act on the same applied group. */
    if lockErr := migrator.Lock(ctx); nil != lockErr {
        return lockRefusal(ctx, database, lockErr, managerName, tables, instance.base.config.CommandPrefix)
    }
    /* the unlock failure becomes the command's verdict only when the rollback itself succeeded: a failed rollback keeps its own error, with the unlock failure printed beside it */
    defer func() {
        unlockErr := unlockMigrations(ctx, migrator, outputInstance, tables.locks, instance.base.config.CommandPrefix+":unlock", instance.base.unlockTimeout)
        if nil == runErr && nil != unlockErr {
            runErr = unlockErr
        }
    }()

    if identityErr := instance.base.printDatabaseIdentity(ctx, database, outputInstance); nil != identityErr {
        return identityErr
    }

    if unregisteredErr := refuseUnregisteredLaterGroup(ctx, database, migrator, tables, managerName, commandContext.Bool(MigrateForceFlagName), outputInstance); nil != unregisteredErr {
        return unregisteredErr
    }

    /* a migration an earlier run left half recorded makes the migrations table lie about the schema, so a Down chosen from it may undo what was never done */
    if markerErr := clearRanNotRecordedMarkers(ctx, database, tables, managerName, commandContext.Bool(MigrateForceFlagName), outputInstance); nil != markerErr {
        return markerErr
    }

    walkContext, lastDown := withLastRunMigration(ctx)
    group, rollbackErr := migrator.Rollback(walkContext)
    if nil != rollbackErr {
        /* bun hands the walked group back whole beside the failure, so which migrations were rolled back cannot be read from it; the group is reported so the operator checks those names in the migrations table */
        printRollbackGroupOnFailure(outputInstance, managerName, group)

        rolledBackStillRecorded, statusReadErr := rolledBackStillRecordedOnFailure(ctx, migrator, *lastDown, rollbackErr, instance.base.unlockTimeout)
        if "" != rolledBackStillRecorded {
            outputInstance.printMigrationsBlock("rolledBackStillRecorded", "ROLLED BACK BUT STILL RECORDED", []string{rolledBackStillRecorded})
            outputInstance.printWarning(rolledBackStillRecorded + " was rolled back but its row stayed in " + tables.migrations + ": do not roll it back again; delete its row from " + tables.migrations + ", or apply its change again by hand")
            writeStandingMarker(ctx, database, tables, rolledBackStillRecordedMarkerPrefix(tables.migrations)+rolledBackStillRecorded, rolledBackStillRecorded, outputInstance, instance.base.unlockTimeout)
        }

        /* the read that names the migration failed too, so no marker can be written, and the next rollback would run the same Down again */
        if nil != statusReadErr {
            outputInstance.printMigrationsBlock("rolledBackPossiblyStillRecorded", "ROLLED BACK BUT POSSIBLY STILL RECORDED", migrationNamesOf(group))
            outputInstance.printWarning("one migration of the group above may have been rolled back with its row kept in " + tables.migrations + ", which could not be read: do not roll back again before checking " + tables.migrations + " against the group")
        }

        return rollbackErr
    }

    rolledBackCount := 0
    if nil != group {
        rolledBackCount = len(group.Migrations)
    }

    if 0 == rolledBackCount {
        outputInstance.printWarning("no migrations to rollback")
        return nil
    }

    outputInstance.printSuccess("migrations rolled back successfully")

    if true == outputInstance.wantsDetail() {
        outputInstance.newline()

        groupString := groupLabel(group)

        outputInstance.printDetailsBlock(map[string]string{
            "manager": managerName,
            "group":   groupString,
        })

        if nil != group && 0 < len(group.Migrations) {
            outputInstance.newline()
            names := make([]string, 0, len(group.Migrations))
            for _, migration := range group.Migrations {
                names = append(names, migration.Name)
            }
            outputInstance.printMigrationsBlock("rolledBack", "ROLLED BACK MIGRATIONS", names)
        }
    }

    return nil
}

var _ clicontract.Command = (*RollbackCommand)(nil)

/* bun walks the last group among the migrations the binary registers, so an older binary would undo a group that is not the last one applied */
func refuseUnregisteredLaterGroup(ctx context.Context, database bun.IDB, migrator *migrate.Migrator, tables migrationTables, managerName string, force bool, outputInstance *commandOutput) error {
    statuses, statusErr := migrator.MigrationsWithStatus(ctx)
    if nil != statusErr {
        return statusErr
    }

    walkedGroup := statuses.LastGroupID()
    if 0 == walkedGroup {
        return nil
    }

    missing, missingErr := migrator.MissingMigrations(ctx)
    if nil != missingErr {
        return missingErr
    }

    names := make([]string, 0)
    for _, migration := range missing {
        if walkedGroup <= migration.GroupID {
            names = append(names, migration.Name)
        }
    }

    if 0 == len(names) {
        return nil
    }

    sort.Strings(names)

    if false == force {
        /* the same flag clears a standing marker, so one refusal names both */
        markers, markersErr := readStandingMarkers(ctx, database, tables, managerName)
        if nil != markersErr {
            return markersErr
        }

        message := "migrate: the last applied group holds migrations this binary does not register, so the rollback would undo an earlier group; roll back with the release that applied them, or, where another migration set shares the table, give each set its own database"
        if false == markers.empty() {
            message = message + "; " + markers.remedy(tables.migrations)
        }

        return exception.NewError(
            message+"; --"+MigrateForceFlagName+" rolls the earlier group back and clears the markers",
            exceptioncontract.Context{
                "manager":         managerName,
                "migrations":      names,
                "migrationsTable": tables.migrations,
                "group":           walkedGroup,
                "flag":            MigrateForceFlagName,
            },
            nil,
        )
    }

    outputInstance.printWarning("rolling back group " + strconv.FormatInt(walkedGroup, 10) + " under --" + MigrateForceFlagName + " while " + strings.Join(names, ", ") + ", which this binary does not register, stays applied")

    return nil
}

/* printRollbackGroupOnFailure reports the group a failed rollback was walking, in the text block and in the machine document, and is silent for a failure that named no group. The count travels under "status", the details renderer's free-form slot, since the text renderer drops every key outside its fixed set. */
func printRollbackGroupOnFailure(outputInstance *commandOutput, managerName string, group *migrate.MigrationGroup) {
    names := migrationNamesOf(group)
    if 0 == len(names) {
        return
    }

    outputInstance.printDetailsBlock(map[string]string{
        "manager": managerName,
        "group":   groupLabel(group),
        "status":  pluralizeMigrations(len(names)) + " in the group",
    })

    outputInstance.printMigrationsBlock("rollbackGroup", "ROLLBACK GROUP MIGRATIONS", names)
}

/* rolledBackStillRecordedOnFailure names the migration whose Down ran and whose row the failed un-mark left. An un-mark that landed and lost its answer leaves no row, and the migration below it, whose Down never ran, is not the one. bun prefixes a Down's failure with "<name>: down: " and answers an un-mark's bare. */
func rolledBackStillRecordedOnFailure(ctx context.Context, migrator *migrate.Migrator, lastDown string, rollbackErr error, readTimeout time.Duration) (string, error) {
    if "" == lastDown || nil == rollbackErr || true == strings.HasPrefix(rollbackErr.Error(), lastDown+": down: ") {
        return "", nil
    }

    recorded, readErr := recordedMigrations(ctx, migrator, readTimeout)
    if nil != readErr {
        return "", readErr
    }

    if _, isRecorded := recorded[lastDown]; true == isRecorded {
        return lastDown, nil
    }

    return "", nil
}
