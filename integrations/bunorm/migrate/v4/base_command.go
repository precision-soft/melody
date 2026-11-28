package migrate

import (
    "context"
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

/* unlockMigrations reports a failed release both printed and returned, since a surviving lock row refuses every later migration and a command exiting 0 over it misleads the deploy script. The wrap names that the lock row stays held, its table and the unlock command that clears it; the bun error stays the cause, so errors.Is still reaches it. */
func unlockMigrations(ctx context.Context, unlocker migrationUnlocker, outputInstance *commandOutput, locksTable string, unlockCommand string, unlockTimeout time.Duration) error {
    /* the unlock must not ride the command context: an interrupted migration cancels it, the delete never reaches the database and the lock row survives, refusing every later migration until someone runs the unlock command */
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

/* newBaseCommand fills the config's left-out strings with their defaults and resolves UnlockTimeout once, so every command constructor takes CommandConfig{} as RegisterCommands does, and a value outside its rule panics where the command is built, naming the field. */
func newBaseCommand(migrations *migrate.Migrations, config CommandConfig) baseCommand {
    if "" == config.ManagerFlagName {
        config.ManagerFlagName = DefaultManagerFlagName
    }

    if "" == config.CommandPrefix {
        config.CommandPrefix = DefaultCommandPrefix
    }

    if "" == config.ManagerRegistryServiceId {
        config.ManagerRegistryServiceId = DefaultManagerRegistryServiceId
    }

    return baseCommand{migrations: migrations, config: config, unlockTimeout: mustResolveUnlockTimeout(config)}
}

type migrationRun func(
    runtimeInstance containercontract.Runtime,
    commandContext *clicontract.CommandContext,
    outputInstance *commandOutput,
) error

/* run is the one entry door of every command of this set: the parsed posture, the output, the timer and the recovery, so a panicking migration is the failure of its command, never the death of the process. */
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

/* resolveMigrator answers the database this command acts on, the manager it belongs to, the migrator over it, the two tables it reads, and the release the caller must defer; the tables are read before the database is opened, and a migrator that cannot be built still releases the database. */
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
    return runtime.FromRuntime[*bunorm.ManagerRegistry](runtimeInstance, instance.config.ManagerRegistryServiceId)
}

/* resolveDatabase answers the connection this command runs on, the label the output names it by, and the release its caller must defer, which releases the run's hold on the dedicated migration connection: that connection lifts the driver deadlines and recycles nothing, so it must not outlive the run. The release reports a failed close through the command's output as a warning, not as the verdict, and it runs before the json document is rendered, since the command defers it after the frame defers finish. */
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

    if nil == registry {
        return nil, "", noRelease, exception.NewError("manager registry service is nil", nil, nil)
    }

    managerName := commandContext.String(instance.config.ManagerFlagName)
    if "" == managerName {
        managerName = instance.config.ManagerName
    }

    definitionName := managerName
    if "" == definitionName {
        definitionName = registry.DefaultProviderDefinitionName()
    }

    /* the migration commands run on the provider's migration connection, opened under the run's runtime so a cancelled run refuses before the dial: the request pool carries driver deadlines sized for requests, and a DDL statement that legitimately runs past them is cut mid-statement */
    database, migrationDatabaseErr := registry.MigrationDatabase(runtimeInstance, definitionName)
    if nil != migrationDatabaseErr {
        return nil, "", noRelease, migrationDatabaseErr
    }

    label := managerName
    if "" == label {
        label = defaultManagerLabel
    }

    label = label + " (dedicated migration connection)"

    /* the release ends only the run's hold: the registry closes the migration connection with its last hold, and closes nothing for one it shares with the name's pool, which belongs to the application for as long as the registry does */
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
        instance.migrations,
        migrate.WithMarkAppliedOnSuccess(true),
        migrate.WithTableName(tables.migrations),
        migrate.WithLocksTableName(tables.locks),
    ), nil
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

/* journal answers the application's logger, resolved through the runtime so the scope's logger wins over the root's, and the emergency logger when the runtime carries none — a process that runs migrations without wiring a logger still has a journal of last resort. It resolves for itself rather than through the framework's LoggerFromRuntime, which files an emergency record of its own and answers nil where this door wants a fallback. */
func (instance *baseCommand) journal(runtimeInstance containercontract.Runtime) loggingcontract.Logger {
    logger, resolveErr := runtime.FromRuntime[loggingcontract.Logger](runtimeInstance, logging.ServiceLogger)
    if nil != resolveErr || true == isNilInterface(logger) {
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
