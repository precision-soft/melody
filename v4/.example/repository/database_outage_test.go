package repository

import (
    "context"
    "database/sql"
    "errors"
    "testing"

    mysqldriver "github.com/go-sql-driver/mysql"
    melodymysql "github.com/precision-soft/melody/integrations/bunorm/mysql/v4"
    melodypgsql "github.com/precision-soft/melody/integrations/bunorm/pgsql/v4"
    melodybunorm "github.com/precision-soft/melody/integrations/bunorm/v4"
    "github.com/precision-soft/melody/v4/.example/entity"
    "github.com/precision-soft/melody/v4/.example/persistence"
    "github.com/precision-soft/melody/v4/exception"
    melodylogging "github.com/precision-soft/melody/v4/logging"
    "github.com/uptrace/bun"
    "github.com/uptrace/bun/dialect/mysqldialect"
    "github.com/uptrace/bun/dialect/pgdialect"
    "github.com/uptrace/bun/driver/pgdriver"
)

const refusedDatabaseAddress = "127.0.0.1:1"

func refusedCatalogDatabase(t *testing.T) *bun.DB {
    t.Helper()

    connector, connectorErr := mysqldriver.NewConnector(&mysqldriver.Config{User: "example", Passwd: "example", Net: "tcp", Addr: refusedDatabaseAddress, DBName: "catalogue", AllowNativePasswords: true})
    if nil != connectorErr {
        t.Fatalf("connector: %v", connectorErr)
    }

    database := bun.NewDB(sql.OpenDB(connector), mysqldialect.New())
    t.Cleanup(func() { _ = database.Close() })

    return database
}

func refusedArchiveDatabase(t *testing.T) *bun.DB {
    t.Helper()

    database := bun.NewDB(sql.OpenDB(pgdriver.NewConnector(pgdriver.WithAddr(refusedDatabaseAddress), pgdriver.WithInsecure(true), pgdriver.WithUser("example"), pgdriver.WithDatabase("archive"))), pgdialect.New())
    t.Cleanup(func() { _ = database.Close() })

    return database
}

func outageJudgingRegistry(t *testing.T) *melodybunorm.ManagerRegistry {
    t.Helper()

    registry, registryErr := melodybunorm.NewManagerRegistry(
        []melodybunorm.ProviderDefinition{
            {Name: "catalogue", Provider: melodymysql.NewProvider(melodymysql.ProviderConfig{}), Parameters: melodybunorm.ConnectionParameters{Host: "127.0.0.1", Port: "1", Database: "catalogue", User: "example"}, IsDefault: true},
            {Name: "archive", Provider: melodypgsql.NewProvider(melodypgsql.ProviderConfig{}), Parameters: melodybunorm.ConnectionParameters{Host: "127.0.0.1", Port: "1", Database: "archive", User: "example"}},
        },
        melodybunorm.ManagerRegistryConfig{Logger: melodylogging.NewNopLogger()},
    )
    if nil != registryErr {
        t.Fatalf("registry: %v", registryErr)
    }

    return registry
}

func judgedCatalogStorage(t *testing.T, database *bun.DB) *persistence.CatalogStorage {
    t.Helper()

    registry := outageJudgingRegistry(t)

    return persistence.NewCatalogStorage(database).WithOutageMarking(func(failure error) error {
        return registry.MarkOutage("catalogue", failure)
    })
}

func judgedArchiveStorage(t *testing.T, database *bun.DB) *persistence.ArchiveStorage {
    t.Helper()

    registry := outageJudgingRegistry(t)

    return persistence.NewArchiveStorage(database).WithOutageMarking(func(failure error) error {
        return registry.MarkOutage("archive", failure)
    })
}

func TestBunRepositories_MarkACatalogueThatDoesNotAnswerAsAnInfrastructureFailure(t *testing.T) {
    storage := judgedCatalogStorage(t, refusedCatalogDatabase(t))
    runtimeInstance := exampleTestRuntime()

    _, readErr := newBunProductRepository(storage).All(runtimeInstance)
    if nil == readErr || false == exception.IsInfrastructureFailure(readErr) {
        t.Fatalf("expected the read of a catalogue that refuses the dial marked as an outage, got %v", readErr)
    }

    writeErr := newBunCategoryRepository(storage).Create(runtimeInstance, &entity.Category{Id: "cat-1", Name: "refused"})
    if nil == writeErr || false == exception.IsInfrastructureFailure(writeErr) {
        t.Fatalf("expected the write to a catalogue that refuses the dial marked as an outage, got %v", writeErr)
    }
}

func TestBunCatalogReadingRepository_MarksAnArchiveThatDoesNotAnswerAsAnInfrastructureFailure(t *testing.T) {
    _, readErr := newBunCatalogReadingRepository(refusedArchiveDatabase(t), judgedArchiveStorage(t, nil).MarkOutage).Recent(exampleTestRuntime(), 5)
    if nil == readErr || false == exception.IsInfrastructureFailure(readErr) {
        t.Fatalf("expected the read of an archive that refuses the dial marked as an outage, got %v", readErr)
    }
}

func TestNewCatalogReadingRepository_MarksAnArchiveItCannotMigrateForAnOutage(t *testing.T) {
    _, resolveErr := NewCatalogReadingRepository(judgedArchiveStorage(t, refusedArchiveDatabase(t)))
    if nil == resolveErr || false == exception.IsInfrastructureFailure(resolveErr) {
        t.Fatalf("expected the resolution over an archive that refuses the dial marked as an outage, got %v", resolveErr)
    }
}

func TestPrepareCatalog_MarksACatalogueItCannotMigrateForAnOutage(t *testing.T) {
    prepareErr := PrepareCatalog(exampleTestRuntime(), judgedCatalogStorage(t, refusedCatalogDatabase(t)))
    if nil == prepareErr || false == exception.IsInfrastructureFailure(prepareErr) {
        t.Fatalf("expected the preparation of a catalogue that refuses the dial marked as an outage, got %v", prepareErr)
    }
}

func TestStorageOutageMarking_LeavesEveryOtherFailureUnmarked(t *testing.T) {
    catalogStorage := judgedCatalogStorage(t, nil)
    archiveStorage := judgedArchiveStorage(t, nil)

    for name, failure := range map[string]error{
        "a statement the server refused": &mysqldriver.MySQLError{Number: 1062, Message: "Duplicate entry"},
        "a caller that left":             context.Canceled,
        "a caller out of time":           context.DeadlineExceeded,
        "no row":                         sql.ErrNoRows,
        "a refusal of the repository":    errors.New("name is required"),
    } {
        if marked := catalogStorage.MarkOutage(failure); true == exception.IsInfrastructureFailure(marked) {
            t.Fatalf("%s was marked as an outage", name)
        }
    }

    if nil != archiveStorage.MarkOutage(nil) {
        t.Fatal("expected no failure to stay none")
    }

    if false == exception.IsInfrastructureFailure(catalogStorage.MarkOutage(mysqldriver.ErrInvalidConn)) {
        t.Fatal("expected the driver's broken connection marked through the provider's classifier")
    }

    if false == exception.IsInfrastructureFailure(archiveStorage.MarkOutage(&sqlStateError{state: "57P01"})) {
        t.Fatal("expected the server's admin shutdown marked through the provider's classifier")
    }
}

func TestStorageOutageMarking_AStorageWithoutAJudgeMarksNothing(t *testing.T) {
    if marked := persistence.NewCatalogStorage(nil).MarkOutage(mysqldriver.ErrInvalidConn); true == exception.IsInfrastructureFailure(marked) {
        t.Fatal("expected a catalogue storage without a judge to return the failure as it was")
    }

    if marked := persistence.NewArchiveStorage(nil).MarkOutage(mysqldriver.ErrInvalidConn); true == exception.IsInfrastructureFailure(marked) {
        t.Fatal("expected an archive storage without a judge to return the failure as it was")
    }
}
