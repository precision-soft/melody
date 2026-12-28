package migrate

import (
    "context"
    "fmt"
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

func NewMigrateCommand(migrations *migrate.Migrations, config CommandConfig) *MigrateCommand {
    return &MigrateCommand{
        base: newBaseCommand(migrations, config),
    }
}

type MigrateCommand struct {
    base baseCommand
}

func (instance *MigrateCommand) Name() string {
    return instance.base.config.CommandPrefix + ":migrate"
}

func (instance *MigrateCommand) Description() string {
    return "Apply pending Bun migrations"
}

func (instance *MigrateCommand) Flags() []clicontract.Flag {
    return output.MergeFlags(
        output.StandardFlags(),
        []clicontract.Flag{
            instance.base.managerFlag(),
            &clicontract.BoolFlag{
                Name:  MigrateForceFlagName,
                Usage: "run although a migration of an earlier run ran but was not recorded, clearing its marker: pass it once its row was inserted in the migrations table or its change rolled back by hand",
            },
        },
    )
}

func (instance *MigrateCommand) Run(runtimeInstance containercontract.Runtime, commandContext *clicontract.CommandContext) error {
    return instance.base.run(instance.Name(), runtimeInstance, commandContext, instance.runMigrate)
}

func (instance *MigrateCommand) runMigrate(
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

    /* take the bun migration lock so two replicas running the migrate command during a rolling deploy cannot both compute the same pending set and double-apply a migration. */
    if lockErr := migrator.Lock(ctx); nil != lockErr {
        return lockRefusal(ctx, database, lockErr, managerName, tables, instance.base.config.CommandPrefix)
    }
    /* the unlock failure becomes the command's verdict only when the migration itself succeeded: a failed migration keeps its own error, with the unlock failure printed beside it */
    defer func() {
        unlockErr := unlockMigrations(ctx, migrator, outputInstance, tables.locks, instance.base.config.CommandPrefix+":unlock", instance.base.unlockTimeout)
        if nil == runErr && nil != unlockErr {
            runErr = unlockErr
        }
    }()

    if identityErr := instance.base.printDatabaseIdentity(ctx, database, outputInstance); nil != identityErr {
        return identityErr
    }

    if markerErr := clearRanNotRecordedMarkers(ctx, database, tables, managerName, commandContext.Bool(MigrateForceFlagName), outputInstance); nil != markerErr {
        return markerErr
    }

    group, migrateErr := migrator.Migrate(ctx)
    if nil != migrateErr {
        /* a group that fails part way has already applied everything before the migration that broke, and those are reported beside the failure, so the operator can choose between re-running and rolling back */
        names, ranNotRecorded := appliedNamesOnFailure(group, migrateErr)
        if "" != ranNotRecorded {
            /* a mark that landed and lost its answer is recorded: a second row by hand would outlive a rollback */
            if recorded, readErr := recordedMigrations(ctx, migrator, instance.base.unlockTimeout); nil == readErr {
                if _, isRecorded := recorded[ranNotRecorded]; true == isRecorded {
                    names, ranNotRecorded = append(names, ranNotRecorded), ""
                }
            }
        }

        printAppliedGroup(outputInstance, managerName, tables.migrations, group, names, ranNotRecorded)

        if "" != ranNotRecorded {
            writeRanNotRecordedMarker(ctx, database, tables, ranNotRecorded, outputInstance, instance.base.unlockTimeout)
        }

        return migrateErr
    }

    appliedCount := 0
    if nil != group {
        appliedCount = len(group.Migrations)
    }

    if 0 == appliedCount {
        outputInstance.printWarning("no pending migrations")
        return nil
    }

    groupString := groupLabel(group)

    /* a run that changed the schema says so on the plain text too, not only under the detail posture, labelled with the manager resolveDatabase computed */
    outputInstance.printTextSuccess(
        fmt.Sprintf(
            "applied %s to %s (group %s)",
            pluralizeMigrations(appliedCount),
            managerName,
            groupString,
        ),
    )

    if true == outputInstance.wantsDetail() {
        outputInstance.newline()

        outputInstance.printDetailsBlock(map[string]string{
            "manager": managerName,
            "group":   groupString,
            "applied": strconv.Itoa(appliedCount),
        })

        if nil != group && 0 < len(group.Migrations) {
            outputInstance.newline()
            outputInstance.printMigrationsBlock("applied", "APPLIED MIGRATIONS", migrationNamesOf(group))
        }
    }

    return nil
}

func migrationNamesOf(group *migrate.MigrationGroup) []string {
    if nil == group {
        return []string{}
    }

    names := make([]string, 0, len(group.Migrations))
    for _, migration := range group.Migrations {
        names = append(names, migration.Name)
    }

    return names
}

/* printAppliedGroup reports what a failed run had already applied, on both renderings: the text block an operator reads and the data of the machine document, which finish assembles from these same calls and hands over beside the error. It is silent for a run that landed nothing, so a failure on the first migration does not print an empty block claiming a partial state. A migration whose Up ran but whose mark failed is named apart, under "ranNotRecorded", with a warning not to run it again: its change is in the schema, and the migrations table does not say so; the run then writes its marker, which refuses the next run until --force clears it. */
func printAppliedGroup(outputInstance *commandOutput, managerName string, migrationsTable string, group *migrate.MigrationGroup, names []string, ranNotRecorded string) {
    if 0 == len(names) && "" == ranNotRecorded {
        return
    }

    outputInstance.printDetailsBlock(map[string]string{
        "manager": managerName,
        "group":   groupLabel(group),
        "applied": strconv.Itoa(len(names)),
    })

    if 0 < len(names) {
        outputInstance.printMigrationsBlock("applied", "APPLIED MIGRATIONS", names)
    }

    if "" != ranNotRecorded {
        outputInstance.printMigrationsBlock("ranNotRecorded", "RAN BUT NOT RECORDED", []string{ranNotRecorded})
        outputInstance.printWarning(ranNotRecorded + " ran but was not recorded in " + migrationsTable + ": do not run it again; check that its row is still missing and insert it in " + migrationsTable + ", or roll its change back by hand")
    }
}

/* appliedNamesOnFailure answers the migrations of a broken run that landed and are recorded, every one of the group but the last, since bun fixes the group up to and including the migration it attempts; the migrator is built WithMarkAppliedOnSuccess, so these are exactly the names the migrations table carries. The last is answered apart when its Up ran and only its mark failed: bun prefixes the failure of an Up with "<name>: up: " and returns the failure of the mark bare, its one stable signal at v1.2.17, which has no typed error for either. */
func appliedNamesOnFailure(group *migrate.MigrationGroup, migrateErr error) ([]string, string) {
    names := migrationNamesOf(group)
    if 0 == len(names) {
        return names, ""
    }

    last := names[len(names)-1]
    recorded := names[:len(names)-1]

    if nil != migrateErr && false == strings.HasPrefix(migrateErr.Error(), last+": up: ") {
        return recorded, last
    }

    return recorded, ""
}

var _ clicontract.Command = (*MigrateCommand)(nil)

/* ranNotRecordedMarker is a row of the locks table, beside bun's lock row, that names a migration whose Up ran and whose mark failed, or whose Down ran and whose un-mark failed: the next run reads it, so it survives the process that saw the failure */
type ranNotRecordedMarker struct {
    Id        int64  `bun:"id,pk,autoincrement"`
    TableName string `bun:"table_name,unique"`
}

func ranNotRecordedMarkerPrefix(migrationsTable string) string {
    return ranNotRecordedMarkerNamePrefix + migrationsTable + ":"
}

func rolledBackStillRecordedMarkerPrefix(migrationsTable string) string {
    return rolledBackStillRecordedMarkerNamePrefix + migrationsTable + ":"
}

/* writeRanNotRecordedMarker records the migration for the next run; a marker that cannot be written leaves the warning the only record, and says so */
func writeRanNotRecordedMarker(ctx context.Context, database bun.IDB, tables migrationTables, migrationName string, outputInstance *commandOutput, markerTimeout time.Duration) {
    writeStandingMarker(ctx, database, tables, ranNotRecordedMarkerPrefix(tables.migrations)+migrationName, migrationName, outputInstance, markerTimeout)
}

func writeStandingMarker(ctx context.Context, database bun.IDB, tables migrationTables, markerName string, migrationName string, outputInstance *commandOutput, markerTimeout time.Duration) {
    marker := &ranNotRecordedMarker{TableName: markerName}

    /* the marker must not ride the command context: a stop that cancels it between the change and the mark is the commonest cause of the failed mark, and the insert would fail for the same reason */
    markerContext, cancelMarker := context.WithTimeout(context.WithoutCancel(ctx), markerTimeout)
    defer cancelMarker()

    if _, insertErr := database.NewInsert().Model(marker).ModelTableExpr(tables.locks).Exec(markerContext); nil != insertErr {
        outputInstance.printWarning("the marker of " + migrationName + " could not be written in " + tables.locks + ", so the next run will not refuse to go on: " + insertErr.Error())
    }
}

/* standingMarkers are the markers an earlier run left on one migrations table: the migrations that ran but were not recorded and those rolled back but still recorded */
type standingMarkers struct {
    rows                    []string
    ranNotRecorded          []string
    rolledBackStillRecorded []string
}

func (instance standingMarkers) empty() bool {
    return 0 == len(instance.rows)
}

/* remedy names every standing marker with what the operator does about it before running again */
func (instance standingMarkers) remedy(migrationsTable string) string {
    parts := make([]string, 0, 2)
    if 0 < len(instance.ranNotRecorded) {
        parts = append(parts, strings.Join(instance.ranNotRecorded, ", ")+" ran but was not recorded in "+migrationsTable+" by an earlier run; insert its row in "+migrationsTable+" or roll its change back by hand")
    }
    if 0 < len(instance.rolledBackStillRecorded) {
        parts = append(parts, strings.Join(instance.rolledBackStillRecorded, ", ")+" was rolled back by an earlier run but its row stayed in "+migrationsTable+"; delete its row from "+migrationsTable+" or apply its change again by hand")
    }

    return strings.Join(parts, "; ")
}

func (instance standingMarkers) migrations() []string {
    return append(append([]string{}, instance.ranNotRecorded...), instance.rolledBackStillRecorded...)
}

func readStandingMarkers(ctx context.Context, database bun.IDB, tables migrationTables, managerName string) (standingMarkers, error) {
    ranPrefix := ranNotRecordedMarkerPrefix(tables.migrations)
    rolledBackPrefix := rolledBackStillRecordedMarkerPrefix(tables.migrations)

    candidates := make([]string, 0)
    selectErr := database.NewSelect().
        TableExpr(tables.locks).
        Column("table_name").
        Where("? LIKE ?", bun.Ident("table_name"), ranPrefix+"%").
        WhereOr("? LIKE ?", bun.Ident("table_name"), rolledBackPrefix+"%").
        Scan(ctx, &candidates)
    if nil != selectErr {
        return standingMarkers{}, exception.NewError(
            "migrate: the markers of migrations that ran but were not recorded could not be read",
            exceptioncontract.Context{"manager": managerName, "locksTable": tables.locks},
            selectErr,
        )
    }

    markers := standingMarkers{}
    for _, candidate := range candidates {
        if true == strings.HasPrefix(candidate, ranPrefix) {
            markers.rows = append(markers.rows, candidate)
            markers.ranNotRecorded = append(markers.ranNotRecorded, strings.TrimPrefix(candidate, ranPrefix))
            continue
        }

        if true == strings.HasPrefix(candidate, rolledBackPrefix) {
            markers.rows = append(markers.rows, candidate)
            markers.rolledBackStillRecorded = append(markers.rolledBackStillRecorded, strings.TrimPrefix(candidate, rolledBackPrefix))
        }
    }

    return markers, nil
}

/* clearRanNotRecordedMarkers refuses the run while a migration of an earlier run stands as ran but not recorded or as rolled back but still recorded, naming it, since going on is what its warning forbids; under the force flag it deletes the markers and the run goes on */
func clearRanNotRecordedMarkers(ctx context.Context, database bun.IDB, tables migrationTables, managerName string, force bool, outputInstance *commandOutput) error {
    markers, readErr := readStandingMarkers(ctx, database, tables, managerName)
    if nil != readErr {
        return readErr
    }

    if true == markers.empty() {
        return nil
    }

    migrationNames := markers.migrations()

    if false == force {
        return exception.NewError(
            "migrate: "+markers.remedy(tables.migrations)+", then run again with --"+MigrateForceFlagName,
            exceptioncontract.Context{
                "manager":         managerName,
                "migrations":      migrationNames,
                "migrationsTable": tables.migrations,
                "locksTable":      tables.locks,
                "flag":            MigrateForceFlagName,
            },
            nil,
        )
    }

    if _, deleteErr := database.NewDelete().Model((*ranNotRecordedMarker)(nil)).ModelTableExpr(tables.locks).Where("? IN (?)", bun.Ident("table_name"), bun.In(markers.rows)).Exec(ctx); nil != deleteErr {
        return exception.NewError(
            "migrate: the markers of migrations that ran but were not recorded could not be cleared",
            exceptioncontract.Context{"manager": managerName, "locksTable": tables.locks, "migrations": migrationNames},
            deleteErr,
        )
    }

    outputInstance.printWarning("cleared the standing marker of " + strings.Join(migrationNames, ", ") + " under --" + MigrateForceFlagName)

    return nil
}

/* lockRefusal answers a migration lock bun could not take. bun files every failure of its lock insert under one "already locked" text, a held lock, a missing locks table, a refused connection and a cancelled context alike, so the refusal asks which it was: a cancelled context first, then the locks table itself. Only a lock row present is answered as held, with the unlock command named, since that remedy is wrong for every other cause. bun's error stays the cause on every branch, so errors.Is still reaches it. */
func lockRefusal(ctx context.Context, database bun.IDB, lockErr error, managerName string, tables migrationTables, commandPrefix string) error {
    locksTable := tables.locks

    if ctxErr := ctx.Err(); nil != ctxErr {
        return exception.NewError(
            "migrate: taking the migration lock was cancelled",
            exceptioncontract.Context{"manager": managerName},
            lockErr,
        )
    }

    /* the locks table also holds the markers and the locks of other migration sets, so only bun's own row, keyed by this set's migrations table, reads as held */
    heldLocks, probeErr := database.NewSelect().TableExpr(locksTable).Where("? = ?", bun.Ident("table_name"), tables.migrations).Count(ctx)
    if nil != probeErr {
        return exception.NewError(
            "migrate: the migration lock could not be taken; the locks table is missing or unreachable, and a database whose tables were never created needs "+commandPrefix+":init",
            exceptioncontract.Context{
                "manager":     managerName,
                "locksTable":  locksTable,
                "probeError":  probeErr.Error(),
                "initCommand": commandPrefix + ":init",
            },
            lockErr,
        )
    }

    if 0 < heldLocks {
        return exception.NewError(
            "migrate: the migration lock is held; another migration is running, or a crashed one left it behind",
            exceptioncontract.Context{
                "manager":       managerName,
                "locksTable":    locksTable,
                "unlockCommand": commandPrefix + ":unlock",
            },
            lockErr,
        )
    }

    return exception.NewError(
        "migrate: the migration lock could not be taken",
        exceptioncontract.Context{
            "manager":    managerName,
            "locksTable": locksTable,
        },
        lockErr,
    )
}

/* groupLabel spells a migration group by its bare id, the one spelling of the machine document's details.group on every path, success and failure alike, and of the text lines; a run with no group answers "<none>" */
func groupLabel(group *migrate.MigrationGroup) string {
    if nil == group {
        return "<none>"
    }

    return strconv.FormatInt(group.ID, 10)
}
