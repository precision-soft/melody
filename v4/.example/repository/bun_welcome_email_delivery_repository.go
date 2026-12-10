package repository

import (
    "errors"
    "time"

    mysqldriver "github.com/go-sql-driver/mysql"
    melodybunorm "github.com/precision-soft/melody/integrations/bunorm/v4"
    melodymysql "github.com/precision-soft/melody/integrations/bunorm/mysql/v4"
    "github.com/precision-soft/melody/v4/.example/migration"
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
    melodyexception "github.com/precision-soft/melody/v4/exception"
    "github.com/uptrace/bun"
)

type welcomeEmailDeliveryRow struct {
    bun.BaseModel `bun:"table:melody_example_v4_welcome_email_delivery,alias:welcome_email_delivery"`

    MessageId string    `bun:"message_id,pk"`
    UserId    string    `bun:"user_id,notnull"`
    SentAt    time.Time `bun:"sent_at,notnull"`
}

func newBunWelcomeEmailDeliveryRepository(database *bun.DB) *bunWelcomeEmailDeliveryRepository {
    return &bunWelcomeEmailDeliveryRepository{database: database}
}

type bunWelcomeEmailDeliveryRepository struct {
    database *bun.DB
}

/* errWelcomeEmailRecorded rolls back the transaction of an id already recorded */
var errWelcomeEmailRecorded = errors.New("the welcome email of this message is recorded as sent")

/* Deliver inserts the id's row and sends inside one transaction, so a failed send rolls the row back. */
func (instance *bunWelcomeEmailDeliveryRepository) Deliver(runtimeInstance melodycontainercontract.Runtime, messageId string, userId string, send func() error) (WelcomeEmailDelivery, error) {
    sent := false

    txErr := melodybunorm.RunInTransaction(runtimeInstance, instance.database, melodybunorm.TransactionOptions{}, func(transactionRuntime melodycontainercontract.Runtime) error {
        ctx := transactionRuntime.Context()
        tx := melodybunorm.Executor(transactionRuntime, instance.database)

        row := &welcomeEmailDeliveryRow{MessageId: messageId, UserId: userId, SentAt: kernelNow(runtimeInstance).UTC()}
        if _, insertErr := tx.NewInsert().Model(row).ModelTableExpr("?", bun.Ident(migration.WelcomeEmailDeliveryTableName)).Exec(ctx); nil != insertErr {
            if true == melodymysql.IsDuplicateKey(insertErr) {
                return errWelcomeEmailRecorded
            }

            if true == isLockWaitRefusal(insertErr) {
                return ErrWelcomeEmailInFlight
            }

            return melodyexception.MarkInfrastructureFailure(insertErr)
        }

        if sendErr := send(); nil != sendErr {
            return sendErr
        }
        sent = true

        return nil
    })

    switch {
    case nil == txErr:
        return WelcomeEmailSent, nil
    case true == errors.Is(txErr, errWelcomeEmailRecorded):
        return WelcomeEmailAlreadySent, nil
    case true == sent:
        /* the commit failed after the mail went out */
        return WelcomeEmailSentNotRecorded, txErr
    }

    return WelcomeEmailSent, txErr
}

/* isLockWaitRefusal reads the lock wait timeout and the deadlock a concurrent consumer's open transaction answers */
func isLockWaitRefusal(err error) bool {
    var mysqlErr *mysqldriver.MySQLError
    if true == errors.As(err, &mysqlErr) {
        return 1205 == mysqlErr.Number || 1213 == mysqlErr.Number
    }

    return false
}
