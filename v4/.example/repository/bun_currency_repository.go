package repository

import (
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
    "github.com/uptrace/bun"
)

type currencyRow struct {
    bun.BaseModel `bun:"table:melody_example_v4_currency,alias:currency"`

    Id               string    `bun:"id,pk"`
    Code             string    `bun:"code,notnull"`
    Name             string    `bun:"name,notnull"`
    Rate             float64   `bun:"rate,notnull"`
    RateAsOf         time.Time `bun:"rate_as_of,notnull"`
    ProviderRateAsOf time.Time `bun:"provider_rate_as_of,notnull"`
}

/* UTC: the mysql dialect renders a time.Time in its own location while the driver reads the column back as UTC */
func newCurrencyRow(currency *entity.Currency) *currencyRow {
    return &currencyRow{
        Id:               currency.Id,
        Code:             currency.Code,
        Name:             currency.Name,
        Rate:             currency.Rate,
        RateAsOf:         currency.RateAsOf.UTC(),
        ProviderRateAsOf: currency.ProviderRateAsOf.UTC(),
    }
}

func (instance *currencyRow) toEntity() *entity.Currency {
    return entity.NewQuotedCurrency(instance.Id, instance.Code, instance.Name, entity.NewRateQuote(instance.Rate, instance.RateAsOf, instance.ProviderRateAsOf))
}

func newBunCurrencyRepository(storage *persistence.CatalogStorage) *bunCurrencyRepository {
    return &bunCurrencyRepository{database: storage.Database(), tracker: storage.Tracker(), recorder: storage.Recorder(), markOutage: storage.MarkOutage}
}

const currencyIdentifierMintLockName = "melody_example_v4_currency.id"

type bunCurrencyRepository struct {
    database   *bun.DB
    tracker    *melodyaudit.Tracker
    recorder   *melodyaudit.Recorder
    markOutage outageMarking
}

func (instance *bunCurrencyRepository) seedIfEmpty(runtimeInstance melodycontainercontract.Runtime) error {
    identifierList := make([]string, 0)
    for _, currency := range seedCurrencyList() {
        identifierList = append(identifierList, currency.Id)
    }

    return seedIfEmptyAudited(runtimeInstance, instance.database, instance.recorder, persistence.AuditEntityCurrency, "cur-", identifierList, func() []*currencyRow {
        seedList := seedCurrencyList()
        rowList := make([]*currencyRow, 0, len(seedList))
        for _, currency := range seedList {
            rowList = append(rowList, newCurrencyRow(currency))
        }

        return rowList
    }, func(row *currencyRow) string {
        return row.Id
    })
}

func (instance *bunCurrencyRepository) All(runtimeInstance melodycontainercontract.Runtime) (_ []*entity.Currency, resultErr error) {
    defer instance.markOutage.of(&resultErr)

    if refuseErr := melodycontainercontract.RefuseNilRuntime(runtimeInstance, "repository.bunCurrencyRepository.All"); nil != refuseErr {
        return nil, refuseErr
    }

    executor := melodybunorm.Executor(runtimeInstance, instance.database)
    ctx := runtimeInstance.Context()

    rowList := make([]*currencyRow, 0)

    selectErr := executor.
        NewSelect().
        Model(&rowList).
        Order("id ASC").
        Scan(ctx)
    if nil != selectErr {
        return nil, selectErr
    }

    currencies := make([]*entity.Currency, 0, len(rowList))
    for _, row := range rowList {
        currencies = append(currencies, row.toEntity())
    }

    return currencies, nil
}

func (instance *bunCurrencyRepository) FindById(runtimeInstance melodycontainercontract.Runtime, id string) (_ *entity.Currency, _ bool, resultErr error) {
    defer instance.markOutage.of(&resultErr)

    if refuseErr := melodycontainercontract.RefuseNilRuntime(runtimeInstance, "repository.bunCurrencyRepository.FindById"); nil != refuseErr {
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

func (instance *bunCurrencyRepository) findRowById(runtimeInstance melodycontainercontract.Runtime, id string) (*currencyRow, bool, error) {
    executor := melodybunorm.Executor(runtimeInstance, instance.database)
    ctx := runtimeInstance.Context()

    row := &currencyRow{}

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

func (instance *bunCurrencyRepository) Create(runtimeInstance melodycontainercontract.Runtime, currency *entity.Currency) (resultErr error) {
    defer instance.markOutage.of(&resultErr)

    if refuseErr := melodycontainercontract.RefuseNilRuntime(runtimeInstance, "repository.bunCurrencyRepository.Create"); nil != refuseErr {
        return refuseErr
    }

    ctx := runtimeInstance.Context()

    validationErr := validateCurrency(currency)
    if nil != validationErr {
        return validationErr
    }

    mintsIdentifier := "" == strings.TrimSpace(currency.Id)
    if false == mintsIdentifier {
        if ceilingErr := refuseIdentifierAtCeiling(currency.Id, "cur-"); nil != ceilingErr {
            return ceilingErr
        }

        _, exists, existsErr := instance.findRowById(runtimeInstance, currency.Id)
        if nil != existsErr {
            return existsErr
        }

        if true == exists {
            return ErrIdAlreadyExists
        }
    }

    return asCurrencyCodeAlreadyExists(insertWithMintedIdentifier(
        runtimeInstance,
        instance.database,
        currencyIdentifierMintLockName,
        identifierSequence{prefix: "cur-", identifier: func() string { return currency.Id }},
        mintsIdentifier,
        func(executor bun.IDB, floor string) error {
            identifierList, identifierErr := identifierListOf[currencyRow](ctx, executor)
            if nil != identifierErr {
                return identifierErr
            }

            currency.Id = nextCurrencyId(append(identifierList, floor))

            return nil
        },
        func(executor bun.IDB) error {
            return auditedInsert(auditRuntime(runtimeInstance), executor, instance.tracker, instance.recorder, persistence.AuditEntityCurrency, currency.Id, newCurrencyRow(currency))
        },
    ))
}

func (instance *bunCurrencyRepository) Update(runtimeInstance melodycontainercontract.Runtime, currency *entity.Currency) (_ bool, resultErr error) {
    defer instance.markOutage.of(&resultErr)

    if refuseErr := melodycontainercontract.RefuseNilRuntime(runtimeInstance, "repository.bunCurrencyRepository.Update"); nil != refuseErr {
        return false, refuseErr
    }

    validationErr := validateCurrency(currency)
    if nil != validationErr {
        return false, validationErr
    }

    id := strings.TrimSpace(currency.Id)
    if "" == id {
        return false, fmt.Errorf("id is required")
    }

    /* the rename writes the code and the name alone, so a quote a refresh wrote since the caller's read is kept and recorded as it stands */
    found, txErr := instance.auditedUpdate(runtimeInstance, id, func(tx bun.IDB, before *currencyRow) (*currencyRow, bool, error) {
        after := *before
        after.Code = currency.Code
        after.Name = currency.Name

        if _, updateErr := renameQuery(tx, &after).Exec(runtimeInstance.Context()); nil != updateErr {
            return nil, false, asCurrencyCodeAlreadyExists(updateErr)
        }

        return &after, true, nil
    })

    return found, txErr
}

func renameQuery(executor bun.IDB, row *currencyRow) *bun.UpdateQuery {
    return executor.
        NewUpdate().
        Model(row).
        Column("code", "name").
        WherePK()
}

func (instance *bunCurrencyRepository) UpdateQuote(runtimeInstance melodycontainercontract.Runtime, id string, quote entity.RateQuote) (_ bool, resultErr error) {
    defer instance.markOutage.of(&resultErr)

    if refuseErr := melodycontainercontract.RefuseNilRuntime(runtimeInstance, "repository.bunCurrencyRepository.UpdateQuote"); nil != refuseErr {
        return false, refuseErr
    }

    normalizedId := strings.TrimSpace(id)
    if "" == normalizedId {
        return false, fmt.Errorf("id is required")
    }

    return instance.auditedUpdate(runtimeInstance, normalizedId, func(tx bun.IDB, before *currencyRow) (*currencyRow, bool, error) {
        result, updateErr := updateQuoteQuery(tx, normalizedId, quote).Exec(runtimeInstance.Context())
        if nil != updateErr {
            return nil, false, updateErr
        }

        if false == affectedAtLeastOneRow(result) {
            return nil, false, nil
        }

        after := *before
        after.Rate = quote.Rate
        after.RateAsOf = quote.AsOf.UTC()
        after.ProviderRateAsOf = quote.ProviderAsOf.UTC()

        return &after, true, nil
    })
}

func (instance *bunCurrencyRepository) auditedUpdate(
    runtimeInstance melodycontainercontract.Runtime,
    id string,
    write func(tx bun.IDB, before *currencyRow) (*currencyRow, bool, error),
) (bool, error) {
    written := false

    txErr := melodybunorm.RunInTransaction(auditRuntime(runtimeInstance), instance.database, melodybunorm.TransactionOptions{}, func(transactionRuntime melodycontainercontract.Runtime) error {
        ctx := transactionRuntime.Context()
        tx := melodybunorm.Executor(transactionRuntime, instance.database)

        before := &currencyRow{Id: id}

        selectErr := tx.NewSelect().Model(before).WherePK().For("UPDATE").Scan(ctx)
        if true == errors.Is(selectErr, sql.ErrNoRows) {
            return nil
        }
        if nil != selectErr {
            return selectErr
        }

        after, changed, writeErr := write(tx, before)
        if nil != writeErr || false == changed {
            return writeErr
        }

        written = true

        return recordUpdateWhenChanged(transactionRuntime, instance.recorder, persistence.AuditEntityCurrency, id, before, after)
    })
    if nil != txErr {
        return false, txErr
    }

    return written, nil
}

func updateQuoteQuery(executor bun.IDB, id string, quote entity.RateQuote) *bun.UpdateQuery {
    asOf := quote.AsOf.UTC()
    providerAsOf := quote.ProviderAsOf.UTC()

    return executor.
        NewUpdate().
        Model((*currencyRow)(nil)).
        Set("rate = ?", quote.Rate).
        Set("rate_as_of = ?", asOf).
        Set("provider_rate_as_of = ?", providerAsOf).
        Where("id = ?", id).
        Where("(rate_as_of <= ? OR provider_rate_as_of = ?)", asOf, providerAsOf).
        Where("NOT (rate = ? AND provider_rate_as_of = ?)", quote.Rate, providerAsOf)
}

func (instance *bunCurrencyRepository) DeleteById(runtimeInstance melodycontainercontract.Runtime, id string) (_ bool, resultErr error) {
    defer instance.markOutage.of(&resultErr)

    if refuseErr := melodycontainercontract.RefuseNilRuntime(runtimeInstance, "repository.bunCurrencyRepository.DeleteById"); nil != refuseErr {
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

        row := &currencyRow{Id: normalizedId}

        selectErr := tx.NewSelect().Model(row).WherePK().For("UPDATE").Scan(ctx)
        if true == errors.Is(selectErr, sql.ErrNoRows) {
            return nil
        }
        if nil != selectErr {
            return selectErr
        }

        if _, deleteErr := tx.NewDelete().Model(row).WherePK().Exec(ctx); nil != deleteErr {
            return asCurrencyInUse(deleteErr)
        }

        deleted = true

        return instance.recorder.RecordDelete(transactionRuntime, persistence.AuditEntityCurrency, normalizedId, row, melodyaudit.RecordOptions{})
    })
    if nil != txErr {
        return false, txErr
    }

    return deleted, nil
}

var _ CurrencyRepository = (*bunCurrencyRepository)(nil)
