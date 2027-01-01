package repository

import (
    "context"
    "database/sql/driver"
    "errors"
    "strings"
    "testing"
    "time"

    "github.com/precision-soft/melody/v4/.example/entity"
    "github.com/precision-soft/melody/v4/.example/persistence"
)

func picturedProductRowAnswering(present bool, pictureKey string) func(query string) ([]string, [][]driver.Value, error) {
    return func(query string) ([]string, [][]driver.Value, error) {
        if false == present || false == strings.HasPrefix(query, "SELECT") || false == strings.Contains(query, "melody_example_v4_product") {
            return []string{}, nil, nil
        }

        if true == strings.Contains(query, "picture_key") {
            return []string{"id", "name", "picture_key"}, [][]driver.Value{{"prod-7", "Probe", pictureKey}}, nil
        }

        return []string{"id", "name", "version"}, [][]driver.Value{{"prod-7", "Probe", int64(3)}}, nil
    }
}

func TestBunProductRepository_ReplacePictureWritesTheKeyAloneOnTheLockedRowAndAnswersTheReplacedOne(t *testing.T) {
    database, recorder := newFakeBunDatabase()
    recorder.queryHook = picturedProductRowAnswering(true, "product/70726f642d37/old")

    replacement, found, replaceErr := newBunProductRepository(persistence.NewCatalogStorage(database)).ReplacePicture(exampleTestRuntime(), "prod-7", time.Time{}, "product/70726f642d37/new")
    if nil != replaceErr || false == found || "product/70726f642d37/old" != replacement.PreviousPictureKey || "product/70726f642d37/new" != replacement.Product.PictureKey || "Probe" != replacement.Product.Name {
        t.Fatalf("expected the replaced key and the product answered, got %+v, %t, %v", replacement, found, replaceErr)
    }

    queries := recorder.recordedQueries()
    beginAt := indexOfFirstQuery(queries, func(query string) bool { return "BEGIN" == query })
    lockAt := indexOfFirstQuery(queries, func(query string) bool { return true == strings.Contains(query, "FOR UPDATE") })
    updateAt := indexOfFirstQuery(queries, func(query string) bool { return true == strings.HasPrefix(query, "UPDATE `melody_example_v4_product`") })
    auditAt := indexOfFirstQuery(queries, func(query string) bool { return true == strings.HasPrefix(query, "INSERT INTO") && true == strings.Contains(query, "audit") })
    commitAt := indexOfFirstQuery(queries, func(query string) bool { return "COMMIT" == query })
    if false == (0 <= beginAt && beginAt < lockAt && lockAt < updateAt && updateAt < auditAt && auditAt < commitAt) {
        t.Fatalf("expected BEGIN, the locked read, the update, the audit entry and COMMIT in order, got %q", queries)
    }

    update := queries[updateAt]
    if false == strings.Contains(update, "`picture_key` = 'product/70726f642d37/new'") || true == strings.Contains(update, "`name`") || true == strings.Contains(update, "`price`") {
        t.Fatalf("expected the update to set the picture key and leave the details, got %s", update)
    }
}

func TestBunProductRepository_ReplacePictureOfAnAbsentRowAnswersNotFoundAndWritesNothing(t *testing.T) {
    database, recorder := newFakeBunDatabase()
    recorder.queryHook = picturedProductRowAnswering(false, "")

    _, found, replaceErr := newBunProductRepository(persistence.NewCatalogStorage(database)).ReplacePicture(exampleTestRuntime(), "prod-7", time.Time{}, "product/70726f642d37/new")
    if nil != replaceErr || true == found {
        t.Fatalf("expected not found, got %t, %v", found, replaceErr)
    }

    if 0 != recorder.countMatching(func(query string) bool { return true == strings.HasPrefix(query, "UPDATE") || true == strings.HasPrefix(query, "INSERT") }) {
        t.Fatalf("expected no write, got %q", recorder.recordedQueries())
    }
}

func TestBunProductRepository_ReplacePictureOfARowCreatedAtAnotherInstantAnswersNotFoundAndWritesNothing(t *testing.T) {
    database, recorder := newFakeBunDatabase()
    recorder.queryHook = picturedProductRowAnswering(true, "product/70726f642d37/old")

    _, found, replaceErr := newBunProductRepository(persistence.NewCatalogStorage(database)).ReplacePicture(exampleTestRuntime(), "prod-7", time.Date(2026, 12, 6, 1, 0, 0, 0, time.UTC), "product/70726f642d37/new")
    if nil != replaceErr || true == found {
        t.Fatalf("expected a product created again under the id answered not found, got %t, %v", found, replaceErr)
    }

    if 0 != recorder.countMatching(func(query string) bool { return true == strings.HasPrefix(query, "UPDATE") || true == strings.HasPrefix(query, "INSERT") }) {
        t.Fatalf("expected no write, got %q", recorder.recordedQueries())
    }
}

func TestBunProductRepository_ReplacePictureMarksOnlyAFailureKnownToPrecedeTheCommitAsNotRecorded(t *testing.T) {
    for name, scenario := range map[string]struct {
        execErr     func(query string) error
        commitErr   error
        notRecorded bool
    }{
        "the update refused":                     {execErr: func(query string) error { return errors.New("refused") }, notRecorded: true},
        "the commit refused on an ended context": {commitErr: context.Canceled, notRecorded: true},
        "the commit's answer lost":               {commitErr: errors.New("the connection dropped at COMMIT"), notRecorded: false},
    } {
        database, recorder := newFakeBunDatabase()
        recorder.queryHook = picturedProductRowAnswering(true, "product/70726f642d37/old")
        recorder.execErr = scenario.execErr
        recorder.commitErr = scenario.commitErr

        _, found, replaceErr := newBunProductRepository(persistence.NewCatalogStorage(database)).ReplacePicture(exampleTestRuntime(), "prod-7", time.Time{}, "product/70726f642d37/new")
        if nil == replaceErr || true == found || scenario.notRecorded != errors.Is(replaceErr, ErrPictureKeyNotRecorded) {
            t.Fatalf("%s: expected the failure marked not recorded %t, got %t, %v", name, scenario.notRecorded, found, replaceErr)
        }
    }
}

func TestBunProductRepository_DeleteByIdAnswersTheDeletedRowsPictureKey(t *testing.T) {
    database, recorder := newFakeBunDatabase()
    recorder.queryHook = picturedProductRowAnswering(true, "product/70726f642d37/stored")

    pictureKey, deleted, deleteErr := newBunProductRepository(persistence.NewCatalogStorage(database)).DeleteById(exampleTestRuntime(), "prod-7")
    if nil != deleteErr || false == deleted || "product/70726f642d37/stored" != pictureKey {
        t.Fatalf("expected the deleted row's key, got %q, %t, %v", pictureKey, deleted, deleteErr)
    }
}

func TestBunProductRepository_UpdateOfTheDetailsLeavesThePictureKeyUnwritten(t *testing.T) {
    database, recorder := newFakeBunDatabase()
    recorder.queryHook = picturedProductRowAnswering(true, "product/70726f642d37/stored")

    instant := time.Date(2026, 12, 6, 1, 0, 0, 0, time.UTC)
    product := entity.NewProduct("prod-7", "Renamed", "A probe", "cat-1", 1, "cur-1", 1, instant, instant)

    updated, updateErr := newBunProductRepository(persistence.NewCatalogStorage(database)).Update(exampleTestRuntime(), product, 3)
    if nil != updateErr || false == updated {
        t.Fatalf("expected the product updated, got %t, %v", updated, updateErr)
    }

    update := recorder.firstMatching(func(query string) bool { return true == strings.HasPrefix(query, "UPDATE `melody_example_v4_product`") })
    if false == strings.Contains(update, "`name` = 'Renamed'") || true == strings.Contains(update, "picture_key") || false == strings.Contains(update, "`version` = 4") {
        t.Fatalf("expected the details written under the next version and the picture key left, got %s", update)
    }
    if "product/70726f642d37/stored" != product.PictureKey {
        t.Fatalf("expected the updated product to answer the row's picture key read under the lock, got %q", product.PictureKey)
    }
}

func TestBunProductRepository_AnUpdateNamingAnOlderVersionIsRefusedUnderTheRowLockAndWritesNothing(t *testing.T) {
    database, recorder := newFakeBunDatabase()
    recorder.queryHook = picturedProductRowAnswering(true, "")

    instant := time.Date(2026, 12, 6, 1, 0, 0, 0, time.UTC)
    product := entity.NewProduct("prod-7", "Renamed", "A probe", "cat-1", 1, "cur-1", 1, instant, instant)

    updated, updateErr := newBunProductRepository(persistence.NewCatalogStorage(database)).Update(exampleTestRuntime(), product, 2)
    if false == errors.Is(updateErr, ErrProductVersionConflict) || false == updated {
        t.Fatalf("expected the stale version refused on a found product, got %t, %v", updated, updateErr)
    }

    queries := recorder.recordedQueries()
    if 0 > indexOfFirstQuery(queries, func(query string) bool { return true == strings.Contains(query, "FOR UPDATE") }) {
        t.Fatalf("expected the version read under the row lock, got %q", queries)
    }

    if 0 <= indexOfFirstQuery(queries, func(query string) bool { return true == strings.HasPrefix(query, "UPDATE `melody_example_v4_product`") }) {
        t.Fatalf("expected no write for a stale version, got %q", queries)
    }
}
