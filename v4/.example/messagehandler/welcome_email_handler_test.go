package messagehandler

import (
    "bytes"
    "context"
    "errors"
    "strings"
    "testing"
    "time"

    "github.com/precision-soft/melody/v4/.example/entity"
    "github.com/precision-soft/melody/v4/.example/message"
    "github.com/precision-soft/melody/v4/.example/repository"
    melodybound "github.com/precision-soft/melody/v4/bound"
    melodycache "github.com/precision-soft/melody/v4/cache"
    melodycachecontract "github.com/precision-soft/melody/v4/cache/contract"
    melodycontainer "github.com/precision-soft/melody/v4/container"
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
    melodyruntime "github.com/precision-soft/melody/v4/container/runtime"
    melodyexception "github.com/precision-soft/melody/v4/exception"
    melodylogging "github.com/precision-soft/melody/v4/logging"
    melodyloggingcontract "github.com/precision-soft/melody/v4/logging/contract"
    melodymailer "github.com/precision-soft/melody/v4/mailer"
    melodymailercontract "github.com/precision-soft/melody/v4/mailer/contract"
    melodymessagebus "github.com/precision-soft/melody/v4/messagebus"
    melodymessagebuscontract "github.com/precision-soft/melody/v4/messagebus/contract"
)

type recordingTransport struct {
    sent    []melodymailercontract.Message
    sendErr error
}

func (instance *recordingTransport) Send(_ melodycontainercontract.Runtime, messageInstance melodymailercontract.Message) (melodymailercontract.Receipt, error) {
    if nil != instance.sendErr {
        return melodymailercontract.Receipt{}, instance.sendErr
    }

    instance.sent = append(instance.sent, messageInstance)

    return melodymailercontract.Receipt{}, nil
}

type directoryUserRepository struct {
    repository.UserRepository
    users   map[string]*entity.User
    findErr error
}

func (instance *directoryUserRepository) FindById(_ melodycontainercontract.Runtime, id string) (*entity.User, bool, error) {
    if nil != instance.findErr {
        return nil, false, instance.findErr
    }

    user, found := instance.users[id]

    return user, found, nil
}

type welcomeFixture struct {
    transport        melodymailercontract.Transport
    cache            melodycachecontract.Cache
    applicationCache melodycachecontract.Cache
    directory        *directoryUserRepository
    journal          *bytes.Buffer
}

func newWelcomeFixture(transport melodymailercontract.Transport, cacheInstance melodycachecontract.Cache) *welcomeFixture {
    return &welcomeFixture{
        transport: transport,
        cache:     cacheInstance,
        directory: &directoryUserRepository{users: map[string]*entity.User{"user-7": entity.NewUser("user-7", "ada", "ada@example.test", "digest", []string{entity.RoleUser})}},
        journal:   &bytes.Buffer{},
    }
}

func (instance *welcomeFixture) runtime(t *testing.T) melodycontainercontract.Runtime {
    t.Helper()

    containerInstance := melodycontainer.NewContainer(melodycontainer.ContainerConfig{})
    if nil != instance.cache {
        deliveries := repository.NewCacheWelcomeEmailDeliveryRepository(instance.cache)
        melodycontainer.MustRegister[repository.WelcomeEmailDeliveryRepository](containerInstance, repository.ServiceWelcomeEmailDeliveryRepository, func(melodycontainercontract.Resolver) (repository.WelcomeEmailDeliveryRepository, error) {
            return deliveries, nil
        }, melodycontainer.RegisterOptions{})
    }
    if nil != instance.applicationCache {
        melodycontainer.MustRegister[melodycachecontract.Cache](containerInstance, melodycache.ServiceCache, func(melodycontainercontract.Resolver) (melodycachecontract.Cache, error) {
            return instance.applicationCache, nil
        }, melodycontainer.RegisterOptions{})
    }
    melodycontainer.MustRegister[repository.UserRepository](containerInstance, repository.ServiceUserRepository, func(melodycontainercontract.Resolver) (repository.UserRepository, error) {
        return instance.directory, nil
    }, melodycontainer.RegisterOptions{})
    melodycontainer.MustRegister[melodyloggingcontract.Logger](containerInstance, melodylogging.ServiceLogger, func(melodycontainercontract.Resolver) (melodyloggingcontract.Logger, error) {
        return melodylogging.NewJsonLogger(instance.journal, melodylogging.JsonLoggerConfig{MinLevel: melodyloggingcontract.LevelDebug}), nil
    }, melodycontainer.RegisterOptions{})
    t.Cleanup(func() { _ = containerInstance.CloseWithContext(context.Background()) })

    if nil != instance.transport {
        mailer := melodymailer.NewManager(instance.transport, melodymailer.ManagerConfig{})
        melodycontainer.MustRegister[melodymailercontract.Mailer](containerInstance, melodymailer.ServiceMailer, func(melodycontainercontract.Resolver) (melodymailercontract.Mailer, error) {
            return mailer, nil
        }, melodycontainer.RegisterOptions{})
    }

    return melodyruntime.NewRun(context.Background(), containerInstance.NewScope())
}

func newInMemoryCache(t *testing.T) melodycachecontract.Cache {
    t.Helper()

    cacheInstance := melodycache.NewManager(melodycache.NewInMemoryBackend(melodycache.InMemoryBackendConfig{}), melodycache.NewJsonSerializer(), melodycache.ManagerConfig{OwnsBackend: true})
    t.Cleanup(func() { _ = cacheInstance.CloseWithContext(context.Background()) })

    return cacheInstance
}

func envelopeWithMessageId(messageInstance message.WelcomeEmail, messageId string) melodymessagebuscontract.Envelope {
    return melodymessagebus.NewEnvelope(messageInstance, []melodymessagebuscontract.Stamp{melodymessagebus.MessageIdStamp{MessageId: messageId}})
}

func TestHandleWelcomeEmail_SendsTheMailThroughTheMailer(t *testing.T) {
    transport := &recordingTransport{}

    if handleErr := HandleWelcomeEmail(newWelcomeFixture(transport, nil).runtime(t), message.WelcomeEmail{UserId: "user-7"}, nil); nil != handleErr {
        t.Fatalf("handle: %v", handleErr)
    }

    if 1 != len(transport.sent) || 1 != len(transport.sent[0].To) || "ada@example.test" != transport.sent[0].To[0].Email {
        t.Fatalf("expected one mail to the account's address, got %+v", transport.sent)
    }
}

func TestHandleWelcomeEmail_AnAccountChangedBeforeTheRelaySendsToItsCurrentAddressAndName(t *testing.T) {
    transport := &recordingTransport{}
    fixture := newWelcomeFixture(transport, nil)
    fixture.directory.users["user-8"] = entity.NewUser("user-8", "grace-renamed", "grace2@example.test", "digest", []string{entity.RoleUser})

    if handleErr := HandleWelcomeEmail(fixture.runtime(t), message.WelcomeEmail{UserId: "user-8"}, nil); nil != handleErr {
        t.Fatalf("handle: %v", handleErr)
    }

    if 1 != len(transport.sent) || "grace2@example.test" != transport.sent[0].To[0].Email || false == strings.Contains(transport.sent[0].Text, "grace-renamed") {
        t.Fatalf("expected one mail to the account's current address and name, got %+v", transport.sent)
    }
}

func TestHandleWelcomeEmail_AnAccountDeletedBeforeTheRelayIsAcknowledgedWithOneJournalLineAndNoMail(t *testing.T) {
    transport := &recordingTransport{}
    fixture := newWelcomeFixture(transport, newInMemoryCache(t))
    delete(fixture.directory.users, "user-7")
    welcome := message.WelcomeEmail{UserId: "user-7"}

    if handleErr := HandleWelcomeEmail(fixture.runtime(t), welcome, envelopeWithMessageId(welcome, "melody-outbox-41")); nil != handleErr {
        t.Fatalf("expected the message acknowledged, got %v", handleErr)
    }

    if 0 != len(transport.sent) || 1 != strings.Count(fixture.journal.String(), "the welcome email's account no longer exists") {
        t.Fatalf("expected no mail and one journal line, got %d mails and %q", len(transport.sent), fixture.journal.String())
    }
}

func TestHandleWelcomeEmail_AFailedAccountLookupFailsTheMessageAsTheRepositoryAnsweredItBeforeSending(t *testing.T) {
    lookupErr := errors.New("the account does not decode")

    for _, findErr := range []error{lookupErr, melodyexception.MarkInfrastructureFailure(lookupErr)} {
        transport := &recordingTransport{}
        fixture := newWelcomeFixture(transport, nil)
        fixture.directory.findErr = findErr

        handleErr := HandleWelcomeEmail(fixture.runtime(t), message.WelcomeEmail{UserId: "user-7"}, nil)
        if false == errors.Is(handleErr, lookupErr) || melodyexception.IsInfrastructureFailure(findErr) != melodyexception.IsInfrastructureFailure(handleErr) || 0 != len(transport.sent) {
            t.Fatalf("expected %v answered as it came and no mail, got %v and %d mails", findErr, handleErr, len(transport.sent))
        }
    }
}

func TestHandleWelcomeEmail_AFailedSendFailsTheMessageAndReleasesItsClaimForTheRedelivery(t *testing.T) {
    sendErr := errors.New("smtp refused")
    transport := &recordingTransport{sendErr: sendErr}
    runtimeInstance := newWelcomeFixture(transport, newInMemoryCache(t)).runtime(t)
    welcome := message.WelcomeEmail{UserId: "user-7"}

    if handleErr := HandleWelcomeEmail(runtimeInstance, welcome, envelopeWithMessageId(welcome, "melody-outbox-41")); false == errors.Is(handleErr, sendErr) {
        t.Fatalf("expected the send failure answered, got %v", handleErr)
    }

    transport.sendErr = nil
    if handleErr := HandleWelcomeEmail(runtimeInstance, welcome, envelopeWithMessageId(welcome, "melody-outbox-41")); nil != handleErr || 1 != len(transport.sent) {
        t.Fatalf("expected the redelivery sent once, got %v and %d mails", handleErr, len(transport.sent))
    }
}

func TestHandleWelcomeEmail_AMissingMailerFailsTheMessageAndIsNotAnOutage(t *testing.T) {
    if handleErr := HandleWelcomeEmail(newWelcomeFixture(nil, nil).runtime(t), message.WelcomeEmail{UserId: "user-7"}, nil); nil == handleErr || true == melodyexception.IsInfrastructureFailure(handleErr) {
        t.Fatalf("expected a failure that is not an outage, got %v", handleErr)
    }
}

func TestHandleWelcomeEmail_ARedeliveryOfAMessageIdAlreadySentSendsNoSecondMail(t *testing.T) {
    transport := &recordingTransport{}
    runtimeInstance := newWelcomeFixture(transport, newInMemoryCache(t)).runtime(t)
    welcome := message.WelcomeEmail{UserId: "user-7"}

    for delivery := 0; delivery < 2; delivery++ {
        if handleErr := HandleWelcomeEmail(runtimeInstance, welcome, envelopeWithMessageId(welcome, "melody-outbox-41")); nil != handleErr {
            t.Fatalf("delivery %d: %v", delivery, handleErr)
        }
    }

    if handleErr := HandleWelcomeEmail(runtimeInstance, welcome, envelopeWithMessageId(welcome, "melody-outbox-42")); nil != handleErr {
        t.Fatalf("another message: %v", handleErr)
    }

    if 2 != len(transport.sent) {
        t.Fatalf("expected one mail per message id, got %d", len(transport.sent))
    }
}

func TestHandleWelcomeEmail_AMessageIdAnotherConsumerIsSendingFailsInFlightWithoutAMail(t *testing.T) {
    transport := &recordingTransport{}
    cacheInstance := newInMemoryCache(t)
    runtimeInstance := newWelcomeFixture(transport, cacheInstance).runtime(t)
    welcome := message.WelcomeEmail{UserId: "user-7"}

    if _, claimErr := cacheInstance.Increment(runtimeInstance, "claim:melody-outbox-41", 1, melodycachecontract.CounterOptions{Ttl: melodybound.Of(time.Minute)}); nil != claimErr {
        t.Fatalf("claim: %v", claimErr)
    }

    if handleErr := HandleWelcomeEmail(runtimeInstance, welcome, envelopeWithMessageId(welcome, "melody-outbox-41")); false == errors.Is(handleErr, ErrWelcomeEmailInFlight) || 0 != len(transport.sent) {
        t.Fatalf("expected the delivery failed in flight and no mail, got %v and %d mails", handleErr, len(transport.sent))
    }
}

func TestHandleWelcomeEmail_AMissingSentRecordFailsTheMessageBeforeSendingAndIsNotAnOutage(t *testing.T) {
    transport := &recordingTransport{}
    welcome := message.WelcomeEmail{UserId: "user-7"}

    handleErr := HandleWelcomeEmail(newWelcomeFixture(transport, nil).runtime(t), welcome, envelopeWithMessageId(welcome, "melody-outbox-41"))
    if nil == handleErr || true == melodyexception.IsInfrastructureFailure(handleErr) || 0 != len(transport.sent) {
        t.Fatalf("expected a failure that is not an outage and no mail, got %v and %d mails", handleErr, len(transport.sent))
    }
}

type unreachableHasCache struct {
    melodycachecontract.Cache
}

func (instance *unreachableHasCache) Has(melodycontainercontract.Runtime, string) (bool, error) {
    return false, errors.New("cache unreachable")
}

func TestHandleWelcomeEmail_AFailedSentLookupFailsTheMessageAsAnOutageBeforeSending(t *testing.T) {
    transport := &recordingTransport{}
    welcome := message.WelcomeEmail{UserId: "user-7"}

    handleErr := HandleWelcomeEmail(newWelcomeFixture(transport, &unreachableHasCache{}).runtime(t), welcome, envelopeWithMessageId(welcome, "melody-outbox-41"))
    if false == melodyexception.IsInfrastructureFailure(handleErr) || 0 != len(transport.sent) {
        t.Fatalf("expected an outage and no mail, got %v and %d mails", handleErr, len(transport.sent))
    }
}

type unrecordableCache struct {
    melodycachecontract.Cache
}

func (instance *unrecordableCache) Set(melodycontainercontract.Runtime, string, any, melodybound.Duration, melodycachecontract.SetOptions) error {
    return errors.New("cache refused the write")
}

func TestHandleWelcomeEmail_AMailSentButNotRecordedIsAcknowledgedWithAWarning(t *testing.T) {
    transport := &recordingTransport{}
    fixture := newWelcomeFixture(transport, &unrecordableCache{Cache: newInMemoryCache(t)})
    welcome := message.WelcomeEmail{UserId: "user-7"}

    if handleErr := HandleWelcomeEmail(fixture.runtime(t), welcome, envelopeWithMessageId(welcome, "melody-outbox-41")); nil != handleErr {
        t.Fatalf("expected the sent message acknowledged, got %v", handleErr)
    }

    if 1 != len(transport.sent) || 1 != strings.Count(fixture.journal.String(), "the welcome email was sent but not recorded as sent") {
        t.Fatalf("expected one mail and one warning, got %d mails and %q", len(transport.sent), fixture.journal.String())
    }
}

func TestHandleWelcomeEmail_TheSentMarkOutlivesAClearOfTheApplicationsCache(t *testing.T) {
    transport := &recordingTransport{}
    fixture := newWelcomeFixture(transport, newInMemoryCache(t))
    fixture.applicationCache = newInMemoryCache(t)
    runtimeInstance := fixture.runtime(t)
    welcome := message.WelcomeEmail{UserId: "user-7"}

    if handleErr := HandleWelcomeEmail(runtimeInstance, welcome, envelopeWithMessageId(welcome, "melody-outbox-41")); nil != handleErr {
        t.Fatalf("first delivery: %v", handleErr)
    }

    /* example:cache:clear and a deploy that changed the layout token both leave the application's cache without the welcome email store's keys */
    if clearErr := fixture.applicationCache.Clear(runtimeInstance); nil != clearErr {
        t.Fatalf("clear: %v", clearErr)
    }

    if handleErr := HandleWelcomeEmail(runtimeInstance, welcome, envelopeWithMessageId(welcome, "melody-outbox-41")); nil != handleErr {
        t.Fatalf("redelivery: %v", handleErr)
    }

    if 1 != len(transport.sent) {
        t.Fatalf("expected the redelivery after the clear acknowledged without a second mail, got %d mails", len(transport.sent))
    }
}

func TestWelcomeEmailMessage_EscapesTheUsernameInTheHtmlPart(t *testing.T) {
    mail := WelcomeEmailMessage(entity.NewUser("user-7", "<b>ada</b> & co", "ada@example.test", "digest", []string{entity.RoleUser}))

    if false == strings.Contains(mail.Html, "&lt;b&gt;ada&lt;/b&gt; &amp; co") || true == strings.Contains(mail.Html, "<b>ada") {
        t.Fatalf("expected the username escaped in the html part, got %q", mail.Html)
    }

    if false == strings.Contains(mail.Text, "<b>ada</b> & co") || "ada@example.test" != mail.To[0].Email || WelcomeEmailSubject != mail.Subject {
        t.Fatalf("expected the plain part, the recipient and the subject as given, got %+v", mail)
    }
}
