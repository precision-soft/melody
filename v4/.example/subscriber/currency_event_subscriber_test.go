package subscriber

import (
    "context"
    "testing"
    "time"

    "github.com/precision-soft/melody/v4/.example/entity"
    "github.com/precision-soft/melody/v4/.example/event"
    "github.com/precision-soft/melody/v4/.example/service"
    melodybound "github.com/precision-soft/melody/v4/bound"
    melodycachecontract "github.com/precision-soft/melody/v4/cache/contract"
    melodyclock "github.com/precision-soft/melody/v4/clock"
    melodyruntime "github.com/precision-soft/melody/v4/container/runtime"
    melodyevent "github.com/precision-soft/melody/v4/event"
)

func TestCurrencyEventSubscriber_EveryListenerDropsItsEntriesUnderACanceledEvent(t *testing.T) {
    currencyInstance := entity.NewCurrency("currency-7", "EUR", "Euro", 1, time.Unix(0, 0))
    eventList := map[string]any{
        event.EventCurrencyCreated: event.NewCurrencyCreatedEvent(currencyInstance),
        event.EventCurrencyUpdated: event.NewCurrencyUpdatedEvent(currencyInstance),
        event.EventCurrencyDeleted: event.NewCurrencyDeletedEvent(currencyInstance.Id),
    }

    for eventName, payload := range eventList {
        cacheInstance, runtimeInstance := userUpdateUnderTest(t)

        keyList := []string{service.CacheKeyCurrencyById(currencyInstance.Id), service.CacheKeyCurrencyList}
        for _, key := range keyList {
            if setErr := cacheInstance.Set(exampleTestRuntime(), key, "stale", melodybound.UnlimitedDuration(), melodycachecontract.SetOptions{}); nil != setErr {
                t.Fatalf("prime %s: %v", key, setErr)
            }
        }

        canceledContext, cancel := context.WithCancel(context.Background())
        cancel()

        listener := NewCurrencyEventSubscriber().SubscribedEvents()[eventName][0].Listener()
        _ = listener(melodyruntime.WithContext(runtimeInstance, canceledContext), melodyevent.NewEvent(eventName, payload, melodyclock.NewSystemClock().Now()))

        for _, key := range keyList {
            if held, _ := cacheInstance.Has(exampleTestRuntime(), key); true == held {
                t.Fatalf("%s: expected %s dropped under the canceled event", eventName, key)
            }
        }
    }
}

func TestCurrencyEventSubscriber_DropsItsEntriesFromTheCurrencyNamespaceAlone(t *testing.T) {
    fixture := namespacedUnderTest(t)
    fixture.plant(t, service.CacheKeyCurrencyList)

    listener := NewCurrencyEventSubscriber().SubscribedEvents()[event.EventCurrencyDeleted][0].Listener()
    _ = listener(fixture.runtimeInstance, melodyevent.NewEvent(event.EventCurrencyDeleted, event.NewCurrencyDeletedEvent("currency-7"), melodyclock.NewSystemClock().Now()))

    if held := fixture.heldBy(service.CacheKeyCurrencyList); true == held["currency"] || false == held["catalogue"] || false == held["application"] {
        t.Fatalf("expected the currency list dropped from the currency namespace alone, held: %v", held)
    }
}
