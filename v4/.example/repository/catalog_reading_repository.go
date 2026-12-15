package repository

import (
    "context"
    "errors"
    "fmt"
    "time"

    "github.com/precision-soft/melody/v4/.example/migration"
    "github.com/precision-soft/melody/v4/.example/persistence"
    melodycontainer "github.com/precision-soft/melody/v4/container"
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
)

const ServiceCatalogReadingRepository = "service.example.catalog_reading_repository"

type CatalogReadingRecord struct {
    TakenAt      time.Time
    Headline     string
    Payload      string
    ProductCount int
    JournalCount int
}

var ErrReadingAlreadyRecorded = errors.New("reading already recorded")

type CatalogReadingRepository interface {
    Append(runtimeInstance melodycontainercontract.Runtime, reading *CatalogReadingRecord) error

    Recent(runtimeInstance melodycontainercontract.Runtime, limit int) ([]*CatalogReadingRecord, error)

    Count(runtimeInstance melodycontainercontract.Runtime) (int, error)
}

func MustGetCatalogReadingRepository(ctx context.Context, resolver melodycontainercontract.Resolver) CatalogReadingRepository {
    return melodycontainer.MustFromResolver[CatalogReadingRepository](ctx, resolver, ServiceCatalogReadingRepository)
}

//melody:service ServiceCatalogReadingRepository
func NewCatalogReadingRepository(storage *persistence.ArchiveStorage) (CatalogReadingRepository, error) {
    if false == storage.IsPersistent() {
        return newInMemoryCatalogReadingRepository(), nil
    }

    migrateErr := migration.EnsureArchiveMigrated(storage.Context(), storage.Database())
    if nil != migrateErr {
        return nil, storage.MarkOutage(migrateErr)
    }

    return newBunCatalogReadingRepository(storage.Database(), storage.MarkOutage), nil
}

func validateCatalogReading(reading *CatalogReadingRecord) error {
    if nil == reading {
        return fmt.Errorf("reading is required")
    }

    if true == reading.TakenAt.IsZero() {
        return fmt.Errorf("taken at is required")
    }

    if "" == reading.Headline {
        return fmt.Errorf("headline is required")
    }

    if 0 > reading.ProductCount || 0 > reading.JournalCount {
        return fmt.Errorf("counts may not be negative")
    }

    return nil
}
