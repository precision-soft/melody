package repository

import (
    "context"
    "errors"
    "fmt"
    "strings"

    "github.com/precision-soft/melody/v4/.example/entity"
    "github.com/precision-soft/melody/v4/.example/migration"
    "github.com/precision-soft/melody/v4/.example/persistence"
    melodycontainer "github.com/precision-soft/melody/v4/container"
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
)

const (
    ServiceCurrencyRepository = "service.example.currency_repository"
)

type CurrencyRepository interface {
    All(runtimeInstance melodycontainercontract.Runtime) ([]*entity.Currency, error)

    FindById(runtimeInstance melodycontainercontract.Runtime, id string) (*entity.Currency, bool, error)

    Create(runtimeInstance melodycontainercontract.Runtime, currency *entity.Currency) error

    Update(runtimeInstance melodycontainercontract.Runtime, currency *entity.Currency) (bool, error)

    UpdateQuote(runtimeInstance melodycontainercontract.Runtime, id string, quote entity.RateQuote) (bool, error)

    DeleteById(runtimeInstance melodycontainercontract.Runtime, id string) (bool, error)
}

func MustGetCurrencyRepository(ctx context.Context, resolver melodycontainercontract.Resolver) CurrencyRepository {
    return melodycontainer.MustFromResolver[CurrencyRepository](ctx, resolver, ServiceCurrencyRepository)
}

//melody:service ServiceCurrencyRepository
func NewCurrencyRepository(storage *persistence.CatalogStorage, catalogSchema *persistence.CatalogSchema) (CurrencyRepository, error) {
    if false == storage.IsPersistent() {
        return newInMemoryCurrencyRepository(storage.SeedsNomenclature()), nil
    }

    return newBunCurrencyRepository(storage.Database()), nil
}

func validateCurrency(currency *entity.Currency) error {
    if nil == currency {
        return fmt.Errorf("currency is required")
    }

    if "" == strings.TrimSpace(currency.Code) {
        return fmt.Errorf("code is required")
    }

    if "" == strings.TrimSpace(currency.Name) {
        return fmt.Errorf("name is required")
    }

    return nil
}

var ErrCurrencyCodeAlreadyExists = errors.New("currency code already exists")

func asCurrencyCodeAlreadyExists(writeErr error) error {
    if nil == writeErr {
        return nil
    }

    if false == errorChainNamesKey(writeErr, migration.CurrencyCodeIndexName) {
        return writeErr
    }

    return ErrCurrencyCodeAlreadyExists
}

func nextCurrencyId(existingIdList []string) string {
    return fmt.Sprintf("cur-%d", highestIdSuffix(existingIdList, "cur-")+1)
}
