package cli

import (
    "errors"
    "fmt"
    "io"
    "os"

    "github.com/go-sql-driver/mysql"
    melodyaudit "github.com/precision-soft/melody/integrations/bunorm/v4/audit"
    "github.com/precision-soft/melody/integrations/outbox/v4"
    "github.com/precision-soft/melody/v4/.example/migration"
    "github.com/precision-soft/melody/v4/.example/persistence"
    "github.com/precision-soft/melody/v4/.example/repository"
    examplesecurity "github.com/precision-soft/melody/v4/.example/security"
    "github.com/precision-soft/melody/v4/.example/service"
    melodyclicontract "github.com/precision-soft/melody/v4/cli/contract"
    melodyconfig "github.com/precision-soft/melody/v4/config"
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
    melodyruntime "github.com/precision-soft/melody/v4/container/runtime"
    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
    melodystorage "github.com/precision-soft/melody/v4/storage"
    melodystoragecontract "github.com/precision-soft/melody/v4/storage/contract"
)

const (
    DatabaseResetFlagForce              = "force"
    DatabaseResetFlagConfirmEnvironment = "confirm-environment"
)

/* DatabaseResetCommand brings the example's databases back to a fresh volume's state. */
type DatabaseResetCommand struct {
    environment string
}

/* NewDatabaseResetCommand takes the running environment: outside development a forced reset also names it through --confirm-environment. */
func NewDatabaseResetCommand(environment string) *DatabaseResetCommand {
    return &DatabaseResetCommand{environment: environment}
}

func (instance *DatabaseResetCommand) Name() string {
    return "example:db:reset"
}

func (instance *DatabaseResetCommand) Description() string {
    return "drops this example's schema, applies it again and reseeds it (requires --force)"
}

/* Flags declares --force because the command destroys every row this example holds. Without it the command says what it would do and exits zero, which is what makes a mistyped invocation harmless. */
func (instance *DatabaseResetCommand) Flags() []melodyclicontract.Flag {
    return []melodyclicontract.Flag{
        &melodyclicontract.BoolFlag{
            Name:  DatabaseResetFlagForce,
            Usage: "actually perform the reset; without it the command only prints what it would drop",
        },
        &melodyclicontract.StringFlag{
            Name:  DatabaseResetFlagConfirmEnvironment,
            Usage: "outside development, the running environment's name, required beside --force",
        },
    }
}

func (instance *DatabaseResetCommand) Run(runtimeInstance melodycontainercontract.Runtime, commandContext *melodyclicontract.CommandContext) (runErr error) {
    storage, resolveErr := melodyruntime.FromRuntime[*persistence.CatalogStorage](
        runtimeInstance,
        persistence.ServiceCatalogStorage,
    )
    if nil != resolveErr {
        return resolveErr
    }

    /* resolved before the plan is printed, since the plan names the archive's tables */
    archiveStorage, archiveResolveErr := melodyruntime.FromRuntime[*persistence.ArchiveStorage](
        runtimeInstance,
        persistence.ServiceArchiveStorage,
    )
    if nil != archiveResolveErr {
        return archiveResolveErr
    }

    /* registered in every environment so the command surface is stable; refused only when neither database is wired */
    if false == storage.IsPersistent() && false == archiveStorage.IsPersistent() {
        return exception.NewError(
            "the example has no database configured, so there is nothing to reset",
            nil,
            nil,
        )
    }

    /* the output is the list of what is about to be destroyed, so a nil writer prints to stdout */
    writer := commandContext.Writer
    if nil == writer {
        writer = os.Stdout
    }

    /* the token store's namespace on redis is resolved before the plan is printed, because the plan says whether the device tokens of the removed accounts are released or stay in a server's own memory */
    tokenNamespace := examplesecurity.TokenNamespaceFromResolver(runtimeInstance.Context(), runtimeInstance.Scope())

    printDatabaseResetPlan(writer, storage, archiveStorage, tokenNamespace)

    if false == commandContext.Bool(DatabaseResetFlagForce) {
        fmt.Fprintln(writer, "nothing was touched; pass --force to perform the reset")

        return nil
    }

    if refusal := instance.refuseAnUnconfirmedEnvironment(commandContext.String(DatabaseResetFlagConfirmEnvironment)); nil != refusal {
        return refusal
    }

    /* resolved before the first drop and cleared on every exit, since a failed reset leaves the cache holding rows the database lost */
    cacheInstance, cacheErr := resolveCache(runtimeInstance)
    if nil != cacheErr {
        return cacheErr
    }

    cacheCleared := false
    clearTheCache := func() error {
        cacheCleared = true

        if clearErr := clearResolvedCache(runtimeInstance, cacheInstance, writer, "database reset"); nil != clearErr {
            return clearErr
        }

        return clearStores(runtimeInstance, writer, "database reset")
    }

    defer func() {
        if nil == runErr || true == cacheCleared {
            return
        }

        if clearErr := clearTheCache(); nil != clearErr {
            runErr = errors.Join(runErr, clearErr)
        }
    }()

    /* the runtime's context, not a background one: the drops run under the same signal every other command of this application honours, so an operator's interrupt is not the one thing a reset ignores */
    ctx := runtimeInstance.Context()

    /* the catalogue is reset whole before the archive, so an archive refusal cannot leave an empty catalogue behind */
    if true == storage.IsPersistent() {
        /* the pictures go under the migration lock and before the rows that name them, so a store that refuses leaves the catalogue untouched and a reset refused at the lock deletes no picture */
        picturesDeleted := false
        pictureCount := 0
        var pictureErr error
        resetErr := migration.ResetWith(ctx, storage.Database(), func() error {
            pictureCount, pictureErr = deleteProductPictures(runtimeInstance, storage)
            picturesDeleted = nil == pictureErr

            return pictureErr
        })
        if nil != pictureErr {
            /* the reset's error carries the picture failure and a failed lock release joined to it */
            return databaseResetStepFailure("deleting the products' pictures from the object store", "catalogue", databaseLocationLabel(storage.Location()), resetErr)
        }

        if true == picturesDeleted {
            fmt.Fprintf(writer, "catalogue reset: %d product pictures were deleted from the object store\n", pictureCount)
        }

        if nil != resetErr {
            return databaseResetStepFailure("dropping and recreating the schema", "catalogue", databaseLocationLabel(storage.Location()), resetErr)
        }

        fmt.Fprintln(writer, "catalogue reset: the schema was dropped and recreated on "+databaseLocationLabel(storage.Location()))

        /* the reseed hands the account identifiers out again, so their tokens go before anything can fail */
        if nil != tokenNamespace {
            released, releaseErr := tokenNamespace.Clear(runtimeInstance)
            if nil != releaseErr {
                return databaseResetStepFailure("releasing the device tokens of the removed accounts", "catalogue", databaseLocationLabel(storage.Location()), releaseErr)
            }

            fmt.Fprintf(writer, "catalogue reset: the token store released %d keys, every device token and revocation generation of the removed accounts, so a bearer token minted before the reset is refused under the incarnation a later read creates\n", released)
        }

        if trailErr := clearAuditTrail(runtimeInstance, storage); nil != trailErr {
            return databaseResetStepFailure("emptying the audit trail", "catalogue", databaseLocationLabel(storage.Location()), trailErr)
        }

        fmt.Fprintln(writer, "catalogue reset: the audit trail was emptied")

        if outboxErr := clearOutbox(runtimeInstance, storage); nil != outboxErr {
            return databaseResetStepFailure("emptying the outbox", "catalogue", databaseLocationLabel(storage.Location()), outboxErr)
        }

        fmt.Fprintln(writer, "catalogue reset: the outbox was emptied")

        /* one audited operation, so the trail names the console run as the reseed's actor */
        actor := service.ActorFromRuntime(runtimeInstance)
        seedCtx, _, transactionErr := melodyaudit.BeginTransaction(persistence.WithActor(ctx, actor), storage.Database(), melodyaudit.TransactionOptions{Actor: actor, Extras: map[string]any{"command": instance.Name()}})
        if nil != transactionErr {
            return databaseResetStepFailure("opening the audit transaction of the reseed", "catalogue", databaseLocationLabel(storage.Location()), transactionErr)
        }

        if seedErr := repository.SeedAll(melodyruntime.WithContext(runtimeInstance, seedCtx)); nil != seedErr {
            return databaseResetStepFailure("reseeding the nomenclature", "catalogue", databaseLocationLabel(storage.Location()), seedErr)
        }

        fmt.Fprintln(writer, "catalogue reset: the nomenclature was reseeded")

        /* cleared before the archive, so a refused archive leaves no removed account authenticating from the cache */
        if clearErr := clearTheCache(); nil != clearErr {
            if true == archiveStorage.IsPersistent() {
                return exception.NewError("database reset: clearing the cache did not complete; the catalogue was reset and the archive was not touched", nil, clearErr)
            }

            return clearErr
        }
    }

    /* skipped, not refused, when no archive is wired */
    if true == archiveStorage.IsPersistent() {
        if archiveResetErr := migration.ResetArchive(ctx, archiveStorage.Database()); nil != archiveResetErr {
            return databaseResetStepFailure("dropping and recreating the reading archive", "archive", databaseLocationLabel(archiveStorage.Location()), archiveResetErr)
        }

        fmt.Fprintln(writer, "archive reset: the reading archive was dropped and recreated on "+databaseLocationLabel(archiveStorage.Location()))
    }

    /* cleared without a catalogue too, so a reset leaves the same state whichever halves are wired */
    if false == storage.IsPersistent() {
        if clearErr := clearTheCache(); nil != clearErr {
            return clearErr
        }
    }

    return nil
}

/* the cli engine echoes the message alone, so it names the step and the database */
func databaseResetStepFailure(step string, database string, location string, cause error) error {
    return exception.NewError(
        "database reset: "+step+" did not complete on the "+database+" database at "+location,
        exceptioncontract.Context{"step": step, "database": database, "location": location},
        cause,
    )
}

/* a list, so a test reads what the reset says it will destroy without capturing a stream */
func databaseResetPlanLineList(storage *persistence.CatalogStorage, archiveStorage *persistence.ArchiveStorage, tokenNamespace *examplesecurity.TokenNamespace) []string {
    lineList := []string{"example:db:reset would drop and recreate:"}

    if true == storage.IsPersistent() {
        lineList = append(lineList, "on the catalogue database at "+databaseLocationLabel(storage.Location())+":")

        for _, table := range migration.SchemaTableNameList() {
            lineList = append(lineList, "  - "+table)
        }

        lineList = append(
            lineList,
            "  - the bun bookkeeping tables, so an older set's rows go with them",
            fmt.Sprintf("  - the rows of %s and %s, which this application wrote", persistence.AuditTable, melodyaudit.DefaultTransactionTable),
            fmt.Sprintf("  - the rows of %s, the notices still waiting for the relay", outbox.DefaultTableName),
            "  - the product pictures the products name, in the object store under product/",
        )

        /* a console command cannot reach a server's own memory, so the plan says those tokens stay */
        if nil != tokenNamespace {
            lineList = append(lineList, "  - every device token and revocation generation of the token store on the shared redis, since the accounts they name are removed; a bearer token minted before the reset is refused afterwards")
        } else {
            lineList = append(lineList, "  the device tokens live in the running server's own memory (no REDIS_ADDRESS): they stay valid there until it restarts")
        }

        lineList = append(lineList, "  and then reseed the nomenclature and clear the cache, the welcome email store and the product view store")
    }

    /* read from the archive set's own list so a new table cannot be left out, and named only when this environment wires an archive */
    if true == archiveStorage.IsPersistent() {
        lineList = append(lineList, "on the archive database at "+databaseLocationLabel(archiveStorage.Location())+":")

        for _, table := range migration.ArchiveTableNameList() {
            lineList = append(lineList, "  - "+table)
        }
    }

    /* without a catalogue half the plan names the clear on its own line */
    if false == storage.IsPersistent() {
        lineList = append(lineList, "and then clear the cache, the welcome email store and the product view store")
    }

    return lineList
}

func databaseLocationLabel(location string) string {
    if "" == location {
        return "an unnamed location"
    }

    return location
}

func (instance *DatabaseResetCommand) refuseAnUnconfirmedEnvironment(confirmedEnvironment string) error {
    if melodyconfig.EnvironmentDevelopment == instance.environment || instance.environment == confirmedEnvironment {
        return nil
    }

    return exception.NewError(
        "outside development the reset also asks for --"+DatabaseResetFlagConfirmEnvironment+"="+instance.environment+"; nothing was touched",
        exceptioncontract.Context{"environment": instance.environment, "confirmedEnvironment": confirmedEnvironment},
        nil,
    )
}

func printDatabaseResetPlan(writer io.Writer, storage *persistence.CatalogStorage, archiveStorage *persistence.ArchiveStorage, tokenNamespace *examplesecurity.TokenNamespace) {
    for _, line := range databaseResetPlanLineList(storage, archiveStorage, tokenNamespace) {
        fmt.Fprintln(writer, line)
    }
}

/* clearAuditTrail deletes rows rather than dropping tables, since the schema is the registry's. */
func clearAuditTrail(runtimeInstance melodycontainercontract.Runtime, storage *persistence.CatalogStorage) error {
    if schemaErr := storage.EnsureAuditSchema(runtimeInstance); nil != schemaErr {
        return schemaErr
    }

    for _, table := range []string{persistence.AuditTable, melodyaudit.DefaultTransactionTable} {
        if _, execErr := storage.Database().ExecContext(runtimeInstance.Context(), "DELETE FROM `"+table+"`"); nil != execErr {
            return execErr
        }
    }

    return nil
}

/* clearOutbox empties the outbox table the store's boot creates; a table the boot never created holds nothing to deliver */
func clearOutbox(runtimeInstance melodycontainercontract.Runtime, storage *persistence.CatalogStorage) error {
    _, execErr := storage.Database().ExecContext(runtimeInstance.Context(), "DELETE FROM `"+outbox.DefaultTableName+"`")

    var mysqlErr *mysql.MySQLError
    if true == errors.As(execErr, &mysqlErr) && mysqlTableMissingErrorNumber == mysqlErr.Number {
        return nil
    }

    return execErr
}

/* deleteProductPictures deletes from the object store every picture a product names and answers how many; a product table the schema never created names none */
func deleteProductPictures(runtimeInstance melodycontainercontract.Runtime, storage *persistence.CatalogStorage) (int, error) {
    rows, queryErr := storage.Database().QueryContext(runtimeInstance.Context(), "SELECT `picture_key` FROM `"+migration.ProductTableName+"` WHERE `picture_key` IS NOT NULL")

    var mysqlErr *mysql.MySQLError
    if true == errors.As(queryErr, &mysqlErr) && mysqlTableMissingErrorNumber == mysqlErr.Number {
        return 0, nil
    }
    if nil != queryErr {
        return 0, queryErr
    }
    defer rows.Close()

    pictureKeyList := []string{}
    for rows.Next() {
        pictureKey := ""
        if scanErr := rows.Scan(&pictureKey); nil != scanErr {
            return 0, scanErr
        }

        pictureKeyList = append(pictureKeyList, pictureKey)
    }
    if rowsErr := rows.Err(); nil != rowsErr {
        return 0, rowsErr
    }

    if 0 == len(pictureKeyList) {
        return 0, nil
    }

    pictureStorage, resolveErr := melodystorage.FromRuntime(runtimeInstance)
    if nil != resolveErr {
        return 0, resolveErr
    }

    for _, pictureKey := range pictureKeyList {
        deleteErr := pictureStorage.Delete(pictureKey, melodystoragecontract.DeleteOptions{})
        if nil != deleteErr && false == exception.ChainIs(deleteErr, melodystoragecontract.ErrObjectNotFound) {
            return 0, deleteErr
        }
    }

    return len(pictureKeyList), nil
}

/* mysqlTableMissingErrorNumber is ER_NO_SUCH_TABLE */
const mysqlTableMissingErrorNumber = 1146

var _ melodyclicontract.Command = (*DatabaseResetCommand)(nil)
