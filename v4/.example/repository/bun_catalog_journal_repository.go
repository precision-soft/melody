package repository

import (
    "strings"
    "time"

    melodybunorm "github.com/precision-soft/melody/integrations/bunorm/v4"
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/uptrace/bun"
)

type catalogJournalRow struct {
    bun.BaseModel `bun:"table:melody_example_v4_catalog_journal,alias:journal"`

    Id         int64     `bun:"id,pk,autoincrement"`
    RequestId  string    `bun:"request_id,notnull"`
    Actor      string    `bun:"actor,notnull"`
    Action     string    `bun:"action,notnull"`
    Subject    string    `bun:"subject,notnull"`
    SubjectId  string    `bun:"subject_id,notnull"`
    RecordedAt time.Time `bun:"recorded_at,notnull,type:datetime(6)"`
}

func newCatalogJournalRow(entry *CatalogJournalEntry) *catalogJournalRow {
    return &catalogJournalRow{
        Id:         entry.Id,
        RequestId:  entry.RequestId,
        Actor:      entry.Actor,
        Action:     entry.Action,
        Subject:    entry.Subject,
        SubjectId:  entry.SubjectId,
        RecordedAt: entry.RecordedAt,
    }
}

func (instance *catalogJournalRow) toEntry() *CatalogJournalEntry {
    return &CatalogJournalEntry{
        Id:         instance.Id,
        RequestId:  instance.RequestId,
        Actor:      instance.Actor,
        Action:     instance.Action,
        Subject:    instance.Subject,
        SubjectId:  instance.SubjectId,
        RecordedAt: instance.RecordedAt,
    }
}

func newBunCatalogJournalRepository(database *bun.DB, markOutage outageMarking) *bunCatalogJournalRepository {
    return &bunCatalogJournalRepository{database: database, markOutage: markOutage}
}

type bunCatalogJournalRepository struct {
    database   *bun.DB
    markOutage outageMarking
}

func (instance *bunCatalogJournalRepository) Append(runtimeInstance melodycontainercontract.Runtime, entry *CatalogJournalEntry) (_ *CatalogJournalEntry, resultErr error) {
    defer instance.markOutage.of(&resultErr)

    if refuseErr := melodycontainercontract.RefuseNilRuntime(runtimeInstance, "repository.bunCatalogJournalRepository.Append"); nil != refuseErr {
        return nil, refuseErr
    }

    executor := melodybunorm.Executor(runtimeInstance, instance.database)
    ctx := runtimeInstance.Context()

    row, prepareErr := prepareCatalogJournalRow(entry, kernelNow(runtimeInstance))
    if nil != prepareErr {
        return nil, prepareErr
    }

    _, insertErr := executor.
        NewInsert().
        Model(row).
        Exec(ctx)
    if nil != insertErr {
        return nil, insertErr
    }

    return row.toEntry(), nil
}

func (instance *bunCatalogJournalRepository) AppendBatch(runtimeInstance melodycontainercontract.Runtime, entryList []*CatalogJournalEntry) (resultErr error) {
    defer instance.markOutage.of(&resultErr)

    if refuseErr := melodycontainercontract.RefuseNilRuntime(runtimeInstance, "repository.bunCatalogJournalRepository.AppendBatch"); nil != refuseErr {
        return refuseErr
    }

    executor := melodybunorm.Executor(runtimeInstance, instance.database)
    ctx := runtimeInstance.Context()

    if 0 == len(entryList) {
        return nil
    }

    rowList := make([]*catalogJournalRow, 0, len(entryList))

    for _, entry := range entryList {
        row, prepareErr := prepareCatalogJournalRow(entry, kernelNow(runtimeInstance))
        if nil != prepareErr {
            return prepareErr
        }

        rowList = append(rowList, row)
    }

    _, insertErr := executor.
        NewInsert().
        Model(&rowList).
        Exec(ctx)

    return insertErr
}

func (instance *bunCatalogJournalRepository) Latest(runtimeInstance melodycontainercontract.Runtime, limit int) (_ []*CatalogJournalEntry, resultErr error) {
    defer instance.markOutage.of(&resultErr)

    if refuseErr := melodycontainercontract.RefuseNilRuntime(runtimeInstance, "repository.bunCatalogJournalRepository.Latest"); nil != refuseErr {
        return nil, refuseErr
    }

    executor := melodybunorm.Executor(runtimeInstance, instance.database)
    ctx := runtimeInstance.Context()

    if 0 >= limit {
        limit = 10
    }

    rowList := make([]*catalogJournalRow, 0, limit)

    selectErr := executor.
        NewSelect().
        Model(&rowList).
        Order("id DESC").
        Limit(limit).
        Scan(ctx)
    if nil != selectErr {
        return nil, selectErr
    }

    entries := make([]*CatalogJournalEntry, 0, len(rowList))
    for _, row := range rowList {
        entries = append(entries, row.toEntry())
    }

    return entries, nil
}

func (instance *bunCatalogJournalRepository) Count(runtimeInstance melodycontainercontract.Runtime) (_ int, resultErr error) {
    defer instance.markOutage.of(&resultErr)

    if refuseErr := melodycontainercontract.RefuseNilRuntime(runtimeInstance, "repository.bunCatalogJournalRepository.Count"); nil != refuseErr {
        return 0, refuseErr
    }

    executor := melodybunorm.Executor(runtimeInstance, instance.database)
    ctx := runtimeInstance.Context()

    return executor.
        NewSelect().
        Model((*catalogJournalRow)(nil)).
        Count(ctx)
}

func prepareCatalogJournalRow(entry *CatalogJournalEntry, now time.Time) (*catalogJournalRow, error) {
    validationErr := validateCatalogJournalEntry(entry)
    if nil != validationErr {
        return nil, validationErr
    }

    row := newCatalogJournalRow(entry)

    if "" == strings.TrimSpace(row.Actor) {
        row.Actor = CatalogJournalActorSystem
    }

    if true == row.RecordedAt.IsZero() {
        row.RecordedAt = now
    }

    return row, nil
}

var _ CatalogJournalRepository = (*bunCatalogJournalRepository)(nil)
