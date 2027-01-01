package subscriber

import (
    "context"
    "errors"
    "strings"
    "testing"
    "time"

    examplecache "github.com/precision-soft/melody/v4/.example/cache"
    "github.com/precision-soft/melody/v4/.example/entity"
    "github.com/precision-soft/melody/v4/.example/event"
    "github.com/precision-soft/melody/v4/.example/service"
    "github.com/precision-soft/melody/v4/.example/twofactor"
    melodybound "github.com/precision-soft/melody/v4/bound"
    melodycache "github.com/precision-soft/melody/v4/cache"
    melodycachecontract "github.com/precision-soft/melody/v4/cache/contract"
    melodyclock "github.com/precision-soft/melody/v4/clock"
    melodycontainer "github.com/precision-soft/melody/v4/container"
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
    melodyruntime "github.com/precision-soft/melody/v4/container/runtime"
    melodyevent "github.com/precision-soft/melody/v4/event"
    melodyeventcontract "github.com/precision-soft/melody/v4/event/contract"
    melodylogging "github.com/precision-soft/melody/v4/logging"
    melodyloggingcontract "github.com/precision-soft/melody/v4/logging/contract"
    melodysecurity "github.com/precision-soft/melody/v4/security"
    melodysecuritycontract "github.com/precision-soft/melody/v4/security/contract"
)

func dispatchUserUpdated(runtimeInstance melodycontainercontract.Runtime, user *entity.User, previousUsername string) {
    listener := NewUserEventSubscriber().SubscribedEvents()[event.EventUserUpdated][0].Listener()
    _ = listener(runtimeInstance, melodyevent.NewEvent(event.EventUserUpdated, event.NewUserUpdatedEvent(user, previousUsername), melodyclock.NewSystemClock().Now()))
}

func TestUserEventSubscriber_DropsBothSpellingsOnARename(t *testing.T) {
    cacheInstance, runtimeInstance := userUpdateUnderTest(t)

    renamed := entity.NewUser("user-7", "grace", "", "hash", []string{entity.RoleUser})
    keyList := []string{
        service.CacheKeyUserByUsername("ada"),
        service.CacheKeyUserByUsername("grace"),
        service.CacheKeyUserById("user-7"),
        service.CacheKeyUserList,
    }
    for _, key := range keyList {
        if setErr := cacheInstance.Set(exampleTestRuntime(), key, "stale", melodybound.UnlimitedDuration(), melodycachecontract.SetOptions{}); nil != setErr {
            t.Fatalf("prime %s: %v", key, setErr)
        }
    }

    dispatchUserUpdated(runtimeInstance, renamed, "ada")

    for _, key := range keyList {
        if held, _ := cacheInstance.Has(exampleTestRuntime(), key); true == held {
            t.Fatalf("expected %s dropped after the rename", key)
        }
    }
}

func TestUserEventSubscriber_DeletesTheUsernameOnceWhenTheNameIsKept(t *testing.T) {
    cacheInstance, runtimeInstance := userUpdateUnderTest(t)

    dispatchUserUpdated(runtimeInstance, entity.NewUser("user-7", "grace", "", "hash", []string{entity.RoleUser}), "grace")

    if deletes := cacheInstance.deletes[service.CacheKeyUserByUsername("grace")]; 1 != deletes {
        t.Fatalf("expected the kept username dropped once, got %d", deletes)
    }
}

func TestUserEventSubscriber_DropsTheEntriesUnderACanceledEvent(t *testing.T) {
    cacheInstance, runtimeInstance := userUpdateUnderTest(t)

    keyList := []string{service.CacheKeyUserById("user-7"), service.CacheKeyUserList}
    for _, key := range keyList {
        if setErr := cacheInstance.Set(exampleTestRuntime(), key, "stale", melodybound.UnlimitedDuration(), melodycachecontract.SetOptions{}); nil != setErr {
            t.Fatalf("prime %s: %v", key, setErr)
        }
    }

    canceledContext, cancel := context.WithCancel(context.Background())
    cancel()

    dispatchUserUpdated(melodyruntime.WithContext(runtimeInstance, canceledContext), entity.NewUser("user-7", "grace", "", "hash", []string{entity.RoleUser}), "grace")

    for _, key := range keyList {
        if held, _ := cacheInstance.Has(exampleTestRuntime(), key); true == held {
            t.Fatalf("expected %s dropped under the canceled event", key)
        }
    }
}

func TestUserEventSubscriber_BroadcastsOnTheUserDirectoryTopicAlone(t *testing.T) {
    user := entity.NewUser("user-7", "grace", "", "hash", []string{entity.RoleUser})
    eventList := map[string]any{
        event.EventUserCreated: event.NewUserCreatedEvent(user),
        event.EventUserUpdated: event.NewUserUpdatedEvent(user, "grace"),
        event.EventUserDeleted: event.NewUserDeletedEvent("user-7", "grace"),
    }

    for eventName, payload := range eventList {
        fixture := notificationUnderTest(t)

        listener := NewUserEventSubscriber().SubscribedEvents()[eventName][0].Listener()
        if listenErr := listener(fixture.runtimeInstance, melodyevent.NewEvent(eventName, payload, melodyclock.NewSystemClock().Now())); nil != listenErr {
            t.Fatalf("%s: the listener failed: %v", eventName, listenErr)
        }

        notification := receivedNotification(t, fixture.userDirectoryPage, eventName+" on the user directory topic")
        if service.CatalogJournalSubjectUser != notification.Subject || "user-7" != notification.SubjectId {
            t.Fatalf("%s: unexpected notification %+v", eventName, notification)
        }

        assertNoNotification(t, fixture.catalogPage, eventName+" on the catalogue topic")
    }
}

func deletionRuntime(t *testing.T, cacheInstance melodycachecontract.Cache) melodycontainercontract.Runtime {
    t.Helper()

    containerInstance := melodycontainer.NewContainer(melodycontainer.ContainerConfig{})
    t.Cleanup(func() { _ = containerInstance.CloseWithContext(context.Background()) })
    melodycontainer.MustRegister(containerInstance, melodycache.ServiceCache, func(resolver melodycontainercontract.Resolver) (melodycachecontract.Cache, error) {
        return cacheInstance, nil
    }, melodycontainer.RegisterOptions{})
    melodycontainer.MustRegister(containerInstance, melodylogging.ServiceLogger, func(resolver melodycontainercontract.Resolver) (melodyloggingcontract.Logger, error) {
        return melodylogging.NewNopLogger(), nil
    }, melodycontainer.RegisterOptions{})

    return melodyruntime.NewRun(context.Background(), containerInstance.NewScope())
}

func deletionDispatcher(tokenStore melodysecuritycontract.GenerationRevocableTokenStore, twoFactorStore twofactor.StoreSource) *melodyevent.EventDispatcher {
    dispatcher := undeclaredDeletionDispatcher(tokenStore, twoFactorStore)
    dispatcher.DeclareEvent(event.EventUserDeleted, event.UserDeletedEventConfig())

    return dispatcher
}

func undeclaredDeletionDispatcher(tokenStore melodysecuritycontract.GenerationRevocableTokenStore, twoFactorStore twofactor.StoreSource) *melodyevent.EventDispatcher {
    dispatcher := melodyevent.NewEventDispatcher(melodyevent.EventDispatcherConfig{Clock: melodyclock.NewSystemClock()})
    dispatcher.AddSubscriber(NewUserEventSubscriber())
    dispatcher.AddSubscriber(NewAccessTokenReleaseSubscriber(func(runtimeInstance melodycontainercontract.Runtime) melodysecuritycontract.GenerationRevocableTokenStore {
        return tokenStore
    }))
    dispatcher.AddSubscriber(NewTwoFactorEnrollmentSubscriber(twoFactorStore))

    return dispatcher
}

func TestUserDeleted_TheTokenReleaseOutranksTheOtherListeners(t *testing.T) {
    releasePriority := NewAccessTokenReleaseSubscriber(nil).SubscribedEvents()[event.EventUserDeleted][0].Config().Priority
    twoFactorPriority := NewTwoFactorEnrollmentSubscriber(nil).SubscribedEvents()[event.EventUserDeleted][0].Config().Priority
    cachePriority := NewUserEventSubscriber().SubscribedEvents()[event.EventUserDeleted][0].Config().Priority

    if releasePriority <= twoFactorPriority || twoFactorPriority <= cachePriority {
        t.Fatalf("expected the token release above the two-factor release above the cache listener, got %d, %d, %d", releasePriority, twoFactorPriority, cachePriority)
    }
}

func TestUserDeleted_AFailingListenerDoesNotLeaveTheDeletedAccountsTokens(t *testing.T) {
    clockInstance := melodyclock.NewSystemClock()
    backend := melodycache.NewInMemoryBackend(melodycache.InMemoryBackendConfig{MaxItems: melodybound.Of(128), CleanupInterval: melodybound.Of(time.Minute), Clock: clockInstance})
    refusing := &refusingCache{Cache: melodycache.NewManager(backend, examplecache.NewGobSerializer(), melodycache.ManagerConfig{OwnsBackend: true})}

    tokenStore := melodysecurity.NewInMemoryTokenStore(melodysecurity.InMemoryTokenStoreConfig{})
    tokenStore.Put(releaseTestRuntime(), "token-user-4", melodysecuritycontract.Claims{UserIdentifier: "user-4", DeviceIdentifier: "phone"}, melodybound.UnlimitedDuration())

    panicking := func(runtimeInstance melodycontainercontract.Runtime) (*twofactor.Store, error) {
        panic(errors.New("the two-factor store is unreachable"))
    }

    runtimeInstance := deletionRuntime(t, refusing)
    _, dispatchErr := deletionDispatcher(tokenStore, panicking).DispatchName(runtimeInstance, event.EventUserDeleted, event.NewUserDeletedEvent("user-4", "dave"))
    if nil == dispatchErr {
        t.Fatal("expected the dispatch to fail on the panicking two-factor release")
    }

    if _, found, _ := tokenStore.Lookup(runtimeInstance, "token-user-4"); true == found {
        t.Fatal("expected the deleted account's device token released ahead of the listeners that failed")
    }

    if generation, _ := tokenStore.RevocationGeneration(runtimeInstance, "user-4", melodysecuritycontract.RevocationOptions{}); 0 == generation.User {
        t.Fatal("expected the deleted account revoked ahead of the listeners that failed")
    }

    controlStore := melodysecurity.NewInMemoryTokenStore(melodysecurity.InMemoryTokenStoreConfig{})
    controlStore.Put(releaseTestRuntime(), "token-user-4", melodysecuritycontract.Claims{UserIdentifier: "user-4", DeviceIdentifier: "phone"}, melodybound.UnlimitedDuration())
    database, recorder := newRecordingDatabase()

    controlDispatcher := melodyevent.NewEventDispatcher(melodyevent.EventDispatcherConfig{Clock: clockInstance})
    controlDispatcher.AddSubscriber(NewAccessTokenReleaseSubscriber(func(runtimeInstance melodycontainercontract.Runtime) melodysecuritycontract.GenerationRevocableTokenStore {
        return controlStore
    }))
    controlDispatcher.AddSubscriber(NewTwoFactorEnrollmentSubscriber(fixedTwoFactorStore(twofactor.NewStore(database, twofactor.StoreConfig{}))))

    controlRuntime := deletionRuntime(t, refusing)
    if _, controlErr := controlDispatcher.DispatchName(controlRuntime, event.EventUserDeleted, event.NewUserDeletedEvent("user-4", "dave")); nil != controlErr {
        t.Fatalf("expected the two releases to succeed together, got %v", controlErr)
    }

    if _, found, _ := controlStore.Lookup(controlRuntime, "token-user-4"); true == found || 2 != len(recorder.recordedQueries()) {
        t.Fatalf("expected the control to release the token and the enrollment, found=%v statements %v", found, recorder.recordedQueries())
    }
}

type recordingDeleteCache struct {
    melodycachecontract.Cache
    deletedKeys []string
}

func (instance *recordingDeleteCache) Delete(runtimeInstance melodycontainercontract.Runtime, key string) error {
    instance.deletedKeys = append(instance.deletedKeys, key)

    return nil
}

func newRecordingDeleteCache() *recordingDeleteCache {
    clockInstance := melodyclock.NewSystemClock()
    backend := melodycache.NewInMemoryBackend(melodycache.InMemoryBackendConfig{MaxItems: melodybound.Of(128), CleanupInterval: melodybound.Of(time.Minute), Clock: clockInstance})

    return &recordingDeleteCache{Cache: melodycache.NewManager(backend, examplecache.NewGobSerializer(), melodycache.ManagerConfig{OwnsBackend: true})}
}

func twoFactorReleaseCount(recorder *recordingDriver) int {
    released := 0
    for _, statement := range recorder.recordedQueries() {
        if true == strings.HasPrefix(statement, "DELETE FROM `melody_example_v4_two_factor`") && true == strings.Contains(statement, "WHERE (user_identifier = 'user-4')") {
            released++
        }
    }

    return released
}

func TestUserDeleted_ATokenStoreOutageStillReleasesTheSecondFactorAndDropsTheCache(t *testing.T) {
    outage := errors.New("the token store is unreachable")
    tokenStore := &revocationFailingTokenStore{InMemoryTokenStore: melodysecurity.NewInMemoryTokenStore(melodysecurity.InMemoryTokenStoreConfig{}), deleteErr: outage}
    database, recorder := newRecordingDatabase()
    cacheInstance := newRecordingDeleteCache()

    runtimeInstance := deletionRuntime(t, cacheInstance)
    _, dispatchErr := deletionDispatcher(tokenStore, fixedTwoFactorStore(twofactor.NewStore(database, twofactor.StoreConfig{}))).DispatchName(runtimeInstance, event.EventUserDeleted, event.NewUserDeletedEvent("user-4", "dave"))

    if false == errors.Is(dispatchErr, outage) {
        t.Fatalf("expected the answer to carry the outage, got %v", dispatchErr)
    }

    if 1 != twoFactorReleaseCount(recorder) {
        t.Fatalf("expected the enrollment released behind the failed token release, got %v", recorder.recordedQueries())
    }

    if 3 != len(cacheInstance.deletedKeys) {
        t.Fatalf("expected the three cache keys dropped behind the failed token release, got %v", cacheInstance.deletedKeys)
    }
}

func TestUserDeleted_AFailingUntaggedListenerAheadOfTheReleaseDoesNotSkipIt(t *testing.T) {
    tokenStore := melodysecurity.NewInMemoryTokenStore(melodysecurity.InMemoryTokenStoreConfig{})
    tokenStore.Put(releaseTestRuntime(), "token-user-4", melodysecuritycontract.Claims{UserIdentifier: "user-4", DeviceIdentifier: "phone"}, melodybound.UnlimitedDuration())
    database, _ := newRecordingDatabase()

    applicationFailure := errors.New("the application's listener failed")
    dispatcher := deletionDispatcher(tokenStore, fixedTwoFactorStore(twofactor.NewStore(database, twofactor.StoreConfig{})))
    dispatcher.AddListener(
        event.EventUserDeleted,
        func(runtimeInstance melodycontainercontract.Runtime, eventValue melodyeventcontract.Event) error {
            return applicationFailure
        },
        melodyeventcontract.ListenerConfig{Priority: 30},
    )

    runtimeInstance := deletionRuntime(t, newRecordingDeleteCache())
    _, dispatchErr := dispatcher.DispatchName(runtimeInstance, event.EventUserDeleted, event.NewUserDeletedEvent("user-4", "dave"))

    if false == errors.Is(dispatchErr, applicationFailure) {
        t.Fatalf("expected the application's failure answered, got %v", dispatchErr)
    }

    if _, found, _ := tokenStore.Lookup(runtimeInstance, "token-user-4"); true == found {
        t.Fatal("expected the token released behind the failing untagged listener")
    }
}

func TestUserDeleted_WithoutTheDeclarationTheReleasesBehindAFailureDoNotRun(t *testing.T) {
    tokenStore := &revocationFailingTokenStore{InMemoryTokenStore: melodysecurity.NewInMemoryTokenStore(melodysecurity.InMemoryTokenStoreConfig{}), deleteErr: errors.New("the token store is unreachable")}
    database, recorder := newRecordingDatabase()
    cacheInstance := newRecordingDeleteCache()

    runtimeInstance := deletionRuntime(t, cacheInstance)
    _, _ = undeclaredDeletionDispatcher(tokenStore, fixedTwoFactorStore(twofactor.NewStore(database, twofactor.StoreConfig{}))).DispatchName(runtimeInstance, event.EventUserDeleted, event.NewUserDeletedEvent("user-4", "dave"))

    if 0 != twoFactorReleaseCount(recorder) || 0 != len(cacheInstance.deletedKeys) {
        t.Fatalf("expected nothing behind the failed release to run without the declaration, got %v and %v", recorder.recordedQueries(), cacheInstance.deletedKeys)
    }
}
