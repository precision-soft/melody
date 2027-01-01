package service

import (
    "context"
    "encoding/json"
    "errors"
    "math"
    "reflect"
    "strings"
    "testing"
    "time"

    "github.com/precision-soft/melody/v4/.example/entity"
    "github.com/precision-soft/melody/v4/.example/event"
    "github.com/precision-soft/melody/v4/.example/persistence"
    "github.com/precision-soft/melody/v4/.example/repository"
    melodybound "github.com/precision-soft/melody/v4/bound"
    melodycachecontract "github.com/precision-soft/melody/v4/cache/contract"
    melodyclock "github.com/precision-soft/melody/v4/clock"
    melodycontainer "github.com/precision-soft/melody/v4/container"
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
    melodyruntime "github.com/precision-soft/melody/v4/container/runtime"
    melodyevent "github.com/precision-soft/melody/v4/event"
    melodyeventcontract "github.com/precision-soft/melody/v4/event/contract"
    melodyexception "github.com/precision-soft/melody/v4/exception"
    melodyhttpcontract "github.com/precision-soft/melody/v4/http/contract"
    melodylogging "github.com/precision-soft/melody/v4/logging"
    melodyloggingcontract "github.com/precision-soft/melody/v4/logging/contract"
    melodysecurity "github.com/precision-soft/melody/v4/security"
    melodysecuritycontract "github.com/precision-soft/melody/v4/security/contract"
)

func TestCurrencyServiceUpdateRate_WritesTheQuoteAndTellsTheListeners(t *testing.T) {
    currencyService, dispatcher, runtimeInstance := currencyServiceUnderTest(t)

    quotedAt := time.Date(2026, time.September, 7, 9, 30, 0, 0, time.UTC)

    updated, outcome, err := currencyService.UpdateRate(runtimeInstance, "cur-usd", entity.NewRateQuote(1.0842, quotedAt, quotedAt))
    if nil != err {
        t.Fatalf("the update failed: %v", err)
    }

    if RateUpdateWritten != outcome {
        t.Fatalf("the door answered outcome %d for a moved quote, wanted RateUpdateWritten", outcome)
    }

    if 1.0842 != updated.Rate {
        t.Errorf("cur-usd came back quoted at %v, wanted 1.0842", updated.Rate)
    }

    if quotedAt != updated.RateAsOf.UTC() {
        t.Errorf("cur-usd is stamped %s, wanted the instant the quote was taken at", updated.RateAsOf.UTC())
    }

    dispatched := dispatcher.names()
    if 1 != len(dispatched) || event.EventCurrencyUpdated != dispatched[0] {
        t.Errorf("the update dispatched %v, wanted one %s", dispatched, event.EventCurrencyUpdated)
    }

    stored, storedFound, storedErr := currencyService.FindById(exampleTestRuntime(), "cur-usd")
    if nil != storedErr || false == storedFound {
        t.Fatalf("reading the currency back failed: %v", storedErr)
    }

    if 1.0842 != stored.Rate {
        t.Errorf("the stored currency is quoted at %v, wanted 1.0842", stored.Rate)
    }
}

func TestCurrencyServiceUpdateRate_RefusesAQuoteThatIsNotAUsablePrice(t *testing.T) {
    for _, rate := range []float64{0, -1.0842, math.Inf(1), math.NaN(), math.MaxFloat64, 5e-324, 1e-7, 1e10} {
        currencyService, dispatcher, runtimeInstance := currencyServiceUnderTest(t)

        before, _, _ := currencyService.FindById(exampleTestRuntime(), "cur-usd")

        _, _, err := currencyService.UpdateRate(runtimeInstance, "cur-usd", entity.NewRateQuote(rate, currencyQuoteInstant, currencyQuoteInstant))
        if nil == err {
            t.Fatalf("a rate of %v was accepted", rate)
        }

        after, _, _ := currencyService.FindById(exampleTestRuntime(), "cur-usd")
        if before.Rate != after.Rate {
            t.Errorf("a refused rate of %v still moved the stored quote from %v to %v", rate, before.Rate, after.Rate)
        }

        if 0 != len(dispatcher.names()) {
            t.Errorf("a refused rate of %v dispatched %v", rate, dispatcher.names())
        }
    }
}

func TestCurrencyServiceUpdateRate_AnswersNotFoundForACurrencyTheCatalogueDoesNotCarry(t *testing.T) {
    currencyService, _, runtimeInstance := currencyServiceUnderTest(t)

    _, outcome, err := currencyService.UpdateRate(runtimeInstance, "cur-nope", entity.NewRateQuote(1.0842, currencyQuoteInstant, currencyQuoteInstant))
    if nil != err {
        t.Fatalf("updating a missing currency failed instead of reporting it missing: %v", err)
    }

    if RateUpdateAbsent != outcome {
        t.Errorf("a currency the catalogue does not carry was answered with outcome %d, wanted RateUpdateAbsent", outcome)
    }
}

func TestCurrencyServiceUpdateRate_KeepsTheNewerReadingOverAStaleQuote(t *testing.T) {
    currencyService, dispatcher, runtimeInstance := currencyServiceUnderTest(t)

    before, _, _ := currencyService.FindById(exampleTestRuntime(), "cur-usd")
    olderInstant := before.RateAsOf.Add(-time.Hour)

    _, outcome, err := currencyService.UpdateRate(runtimeInstance, "cur-usd", entity.NewRateQuote(9.99, olderInstant, olderInstant))
    if nil != err {
        t.Fatalf("a stale quote failed instead of being kept out: %v", err)
    }

    if RateUpdateStale != outcome {
        t.Fatalf("a stale quote was answered with outcome %d, wanted RateUpdateStale", outcome)
    }

    after, _, _ := currencyService.FindById(exampleTestRuntime(), "cur-usd")
    if before.Rate != after.Rate || false == before.RateAsOf.Equal(after.RateAsOf) {
        t.Errorf("a stale quote moved cur-usd from %v@%s to %v@%s", before.Rate, before.RateAsOf, after.Rate, after.RateAsOf)
    }

    if 0 != len(dispatcher.names()) {
        t.Errorf("a stale quote dispatched %v", dispatcher.names())
    }
}

func TestCurrencyServiceUpdateRate_AnswersUnchangedWithoutWritingAndDropsTheCachedCurrency(t *testing.T) {
    currencyService, dispatcher, runtimeInstance := currencyServiceUnderTest(t)

    quotedAt := currencyQuoteInstant.Add(time.Hour)
    if _, _, err := currencyService.UpdateRate(runtimeInstance, "cur-usd", entity.NewRateQuote(1.0842, quotedAt, quotedAt)); nil != err {
        t.Fatalf("the first update failed: %v", err)
    }

    stale := entity.NewCurrency("cur-usd", "USD", "US Dollar", 1.08, currencyQuoteInstant)
    if setErr := currencyService.cache.Set(exampleTestRuntime(), CacheKeyCurrencyById("cur-usd"), stale, melodybound.Of(time.Hour), melodycachecontract.SetOptions{}); nil != setErr {
        t.Fatalf("planting the stale by-id entry failed: %v", setErr)
    }
    if setErr := currencyService.cache.Set(exampleTestRuntime(), CacheKeyCurrencyList, []*entity.Currency{stale}, melodybound.Of(time.Hour), melodycachecontract.SetOptions{}); nil != setErr {
        t.Fatalf("planting the stale list failed: %v", setErr)
    }

    recordingRepository := &updateCountingCurrencyRepository{CurrencyRepository: currencyService.currencyRepository}
    currencyService.currencyRepository = recordingRepository

    cacheInstance := currencyService.cache.(*ttlRecordingCache)
    deletesBefore := cacheInstance.deleteCount()

    _, outcome, err := currencyService.UpdateRate(runtimeInstance, "cur-usd", entity.NewRateQuote(1.0842, quotedAt, quotedAt))
    if nil != err {
        t.Fatalf("the unchanged update failed: %v", err)
    }

    if RateUpdateUnchanged != outcome {
        t.Fatalf("an unchanged quote was answered with outcome %d, wanted RateUpdateUnchanged", outcome)
    }

    if 0 != recordingRepository.updates.Load() {
        t.Errorf("an unchanged quote issued %d UPDATE statements, wanted none", recordingRepository.updates.Load())
    }

    if 1 != len(dispatcher.names()) {
        t.Errorf("an unchanged quote dispatched %v beyond the first write's one event", dispatcher.names())
    }

    if 2 != cacheInstance.deleteCount()-deletesBefore {
        t.Errorf("an unchanged quote dropped %d cache entries, wanted the currency's two", cacheInstance.deleteCount()-deletesBefore)
    }

    dropped := cacheInstance.deletedKeyList()
    dropped = dropped[len(dropped)-2:]
    if CacheKeyCurrencyById("cur-usd") != dropped[0] || CacheKeyCurrencyList != dropped[1] {
        t.Errorf("an unchanged quote dropped %v, wanted the by-id entry of cur-usd and the list", dropped)
    }
}

func TestCurrencyServiceUpdateRate_KeepsACacheThatAlreadyServesTheQuote(t *testing.T) {
    currencyService, _, runtimeInstance := currencyServiceUnderTest(t)

    quotedAt := currencyQuoteInstant.Add(time.Hour)
    if _, _, err := currencyService.UpdateRate(runtimeInstance, "cur-usd", entity.NewRateQuote(1.0842, quotedAt, quotedAt)); nil != err {
        t.Fatalf("the first update failed: %v", err)
    }

    if _, _, err := currencyService.FindById(exampleTestRuntime(), "cur-usd"); nil != err {
        t.Fatalf("reading the currency back failed: %v", err)
    }
    if _, err := currencyService.List(exampleTestRuntime()); nil != err {
        t.Fatalf("reading the list back failed: %v", err)
    }

    cacheInstance := currencyService.cache.(*ttlRecordingCache)
    deletesBefore := cacheInstance.deleteCount()

    if _, outcome, err := currencyService.UpdateRate(runtimeInstance, "cur-usd", entity.NewRateQuote(1.0842, quotedAt, quotedAt)); nil != err || RateUpdateUnchanged != outcome {
        t.Fatalf("the unchanged update answered %d, %v; wanted RateUpdateUnchanged", outcome, err)
    }

    if dropped := cacheInstance.deleteCount() - deletesBefore; 0 != dropped {
        t.Errorf("an unchanged quote over a cache that serves it dropped %d entries, wanted none: %v", dropped, cacheInstance.deletedKeyList())
    }
}

func TestCurrencyServiceUpdateRate_DropsACachedEntryAtTheQuoteThatIsNotTheRow(t *testing.T) {
    currencyService, _, runtimeInstance := currencyServiceUnderTest(t)

    quotedAt := currencyQuoteInstant.Add(time.Hour)
    if _, _, err := currencyService.UpdateRate(runtimeInstance, "cur-usd", entity.NewRateQuote(1.0842, quotedAt, quotedAt)); nil != err {
        t.Fatalf("the first update failed: %v", err)
    }

    renamed := entity.NewCurrency("cur-usd", "USD", "Old Dollar Name", 1.0842, quotedAt)
    if setErr := currencyService.cache.Set(exampleTestRuntime(), CacheKeyCurrencyById("cur-usd"), renamed, melodybound.Of(time.Hour), melodycachecontract.SetOptions{}); nil != setErr {
        t.Fatalf("planting the by-id entry failed: %v", setErr)
    }
    if setErr := currencyService.cache.Set(exampleTestRuntime(), CacheKeyCurrencyList, []*entity.Currency{renamed}, melodybound.Of(time.Hour), melodycachecontract.SetOptions{}); nil != setErr {
        t.Fatalf("planting the list failed: %v", setErr)
    }

    if _, outcome, err := currencyService.UpdateRate(runtimeInstance, "cur-usd", entity.NewRateQuote(1.0842, quotedAt, quotedAt)); nil != err || RateUpdateUnchanged != outcome {
        t.Fatalf("the unchanged update answered %d, %v; wanted RateUpdateUnchanged", outcome, err)
    }

    served, _, _ := currencyService.FindById(exampleTestRuntime(), "cur-usd")
    if "US Dollar" != served.Name {
        t.Errorf("the heal kept an entry naming %q at the row's quote, wanted the row's %q", served.Name, "US Dollar")
    }
}

func TestCurrencyServiceUpdateRate_WritesAReQuoteOfTheHeldReadingMeasuredALittleEarlier(t *testing.T) {
    currencyService, _, runtimeInstance := currencyServiceUnderTest(t)

    stamped := currencyQuoteInstant.Add(time.Hour)
    onThisClock := stamped.Add(-4 * time.Minute)

    if _, _, err := currencyService.UpdateRate(runtimeInstance, "cur-usd", entity.NewRateQuote(1.2, onThisClock, stamped)); nil != err {
        t.Fatalf("the reading failed: %v", err)
    }

    updated, outcome, err := currencyService.UpdateRate(runtimeInstance, "cur-usd", entity.NewRateQuote(1.25, onThisClock.Add(-700*time.Millisecond), stamped))
    if nil != err || RateUpdateWritten != outcome || 1.25 != updated.Rate {
        t.Fatalf("the re-quote answered %d, %v, %v; wanted it written at 1.25", outcome, updated, err)
    }
}

func TestCurrencyServiceCreate_StampsTheQuoteWithTheInjectedClock(t *testing.T) {
    currencyService, _, runtimeInstance := currencyServiceUnderTest(t)

    created, err := currencyService.Create(runtimeInstance, "cur-gbp", "GBP", "Pound Sterling", 0.8412)
    if nil != err {
        t.Fatalf("the create failed: %v", err)
    }

    if currencyQuoteInstant != created.RateAsOf.UTC() {
        t.Errorf("the new currency is stamped %s, wanted the clock's instant", created.RateAsOf.UTC())
    }

    if 0.8412 != created.Rate {
        t.Errorf("the new currency is quoted at %v, wanted 0.8412", created.Rate)
    }
}

func TestCurrencyServiceCreate_RefusesAQuoteThatIsNotAUsablePrice(t *testing.T) {
    currencyService, _, runtimeInstance := currencyServiceUnderTest(t)

    for _, rate := range []float64{0, math.Inf(1), 1e308} {
        if _, err := currencyService.Create(runtimeInstance, "cur-gbp", "GBP", "Pound Sterling", rate); nil == err {
            t.Fatalf("a currency quoted at %v was created", rate)
        }
    }

    if _, found, _ := currencyService.FindById(exampleTestRuntime(), "cur-gbp"); true == found {
        t.Error("a refused create left the currency in the catalogue")
    }
}

type staleReadCurrencyRepository struct {
    repository.CurrencyRepository
    snapshot *entity.Currency
}

func (instance *staleReadCurrencyRepository) FindById(runtimeInstance melodycontainercontract.Runtime, id string) (*entity.Currency, bool, error) {
    if nil != instance.snapshot && instance.snapshot.Id == id {
        snapshot := instance.snapshot
        instance.snapshot = nil

        return snapshot, true, nil
    }

    return instance.CurrencyRepository.FindById(runtimeInstance, id)
}

func TestCurrencyServiceUpdateRate_RefusesAnOlderDocumentThatReadTheRowBeforeANewerOneWroteIt(t *testing.T) {
    currencyService, dispatcher, runtimeInstance := currencyServiceUnderTest(t)

    before, _, _ := currencyService.currencyRepository.FindById(exampleTestRuntime(), "cur-usd")
    stale := &staleReadCurrencyRepository{CurrencyRepository: currencyService.currencyRepository, snapshot: before}
    currencyService.currencyRepository = stale

    newer := currencyQuoteInstant.Add(2 * time.Hour)
    older := currencyQuoteInstant.Add(time.Hour)

    stale.snapshot = nil
    if _, outcome, err := currencyService.UpdateRate(runtimeInstance, "cur-usd", entity.NewRateQuote(1.2, newer, newer)); nil != err || RateUpdateWritten != outcome {
        t.Fatalf("the newer document was not written: %d, %v", outcome, err)
    }

    stale.snapshot = before
    _, outcome, err := currencyService.UpdateRate(runtimeInstance, "cur-usd", entity.NewRateQuote(1.1, older, older))
    if nil != err || RateUpdateStale != outcome {
        t.Fatalf("the older document answered %d, %v; wanted stale", outcome, err)
    }

    stored, _, _ := currencyService.currencyRepository.FindById(exampleTestRuntime(), "cur-usd")
    if 1.2 != stored.Rate || false == stored.RateAsOf.Equal(newer) {
        t.Fatalf("the older document landed over the newer one: %v at %v", stored.Rate, stored.RateAsOf)
    }

    if 1 != len(dispatcher.names()) {
        t.Fatalf("the refused older document dispatched an event: %v", dispatcher.names())
    }
}

func TestRefuseUnusableRate_CarriesANonFiniteRateAsText(t *testing.T) {
    for rate, spelled := range map[float64]string{math.Inf(1): "+Inf", math.Inf(-1): "-Inf"} {
        assertRefusalContextEncodes(t, refuseUnusableRate("cur-usd", rate), spelled)
    }

    assertRefusalContextEncodes(t, refuseUnusableRate("cur-usd", math.NaN()), "NaN")
}

func assertRefusalContextEncodes(t *testing.T, refusal error, spelled string) {
    t.Helper()

    logContext := melodyexception.LogContext(refusal, melodyexception.LogContextOptions{})
    if _, marshalErr := json.Marshal(logContext); nil != marshalErr {
        t.Fatalf("the refusal's context does not encode: %v", marshalErr)
    }

    if spelled != logContext["rate"] {
        t.Errorf("the refused rate travels as %#v, wanted %q", logContext["rate"], spelled)
    }
}

func TestCachedCurrencyIsRow_ComparesEveryFieldOfTheEntity(t *testing.T) {
    quotedAt := currencyQuoteInstant.Add(time.Hour)
    row := entity.NewQuotedCurrency("cur-usd", "USD", "US Dollar", entity.NewRateQuote(1.0842, quotedAt, quotedAt.Add(time.Minute)))

    if false == cachedCurrencyIsRow(row, row) || false == cachedListCarriesRow([]*entity.Currency{row}, row) {
        t.Fatal("the row itself did not read as the row")
    }

    rowType := reflect.TypeOf(*row)
    for fieldIndex := 0; fieldIndex < rowType.NumField(); fieldIndex++ {
        changed := *row
        field := reflect.ValueOf(&changed).Elem().Field(fieldIndex)

        switch value := field.Interface().(type) {
        case string:
            field.SetString(value + "-changed")
        case float64:
            field.SetFloat(value + 1)
        case time.Time:
            field.Set(reflect.ValueOf(value.Add(time.Second)))
        default:
            t.Fatalf("the entity carries %s of type %s, which this pin does not know how to change: teach it, and have the heal compare it", rowType.Field(fieldIndex).Name, field.Type())
        }

        if true == cachedCurrencyIsRow(&changed, row) {
            t.Errorf("an entry whose %s differs from the row read as the row", rowType.Field(fieldIndex).Name)
        }

        if true == cachedListCarriesRow([]*entity.Currency{&changed}, row) {
            t.Errorf("a list whose entry's %s differs from the row read as carrying the row", rowType.Field(fieldIndex).Name)
        }
    }
}

type quoteBeforeRenameRepository struct {
    repository.CurrencyRepository
    quote entity.RateQuote
}

func (instance *quoteBeforeRenameRepository) Update(runtimeInstance melodycontainercontract.Runtime, currency *entity.Currency) (bool, error) {
    if _, quoteErr := instance.CurrencyRepository.UpdateQuote(runtimeInstance, currency.Id, instance.quote); nil != quoteErr {
        return false, quoteErr
    }

    return instance.CurrencyRepository.Update(runtimeInstance, currency)
}

func TestCurrencyServiceUpdate_AnswersAndPublishesTheRowAsWrittenAfterAConcurrentQuote(t *testing.T) {
    currencyService, dispatcher, runtimeInstance := currencyServiceUnderTest(t)

    later := currencyQuoteInstant.Add(time.Hour)
    currencyService.currencyRepository = &quoteBeforeRenameRepository{
        CurrencyRepository: currencyService.currencyRepository,
        quote:              entity.NewRateQuote(9.9, later, later),
    }

    var published *entity.Currency
    dispatcher.dispatcher.AddListener(
        event.EventCurrencyUpdated,
        func(listenerRuntime melodycontainercontract.Runtime, eventValue melodyeventcontract.Event) error {
            if updatedEvent, isUpdated := eventValue.Payload().(*event.CurrencyUpdatedEvent); true == isUpdated {
                published = updatedEvent.Currency()
            }

            return nil
        },
        melodyeventcontract.ListenerConfig{},
    )

    renamed, found, err := currencyService.Update(runtimeInstance, "cur-usd", "USD", "Dollar")
    if nil != err || false == found {
        t.Fatalf("the rename answered %v, %v", found, err)
    }

    if "Dollar" != renamed.Name || 9.9 != renamed.Rate || false == renamed.RateAsOf.Equal(later) {
        t.Fatalf("expected the renamed row at the refresh's quote, got %s at %v, %s", renamed.Name, renamed.Rate, renamed.RateAsOf)
    }

    if nil == published || "Dollar" != published.Name || 9.9 != published.Rate {
        t.Fatalf("expected the published currency to be the row as written, got %+v", published)
    }
}

type rereadRefusingCurrencyRepository struct {
    repository.CurrencyRepository
    reads int
}

func (instance *rereadRefusingCurrencyRepository) FindById(runtimeInstance melodycontainercontract.Runtime, id string) (*entity.Currency, bool, error) {
    instance.reads++
    if 1 < instance.reads {
        return nil, false, errors.New("the read-back could not complete")
    }

    return instance.CurrencyRepository.FindById(runtimeInstance, id)
}

func TestCurrencyServiceUpdate_AFailedReadBackAfterTheWriteAnswersTheRenameAndDispatchesTheEvent(t *testing.T) {
    _, dispatcher, runtimeInstance := currencyServiceUnderTest(t)

    currencyRepository, repositoryErr := repository.NewCurrencyRepository(persistence.NewCatalogStorage(nil), &persistence.CatalogSchema{})
    if nil != repositoryErr {
        t.Fatalf("building the repository failed: %v", repositoryErr)
    }

    refusing := &rereadRefusingCurrencyRepository{CurrencyRepository: currencyRepository}
    currencyService := NewCurrencyService(refusing, newInMemoryProductRepositoryForTest(t), newTtlRecordingCache(), dispatcher.dispatcher, &frozenClock{instant: currencyQuoteInstant})

    renamed, found, updateErr := currencyService.Update(runtimeInstance, "cur-usd", "USD", "US dollar renamed")
    if nil != updateErr || false == found || nil == renamed || "US dollar renamed" != renamed.Name {
        t.Fatalf("expected the stored rename answered past the failed read-back, got %+v, found %v and %v", renamed, found, updateErr)
    }

    if 1 != len(dispatcher.names()) || event.EventCurrencyUpdated != dispatcher.names()[0] {
        t.Fatalf("expected the update event dispatched once despite the failed read-back, got %v", dispatcher.names())
    }
}

type paddingCurrencyRepository struct {
    repository.CurrencyRepository
}

func (instance *paddingCurrencyRepository) FindById(runtimeInstance melodycontainercontract.Runtime, id string) (*entity.Currency, bool, error) {
    return instance.CurrencyRepository.FindById(runtimeInstance, strings.TrimRight(id, " "))
}

func TestCurrencyService_FindByIdAnswersAPaddedIdentifierAsAbsentAndCachesNothingUnderIt(t *testing.T) {
    currencyRepository, currencyErr := repository.NewCurrencyRepository(persistence.NewCatalogStorage(nil), &persistence.CatalogSchema{})
    if nil != currencyErr {
        t.Fatalf("build the currency repository: %v", currencyErr)
    }

    cacheInstance := newTtlRecordingCache()
    currencyService := NewCurrencyService(&paddingCurrencyRepository{CurrencyRepository: currencyRepository}, nil, cacheInstance, nil, &frozenClock{instant: currencyQuoteInstant})

    assertPaddedIdentifierAnsweredAbsent(t, cacheInstance, CacheKeyCurrencyById, func(id string) (bool, error) {
        _, found, findErr := currencyService.FindById(exampleTestRuntime(), id)

        return found, findErr
    }, "cur-eur")
}

type gatedCurrencyRepository struct {
    repository.CurrencyRepository
    entered chan struct{}
    release chan struct{}
}

func (instance *gatedCurrencyRepository) DeleteById(runtimeInstance melodycontainercontract.Runtime, id string) (bool, error) {
    close(instance.entered)
    <-instance.release

    return instance.CurrencyRepository.DeleteById(runtimeInstance, id)
}

func TestCurrencyService_AProductWriteCannotPassItsCheckWhileTheCurrencyIsDeleted(t *testing.T) {
    _, dispatcher, runtimeInstance := currencyServiceUnderTest(t)

    storage := persistence.NewCatalogStorage(nil)

    currencyRepository, currencyErr := repository.NewCurrencyRepository(storage, &persistence.CatalogSchema{})
    if nil != currencyErr {
        t.Fatalf("build the currency repository: %v", currencyErr)
    }

    if createErr := currencyRepository.Create(exampleTestRuntime(), entity.NewCurrency("cur-gbp", "GBP", "Pound Sterling", 0.85, currencyQuoteInstant)); nil != createErr {
        t.Fatalf("create the unused currency: %v", createErr)
    }

    categoryRepository, categoryErr := repository.NewCategoryRepository(storage, &persistence.CatalogSchema{})
    if nil != categoryErr {
        t.Fatalf("build the category repository: %v", categoryErr)
    }

    clockInstance := &frozenClock{instant: currencyQuoteInstant}
    productRepository := newInMemoryProductRepositoryForTest(t)
    gated := &gatedCurrencyRepository{CurrencyRepository: currencyRepository, entered: make(chan struct{}), release: make(chan struct{})}
    currencyService := NewCurrencyService(gated, productRepository, newTtlRecordingCache(), dispatcher.dispatcher, clockInstance)
    productService := NewProductService(productRepository, NewCategoryService(categoryRepository, productRepository, newTtlRecordingCache(), dispatcher.dispatcher), currencyService, newTtlRecordingCache(), newTtlRecordingCache(), dispatcher.dispatcher, clockInstance, time.Hour)

    deleteDone := make(chan error, 1)
    go func() {
        _, deleteErr := currencyService.DeleteById(runtimeInstance, "cur-gbp")
        deleteDone <- deleteErr
    }()

    <-gated.entered

    createDone := make(chan error, 1)
    go func() {
        _, createErr := productService.Create(runtimeInstance, "prod-race", "Race", "d", "cat-1", 1, "cur-gbp", 1)
        createDone <- createErr
    }()

    select {
    case <-createDone:
        t.Fatalf("the product write completed while the currency's delete held its check open")
    case <-time.After(200 * time.Millisecond):
    }

    close(gated.release)

    if deleteErr := <-deleteDone; nil != deleteErr {
        t.Fatalf("the delete failed: %v", deleteErr)
    }

    if createErr := <-createDone; false == errors.Is(createErr, repository.ErrUnknownCurrency) {
        t.Fatalf("expected the write refused for the deleted currency, got %v", createErr)
    }

    if _, found, _ := productRepository.FindById(exampleTestRuntime(), "prod-race"); true == found {
        t.Fatalf("a product was stored priced in the deleted currency")
    }
}

func TestCurrencyService_AnswersTheCommittedRowWhenADispatchFails(t *testing.T) {
    catalogue := newCatalogueUnderTest(t, true)
    catalogue.prime(t, CacheKeyCurrencyList, CacheKeyCurrencyById("cur-committed"))

    currency, createErr := catalogue.currency.Create(catalogue.runtime, "cur-committed", "XCM", "Probe", 1.5)
    if nil != createErr || nil == currency {
        t.Fatalf("expected the created currency answered, got %+v, %v", currency, createErr)
    }
    catalogue.assertCommittedDispatchFailure(t, event.EventCurrencyCreated, "cur-committed", CacheKeyCurrencyList, CacheKeyCurrencyById("cur-committed"))

    catalogue.logger.records = nil
    catalogue.prime(t, CacheKeyCurrencyList, CacheKeyCurrencyById("cur-committed"))
    updated, found, updateErr := catalogue.currency.Update(catalogue.runtime, "cur-committed", "XCM", "Renamed")
    if nil != updateErr || false == found || nil == updated {
        t.Fatalf("expected the updated currency answered, got %+v, %t, %v", updated, found, updateErr)
    }
    catalogue.assertCommittedDispatchFailure(t, event.EventCurrencyUpdated, "cur-committed", CacheKeyCurrencyList, CacheKeyCurrencyById("cur-committed"))

    catalogue.logger.records = nil
    catalogue.prime(t, CacheKeyCurrencyList, CacheKeyCurrencyById("cur-committed"))
    deleted, deleteErr := catalogue.currency.DeleteById(catalogue.runtime, "cur-committed")
    if nil != deleteErr || false == deleted {
        t.Fatalf("expected the delete answered, got %t, %v", deleted, deleteErr)
    }
    catalogue.assertCommittedDispatchFailure(t, event.EventCurrencyDeleted, "cur-committed", CacheKeyCurrencyList, CacheKeyCurrencyById("cur-committed"))
}

type slowCurrencyRepository struct {
    repository.CurrencyRepository
}

func (instance *slowCurrencyRepository) All(runtimeInstance melodycontainercontract.Runtime) ([]*entity.Currency, error) {
    ctx := runtimeInstance.Context()

    return nil, waitForTheCallerContext(ctx)
}

func (instance *slowCurrencyRepository) FindById(runtimeInstance melodycontainercontract.Runtime, id string) (*entity.Currency, bool, error) {
    ctx := runtimeInstance.Context()

    return nil, false, waitForTheCallerContext(ctx)
}

func TestCurrencyService_TheReadDoorsEndOnTheCallersContext(t *testing.T) {
    currencyService := NewCurrencyService(&slowCurrencyRepository{}, nil, newTtlRecordingCache(), nil, melodyclock.NewSystemClock())

    assertACanceledContextEndsTheRead(t, "List", func(ctx context.Context) error {
        _, listErr := currencyService.List(exampleTestRuntimeUnder(ctx))

        return listErr
    })
    assertACanceledContextEndsTheRead(t, "FindById", func(ctx context.Context) error {
        _, _, findErr := currencyService.FindById(exampleTestRuntimeUnder(ctx), "cur-usd")

        return findErr
    })
}

func TestCurrencyService_RefusesToDeleteAPaddedIdentifierOfACurrencyAProductIsPricedIn(t *testing.T) {
    currencyService, _, runtimeInstance := currencyServiceUnderTest(t)

    if deleted, deleteErr := currencyService.DeleteById(runtimeInstance, " cur-ron "); true == deleted || false == errors.Is(deleteErr, repository.ErrCurrencyInUse) {
        t.Fatalf("the delete of a padded priced currency answered deleted=%v err=%v", deleted, deleteErr)
    }

    if _, found, _ := currencyService.currencyRepository.FindById(exampleTestRuntime(), "cur-ron"); false == found {
        t.Fatalf("a refused delete removed the currency")
    }
}

type actorRecordingCurrencyRepository struct {
    repository.CurrencyRepository
    actorList []string
}

func (instance *actorRecordingCurrencyRepository) Create(runtimeInstance melodycontainercontract.Runtime, currency *entity.Currency) error {
    instance.actorList = append(instance.actorList, persistence.ActorFromContext(runtimeInstance.Context()))

    return instance.CurrencyRepository.Create(runtimeInstance, currency)
}

func (instance *actorRecordingCurrencyRepository) Update(runtimeInstance melodycontainercontract.Runtime, currency *entity.Currency) (bool, error) {
    instance.actorList = append(instance.actorList, persistence.ActorFromContext(runtimeInstance.Context()))

    return instance.CurrencyRepository.Update(runtimeInstance, currency)
}

func (instance *actorRecordingCurrencyRepository) UpdateQuote(runtimeInstance melodycontainercontract.Runtime, id string, quote entity.RateQuote) (bool, error) {
    instance.actorList = append(instance.actorList, persistence.ActorFromContext(runtimeInstance.Context()))

    return instance.CurrencyRepository.UpdateQuote(runtimeInstance, id, quote)
}

func (instance *actorRecordingCurrencyRepository) DeleteById(runtimeInstance melodycontainercontract.Runtime, id string) (bool, error) {
    instance.actorList = append(instance.actorList, persistence.ActorFromContext(runtimeInstance.Context()))

    return instance.CurrencyRepository.DeleteById(runtimeInstance, id)
}

func TestCurrencyService_WritesUnderTheWriteContext(t *testing.T) {
    currencyRepository, currencyErr := repository.NewCurrencyRepository(persistence.NewCatalogStorage(nil), &persistence.CatalogSchema{})
    if nil != currencyErr {
        t.Fatalf("build the currency repository: %v", currencyErr)
    }

    recording := &actorRecordingCurrencyRepository{CurrencyRepository: currencyRepository}

    containerInstance := melodycontainer.NewContainer(melodycontainer.ContainerConfig{})
    t.Cleanup(func() { _ = containerInstance.CloseWithContext(context.Background()) })
    melodycontainer.MustRegister(
        containerInstance,
        melodylogging.ServiceLogger,
        func(resolver melodycontainercontract.Resolver) (melodyloggingcontract.Logger, error) {
            return melodylogging.NewNopLogger(), nil
        },
        melodycontainer.RegisterOptions{},
    )

    runtimeInstance := melodyruntime.NewRequest(context.Background(), containerInstance.NewScope())
    melodysecurity.SecurityContextSetOnRuntime(
        runtimeInstance,
        melodysecurity.NewSecurityContext(
            melodysecurity.NewCompiledFirewall(melodysecurity.CompiledFirewallConfig{TokenSource: melodysecurity.NewResolverTokenSource(func(melodycontainercontract.Runtime, melodyhttpcontract.Request) (melodysecuritycontract.Token, error) { return melodysecurity.NewAnonymousToken(), nil }, melodysecurity.ResolverTokenSourceConfig{}), Name: "main", Matcher: melodysecurity.NewPathPrefixMatcher("/"), MatcherDescription: "prefix /"}),
            melodysecurity.NewAuthenticatedToken("editor-7", []string{entity.RoleEditor}, nil),
        ),
    )

    clockInstance := &frozenClock{instant: currencyQuoteInstant}
    currencyService := NewCurrencyService(recording, newInMemoryProductRepositoryForTest(t), newTtlRecordingCache(), melodyevent.NewEventDispatcher(melodyevent.EventDispatcherConfig{Clock: melodyclock.NewSystemClock()}), clockInstance)

    if _, createErr := currencyService.Create(runtimeInstance, "cur-actor", "ACT", "Actor", 2); nil != createErr {
        t.Fatalf("create: %v", createErr)
    }
    if _, _, updateErr := currencyService.Update(runtimeInstance, "cur-actor", "ACR", "Renamed"); nil != updateErr {
        t.Fatalf("update: %v", updateErr)
    }
    if _, _, rateErr := currencyService.UpdateRate(runtimeInstance, "cur-actor", entity.NewRateQuote(2.5, currencyQuoteInstant.Add(time.Hour), currencyQuoteInstant.Add(time.Hour))); nil != rateErr {
        t.Fatalf("update rate: %v", rateErr)
    }
    if _, deleteErr := currencyService.DeleteById(runtimeInstance, "cur-actor"); nil != deleteErr {
        t.Fatalf("delete: %v", deleteErr)
    }

    if 4 != len(recording.actorList) {
        t.Fatalf("expected the four writes recorded, got %v", recording.actorList)
    }

    for index, actor := range recording.actorList {
        if "editor-7" != actor {
            t.Fatalf("expected write %d under the signed-in actor, got %q", index, actor)
        }
    }
}
