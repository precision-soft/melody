package repository

import (
    "errors"
    "time"

    examplecache "github.com/precision-soft/melody/v4/.example/cache"
    "github.com/precision-soft/melody/v4/.example/persistence"
    melodybound "github.com/precision-soft/melody/v4/bound"
    melodycachecontract "github.com/precision-soft/melody/v4/cache/contract"
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
    melodyexception "github.com/precision-soft/melody/v4/exception"
)

const ServiceWelcomeEmailDeliveryRepository = "service.example.welcome_email_delivery_repository"

/* ErrWelcomeEmailInFlight fails a delivery whose message id another consumer is sending at that moment, so the consumer's policy redelivers it until the send is recorded or its claim is released */
var ErrWelcomeEmailInFlight = errors.New("the welcome email of this message is being sent by another consumer")

/* WelcomeEmailDelivery is what Deliver did with a message id */
type WelcomeEmailDelivery int

const (
    WelcomeEmailSent WelcomeEmailDelivery = iota
    WelcomeEmailAlreadySent
    /* WelcomeEmailSentNotRecorded is a send that went out and whose record failed: the message is acknowledged, a second send being worse than none */
    WelcomeEmailSentNotRecorded
)

/* WelcomeEmailDeliveryRepository runs a welcome message's send at most once per message id. */
type WelcomeEmailDeliveryRepository interface {
    /* Deliver runs send unless the id is recorded as sent, and records it once send succeeded; an id another consumer holds answers ErrWelcomeEmailInFlight, a failed send is answered as it is and leaves the id free for the redelivery */
    Deliver(runtimeInstance melodycontainercontract.Runtime, messageId string, userId string, send func() error) (WelcomeEmailDelivery, error)
}

//melody:service ServiceWelcomeEmailDeliveryRepository
func NewWelcomeEmailDeliveryRepository(storage *persistence.CatalogStorage, welcomeEmailCache examplecache.WelcomeEmailCache) (WelcomeEmailDeliveryRepository, error) {
    if false == storage.IsPersistent() {
        return NewCacheWelcomeEmailDeliveryRepository(welcomeEmailCache), nil
    }

    return newBunWelcomeEmailDeliveryRepository(storage.Database()), nil
}

const (
    welcomeEmailSentKeyPrefix = "sent:"

    welcomeEmailClaimKeyPrefix = "claim:"

    /* outlives the relay's retries and an operator's replay of the dead letters by days; the store carries no layout token, so a deploy does not forget it */
    welcomeEmailSentTtl = 7 * 24 * time.Hour

    /* outlives one send's exchange with the mail server; a consumer that died holding the claim frees it when it lapses */
    welcomeEmailClaimTtl = 5 * time.Minute
)

/* NewCacheWelcomeEmailDeliveryRepository keeps the sent marks and the claims in the welcome email store, for a deployment without the catalogue's database */
//melody:ignore built by NewWelcomeEmailDeliveryRepository
func NewCacheWelcomeEmailDeliveryRepository(cacheInstance melodycachecontract.Cache) WelcomeEmailDeliveryRepository {
    return &cacheWelcomeEmailDeliveryRepository{cache: cacheInstance}
}

type cacheWelcomeEmailDeliveryRepository struct {
    cache melodycachecontract.Cache
}

func (instance *cacheWelcomeEmailDeliveryRepository) Deliver(runtimeInstance melodycontainercontract.Runtime, messageId string, userId string, send func() error) (WelcomeEmailDelivery, error) {
    alreadySent, hasErr := instance.cache.Has(runtimeInstance, welcomeEmailSentKeyPrefix+messageId)
    if nil != hasErr {
        return WelcomeEmailSent, melodyexception.MarkInfrastructureFailure(hasErr)
    }

    if true == alreadySent {
        return WelcomeEmailAlreadySent, nil
    }

    claimCount, claimErr := instance.cache.Increment(runtimeInstance, welcomeEmailClaimKeyPrefix+messageId, 1, melodycachecontract.CounterOptions{Ttl: melodybound.Of(welcomeEmailClaimTtl)})
    if nil != claimErr {
        return WelcomeEmailSent, melodyexception.MarkInfrastructureFailure(claimErr)
    }

    if 1 != claimCount {
        return WelcomeEmailSent, ErrWelcomeEmailInFlight
    }

    if sendErr := send(); nil != sendErr {
        if releaseErr := instance.cache.Delete(runtimeInstance, welcomeEmailClaimKeyPrefix+messageId); nil != releaseErr {
            return WelcomeEmailSent, errors.Join(sendErr, melodyexception.NewWarning("the welcome email's claim was not released after a failed send", map[string]any{"userId": userId}, releaseErr))
        }

        return WelcomeEmailSent, sendErr
    }

    if setErr := instance.cache.Set(runtimeInstance, welcomeEmailSentKeyPrefix+messageId, true, melodybound.Of(welcomeEmailSentTtl), melodycachecontract.SetOptions{}); nil != setErr {
        return WelcomeEmailSentNotRecorded, setErr
    }

    return WelcomeEmailSent, nil
}
