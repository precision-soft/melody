package repository

import (
    "context"
    "database/sql"
    "errors"
    "fmt"
    "strings"
    "time"

    melodybunorm "github.com/precision-soft/melody/integrations/bunorm/v4"
    melodyaudit "github.com/precision-soft/melody/integrations/bunorm/v4/audit"
    "github.com/precision-soft/melody/v4/.example/entity"
    "github.com/precision-soft/melody/v4/.example/persistence"
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
    melodyruntime "github.com/precision-soft/melody/v4/container/runtime"
    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
    "github.com/uptrace/bun"
)

type productRow struct {
    bun.BaseModel `bun:"table:melody_example_v4_product,alias:product"`

    Id          string    `bun:"id,pk"`
    Name        string    `bun:"name,notnull"`
    Description string    `bun:"description,notnull"`
    CategoryId  string    `bun:"category_id,notnull"`
    Price       float64   `bun:"price,notnull"`
    CurrencyId  string    `bun:"currency_id,notnull"`
    Stock       int64     `bun:"stock,notnull"`
    Version     int64     `bun:"version,notnull"`
    PictureKey  string    `bun:"picture_key,nullzero"`
    CreatedAt   time.Time `bun:"created_at,notnull,type:datetime(6)"`
    UpdatedAt   time.Time `bun:"updated_at,notnull,type:datetime(6)"`
}

/* without the picture key, so a details update leaves the picture a concurrent ReplacePicture stored */
type productDetailRow struct {
    bun.BaseModel `bun:"table:melody_example_v4_product,alias:product"`

    Id          string    `bun:"id,pk"`
    Name        string    `bun:"name,notnull"`
    Description string    `bun:"description,notnull"`
    CategoryId  string    `bun:"category_id,notnull"`
    Price       float64   `bun:"price,notnull"`
    CurrencyId  string    `bun:"currency_id,notnull"`
    Stock       int64     `bun:"stock,notnull"`
    Version     int64     `bun:"version,notnull"`
    CreatedAt   time.Time `bun:"created_at,notnull,type:datetime(6)"`
    UpdatedAt   time.Time `bun:"updated_at,notnull,type:datetime(6)"`
}

func newProductRow(product *entity.Product) *productRow {
    return &productRow{
        Id:          product.Id,
        Name:        product.Name,
        Description: product.Description,
        CategoryId:  product.CategoryId,
        Price:       product.Price,
        CurrencyId:  product.CurrencyId,
        Stock:       product.Stock,
        Version:     product.Version,
        PictureKey:  product.PictureKey,
        CreatedAt:   product.CreatedAt,
        UpdatedAt:   product.UpdatedAt,
    }
}

func newProductDetailRow(product *entity.Product) *productDetailRow {
    return &productDetailRow{
        Id:          product.Id,
        Name:        product.Name,
        Description: product.Description,
        CategoryId:  product.CategoryId,
        Price:       product.Price,
        CurrencyId:  product.CurrencyId,
        Stock:       product.Stock,
        Version:     product.Version,
        CreatedAt:   product.CreatedAt,
        UpdatedAt:   product.UpdatedAt,
    }
}

func (instance *productRow) toEntity() *entity.Product {
    product := entity.NewProduct(
        instance.Id,
        instance.Name,
        instance.Description,
        instance.CategoryId,
        instance.Price,
        instance.CurrencyId,
        instance.Stock,
        instance.CreatedAt,
        instance.UpdatedAt,
    )
    product.PictureKey = instance.PictureKey
    product.Version = instance.Version

    return product
}

func newBunProductRepository(storage *persistence.CatalogStorage) *bunProductRepository {
    return &bunProductRepository{database: storage.Database(), tracker: storage.Tracker(), recorder: storage.Recorder(), deletionNotice: storage.ProductDeletionNotice(), markOutage: storage.MarkOutage}
}

const productIdentifierMintLockName = "melody_example_v4_product.id"

type bunProductRepository struct {
    database       *bun.DB
    tracker        *melodyaudit.Tracker
    recorder       *melodyaudit.Recorder
    deletionNotice persistence.ProductDeletionNotice
    markOutage     outageMarking
}

func auditContext(ctx context.Context) context.Context {
    actor := persistence.ActorFromContext(ctx)
    if "" == actor {
        actor = CatalogJournalActorSystem
    }

    return melodyaudit.WithActor(ctx, actor)
}

func auditRuntime(runtimeInstance melodycontainercontract.Runtime) melodycontainercontract.Runtime {
    return melodyruntime.WithContext(runtimeInstance, auditContext(runtimeInstance.Context()))
}

func (instance *bunProductRepository) seedIfEmpty(runtimeInstance melodycontainercontract.Runtime) error {
    identifierList := make([]string, 0)
    for _, product := range seedProductList(kernelNow(runtimeInstance)) {
        identifierList = append(identifierList, product.Id)
    }

    return seedIfEmptyAudited(runtimeInstance, instance.database, instance.recorder, persistence.AuditEntityProduct, "prod-", identifierList, func() []*productRow {
        seedList := seedProductList(kernelNow(runtimeInstance))
        rowList := make([]*productRow, 0, len(seedList))
        for _, product := range seedList {
            rowList = append(rowList, newProductRow(product))
        }

        return rowList
    }, func(row *productRow) string {
        return row.Id
    })
}

func (instance *bunProductRepository) All(runtimeInstance melodycontainercontract.Runtime) (_ []*entity.Product, resultErr error) {
    defer instance.markOutage.of(&resultErr)

    if refuseErr := melodycontainercontract.RefuseNilRuntime(runtimeInstance, "repository.bunProductRepository.All"); nil != refuseErr {
        return nil, refuseErr
    }

    executor := melodybunorm.Executor(runtimeInstance, instance.database)
    ctx := runtimeInstance.Context()

    rowList := make([]*productRow, 0)

    selectErr := executor.
        NewSelect().
        Model(&rowList).
        Order("created_at ASC", "id ASC").
        Scan(ctx)
    if nil != selectErr {
        return nil, selectErr
    }

    products := make([]*entity.Product, 0, len(rowList))
    for _, row := range rowList {
        products = append(products, row.toEntity())
    }

    return products, nil
}

func (instance *bunProductRepository) Count(runtimeInstance melodycontainercontract.Runtime) (_ int, resultErr error) {
    defer instance.markOutage.of(&resultErr)

    if refuseErr := melodycontainercontract.RefuseNilRuntime(runtimeInstance, "repository.bunProductRepository.Count"); nil != refuseErr {
        return 0, refuseErr
    }

    executor := melodybunorm.Executor(runtimeInstance, instance.database)
    ctx := runtimeInstance.Context()

    return executor.NewSelect().Model((*productRow)(nil)).Count(ctx)
}

func (instance *bunProductRepository) FindById(runtimeInstance melodycontainercontract.Runtime, id string) (_ *entity.Product, _ bool, resultErr error) {
    defer instance.markOutage.of(&resultErr)

    if refuseErr := melodycontainercontract.RefuseNilRuntime(runtimeInstance, "repository.bunProductRepository.FindById"); nil != refuseErr {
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

func (instance *bunProductRepository) findRowById(runtimeInstance melodycontainercontract.Runtime, id string) (*productRow, bool, error) {
    executor := melodybunorm.Executor(runtimeInstance, instance.database)
    ctx := runtimeInstance.Context()

    row := &productRow{}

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

func (instance *bunProductRepository) Create(runtimeInstance melodycontainercontract.Runtime, product *entity.Product) (resultErr error) {
    defer instance.markOutage.of(&resultErr)

    if refuseErr := melodycontainercontract.RefuseNilRuntime(runtimeInstance, "repository.bunProductRepository.Create"); nil != refuseErr {
        return refuseErr
    }

    ctx := runtimeInstance.Context()

    validationErr := validateProduct(product)
    if nil != validationErr {
        return validationErr
    }

    mintsIdentifier := "" == strings.TrimSpace(product.Id)
    if false == mintsIdentifier {
        if ceilingErr := refuseIdentifierAtCeiling(product.Id, "prod-"); nil != ceilingErr {
            return ceilingErr
        }

        _, exists, existsErr := instance.findRowById(runtimeInstance, product.Id)
        if nil != existsErr {
            return existsErr
        }

        if true == exists {
            return ErrIdAlreadyExists
        }
    }

    now := kernelNow(runtimeInstance)
    if true == product.CreatedAt.IsZero() {
        product.CreatedAt = now
    }
    if true == product.UpdatedAt.IsZero() {
        product.UpdatedAt = now
    }
    if 0 == product.Version {
        product.Version = entity.ProductFirstVersion
    }

    return insertWithMintedIdentifier(
        runtimeInstance,
        instance.database,
        productIdentifierMintLockName,
        identifierSequence{prefix: "prod-", identifier: func() string { return product.Id }},
        mintsIdentifier,
        func(executor bun.IDB, floor string) error {
            identifierList, identifierErr := identifierListOf[productRow](ctx, executor)
            if nil != identifierErr {
                return identifierErr
            }

            product.Id = nextProductId(append(identifierList, floor))

            return nil
        },
        func(executor bun.IDB) error {
            return asProductReferenceRefusal(auditedInsert(auditRuntime(runtimeInstance), executor, instance.tracker, instance.recorder, persistence.AuditEntityProduct, product.Id, newProductRow(product)))
        },
    )
}

func (instance *bunProductRepository) Update(runtimeInstance melodycontainercontract.Runtime, product *entity.Product, expectedVersion int64) (_ bool, resultErr error) {
    defer instance.markOutage.of(&resultErr)

    if refuseErr := melodycontainercontract.RefuseNilRuntime(runtimeInstance, "repository.bunProductRepository.Update"); nil != refuseErr {
        return false, refuseErr
    }

    validationErr := validateProduct(product)
    if nil != validationErr {
        return false, validationErr
    }

    id := strings.TrimSpace(product.Id)
    if "" == id {
        return false, fmt.Errorf("id is required")
    }

    found := false

    txErr := melodybunorm.RunInTransaction(auditRuntime(runtimeInstance), instance.database, melodybunorm.TransactionOptions{}, func(transactionRuntime melodycontainercontract.Runtime) error {
        ctx := transactionRuntime.Context()
        tx := melodybunorm.Executor(transactionRuntime, instance.database)

        before := &productDetailRow{Id: id}

        selectErr := tx.NewSelect().Model(before).WherePK().For("UPDATE").Scan(ctx)
        if true == errors.Is(selectErr, sql.ErrNoRows) {
            return nil
        }
        if nil != selectErr {
            return selectErr
        }

        found = true

        if expectedVersion != before.Version {
            return ErrProductVersionConflict
        }

        picture := &productRow{Id: id}
        if pictureErr := tx.NewSelect().Model(picture).Column("picture_key").WherePK().Scan(ctx); nil != pictureErr {
            return pictureErr
        }

        product.PictureKey = picture.PictureKey

        if true == product.CreatedAt.IsZero() {
            product.CreatedAt = before.CreatedAt
        }

        if true == product.UpdatedAt.IsZero() {
            product.UpdatedAt = kernelNow(transactionRuntime)
        }

        product.Version = expectedVersion + 1

        after := newProductDetailRow(product)
        if _, updateErr := tx.NewUpdate().Model(after).WherePK().Exec(ctx); nil != updateErr {
            return asProductReferenceRefusal(updateErr)
        }

        return instance.recorder.RecordUpdate(transactionRuntime, persistence.AuditEntityProduct, id, before, after, melodyaudit.RecordOptions{})
    })
    if true == errors.Is(txErr, ErrProductVersionConflict) || true == errors.Is(txErr, ErrUnknownCategory) || true == errors.Is(txErr, ErrUnknownCurrency) {
        return found, txErr
    }
    if nil != txErr {
        return false, exception.NewError(
            "updating the "+persistence.AuditEntityProduct+" "+id+" did not complete",
            exceptioncontract.Context{"entity": persistence.AuditEntityProduct, "operation": "update", "id": id},
            txErr,
        )
    }

    return found, nil
}

func (instance *bunProductRepository) DeleteById(runtimeInstance melodycontainercontract.Runtime, id string) (_ string, _ bool, resultErr error) {
    defer instance.markOutage.of(&resultErr)

    if refuseErr := melodycontainercontract.RefuseNilRuntime(runtimeInstance, "repository.bunProductRepository.DeleteById"); nil != refuseErr {
        return "", false, refuseErr
    }

    normalizedId := strings.TrimSpace(id)
    if "" == normalizedId {
        return "", false, fmt.Errorf("id is required")
    }

    var noticeWriter persistence.ProductDeletionNoticeWriter
    if nil != instance.deletionNotice {
        writer, prepareErr := instance.deletionNotice(runtimeInstance)
        if nil != prepareErr {
            return "", false, prepareErr
        }

        noticeWriter = writer
    }

    deleted := false
    pictureKey := ""

    txErr := melodybunorm.RunInTransaction(auditRuntime(runtimeInstance), instance.database, melodybunorm.TransactionOptions{}, func(transactionRuntime melodycontainercontract.Runtime) error {
        ctx := transactionRuntime.Context()
        tx := melodybunorm.Executor(transactionRuntime, instance.database)

        row := &productRow{Id: normalizedId}

        selectErr := tx.NewSelect().Model(row).WherePK().For("UPDATE").Scan(ctx)
        if true == errors.Is(selectErr, sql.ErrNoRows) {
            return nil
        }
        if nil != selectErr {
            return selectErr
        }

        if _, deleteErr := tx.NewDelete().Model(row).WherePK().Exec(ctx); nil != deleteErr {
            return deleteErr
        }

        if recordErr := instance.recorder.RecordDelete(transactionRuntime, persistence.AuditEntityProduct, normalizedId, row, melodyaudit.RecordOptions{}); nil != recordErr {
            return recordErr
        }

        if nil != noticeWriter {
            if noticeErr := noticeWriter(transactionRuntime, tx, row.Id, row.Name); nil != noticeErr {
                return noticeErr
            }
        }

        deleted = true
        pictureKey = row.PictureKey

        return nil
    })
    if nil != txErr {
        return "", false, exception.NewError(
            "deleting the "+persistence.AuditEntityProduct+" "+normalizedId+" did not complete",
            exceptioncontract.Context{"entity": persistence.AuditEntityProduct, "operation": "delete", "id": normalizedId},
            txErr,
        )
    }

    return pictureKey, deleted, nil
}

func (instance *bunProductRepository) ReplacePicture(runtimeInstance melodycontainercontract.Runtime, id string, createdAt time.Time, pictureKey string) (_ PictureReplacement, _ bool, resultErr error) {
    defer instance.markOutage.of(&resultErr)

    if refuseErr := melodycontainercontract.RefuseNilRuntime(runtimeInstance, "repository.bunProductRepository.ReplacePicture"); nil != refuseErr {
        return PictureReplacement{}, false, errors.Join(ErrPictureKeyNotRecorded, refuseErr)
    }

    replacement := PictureReplacement{}
    found := false
    unitEntered := false
    unitFailed := false

    txErr := melodybunorm.RunInTransaction(auditRuntime(runtimeInstance), instance.database, melodybunorm.TransactionOptions{}, func(transactionRuntime melodycontainercontract.Runtime) (unitErr error) {
        unitEntered = true
        defer func() {
            unitFailed = nil != unitErr
        }()

        ctx := transactionRuntime.Context()
        tx := melodybunorm.Executor(transactionRuntime, instance.database)

        before := &productRow{Id: id}

        selectErr := tx.NewSelect().Model(before).WherePK().For("UPDATE").Scan(ctx)
        if true == errors.Is(selectErr, sql.ErrNoRows) {
            return nil
        }
        if nil != selectErr {
            return selectErr
        }

        /* a product deleted and created again under the same id since the caller read it is another product */
        if false == before.CreatedAt.Equal(createdAt) {
            return nil
        }

        after := *before
        after.PictureKey = pictureKey
        after.UpdatedAt = kernelNow(transactionRuntime)

        if _, updateErr := tx.NewUpdate().Model(&after).Column("picture_key", "updated_at").WherePK().Exec(ctx); nil != updateErr {
            return updateErr
        }

        if recordErr := instance.recorder.RecordUpdate(transactionRuntime, persistence.AuditEntityProduct, id, before, &after, melodyaudit.RecordOptions{}); nil != recordErr {
            return recordErr
        }

        replacement = PictureReplacement{Product: after.toEntity(), PreviousPictureKey: before.PictureKey}
        found = true

        return nil
    })
    if nil != txErr {
        cause := txErr
        if true == pictureRecordPrecededTheCommit(unitEntered, unitFailed, txErr) {
            cause = errors.Join(ErrPictureKeyNotRecorded, txErr)
        }

        return PictureReplacement{}, false, exception.NewError(
            "replacing the picture of the "+persistence.AuditEntityProduct+" "+id+" did not complete",
            exceptioncontract.Context{"entity": persistence.AuditEntityProduct, "operation": "update", "id": id},
            cause,
        )
    }

    return replacement, found, nil
}

/* any other commit error may have reached the server after it committed */
func pictureRecordPrecededTheCommit(unitEntered bool, unitFailed bool, txErr error) bool {
    if false == unitEntered || true == unitFailed {
        return true
    }

    return true == errors.Is(txErr, sql.ErrTxDone) || true == errors.Is(txErr, context.Canceled) || true == errors.Is(txErr, context.DeadlineExceeded)
}

func (instance *bunProductRepository) PricedIn(runtimeInstance melodycontainercontract.Runtime, currencyId string) (_ bool, resultErr error) {
    defer instance.markOutage.of(&resultErr)

    if refuseErr := melodycontainercontract.RefuseNilRuntime(runtimeInstance, "repository.bunProductRepository.PricedIn"); nil != refuseErr {
        return false, refuseErr
    }

    executor := melodybunorm.Executor(runtimeInstance, instance.database)
    ctx := runtimeInstance.Context()

    return executor.
        NewSelect().
        Model((*productRow)(nil)).
        Where("currency_id = ?", currencyId).
        Exists(ctx)
}

func (instance *bunProductRepository) CategorizedIn(runtimeInstance melodycontainercontract.Runtime, categoryId string) (_ bool, resultErr error) {
    defer instance.markOutage.of(&resultErr)

    if refuseErr := melodycontainercontract.RefuseNilRuntime(runtimeInstance, "repository.bunProductRepository.CategorizedIn"); nil != refuseErr {
        return false, refuseErr
    }

    executor := melodybunorm.Executor(runtimeInstance, instance.database)
    ctx := runtimeInstance.Context()

    return executor.
        NewSelect().
        Model((*productRow)(nil)).
        Where("category_id = ?", categoryId).
        Exists(ctx)
}

func (instance *bunProductRepository) HoldingReferences(action func() error) error {
    return action()
}

var _ ProductRepository = (*bunProductRepository)(nil)
