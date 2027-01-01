package migrate

import (
    "context"
    "fmt"
    "time"

    "github.com/precision-soft/melody/integrations/bunorm/v4"
    clicontract "github.com/precision-soft/melody/v4/cli/contract"
    "github.com/precision-soft/melody/v4/cli/output"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/container/runtime"
    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
    "github.com/precision-soft/melody/v4/logging"
    loggingcontract "github.com/precision-soft/melody/v4/logging/contract"
    "github.com/uptrace/bun"
    "github.com/uptrace/bun/migrate"
)

type migrationUnlocker interface {
    Unlock(ctx context.Context) error
}

/* unlockMigrations reports a failed release both printed and returned, since a surviving lock row refuses every later migration. */
func unlockMigrations(ctx context.Context, unlocker migrationUnlocker, outputInstance *commandOutput, locksTable string, unlockCommand string, unlockTimeout time.Duration) error {
    /* an interrupted migration cancels the command context, and an unlock on it would leave the lock row behind */
    unlockContext, cancelUnlock := context.WithTimeout(context.WithoutCancel(ctx), unlockTimeout)
    defer cancelUnlock()

    if unlockErr := unlocker.Unlock(unlockContext); nil != unlockErr {
        heldLock := exception.NewError(
            "migrate: the migration lock could not be released and stays held in "+locksTable+", refusing every later migration on every replica until "+unlockCommand+" clears it: "+unlockErr.Error(),
            exceptioncontract.Context{
                "locksTable":    locksTable,
                "unlockCommand": unlockCommand,
            },
            unlockErr,
        )

        outputInstance.printError(heldLock)

        return heldLock
    }

    return nil
}

type baseCommand struct {
    migrations    *migrate.Migrations
    config        CommandConfig
    unlockTimeout time.Duration
}

func newBaseCommand(migrations *migrate.Migrations, config CommandConfig) baseCommand {
    if nil == migrations {
        exception.Panic(exception.NewError("bunorm migrate: migrations are nil at the command's construction", map[string]any{"argument": "migrations"}, nil))
    }

    if "" == config.ManagerFlagName {
        config.ManagerFlagName = DefaultManagerFlagName
    }

    if "" == config.CommandPrefix {
        config.CommandPrefix = DefaultCommandPrefix
    }

    if "" == config.ManagerRegistryServiceName {
        config.ManagerRegistryServiceName = DefaultManagerRegistryServiceName
    }

    return baseCommand{migrations: migrations, config: config, unlockTimeout: mustResolveUnlockTimeout(config)}
}

type migrationRun func(
    runtimeInstance containercontract.Runtime,
    commandContext *clicontract.CommandContext,
    outputInstance *commandOutput,
) error

/* run is the one entry of every command of this set; a panic outside a migration is rendered and re-raised to the cli kernel. */
func (instance *baseCommand) run(
    name string,
    runtimeInstance containercontract.Runtime,
    commandContext *clicontract.CommandContext,
    body migrationRun,
) (runErr error) {
    option, optionErr := instance.optionFromCommand(commandContext)
    if nil != optionErr {
        return optionErr
    }

    outputInstance := newCommandOutput(
        commandContext.Writer,
        commandContext.Args().Slice(),
        option,
    )

    startedAt := time.Now()
    defer func() {
        runErr = outputInstance.finishRun(name, startedAt, runErr, recover())
    }()

    return body(runtimeInstance, commandContext, outputInstance)
}

func (instance *baseCommand) resolveMigrator(
    runtimeInstance containercontract.Runtime,
    commandContext *clicontract.CommandContext,
    outputInstance *commandOutput,
) (*bun.DB, string, *migrate.Migrator, migrationTables, func(), error) {
    tables, tablesErr := resolveTables(runtimeInstance)
    if nil != tablesErr {
        return nil, "", nil, migrationTables{}, nil, tablesErr
    }

    database, managerName, releaseDatabase, databaseErr := instance.resolveDatabase(runtimeInstance, commandContext, outputInstance)
    if nil != databaseErr {
        return nil, "", nil, migrationTables{}, nil, databaseErr
    }

    migrator, migratorErr := instance.newMigrator(database, tables)
    if nil != migratorErr {
        releaseDatabase()

        return nil, "", nil, migrationTables{}, nil, migratorErr
    }

    return database, managerName, migrator, tables, releaseDatabase, nil
}

func (instance *baseCommand) printDatabaseIdentity(
    ctx context.Context,
    database *bun.DB,
    outputInstance *commandOutput,
) error {
    if false == outputInstance.wantsDetail() {
        return nil
    }

    identity, identityErr := fetchDatabaseIdentity(ctx, database)
    if nil != identityErr {
        return identityErr
    }

    if nil == identity {
        return nil
    }

    outputInstance.printDatabaseBlock(identity)
    outputInstance.newline()

    return nil
}

func (instance *baseCommand) managerFlag() clicontract.Flag {
    usage := "manager name (defaults to registry default)"
    if "" != instance.config.ManagerName {
        usage = "manager name (defaults to the pinned manager: " + instance.config.ManagerName + ")"
    }

    return &clicontract.StringFlag{
        Name:  instance.config.ManagerFlagName,
        Usage: usage,
        Value: "",
    }
}

func (instance *baseCommand) optionFromCommand(commandContext *clicontract.CommandContext) (output.Options, error) {
    return output.NormalizeOptions(output.ParseOptionsFromCommand(commandContext))
}

func (instance *baseCommand) resolveRegistry(runtimeInstance containercontract.Runtime) (*bunorm.ManagerRegistry, error) {
    return runtime.FromRuntime[*bunorm.ManagerRegistry](runtimeInstance, instance.config.ManagerRegistryServiceName)
}

/* the migration connection lifts the driver deadlines and recycles nothing, so its release must not outlive the run */
func (instance *baseCommand) resolveDatabase(
    runtimeInstance containercontract.Runtime,
    commandContext *clicontract.CommandContext,
    outputInstance *commandOutput,
) (*bun.DB, string, func(), error) {
    noRelease := func() {}

    registry, registryErr := instance.resolveRegistry(runtimeInstance)
    if nil != registryErr {
        return nil, "", noRelease, registryErr
    }

    managerName := commandContext.String(instance.config.ManagerFlagName)
    if "" == managerName {
        managerName = instance.config.ManagerName
    }

    definitionName := managerName
    if "" == definitionName {
        definitionName = registry.DefaultProviderDefinitionName()
    }

    /* the request pool's driver deadlines would cut a long DDL statement mid-statement */
    database, migrationDatabaseErr := registry.MigrationDatabase(runtimeInstance, definitionName)
    if nil != migrationDatabaseErr {
        return nil, "", noRelease, migrationDatabaseErr
    }

    label := managerName
    if "" == label {
        label = defaultManagerLabel
    }

    label = label + " (dedicated migration connection)"

    /* a migration connection shared with the name's pool belongs to the application and is not closed here */
    release := func() {
        if closeErr := registry.CloseMigrationDatabase(definitionName); nil != closeErr {
            outputInstance.printWarning("the dedicated migration connection did not close cleanly: " + closeErr.Error())
        }
    }

    return database, label, release, nil
}

func (instance *baseCommand) newMigrator(database *bun.DB, tables migrationTables) (*migrate.Migrator, error) {
    if nil == database {
        return nil, exception.NewError("bun database is nil", nil, nil)
    }

    if nil == instance.migrations {
        return nil, exception.NewError("migrations collection is nil", nil, nil)
    }

    return migrate.NewMigrator(
        database,
        recoveringMigrations(instance.migrations),
        migrate.WithMarkAppliedOnSuccess(true),
        migrate.WithTableName(tables.migrations),
        migrate.WithLocksTableName(tables.locks),
    ), nil
}

type migrationFunc = func(ctx context.Context, migrator *migrate.Migrator, migration *migrate.Migration) error

/* recoveringMigrations turns a migration panic into its error, so bun hands back the group it walked. */
func recoveringMigrations(source *migrate.Migrations) *migrate.Migrations {
    recovering := migrate.NewMigrations()
    for _, migration := range source.Sorted() {
        migration.Up = recoveringMigrationFunc(migration.Up, "up")
        migration.Down = recoveringMigrationFunc(migration.Down, "down")
        recovering.Add(migration)
    }

    return recovering
}

/* bun skips a nil Up or Down, so a nil one stays nil */
func recoveringMigrationFunc(function migrationFunc, direction string) migrationFunc {
    if nil == function {
        return nil
    }

    return func(ctx context.Context, migrator *migrate.Migrator, migration *migrate.Migration) (runErr error) {
        defer func() {
            recoveredValue := recover()
            if nil == recoveredValue {
                return
            }

            if exitError, isExitError := recoveredValue.(*exception.ExitError); true == isExitError && nil != exitError {
                panic(recoveredValue)
            }

            runErr = exception.NewError(
                "migration panicked",
                map[string]any{
                    "migration":      migration.Name,
                    "direction":      direction,
                    "recoveredType":  fmt.Sprintf("%T", recoveredValue),
                    "recoveredValue": fmt.Sprintf("%v", recoveredValue),
                },
                exception.PanicCause(recoveredValue),
            )
        }()

        /* on the way out, so a migration that runs others through the migrator it is handed is the last one, not the last of those */
        defer func() {
            if lastRun, isRecorded := ctx.Value(lastRunMigrationContextKey{}).(*string); true == isRecorded {
                *lastRun = migration.Name
            }
        }()

        return function(ctx, migrator, migration)
    }
}

type lastRunMigrationContextKey struct{}

/* withLastRunMigration hands back where the name of the last migration whose Up or Down ran is written: bun answers the walked group whole and does not say where the walk stopped */
func withLastRunMigration(ctx context.Context) (context.Context, *string) {
    lastRun := new(string)

    return context.WithValue(ctx, lastRunMigrationContextKey{}, lastRun), lastRun
}

/* recordedMigrations reads the migrations table past a done command context, since a stop is the commonest cause of the failure it is asked after */
func recordedMigrations(ctx context.Context, migrator *migrate.Migrator, readTimeout time.Duration) (map[string]struct{}, error) {
    readContext, cancelRead := context.WithTimeout(context.WithoutCancel(ctx), readTimeout)
    defer cancelRead()

    statuses, statusErr := migrator.MigrationsWithStatus(readContext)
    if nil != statusErr {
        return nil, statusErr
    }

    recorded := make(map[string]struct{}, len(statuses))
    for _, migration := range statuses.Applied() {
        recorded[migration.Name] = struct{}{}
    }

    return recorded, nil
}

/* defaultManagerLabel is what managerLabel answers when neither the flag nor the options name a manager: the registry's default, which is asked for by no name. */
const defaultManagerLabel = "<default>"

/* managerLabel answers the name the output labels a manager by — the --manager flag, else the pinned manager, else defaultManagerLabel — the same label resolveDatabase answers for a run that opens the connection, for a command that does not. */
func (instance *baseCommand) managerLabel(commandContext *clicontract.CommandContext) string {
    managerName := commandContext.String(instance.config.ManagerFlagName)
    if "" == managerName {
        managerName = instance.config.ManagerName
    }

    if "" == managerName {
        return defaultManagerLabel
    }

    return managerName
}

/* journal falls back to the emergency logger without filing an emergency record of its own. */
func (instance *baseCommand) journal(runtimeInstance containercontract.Runtime) loggingcontract.Logger {
    logger, resolveErr := runtime.FromRuntime[loggingcontract.Logger](runtimeInstance, logging.ServiceLogger)
    if nil != resolveErr || true == exception.IsNil(logger) {
        return logging.EmergencyLogger()
    }

    return logger
}

/* newFileMigrator is the migrator of a command that only writes a migration file: bun's generator never touches the database it is handed, so none is opened. */
func (instance *baseCommand) newFileMigrator() (*migrate.Migrator, error) {
    if nil == instance.migrations {
        return nil, exception.NewError("migrations collection is nil", nil, nil)
    }

    return migrate.NewMigrator(nil, instance.migrations), nil
}
