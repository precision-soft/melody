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

/* CurrencyService stamps the instant a rate is quoted with the injected clock rather than the wall, so a frozen clock names the exact instant a currency carries. */
type CurrencyService struct {
    currencyRepository repository.CurrencyRepository
    productRepository  repository.ProductRepository
    cache              melodycachecontract.Cache
    eventDispatcher    melodyeventcontract.EventDispatcher
    clock              melodyclockcontract.Clock
}

/* the range a rate is admitted in, three orders of magnitude past the smallest and the largest real quote: it refuses a number that is valid JSON and not a price, which a conversion would turn into an infinity from above or below */
const (
    minUsableRate = 1e-6
    maxUsableRate = 1e9
)

/* ErrUnusableRate is the sentinel beneath every refusal of a rate, so a caller sweeping a document tells a refused quote, which it counts and goes past, from a backend failure, which stops the sweep. */
var ErrUnusableRate = errors.New("the exchange rate must be a positive, finite number within the range a quote can take")

/* refuseUnusableRate is the one spelling of the rule both write doors read: a rate that is zero, negative, infinite or outside the admitted range makes a conversion that is not a finite price, and the column is NOT NULL, so a currency enters the catalogue with a usable quote or not at all. */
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

/* contextNumber is a float as an error context can carry it: encoding/json refuses NaN and both infinities, and a json journal would then render the whole context as text, so such a value travels as "NaN", "+Inf" or "-Inf". */
func contextNumber(value float64) any {
    if true == math.IsNaN(value) || true == math.IsInf(value, 0) {
        return strconv.FormatFloat(value, 'g', -1, 64)
    }

    return value
}

/* quoteInstantOf holds a quote's instant at the microsecond the DATETIME(6) column keeps, so an instant compared against a row read back is Equal when it names the same instant, and the in-memory repository and the database agree. */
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
            return instance.currencyRepository.All(flightRuntime.Context())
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
            currency, found, findErr := instance.currencyRepository.FindById(flightRuntime.Context(), id)
            if nil != findErr {
                return nil, findErr
            }

            /* the database compares the identifier under its collation, which pads trailing spaces, so a row found for another spelling is answered absent: cached under the spelling asked, it would be a copy no listener drops */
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

/* Create takes the rate because the schema holds one and a currency with no quote cannot be converted. The instant is the clock's: the caller supplying the number is the reading, and the first provider reading taken after this instant overwrites both; an older one is judged stale. */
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

    /* the code is stored in the spelling the conversion compares on, so the unique key holds the identity the lookup reads */
    currency := entity.NewCurrency(currencyId, foldCurrencyCode(code), name, rate, quoteInstantOf(instance.clock.Now()))

    createErr := instance.currencyRepository.Create(runtimeInstance.Context(), currency)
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
    ctx := runtimeInstance.Context()

    currency, found, findErr := instance.currencyRepository.FindById(ctx, currencyId)
    if nil != findErr {
        return nil, false, findErr
    }

    if false == found {
        return nil, false, nil
    }

    /* under the in-memory configuration the loaded entity is the repository's stored value, shared with concurrent readers, so the changes land on a copy and a refused update leaves the stored entity untouched */
    modified := *currency
    modified.Code = foldCurrencyCode(code)
    modified.Name = name

    updated, updateErr := instance.currencyRepository.Update(ctx, &modified)
    if nil != updateErr {
        return nil, false, updateErr
    }
    if false == updated {
        return nil, false, nil
    }

    /* the rename writes the code and the name alone while a refresh may write the quote between the read and the write, so the entity answered and published is the row read back */
    written, stillFound, rereadErr := instance.currencyRepository.FindById(ctx, currencyId)
    if nil != rereadErr {
        /* the row is written and the entries serving its old code and name never expire, so the event goes out with the fields as written even though the row cannot be read back, and the read-back failure is what the caller is answered */
        _, dispatchErr := instance.eventDispatcher.DispatchName(
            runtimeInstance,
            event.EventCurrencyUpdated,
            event.NewCurrencyUpdatedEvent(&modified),
        )

        return nil, true, errors.Join(rereadErr, dispatchErr)
    }
    if false == stillFound {
        return nil, false, nil
    }

    dispatchCommitted(runtimeInstance, instance.eventDispatcher, instance.cache, event.EventCurrencyUpdated, event.NewCurrencyUpdatedEvent(written), written.Id, CacheKeyCurrencyList, CacheKeyCurrencyById(written.Id))

    return written, true, nil
}

/* RateUpdateOutcome is what UpdateRate did with a quote: written, or not written because the currency is gone, the quote is older than the one held, or it is the one held. None of the three is a failure, and each is counted under its own heading. */
type RateUpdateOutcome int

const (
    RateUpdateAbsent RateUpdateOutcome = iota
    RateUpdateStale
    RateUpdateUnchanged
    RateUpdateWritten
)

/* rateUpdateOutcomeName spells an outcome as the refresh reports it, the heading the quote is counted under in the table. */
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

/* UpdateRate is the door the rate refresh writes through. It goes through the service because the currency list and every currency by id are cached, and the listeners that drop those entries subscribe to the updated event it dispatches in the process that dispatched; the http server sees the drop through the shared cache alone. The rate is judged by refuseUnusableRate. The reading already held, the same provider stamp at the same rate, is not written again: the entries that do not serve the row are dropped without an event (see healCachedCurrency). A reading older than the one held on this clock is not written, and instants are compared at the microsecond the columns hold. */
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

    currency, found, findErr := instance.currencyRepository.FindById(ctx, currencyId)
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

    /* the write is conditional on the row's reading, in one statement: the refresh takes no lock, so two processes on one schedule may each judge their document newer, and the repository writes only over a row that holds no newer reading; a refusal is read back to tell a row that moved from one that vanished */
    written, updateErr := instance.currencyRepository.UpdateQuote(ctx, currencyId, quote)
    if nil != updateErr {
        return nil, RateUpdateAbsent, updateErr
    }

    if false == written {
        current, stillThere, rereadErr := instance.currencyRepository.FindById(ctx, currencyId)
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

    updatedEvent := event.NewCurrencyUpdatedEvent(&modified)
    _, dispatchErr := instance.eventDispatcher.DispatchName(
        runtimeInstance,
        event.EventCurrencyUpdated,
        updatedEvent,
    )
    if nil != dispatchErr {
        return nil, RateUpdateWritten, dispatchErr
    }

    return &modified, RateUpdateWritten, nil
}

/* isOlderReading answers whether a quote is older than the reading held, judged on this application's clock. A quote carrying the held reading's own stamp is never older: it is the provider re-quoting that reading. */
func isOlderReading(quote entity.RateQuote, held entity.RateQuote) bool {
    if true == quote.ProviderAsOf.Equal(held.ProviderAsOf) {
        return false
    }

    return true == quote.AsOf.Before(held.AsOf)
}

/* healCachedCurrency makes the two entries a currency is served from, the same two the updated listener drops, agree with a row that did not move, without the event. Each entry is read first and dropped only when it is not the row, compared field for field, because the heal stands in for any invalidation that failed before it, the rename's included. An absent entry is left absent: the next reader fills it from the row. */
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

/* cachedCurrencyIsRow answers whether a cached entry is the row, field for field, the instants at the
   resolution the row holds. */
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

/* cachedListCarriesRow answers whether a cached list carries the currency as the row holds it. */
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

    /* the product table's foreign key refuses the delete on the database; the read answers the same refusal on the configuration without one, and names it before the delete is tried */
    deleted := false

    /* the read and the delete are one step against a concurrent product write naming the currency */
    deleteErr := instance.productRepository.HoldingReferences(func() error {
        pricedIn, pricedInErr := instance.productRepository.PricedIn(runtimeInstance.Context(), currencyId)
        if nil != pricedInErr {
            return pricedInErr
        }

        if true == pricedIn {
            return repository.ErrCurrencyInUse
        }

        var removeErr error
        deleted, removeErr = instance.currencyRepository.DeleteById(runtimeInstance.Context(), currencyId)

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
