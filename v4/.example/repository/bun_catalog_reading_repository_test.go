package repository

import (
    "errors"
    "fmt"
    "strings"
    "testing"
    "time"

    melodybunorm "github.com/precision-soft/melody/integrations/bunorm/v4"
    "github.com/precision-soft/melody/v4/.example/migration"
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/uptrace/bun"
)

func TestCatalogReadingRowNamesTheTableTheMigrationCreates(t *testing.T) {
    database := newRenderingDatabase()

    rendered := database.NewSelect().Model((*catalogReadingRow)(nil)).String()

    if false == strings.Contains(rendered, migration.CatalogReadingTableName) {
        t.Fatalf("the row does not read the table the migration creates (%s); rendered: %s", migration.CatalogReadingTableName, rendered)
    }
}

type sqlStateError struct {
    state string
}

func (instance *sqlStateError) Error() string {
    return "some server error"
}

func (instance *sqlStateError) SQLState() string {
    return instance.state
}

func TestAsReadingAlreadyRecordedMapsTheArchivesOwnConflict(t *testing.T) {
    mapped := asReadingAlreadyRecorded(&sqlStateError{state: "23505"})
    if nil == mapped {
        t.Fatal("expected a duplicate key to be mapped, got nil")
    }

    if false == errors.Is(mapped, ErrReadingAlreadyRecorded) {
        t.Fatalf("expected ErrReadingAlreadyRecorded, got %q", mapped.Error())
    }
}

func TestAsReadingAlreadyRecordedSeesThroughWrapping(t *testing.T) {
    wrapped := fmt.Errorf("inserting the reading: %w", &sqlStateError{state: "23505"})

    mapped := asReadingAlreadyRecorded(wrapped)
    if false == errors.Is(mapped, ErrReadingAlreadyRecorded) {
        t.Fatalf("expected a wrapped duplicate to be mapped, got %v", mapped)
    }
}

func TestAsReadingAlreadyRecordedHandsBackEveryOtherFailure(t *testing.T) {
    notNullViolation := &sqlStateError{state: "23502"}

    mapped := asReadingAlreadyRecorded(notNullViolation)
    if false == errors.Is(mapped, error(notNullViolation)) {
        t.Fatalf("expected the original failure to be handed back, got %v", mapped)
    }

    if nil != asReadingAlreadyRecorded(nil) {
        t.Fatal("expected a nil write error to stay nil")
    }
}

func TestBunCatalogReadingRepository_AnAppendAndACountUnderAUnitOfWorkRideItsTransaction(t *testing.T) {
    for name, statement := range map[string]func(database *bun.DB, runtimeInstance melodycontainercontract.Runtime) error{
        "append": func(database *bun.DB, runtimeInstance melodycontainercontract.Runtime) error {
            return newBunCatalogReadingRepository(database, nil).Append(runtimeInstance, &CatalogReadingRecord{TakenAt: time.Now().UTC(), Headline: "probe"})
        },
        "count": func(database *bun.DB, runtimeInstance melodycontainercontract.Runtime) error {
            _, countErr := newBunCatalogReadingRepository(database, nil).Count(runtimeInstance)
            return countErr
        },
    } {
        t.Run(name, func(t *testing.T) {
            database, recorder := newPoolOfOneBunDatabase()
            recorder.queryHook = countingRows(0)
            outerRefusal := errors.New("the outer unit refuses")

            unitErr := melodybunorm.RunInTransaction(actorRuntimeWithDeadline(t), database, melodybunorm.TransactionOptions{}, func(transactionRuntime melodycontainercontract.Runtime) error {
                if statementErr := statement(database, transactionRuntime); nil != statementErr {
                    return statementErr
                }

                return outerRefusal
            })
            if false == errors.Is(unitErr, outerRefusal) {
                t.Fatalf("expected the statement to complete on the unit's connection of a pool of one, got %v (%q)", unitErr, recorder.recordedQueries())
            }

            queries := recorder.recordedQueries()
            if 3 != len(queries) || "BEGIN" != queries[0] || "ROLLBACK" != queries[2] {
                t.Fatalf("expected the statement between the unit's BEGIN and ROLLBACK, got %q", queries)
            }
        })
    }
}
