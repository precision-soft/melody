package repository

import (
    "database/sql"
    "errors"
    "fmt"
    "strings"

    melodybunorm "github.com/precision-soft/melody/integrations/bunorm/v4"
    "github.com/precision-soft/melody/v4/.example/entity"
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

func newBunCategoryRepository(database *bun.DB) *bunCategoryRepository {
    return &bunCategoryRepository{database: database}
}

const categoryIdentifierMintLockName = "melody_example_v4_category.id"

type bunCategoryRepository struct {
    database *bun.DB
}

func (instance *bunCategoryRepository) seedIfEmpty(runtimeInstance melodycontainercontract.Runtime) error {
    identifierList := make([]string, 0)
    for _, category := range seedCategoryList() {
        identifierList = append(identifierList, category.Id)
    }

    return seedIfEmptyRows(runtimeInstance, instance.database, "cat-", identifierList, func() []*categoryRow {
        seedList := seedCategoryList()
        rowList := make([]*categoryRow, 0, len(seedList))
        for _, category := range seedList {
            rowList = append(rowList, newCategoryRow(category))
        }

        return rowList
    })
}

func (instance *bunCategoryRepository) All(runtimeInstance melodycontainercontract.Runtime) ([]*entity.Category, error) {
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

func (instance *bunCategoryRepository) FindById(runtimeInstance melodycontainercontract.Runtime, id string) (*entity.Category, bool, error) {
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

func (instance *bunCategoryRepository) Create(runtimeInstance melodycontainercontract.Runtime, category *entity.Category) error {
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
            _, insertErr := executor.
                NewInsert().
                Model(newCategoryRow(category)).
                Exec(ctx)

            return insertErr
        },
    )
}

func (instance *bunCategoryRepository) Update(runtimeInstance melodycontainercontract.Runtime, category *entity.Category) (bool, error) {
    if refuseErr := melodycontainercontract.RefuseNilRuntime(runtimeInstance, "repository.bunCategoryRepository.Update"); nil != refuseErr {
        return false, refuseErr
    }

    executor := melodybunorm.Executor(runtimeInstance, instance.database)
    ctx := runtimeInstance.Context()

    validationErr := validateCategory(category)
    if nil != validationErr {
        return false, validationErr
    }

    id := strings.TrimSpace(category.Id)
    if "" == id {
        return false, fmt.Errorf("id is required")
    }

    _, found, findErr := instance.findRowById(runtimeInstance, id)
    if nil != findErr {
        return false, findErr
    }

    if false == found {
        return false, nil
    }

    result, updateErr := executor.
        NewUpdate().
        Model(newCategoryRow(category)).
        WherePK().
        Exec(ctx)
    if nil != updateErr {
        return false, updateErr
    }

    if true == affectedAtLeastOneRow(result) {
        return true, nil
    }

    /* MySQL answers the rows an update changed, not matched, so an unchanged row is read again to tell it from a gone one */
    _, stillFound, refindErr := instance.findRowById(runtimeInstance, id)

    return stillFound, refindErr
}

func (instance *bunCategoryRepository) DeleteById(runtimeInstance melodycontainercontract.Runtime, id string) (bool, error) {
    if refuseErr := melodycontainercontract.RefuseNilRuntime(runtimeInstance, "repository.bunCategoryRepository.DeleteById"); nil != refuseErr {
        return false, refuseErr
    }

    executor := melodybunorm.Executor(runtimeInstance, instance.database)
    ctx := runtimeInstance.Context()

    normalizedId := strings.TrimSpace(id)
    if "" == normalizedId {
        return false, fmt.Errorf("id is required")
    }

    result, deleteErr := executor.
        NewDelete().
        Model((*categoryRow)(nil)).
        Where("id = ?", normalizedId).
        Exec(ctx)
    if nil != deleteErr {
        return false, asCategoryInUse(deleteErr)
    }

    return affectedAtLeastOneRow(result), nil
}

var _ CategoryRepository = (*bunCategoryRepository)(nil)
