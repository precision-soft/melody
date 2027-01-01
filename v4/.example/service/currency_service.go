package service

import (
    "context"
    "errors"
    "math"
    "strconv"
    "strings"
    "time"

    examplecache "github.com/precision-soft/melody/v4/.example/cache"
    "github.com/precision-soft/melody/v4/.example/entity"
    "github.com/precision-soft/melody/v4/.example/event"
    examplejournal "github.com/precision-soft/melody/v4/.example/journal"
    "github.com/precision-soft/melody/v4/.example/repository"
    melodybound "github.com/precision-soft/melody/v4/bound"
    melodycache "github.com/precision-soft/melody/v4/cache"
    melodycachecontract "github.com/precision-soft/melody/v4/cache/contract"
    melodyclockcontract "github.com/precision-soft/melody/v4/clock/contract"
    melodycontainer "github.com/precision-soft/melody/v4/container"
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
    melodyeventcontract "github.com/precision-soft/melody/v4/event/contract"
    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
    melodylogging "github.com/precision-soft/melody/v4/logging"
)

const (
    ServiceCurrencyService = "service.example.currency_service"
)

//melody:service ServiceCurrencyService
func NewCurrencyService(
    currencyRepository repository.CurrencyRepository,
    productRepository repository.ProductRepository,
    cacheInstance examplecache.CurrencyCache,
    eventDispatcher melodyeventcontract.EventDispatcher,
    clockInstance melodyclockcontract.Clock,
) *CurrencyService {
    return &CurrencyService{
        currencyRepository: currencyRepository,
        productRepository:  productRepository,
        cache:              cacheInstance,
        eventDispatcher:    eventDispatcher,
        clock:              clockInstance,
    }
}

type CurrencyService struct {
    currencyRepository repository.CurrencyRepository
    productRepository  repository.ProductRepository
    cache              melodycachecontract.Cache
    eventDispatcher    melodyeventcontract.EventDispatcher
    clock              melodyclockcontract.Clock
}

/* three orders of magnitude past the real quotes, so a conversion cannot reach an infinity */
const (
    minUsableRate = 1e-6
    maxUsableRate = 1e9
)

var ErrUnusableRate = errors.New("the exchange rate must be a positive, finite number within the range a quote can take")

func refuseUnusableRate(currencyId string, rate float64) error {
    if true == isUsableRate(rate) {
        return nil
    }

    return exception.NewError(
        ErrUnusableRate.Error(),
        exceptioncontract.Context{
            "currencyId": currencyId,
            "rate":       contextNumber(rate),
            "minimum":    minUsableRate,
            "maximum":    maxUsableRate,
        },
        ErrUnusableRate,
    )
}

/* encoding/json refuses NaN and both infinities, so such a value travels as text */
func contextNumber(value float64) any {
    if true == math.IsNaN(value) || true == math.IsInf(value, 0) {
        return strconv.FormatFloat(value, 'g', -1, 64)
    }

    return value
}

/* the microsecond the DATETIME(6) column keeps, so an instant read back is Equal */
func quoteInstantOf(instant time.Time) time.Time {
    return instant.UTC().Truncate(time.Microsecond)
}

/* isUsableRate is the two comparisons alone: an infinity fails the upper one and a NaN fails both */
func isUsableRate(rate float64) bool {
    return minUsableRate <= rate && rate <= maxUsableRate
}

func (instance *CurrencyService) List(runtimeInstance melodycontainercontract.Runtime) ([]*entity.Currency, error) {
    currencies, rememberErr := melodycache.Remember(
        melodycache.For(runtimeInstance, instance.cache),
        CacheKeyCurrencyList,
        melodycache.RememberOptions{
            Ttl: melodybound.Of(entityCacheTtl),
        },
        func(flightRuntime melodycontainercontract.Runtime, _ *melodycache.RememberItem) ([]*entity.Currency, error) {
            return instance.currencyRepository.All(flightRuntime)
        },
    )
    if nil != rememberErr {
        return nil, rememberErr
    }

    return currencies, nil
}

func (instance *CurrencyService) FindById(runtimeInstance melodycontainercontract.Runtime, id string) (*entity.Currency, bool, error) {
    /* an identifier no cache key can carry names no row, so it is answered as absent without asking the cache */
    if false == CacheSafeIdentifier(id) {
        return nil, false, nil
    }

    cacheKey := CacheKeyCurrencyById(id)

    cached, rememberErr := rememberEntityOrAbsence(
        melodycache.For(runtimeInstance, instance.cache),
        cacheKey,
        func(flightRuntime melodycontainercontract.Runtime) (*entity.Currency, error) {
            currency, found, findErr := instance.currencyRepository.FindById(flightRuntime, id)
            if nil != findErr {
                return nil, findErr
            }

            /* the collation pads trailing spaces, so a row found for another spelling is answered absent */
            if false == found || id != currency.Id {
                return nil, nil
            }

            return currency, nil
        },
    )
    if nil != rememberErr {
        return nil, false, rememberErr
    }

    if nil == cached {
        return nil, false, nil
    }

    return cached, true, nil
}

func (instance *CurrencyService) Create(
    runtimeInstance melodycontainercontract.Runtime,
    currencyId string,
    code string,
    name string,
    rate float64,
) (*entity.Currency, error) {
    if rateErr := refuseUnusableRate(currencyId, rate); nil != rateErr {
        return nil, rateErr
    }

    /* stored in the spelling the conversion compares on, so the unique key holds the identity the lookup reads */
    currency := entity.NewCurrency(currencyId, foldCurrencyCode(code), name, rate, quoteInstantOf(instance.clock.Now()))

    createErr := instance.currencyRepository.Create(WriteRuntime(runtimeInstance), currency)
    if nil != createErr {
        return nil, createErr
    }

    dispatchCommitted(runtimeInstance, instance.eventDispatcher, instance.cache, event.EventCurrencyCreated, event.NewCurrencyCreatedEvent(currency), currency.Id, CacheKeyCurrencyList, CacheKeyCurrencyById(currency.Id))

    return currency, nil
}

func (instance *CurrencyService) Update(
    runtimeInstance melodycontainercontract.Runtime,
    currencyId string,
    code string,
    name string,
) (*entity.Currency, bool, error) {
    currency, found, findErr := instance.currencyRepository.FindById(runtimeInstance, currencyId)
    if nil != findErr {
        return nil, false, findErr
    }

    if false == found {
        return nil, false, nil
    }

    /* the in-memory entity is shared with concurrent readers, so the changes land on a copy */
    modified := *currency
    modified.Code = foldCurrencyCode(code)
    modified.Name = name

    updated, updateErr := instance.currencyRepository.Update(WriteRuntime(runtimeInstance), &modified)
    if nil != updateErr {
        return nil, false, updateErr
    }
    if false == updated {
        return nil, false, nil
    }

    /* a refresh may write the quote between the read and the write, so the row read back is answered */
    written, stillFound, rereadErr := instance.currencyRepository.FindById(runtimeInstance, currencyId)
    if nil != rereadErr {
        /* the rename is stored: it is answered as written and its event goes out, the read-back's failure journaled */
        examplejournal.LoggerOr(runtimeInstance, melodylogging.EmergencyLogger()).Warning(
            "a renamed currency could not be read back; the rename is answered as written",
            exception.LogContext(rereadErr, exception.LogContextOptions{Extra: exceptioncontract.Context{"currencyId": currencyId}}),
        )

        dispatchCommitted(runtimeInstance, instance.eventDispatcher, instance.cache, event.EventCurrencyUpdated, event.NewCurrencyUpdatedEvent(&modified), modified.Id, CacheKeyCurrencyList, CacheKeyCurrencyById(modified.Id))

        return &modified, true, nil
    }
    if false == stillFound {
        return nil, false, nil
    }

    dispatchCommitted(runtimeInstance, instance.eventDispatcher, instance.cache, event.EventCurrencyUpdated, event.NewCurrencyUpdatedEvent(written), written.Id, CacheKeyCurrencyList, CacheKeyCurrencyById(written.Id))

    return written, true, nil
}

type RateUpdateOutcome int

const (
    RateUpdateAbsent RateUpdateOutcome = iota
    RateUpdateStale
    RateUpdateUnchanged
    RateUpdateWritten
)

func rateUpdateOutcomeName(outcome RateUpdateOutcome) string {
    switch outcome {
    case RateUpdateWritten:
        return "written"
    case RateUpdateUnchanged:
        return "unchanged"
    case RateUpdateStale:
        return "stale"
    default:
        return "absent"
    }
}

func (instance *CurrencyService) UpdateRate(
    runtimeInstance melodycontainercontract.Runtime,
    currencyId string,
    quote entity.RateQuote,
) (*entity.Currency, RateUpdateOutcome, error) {
    if rateErr := refuseUnusableRate(currencyId, quote.Rate); nil != rateErr {
        return nil, RateUpdateAbsent, rateErr
    }

    ctx := runtimeInstance.Context()
    quote = entity.NewRateQuote(quote.Rate, quoteInstantOf(quote.AsOf), quoteInstantOf(quote.ProviderAsOf))

    currency, found, findErr := instance.currencyRepository.FindById(runtimeInstance, currencyId)
    if nil != findErr {
        return nil, RateUpdateAbsent, findErr
    }

    if false == found {
        return nil, RateUpdateAbsent, nil
    }

    if true == quote.NamesTheSameReadingAs(currency.Quote()) {
        if dropErr := instance.healCachedCurrency(detachedRuntime(runtimeInstance, ctx), currency); nil != dropErr {
            return nil, RateUpdateUnchanged, dropErr
        }

        return currency, RateUpdateUnchanged, nil
    }

    if true == isOlderReading(quote, currency.Quote()) {
        return currency, RateUpdateStale, nil
    }

    /* the refresh takes no lock, so the write is conditional on the row's reading */
    written, updateErr := instance.currencyRepository.UpdateQuote(WriteRuntime(runtimeInstance), currencyId, quote)
    if nil != updateErr {
        return nil, RateUpdateAbsent, updateErr
    }

    if false == written {
        current, stillThere, rereadErr := instance.currencyRepository.FindById(runtimeInstance, currencyId)
        if nil != rereadErr {
            return nil, RateUpdateAbsent, rereadErr
        }

        if false == stillThere {
            return nil, RateUpdateAbsent, nil
        }

        if false == quote.NamesTheSameReadingAs(current.Quote()) && true == isOlderReading(quote, current.Quote()) {
            return current, RateUpdateStale, nil
        }

        if dropErr := instance.healCachedCurrency(detachedRuntime(runtimeInstance, ctx), current); nil != dropErr {
            return nil, RateUpdateUnchanged, dropErr
        }

        return current, RateUpdateUnchanged, nil
    }

    modified := *currency
    modified.Rate = quote.Rate
    modified.RateAsOf = quote.AsOf
    modified.ProviderRateAsOf = quote.ProviderAsOf

    dispatchCommitted(runtimeInstance, instance.eventDispatcher, instance.cache, event.EventCurrencyUpdated, event.NewCurrencyUpdatedEvent(&modified), modified.Id, CacheKeyCurrencyList, CacheKeyCurrencyById(modified.Id))

    return &modified, RateUpdateWritten, nil
}

func isOlderReading(quote entity.RateQuote, held entity.RateQuote) bool {
    if true == quote.ProviderAsOf.Equal(held.ProviderAsOf) {
        return false
    }

    return true == quote.AsOf.Before(held.AsOf)
}

func (instance *CurrencyService) healCachedCurrency(runtimeInstance melodycontainercontract.Runtime, currency *entity.Currency) error {
    byIdKey := CacheKeyCurrencyById(currency.Id)
    boundCache := melodycache.For(runtimeInstance, instance.cache)

    cached, exists, getErr := melodycache.Get[*entity.Currency](boundCache, byIdKey)
    if nil != getErr || (true == exists && false == cachedCurrencyIsRow(cached, currency)) {
        if byIdErr := boundCache.Delete(byIdKey); nil != byIdErr {
            return byIdErr
        }
    }

    cachedList, listExists, listErr := melodycache.Get[[]*entity.Currency](boundCache, CacheKeyCurrencyList)
    if nil != listErr || (true == listExists && false == cachedListCarriesRow(cachedList, currency)) {
        return boundCache.Delete(CacheKeyCurrencyList)
    }

    return nil
}

func cachedCurrencyIsRow(typed *entity.Currency, currency *entity.Currency) bool {
    if nil == typed {
        return false
    }

    return currency.Id == typed.Id &&
        currency.Code == typed.Code &&
        currency.Name == typed.Name &&
        currency.Rate == typed.Rate &&
        true == currency.RateAsOf.Equal(typed.RateAsOf) &&
        true == currency.ProviderRateAsOf.Equal(typed.ProviderRateAsOf)
}

func cachedListCarriesRow(cachedList []*entity.Currency, currency *entity.Currency) bool {
    for _, listed := range cachedList {
        if nil != listed && currency.Id == listed.Id {
            return true == cachedCurrencyIsRow(listed, currency)
        }
    }

    return false
}

func (instance *CurrencyService) DeleteById(
    runtimeInstance melodycontainercontract.Runtime,
    currencyId string,
) (bool, error) {
    /* the repositories trim the identifier they delete, so the in-use read takes the same one */
    currencyId = strings.TrimSpace(currencyId)

    deleted := false

    /* the read and the delete are one step against a concurrent product write naming the currency */
    deleteErr := instance.productRepository.HoldingReferences(func() error {
        pricedIn, pricedInErr := instance.productRepository.PricedIn(runtimeInstance, currencyId)
        if nil != pricedInErr {
            return pricedInErr
        }

        if true == pricedIn {
            return repository.ErrCurrencyInUse
        }

        var removeErr error
        deleted, removeErr = instance.currencyRepository.DeleteById(WriteRuntime(runtimeInstance), currencyId)

        return removeErr
    })
    if nil != deleteErr {
        return false, deleteErr
    }
    if false == deleted {
        return false, nil
    }

    dispatchCommitted(runtimeInstance, instance.eventDispatcher, instance.cache, event.EventCurrencyDeleted, event.NewCurrencyDeletedEvent(currencyId), currencyId, CacheKeyCurrencyList, CacheKeyCurrencyById(currencyId))

    return true, nil
}

func MustGetCurrencyService(ctx context.Context, resolver melodycontainercontract.Resolver) *CurrencyService {
    return melodycontainer.MustFromResolver[*CurrencyService](
        ctx,
        resolver,
        ServiceCurrencyService,
    )
}
