package service

import (
    "context"
    "errors"

    examplejournal "github.com/precision-soft/melody/v4/.example/journal"
    examplesecurity "github.com/precision-soft/melody/v4/.example/security"
    melodycache "github.com/precision-soft/melody/v4/cache"
    melodycachecontract "github.com/precision-soft/melody/v4/cache/contract"
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
    melodyruntime "github.com/precision-soft/melody/v4/container/runtime"
    melodyeventcontract "github.com/precision-soft/melody/v4/event/contract"
    melodyexception "github.com/precision-soft/melody/v4/exception"
    melodyexceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
    melodylogging "github.com/precision-soft/melody/v4/logging"
)

/* detachedRuntime is the runtime a cache entry is dropped under once its write committed: the context's values kept and its cancellation not, so a caller that gives up after the write leaves no stale entry */
func detachedRuntime(runtimeInstance melodycontainercontract.Runtime, ctx context.Context) melodycontainercontract.Runtime {
    return melodyruntime.WithContext(runtimeInstance, context.WithoutCancel(ctx))
}

/* dispatchCommitted dispatches the event of a catalogue write that has committed, and a failure refuses nothing: the caller is answered with the row the write stored, where a refusal told it nothing was written. The dispatcher stops at its first failing listener, so the cache invalidation may not have run; the entries the write changed are dropped here, best effort, and the failure, a failed drop joined to it, is filed at error with the event and the entity. */
func dispatchCommitted(
    runtimeInstance melodycontainercontract.Runtime,
    eventDispatcher melodyeventcontract.EventDispatcher,
    cacheInstance melodycachecontract.Cache,
    eventName string,
    payload any,
    entityId string,
    cacheKeyList ...string,
) {
    dispatchCommittedAcross(runtimeInstance, eventDispatcher, eventName, payload, entityId, committedCacheKeys{cache: cacheInstance, keys: cacheKeyList})
}

type committedCacheKeys struct {
    cache melodycachecontract.Cache
    keys  []string
}

/* each store drops its own keys, since a write may change entries in several caches */
func dispatchCommittedAcross(
    runtimeInstance melodycontainercontract.Runtime,
    eventDispatcher melodyeventcontract.EventDispatcher,
    eventName string,
    payload any,
    entityId string,
    stores ...committedCacheKeys,
) {
    _, dispatchErr := eventDispatcher.DispatchName(runtimeInstance, eventName, payload)
    if nil == dispatchErr {
        return
    }

    failureErr := dispatchErr
    for _, store := range stores {
        detachedCache := melodycache.For(detachedRuntime(runtimeInstance, runtimeInstance.Context()), store.cache)
        for _, cacheKey := range store.keys {
            if deleteErr := detachedCache.Delete(cacheKey); nil != deleteErr {
                failureErr = errors.Join(failureErr, deleteErr)
            }
        }
    }

    examplejournal.LoggerOr(runtimeInstance, melodylogging.EmergencyLogger()).Error(
        "an event failed after its write committed; the write is answered and its cache entries are dropped",
        melodyexception.LogContext(failureErr, melodyexception.LogContextOptions{Extra: melodyexceptioncontract.Context{"event": eventName, "entityId": entityId}}),
    )
}

/* dispatchCommittedAfterDrop is dispatchCommitted for a write whose cache entries were dropped before its event: a failed drop is filed with the dispatch's failure and refuses nothing either, save a revocation of the account's tokens the store refused past every retry, examplesecurity.ErrAccessTokensNotRevoked, which it answers so the door tells the caller the change is saved and the tokens still honoured */
func dispatchCommittedAfterDrop(
    runtimeInstance melodycontainercontract.Runtime,
    eventDispatcher melodyeventcontract.EventDispatcher,
    eventName string,
    payload any,
    entityId string,
    dropErr error,
) error {
    _, dispatchErr := eventDispatcher.DispatchName(runtimeInstance, eventName, payload)
    if nil == dispatchErr && nil == dropErr {
        return nil
    }

    examplejournal.LoggerOr(runtimeInstance, melodylogging.EmergencyLogger()).Error(
        "an event or a cache drop failed after its write committed; the write is answered",
        melodyexception.LogContext(errors.Join(dropErr, dispatchErr), melodyexception.LogContextOptions{Extra: melodyexceptioncontract.Context{"event": eventName, "entityId": entityId}}),
    )

    if true == errors.Is(dispatchErr, examplesecurity.ErrAccessTokensNotRevoked) {
        return dispatchErr
    }

    return nil
}
