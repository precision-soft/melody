package repository

import (
    "database/sql"
    "errors"
    "fmt"
    "strings"

    melodybunorm "github.com/precision-soft/melody/integrations/bunorm/v4"
    melodyaudit "github.com/precision-soft/melody/integrations/bunorm/v4/audit"
    "github.com/precision-soft/melody/v4/.example/entity"
    "github.com/precision-soft/melody/v4/.example/persistence"
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/uptrace/bun"
)

type categoryRow struct {
    bun.BaseModel `bun:"table:melody_example_v4_category,alias:category"`

    Id   string `bun:"id,pk"`
    Name string `bun:"name,notnull"`
}

func newCategoryRow(category *entity.Category) *categoryRow {
    return &categoryRow{
        Id:   category.Id,
        Name: category.Name,
    }
}

func (instance *categoryRow) toEntity() *entity.Category {
    return entity.NewCategory(instance.Id, instance.Name)
}

func newBunCategoryRepository(storage *persistence.CatalogStorage) *bunCategoryRepository {
    return &bunCategoryRepository{database: storage.Database(), tracker: storage.Tracker(), recorder: storage.Recorder(), markOutage: storage.MarkOutage}
}

const categoryIdentifierMintLockName = "melody_example_v4_category.id"

type bunCategoryRepository struct {
    database   *bun.DB
    tracker    *melodyaudit.Tracker
    recorder   *melodyaudit.Recorder
    markOutage outageMarking
}

func (instance *bunCategoryRepository) seedIfEmpty(runtimeInstance melodycontainercontract.Runtime) error {
    identifierList := make([]string, 0)
    for _, category := range seedCategoryList() {
        identifierList = append(identifierList, category.Id)
    }

    return seedIfEmptyAudited(runtimeInstance, instance.database, instance.recorder, persistence.AuditEntityCategory, "cat-", identifierList, func() []*categoryRow {
        seedList := seedCategoryList()
        rowList := make([]*categoryRow, 0, len(seedList))
        for _, category := range seedList {
            rowList = append(rowList, newCategoryRow(category))
        }

        return rowList
    }, func(row *categoryRow) string {
        return row.Id
    })
}

func (instance *bunCategoryRepository) All(runtimeInstance melodycontainercontract.Runtime) (_ []*entity.Category, resultErr error) {
    defer instance.markOutage.of(&resultErr)

    if refuseErr := melodycontainercontract.RefuseNilRuntime(runtimeInstance, "repository.bunCategoryRepository.All"); nil != refuseErr {
        return nil, refuseErr
    }

    executor := melodybunorm.Executor(runtimeInstance, instance.database)
    ctx := runtimeInstance.Context()

    rowList := make([]*categoryRow, 0)

    selectErr := executor.
        NewSelect().
        Model(&rowList).
        Order("id ASC").
        Scan(ctx)
    if nil != selectErr {
        return nil, selectErr
    }

    categories := make([]*entity.Category, 0, len(rowList))
    for _, row := range rowList {
        categories = append(categories, row.toEntity())
    }

    return categories, nil
}

func (instance *bunCategoryRepository) FindById(runtimeInstance melodycontainercontract.Runtime, id string) (_ *entity.Category, _ bool, resultErr error) {
    defer instance.markOutage.of(&resultErr)

    if refuseErr := melodycontainercontract.RefuseNilRuntime(runtimeInstance, "repository.bunCategoryRepository.FindById"); nil != refuseErr {
        return nil, false, refuseErr
    }

    row, found, findErr := instance.findRowById(runtimeInstance, id)
    if nil != findErr {
        return nil, false, findErr
    }

    if false == found {
        return nil, false, nil
    }

    return row.toEntity(), true, nil
}

func (instance *bunCategoryRepository) findRowById(runtimeInstance melodycontainercontract.Runtime, id string) (*categoryRow, bool, error) {
    executor := melodybunorm.Executor(runtimeInstance, instance.database)
    ctx := runtimeInstance.Context()

    row := &categoryRow{}

    selectErr := executor.
        NewSelect().
        Model(row).
        Where("id = ?", id).
        Limit(1).
        Scan(ctx)
    if nil != selectErr {
        if true == errors.Is(selectErr, sql.ErrNoRows) {
            return nil, false, nil
        }

        return nil, false, selectErr
    }

    return row, true, nil
}

func (instance *bunCategoryRepository) Create(runtimeInstance melodycontainercontract.Runtime, category *entity.Category) (resultErr error) {
    defer instance.markOutage.of(&resultErr)

    if refuseErr := melodycontainercontract.RefuseNilRuntime(runtimeInstance, "repository.bunCategoryRepository.Create"); nil != refuseErr {
        return refuseErr
    }

    ctx := runtimeInstance.Context()

    validationErr := validateCategory(category)
    if nil != validationErr {
        return validationErr
    }

    mintsIdentifier := "" == strings.TrimSpace(category.Id)
    if false == mintsIdentifier {
        if ceilingErr := refuseIdentifierAtCeiling(category.Id, "cat-"); nil != ceilingErr {
            return ceilingErr
        }

        _, exists, existsErr := instance.findRowById(runtimeInstance, category.Id)
        if nil != existsErr {
            return existsErr
        }

        if true == exists {
            return ErrIdAlreadyExists
        }
    }

    return insertWithMintedIdentifier(
        runtimeInstance,
        instance.database,
        categoryIdentifierMintLockName,
        identifierSequence{prefix: "cat-", identifier: func() string { return category.Id }},
        mintsIdentifier,
        func(executor bun.IDB, floor string) error {
            identifierList, identifierErr := identifierListOf[categoryRow](ctx, executor)
            if nil != identifierErr {
                return identifierErr
            }

            category.Id = nextCategoryId(append(identifierList, floor))

            return nil
        },
        func(executor bun.IDB) error {
            return auditedInsert(auditRuntime(runtimeInstance), executor, instance.tracker, instance.recorder, persistence.AuditEntityCategory, category.Id, newCategoryRow(category))
        },
    )
}

func (instance *bunCategoryRepository) Update(runtimeInstance melodycontainercontract.Runtime, category *entity.Category) (_ bool, resultErr error) {
    defer instance.markOutage.of(&resultErr)

    if refuseErr := melodycontainercontract.RefuseNilRuntime(runtimeInstance, "repository.bunCategoryRepository.Update"); nil != refuseErr {
        return false, refuseErr
    }

    validationErr := validateCategory(category)
    if nil != validationErr {
        return false, validationErr
    }

    id := strings.TrimSpace(category.Id)
    if "" == id {
        return false, fmt.Errorf("id is required")
    }

    found := false

    txErr := melodybunorm.RunInTransaction(auditRuntime(runtimeInstance), instance.database, melodybunorm.TransactionOptions{}, func(transactionRuntime melodycontainercontract.Runtime) error {
        ctx := transactionRuntime.Context()
        tx := melodybunorm.Executor(transactionRuntime, instance.database)

        before := &categoryRow{Id: id}

        selectErr := tx.NewSelect().Model(before).WherePK().For("UPDATE").Scan(ctx)
        if true == errors.Is(selectErr, sql.ErrNoRows) {
            return nil
        }
        if nil != selectErr {
            return selectErr
        }

        found = true

        after := newCategoryRow(category)
        after.Id = id
        if _, updateErr := tx.NewUpdate().Model(after).WherePK().Exec(ctx); nil != updateErr {
            return updateErr
        }

        return recordUpdateWhenChanged(transactionRuntime, instance.recorder, persistence.AuditEntityCategory, id, before, after)
    })
    if nil != txErr {
        return false, txErr
    }

    return found, nil
}

func (instance *bunCategoryRepository) DeleteById(runtimeInstance melodycontainercontract.Runtime, id string) (_ bool, resultErr error) {
    defer instance.markOutage.of(&resultErr)

    if refuseErr := melodycontainercontract.RefuseNilRuntime(runtimeInstance, "repository.bunCategoryRepository.DeleteById"); nil != refuseErr {
        return false, refuseErr
    }

    normalizedId := strings.TrimSpace(id)
    if "" == normalizedId {
        return false, fmt.Errorf("id is required")
    }

    deleted := false

    txErr := melodybunorm.RunInTransaction(auditRuntime(runtimeInstance), instance.database, melodybunorm.TransactionOptions{}, func(transactionRuntime melodycontainercontract.Runtime) error {
        ctx := transactionRuntime.Context()
        tx := melodybunorm.Executor(transactionRuntime, instance.database)

        row := &categoryRow{Id: normalizedId}

        selectErr := tx.NewSelect().Model(row).WherePK().For("UPDATE").Scan(ctx)
        if true == errors.Is(selectErr, sql.ErrNoRows) {
            return nil
        }
        if nil != selectErr {
            return selectErr
        }

        if _, deleteErr := tx.NewDelete().Model(row).WherePK().Exec(ctx); nil != deleteErr {
            return asCategoryInUse(deleteErr)
        }

        deleted = true

        return instance.recorder.RecordDelete(transactionRuntime, persistence.AuditEntityCategory, normalizedId, row, melodyaudit.RecordOptions{})
    })
    if nil != txErr {
        return false, txErr
    }

    return deleted, nil
}

var _ CategoryRepository = (*bunCategoryRepository)(nil)
