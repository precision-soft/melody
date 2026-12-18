package messagehandler

import (
    "html"

    "github.com/precision-soft/melody/v4/.example/entity"
    "github.com/precision-soft/melody/v4/.example/message"
    "github.com/precision-soft/melody/v4/.example/repository"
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

const WelcomeEmailSubject = "Welcome to the Melody shop"

/* ErrWelcomeEmailInFlight fails a delivery whose message id another consumer is sending at that moment, so the consumer's policy redelivers it until the send is recorded or its claim is released */
var ErrWelcomeEmailInFlight = repository.ErrWelcomeEmailInFlight

/* HandleWelcomeEmail fails the message when the mailer refuses it, so the consumer's policy decides. */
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

    var deliveries repository.WelcomeEmailDeliveryRepository
    if "" != messageId {
        resolvedDeliveries, deliveriesErr := melodyruntime.FromRuntime[repository.WelcomeEmailDeliveryRepository](runtimeInstance, repository.ServiceWelcomeEmailDeliveryRepository)
        if nil != deliveriesErr {
            return melodyexception.MarkInfrastructureFailure(deliveriesErr)
        }

        deliveries = resolvedDeliveries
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

    send := func() error {
        _, sendErr := mailer.Send(runtimeInstance, WelcomeEmailMessage(user))

        return sendErr
    }

    if nil == deliveries {
        if sendErr := send(); nil != sendErr {
            return sendErr
        }
    } else {
        delivery, deliverErr := deliveries.Deliver(runtimeInstance, messageId, messageInstance.UserId, send)
        switch {
        case repository.WelcomeEmailSentNotRecorded == delivery:
            /* the mail is out, so a failed record is journalled rather than failing the message into a second send */
            if nil != logger {
                logger.Warning("the welcome email was sent but not recorded as sent", loggingcontract.Context{"userId": messageInstance.UserId, "error": deliverErr.Error()})
            }
        case nil != deliverErr:
            return deliverErr
        case repository.WelcomeEmailAlreadySent == delivery:
            return nil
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
