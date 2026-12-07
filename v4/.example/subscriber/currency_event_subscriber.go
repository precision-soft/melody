package subscriber

import (
    "context"

    examplecache "github.com/precision-soft/melody/v4/.example/cache"
    "github.com/precision-soft/melody/v4/.example/event"
    "github.com/precision-soft/melody/v4/.example/repository"
    "github.com/precision-soft/melody/v4/.example/service"
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
    melodyruntime "github.com/precision-soft/melody/v4/container/runtime"
    melodyevent "github.com/precision-soft/melody/v4/event"
    melodyeventcontract "github.com/precision-soft/melody/v4/event/contract"
)

type CurrencyEventSubscriber struct{}

func NewCurrencyEventSubscriber() *CurrencyEventSubscriber {
    return &CurrencyEventSubscriber{}
}

func (instance *CurrencyEventSubscriber) SubscribedEvents() map[string][]melodyeventcontract.SubscribedEvent {
    return map[string][]melodyeventcontract.SubscribedEvent{
        event.EventCurrencyCreated: {
            melodyevent.NewSubscribedEvent(instance.onCurrencyCreated(), melodyeventcontract.ListenerConfig{}),
        },
        event.EventCurrencyUpdated: {
            melodyevent.NewSubscribedEvent(instance.onCurrencyUpdated(), melodyeventcontract.ListenerConfig{}),
        },
        event.EventCurrencyDeleted: {
            melodyevent.NewSubscribedEvent(instance.onCurrencyDeleted(), melodyeventcontract.ListenerConfig{}),
        },
    }
}

func (instance *CurrencyEventSubscriber) onCurrencyCreated() melodyeventcontract.EventListener {
    return func(runtimeInstance melodycontainercontract.Runtime, eventValue melodyeventcontract.Event) error {
        payloadValue := eventValue.Payload()
        payloadInstance, ok := payloadValue.(*event.CurrencyCreatedEvent)
        if false == ok {
            return nil
        }
        if nil == payloadInstance {
            return nil
        }

        detachedCache, bindErr := examplecache.CurrencyFromRuntime(melodyruntime.WithContext(runtimeInstance, context.WithoutCancel(runtimeInstance.Context())))
        if nil != bindErr {
            return bindErr
        }

        byIdDeleteErr := detachedCache.Delete(service.CacheKeyCurrencyById(payloadInstance.Currency().Id))
        if nil != byIdDeleteErr {
            return byIdDeleteErr
        }

        listDeleteErr := detachedCache.Delete(service.CacheKeyCurrencyList)
        if nil != listDeleteErr {
            return listDeleteErr
        }

        return recordCatalogChange(
            runtimeInstance,
            CatalogNotificationTopic,
            repository.CatalogJournalActionCreated,
            service.CatalogJournalSubjectCurrency,
            payloadInstance.Currency().Id,
        )
    }
}

func (instance *CurrencyEventSubscriber) onCurrencyUpdated() melodyeventcontract.EventListener {
    return func(runtimeInstance melodycontainercontract.Runtime, eventValue melodyeventcontract.Event) error {
        payloadValue := eventValue.Payload()
        payloadInstance, ok := payloadValue.(*event.CurrencyUpdatedEvent)
        if false == ok {
            return nil
        }
        if nil == payloadInstance {
            return nil
        }

        detachedCache, bindErr := examplecache.CurrencyFromRuntime(melodyruntime.WithContext(runtimeInstance, context.WithoutCancel(runtimeInstance.Context())))
        if nil != bindErr {
            return bindErr
        }

        byIdDeleteErr := detachedCache.Delete(service.CacheKeyCurrencyById(payloadInstance.Currency().Id))
        if nil != byIdDeleteErr {
            return byIdDeleteErr
        }

        listDeleteErr := detachedCache.Delete(service.CacheKeyCurrencyList)
        if nil != listDeleteErr {
            return listDeleteErr
        }

        return recordCatalogChange(
            runtimeInstance,
            CatalogNotificationTopic,
            repository.CatalogJournalActionUpdated,
            service.CatalogJournalSubjectCurrency,
            payloadInstance.Currency().Id,
        )
    }
}

func (instance *CurrencyEventSubscriber) onCurrencyDeleted() melodyeventcontract.EventListener {
    return func(runtimeInstance melodycontainercontract.Runtime, eventValue melodyeventcontract.Event) error {
        payloadValue := eventValue.Payload()
        payloadInstance, ok := payloadValue.(*event.CurrencyDeletedEvent)
        if false == ok {
            return nil
        }
        if nil == payloadInstance {
            return nil
        }

        detachedCache, bindErr := examplecache.CurrencyFromRuntime(melodyruntime.WithContext(runtimeInstance, context.WithoutCancel(runtimeInstance.Context())))
        if nil != bindErr {
            return bindErr
        }

        byIdDeleteErr := detachedCache.Delete(service.CacheKeyCurrencyById(payloadInstance.CurrencyId()))
        if nil != byIdDeleteErr {
            return byIdDeleteErr
        }

        listDeleteErr := detachedCache.Delete(service.CacheKeyCurrencyList)
        if nil != listDeleteErr {
            return listDeleteErr
        }

        return recordCatalogChange(
            runtimeInstance,
            CatalogNotificationTopic,
            repository.CatalogJournalActionDeleted,
            service.CatalogJournalSubjectCurrency,
            payloadInstance.CurrencyId(),
        )
    }
}

var _ melodyeventcontract.EventSubscriber = (*CurrencyEventSubscriber)(nil)
