package repository

import (
    "context"
    "database/sql"
    "database/sql/driver"
    "errors"
    "fmt"
    "strings"
    "testing"
    "time"

    melodybunorm "github.com/precision-soft/melody/integrations/bunorm/v4"
    "github.com/precision-soft/melody/v4/.example/entity"
    "github.com/precision-soft/melody/v4/.example/migration"
    "github.com/precision-soft/melody/v4/.example/persistence"
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
    melodyexception "github.com/precision-soft/melody/v4/exception"
    "github.com/uptrace/bun"
)

type stubResult struct {
    affected    int64
    affectedErr error
}

func (instance stubResult) LastInsertId() (int64, error) {
    return 0, nil
}

func (instance stubResult) RowsAffected() (int64, error) {
    return instance.affected, instance.affectedErr
}

var _ sql.Result = stubResult{}

func TestAffectedAtLeastOneRow(t *testing.T) {
    if true == affectedAtLeastOneRow(nil) {
        t.Fatalf("expected a missing result to report no change")
    }

    if true == affectedAtLeastOneRow(stubResult{affected: 0}) {
        t.Fatalf("expected zero affected rows to report no change")
    }

    if false == affectedAtLeastOneRow(stubResult{affected: 1}) {
        t.Fatalf("expected one affected row to report a change")
    }

    if true == affectedAtLeastOneRow(stubResult{affected: 3, affectedErr: fmt.Errorf("unsupported")}) {
        t.Fatalf("expected a driver that will not report a count to read as no change")
    }
}

func identicalUpdateDatabase(presentAtTheLockedRead bool) *bun.DB {
    database, recorder := newFakeBunDatabase()
    recorder.rowsAffected = func(query string) int64 {
        return 0
    }

    recorder.queryHook = func(query string) ([]string, [][]driver.Value, error) {
        if true == presentAtTheLockedRead && true == strings.Contains(query, "FOR UPDATE") {
            return []string{"id"}, [][]driver.Value{{"row-1"}}, nil
        }

        return []string{}, nil, nil
    }

    return database
}

func identicalUpdateDoors() map[string]func(database *bun.DB) (bool, error) {
    return map[string]func(database *bun.DB) (bool, error){
        "currency": func(database *bun.DB) (bool, error) {
            return newBunCurrencyRepository(persistence.NewCatalogStorage(database)).Update(exampleTestRuntime(), entity.NewCurrency("cur-1", "EUR", "Euro", 1, time.Date(2026, time.August, 14, 12, 0, 0, 0, time.UTC)))
        },
        "category": func(database *bun.DB) (bool, error) {
            return newBunCategoryRepository(persistence.NewCatalogStorage(database)).Update(exampleTestRuntime(), entity.NewCategory("cat-1", "Peripherals"))
        },
    }
}

func TestUpdateWritingTheValuesTheRowHoldsIsAnsweredAsFound(t *testing.T) {
    for name, update := range identicalUpdateDoors() {
        t.Run(name, func(t *testing.T) {
            found, updateErr := update(identicalUpdateDatabase(true))
            if nil != updateErr || false == found {
                t.Fatalf("expected an update that changed nothing to find its row, got found=%v err=%v", found, updateErr)
            }
        })
    }
}

func TestUpdateOfARowAbsentAtTheLockedReadIsAnsweredAsAbsent(t *testing.T) {
    for name, update := range identicalUpdateDoors() {
        t.Run(name, func(t *testing.T) {
            found, updateErr := update(identicalUpdateDatabase(false))
            if nil != updateErr || true == found {
                t.Fatalf("expected a row absent at the locked read to be answered as absent, got found=%v err=%v", found, updateErr)
            }
        })
    }
}

func identifierMintLockAnswering(acquired int64) func(query string) ([]string, [][]driver.Value, error) {
    return func(query string) ([]string, [][]driver.Value, error) {
        if true == strings.Contains(query, "GET_LOCK") {
            return []string{"acquired"}, [][]driver.Value{{acquired}}, nil
        }

        if true == strings.Contains(query, "count(*)") {
            return []string{"count"}, [][]driver.Value{{int64(0)}}, nil
        }

        return []string{}, nil, nil
    }
}

func indexOfFirstQuery(queries []string, matcher func(query string) bool) int {
    for index, query := range queries {
        if true == matcher(query) {
            return index
        }
    }

    return -1
}

func TestInsertWithMintedIdentifier_ReadsAndInsertsUnderTheTablesAdvisoryLock(t *testing.T) {
    database, recorder := newFakeBunDatabase()
    recorder.queryHook = identifierMintLockAnswering(1)

    repository := newBunCategoryRepository(persistence.NewCatalogStorage(database))
    category := entity.NewCategory("", "Probe")

    if createErr := repository.Create(exampleTestRuntime(), category); nil != createErr {
        t.Fatalf("unexpected create error: %v", createErr)
    }

    if "cat-1" != category.Id {
        t.Fatalf("expected the minted id cat-1, got %q", category.Id)
    }

    queries := recorder.recordedQueries()
    lockIndex := indexOfFirstQuery(queries, func(query string) bool {
        return true == strings.Contains(query, "GET_LOCK")
    })
    readIndex := indexOfFirstQuery(queries, func(query string) bool {
        return true == strings.HasPrefix(query, "SELECT") && false == strings.Contains(query, "GET_LOCK")
    })
    insertIndex := indexOfFirstQuery(queries, func(query string) bool {
        return true == strings.HasPrefix(query, "INSERT")
    })
    releaseIndex := indexOfFirstQuery(queries, func(query string) bool {
        return true == strings.Contains(query, "RELEASE_LOCK")
    })

    if false == (0 <= lockIndex && lockIndex < readIndex && readIndex < insertIndex && insertIndex < releaseIndex) {
        t.Fatalf("expected lock, read, insert, release in that order, got %v", queries)
    }
}

func TestInsertWithMintedIdentifier_InsertsASuppliedIdentifierWithoutTheLock(t *testing.T) {
    database, recorder := newFakeBunDatabase()
    recorder.queryHook = identifierMintLockAnswering(1)

    repository := newBunCategoryRepository(persistence.NewCatalogStorage(database))

    if createErr := repository.Create(exampleTestRuntime(), entity.NewCategory("cat-supplied", "Probe")); nil != createErr {
        t.Fatalf("unexpected create error: %v", createErr)
    }

    if lockCount := recorder.countMatching(func(query string) bool {
        return true == strings.Contains(query, "GET_LOCK")
    }); 0 != lockCount {
        t.Fatalf("expected no lock around a supplied identifier, got %v", recorder.recordedQueries())
    }
}

func TestInsertWithMintedIdentifier_RefusesWhenTheLockIsNotTaken(t *testing.T) {
    database, recorder := newFakeBunDatabase()
    recorder.queryHook = identifierMintLockAnswering(0)

    repository := newBunCategoryRepository(persistence.NewCatalogStorage(database))

    createErr := repository.Create(exampleTestRuntime(), entity.NewCategory("", "Probe"))
    if nil == createErr || false == strings.Contains(createErr.Error(), "was not taken") {
        t.Fatalf("expected the refusal naming the lock, got %v", createErr)
    }

    if insertCount := recorder.countMatching(func(query string) bool {
        return true == strings.HasPrefix(query, "INSERT")
    }); 0 != insertCount {
        t.Fatalf("expected no insert without the lock, got %v", recorder.recordedQueries())
    }
}

func TestInsertWithMintedIdentifier_WaitsAtTheProcessGateWithoutAConnection(t *testing.T) {
    database, recorder := newFakeBunDatabase()
    recorder.queryHook = identifierMintLockAnswering(1)

    gate := identifierMintGate(categoryIdentifierMintLockName)
    gate <- struct{}{}
    defer func() {
        <-gate
    }()

    ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
    defer cancel()

    createErr := newBunCategoryRepository(persistence.NewCatalogStorage(database)).Create(exampleTestRuntimeUnder(ctx), entity.NewCategory("", "Probe"))
    if false == errors.Is(createErr, context.DeadlineExceeded) {
        t.Fatalf("expected the wait at the gate to end with the context, got %v", createErr)
    }

    if lockCount := recorder.countMatching(func(query string) bool {
        return true == strings.Contains(query, "GET_LOCK")
    }); 0 != lockCount {
        t.Fatalf("expected no GET_LOCK while the gate is held, got %v", recorder.recordedQueries())
    }
}

func TestInsertWithMintedIdentifier_AnswersThePrimaryKeysRefusalOfASuppliedIdentifierAsTaken(t *testing.T) {
    refusal := fmt.Errorf("Error 1062 (23000): Duplicate entry 'prod-supplied' for key 'melody_example_v4_product.PRIMARY'")

    database, _ := newFakeBunDatabase()

    insertErr := insertWithMintedIdentifier(
        exampleTestRuntime(),
        database,
        productIdentifierMintLockName,
        identifierSequence{prefix: "prod-", identifier: func() string { return "prod-supplied" }},
        false,
        func(executor bun.IDB, floor string) error {
            t.Fatalf("expected no mint for a supplied identifier")

            return nil
        },
        func(executor bun.IDB) error {
            return fmt.Errorf("insert failed: %w", refusal)
        },
    )

    if false == errors.Is(insertErr, ErrIdAlreadyExists) {
        t.Fatalf("expected the taken identifier's refusal, got %v", insertErr)
    }
}

func TestAsIdAlreadyExists_LeavesEveryOtherFailureAlone(t *testing.T) {
    if nil != asIdAlreadyExists(nil) {
        t.Fatalf("expected no refusal for a write that landed")
    }

    for _, failure := range []error{
        fmt.Errorf("Error 1062 (23000): Duplicate entry 'probe' for key 'melody_example_v4_user.user_username_unique'"),
        errors.New("connection refused"),
    } {
        if failure != asIdAlreadyExists(failure) {
            t.Fatalf("expected %q answered untouched, got %v", failure, asIdAlreadyExists(failure))
        }
    }
}

func seedOver(recorder *queryRecorder, database *bun.DB) error {
    return seedIfEmptyAudited(exampleTestRuntime(), database, persistence.NewCatalogStorage(database).Recorder(), persistence.AuditEntityProduct, "prod-", nil, func() []*productRow {
        return []*productRow{{Id: "prod-1"}, {Id: "prod-2"}, {Id: "prod-3"}}
    }, func(row *productRow) string {
        return row.Id
    })
}

func isProductInsert(query string) bool {
    return true == strings.HasPrefix(query, "INSERT INTO `melody_example_v4_product`")
}

func TestSeedIfEmptyAudited_SeedsInOneTransaction(t *testing.T) {
    database, recorder := newFakeBunDatabase()
    recorder.queryHook = countingRows(0)

    if seedErr := seedOver(recorder, database); nil != seedErr {
        t.Fatalf("seed: %v", seedErr)
    }

    queries := recorder.recordedQueries()
    if 1 != countEqual(queries, "BEGIN") || 1 != countEqual(queries, "COMMIT") || 3 != recorder.countMatching(isProductInsert) {
        t.Fatalf("expected the three rows inside one committed transaction, got %q", queries)
    }
}

func TestSeedIfEmptyAudited_RollsBackAPartialSeed(t *testing.T) {
    database, recorder := newFakeBunDatabase()
    recorder.queryHook = countingRows(0)

    refusal := errors.New("connection reset")
    inserts := 0
    recorder.execErr = func(query string) error {
        if false == isProductInsert(query) {
            return nil
        }

        inserts++
        if 3 == inserts {
            return refusal
        }

        return nil
    }

    if seedErr := seedOver(recorder, database); false == errors.Is(seedErr, refusal) {
        t.Fatalf("expected the failed insert answered, got %v", seedErr)
    }

    queries := recorder.recordedQueries()
    if 1 != countEqual(queries, "ROLLBACK") || 0 != countEqual(queries, "COMMIT") {
        t.Fatalf("expected the partial seed rolled back whole, got %q", queries)
    }
}

func TestSeedIfEmptyAudited_LeavesATableAnotherProcessSeededFirst(t *testing.T) {
    database, recorder := newFakeBunDatabase()

    counts := 0
    recorder.queryHook = func(query string) ([]string, [][]driver.Value, error) {
        if true == strings.Contains(query, "count(*)") {
            counts++
            if 1 == counts {
                return []string{"count"}, [][]driver.Value{{int64(0)}}, nil
            }

            return []string{"count"}, [][]driver.Value{{int64(3)}}, nil
        }

        return []string{}, nil, nil
    }
    recorder.execErr = func(query string) error {
        if true == isProductInsert(query) {
            return fmt.Errorf("Error 1062 (23000): Duplicate entry 'prod-1' for key 'melody_example_v4_product.PRIMARY'")
        }

        return nil
    }

    if seedErr := seedOver(recorder, database); nil != seedErr {
        t.Fatalf("expected the seed another process won left alone, got %v", seedErr)
    }

    if 2 != counts || 1 != countEqual(recorder.recordedQueries(), "ROLLBACK") || 1 != recorder.countMatching(isProductInsert) {
        t.Fatalf("expected one lost insert, one rollback and the count read again, got %d counts and %q", counts, recorder.recordedQueries())
    }
}

func countEqual(queries []string, statement string) int {
    count := 0
    for _, query := range queries {
        if statement == query {
            count++
        }
    }

    return count
}

func TestInsertWithMintedIdentifier_MintsPastTheSequenceAndRecordsWhatItStored(t *testing.T) {
    database, recorder := newFakeBunDatabase()
    recorder.queryHook = func(query string) ([]string, [][]driver.Value, error) {
        if true == strings.Contains(query, "GET_LOCK") {
            return []string{"lock"}, [][]driver.Value{{int64(1)}}, nil
        }

        if true == strings.Contains(query, "highest_suffix") && true == strings.Contains(query, "'cat-'") {
            return []string{"highest_suffix"}, [][]driver.Value{{int64(7)}}, nil
        }

        if true == strings.Contains(query, "melody_example_v4_category") {
            return []string{"id"}, [][]driver.Value{{"cat-3"}}, nil
        }

        return []string{}, nil, nil
    }

    category := entity.NewCategory("", "Probe")
    if createErr := newBunCategoryRepository(persistence.NewCatalogStorage(database)).Create(exampleTestRuntime(), category); nil != createErr {
        t.Fatalf("create: %v", createErr)
    }

    if "cat-8" != category.Id {
        t.Fatalf("expected the mint past the sequence's cat-7, got %q (recorded %v)", category.Id, recorder.recordedQueries())
    }

    recorded := recorder.firstMatching(func(query string) bool {
        return true == strings.HasPrefix(query, "INSERT INTO `melody_example_v4_identifier_sequence`")
    })
    if false == strings.Contains(recorded, "'cat-', 8") || false == strings.Contains(recorded, "GREATEST") {
        t.Fatalf("expected the sequence raised to cat-8 and never lowered, got %q", recorded)
    }
}

func isSequenceRaise(query string) bool {
    return true == strings.HasPrefix(query, "INSERT INTO `melody_example_v4_identifier_sequence`")
}

func isCategoryInsert(query string) bool {
    return true == strings.HasPrefix(query, "INSERT INTO `melody_example_v4_category`")
}

func TestInsertWithMintedIdentifier_RaisesTheSequenceBeforeTheInsert(t *testing.T) {
    for _, supplied := range []string{"", "cat-9"} {
        database, recorder := newFakeBunDatabase()
        recorder.queryHook = identifierMintLockAnswering(1)

        if createErr := newBunCategoryRepository(persistence.NewCatalogStorage(database)).Create(exampleTestRuntime(), entity.NewCategory(supplied, "Probe")); nil != createErr {
            t.Fatalf("create %q: %v", supplied, createErr)
        }

        queries := recorder.recordedQueries()
        raiseAt, insertAt := indexOfFirstQuery(queries, isSequenceRaise), indexOfFirstQuery(queries, isCategoryInsert)
        if false == (0 <= raiseAt && raiseAt < insertAt) {
            t.Fatalf("supplied %q: expected the sequence raised ahead of the insert: %q", supplied, queries)
        }
    }
}

func TestInsertWithMintedIdentifier_AFailedRaiseStoresNothing(t *testing.T) {
    database, _ := newFakeBunDatabase()
    _ = database.DB.Close()

    inserted := false
    insertErr := insertWithMintedIdentifier(
        exampleTestRuntime(),
        database,
        productIdentifierMintLockName,
        identifierSequence{prefix: "prod-", identifier: func() string { return "prod-9" }},
        false,
        func(executor bun.IDB, floor string) error { return nil },
        func(executor bun.IDB) error {
            inserted = true

            return nil
        },
    )

    if nil == insertErr || true == inserted {
        t.Fatalf("expected the failed raise answered with nothing stored, got inserted=%v err=%v", inserted, insertErr)
    }
}

func TestBunProductRepositorySeed_RaisesTheSequenceOverTheSeed(t *testing.T) {
    database, recorder := newFakeBunDatabase()
    recorder.queryHook = countingRows(0)

    if seedErr := newBunProductRepository(persistence.NewCatalogStorage(database)).seedIfEmpty(exampleTestRuntime()); nil != seedErr {
        t.Fatalf("seed: %v", seedErr)
    }

    queries := recorder.recordedQueries()
    raiseAt := indexOfFirstQuery(queries, isSequenceRaise)
    insertAt := indexOfFirstQuery(queries, func(query string) bool {
        return true == strings.HasPrefix(query, "INSERT INTO `melody_example_v4_product`")
    })
    if 0 > raiseAt || false == strings.Contains(queries[raiseAt], "'prod-', 5") || (0 <= insertAt && insertAt < raiseAt) {
        t.Fatalf("expected the sequence raised to prod-5 ahead of the seeded rows: %q", queries)
    }
}

func mintRacedBySuppliedIdentifiers(losses int) (*queryRecorder, *bun.DB) {
    database, recorder := newFakeBunDatabase()

    floorReads := 0
    recorder.queryHook = func(query string) ([]string, [][]driver.Value, error) {
        if true == strings.Contains(query, "GET_LOCK") {
            return []string{"acquired"}, [][]driver.Value{{int64(1)}}, nil
        }

        if true == strings.Contains(query, "highest_suffix") {
            floorReads++

            return []string{"highest_suffix"}, [][]driver.Value{{int64(6 + floorReads)}}, nil
        }

        return []string{}, nil, nil
    }

    categoryInserts := 0
    recorder.execErr = func(query string) error {
        if false == isCategoryInsert(query) {
            return nil
        }

        categoryInserts++
        if categoryInserts <= losses {
            return fmt.Errorf("Error 1062 (23000): Duplicate entry 'cat-%d' for key 'melody_example_v4_category.PRIMARY'", 7+categoryInserts)
        }

        return nil
    }

    return recorder, database
}

func TestInsertWithMintedIdentifier_RemintsWhenASuppliedIdentifierTookTheMintedOne(t *testing.T) {
    recorder, database := mintRacedBySuppliedIdentifiers(1)

    category := entity.NewCategory("", "Probe")
    if createErr := newBunCategoryRepository(persistence.NewCatalogStorage(database)).Create(exampleTestRuntime(), category); nil != createErr {
        t.Fatalf("expected the mint made again to land, got %v (recorded %v)", createErr, recorder.recordedQueries())
    }

    if "cat-9" != category.Id {
        t.Fatalf("expected the second mint past the raised floor cat-8, got %q", category.Id)
    }

    if inserts := recorder.countMatching(isCategoryInsert); 2 != inserts {
        t.Fatalf("expected two inserts, the lost one and the stored one, got %d", inserts)
    }
}

func TestInsertWithMintedIdentifier_GivesUpAfterThreeCollisions(t *testing.T) {
    recorder, database := mintRacedBySuppliedIdentifiers(identifierMintAttempts + 5)

    createErr := newBunCategoryRepository(persistence.NewCatalogStorage(database)).Create(exampleTestRuntime(), entity.NewCategory("", "Probe"))
    if nil == createErr || false == strings.Contains(createErr.Error(), "lost to a supplied identifier 3 times") {
        t.Fatalf("expected the mint to give up naming its attempts, got %v", createErr)
    }

    if true == errors.Is(createErr, ErrIdAlreadyExists) {
        t.Fatalf("expected a create that supplied no identifier not to be answered as a taken one, got %v", createErr)
    }

    if inserts := recorder.countMatching(isCategoryInsert); 3 != inserts {
        t.Fatalf("expected three inserts, got %d", inserts)
    }
}

func TestBunRepositories_RefuseASuppliedIdentifierAtTheCeiling(t *testing.T) {
    for _, identifier := range []string{"cat-9223372036854775806", "cat-9223372036854775807", "cat-9223372036854775805", "cat-9223372032559808511"} {
        database, recorder := newFakeBunDatabase()
        recorder.queryHook = identifierMintLockAnswering(1)

        createErr := newBunCategoryRepository(persistence.NewCatalogStorage(database)).Create(exampleTestRuntime(), entity.NewCategory(identifier, "Probe"))
        if false == errors.Is(createErr, ErrIdentifierAtCeiling) {
            t.Fatalf("%s: expected the ceiling refused, got %v", identifier, createErr)
        }

        if 0 != len(recorder.recordedQueries()) {
            t.Fatalf("%s: expected the refusal before the sequence is raised, got %v", identifier, recorder.recordedQueries())
        }
    }

    database, recorder := newFakeBunDatabase()
    recorder.queryHook = identifierMintLockAnswering(1)
    if createErr := newBunCategoryRepository(persistence.NewCatalogStorage(database)).Create(exampleTestRuntime(), entity.NewCategory("cat-9223372032559808510", "Probe")); nil != createErr {
        t.Fatalf("expected the identifier the margin admits stored, got %v", createErr)
    }
}

func productRowAnswering(present bool) func(query string) ([]string, [][]driver.Value, error) {
    return func(query string) ([]string, [][]driver.Value, error) {
        if true == present && true == strings.Contains(query, "FOR UPDATE") {
            return []string{"id", "name"}, [][]driver.Value{{"prod-7", "Probe"}}, nil
        }

        return []string{}, nil, nil
    }
}

func TestBunProductRepository_DeleteLocksTheRowAndRecordsInTheSameTransaction(t *testing.T) {
    database, recorder := newFakeBunDatabase()
    recorder.queryHook = productRowAnswering(true)

    _, deleted, deleteErr := newBunProductRepository(persistence.NewCatalogStorage(database)).DeleteById(exampleTestRuntime(), "prod-7")
    if nil != deleteErr || false == deleted {
        t.Fatalf("expected the product deleted, got %v (%v)", deleted, deleteErr)
    }

    queries := recorder.recordedQueries()
    beginAt := indexOfFirstQuery(queries, func(query string) bool { return "BEGIN" == query })
    lockAt := indexOfFirstQuery(queries, func(query string) bool { return true == strings.Contains(query, "FOR UPDATE") })
    deleteAt := indexOfFirstQuery(queries, func(query string) bool { return true == strings.HasPrefix(query, "DELETE FROM `melody_example_v4_product`") })
    auditAt := indexOfFirstQuery(queries, func(query string) bool { return true == strings.HasPrefix(query, "INSERT INTO") && true == strings.Contains(query, "audit") })
    commitAt := indexOfFirstQuery(queries, func(query string) bool { return "COMMIT" == query })
    if false == (0 <= beginAt && beginAt < lockAt && lockAt < deleteAt && deleteAt < auditAt && auditAt < commitAt) {
        t.Fatalf("expected BEGIN, the locked read, the delete, the audit entry and COMMIT in order, got %q", queries)
    }

    assertAuditEntryRecords(t, recorder, "'product', 'prod-7', 'DELETE'", `"old":"Probe"`)
}

func TestBunProductRepository_DeleteOfAnAbsentRowAnswersFalseAndWritesNothing(t *testing.T) {
    database, recorder := newFakeBunDatabase()
    recorder.queryHook = productRowAnswering(false)

    _, deleted, deleteErr := newBunProductRepository(persistence.NewCatalogStorage(database)).DeleteById(exampleTestRuntime(), "prod-7")
    if nil != deleteErr || true == deleted {
        t.Fatalf("expected an absent product answered false, got %v (%v)", deleted, deleteErr)
    }

    for _, query := range recorder.recordedQueries() {
        if true == strings.HasPrefix(query, "DELETE") || true == strings.HasPrefix(query, "INSERT") {
            t.Fatalf("expected nothing written for an absent product, got %q", recorder.recordedQueries())
        }
    }
}

func TestBunProductRepository_ADeleteUnderAUnitOfWorkJoinsItsTransaction(t *testing.T) {
    database, recorder := newFakeBunDatabase()
    recorder.queryHook = productRowAnswering(true)
    repositoryInstance := newBunProductRepository(persistence.NewCatalogStorage(database))

    unitErr := melodybunorm.RunInTransaction(exampleTestRuntime(), database, melodybunorm.TransactionOptions{}, func(transactionRuntime melodycontainercontract.Runtime) error {
        _, deleted, deleteErr := repositoryInstance.DeleteById(transactionRuntime, "prod-7")
        if nil == deleteErr && false == deleted {
            return errors.New("the product was not deleted")
        }

        return deleteErr
    })
    if nil != unitErr {
        t.Fatalf("unit: %v", unitErr)
    }

    queries := recorder.recordedQueries()
    if 1 != countEqual(queries, "BEGIN") || 1 != countEqual(queries, "COMMIT") {
        t.Fatalf("expected the delete and its audit entry inside the caller's one transaction, got %q", queries)
    }
}

func TestBunProductRepository_TheDeletionNoticeIsWrittenInsideTheDeletesUnitAfterItsAuditEntry(t *testing.T) {
    database, recorder := newFakeBunDatabase()
    recorder.queryHook = productRowAnswering(true)

    noticeList := []string{}
    storage := persistence.NewCatalogStorage(database).WithProductDeletionNotice(preparedNotice(func(unitRuntime melodycontainercontract.Runtime, executor bun.IDB, productId string, productName string) error {
        noticeList = append(noticeList, productId+" "+productName)
        _, noticeErr := executor.NewRaw("SELECT 'the deletion notice'").Exec(unitRuntime.Context())

        return noticeErr
    }))

    _, deleted, deleteErr := newBunProductRepository(storage).DeleteById(exampleTestRuntime(), "prod-7")
    if nil != deleteErr || false == deleted {
        t.Fatalf("expected the product deleted, got deleted=%v err=%v", deleted, deleteErr)
    }

    queries := recorder.recordedQueries()
    noticeIndex := indexOfEqual(queries, "SELECT 'the deletion notice'")
    commitIndex := indexOfEqual(queries, "COMMIT")
    if 1 != len(noticeList) || "prod-7 Probe" != noticeList[0] || 1 != countEqual(queries, "BEGIN") || -1 == noticeIndex || noticeIndex > commitIndex {
        t.Fatalf("expected one notice for the deleted product inside the delete's transaction, got notices %q and queries %q", noticeList, queries)
    }
}

func TestBunProductRepository_ANoticeThatFailsRollsTheDeleteBack(t *testing.T) {
    database, recorder := newFakeBunDatabase()
    recorder.queryHook = productRowAnswering(true)

    noticeErr := errors.New("the outbox refused the notice")
    storage := persistence.NewCatalogStorage(database).WithProductDeletionNotice(preparedNotice(func(unitRuntime melodycontainercontract.Runtime, executor bun.IDB, productId string, productName string) error {
        return noticeErr
    }))

    _, deleted, deleteErr := newBunProductRepository(storage).DeleteById(exampleTestRuntime(), "prod-7")
    if false == errors.Is(deleteErr, noticeErr) || true == deleted {
        t.Fatalf("expected the notice's refusal answered and nothing deleted, got deleted=%v err=%v", deleted, deleteErr)
    }

    queries := recorder.recordedQueries()
    if 1 != countEqual(queries, "ROLLBACK") || 0 != countEqual(queries, "COMMIT") {
        t.Fatalf("expected the delete rolled back, got %q", queries)
    }
}

func TestBunProductRepository_TheDeletionNoticeIsPreparedBeforeTheDeletesUnitOpens(t *testing.T) {
    database, recorder := newFakeBunDatabase()
    recorder.queryHook = productRowAnswering(true)

    queriesAtPreparation := []string{}
    storage := persistence.NewCatalogStorage(database).WithProductDeletionNotice(func(runtimeInstance melodycontainercontract.Runtime) (persistence.ProductDeletionNoticeWriter, error) {
        queriesAtPreparation = append([]string{"prepared"}, recorder.recordedQueries()...)

        return func(unitRuntime melodycontainercontract.Runtime, executor bun.IDB, productId string, productName string) error {
            return nil
        }, nil
    })

    _, deleted, deleteErr := newBunProductRepository(storage).DeleteById(exampleTestRuntime(), "prod-7")
    if nil != deleteErr || false == deleted {
        t.Fatalf("expected the product deleted, got deleted=%v err=%v", deleted, deleteErr)
    }

    if 1 != len(queriesAtPreparation) || 1 != countEqual(recorder.recordedQueries(), "BEGIN") {
        t.Fatalf("expected the notice prepared before any statement of the unit, got %q then %q", queriesAtPreparation, recorder.recordedQueries())
    }
}

func TestBunProductRepository_ANoticeThatCannotBePreparedOpensNoUnit(t *testing.T) {
    database, recorder := newFakeBunDatabase()
    recorder.queryHook = productRowAnswering(true)

    prepareErr := errors.New("the outbox store does not resolve")
    storage := persistence.NewCatalogStorage(database).WithProductDeletionNotice(func(runtimeInstance melodycontainercontract.Runtime) (persistence.ProductDeletionNoticeWriter, error) {
        return nil, prepareErr
    })

    _, deleted, deleteErr := newBunProductRepository(storage).DeleteById(exampleTestRuntime(), "prod-7")
    if false == errors.Is(deleteErr, prepareErr) || true == deleted || 0 != len(recorder.recordedQueries()) {
        t.Fatalf("expected the refusal answered before any statement, got deleted=%v err=%v queries %q", deleted, deleteErr, recorder.recordedQueries())
    }
}

func TestBunProductRepository_CountsInOneStatementInsideACallersUnitOfWork(t *testing.T) {
    database, recorder := newPoolOfOneBunDatabase()
    recorder.queryHook = countingRows(7)

    count := 0
    unitErr := melodybunorm.RunInTransaction(exampleTestRuntime(), database, melodybunorm.TransactionOptions{}, func(transactionRuntime melodycontainercontract.Runtime) error {
        counted, countErr := newBunProductRepository(persistence.NewCatalogStorage(database)).Count(transactionRuntime)
        count = counted

        return countErr
    })
    if nil != unitErr || 7 != count {
        t.Fatalf("expected 7 products counted, got %d and %v", count, unitErr)
    }

    queries := recorder.recordedQueries()
    if 3 != len(queries) || "BEGIN" != queries[0] || false == strings.Contains(queries[1], "count(*)") || false == strings.Contains(queries[1], "melody_example_v4_product") || "COMMIT" != queries[2] {
        t.Fatalf("expected one count statement inside the unit, got %q", queries)
    }
}

func preparedNotice(writer persistence.ProductDeletionNoticeWriter) persistence.ProductDeletionNotice {
    return func(runtimeInstance melodycontainercontract.Runtime) (persistence.ProductDeletionNoticeWriter, error) {
        return writer, nil
    }
}

func indexOfEqual(queries []string, statement string) int {
    for index, query := range queries {
        if statement == query {
            return index
        }
    }

    return -1
}

func TestSeedIfEmptyAudited_UnderAUnitOfWorkJoinsItsTransaction(t *testing.T) {
    database, recorder := newFakeBunDatabase()
    recorder.queryHook = countingRows(0)

    unitErr := melodybunorm.RunInTransaction(exampleTestRuntime(), database, melodybunorm.TransactionOptions{}, func(transactionRuntime melodycontainercontract.Runtime) error {
        return seedIfEmptyAudited(transactionRuntime, database, persistence.NewCatalogStorage(database).Recorder(), persistence.AuditEntityProduct, "prod-", nil, func() []*productRow {
            return []*productRow{{Id: "prod-1"}, {Id: "prod-2"}}
        }, func(row *productRow) string {
            return row.Id
        })
    })
    if nil != unitErr {
        t.Fatalf("unit: %v", unitErr)
    }

    queries := recorder.recordedQueries()
    if 1 != countEqual(queries, "BEGIN") || 1 != countEqual(queries, "COMMIT") || 2 != recorder.countMatching(isProductInsert) {
        t.Fatalf("expected the seed inside the caller's one transaction, got %q", queries)
    }
}

func TestSeeders_OnAPoolOfOneRunEveryStatementInTheirUnitAndJoinAnOuterOne(t *testing.T) {
    storageOf := func(database *bun.DB) *persistence.CatalogStorage {
        return persistence.NewCatalogStorage(database).WithAccountSeed()
    }

    for name, seeder := range map[string]struct {
        build        func(storage *persistence.CatalogStorage) Seeder
        auditEntries int
    }{
        "category": {build: newCategorySeeder, auditEntries: len(seedCategoryList())},
        "currency": {build: newCurrencySeeder, auditEntries: len(seedCurrencyList())},
        "product":  {build: newProductSeeder, auditEntries: len(seedProductList(time.Now()))},
        "user":     {build: newUserSeeder, auditEntries: len(seedUserList())},
    } {
        t.Run(name, func(t *testing.T) {
            runAloneAndJoined(
                t,
                func(recorder *queryRecorder) {
                    recorder.queryHook = countingRows(0)
                },
                func(database *bun.DB, runtimeInstance melodycontainercontract.Runtime) error {
                    return seeder.build(storageOf(database)).SeedIfEmpty(runtimeInstance)
                },
                func(t *testing.T, recorder *queryRecorder) {
                    if 0 == recorder.countMatching(func(query string) bool { return true == strings.Contains(query, "count(*)") }) {
                        t.Fatalf("expected the count read inside the unit, got %q", recorder.recordedQueries())
                    }

                    if 0 == recorder.countMatching(func(query string) bool { return true == strings.HasPrefix(query, "INSERT INTO") && false == isAuditInsert(query) }) {
                        t.Fatalf("expected the seeded rows inserted inside the unit, got %q", recorder.recordedQueries())
                    }

                    assertAuditInsertsNameTheActor(t, recorder, seeder.auditEntries)
                },
            )
        })
    }
}

func TestBunProductRepository_ADeleteOnAPoolOfOneRunsInItsUnitAndNamesTheActor(t *testing.T) {
    runAloneAndJoined(
        t,
        func(recorder *queryRecorder) {
            recorder.queryHook = productRowAnswering(true)
        },
        func(database *bun.DB, runtimeInstance melodycontainercontract.Runtime) error {
            _, deleted, deleteErr := newBunProductRepository(persistence.NewCatalogStorage(database)).DeleteById(runtimeInstance, "prod-7")
            if nil == deleteErr && false == deleted {
                return errors.New("the product was not deleted")
            }

            return deleteErr
        },
        func(t *testing.T, recorder *queryRecorder) {
            assertAuditInsertsNameTheActor(t, recorder, 1)
        },
    )
}

func TestRuntimeDoors_RefuseANilRuntimeByNameOnBothTwins(t *testing.T) {
    database, _ := newFakeBunDatabase()
    storage := persistence.NewCatalogStorage(database).WithAccountSeed()
    renamed := "renamed"

    for name, door := range map[string]func() error{
        "bun product delete": func() error {
            _, _, deleteErr := newBunProductRepository(storage).DeleteById(nil, "prod-1")
            return deleteErr
        },
        "in-memory product delete": func() error {
            _, _, deleteErr := newInMemoryProductRepository(true).DeleteById(nil, "prod-1")
            return deleteErr
        },
        "bun user update": func() error {
            _, _, updateErr := newBunUserRepository(storage).Update(nil, "user-1", UserChange{Username: &renamed}, nil)
            return updateErr
        },
        "in-memory user update": func() error {
            _, _, updateErr := newInMemoryUserRepository(true).Update(nil, "user-1", UserChange{Username: &renamed}, nil)
            return updateErr
        },
        "bun user grant role": func() error {
            _, _, grantErr := newBunUserRepository(storage).GrantRole(nil, "user-1", entity.RoleEditor)
            return grantErr
        },
        "in-memory user grant role": func() error {
            _, _, grantErr := newInMemoryUserRepository(true).GrantRole(nil, "user-1", entity.RoleEditor)
            return grantErr
        },
        "bun user delete": func() error {
            _, deleteErr := newBunUserRepository(storage).DeleteById(nil, "user-1", nil)
            return deleteErr
        },
        "in-memory user delete": func() error {
            _, deleteErr := newInMemoryUserRepository(true).DeleteById(nil, "user-1", nil)
            return deleteErr
        },
        "bun product seed": func() error {
            return newProductSeeder(storage).SeedIfEmpty(nil)
        },
        "bun category seed": func() error {
            return newCategorySeeder(storage).SeedIfEmpty(nil)
        },
    } {
        t.Run(name, func(t *testing.T) {
            doorErr := door()
            if nil == doorErr || false == strings.Contains(doorErr.Error(), "runtime") {
                t.Fatalf("expected the nil runtime refused by name, got %v", doorErr)
            }
        })
    }
}

func TestSeedHelpers_RefuseANilRuntimeUnderTheirOwnDoorBeforeAnyStatement(t *testing.T) {
    database, recorder := newFakeBunDatabase()

    for door, seed := range map[string]func() error{
        "repository.seedIfEmptyRows": func() error {
            return seedIfEmptyRows(nil, database, "cat-", []string{"cat-1"}, func() []*categoryRow {
                return []*categoryRow{{Id: "cat-1"}}
            })
        },
        "repository.seedIfEmptyAudited": func() error {
            return seedIfEmptyAudited(nil, database, persistence.NewCatalogStorage(database).Recorder(), persistence.AuditEntityProduct, "prod-", []string{"prod-1"}, func() []*productRow {
                return []*productRow{{Id: "prod-1"}}
            }, func(row *productRow) string {
                return row.Id
            })
        },
    } {
        seedErr := seed()

        var refusal *melodyexception.Error
        if false == errors.As(seedErr, &refusal) || door != refusal.Context()["door"] {
            t.Fatalf("expected the nil runtime refused by %s, got %v", door, seedErr)
        }
    }

    if 0 != len(recorder.recordedQueries()) {
        t.Fatalf("expected no statement sent, got %q", recorder.recordedQueries())
    }
}

func TestSeedIfEmptyAudited_UnderAUnitItJoinedAnswersThePrimaryKeyRefusalWithoutRetrying(t *testing.T) {
    database, recorder := newPoolOfOneBunDatabase()
    recorder.queryHook = countingRows(0)
    recorder.execErr = func(query string) error {
        if true == isProductInsert(query) {
            return fmt.Errorf("Error 1062 (23000): Duplicate entry 'prod-1' for key 'melody_example_v4_product.PRIMARY'")
        }

        return nil
    }

    unitErr := melodybunorm.RunInTransaction(actorRuntimeWithDeadline(t), database, melodybunorm.TransactionOptions{}, func(transactionRuntime melodycontainercontract.Runtime) error {
        return seedIfEmptyAudited(transactionRuntime, database, persistence.NewCatalogStorage(database).Recorder(), persistence.AuditEntityProduct, "prod-", nil, func() []*productRow {
            return []*productRow{{Id: "prod-1"}}
        }, func(row *productRow) string {
            return row.Id
        })
    })
    if false == errors.Is(asIdAlreadyExists(unitErr), ErrIdAlreadyExists) {
        t.Fatalf("expected the refusal answered to the caller's unit, got %v", unitErr)
    }

    if 1 != recorder.countMatching(isProductInsert) || 1 != countEqual(recorder.recordedQueries(), "ROLLBACK") {
        t.Fatalf("expected one insert and the caller's unit rolled back, got %q", recorder.recordedQueries())
    }
}

func TestBunRepositories_AReadUnderAUnitOfWorkRidesItsTransaction(t *testing.T) {
    for name, read := range map[string]func(database *bun.DB, runtimeInstance melodycontainercontract.Runtime) error{
        "category find by id": func(database *bun.DB, runtimeInstance melodycontainercontract.Runtime) error {
            _, _, findErr := newBunCategoryRepository(persistence.NewCatalogStorage(database)).FindById(runtimeInstance, "cat-1")
            return findErr
        },
        "currency all": func(database *bun.DB, runtimeInstance melodycontainercontract.Runtime) error {
            _, allErr := newBunCurrencyRepository(persistence.NewCatalogStorage(database)).All(runtimeInstance)
            return allErr
        },
        "product priced in": func(database *bun.DB, runtimeInstance melodycontainercontract.Runtime) error {
            _, pricedErr := newBunProductRepository(persistence.NewCatalogStorage(database)).PricedIn(runtimeInstance, "cur-eur")
            return pricedErr
        },
        "user find by username": func(database *bun.DB, runtimeInstance melodycontainercontract.Runtime) error {
            _, _, findErr := newBunUserRepository(persistence.NewCatalogStorage(database)).FindByUsername(runtimeInstance, "admin")
            return findErr
        },
        "catalog journal latest": func(database *bun.DB, runtimeInstance melodycontainercontract.Runtime) error {
            _, latestErr := newBunCatalogJournalRepository(database).Latest(runtimeInstance, 5)
            return latestErr
        },
        "catalog reading recent": func(database *bun.DB, runtimeInstance melodycontainercontract.Runtime) error {
            _, recentErr := newBunCatalogReadingRepository(database).Recent(runtimeInstance, 5)
            return recentErr
        },
    } {
        t.Run(name, func(t *testing.T) {
            database, recorder := newPoolOfOneBunDatabase()
            outerRefusal := errors.New("the outer unit refuses")

            unitErr := melodybunorm.RunInTransaction(actorRuntimeWithDeadline(t), database, melodybunorm.TransactionOptions{}, func(transactionRuntime melodycontainercontract.Runtime) error {
                if readErr := read(database, transactionRuntime); nil != readErr {
                    return readErr
                }

                return outerRefusal
            })
            if false == errors.Is(unitErr, outerRefusal) {
                t.Fatalf("expected the read to complete on the unit's connection of a pool of one, got %v (%q)", unitErr, recorder.recordedQueries())
            }

            queries := recorder.recordedQueries()
            if 3 > len(queries) || "BEGIN" != queries[0] || "ROLLBACK" != queries[len(queries)-1] {
                t.Fatalf("expected the read between the unit's BEGIN and ROLLBACK, got %q", queries)
            }
        })
    }
}

func TestRepositoryFamilies_RefuseANilRuntimeUnderTheDoorsOwnNameOnBothTwins(t *testing.T) {
    database, recorder := newFakeBunDatabase()
    storage := persistence.NewCatalogStorage(database)

    for door, call := range map[string]func() error{
        "repository.bunCategoryRepository.All": func() error {
            _, allErr := newBunCategoryRepository(persistence.NewCatalogStorage(database)).All(nil)
            return allErr
        },
        "repository.inMemoryCategoryRepository.All": func() error {
            _, allErr := newInMemoryCategoryRepository(true).All(nil)
            return allErr
        },
        "repository.bunCurrencyRepository.UpdateQuote": func() error {
            _, quoteErr := newBunCurrencyRepository(persistence.NewCatalogStorage(database)).UpdateQuote(nil, "cur-eur", entity.NewRateQuote(1, time.Now(), time.Now()))
            return quoteErr
        },
        "repository.inMemoryCurrencyRepository.UpdateQuote": func() error {
            _, quoteErr := newInMemoryCurrencyRepository(true).UpdateQuote(nil, "cur-eur", entity.NewRateQuote(1, time.Now(), time.Now()))
            return quoteErr
        },
        "repository.bunProductRepository.FindById": func() error {
            _, _, findErr := newBunProductRepository(storage).FindById(nil, "prod-1")
            return findErr
        },
        "repository.inMemoryProductRepository.FindById": func() error {
            _, _, findErr := newInMemoryProductRepository(true).FindById(nil, "prod-1")
            return findErr
        },
        "repository.bunUserRepository.Create": func() error {
            return newBunUserRepository(storage).Create(nil, entity.NewUser("", "probe", "probe@example.test", "digest", []string{entity.RoleUser}))
        },
        "repository.inMemoryUserRepository.Create": func() error {
            return newInMemoryUserRepository(true).Create(nil, entity.NewUser("", "probe", "probe@example.test", "digest", []string{entity.RoleUser}))
        },
        "repository.bunCatalogJournalRepository.AppendBatch": func() error {
            return newBunCatalogJournalRepository(database).AppendBatch(nil, []*CatalogJournalEntry{{Action: CatalogJournalActionCreated, Subject: "category", SubjectId: "cat-1"}})
        },
        "repository.inMemoryCatalogJournalRepository.AppendBatch": func() error {
            return newInMemoryCatalogJournalRepository().AppendBatch(nil, []*CatalogJournalEntry{{Action: CatalogJournalActionCreated, Subject: "category", SubjectId: "cat-1"}})
        },
        "repository.bunCatalogReadingRepository.Count": func() error {
            _, countErr := newBunCatalogReadingRepository(database).Count(nil)
            return countErr
        },
        "repository.inMemoryCatalogReadingRepository.Count": func() error {
            _, countErr := newInMemoryCatalogReadingRepository().Count(nil)
            return countErr
        },
    } {
        t.Run(door, func(t *testing.T) {
            callErr := call()

            var refusal *melodyexception.Error
            if false == errors.As(callErr, &refusal) || door != refusal.Context()["door"] {
                t.Fatalf("expected the nil runtime refused by %s, got %v", door, callErr)
            }
        })
    }

    if 0 != len(recorder.recordedQueries()) {
        t.Fatalf("expected no statement sent, got %q", recorder.recordedQueries())
    }
}

func TestBunRepositories_AWriteInsideAUnitOfWorkIsGoneAfterItsRollbackOnMySql(t *testing.T) {
    database := openLiveCatalogDatabase(t)
    outerRuntime := exampleTestRuntimeUnder(t.Context())
    probeSuffix := time.Now().UnixNano()

    categoryRepository := newBunCategoryRepository(persistence.NewCatalogStorage(database))
    currencyRepository := newBunCurrencyRepository(persistence.NewCatalogStorage(database))
    journalRepository := newBunCatalogJournalRepository(database)

    category := entity.NewCategory(fmt.Sprintf("cat-unit-probe-%d", probeSuffix), "Unit of work probe")
    rateAsOf := time.Now().UTC().Truncate(time.Second)
    currency := entity.NewCurrency(fmt.Sprintf("cur-unit-probe-%d", probeSuffix), fmt.Sprintf("UNIT%d", probeSuffix), "Unit of work probe", 1, rateAsOf)

    if createErr := categoryRepository.Create(outerRuntime, category); nil != createErr {
        t.Fatalf("create the probe category: %v", createErr)
    }
    if createErr := currencyRepository.Create(outerRuntime, currency); nil != createErr {
        t.Fatalf("create the probe currency: %v", createErr)
    }
    t.Cleanup(func() {
        _, _ = database.NewDelete().Model((*categoryRow)(nil)).Where("id = ?", category.Id).Exec(context.Background())
        _, _ = database.NewDelete().Model((*currencyRow)(nil)).Where("id = ?", currency.Id).Exec(context.Background())
    })

    t.Run("category update", func(t *testing.T) {
        inRolledBackUnit(t, database, outerRuntime, func(transactionRuntime melodycontainercontract.Runtime) error {
            _, updateErr := categoryRepository.Update(transactionRuntime, entity.NewCategory(category.Id, "Renamed in the unit"))
            return updateErr
        })

        stored, _, findErr := categoryRepository.FindById(outerRuntime, category.Id)
        if nil != findErr || nil == stored || category.Name != stored.Name {
            t.Fatalf("expected the rolled back rename gone, got %+v err=%v", stored, findErr)
        }
    })

    t.Run("category delete", func(t *testing.T) {
        inRolledBackUnit(t, database, outerRuntime, func(transactionRuntime melodycontainercontract.Runtime) error {
            _, deleteErr := categoryRepository.DeleteById(transactionRuntime, category.Id)
            return deleteErr
        })

        if _, found, findErr := categoryRepository.FindById(outerRuntime, category.Id); nil != findErr || false == found {
            t.Fatalf("expected the rolled back delete gone, got found=%v err=%v", found, findErr)
        }
    })

    t.Run("currency create", func(t *testing.T) {
        created := entity.NewCurrency(fmt.Sprintf("cur-unit-created-%d", probeSuffix), fmt.Sprintf("UNITC%d", probeSuffix), "Unit of work probe", 1, rateAsOf)

        inRolledBackUnit(t, database, outerRuntime, func(transactionRuntime melodycontainercontract.Runtime) error {
            if createErr := currencyRepository.Create(transactionRuntime, created); nil != createErr {
                return createErr
            }

            if _, found, findErr := currencyRepository.FindById(transactionRuntime, created.Id); nil != findErr || false == found {
                t.Errorf("expected the unit's read to see its uncommitted currency, got found=%v err=%v", found, findErr)
            }

            return nil
        })

        if _, found, findErr := currencyRepository.FindById(outerRuntime, created.Id); nil != findErr || true == found {
            t.Fatalf("expected the rolled back currency gone, got found=%v err=%v", found, findErr)
        }
    })

    t.Run("currency update", func(t *testing.T) {
        inRolledBackUnit(t, database, outerRuntime, func(transactionRuntime melodycontainercontract.Runtime) error {
            _, updateErr := currencyRepository.Update(transactionRuntime, entity.NewCurrency(currency.Id, currency.Code, "Renamed in the unit", 1, rateAsOf))
            return updateErr
        })

        stored, _, findErr := currencyRepository.FindById(outerRuntime, currency.Id)
        if nil != findErr || nil == stored || currency.Name != stored.Name {
            t.Fatalf("expected the rolled back rename gone, got %+v err=%v", stored, findErr)
        }
    })

    t.Run("currency update quote", func(t *testing.T) {
        inRolledBackUnit(t, database, outerRuntime, func(transactionRuntime melodycontainercontract.Runtime) error {
            later := rateAsOf.Add(time.Hour)
            updated, quoteErr := currencyRepository.UpdateQuote(transactionRuntime, currency.Id, entity.NewRateQuote(2, later, later))
            if nil == quoteErr && false == updated {
                t.Errorf("expected the quote written inside the unit")
            }

            return quoteErr
        })

        stored, _, findErr := currencyRepository.FindById(outerRuntime, currency.Id)
        if nil != findErr || nil == stored || 1 != stored.Rate {
            t.Fatalf("expected the rolled back quote gone, got %+v err=%v", stored, findErr)
        }
    })

    t.Run("currency delete", func(t *testing.T) {
        inRolledBackUnit(t, database, outerRuntime, func(transactionRuntime melodycontainercontract.Runtime) error {
            _, deleteErr := currencyRepository.DeleteById(transactionRuntime, currency.Id)
            return deleteErr
        })

        if _, found, findErr := currencyRepository.FindById(outerRuntime, currency.Id); nil != findErr || false == found {
            t.Fatalf("expected the rolled back delete gone, got found=%v err=%v", found, findErr)
        }
    })

    t.Run("product create, listing, find and category reference", func(t *testing.T) {
        productRepository := newBunProductRepository(persistence.NewCatalogStorage(database))
        productCategory := entity.NewCategory(fmt.Sprintf("cat-unit-probe-product-%d", probeSuffix), "Unit of work probe")
        productCurrency := entity.NewCurrency(fmt.Sprintf("cur-unit-probe-product-%d", probeSuffix), fmt.Sprintf("UNITP%d", probeSuffix), "Unit of work probe", 1, rateAsOf)
        product := entity.NewProduct(fmt.Sprintf("prod-unit-probe-%d", probeSuffix), "Unit of work probe", "Unit of work probe", productCategory.Id, 1, productCurrency.Id, 1, time.Time{}, time.Time{})

        inRolledBackUnit(t, database, outerRuntime, func(transactionRuntime melodycontainercontract.Runtime) error {
            if createErr := categoryRepository.Create(transactionRuntime, productCategory); nil != createErr {
                return createErr
            }

            if createErr := currencyRepository.Create(transactionRuntime, productCurrency); nil != createErr {
                return createErr
            }

            if createErr := productRepository.Create(transactionRuntime, product); nil != createErr {
                return createErr
            }

            if _, found, findErr := productRepository.FindById(transactionRuntime, product.Id); nil != findErr || false == found {
                t.Errorf("expected the unit's find to see its uncommitted product, got found=%v err=%v", found, findErr)
            }

            products, allErr := productRepository.All(transactionRuntime)
            listed := false
            for _, listedProduct := range products {
                listed = listed || product.Id == listedProduct.Id
            }
            if nil != allErr || false == listed {
                t.Errorf("expected the unit's listing to hold its uncommitted product, got listed=%v err=%v", listed, allErr)
            }

            if referenced, referenceErr := productRepository.CategorizedIn(transactionRuntime, productCategory.Id); nil != referenceErr || false == referenced {
                t.Errorf("expected the unit to see its uncommitted product in the probe category, got referenced=%v err=%v", referenced, referenceErr)
            }

            return nil
        })

        if _, found, findErr := productRepository.FindById(outerRuntime, product.Id); nil != findErr || true == found {
            t.Fatalf("expected the rolled back product gone, got found=%v err=%v", found, findErr)
        }
    })

    t.Run("user create, listing and find", func(t *testing.T) {
        userRepository := newBunUserRepository(persistence.NewCatalogStorage(database))
        user := entity.NewUser(fmt.Sprintf("user-unit-probe-%d", probeSuffix), fmt.Sprintf("unit-probe-%d", probeSuffix), fmt.Sprintf("unit-probe-%d@example.test", probeSuffix), "digest", []string{entity.RoleUser})

        inRolledBackUnit(t, database, outerRuntime, func(transactionRuntime melodycontainercontract.Runtime) error {
            if createErr := userRepository.Create(transactionRuntime, user); nil != createErr {
                return createErr
            }

            if _, found, findErr := userRepository.FindById(transactionRuntime, user.Id); nil != findErr || false == found {
                t.Errorf("expected the unit's find to see its uncommitted user, got found=%v err=%v", found, findErr)
            }

            users, allErr := userRepository.All(transactionRuntime)
            listed := false
            for _, listedUser := range users {
                listed = listed || user.Id == listedUser.Id
            }
            if nil != allErr || false == listed {
                t.Errorf("expected the unit's listing to hold its uncommitted user, got listed=%v err=%v", listed, allErr)
            }

            return nil
        })

        if _, found, findErr := userRepository.FindById(outerRuntime, user.Id); nil != findErr || true == found {
            t.Fatalf("expected the rolled back user gone, got found=%v err=%v", found, findErr)
        }
    })

    t.Run("catalog journal append, batch and count", func(t *testing.T) {
        requestId := fmt.Sprintf("unit-probe-%d", probeSuffix)
        entryOf := func() *CatalogJournalEntry {
            return &CatalogJournalEntry{RequestId: requestId, Actor: "probe", Action: CatalogJournalActionCreated, Subject: "category", SubjectId: category.Id, RecordedAt: time.Now().UTC()}
        }

        inRolledBackUnit(t, database, outerRuntime, func(transactionRuntime melodycontainercontract.Runtime) error {
            countBefore, countErr := journalRepository.Count(transactionRuntime)
            if nil != countErr {
                return countErr
            }

            if _, appendErr := journalRepository.Append(transactionRuntime, entryOf()); nil != appendErr {
                return appendErr
            }

            if batchErr := journalRepository.AppendBatch(transactionRuntime, []*CatalogJournalEntry{entryOf(), entryOf()}); nil != batchErr {
                return batchErr
            }

            countAfter, countErr := journalRepository.Count(transactionRuntime)
            if nil != countErr || countBefore+3 != countAfter {
                t.Errorf("expected the unit's count to hold its 3 uncommitted entries over %d, got %d err=%v", countBefore, countAfter, countErr)
            }

            return nil
        })

        left, countErr := database.NewSelect().Model((*catalogJournalRow)(nil)).Where("request_id = ?", requestId).Count(context.Background())
        if nil != countErr || 0 != left {
            t.Fatalf("expected the rolled back entries gone, got %d err=%v", left, countErr)
        }
    })
}

/* the planted row is one the unit holds uncommitted above every committed identifier and the floor, so only a mint that reads the unit's rows mints past it */
func assertAMintInsideAUnitReadsTheUnitsRows(t *testing.T, database *bun.DB, prefix string, committedIdentifierList func(ctx context.Context, executor bun.IDB) ([]string, error), plant func(transactionRuntime melodycontainercontract.Runtime, id string) error, create func(transactionRuntime melodycontainercontract.Runtime) (string, error), find func(runtimeInstance melodycontainercontract.Runtime, id string) (bool, error)) {
    t.Helper()

    outerRuntime := exampleTestRuntimeUnder(t.Context())

    identifierList, listErr := committedIdentifierList(t.Context(), database)
    if nil != listErr {
        t.Fatalf("list: %v", listErr)
    }

    floor, floorErr := mintFloor(t.Context(), database, prefix)
    if nil != floorErr {
        t.Fatalf("floor: %v", floorErr)
    }

    planted := fmt.Sprintf("%s%d", prefix, highestIdSuffix(append(identifierList, floor), prefix)+2)
    minted := ""

    inRolledBackUnit(t, database, outerRuntime, func(transactionRuntime melodycontainercontract.Runtime) error {
        if plantErr := plant(transactionRuntime, planted); nil != plantErr {
            return plantErr
        }

        createdId, createErr := create(transactionRuntime)
        if nil != createErr {
            return createErr
        }
        minted = createdId

        if found, findErr := find(transactionRuntime, minted); nil != findErr || false == found {
            t.Errorf("expected the unit's read to see its minted %s, got found=%v err=%v", minted, found, findErr)
        }

        return nil
    })

    if highestIdSuffix([]string{minted}, prefix) <= highestIdSuffix([]string{planted}, prefix) {
        t.Fatalf("expected the mint past the unit's uncommitted %s, got %s", planted, minted)
    }

    if found, findErr := find(outerRuntime, minted); nil != findErr || true == found {
        t.Fatalf("expected the rolled back %s gone, got found=%v err=%v", minted, found, findErr)
    }

    /* the raise committed on the lock's connection beside the unit: the rolled back identifier is a gap the next mint steps over */
    floorAfter, floorErr := mintFloor(t.Context(), database, prefix)
    if nil != floorErr || highestIdSuffix([]string{floorAfter}, prefix) < highestIdSuffix([]string{minted}, prefix) {
        t.Fatalf("expected the sequence raised to %s past the rollback, got %s err=%v", minted, floorAfter, floorErr)
    }
}

func TestBunRepositories_AMintInsideAUnitOfWorkReadsTheUnitsRowsAndLeavesAGapOnMySql(t *testing.T) {
    database := openLiveCatalogDatabase(t)
    probeSuffix := time.Now().UnixNano()
    storage := persistence.NewCatalogStorage(database)

    t.Run("category", func(t *testing.T) {
        repositoryInstance := newBunCategoryRepository(persistence.NewCatalogStorage(database))

        assertAMintInsideAUnitReadsTheUnitsRows(t, database, "cat-", identifierListOf[categoryRow], func(transactionRuntime melodycontainercontract.Runtime, id string) error {
            _, insertErr := melodybunorm.Executor(transactionRuntime, database).NewInsert().Model(&categoryRow{Id: id, Name: "Planted"}).Exec(transactionRuntime.Context())
            return insertErr
        }, func(transactionRuntime melodycontainercontract.Runtime) (string, error) {
            category := entity.NewCategory("", "Minted in the unit")
            createErr := repositoryInstance.Create(transactionRuntime, category)
            return category.Id, createErr
        }, func(runtimeInstance melodycontainercontract.Runtime, id string) (bool, error) {
            _, found, findErr := repositoryInstance.FindById(runtimeInstance, id)
            return found, findErr
        })
    })

    t.Run("currency", func(t *testing.T) {
        repositoryInstance := newBunCurrencyRepository(persistence.NewCatalogStorage(database))
        rateAsOf := time.Now().UTC().Truncate(time.Second)

        assertAMintInsideAUnitReadsTheUnitsRows(t, database, "cur-", identifierListOf[currencyRow], func(transactionRuntime melodycontainercontract.Runtime, id string) error {
            _, insertErr := melodybunorm.Executor(transactionRuntime, database).NewInsert().Model(newCurrencyRow(entity.NewCurrency(id, fmt.Sprintf("PLANT%d", probeSuffix), "Planted", 1, rateAsOf))).Exec(transactionRuntime.Context())
            return insertErr
        }, func(transactionRuntime melodycontainercontract.Runtime) (string, error) {
            currency := entity.NewCurrency("", fmt.Sprintf("MINT%d", probeSuffix), "Minted in the unit", 1, rateAsOf)
            createErr := repositoryInstance.Create(transactionRuntime, currency)
            return currency.Id, createErr
        }, func(runtimeInstance melodycontainercontract.Runtime, id string) (bool, error) {
            _, found, findErr := repositoryInstance.FindById(runtimeInstance, id)
            return found, findErr
        })
    })

    t.Run("product", func(t *testing.T) {
        repositoryInstance := newBunProductRepository(storage)
        categoryId := fmt.Sprintf("cat-unit-probe-product-%d", probeSuffix)
        currencyId := fmt.Sprintf("cur-unit-probe-product-%d", probeSuffix)
        rateAsOf := time.Now().UTC().Truncate(time.Second)

        assertAMintInsideAUnitReadsTheUnitsRows(t, database, "prod-", identifierListOf[productRow], func(transactionRuntime melodycontainercontract.Runtime, id string) error {
            executor := melodybunorm.Executor(transactionRuntime, database)
            ctx := transactionRuntime.Context()
            now := time.Now().UTC()

            if _, insertErr := executor.NewInsert().Model(&categoryRow{Id: categoryId, Name: "Planted"}).Exec(ctx); nil != insertErr {
                return insertErr
            }
            if _, insertErr := executor.NewInsert().Model(newCurrencyRow(entity.NewCurrency(currencyId, fmt.Sprintf("PROD%d", probeSuffix), "Planted", 1, rateAsOf))).Exec(ctx); nil != insertErr {
                return insertErr
            }
            _, insertErr := executor.NewInsert().Model(newProductRow(entity.NewProduct(id, "Planted", "Planted", categoryId, 1, currencyId, 1, now, now))).Exec(ctx)
            return insertErr
        }, func(transactionRuntime melodycontainercontract.Runtime) (string, error) {
            product := entity.NewProduct("", "Minted in the unit", "Minted in the unit", categoryId, 1, currencyId, 1, time.Time{}, time.Time{})
            createErr := repositoryInstance.Create(transactionRuntime, product)
            return product.Id, createErr
        }, func(runtimeInstance melodycontainercontract.Runtime, id string) (bool, error) {
            _, found, findErr := repositoryInstance.FindById(runtimeInstance, id)
            return found, findErr
        })
    })

    t.Run("user", func(t *testing.T) {
        repositoryInstance := newBunUserRepository(storage)

        assertAMintInsideAUnitReadsTheUnitsRows(t, database, "user-", identifierListOf[userRow], func(transactionRuntime melodycontainercontract.Runtime, id string) error {
            _, insertErr := melodybunorm.Executor(transactionRuntime, database).NewInsert().Model(newUserRow(entity.NewUser(id, fmt.Sprintf("planted-%d", probeSuffix), fmt.Sprintf("planted-%d@example.test", probeSuffix), "digest", []string{entity.RoleUser}))).Exec(transactionRuntime.Context())
            return insertErr
        }, func(transactionRuntime melodycontainercontract.Runtime) (string, error) {
            user := entity.NewUser("", fmt.Sprintf("minted-%d", probeSuffix), fmt.Sprintf("minted-%d@example.test", probeSuffix), "digest", []string{entity.RoleUser})
            createErr := repositoryInstance.Create(transactionRuntime, user)
            return user.Id, createErr
        }, func(runtimeInstance melodycontainercontract.Runtime, id string) (bool, error) {
            _, found, findErr := repositoryInstance.FindById(runtimeInstance, id)
            return found, findErr
        })
    })
}

func TestInsertWithMintedIdentifier_RefusesOnlyWhenThePoolCapCannotGiveTheCreateItsConnection(t *testing.T) {
    createCategory := func(id string) func(storage *persistence.CatalogStorage, runtimeInstance melodycontainercontract.Runtime) error {
        return func(storage *persistence.CatalogStorage, runtimeInstance melodycontainercontract.Runtime) error {
            return newBunCategoryRepository(storage).Create(runtimeInstance, entity.NewCategory(id, "Probe"))
        }
    }
    createUser := func(storage *persistence.CatalogStorage, runtimeInstance melodycontainercontract.Runtime) error {
        return newBunUserRepository(storage).Create(runtimeInstance, entity.NewUser("", "probe", "probe@example.test", "digest", []string{entity.RoleUser}))
    }
    createProduct := func(storage *persistence.CatalogStorage, runtimeInstance melodycontainercontract.Runtime) error {
        return newBunProductRepository(storage).Create(runtimeInstance, entity.NewProduct("", "Probe", "Probe", "cat-1", 1, "cur-1", 1, time.Time{}, time.Time{}))
    }

    for name, testCase := range map[string]struct {
        poolCap      int
        insideAUnit  bool
        create       func(storage *persistence.CatalogStorage, runtimeInstance melodycontainercontract.Runtime) error
        refused      bool
        auditEntries int
    }{
        "a category mint on a pool of one outside a unit":                {poolCap: 1, create: createCategory(""), auditEntries: 1},
        "a user mint on a pool of one outside a unit":                    {poolCap: 1, create: createUser, auditEntries: 1},
        "a product mint on a pool of one outside a unit":                 {poolCap: 1, create: createProduct, auditEntries: 1},
        "a category mint on a pool of two inside a unit":                 {poolCap: 2, insideAUnit: true, create: createCategory(""), auditEntries: 1},
        "a user mint on a pool of two inside a unit":                     {poolCap: 2, insideAUnit: true, create: createUser, auditEntries: 1},
        "a supplied numeric tail on a pool of two inside a unit":         {poolCap: 2, insideAUnit: true, create: createCategory("cat-5"), auditEntries: 1},
        "a category mint on a pool of one inside a unit":                 {poolCap: 1, insideAUnit: true, create: createCategory(""), refused: true},
        "a user mint on a pool of one inside a unit":                     {poolCap: 1, insideAUnit: true, create: createUser, refused: true},
        "a supplied numeric tail on a pool of one inside a unit":         {poolCap: 1, insideAUnit: true, create: createCategory("cat-5"), refused: true},
        "a supplied identifier without one on a pool of one in a unit":   {poolCap: 1, insideAUnit: true, create: createCategory("cat-probe"), auditEntries: 1},
    } {
        t.Run(name, func(t *testing.T) {
            database, recorder := newFakeBunDatabase()
            database.DB.SetMaxOpenConns(testCase.poolCap)
            recorder.queryHook = identifierMintLockAnswering(1)
            storage := persistence.NewCatalogStorage(database)

            runtimeInstance := actorRuntimeWithDeadline(t)
            var createErr error
            if true == testCase.insideAUnit {
                createErr = melodybunorm.RunInTransaction(runtimeInstance, database, melodybunorm.TransactionOptions{}, func(transactionRuntime melodycontainercontract.Runtime) error {
                    return testCase.create(storage, transactionRuntime)
                })
            } else {
                createErr = testCase.create(storage, runtimeInstance)
            }

            if testCase.refused != errors.Is(createErr, ErrIdentifierMintNeedsASecondConnection) {
                t.Fatalf("expected refused=%v, got %v (%q)", testCase.refused, createErr, recorder.recordedQueries())
            }

            if true == testCase.refused {
                if 0 != recorder.countMatching(isSequenceRaise) || 0 != recorder.countMatching(func(query string) bool { return true == strings.Contains(query, "GET_LOCK") }) {
                    t.Fatalf("expected the refusal before the lock and the raise, got %q", recorder.recordedQueries())
                }

                return
            }

            if nil != createErr {
                t.Fatalf("expected the create to complete within the pool's cap, got %v (%q)", createErr, recorder.recordedQueries())
            }

            assertAuditInsertsNameTheActor(t, recorder, testCase.auditEntries)
        })
    }
}

func TestBunRepositories_AMintOnAPoolOfOneOutsideAUnitAndOnAPoolOfTwoInsideOneCompletesOnMySql(t *testing.T) {
    lockedDatabase := openLiveCatalogDatabase(t)
    probeSuffix := time.Now().UnixNano()

    removeCommitted := func(t *testing.T, model any, auditEntity string, id string) {
        t.Cleanup(func() {
            if _, deleteErr := lockedDatabase.NewDelete().Model(model).Where("id = ?", id).Exec(context.Background()); nil != deleteErr {
                t.Errorf("remove the probe %s: %v", id, deleteErr)
            }
            if "" == auditEntity {
                return
            }
            if _, deleteErr := lockedDatabase.NewDelete().Table(persistence.AuditTable).Where("entity = ?", auditEntity).Where("entity_id = ?", id).Exec(context.Background()); nil != deleteErr {
                t.Errorf("remove the probe %s's audit entry: %v", id, deleteErr)
            }
        })
    }

    t.Run("category on a pool of one outside a unit", func(t *testing.T) {
        database := openLiveCappedDatabase(t, 1)
        category := entity.NewCategory("", fmt.Sprintf("Pool of one %d", probeSuffix))

        createErr := newBunCategoryRepository(persistence.NewCatalogStorage(database)).Create(actorRuntimeWithDeadline(t), category)
        if "" != category.Id {
            removeCommitted(t, (*categoryRow)(nil), "", category.Id)
        }
        if nil != createErr {
            t.Fatalf("expected the mint on a pool of one outside a unit, got %v", createErr)
        }
    })

    t.Run("user on a pool of one outside a unit", func(t *testing.T) {
        database := openLiveCappedDatabase(t, 1)
        user := entity.NewUser("", fmt.Sprintf("pool-of-one-%d", probeSuffix), fmt.Sprintf("pool-of-one-%d@example.test", probeSuffix), "digest", []string{entity.RoleUser})

        createErr := newBunUserRepository(persistence.NewCatalogStorage(database)).Create(actorRuntimeWithDeadline(t), user)
        if "" != user.Id {
            removeCommitted(t, (*userRow)(nil), persistence.AuditEntityUser, user.Id)
        }
        if nil != createErr {
            t.Fatalf("expected the audited mint on a pool of one outside a unit, got %v", createErr)
        }

        var auditCount int
        if countErr := lockedDatabase.NewSelect().Table(persistence.AuditTable).ColumnExpr("count(*)").Where("entity = ?", persistence.AuditEntityUser).Where("entity_id = ?", user.Id).Scan(t.Context(), &auditCount); nil != countErr || 1 != auditCount {
            t.Fatalf("expected one audit entry for %s, got %d err=%v", user.Id, auditCount, countErr)
        }
    })

    t.Run("product on a pool of one outside a unit", func(t *testing.T) {
        database := openLiveCappedDatabase(t, 1)
        runtimeInstance := actorRuntimeWithDeadline(t)

        category := entity.NewCategory("", fmt.Sprintf("Pool of one product %d", probeSuffix))
        createErr := newBunCategoryRepository(persistence.NewCatalogStorage(database)).Create(runtimeInstance, category)
        if "" != category.Id {
            removeCommitted(t, (*categoryRow)(nil), "", category.Id)
        }
        if nil != createErr {
            t.Fatalf("expected the product's category minted, got %v", createErr)
        }

        currency := entity.NewCurrency("", fmt.Sprintf("ONE%d", probeSuffix), "Pool of one", 1, time.Now().UTC().Truncate(time.Second))
        createErr = newBunCurrencyRepository(persistence.NewCatalogStorage(database)).Create(runtimeInstance, currency)
        if "" != currency.Id {
            removeCommitted(t, (*currencyRow)(nil), "", currency.Id)
        }
        if nil != createErr {
            t.Fatalf("expected the product's currency minted, got %v", createErr)
        }

        product := entity.NewProduct("", fmt.Sprintf("Pool of one %d", probeSuffix), "Pool of one", category.Id, 1, currency.Id, 1, time.Time{}, time.Time{})
        createErr = newBunProductRepository(persistence.NewCatalogStorage(database)).Create(runtimeInstance, product)
        if "" != product.Id {
            removeCommitted(t, (*productRow)(nil), persistence.AuditEntityProduct, product.Id)
        }
        if nil != createErr {
            t.Fatalf("expected the audited product mint on a pool of one outside a unit, got %v", createErr)
        }

        var auditCount int
        if countErr := lockedDatabase.NewSelect().Table(persistence.AuditTable).ColumnExpr("count(*)").Where("entity = ?", persistence.AuditEntityProduct).Where("entity_id = ?", product.Id).Scan(t.Context(), &auditCount); nil != countErr || 1 != auditCount {
            t.Fatalf("expected one audit entry for %s, got %d err=%v", product.Id, auditCount, countErr)
        }
    })

    t.Run("category and user on a pool of two inside a unit", func(t *testing.T) {
        database := openLiveCappedDatabase(t, 2)
        storage := persistence.NewCatalogStorage(database)
        category := entity.NewCategory("", fmt.Sprintf("Pool of two %d", probeSuffix))
        user := entity.NewUser("", fmt.Sprintf("pool-of-two-%d", probeSuffix), fmt.Sprintf("pool-of-two-%d@example.test", probeSuffix), "digest", []string{entity.RoleUser})

        inRolledBackUnit(t, database, actorRuntimeWithDeadline(t), func(transactionRuntime melodycontainercontract.Runtime) error {
            if createErr := newBunCategoryRepository(persistence.NewCatalogStorage(database)).Create(transactionRuntime, category); nil != createErr {
                return createErr
            }

            return newBunUserRepository(storage).Create(transactionRuntime, user)
        })

        if "" == category.Id || "" == user.Id {
            t.Fatalf("expected both mints inside the unit, got %q and %q", category.Id, user.Id)
        }
    })
}

func isUserInsert(query string) bool {
    return true == strings.HasPrefix(query, "INSERT INTO `melody_example_v4_user`")
}

func newPinnedAuditedCreateDatabase() (*bun.DB, *queryRecorder, *insertHandleRecorder) {
    database, recorder := newPoolOfOneBunDatabase()
    recorder.queryHook = identifierMintLockAnswering(1)

    handleRecorder := &insertHandleRecorder{}
    database.AddQueryHook(handleRecorder)

    return database, recorder, handleRecorder
}

func createUserOnThePinnedConnection(t *testing.T, database *bun.DB) error {
    return newBunUserRepository(persistence.NewCatalogStorage(database)).Create(actorRuntimeWithDeadline(t), entity.NewUser("", "probe", "probe@example.test", "digest", []string{entity.RoleUser}))
}

func assertTransactionAroundTheAuditedInsert(t *testing.T, recorder *queryRecorder, end string) {
    t.Helper()

    queries := recorder.recordedQueries()
    begin := indexOfFirstQuery(queries, func(query string) bool { return "BEGIN" == query })
    if -1 == begin || len(queries) < begin+4 || false == isUserInsert(queries[begin+1]) || false == isAuditInsert(queries[begin+2]) || end != queries[begin+3] {
        t.Fatalf("expected BEGIN, the row, its audit entry and %s in that order, got %q", end, queries)
    }

    for _, statement := range []string{"BEGIN", "COMMIT", "ROLLBACK"} {
        expected := 0
        if "BEGIN" == statement || end == statement {
            expected = 1
        }

        if count := recorder.countMatching(func(query string) bool { return statement == query }); expected != count {
            t.Fatalf("expected %d %s, got %d: %q", expected, statement, count, queries)
        }
    }
}

func TestAuditedInsert_OnThePinnedConnectionWritesTheRowAndItsEntryInItsTransaction(t *testing.T) {
    database, recorder, handleRecorder := newPinnedAuditedCreateDatabase()

    if createErr := createUserOnThePinnedConnection(t, database); nil != createErr {
        t.Fatalf("expected the audited mint on a pool of one, got %v (%q)", createErr, recorder.recordedQueries())
    }

    assertTransactionAroundTheAuditedInsert(t, recorder, "COMMIT")

    for name, matcher := range map[string]func(query string) bool{"the row": isUserInsert, "the audit entry": isAuditInsert} {
        if handle := handleRecorder.handleOf(matcher); "*sql.Tx" != handle {
            t.Fatalf("expected %s written through the transaction, got %q", name, handle)
        }
    }
}

func TestAuditedInsert_OnThePinnedConnectionARefusedEntryRollsTheRowBackAndReachesTheCaller(t *testing.T) {
    refusal := errors.New("the audit entry is refused")

    database, recorder, _ := newPinnedAuditedCreateDatabase()
    recorder.execErr = func(query string) error {
        if true == isAuditInsert(query) {
            return refusal
        }

        return nil
    }

    if createErr := createUserOnThePinnedConnection(t, database); false == errors.Is(createErr, refusal) {
        t.Fatalf("expected the audit entry's refusal, got %v", createErr)
    }

    assertTransactionAroundTheAuditedInsert(t, recorder, "ROLLBACK")
}

func TestAuditedInsert_OnThePinnedConnectionAnswersAFailureAsTheTrackerDoes(t *testing.T) {
    failure := errors.New("the server refused the statement")

    for name, testCase := range map[string]struct {
        rowErr    error
        commitErr error
        message   string
    }{
        "a refused row":    {rowErr: failure, message: "audited insert failed"},
        "a refused commit": {commitErr: failure, message: "audited write transaction failed"},
    } {
        t.Run(name, func(t *testing.T) {
            database, recorder, _ := newPinnedAuditedCreateDatabase()
            recorder.commitErr = testCase.commitErr
            recorder.execErr = func(query string) error {
                if true == isUserInsert(query) {
                    return testCase.rowErr
                }

                return nil
            }

            createErr := createUserOnThePinnedConnection(t, database)

            var wrapped *melodyexception.Error
            if false == errors.As(createErr, &wrapped) || testCase.message != wrapped.Message() || persistence.AuditEntityUser != wrapped.Context()["entity"] || false == errors.Is(createErr, failure) {
                t.Fatalf("expected %q naming the entity over the failure, got %v", testCase.message, createErr)
            }
        })
    }

    t.Run("a taken username still answered as taken", func(t *testing.T) {
        database, recorder, _ := newPinnedAuditedCreateDatabase()
        recorder.execErr = func(query string) error {
            if true == isUserInsert(query) {
                return fmt.Errorf("Error 1062 (23000): Duplicate entry 'probe' for key 'melody_example_v4_user.%s'", migration.UserUsernameIndexName)
            }

            return nil
        }

        if createErr := createUserOnThePinnedConnection(t, database); false == errors.Is(createErr, ErrUsernameAlreadyExists) {
            t.Fatalf("expected the taken username, got %v", createErr)
        }
    })
}
