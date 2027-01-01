package repository

import (
    "fmt"
    "strings"
    "sync"

    "github.com/precision-soft/melody/v4/.example/entity"
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
)

func newInMemoryCurrencyRepository(seedsNomenclature bool) CurrencyRepository {
    currencies := []*entity.Currency{}
    if true == seedsNomenclature {
        currencies = seedCurrencyList()
    }

    identifierList := make([]string, 0, len(currencies))
    for _, currency := range currencies {
        identifierList = append(identifierList, currency.Id)
    }

    return &inMemoryCurrencyRepository{currencies: currencies, mintFloor: seededFloor(identifierList, "cur-")}
}

type inMemoryCurrencyRepository struct {
    mutex      sync.RWMutex
    currencies []*entity.Currency
    mintFloor  string
}

/* a shallow copy: the entity pointers stay shared with the repository */
func (instance *inMemoryCurrencyRepository) All(runtimeInstance melodycontainercontract.Runtime) ([]*entity.Currency, error) {
    if refuseErr := melodycontainercontract.RefuseNilRuntime(runtimeInstance, "repository.inMemoryCurrencyRepository.All"); nil != refuseErr {
        return nil, refuseErr
    }

    instance.mutex.RLock()
    defer instance.mutex.RUnlock()

    return append([]*entity.Currency{}, instance.currencies...), nil
}

func (instance *inMemoryCurrencyRepository) FindById(runtimeInstance melodycontainercontract.Runtime, id string) (*entity.Currency, bool, error) {
    if refuseErr := melodycontainercontract.RefuseNilRuntime(runtimeInstance, "repository.inMemoryCurrencyRepository.FindById"); nil != refuseErr {
        return nil, false, refuseErr
    }

    instance.mutex.RLock()
    defer instance.mutex.RUnlock()

    currency, found := instance.findByIdLocked(id)

    return currency, found, nil
}

func (instance *inMemoryCurrencyRepository) findByIdLocked(id string) (*entity.Currency, bool) {
    for _, currency := range instance.currencies {
        if nil == currency {
            continue
        }

        if id == currency.Id {
            return currency, true
        }
    }

    return nil, false
}

func (instance *inMemoryCurrencyRepository) Create(runtimeInstance melodycontainercontract.Runtime, currency *entity.Currency) error {
    if refuseErr := melodycontainercontract.RefuseNilRuntime(runtimeInstance, "repository.inMemoryCurrencyRepository.Create"); nil != refuseErr {
        return refuseErr
    }

    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    validationErr := validateCurrency(currency)
    if nil != validationErr {
        return validationErr
    }

    if ceilingErr := refuseIdentifierAtCeiling(currency.Id, "cur-"); nil != ceilingErr {
        return ceilingErr
    }

    if "" == strings.TrimSpace(currency.Id) {
        currency.Id = nextCurrencyId(append(instance.identifierListLocked(), instance.mintFloor))
    }

    _, exists := instance.findByIdLocked(currency.Id)
    if true == exists {
        return ErrIdAlreadyExists
    }

    if true == instance.codeTakenByAnotherLocked(currency.Code, currency.Id) {
        return ErrCurrencyCodeAlreadyExists
    }

    instance.currencies = append(instance.currencies, currency)
    instance.mintFloor = raisedFloor(instance.mintFloor, currency.Id, "cur-")
    return nil
}

func (instance *inMemoryCurrencyRepository) Update(runtimeInstance melodycontainercontract.Runtime, currency *entity.Currency) (bool, error) {
    if refuseErr := melodycontainercontract.RefuseNilRuntime(runtimeInstance, "repository.inMemoryCurrencyRepository.Update"); nil != refuseErr {
        return false, refuseErr
    }

    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    validationErr := validateCurrency(currency)
    if nil != validationErr {
        return false, validationErr
    }

    id := strings.TrimSpace(currency.Id)
    if "" == id {
        return false, fmt.Errorf("id is required")
    }

    for index, existing := range instance.currencies {
        if nil == existing {
            continue
        }

        if id != existing.Id {
            continue
        }

        if true == instance.codeTakenByAnotherLocked(currency.Code, id) {
            return false, ErrCurrencyCodeAlreadyExists
        }

        renamed := *existing
        renamed.Code = currency.Code
        renamed.Name = currency.Name
        instance.currencies[index] = &renamed

        return true, nil
    }

    return false, nil
}

func (instance *inMemoryCurrencyRepository) UpdateQuote(runtimeInstance melodycontainercontract.Runtime, id string, quote entity.RateQuote) (bool, error) {
    if refuseErr := melodycontainercontract.RefuseNilRuntime(runtimeInstance, "repository.inMemoryCurrencyRepository.UpdateQuote"); nil != refuseErr {
        return false, refuseErr
    }

    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    normalizedId := strings.TrimSpace(id)
    if "" == normalizedId {
        return false, fmt.Errorf("id is required")
    }

    for index, existing := range instance.currencies {
        if nil == existing || normalizedId != existing.Id {
            continue
        }

        /* the judgement and the write are one step under the lock, as the database's conditional statement is one */
        held := existing.Quote()
        if true == quote.NamesTheSameReadingAs(held) {
            return false, nil
        }

        if false == quote.ProviderAsOf.Equal(held.ProviderAsOf) && true == held.AsOf.After(quote.AsOf) {
            return false, nil
        }

        quoted := *existing
        quoted.Rate = quote.Rate
        quoted.RateAsOf = quote.AsOf
        quoted.ProviderRateAsOf = quote.ProviderAsOf
        instance.currencies[index] = &quoted

        return true, nil
    }

    return false, nil
}

func (instance *inMemoryCurrencyRepository) DeleteById(runtimeInstance melodycontainercontract.Runtime, id string) (bool, error) {
    if refuseErr := melodycontainercontract.RefuseNilRuntime(runtimeInstance, "repository.inMemoryCurrencyRepository.DeleteById"); nil != refuseErr {
        return false, refuseErr
    }

    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    normalizedId := strings.TrimSpace(id)
    if "" == normalizedId {
        return false, fmt.Errorf("id is required")
    }

    for index, currency := range instance.currencies {
        if nil == currency {
            continue
        }

        if normalizedId != currency.Id {
            continue
        }

        instance.currencies = append(instance.currencies[:index], instance.currencies[index+1:]...)
        return true, nil
    }

    return false, nil
}

/* byte for byte, as the table's binary collation compares */
func (instance *inMemoryCurrencyRepository) codeTakenByAnotherLocked(code string, excludedId string) bool {
    for _, existing := range instance.currencies {
        if nil != existing && excludedId != existing.Id && code == existing.Code {
            return true
        }
    }

    return false
}

func (instance *inMemoryCurrencyRepository) identifierListLocked() []string {
    identifierList := make([]string, 0, len(instance.currencies))

    for _, currency := range instance.currencies {
        if nil == currency {
            continue
        }

        identifierList = append(identifierList, currency.Id)
    }

    return identifierList
}

var _ CurrencyRepository = (*inMemoryCurrencyRepository)(nil)
