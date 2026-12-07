package subscriber

import (
    "errors"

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

/* AccessTokenStoreSource answers the token store the device tokens of an account live in, with the revocation epochs the bearer firewall reads beside it */
type AccessTokenStoreSource func(runtimeInstance melodycontainercontract.Runtime) melodysecuritycontract.EpochRevocableTokenStore

/* AccessTokenReleasePriority puts the release first on the deletion event, an order and not the protection: melodyevent.TagRunsAfterFailure, declared in event.UserDeletedEventConfig, runs every listener after one ahead of it failed. A failed release reports the deletion failed with the row gone, and the tokens it left are refused by the device firewall, which honours a token only while its account exists (see deviceAccountEnricher). */
const AccessTokenReleasePriority = 20

/* AccessTokenReleaseSubscriber releases the tokens of an account with the account, and when an update changes its password: a token outlives its account otherwise, and a deleted account keeps its api access until each token expires. It listens where the deletion is published, so every door that deletes an account releases its tokens. Two doors are used, because neither alone is the revocation: DeleteByUser removes the device tokens the store holds, and RevokeBefore at the deletion's instant refuses every token of the account issued up to it — the bearer tokens, which no store holds, and on redis a device token the walk of DeleteByUser missed. A token issued after the deletion is the issue door's to refuse (see the access-token handler). Both run on a runtime detached from the request's cancellation, so a client that hangs up after the row is gone does not leave the account's tokens honoured. */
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

/* onPasswordChanged releases the account's tokens when an update wrote a new password, so a token minted under the replaced password stops at the change, not at its expiry */
func (instance *AccessTokenReleaseSubscriber) onPasswordChanged() melodyeventcontract.EventListener {
    return func(runtimeInstance melodycontainercontract.Runtime, eventValue melodyeventcontract.Event) error {
        payloadInstance, ok := eventValue.Payload().(*event.UserUpdatedEvent)
        if false == ok || nil == payloadInstance || nil == payloadInstance.User() || false == payloadInstance.PasswordChanged() {
            return nil
        }

        return instance.release(runtimeInstance, payloadInstance.User().Id, eventValue, "the device tokens of an account whose password changed were released")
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
    revokeErr := store.RevokeBefore(userId, eventValue.Timestamp(), melodysecuritycontract.RevocationOptions{})
    released, releaseErr := store.DeleteByUser(userId)
    if 0 < released {
        examplejournal.LoggerOr(runtimeInstance, melodylogging.EmergencyLogger()).Info(
            message,
            map[string]any{"userId": userId, "released": released},
        )
    }

    return errors.Join(revokeErr, releaseErr)
}

var _ melodyeventcontract.EventSubscriber = (*AccessTokenReleaseSubscriber)(nil)
