package cli

import (
    "errors"
    "fmt"
    "io"
    "os"
    "strings"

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

type DatabaseResetCommand struct {
    environment string
}

func NewDatabaseResetCommand(environment string) *DatabaseResetCommand {
    return &DatabaseResetCommand{environment: environment}
}

func (instance *DatabaseResetCommand) Name() string {
    return "example:db:reset"
}

func (instance *DatabaseResetCommand) Description() string {
    return "drops this example's schema, applies it again and reseeds it (requires --force)"
}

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

    archiveStorage, archiveResolveErr := melodyruntime.FromRuntime[*persistence.ArchiveStorage](
        runtimeInstance,
        persistence.ServiceArchiveStorage,
    )
    if nil != archiveResolveErr {
        return archiveResolveErr
    }

    if false == storage.IsPersistent() && false == archiveStorage.IsPersistent() {
        return exception.NewError(
            "the example has no database configured, so there is nothing to reset",
            nil,
            nil,
        )
    }

    writer := commandContext.Writer
    if nil == writer {
        writer = os.Stdout
    }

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

    ctx := runtimeInstance.Context()

    /* the catalogue is reset whole before the archive, so an archive refusal cannot leave an empty catalogue behind */
    if true == storage.IsPersistent() {
        /* keys read before the drop, pictures deleted after: a failure in between leaves orphan pictures, never a product naming a deleted one */
        pictureKeyList := []string{}
        var pictureListErr error
        var lockedStepErr error
        resetErr := migration.ResetWith(ctx, storage.Database(), migration.ResetSteps{
            BeforeDrop: func() error {
                pictureKeyList, pictureListErr = productPictureKeyList(runtimeInstance, storage)

                return pictureListErr
            },
            /* before the marker and the lock go, so a process booting meanwhile waits instead of seeding rows this reset deletes */
            AfterMigrate: func() error {
                fmt.Fprintln(writer, "catalogue reset: the schema was dropped and recreated on "+databaseLocationLabel(storage.Location()))

                lockedStepErr = instance.refillCatalogue(runtimeInstance, storage, tokenNamespace, writer)

                return lockedStepErr
            },
        })
        if nil != pictureListErr {
            return databaseResetStepFailure("listing the products' pictures", "catalogue", databaseLocationLabel(storage.Location()), resetErr)
        }

        if nil != lockedStepErr {
            printPicturesLeft(writer, pictureKeyList)

            return resetErr
        }

        if nil != resetErr {
            printPicturesLeft(writer, pictureKeyList)

            return databaseResetStepFailure("dropping and recreating the schema", "catalogue", databaseLocationLabel(storage.Location()), resetErr)
        }

        deletedCount, pictureErr := deleteProductPictures(runtimeInstance, pictureKeyList)
        if nil != pictureErr {
            printPicturesLeft(writer, pictureKeyList[deletedCount:])

            return exception.NewError(
                "database reset: deleting the products' pictures from the object store did not complete; the catalogue was reset, so the pictures left name no product, and the archive was not touched",
                exceptioncontract.Context{"step": "deleting the products' pictures", "deletedCount": deletedCount, "leftCount": len(pictureKeyList) - deletedCount},
                pictureErr,
            )
        }

        fmt.Fprintf(writer, "catalogue reset: %d product pictures were deleted from the object store\n", deletedCount)

        /* cleared before the archive, so a refused archive leaves no removed account authenticating from the cache */
        if clearErr := clearTheCache(); nil != clearErr {
            if true == archiveStorage.IsPersistent() {
                return exception.NewError("database reset: clearing the cache did not complete; the catalogue was reset and the archive was not touched", nil, clearErr)
            }

            return clearErr
        }
    }

    if true == archiveStorage.IsPersistent() {
        if archiveResetErr := migration.ResetArchive(ctx, archiveStorage.Database()); nil != archiveResetErr {
            return databaseResetStepFailure("dropping and recreating the reading archive", "archive", databaseLocationLabel(archiveStorage.Location()), archiveResetErr)
        }

        fmt.Fprintln(writer, "archive reset: the reading archive was dropped and recreated on "+databaseLocationLabel(archiveStorage.Location()))
    }

    if false == storage.IsPersistent() {
        if clearErr := clearTheCache(); nil != clearErr {
            return clearErr
        }
    }

    return nil
}

func (instance *DatabaseResetCommand) refillCatalogue(runtimeInstance melodycontainercontract.Runtime, storage *persistence.CatalogStorage, tokenNamespace *examplesecurity.TokenNamespace, writer io.Writer) error {
    location := databaseLocationLabel(storage.Location())

    /* the reseed hands the account identifiers out again, so their tokens go before anything can fail */
    if nil != tokenNamespace {
        released, releaseErr := tokenNamespace.Clear(runtimeInstance)
        if nil != releaseErr {
            return databaseResetStepFailure("releasing the device tokens of the removed accounts", "catalogue", location, releaseErr)
        }

        fmt.Fprintf(writer, "catalogue reset: the token store released %d keys, every device token and revocation generation of the removed accounts, so a bearer token minted before the reset is refused under the incarnation a later read creates\n", released)
    }

    if trailErr := clearAuditTrail(runtimeInstance, storage); nil != trailErr {
        return databaseResetStepFailure("emptying the audit trail", "catalogue", location, trailErr)
    }

    fmt.Fprintln(writer, "catalogue reset: the audit trail was emptied")

    if outboxErr := clearOutbox(runtimeInstance, storage); nil != outboxErr {
        return databaseResetStepFailure("emptying the outbox", "catalogue", location, outboxErr)
    }

    fmt.Fprintln(writer, "catalogue reset: the outbox was emptied")

    actor := service.ActorFromRuntime(runtimeInstance)
    seedTransaction, transactionErr := melodyaudit.BeginTransaction(melodyruntime.WithContext(runtimeInstance, persistence.WithActor(runtimeInstance.Context(), actor)), storage.Database(), melodyaudit.TransactionOptions{Actor: actor, Extras: map[string]any{"command": instance.Name()}})
    if nil != transactionErr {
        return databaseResetStepFailure("opening the audit transaction of the reseed", "catalogue", location, transactionErr)
    }

    if seedErr := repository.SeedAll(seedTransaction.Runtime); nil != seedErr {
        return databaseResetStepFailure("reseeding the nomenclature", "catalogue", location, seedErr)
    }

    fmt.Fprintln(writer, "catalogue reset: the nomenclature was reseeded")

    return nil
}

func databaseResetStepFailure(step string, database string, location string, cause error) error {
    return exception.NewError(
        "database reset: "+step+" did not complete on the "+database+" database at "+location,
        exceptioncontract.Context{"step": step, "database": database, "location": location},
        cause,
    )
}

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

        if nil != tokenNamespace {
            lineList = append(lineList, "  - every device token and revocation generation of the token store on the shared redis, since the accounts they name are removed; a bearer token minted before the reset is refused afterwards")
        } else {
            lineList = append(lineList, "  the device tokens live in the running server's own memory (no REDIS_ADDRESS): they stay valid there until it restarts")
        }

        lineList = append(lineList, "  and then reseed the nomenclature and clear the cache, the welcome email store and the product view store")
    }

    if true == archiveStorage.IsPersistent() {
        lineList = append(lineList, "on the archive database at "+databaseLocationLabel(archiveStorage.Location())+":")

        for _, table := range migration.ArchiveTableNameList() {
            lineList = append(lineList, "  - "+table)
        }
    }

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

func clearOutbox(runtimeInstance melodycontainercontract.Runtime, storage *persistence.CatalogStorage) error {
    _, execErr := storage.Database().ExecContext(runtimeInstance.Context(), "DELETE FROM `"+outbox.DefaultTableName+"`")

    var mysqlErr *mysql.MySQLError
    if true == errors.As(execErr, &mysqlErr) && mysqlTableMissingErrorNumber == mysqlErr.Number {
        return nil
    }

    return execErr
}

func productPictureKeyList(runtimeInstance melodycontainercontract.Runtime, storage *persistence.CatalogStorage) ([]string, error) {
    rows, queryErr := storage.Database().QueryContext(runtimeInstance.Context(), "SELECT `picture_key` FROM `"+migration.ProductTableName+"` WHERE `picture_key` IS NOT NULL")

    var mysqlErr *mysql.MySQLError
    if true == errors.As(queryErr, &mysqlErr) && mysqlTableMissingErrorNumber == mysqlErr.Number {
        return []string{}, nil
    }
    if nil != queryErr {
        return nil, queryErr
    }
    defer rows.Close()

    pictureKeyList := []string{}
    for rows.Next() {
        pictureKey := ""
        if scanErr := rows.Scan(&pictureKey); nil != scanErr {
            return nil, scanErr
        }

        pictureKeyList = append(pictureKeyList, pictureKey)
    }
    if rowsErr := rows.Err(); nil != rowsErr {
        return nil, rowsErr
    }

    return pictureKeyList, nil
}

func printPicturesLeft(writer io.Writer, pictureKeyList []string) {
    if 0 == len(pictureKeyList) {
        return
    }

    fmt.Fprintln(writer, "catalogue reset: these product pictures were not deleted from the object store, and a catalogue the drop reached names none of them: "+strings.Join(pictureKeyList, ", "))
}

func deleteProductPictures(runtimeInstance melodycontainercontract.Runtime, pictureKeyList []string) (int, error) {
    if 0 == len(pictureKeyList) {
        return 0, nil
    }

    pictureStorage, resolveErr := melodystorage.FromRuntime(runtimeInstance)
    if nil != resolveErr {
        return 0, resolveErr
    }

    for index, pictureKey := range pictureKeyList {
        deleteErr := pictureStorage.Delete(pictureKey, melodystoragecontract.DeleteOptions{})
        if nil != deleteErr && false == exception.ChainIs(deleteErr, melodystoragecontract.ErrObjectNotFound) {
            return index, deleteErr
        }
    }

    return len(pictureKeyList), nil
}

const mysqlTableMissingErrorNumber = 1146

var _ melodyclicontract.Command = (*DatabaseResetCommand)(nil)
