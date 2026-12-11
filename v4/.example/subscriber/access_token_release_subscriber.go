package subscriber

import (
    "errors"
    "fmt"
    "time"

    "github.com/precision-soft/melody/v4/.example/event"
    examplejournal "github.com/precision-soft/melody/v4/.example/journal"
    examplesecurity "github.com/precision-soft/melody/v4/.example/security"
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
    melodyevent "github.com/precision-soft/melody/v4/event"
    melodyeventcontract "github.com/precision-soft/melody/v4/event/contract"
    melodylogging "github.com/precision-soft/melody/v4/logging"
    melodysecurity "github.com/precision-soft/melody/v4/security"
    melodysecuritycontract "github.com/precision-soft/melody/v4/security/contract"
)

/* AccessTokenStoreSource answers the token store the device tokens of an account live in, with the revocation generations the bearer firewall reads beside it */
type AccessTokenStoreSource func(runtimeInstance melodycontainercontract.Runtime) melodysecuritycontract.GenerationRevocableTokenStore

/* AccessTokenReleasePriority puts the release first on the deletion event, an order and not the protection: melodyevent.TagRunsAfterFailure, declared in event.UserDeletedEventConfig, runs every listener after one ahead of it failed. A revocation the store refused past AccessTokenRevocationAttempts answers examplesecurity.ErrAccessTokensNotRevoked, which the user service hands its door, the change committed: the door answers an error naming the saved change and the tokens left honoured, so the admin acts. A deleted account's device tokens are refused meanwhile by the device firewall, which honours a token only while its account exists (see deviceAccountEnricher); its bearer tokens, and every token after a password change or a role taken away, stand until they expire. */
const AccessTokenReleasePriority = 20

/* AccessTokenRevocationAttempts is how many times one request asks the store to revoke an account's tokens before it answers examplesecurity.ErrAccessTokensNotRevoked; AccessTokenRevocationRetryWait is the wait before the second attempt, doubled before each later one, so a request spends at most 150ms waiting on a store that keeps refusing */
const (
    AccessTokenRevocationAttempts = 3

    AccessTokenRevocationRetryWait = 50 * time.Millisecond
)

/* AccessTokenReleaseSubscriber releases the tokens of an account with the account, and when an update changes its password: a token outlives its account otherwise, and a deleted account keeps its api access until each token expires. It listens where the deletion is published, so every door that deletes an account releases its tokens. Two doors are used, because neither alone is the revocation: RevokeAll raises the account's generation, which refuses every token of the account issued before it — the bearer tokens, which no store holds, and on redis a device token the walk of DeleteByUser misses — and DeleteByUser then removes the device tokens the store holds. A token issued after the deletion is the issue door's to refuse (see the access-token handler). Both run on a runtime detached from the request's cancellation, so a client that hangs up after the row is gone does not leave the account's tokens honoured. */
type AccessTokenReleaseSubscriber struct {
    storeSource AccessTokenStoreSource
}

func NewAccessTokenReleaseSubscriber(storeSource AccessTokenStoreSource) *AccessTokenReleaseSubscriber {
    return &AccessTokenReleaseSubscriber{storeSource: storeSource}
}

func (instance *AccessTokenReleaseSubscriber) SubscribedEvents() map[string][]melodyeventcontract.SubscribedEvent {
    return map[string][]melodyeventcontract.SubscribedEvent{
        event.EventUserDeleted: {
            melodyevent.NewSubscribedEvent(instance.onUserDeleted(), melodyeventcontract.ListenerConfig{Priority: AccessTokenReleasePriority, Tags: []string{melodyevent.TagRunsAfterFailure}}),
        },
        event.EventUserUpdated: {
            melodyevent.NewSubscribedEvent(instance.onPasswordChanged(), melodyeventcontract.ListenerConfig{Priority: AccessTokenReleasePriority, Tags: []string{melodyevent.TagRunsAfterFailure}}),
        },
    }
}

/* onPasswordChanged releases the account's tokens when an update wrote a new password or took a role away, so a token minted under the replaced password or the wider roles stops at the change, not at its expiry */
func (instance *AccessTokenReleaseSubscriber) onPasswordChanged() melodyeventcontract.EventListener {
    return func(runtimeInstance melodycontainercontract.Runtime, eventValue melodyeventcontract.Event) error {
        payloadInstance, ok := eventValue.Payload().(*event.UserUpdatedEvent)
        if false == ok || nil == payloadInstance || nil == payloadInstance.User() {
            return nil
        }

        if true == payloadInstance.PasswordChanged() {
            return instance.release(runtimeInstance, payloadInstance.User().Id, eventValue, "the device tokens of an account whose password changed were released")
        }

        if true == payloadInstance.RolesReduced() {
            return instance.release(runtimeInstance, payloadInstance.User().Id, eventValue, "the device tokens of an account that lost a role were released")
        }

        return nil
    }
}

func (instance *AccessTokenReleaseSubscriber) onUserDeleted() melodyeventcontract.EventListener {
    return func(runtimeInstance melodycontainercontract.Runtime, eventValue melodyeventcontract.Event) error {
        payloadInstance, ok := eventValue.Payload().(*event.UserDeletedEvent)
        if false == ok || nil == payloadInstance {
            return nil
        }

        return instance.release(runtimeInstance, payloadInstance.UserId(), eventValue, "the device tokens of a deleted account were released")
    }
}

func (instance *AccessTokenReleaseSubscriber) release(runtimeInstance melodycontainercontract.Runtime, userId string, eventValue melodyeventcontract.Event, message string) error {
    compensationRuntime := examplesecurity.DetachedRuntime(runtimeInstance)
    store := melodysecurity.TokenStoreFor(compensationRuntime, instance.storeSource(compensationRuntime))
    revokeErr := revokeWithRetry(store, userId)
    released, releaseErr := store.DeleteByUser(userId)
    if 0 < released {
        examplejournal.LoggerOr(runtimeInstance, melodylogging.EmergencyLogger()).Info(
            message,
            map[string]any{"userId": userId, "released": released},
        )
    }

    if nil != revokeErr {
        return errors.Join(fmt.Errorf("%w: %w", examplesecurity.ErrAccessTokensNotRevoked, revokeErr), releaseErr)
    }

    return releaseErr
}

/* the revocation is the protection, DeleteByUser only removes what the raised generation already refuses, so it is the revocation a store blip is retried for */
func revokeWithRetry(store melodysecurity.BoundTokenStore, userId string) error {
    wait := AccessTokenRevocationRetryWait

    var revokeErr error
    for attempt := range AccessTokenRevocationAttempts {
        if 0 < attempt {
            time.Sleep(wait)
            wait = 2 * wait
        }

        _, revokeErr = store.RevokeAll(userId, melodysecuritycontract.RevocationOptions{})
        if nil == revokeErr {
            return nil
        }
    }

    return revokeErr
}

var _ melodyeventcontract.EventSubscriber = (*AccessTokenReleaseSubscriber)(nil)
