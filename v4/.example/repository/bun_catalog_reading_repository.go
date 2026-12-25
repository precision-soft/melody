package repository

import (
    "time"

    melodypgsql "github.com/precision-soft/melody/integrations/bunorm/pgsql/v4"
    melodybunorm "github.com/precision-soft/melody/integrations/bunorm/v4"
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/uptrace/bun"
)

/* a struct tag cannot read the migration's constant; TestCatalogReadingRowNamesTheTableTheMigrationCreates keeps them equal */
type catalogReadingRow struct {
    bun.BaseModel `bun:"table:melody_example_v4_catalog_reading,alias:reading"`

    TakenAt      time.Time `bun:"taken_at,pk,notnull,type:timestamptz(6)"`
    Headline     string    `bun:"headline,notnull"`
    Payload      string    `bun:"payload,notnull"`
    ProductCount int       `bun:"product_count,notnull"`
    JournalCount int       `bun:"journal_count,notnull"`
}

func newCatalogReadingRow(reading *CatalogReadingRecord) *catalogReadingRow {
    return &catalogReadingRow{
        TakenAt:      reading.TakenAt,
        Headline:     reading.Headline,
        Payload:      reading.Payload,
        ProductCount: reading.ProductCount,
        JournalCount: reading.JournalCount,
    }
}

func (instance *catalogReadingRow) toRecord() *CatalogReadingRecord {
    return &CatalogReadingRecord{
        TakenAt:      instance.TakenAt,
        Headline:     instance.Headline,
        Payload:      instance.Payload,
        ProductCount: instance.ProductCount,
        JournalCount: instance.JournalCount,
    }
}

func newBunCatalogReadingRepository(database *bun.DB, markOutage outageMarking) *bunCatalogReadingRepository {
    return &bunCatalogReadingRepository{database: database, markOutage: markOutage}
}

type bunCatalogReadingRepository struct {
    database   *bun.DB
    markOutage outageMarking
}

func (instance *bunCatalogReadingRepository) Append(runtimeInstance melodycontainercontract.Runtime, reading *CatalogReadingRecord) (resultErr error) {
    defer instance.markOutage.of(&resultErr)

    if refuseErr := melodycontainercontract.RefuseNilRuntime(runtimeInstance, "repository.bunCatalogReadingRepository.Append"); nil != refuseErr {
        return refuseErr
    }

    executor := melodybunorm.Executor(runtimeInstance, instance.database)
    ctx := runtimeInstance.Context()

    if validateErr := validateCatalogReading(reading); nil != validateErr {
        return validateErr
    }

    _, insertErr := executor.NewInsert().Model(newCatalogReadingRow(reading)).Exec(ctx)

    return asReadingAlreadyRecorded(insertErr)
}

func (instance *bunCatalogReadingRepository) Recent(runtimeInstance melodycontainercontract.Runtime, limit int) (_ []*CatalogReadingRecord, resultErr error) {
    defer instance.markOutage.of(&resultErr)

    if refuseErr := melodycontainercontract.RefuseNilRuntime(runtimeInstance, "repository.bunCatalogReadingRepository.Recent"); nil != refuseErr {
        return nil, refuseErr
    }

    executor := melodybunorm.Executor(runtimeInstance, instance.database)
    ctx := runtimeInstance.Context()

    if 0 >= limit {
        return []*CatalogReadingRecord{}, nil
    }

    rowList := make([]*catalogReadingRow, 0, limit)

    selectErr := executor.NewSelect().
        Model(&rowList).
        Order("taken_at DESC").
        Limit(limit).
        Scan(ctx)
    if nil != selectErr {
        return nil, selectErr
    }

    recordList := make([]*CatalogReadingRecord, 0, len(rowList))
    for _, row := range rowList {
        recordList = append(recordList, row.toRecord())
    }

    return recordList, nil
}

func (instance *bunCatalogReadingRepository) Count(runtimeInstance melodycontainercontract.Runtime) (_ int, resultErr error) {
    defer instance.markOutage.of(&resultErr)

    if refuseErr := melodycontainercontract.RefuseNilRuntime(runtimeInstance, "repository.bunCatalogReadingRepository.Count"); nil != refuseErr {
        return 0, refuseErr
    }

    executor := melodybunorm.Executor(runtimeInstance, instance.database)
    ctx := runtimeInstance.Context()

    return executor.NewSelect().Model((*catalogReadingRow)(nil)).Count(ctx)
}

func asReadingAlreadyRecorded(writeErr error) error {
    if nil == writeErr {
        return nil
    }

    if false == melodypgsql.IsDuplicateKey(writeErr) {
        return writeErr
    }

    return ErrReadingAlreadyRecorded
}
