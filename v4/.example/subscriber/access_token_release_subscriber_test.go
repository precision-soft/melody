package subscriber

import (
    "context"
    "errors"
    "testing"

    "github.com/precision-soft/melody/v4/.example/entity"
    "github.com/precision-soft/melody/v4/.example/event"
    examplesecurity "github.com/precision-soft/melody/v4/.example/security"
    "github.com/precision-soft/melody/v4/bound"
    melodyclock "github.com/precision-soft/melody/v4/clock"
    melodycontainer "github.com/precision-soft/melody/v4/container"
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
    melodyruntime "github.com/precision-soft/melody/v4/container/runtime"
    melodyevent "github.com/precision-soft/melody/v4/event"
    melodysecurity "github.com/precision-soft/melody/v4/security"
    melodysecuritycontract "github.com/precision-soft/melody/v4/security/contract"
)

func TestAccessTokenReleaseSubscriber_DeletesTheDeviceTokensOfTheDeletedAccountOnly(t *testing.T) {
    store := melodysecurity.NewInMemoryTokenStore(melodysecurity.InMemoryTokenStoreConfig{})
    store.Put(releaseTestRuntime(), "token-deleted-phone", melodysecuritycontract.Claims{UserIdentifier: "user-4", DeviceIdentifier: "phone"}, bound.UnlimitedDuration())
    store.Put(releaseTestRuntime(), "token-deleted-laptop", melodysecuritycontract.Claims{UserIdentifier: "user-4", DeviceIdentifier: "laptop"}, bound.UnlimitedDuration())
    store.Put(releaseTestRuntime(), "token-kept", melodysecuritycontract.Claims{UserIdentifier: "user-5", DeviceIdentifier: "phone"}, bound.UnlimitedDuration())

    subscriberInstance := NewAccessTokenReleaseSubscriber(func(runtimeInstance melodycontainercontract.Runtime) melodysecuritycontract.GenerationRevocableTokenStore {
        return store
    })

    containerInstance := melodycontainer.NewContainer(melodycontainer.ContainerConfig{})
    runtimeInstance := melodyruntime.NewRun(context.Background(), containerInstance.NewScope())

    listeners := subscriberInstance.SubscribedEvents()[event.EventUserDeleted]
    if 1 != len(listeners) {
        t.Fatalf("expected one listener on %s, got %d", event.EventUserDeleted, len(listeners))
    }

    deleted := melodyevent.NewEvent(event.EventUserDeleted, event.NewUserDeletedEvent("user-4", "deleted"), melodyclock.NewSystemClock().Now())
    if listenErr := listeners[0].Listener()(runtimeInstance, deleted); nil != listenErr {
        t.Fatalf("expected the release to answer nil, got %v", listenErr)
    }

    for tokenString, expected := range map[string]bool{"token-deleted-phone": false, "token-deleted-laptop": false, "token-kept": true} {
        _, found, lookupErr := store.Lookup(runtimeInstance, tokenString)
        if nil != lookupErr || expected != found {
            t.Fatalf("expected %s found=%t after the deletion, got found=%t (%v)", tokenString, expected, found, lookupErr)
        }
    }

    deletedGeneration, deletedErr := store.RevocationGeneration(runtimeInstance, "user-4", melodysecuritycontract.RevocationOptions{})
    if nil != deletedErr || 1 != deletedGeneration.User {
        t.Fatalf("expected the deleted account's generation raised, got %+v (%v)", deletedGeneration, deletedErr)
    }

    if keptGeneration, _ := store.RevocationGeneration(runtimeInstance, "user-5", melodysecuritycontract.RevocationOptions{}); (melodysecuritycontract.RevocationGeneration{}) != (melodysecuritycontract.RevocationGeneration{User: keptGeneration.User, Device: keptGeneration.Device}) {
        t.Fatalf("expected no generation raised for the account that was not deleted, got %+v", keptGeneration)
    }
}

func releaseTestRuntime() melodycontainercontract.Runtime {
    containerInstance := melodycontainer.NewContainer(melodycontainer.ContainerConfig{})

    return melodyruntime.NewRun(context.Background(), containerInstance.NewScope())
}

/* revokeFailures is how many RevokeAll calls fail before the store answers; a negative count fails every one */
type revocationFailingTokenStore struct {
    *melodysecurity.InMemoryTokenStore
    revokeErr      error
    deleteErr      error
    revokeFailures int
    revokeCalls    int
}

func (instance *revocationFailingTokenStore) RevokeAll(runtimeInstance melodycontainercontract.Runtime, userIdentifier string, options melodysecuritycontract.RevocationOptions) (melodysecuritycontract.RevocationGeneration, error) {
    instance.revokeCalls += 1
    if 0 > instance.revokeFailures || instance.revokeCalls <= instance.revokeFailures {
        return melodysecuritycontract.RevocationGeneration{}, instance.revokeErr
    }

    return instance.InMemoryTokenStore.RevokeAll(runtimeInstance, userIdentifier, options)
}

func (instance *revocationFailingTokenStore) DeleteByUser(_ melodycontainercontract.Runtime, _ string) (int, error) {
    return 0, instance.deleteErr
}

func TestAccessTokenReleaseSubscriber_AFailedRevocationIsReturned(t *testing.T) {
    revokeErr := errors.New("the revocation could not be published")
    deleteErr := errors.New("the tokens could not be released")
    store := &revocationFailingTokenStore{InMemoryTokenStore: melodysecurity.NewInMemoryTokenStore(melodysecurity.InMemoryTokenStoreConfig{}), revokeErr: revokeErr, deleteErr: deleteErr, revokeFailures: -1}

    subscriberInstance := NewAccessTokenReleaseSubscriber(func(runtimeInstance melodycontainercontract.Runtime) melodysecuritycontract.GenerationRevocableTokenStore {
        return store
    })

    deleted := melodyevent.NewEvent(event.EventUserDeleted, event.NewUserDeletedEvent("user-4", "deleted"), melodyclock.NewSystemClock().Now())
    listenErr := subscriberInstance.SubscribedEvents()[event.EventUserDeleted][0].Listener()(releaseTestRuntime(), deleted)

    if false == errors.Is(listenErr, revokeErr) || false == errors.Is(listenErr, deleteErr) || false == errors.Is(listenErr, examplesecurity.ErrAccessTokensNotRevoked) {
        t.Fatalf("expected both failures returned under ErrAccessTokensNotRevoked, got %v", listenErr)
    }

    if AccessTokenRevocationAttempts != store.revokeCalls {
        t.Fatalf("expected the revocation asked %d times, got %d", AccessTokenRevocationAttempts, store.revokeCalls)
    }
}

func TestAccessTokenReleaseSubscriber_ARevocationThatSucceedsWithinTheRetriesIsADoneRelease(t *testing.T) {
    store := &revocationFailingTokenStore{InMemoryTokenStore: melodysecurity.NewInMemoryTokenStore(melodysecurity.InMemoryTokenStoreConfig{}), revokeErr: errors.New("redis blip"), revokeFailures: AccessTokenRevocationAttempts - 1}

    subscriberInstance := NewAccessTokenReleaseSubscriber(func(runtimeInstance melodycontainercontract.Runtime) melodysecuritycontract.GenerationRevocableTokenStore {
        return store
    })

    deleted := melodyevent.NewEvent(event.EventUserDeleted, event.NewUserDeletedEvent("user-4", "deleted"), melodyclock.NewSystemClock().Now())
    if listenErr := subscriberInstance.SubscribedEvents()[event.EventUserDeleted][0].Listener()(releaseTestRuntime(), deleted); nil != listenErr {
        t.Fatalf("expected the release done once the store answered within the retries, got %v", listenErr)
    }

    if generation, _ := store.RevocationGeneration(releaseTestRuntime(), "user-4", melodysecuritycontract.RevocationOptions{}); 1 != generation.User {
        t.Fatalf("expected the generation raised once, got %+v", generation)
    }
}

func TestAccessTokenReleaseSubscriber_ACancelledRequestStillRaisesTheGeneration(t *testing.T) {
    store := melodysecurity.NewInMemoryTokenStore(melodysecurity.InMemoryTokenStoreConfig{})
    store.Put(releaseTestRuntime(), "token-held", melodysecuritycontract.Claims{UserIdentifier: "user-6", DeviceIdentifier: "phone"}, bound.UnlimitedDuration())

    subscriberInstance := NewAccessTokenReleaseSubscriber(func(runtimeInstance melodycontainercontract.Runtime) melodysecuritycontract.GenerationRevocableTokenStore {
        return store
    })

    cancelledContext, cancel := context.WithCancel(context.Background())
    cancel()
    containerInstance := melodycontainer.NewContainer(melodycontainer.ContainerConfig{})
    cancelledRuntime := melodyruntime.NewRun(cancelledContext, containerInstance.NewScope())

    deleted := melodyevent.NewEvent(event.EventUserDeleted, event.NewUserDeletedEvent("user-6", "deleted"), melodyclock.NewSystemClock().Now())
    if listenErr := subscriberInstance.SubscribedEvents()[event.EventUserDeleted][0].Listener()(cancelledRuntime, deleted); nil != listenErr {
        t.Fatalf("expected the release to outlive the request's cancellation, got %v", listenErr)
    }

    if generation, _ := store.RevocationGeneration(releaseTestRuntime(), "user-6", melodysecuritycontract.RevocationOptions{}); 1 != generation.User {
        t.Fatalf("expected the generation raised, got %+v", generation)
    }

    if _, found, _ := store.Lookup(releaseTestRuntime(), "token-held"); true == found {
        t.Fatalf("expected the held token released")
    }
}

func TestAccessTokenReleaseSubscriber_APasswordChangeReleasesTheAccountsTokensAndAnotherUpdateNone(t *testing.T) {
    store := melodysecurity.NewInMemoryTokenStore(melodysecurity.InMemoryTokenStoreConfig{})
    store.Put(releaseTestRuntime(), "token-phone", melodysecuritycontract.Claims{UserIdentifier: "user-4", DeviceIdentifier: "phone"}, bound.UnlimitedDuration())

    subscriberInstance := NewAccessTokenReleaseSubscriber(func(runtimeInstance melodycontainercontract.Runtime) melodysecuritycontract.GenerationRevocableTokenStore {
        return store
    })

    listeners := subscriberInstance.SubscribedEvents()[event.EventUserUpdated]
    if 1 != len(listeners) {
        t.Fatalf("expected one listener on %s, got %d", event.EventUserUpdated, len(listeners))
    }

    user := entity.NewUser("user-4", "grace", "grace@example.com", "hash", []string{entity.RoleUser})

    renamed := melodyevent.NewEvent(event.EventUserUpdated, event.NewUserUpdatedEvent(user, "grace-old"), melodyclock.NewSystemClock().Now())
    if listenErr := listeners[0].Listener()(releaseTestRuntime(), renamed); nil != listenErr {
        t.Fatalf("expected nil, got %v", listenErr)
    }

    if _, found, _ := store.Lookup(releaseTestRuntime(), "token-phone"); false == found {
        t.Fatalf("expected an update that keeps the password to leave the token")
    }

    passwordChange := event.NewUserUpdatedEvent(user, "grace")
    passwordChange.MarkPasswordChanged()

    changed := melodyevent.NewEvent(event.EventUserUpdated, passwordChange, melodyclock.NewSystemClock().Now())
    if listenErr := listeners[0].Listener()(releaseTestRuntime(), changed); nil != listenErr {
        t.Fatalf("expected nil, got %v", listenErr)
    }

    if _, found, _ := store.Lookup(releaseTestRuntime(), "token-phone"); true == found {
        t.Fatalf("expected the password change to release the token")
    }

    if generation, _ := store.RevocationGeneration(releaseTestRuntime(), "user-4", melodysecuritycontract.RevocationOptions{}); 1 != generation.User {
        t.Fatalf("expected the account's generation raised by the change, got %+v", generation)
    }

    store.Put(releaseTestRuntime(), "token-after-change", melodysecuritycontract.Claims{UserIdentifier: "user-4", DeviceIdentifier: "phone"}, bound.UnlimitedDuration())
    if _, found, _ := store.Lookup(releaseTestRuntime(), "token-after-change"); false == found {
        t.Fatalf("expected a token issued right after the password change honoured")
    }
}

func TestAccessTokenReleaseSubscriber_ADemotionReleasesTheAccountsTokens(t *testing.T) {
    store := melodysecurity.NewInMemoryTokenStore(melodysecurity.InMemoryTokenStoreConfig{})
    store.Put(releaseTestRuntime(), "token-phone", melodysecuritycontract.Claims{UserIdentifier: "user-4", DeviceIdentifier: "phone"}, bound.UnlimitedDuration())

    listeners := NewAccessTokenReleaseSubscriber(func(runtimeInstance melodycontainercontract.Runtime) melodysecuritycontract.GenerationRevocableTokenStore {
        return store
    }).SubscribedEvents()[event.EventUserUpdated]

    demotion := event.NewUserUpdatedEvent(entity.NewUser("user-4", "grace", "grace@example.com", "hash", []string{entity.RoleUser}), "grace")
    demotion.MarkRolesReduced()

    if listenErr := listeners[0].Listener()(releaseTestRuntime(), melodyevent.NewEvent(event.EventUserUpdated, demotion, melodyclock.NewSystemClock().Now())); nil != listenErr {
        t.Fatalf("expected nil, got %v", listenErr)
    }

    if _, found, _ := store.Lookup(releaseTestRuntime(), "token-phone"); true == found {
        t.Fatalf("expected the demotion to release the token")
    }
}
