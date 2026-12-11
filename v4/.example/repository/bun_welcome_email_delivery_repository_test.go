package repository

import (
    "context"
    "errors"
    "strconv"
    "sync"
    "testing"
    "time"

    "github.com/precision-soft/melody/v4/.example/migration"
    "github.com/uptrace/bun"
)

func liveWelcomeEmailDeliveries(t *testing.T) (*bunWelcomeEmailDeliveryRepository, string) {
    t.Helper()

    database := openLiveCatalogDatabase(t)
    messageId := "melody-outbox-test-" + t.Name() + "-" + strconv.FormatInt(time.Now().UnixNano(), 10)
    t.Cleanup(func() {
        _, _ = database.NewDelete().TableExpr("?", bun.Ident(migration.WelcomeEmailDeliveryTableName)).Where("? = ?", bun.Ident("message_id"), messageId).Exec(context.Background())
    })

    return newBunWelcomeEmailDeliveryRepository(database), messageId
}

func TestBunWelcomeEmailDeliveryRepository_SendsOncePerMessageIdAndTheRecordIsTheDatabasesOnMySql(t *testing.T) {
    deliveries, messageId := liveWelcomeEmailDeliveries(t)

    sends := 0
    send := func() error {
        sends++

        return nil
    }

    for attempt, expected := range []WelcomeEmailDelivery{WelcomeEmailSent, WelcomeEmailAlreadySent, WelcomeEmailAlreadySent} {
        delivery, deliverErr := deliveries.Deliver(exampleTestRuntime(), messageId, "user-7", send)
        if nil != deliverErr || expected != delivery {
            t.Fatalf("delivery %d: expected %d, got %d and %v", attempt, expected, delivery, deliverErr)
        }
    }

    if 1 != sends {
        t.Fatalf("expected one send for the message id, got %d", sends)
    }

    count, countErr := deliveries.database.NewSelect().TableExpr("?", bun.Ident(migration.WelcomeEmailDeliveryTableName)).Where("? = ?", bun.Ident("message_id"), messageId).Count(context.Background())
    if nil != countErr || 1 != count {
        t.Fatalf("expected one delivery row, got %d and %v", count, countErr)
    }
}

func TestBunWelcomeEmailDeliveryRepository_AFailedSendLeavesTheIdFreeForTheRedeliveryOnMySql(t *testing.T) {
    deliveries, messageId := liveWelcomeEmailDeliveries(t)

    refusal := errors.New("smtp refused")
    if _, deliverErr := deliveries.Deliver(exampleTestRuntime(), messageId, "user-7", func() error { return refusal }); false == errors.Is(deliverErr, refusal) {
        t.Fatalf("expected the send failure answered, got %v", deliverErr)
    }

    sends := 0
    if delivery, deliverErr := deliveries.Deliver(exampleTestRuntime(), messageId, "user-7", func() error { sends++; return nil }); nil != deliverErr || WelcomeEmailSent != delivery || 1 != sends {
        t.Fatalf("expected the redelivery sent, got %d, %v and %d sends", delivery, deliverErr, sends)
    }
}

func TestBunWelcomeEmailDeliveryRepository_TwoConsumersOfOneIdSendItOnceOnMySql(t *testing.T) {
    deliveries, messageId := liveWelcomeEmailDeliveries(t)

    firstSending := make(chan struct{})
    releaseFirst := make(chan struct{})

    var mutex sync.Mutex
    sends := 0

    var waitGroup sync.WaitGroup
    waitGroup.Add(1)

    var firstDelivery WelcomeEmailDelivery
    var firstErr error
    go func() {
        defer waitGroup.Done()

        firstDelivery, firstErr = deliveries.Deliver(exampleTestRuntime(), messageId, "user-7", func() error {
            mutex.Lock()
            sends++
            mutex.Unlock()

            close(firstSending)
            <-releaseFirst

            return nil
        })
    }()

    <-firstSending

    /* the second consumer's insert waits on the key the first holds until the first commits */
    time.AfterFunc(200*time.Millisecond, func() { close(releaseFirst) })

    secondDelivery, secondErr := deliveries.Deliver(exampleTestRuntime(), messageId, "user-7", func() error {
        mutex.Lock()
        sends++
        mutex.Unlock()

        return nil
    })

    waitGroup.Wait()

    if nil != firstErr || WelcomeEmailSent != firstDelivery {
        t.Fatalf("expected the first consumer to send, got %d and %v", firstDelivery, firstErr)
    }

    if nil != secondErr || WelcomeEmailAlreadySent != secondDelivery || 1 != sends {
        t.Fatalf("expected the second consumer to read the id sent, got %d, %v and %d sends", secondDelivery, secondErr, sends)
    }
}
