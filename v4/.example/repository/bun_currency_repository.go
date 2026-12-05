package repository

import (
    "database/sql"
    "errors"
    "fmt"
    "strings"
    "time"

    melodybunorm "github.com/precision-soft/melody/integrations/bunorm/v4"
    "github.com/precision-soft/melody/v4/.example/entity"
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

func newBunCurrencyRepository(database *bun.DB) *bunCurrencyRepository {
    return &bunCurrencyRepository{database: database}
}

const currencyIdentifierMintLockName = "melody_example_v4_currency.id"

type bunCurrencyRepository struct {
    database *bun.DB
}

func (instance *bunCurrencyRepository) seedIfEmpty(runtimeInstance melodycontainercontract.Runtime) error {
    identifierList := make([]string, 0)
    for _, currency := range seedCurrencyList() {
        identifierList = append(identifierList, currency.Id)
    }

    return seedIfEmptyRows(runtimeInstance, instance.database, "cur-", identifierList, func() []*currencyRow {
        seedList := seedCurrencyList()
        rowList := make([]*currencyRow, 0, len(seedList))
        for _, currency := range seedList {
            rowList = append(rowList, newCurrencyRow(currency))
        }

        return rowList
    })
}

func (instance *bunCurrencyRepository) All(runtimeInstance melodycontainercontract.Runtime) ([]*entity.Currency, error) {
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

func (instance *bunCurrencyRepository) FindById(runtimeInstance melodycontainercontract.Runtime, id string) (*entity.Currency, bool, error) {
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

func (instance *bunCurrencyRepository) Create(runtimeInstance melodycontainercontract.Runtime, currency *entity.Currency) error {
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
            _, insertErr := executor.
                NewInsert().
                Model(newCurrencyRow(currency)).
                Exec(ctx)

            return insertErr
        },
    ))
}

func (instance *bunCurrencyRepository) Update(runtimeInstance melodycontainercontract.Runtime, currency *entity.Currency) (bool, error) {
    if refuseErr := melodycontainercontract.RefuseNilRuntime(runtimeInstance, "repository.bunCurrencyRepository.Update"); nil != refuseErr {
        return false, refuseErr
    }

    executor := melodybunorm.Executor(runtimeInstance, instance.database)
    ctx := runtimeInstance.Context()

    validationErr := validateCurrency(currency)
    if nil != validationErr {
        return false, validationErr
    }

    id := strings.TrimSpace(currency.Id)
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

    result, updateErr := renameQuery(executor, currency).Exec(ctx)
    if nil != updateErr {
        return false, asCurrencyCodeAlreadyExists(updateErr)
    }

    if true == affectedAtLeastOneRow(result) {
        return true, nil
    }

    /* MySQL answers the rows an update changed, not matched, so an unchanged row is read again to tell it from a gone one */
    _, stillFound, refindErr := instance.findRowById(runtimeInstance, id)

    return stillFound, refindErr
}

func renameQuery(executor bun.IDB, currency *entity.Currency) *bun.UpdateQuery {
    return executor.
        NewUpdate().
        Model(newCurrencyRow(currency)).
        Column("code", "name").
        WherePK()
}

func (instance *bunCurrencyRepository) UpdateQuote(runtimeInstance melodycontainercontract.Runtime, id string, quote entity.RateQuote) (bool, error) {
    if refuseErr := melodycontainercontract.RefuseNilRuntime(runtimeInstance, "repository.bunCurrencyRepository.UpdateQuote"); nil != refuseErr {
        return false, refuseErr
    }

    executor := melodybunorm.Executor(runtimeInstance, instance.database)
    ctx := runtimeInstance.Context()

    normalizedId := strings.TrimSpace(id)
    if "" == normalizedId {
        return false, fmt.Errorf("id is required")
    }

    result, updateErr := updateQuoteQuery(executor, normalizedId, quote).Exec(ctx)
    if nil != updateErr {
        return false, updateErr
    }

    return affectedAtLeastOneRow(result), nil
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

func (instance *bunCurrencyRepository) DeleteById(runtimeInstance melodycontainercontract.Runtime, id string) (bool, error) {
    if refuseErr := melodycontainercontract.RefuseNilRuntime(runtimeInstance, "repository.bunCurrencyRepository.DeleteById"); nil != refuseErr {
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
        Model((*currencyRow)(nil)).
        Where("id = ?", normalizedId).
        Exec(ctx)
    if nil != deleteErr {
        return false, asCurrencyInUse(deleteErr)
    }

    return affectedAtLeastOneRow(result), nil
}

var _ CurrencyRepository = (*bunCurrencyRepository)(nil)
