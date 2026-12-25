package migrate

import (
    "context"
    "strings"
    "time"

    clicontract "github.com/precision-soft/melody/v4/cli/contract"
    "github.com/precision-soft/melody/v4/cli/output"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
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
                Usage: "roll back although a migration of an earlier run stands as ran but not recorded, or as rolled back but still recorded, clearing its marker: pass it once the migrations table and the schema agree again",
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

    /* a migration an earlier run left half recorded makes the migrations table lie about the schema, so a Down chosen from it may undo what was never done */
    if markerErr := clearRanNotRecordedMarkers(ctx, database, tables, managerName, commandContext.Bool(MigrateForceFlagName), outputInstance); nil != markerErr {
        return markerErr
    }

    group, rollbackErr := migrator.Rollback(ctx)
    if nil != rollbackErr {
        /* bun hands the walked group back whole beside the failure, so which migrations were rolled back cannot be read from it; the group is reported so the operator checks those names in the migrations table */
        printRollbackGroupOnFailure(outputInstance, managerName, group)

        rolledBackStillRecorded, statusReadErr := rolledBackStillRecordedOnFailure(ctx, migrator, group, rollbackErr, instance.base.unlockTimeout)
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

/* bun prefixes a Down's failure with "<name>: down: " and answers an un-mark's bare, so a bare failure beside a walked group is an un-mark */
func rolledBackStillRecordedOnFailure(ctx context.Context, migrator *migrate.Migrator, group *migrate.MigrationGroup, rollbackErr error, readTimeout time.Duration) (string, error) {
    names := migrationNamesOf(group)
    if 0 == len(names) || nil == rollbackErr {
        return "", nil
    }

    for _, name := range names {
        if true == strings.HasPrefix(rollbackErr.Error(), name+": down: ") {
            return "", nil
        }
    }

    readContext, cancelRead := context.WithTimeout(context.WithoutCancel(ctx), readTimeout)
    defer cancelRead()

    statuses, statusErr := migrator.MigrationsWithStatus(readContext)
    if nil != statusErr {
        return "", statusErr
    }

    recorded := make(map[string]struct{}, len(statuses))
    for _, migration := range statuses.Applied() {
        recorded[migration.Name] = struct{}{}
    }

    for index := len(names) - 1; 0 <= index; index-- {
        if _, isRecorded := recorded[names[index]]; true == isRecorded {
            return names[index], nil
        }
    }

    return "", nil
}
