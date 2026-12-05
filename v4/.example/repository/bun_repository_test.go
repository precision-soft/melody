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

func identicalUpdateDatabase(presentAtReRead bool) *bun.DB {
    database, recorder := newFakeBunDatabase()
    recorder.rowsAffected = func(query string) int64 {
        return 0
    }

    reads := 0
    recorder.queryHook = func(query string) ([]string, [][]driver.Value, error) {
        if true == strings.Contains(query, "count(*)") {
            return []string{"count"}, [][]driver.Value{{int64(0)}}, nil
        }

        if true == strings.Contains(query, "(id = ") {
            reads = reads + 1
            if 1 == reads || true == presentAtReRead {
                return []string{"id"}, [][]driver.Value{{"row-1"}}, nil
            }
        }

        return []string{}, nil, nil
    }

    return database
}

func identicalUpdateDoors() map[string]func(database *bun.DB) (bool, error) {
    return map[string]func(database *bun.DB) (bool, error){
        "currency": func(database *bun.DB) (bool, error) {
            return newBunCurrencyRepository(database).Update(context.Background(), entity.NewCurrency("cur-1", "EUR", "Euro", 1, time.Date(2026, time.August, 14, 12, 0, 0, 0, time.UTC)))
        },
        "category": func(database *bun.DB) (bool, error) {
            return newBunCategoryRepository(database).Update(context.Background(), entity.NewCategory("cat-1", "Peripherals"))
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

func TestUpdateOfARowGoneBeforeTheWriteIsAnsweredAsAbsent(t *testing.T) {
    for name, update := range identicalUpdateDoors() {
        t.Run(name, func(t *testing.T) {
            found, updateErr := update(identicalUpdateDatabase(false))
            if nil != updateErr || true == found {
                t.Fatalf("expected a row gone before the write to be answered as absent, got found=%v err=%v", found, updateErr)
            }
        })
    }
}

func identifierMintLockAnswering(acquired int64) func(query string) ([]string, [][]driver.Value, error) {
    return func(query string) ([]string, [][]driver.Value, error) {
        if true == strings.Contains(query, "GET_LOCK") {
            return []string{"acquired"}, [][]driver.Value{{acquired}}, nil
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

    repository := &bunCategoryRepository{database: database}
    category := entity.NewCategory("", "Probe")

    if createErr := repository.Create(context.Background(), category); nil != createErr {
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

    repository := &bunCategoryRepository{database: database}

    if createErr := repository.Create(context.Background(), entity.NewCategory("cat-supplied", "Probe")); nil != createErr {
        t.Fatalf("unexpected create error: %v", createErr)
    }

    if lockCount := recorder.countMatching(func(query string) bool {
        return true == strings.Contains(query, "GET_LOCK")
    }); 0 != lockCount {
        t.Fatalf("expected no lock around a supplied identifier, got %v", recorder.recordedQueries())
    }
}

/* GET_LOCK answers 0 when its wait runs out; the create is refused rather than minting outside the lock */
func TestInsertWithMintedIdentifier_RefusesWhenTheLockIsNotTaken(t *testing.T) {
    database, recorder := newFakeBunDatabase()
    recorder.queryHook = identifierMintLockAnswering(0)

    repository := &bunCategoryRepository{database: database}

    createErr := repository.Create(context.Background(), entity.NewCategory("", "Probe"))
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

    createErr := (&bunCategoryRepository{database: database}).Create(ctx, entity.NewCategory("", "Probe"))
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

    insertErr := insertWithMintedIdentifier(
        context.Background(),
        nil,
        productIdentifierMintLockName,
        identifierSequence{prefix: "prod-", identifier: func() string { return "prod-supplied" }},
        false,
        func(floor string) error {
            t.Fatalf("expected no mint for a supplied identifier")

            return nil
        },
        func() error {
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
    if createErr := (&bunCategoryRepository{database: database}).Create(context.Background(), category); nil != createErr {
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

        if createErr := (&bunCategoryRepository{database: database}).Create(context.Background(), entity.NewCategory(supplied, "Probe")); nil != createErr {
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
        context.Background(),
        database,
        productIdentifierMintLockName,
        identifierSequence{prefix: "prod-", identifier: func() string { return "prod-9" }},
        false,
        func(floor string) error { return nil },
        func() error {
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
    if createErr := (&bunCategoryRepository{database: database}).Create(context.Background(), category); nil != createErr {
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

    createErr := (&bunCategoryRepository{database: database}).Create(context.Background(), entity.NewCategory("", "Probe"))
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

        createErr := (&bunCategoryRepository{database: database}).Create(context.Background(), entity.NewCategory(identifier, "Probe"))
        if false == errors.Is(createErr, ErrIdentifierAtCeiling) {
            t.Fatalf("%s: expected the ceiling refused, got %v", identifier, createErr)
        }

        if 0 != len(recorder.recordedQueries()) {
            t.Fatalf("%s: expected the refusal before the sequence is raised, got %v", identifier, recorder.recordedQueries())
        }
    }

    database, recorder := newFakeBunDatabase()
    recorder.queryHook = identifierMintLockAnswering(1)
    if createErr := (&bunCategoryRepository{database: database}).Create(context.Background(), entity.NewCategory("cat-9223372032559808510", "Probe")); nil != createErr {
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

    deleted, deleteErr := newBunProductRepository(persistence.NewCatalogStorage(database)).DeleteById(exampleTestRuntime(), "prod-7")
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
}

func TestBunProductRepository_DeleteOfAnAbsentRowAnswersFalseAndWritesNothing(t *testing.T) {
    database, recorder := newFakeBunDatabase()
    recorder.queryHook = productRowAnswering(false)

    deleted, deleteErr := newBunProductRepository(persistence.NewCatalogStorage(database)).DeleteById(exampleTestRuntime(), "prod-7")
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
        deleted, deleteErr := repositoryInstance.DeleteById(transactionRuntime, "prod-7")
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
        "category": {build: newCategorySeeder},
        "currency": {build: newCurrencySeeder},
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
            deleted, deleteErr := newBunProductRepository(persistence.NewCatalogStorage(database)).DeleteById(runtimeInstance, "prod-7")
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
            _, deleteErr := newBunProductRepository(storage).DeleteById(nil, "prod-1")
            return deleteErr
        },
        "in-memory product delete": func() error {
            _, deleteErr := newInMemoryProductRepository(true).DeleteById(nil, "prod-1")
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
