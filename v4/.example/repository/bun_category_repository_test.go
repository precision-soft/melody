package repository

import (
    "database/sql/driver"
    "errors"
    "fmt"
    "strings"
    "testing"
    "time"

    _ "github.com/go-sql-driver/mysql"
    melodybunorm "github.com/precision-soft/melody/integrations/bunorm/v4"
    "github.com/precision-soft/melody/v4/.example/entity"
    "github.com/precision-soft/melody/v4/.example/migration"
    "github.com/precision-soft/melody/v4/.example/persistence"
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/uptrace/bun"
)

func TestBunCategoryRepositoryDeleteById_AnswersTheForeignKeyRefusalAsACategoryInUse(t *testing.T) {
    database, recorder := newFakeBunDatabase()
    recorder.queryHook = func(query string) ([]string, [][]driver.Value, error) {
        if true == strings.Contains(query, "FOR UPDATE") {
            return []string{"id", "name"}, [][]driver.Value{{"cat-1", "Peripherals"}}, nil
        }

        return []string{}, nil, nil
    }
    recorder.execErr = func(query string) error {
        if false == strings.HasPrefix(query, "DELETE") {
            return nil
        }

        return fmt.Errorf("Error 1451 (23000): Cannot delete or update a parent row: a foreign key constraint fails (`example`.`melody_example_v4_product`, CONSTRAINT `%s` FOREIGN KEY (`category_id`) REFERENCES `melody_example_v4_category` (`id`) ON DELETE RESTRICT)", migration.ProductCategoryForeignKeyName)
    }

    deleted, deleteErr := newBunCategoryRepository(persistence.NewCatalogStorage(database)).DeleteById(exampleTestRuntime(), "cat-1")
    if true == deleted || false == errors.Is(deleteErr, ErrCategoryInUse) {
        t.Fatalf("expected the refusal answered as a category in use, got deleted=%v err=%v", deleted, deleteErr)
    }
}

func TestBunCategoryRepository_AReadInsideAUnitOfWorkSeesItsUncommittedWriteOnMySql(t *testing.T) {
    database := openLiveCatalogDatabase(t)

    repositoryInstance := newBunCategoryRepository(persistence.NewCatalogStorage(database))
    outerRuntime := exampleTestRuntimeUnder(t.Context())
    probe := entity.NewCategory(fmt.Sprintf("cat-unit-probe-%d", time.Now().UnixNano()), "Unit of work probe")
    outerRefusal := errors.New("the outer unit refuses")

    unitErr := melodybunorm.RunInTransaction(outerRuntime, database, melodybunorm.TransactionOptions{}, func(transactionRuntime melodycontainercontract.Runtime) error {
        if createErr := repositoryInstance.Create(transactionRuntime, probe); nil != createErr {
            return createErr
        }

        if _, found, findErr := repositoryInstance.FindById(transactionRuntime, probe.Id); nil != findErr || false == found {
            t.Errorf("expected the unit's read to see its uncommitted category, got found=%v err=%v", found, findErr)
        }

        categories, allErr := repositoryInstance.All(transactionRuntime)
        listed := false
        for _, category := range categories {
            listed = listed || probe.Id == category.Id
        }
        if nil != allErr || false == listed {
            t.Errorf("expected the unit's listing to hold its uncommitted category, got listed=%v err=%v", listed, allErr)
        }

        if _, found, findErr := repositoryInstance.FindById(outerRuntime, probe.Id); nil != findErr || true == found {
            t.Errorf("expected a read outside the unit not to see the uncommitted category, got found=%v err=%v", found, findErr)
        }

        return outerRefusal
    })
    if false == errors.Is(unitErr, outerRefusal) {
        t.Fatalf("expected the unit to answer its own refusal, got %v", unitErr)
    }

    if _, found, findErr := repositoryInstance.FindById(outerRuntime, probe.Id); nil != findErr || true == found {
        t.Fatalf("expected the rolled back category gone, got found=%v err=%v", found, findErr)
    }
}

func categoryRowAnswering(query string) ([]string, [][]driver.Value, error) {
    if true == strings.Contains(query, "FOR UPDATE") {
        return []string{"id", "name"}, [][]driver.Value{{"cat-1", "Peripherals"}}, nil
    }

    return []string{}, nil, nil
}

func TestBunCategoryRepository_ARenameLeavesAnAuditEntryNamingTheActor(t *testing.T) {
    runAloneAndJoined(
        t,
        func(recorder *queryRecorder) {
            recorder.queryHook = categoryRowAnswering
        },
        func(database *bun.DB, runtimeInstance melodycontainercontract.Runtime) error {
            found, updateErr := newBunCategoryRepository(persistence.NewCatalogStorage(database)).Update(runtimeInstance, entity.NewCategory("cat-1", "Accessories"))
            if nil == updateErr && false == found {
                return errors.New("the category was not found")
            }

            return updateErr
        },
        func(t *testing.T, recorder *queryRecorder) {
            assertAuditInsertsNameTheActor(t, recorder, 1)
            assertAuditEntryRecords(t, recorder, "'category', 'cat-1', 'UPDATE'", `"old":"Peripherals","new":"Accessories"`)
        },
    )
}

func TestBunCategoryRepository_ADeleteLeavesAnAuditEntryNamingTheActor(t *testing.T) {
    runAloneAndJoined(
        t,
        func(recorder *queryRecorder) {
            recorder.queryHook = categoryRowAnswering
        },
        func(database *bun.DB, runtimeInstance melodycontainercontract.Runtime) error {
            deleted, deleteErr := newBunCategoryRepository(persistence.NewCatalogStorage(database)).DeleteById(runtimeInstance, "cat-1")
            if nil == deleteErr && false == deleted {
                return errors.New("the category was not deleted")
            }

            return deleteErr
        },
        func(t *testing.T, recorder *queryRecorder) {
            assertAuditInsertsNameTheActor(t, recorder, 1)
            assertAuditEntryRecords(t, recorder, "'category', 'cat-1', 'DELETE'", `"old":"Peripherals"`)
        },
    )
}

func TestBunCategoryRepository_ASaveOfTheSameValuesLeavesNoAuditEntry(t *testing.T) {
    database, recorder := newFakeBunDatabase()
    recorder.queryHook = categoryRowAnswering

    found, updateErr := newBunCategoryRepository(persistence.NewCatalogStorage(database)).Update(exampleTestRuntime(), entity.NewCategory("cat-1", "Peripherals"))
    if nil != updateErr || false == found {
        t.Fatalf("expected the unchanged save answered as found, got found=%v err=%v", found, updateErr)
    }

    assertAuditInsertsNameTheActor(t, recorder, 0)
}
