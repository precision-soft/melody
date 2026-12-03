package subscriber

import (
    "context"
    "github.com/precision-soft/melody/v4/.example/event"
    "github.com/precision-soft/melody/v4/.example/repository"
    "github.com/precision-soft/melody/v4/.example/service"
    melodycache "github.com/precision-soft/melody/v4/cache"
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
    melodyruntime "github.com/precision-soft/melody/v4/container/runtime"
    melodyevent "github.com/precision-soft/melody/v4/event"
    melodyeventcontract "github.com/precision-soft/melody/v4/event/contract"
    melodylogging "github.com/precision-soft/melody/v4/logging"
    melodyloggingcontract "github.com/precision-soft/melody/v4/logging/contract"
)

type UserEventSubscriber struct{}

func NewUserEventSubscriber() *UserEventSubscriber {
    return &UserEventSubscriber{}
}

/* userUsernameCacheKey answers the cache key a username is served under, empty for a username that folds to nothing, which every caller skips. The fold lives in the key constructor, so no listener can drift from the write door. */
func userUsernameCacheKey(username string) string {
    if "" == repository.NormalizedUsername(username) {
        return ""
    }

    return service.CacheKeyUserByUsername(username)
}

func (instance *UserEventSubscriber) SubscribedEvents() map[string][]melodyeventcontract.SubscribedEvent {
    return map[string][]melodyeventcontract.SubscribedEvent{
        event.EventUserCreated: {
            melodyevent.NewSubscribedEvent(instance.onUserCreated(), melodyeventcontract.ListenerConfig{}),
        },
        event.EventUserUpdated: {
            melodyevent.NewSubscribedEvent(instance.onUserUpdated(), melodyeventcontract.ListenerConfig{}),
        },
        event.EventUserDeleted: {
            melodyevent.NewSubscribedEvent(instance.onUserDeleted(), melodyeventcontract.ListenerConfig{Tags: []string{event.ListenerTagUserDeletedCache}}),
        },
    }
}

/* the user service drops these keys itself before it dispatches, so a listener that fails cannot leave them standing; the deletes below are a second, free pass */
func (instance *UserEventSubscriber) onUserCreated() melodyeventcontract.EventListener {
    return func(runtimeInstance melodycontainercontract.Runtime, eventValue melodyeventcontract.Event) error {
        payloadValue := eventValue.Payload()
        payloadInstance, ok := payloadValue.(*event.UserCreatedEvent)
        if false == ok {
            return nil
        }
        if nil == payloadInstance {
            return nil
        }

        detachedCache, bindErr := melodycache.FromRuntime(melodyruntime.WithContext(runtimeInstance, context.WithoutCancel(runtimeInstance.Context())))
        if nil != bindErr {
            return bindErr
        }

        byIdDeleteErr := detachedCache.Delete(service.CacheKeyUserById(payloadInstance.User().Id))
        if nil != byIdDeleteErr {
            return byIdDeleteErr
        }

        usernameCacheKey := userUsernameCacheKey(payloadInstance.User().Username)
        if "" != usernameCacheKey {
            byUsernameDeleteErr := detachedCache.Delete(usernameCacheKey)
            if nil != byUsernameDeleteErr {
                return byUsernameDeleteErr
            }
        }

        listDeleteErr := detachedCache.Delete(service.CacheKeyUserList)
        if nil != listDeleteErr {
            return listDeleteErr
        }

        return recordCatalogChange(
            runtimeInstance,
            UserDirectoryNotificationTopic,
            repository.CatalogJournalActionCreated,
            service.CatalogJournalSubjectUser,
            payloadInstance.User().Id,
        )
    }
}

func (instance *UserEventSubscriber) onUserUpdated() melodyeventcontract.EventListener {
    return func(runtimeInstance melodycontainercontract.Runtime, eventValue melodyeventcontract.Event) error {
        payloadValue := eventValue.Payload()
        payloadInstance, ok := payloadValue.(*event.UserUpdatedEvent)
        if false == ok {
            return nil
        }
        if nil == payloadInstance {
            return nil
        }

        detachedCache, bindErr := melodycache.FromRuntime(melodyruntime.WithContext(runtimeInstance, context.WithoutCancel(runtimeInstance.Context())))
        if nil != bindErr {
            return bindErr
        }

        byIdDeleteErr := detachedCache.Delete(service.CacheKeyUserById(payloadInstance.User().Id))
        if nil != byIdDeleteErr {
            return byIdDeleteErr
        }

        usernameCacheKey := userUsernameCacheKey(payloadInstance.User().Username)
        if "" != usernameCacheKey {
            byUsernameDeleteErr := detachedCache.Delete(usernameCacheKey)
            if nil != byUsernameDeleteErr {
                return byUsernameDeleteErr
            }
        }

        /* a rename leaves the by-username entry keyed on the spelling before the rename, so it is cleared under that name too: otherwise the pre-rename credentials would keep authenticating and that name could not be registered again */
        previousUsernameCacheKey := userUsernameCacheKey(payloadInstance.PreviousUsername())
        if "" != previousUsernameCacheKey && previousUsernameCacheKey != usernameCacheKey {
            previousUsernameDeleteErr := detachedCache.Delete(previousUsernameCacheKey)
            if nil != previousUsernameDeleteErr {
                return previousUsernameDeleteErr
            }
        }

        listDeleteErr := detachedCache.Delete(service.CacheKeyUserList)
        if nil != listDeleteErr {
            return listDeleteErr
        }

        return recordCatalogChange(
            runtimeInstance,
            UserDirectoryNotificationTopic,
            repository.CatalogJournalActionUpdated,
            service.CatalogJournalSubjectUser,
            payloadInstance.User().Id,
        )
    }
}

func (instance *UserEventSubscriber) onUserDeleted() melodyeventcontract.EventListener {
    return func(runtimeInstance melodycontainercontract.Runtime, eventValue melodyeventcontract.Event) error {
        payloadValue := eventValue.Payload()
        payloadInstance, ok := payloadValue.(*event.UserDeletedEvent)
        if false == ok {
            return nil
        }
        if nil == payloadInstance {
            return nil
        }

        detachedCache, bindErr := melodycache.FromRuntime(melodyruntime.WithContext(runtimeInstance, context.WithoutCancel(runtimeInstance.Context())))
        if nil != bindErr {
            return bindErr
        }

        byIdDeleteErr := detachedCache.Delete(service.CacheKeyUserById(payloadInstance.UserId()))
        if nil != byIdDeleteErr {
            return byIdDeleteErr
        }

        usernameCacheKey := userUsernameCacheKey(payloadInstance.Username())
        if "" != usernameCacheKey {
            byUsernameDeleteErr := detachedCache.Delete(usernameCacheKey)
            if nil != byUsernameDeleteErr {
                return byUsernameDeleteErr
            }
        }

        listDeleteErr := detachedCache.Delete(service.CacheKeyUserList)
        if nil != listDeleteErr {
            return listDeleteErr
        }

        /* the deletion declares the cache tag this listener carries, so it runs behind a failed release too, and the record says so */
        if nil != eventValue.PriorFailure() {
            melodylogging.LoggerMustFromRuntime(runtimeInstance).Info(
                "the deleted account's cache keys were dropped after a failed release",
                melodyloggingcontract.Context{
                    "userId":       payloadInstance.UserId(),
                    "afterFailure": true,
                },
            )
        }

        return recordCatalogChange(
            runtimeInstance,
            UserDirectoryNotificationTopic,
            repository.CatalogJournalActionDeleted,
            service.CatalogJournalSubjectUser,
            payloadInstance.UserId(),
        )
    }
}

var _ melodyeventcontract.EventSubscriber = (*UserEventSubscriber)(nil)
