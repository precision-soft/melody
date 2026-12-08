package messagehandler

import (
    "errors"
    "html"
    "time"

    "github.com/precision-soft/melody/v4/.example/entity"
    "github.com/precision-soft/melody/v4/.example/message"
    "github.com/precision-soft/melody/v4/.example/repository"
    melodybound "github.com/precision-soft/melody/v4/bound"
    melodycache "github.com/precision-soft/melody/v4/cache"
    melodycachecontract "github.com/precision-soft/melody/v4/cache/contract"
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
    melodyruntime "github.com/precision-soft/melody/v4/container/runtime"
    melodyexception "github.com/precision-soft/melody/v4/exception"
    melodylogging "github.com/precision-soft/melody/v4/logging"
    loggingcontract "github.com/precision-soft/melody/v4/logging/contract"
    melodymailer "github.com/precision-soft/melody/v4/mailer"
    melodymailercontract "github.com/precision-soft/melody/v4/mailer/contract"
    melodymessagebus "github.com/precision-soft/melody/v4/messagebus"
    melodymessagebuscontract "github.com/precision-soft/melody/v4/messagebus/contract"
)

const (
    WelcomeEmailSubject = "Welcome to the Melody shop"

    welcomeEmailSentKeyPrefix = "example:welcome_email:sent:"

    welcomeEmailClaimKeyPrefix = "example:welcome_email:claim:"

    /* outlives the relay's retries and an operator's replay of the dead letters by days, unless cache:clear or db:reset empties the cache first, after which a replay sends again */
    welcomeEmailSentTtl = 7 * 24 * time.Hour

    /* outlives one send's exchange with the mail server; a consumer that died holding the claim frees it when it lapses */
    welcomeEmailClaimTtl = 5 * time.Minute
)

/* ErrWelcomeEmailInFlight fails a delivery whose message id another consumer is sending at that moment, so the consumer's policy redelivers it until the send is recorded or its claim is released */
var ErrWelcomeEmailInFlight = errors.New("the welcome email of this message is being sent by another consumer")

/* HandleWelcomeEmail sends the welcome mail to the account's address as it stands at the send and fails the message when the mailer refuses it, so the consumer's policy decides; an account deleted before the send is acknowledged with a journal line and no mail. A message id already recorded as sent is acknowledged without a second mail, the outbox and the broker delivering at least once, and the id is claimed before the send and released when the send fails, so two consumers holding one id at once send it once. */
func HandleWelcomeEmail(runtimeInstance melodycontainercontract.Runtime, messageInstance message.WelcomeEmail, envelope melodymessagebuscontract.Envelope) error {
    mailer, resolveErr := melodyruntime.FromRuntime[melodymailercontract.Mailer](runtimeInstance, melodymailer.ServiceMailer)
    if nil != resolveErr {
        return melodyexception.MarkInfrastructureFailure(resolveErr)
    }

    messageId := ""
    if nil != envelope {
        if envelopeMessageId, hasMessageId := melodymessagebus.MessageId(envelope); true == hasMessageId {
            messageId = envelopeMessageId
        }
    }

    var cacheInstance melodycachecontract.Cache
    if "" != messageId {
        resolvedCache, cacheErr := melodyruntime.FromRuntime[melodycachecontract.Cache](runtimeInstance, melodycache.ServiceCache)
        if nil != cacheErr {
            return melodyexception.MarkInfrastructureFailure(cacheErr)
        }

        alreadySent, hasErr := resolvedCache.Has(runtimeInstance, welcomeEmailSentKeyPrefix+messageId)
        if nil != hasErr {
            return melodyexception.MarkInfrastructureFailure(hasErr)
        }

        if true == alreadySent {
            return nil
        }

        cacheInstance = resolvedCache
    }

    logger := melodylogging.LoggerFromRuntime(runtimeInstance)

    userRepository, repositoryErr := melodyruntime.FromRuntime[repository.UserRepository](runtimeInstance, repository.ServiceUserRepository)
    if nil != repositoryErr {
        return melodyexception.MarkInfrastructureFailure(repositoryErr)
    }

    user, found, findErr := userRepository.FindById(runtimeInstance, messageInstance.UserId)
    if nil != findErr {
        return melodyexception.MarkInfrastructureFailure(findErr)
    }

    if false == found {
        if nil != logger {
            logger.Info("the welcome email's account no longer exists, nothing was sent", loggingcontract.Context{"userId": messageInstance.UserId})
        }

        return nil
    }

    if nil != cacheInstance {
        claimCount, claimErr := cacheInstance.Increment(runtimeInstance, welcomeEmailClaimKeyPrefix+messageId, 1, melodycachecontract.CounterOptions{Ttl: melodybound.Of(welcomeEmailClaimTtl)})
        if nil != claimErr {
            return melodyexception.MarkInfrastructureFailure(claimErr)
        }

        if 1 != claimCount {
            return ErrWelcomeEmailInFlight
        }
    }

    _, sendErr := mailer.Send(runtimeInstance, WelcomeEmailMessage(user))
    if nil != sendErr {
        if nil != cacheInstance {
            if releaseErr := cacheInstance.Delete(runtimeInstance, welcomeEmailClaimKeyPrefix+messageId); nil != releaseErr && nil != logger {
                logger.Warning("the welcome email's claim was not released after a failed send", loggingcontract.Context{"userId": messageInstance.UserId, "error": releaseErr.Error()})
            }
        }

        return sendErr
    }

    if nil != cacheInstance {
        /* the mail is out, so a failed record is journalled rather than failing the message into a second send */
        if setErr := cacheInstance.Set(runtimeInstance, welcomeEmailSentKeyPrefix+messageId, true, melodybound.Of(welcomeEmailSentTtl), melodycachecontract.SetOptions{}); nil != setErr && nil != logger {
            logger.Warning("the welcome email was sent but not recorded as sent", loggingcontract.Context{"userId": messageInstance.UserId, "error": setErr.Error()})
        }
    }

    if nil != logger {
        logger.Info("welcome email handed to the mailer", loggingcontract.Context{"userId": messageInstance.UserId})
    }

    return nil
}

/* WelcomeEmailMessage writes the username into the html part escaped; the address travels as the recipient, the door having admitted only an address the mailer parses back unchanged */
func WelcomeEmailMessage(user *entity.User) melodymailercontract.Message {
    return melodymailercontract.Message{
        From:    melodymailercontract.Address{Name: "Melody Shop", Email: "shop@example.com"},
        To:      []melodymailercontract.Address{{Email: user.Email}},
        Subject: WelcomeEmailSubject,
        Text:    "Hello " + user.Username + ",\n\nyour account is ready.\n",
        Html:    "<p>Hello " + html.EscapeString(user.Username) + ",</p><p>your account is ready.</p>",
    }
}
