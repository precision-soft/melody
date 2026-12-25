package twofactor

import (
    "context"
    "crypto/subtle"
    "database/sql"
    "encoding/json"
    "errors"
    "strings"
    "time"

    mysqldriver "github.com/go-sql-driver/mysql"
    melodybunorm "github.com/precision-soft/melody/integrations/bunorm/v4"
    melodyencrypt "github.com/precision-soft/melody/integrations/bunorm/v4/encrypt"
    melodyclock "github.com/precision-soft/melody/v4/clock"
    clockcontract "github.com/precision-soft/melody/v4/clock/contract"
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
    melodyruntime "github.com/precision-soft/melody/v4/container/runtime"
    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
    melodysecuritycontract "github.com/precision-soft/melody/v4/security/contract"
    "github.com/precision-soft/melody/v4/security/totp"
    bun "github.com/uptrace/bun"
)

type SecretColumn struct {
    melodyencrypt.DefaultCipherReference
}

func (instance SecretColumn) SealBinding() string {
    return "melody_example_v4_two_factor.secret"
}

type RecoveryCodesColumn struct {
    melodyencrypt.DefaultCipherReference
}

func (instance RecoveryCodesColumn) SealBinding() string {
    return "melody_example_v4_two_factor.recovery_codes"
}

type PendingSecretColumn struct {
    melodyencrypt.DefaultCipherReference
}

func (instance PendingSecretColumn) SealBinding() string {
    return "melody_example_v4_two_factor_pending.secret"
}

type PendingRecoveryCodesColumn struct {
    melodyencrypt.DefaultCipherReference
}

func (instance PendingRecoveryCodesColumn) SealBinding() string {
    return "melody_example_v4_two_factor_pending.recovery_codes"
}

func SealBindings() []melodyencrypt.SealBindingConfig {
    return []melodyencrypt.SealBindingConfig{
        {Reference: SecretColumn{}},
        {Reference: RecoveryCodesColumn{}},
        {Reference: PendingSecretColumn{}},
        {Reference: PendingRecoveryCodesColumn{}},
    }
}

type Enrollment struct {
    bun.BaseModel `bun:"table:melody_example_v4_two_factor"`

    UserIdentifier string                                                `bun:"user_identifier,pk"`
    Secret         melodyencrypt.EncryptedStringFor[SecretColumn]        `bun:"secret,type:varbinary(512),notnull"`
    RecoveryCodes  melodyencrypt.EncryptedStringFor[RecoveryCodesColumn] `bun:"recovery_codes,type:varbinary(2048),notnull"`
    CreatedAt      time.Time                                             `bun:"created_at,notnull"`
}

type PendingEnrollment struct {
    bun.BaseModel `bun:"table:melody_example_v4_two_factor_pending"`

    UserIdentifier string                                                       `bun:"user_identifier,pk"`
    Secret         melodyencrypt.EncryptedStringFor[PendingSecretColumn]        `bun:"secret,type:varbinary(512),notnull"`
    RecoveryCodes  melodyencrypt.EncryptedStringFor[PendingRecoveryCodesColumn] `bun:"recovery_codes,type:varbinary(2048),notnull"`
    ReplacesFactor bool                                                         `bun:"replaces_factor,notnull"`
    CreatedAt      time.Time                                                    `bun:"created_at,notnull"`
}

const DefaultPendingEnrollmentLifetime = 15 * time.Minute

type StoreConfig struct {
    Clock                     clockcontract.Clock
    PendingEnrollmentLifetime time.Duration
    ChangeRecord              ChangeRecord
}

type Change string

const (
    ChangeFactorEnrolled       Change = "factorEnrolled"
    ChangeFactorReplaced       Change = "factorReplaced"
    ChangeRecoveryCodeRedeemed Change = "recoveryCodeRedeemed"
)

type ChangeRecord func(transactionRuntime melodycontainercontract.Runtime, userIdentifier string, change Change) error

func NewStore(database *bun.DB, config StoreConfig) *Store {
    clockInstance, clockErr := melodyclock.ResolveOptionalClock(config.Clock, "two-factor store", "StoreConfig.Clock")
    if nil != clockErr {
        exception.Panic(exception.FromError(clockErr))
    }

    pendingLifetime := config.PendingEnrollmentLifetime
    if 0 == pendingLifetime {
        pendingLifetime = DefaultPendingEnrollmentLifetime
    }

    if time.Second > pendingLifetime {
        exception.Panic(
            exception.NewError(
                "the pending enrollment lifetime is under one second",
                exceptioncontract.Context{"field": "StoreConfig.PendingEnrollmentLifetime", "lifetime": pendingLifetime.String()},
                nil,
            ),
        )
    }

    return &Store{database: database, clock: clockInstance, pendingLifetime: pendingLifetime, changeRecord: config.ChangeRecord}
}

const ServiceStore = "service.example.two_factor_store"

type StoreSource func(runtimeInstance melodycontainercontract.Runtime) (*Store, error)

func StoreFromRuntime(runtimeInstance melodycontainercontract.Runtime) (*Store, error) {
    store, storeErr := melodyruntime.FromRuntime[*Store](runtimeInstance, ServiceStore)
    if nil != storeErr {
        return nil, storeErr
    }

    if nil == store {
        return nil, exception.NewError("the two-factor store resolved to nothing", nil, nil)
    }

    return store, nil
}

type Store struct {
    database        *bun.DB
    clock           clockcontract.Clock
    pendingLifetime time.Duration
    changeRecord    ChangeRecord
}

func (instance *Store) record(transactionRuntime melodycontainercontract.Runtime, userIdentifier string, change Change) error {
    if nil == instance.changeRecord {
        return nil
    }

    return instance.changeRecord(transactionRuntime, userIdentifier, change)
}

func (instance *Store) Clock() clockcontract.Clock {
    return instance.clock
}

func (instance *Store) Enroll(
    ctx context.Context,
    userIdentifier string,
    issuer string,
    replacesFactor bool,
) (string, string, []string, error) {
    pending, secret, uri, recoveryCodes, buildErr := instance.newPendingEnrollment(userIdentifier, issuer, replacesFactor)
    if nil != buildErr {
        return "", "", nil, buildErr
    }

    if _, purgeErr := instance.database.NewDelete().Model((*PendingEnrollment)(nil)).Where("created_at <= ?", instance.pendingCutoff()).Exec(ctx); nil != purgeErr {
        return "", "", nil, purgeErr
    }

    if _, insertErr := enrollmentUpsert(instance.database, pending).Set("replaces_factor = VALUES(replaces_factor)").Exec(ctx); nil != insertErr {
        return "", "", nil, insertErr
    }

    return secret, uri, recoveryCodes, nil
}

func (instance *Store) EnrollReplacingWithRecoveryCode(
    runtimeInstance melodycontainercontract.Runtime,
    userIdentifier string,
    issuer string,
    recoveryCode string,
) (string, string, []string, bool, error) {
    pending, secret, uri, recoveryCodes, buildErr := instance.newPendingEnrollment(userIdentifier, issuer, true)
    if nil != buildErr {
        return "", "", nil, false, buildErr
    }

    if _, purgeErr := instance.database.NewDelete().Model((*PendingEnrollment)(nil)).Where("created_at <= ?", instance.pendingCutoff()).Exec(runtimeInstance.Context()); nil != purgeErr {
        return "", "", nil, false, purgeErr
    }

    redeemed := false
    txErr := melodybunorm.RunInTransaction(
        runtimeInstance,
        instance.database,
        melodybunorm.TransactionOptions{},
        func(transactionRuntime melodycontainercontract.Runtime) error {
            var redeemErr error
            redeemed, redeemErr = instance.redeemRecoveryCodeWithin(transactionRuntime, userIdentifier, recoveryCode)
            if nil != redeemErr || false == redeemed {
                return redeemErr
            }

            _, insertErr := enrollmentUpsert(melodybunorm.Executor(transactionRuntime, instance.database), pending).Set("replaces_factor = VALUES(replaces_factor)").Exec(transactionRuntime.Context())

            return insertErr
        },
    )
    if nil != txErr {
        return "", "", nil, false, txErr
    }

    if false == redeemed {
        return "", "", nil, false, nil
    }

    return secret, uri, recoveryCodes, true, nil
}

func (instance *Store) newPendingEnrollment(
    userIdentifier string,
    issuer string,
    replacesFactor bool,
) (*PendingEnrollment, string, string, []string, error) {
    secret, secretErr := totp.GenerateSecret()
    if nil != secretErr {
        return nil, "", "", nil, secretErr
    }

    uri, uriErr := totp.OtpauthUri(issuer, userIdentifier, secret, totp.Options{})
    if nil != uriErr {
        return nil, "", "", nil, uriErr
    }

    recoveryCodes, recoveryErr := totp.GenerateRecoveryCodes(0)
    if nil != recoveryErr {
        return nil, "", "", nil, recoveryErr
    }

    encodedCodes, marshalErr := json.Marshal(recoveryCodes)
    if nil != marshalErr {
        return nil, "", "", nil, marshalErr
    }

    pending := &PendingEnrollment{
        UserIdentifier: userIdentifier,
        Secret:         melodyencrypt.EncryptedStringFor[PendingSecretColumn](secret),
        RecoveryCodes:  melodyencrypt.EncryptedStringFor[PendingRecoveryCodesColumn](encodedCodes),
        ReplacesFactor: replacesFactor,
        CreatedAt:      instance.clock.Now().UTC(),
    }

    return pending, secret, uri, recoveryCodes, nil
}

func (instance *Store) FindPendingSecret(ctx context.Context, userIdentifier string) (string, bool, error) {
    cutoff := instance.pendingCutoff()
    if purgeErr := deleteExpiredPending(ctx, instance.database, userIdentifier, cutoff); nil != purgeErr {
        return "", false, purgeErr
    }

    pending := &PendingEnrollment{}

    selectErr := instance.database.NewSelect().Model(pending).Where("user_identifier = ?", userIdentifier).Where("created_at > ?", cutoff).Limit(1).Scan(ctx)
    if nil != selectErr {
        if true == errors.Is(selectErr, sql.ErrNoRows) {
            return "", false, nil
        }

        return "", false, selectErr
    }

    return string(pending.Secret), true, nil
}

type ConfirmOutcome int

const (
    ConfirmMoved ConfirmOutcome = iota
    ConfirmNothingPending
    ConfirmReplaced
    ConfirmFactorBecameActive
)

func (instance *Store) ConfirmEnrollment(runtimeInstance melodycontainercontract.Runtime, userIdentifier string, verifiedSecret string) (ConfirmOutcome, error) {
    outcome := ConfirmNothingPending

    txErr := melodybunorm.RunInTransaction(runtimeInstance, instance.database, melodybunorm.TransactionOptions{}, func(transactionRuntime melodycontainercontract.Runtime) error {
        ctx := transactionRuntime.Context()
        tx := melodybunorm.Executor(transactionRuntime, instance.database)

        /* the active factor before the pending row, the order EnrollReplacingWithRecoveryCode takes, so neither waits on the other */
        var activeIdentifier string
        activeErr := tx.NewSelect().Table("melody_example_v4_two_factor").Column("user_identifier").Where("user_identifier = ?", userIdentifier).For("UPDATE").Limit(1).Scan(ctx, &activeIdentifier)
        if nil != activeErr && false == errors.Is(activeErr, sql.ErrNoRows) {
            return activeErr
        }

        factorActive := nil == activeErr

        cutoff := instance.pendingCutoff()
        if purgeErr := deleteExpiredPending(ctx, tx, userIdentifier, cutoff); nil != purgeErr {
            return purgeErr
        }

        pending := &PendingEnrollment{}

        selectErr := tx.NewSelect().Model(pending).Where("user_identifier = ?", userIdentifier).Where("created_at > ?", cutoff).For("UPDATE").Limit(1).Scan(ctx)
        if nil != selectErr {
            if true == errors.Is(selectErr, sql.ErrNoRows) {
                return nil
            }

            return selectErr
        }

        if 1 != subtle.ConstantTimeCompare([]byte(pending.Secret), []byte(verifiedSecret)) {
            outcome = ConfirmReplaced

            return nil
        }

        if true == factorActive && false == pending.ReplacesFactor {
            outcome = ConfirmFactorBecameActive

            return nil
        }

        enrollment := &Enrollment{
            UserIdentifier: userIdentifier,
            Secret:         melodyencrypt.EncryptedStringFor[SecretColumn](string(pending.Secret)),
            RecoveryCodes:  melodyencrypt.EncryptedStringFor[RecoveryCodesColumn](string(pending.RecoveryCodes)),
            CreatedAt:      instance.clock.Now().UTC(),
        }

        if _, upsertErr := enrollmentUpsert(tx, enrollment).Exec(ctx); nil != upsertErr {
            return upsertErr
        }

        if _, deleteErr := tx.NewDelete().Model((*PendingEnrollment)(nil)).Where("user_identifier = ?", userIdentifier).Exec(ctx); nil != deleteErr {
            return deleteErr
        }

        change := ChangeFactorEnrolled
        if true == factorActive {
            change = ChangeFactorReplaced
        }

        if recordErr := instance.record(transactionRuntime, userIdentifier, change); nil != recordErr {
            return recordErr
        }

        outcome = ConfirmMoved

        return nil
    })
    if nil != txErr {
        return ConfirmNothingPending, txErr
    }

    return outcome, nil
}

func (instance *Store) EnrollmentState(ctx context.Context, userIdentifier string) (bool, bool, error) {
    enrolled, enrolledErr := instance.database.NewSelect().Table("melody_example_v4_two_factor").Where("user_identifier = ?", userIdentifier).Exists(ctx)
    if nil != enrolledErr {
        return false, false, enrolledErr
    }

    cutoff := instance.pendingCutoff()
    if purgeErr := deleteExpiredPending(ctx, instance.database, userIdentifier, cutoff); nil != purgeErr {
        return false, false, purgeErr
    }

    pending, pendingErr := instance.database.NewSelect().Table("melody_example_v4_two_factor_pending").Where("user_identifier = ?", userIdentifier).Where("created_at > ?", cutoff).Exists(ctx)
    if nil != pendingErr {
        return false, false, pendingErr
    }

    return enrolled, pending, nil
}

func (instance *Store) pendingCutoff() time.Time {
    return instance.clock.Now().UTC().Add(-instance.pendingLifetime)
}

func deleteExpiredPending(ctx context.Context, database bun.IDB, userIdentifier string, cutoff time.Time) error {
    _, deleteErr := database.NewDelete().Model((*PendingEnrollment)(nil)).Where("user_identifier = ?", userIdentifier).Where("created_at <= ?", cutoff).Exec(ctx)

    return deleteErr
}

func enrollmentUpsert(database bun.IDB, model any) *bun.InsertQuery {
    return database.
        NewInsert().
        Model(model).
        On("DUPLICATE KEY UPDATE").
        Set("secret = VALUES(secret)").
        Set("recovery_codes = VALUES(recovery_codes)").
        Set("created_at = VALUES(created_at)")
}

type RemovalRecord func(transactionRuntime melodycontainercontract.Runtime) error

func (instance *Store) DeleteEnrollment(
    runtimeInstance melodycontainercontract.Runtime,
    userIdentifier string,
    record RemovalRecord,
) (bool, error) {
    joinsAUnit := bun.IDB(instance.database) != melodybunorm.Executor(runtimeInstance, instance.database)

    /* either side of a first enrollment's confirmation can be the deadlock victim, rolled back whole, so the unit runs once more */
    for attempt := 0; ; attempt++ {
        removed, deleteErr := instance.deleteEnrollmentOnce(runtimeInstance, userIdentifier, record)
        if 0 == attempt && false == joinsAUnit && true == isDeadlockVictim(deleteErr) {
            continue
        }

        return removed, deleteErr
    }
}

func (instance *Store) deleteEnrollmentOnce(
    runtimeInstance melodycontainercontract.Runtime,
    userIdentifier string,
    record RemovalRecord,
) (bool, error) {
    removed := false

    txErr := melodybunorm.RunInTransaction(runtimeInstance, instance.database, melodybunorm.TransactionOptions{}, func(transactionRuntime melodycontainercontract.Runtime) error {
        ctx := transactionRuntime.Context()
        tx := melodybunorm.Executor(transactionRuntime, instance.database)

        /* the active factor before the pending row, the order ConfirmEnrollment locks them in */
        activeResult, deleteErr := enrollmentDelete(tx, userIdentifier).Exec(ctx)
        if nil != deleteErr {
            return deleteErr
        }

        pendingResult, pendingErr := tx.NewDelete().Model((*PendingEnrollment)(nil)).Where("user_identifier = ?", userIdentifier).Exec(ctx)
        if nil != pendingErr {
            return pendingErr
        }

        for _, result := range []sql.Result{pendingResult, activeResult} {
            affected, affectedErr := result.RowsAffected()
            if nil != affectedErr {
                return affectedErr
            }

            removed = removed || 0 < affected
        }

        if false == removed || nil == record {
            return nil
        }

        return record(transactionRuntime)
    })
    if nil != txErr {
        return false, txErr
    }

    return removed, nil
}

func isDeadlockVictim(err error) bool {
    var mysqlErr *mysqldriver.MySQLError

    return true == exception.ChainAs(err, &mysqlErr) && 1213 == mysqlErr.Number
}

func enrollmentDelete(database bun.IDB, userIdentifier string) *bun.DeleteQuery {
    return database.
        NewDelete().
        Model((*Enrollment)(nil)).
        Where("user_identifier = ?", userIdentifier)
}

func (instance *Store) FindTotpSecret(
    runtimeInstance melodycontainercontract.Runtime,
    userIdentifier string,
) (string, bool, error) {
    enrollment := &Enrollment{}

    selectErr := instance.database.NewSelect().
        Model(enrollment).
        Where("user_identifier = ?", userIdentifier).
        Limit(1).
        Scan(runtimeInstance.Context())
    if nil != selectErr {
        if true == errors.Is(selectErr, sql.ErrNoRows) {
            return "", false, nil
        }

        return "", false, selectErr
    }

    return string(enrollment.Secret), true, nil
}

func (instance *Store) RedeemRecoveryCode(
    runtimeInstance melodycontainercontract.Runtime,
    userIdentifier string,
    code string,
) (bool, error) {
    if "" == code {
        return false, nil
    }

    redeemed := false

    txErr := melodybunorm.RunInTransaction(
        runtimeInstance,
        instance.database,
        melodybunorm.TransactionOptions{},
        func(transactionRuntime melodycontainercontract.Runtime) error {
            var redeemErr error
            redeemed, redeemErr = instance.redeemRecoveryCodeWithin(transactionRuntime, userIdentifier, code)

            return redeemErr
        },
    )
    if nil != txErr {
        return false, txErr
    }

    return redeemed, nil
}

func (instance *Store) redeemRecoveryCodeWithin(
    transactionRuntime melodycontainercontract.Runtime,
    userIdentifier string,
    code string,
) (bool, error) {
    if "" == code {
        return false, nil
    }

    ctx := transactionRuntime.Context()
    tx := melodybunorm.Executor(transactionRuntime, instance.database)

    enrollment := &Enrollment{}

    selectErr := tx.NewSelect().
        Model(enrollment).
        Where("user_identifier = ?", userIdentifier).
        For("UPDATE").
        Limit(1).
        Scan(ctx)
    if nil != selectErr {
        if true == errors.Is(selectErr, sql.ErrNoRows) {
            return false, nil
        }

        return false, selectErr
    }

    var codes []string
    if unmarshalErr := json.Unmarshal([]byte(enrollment.RecoveryCodes), &codes); nil != unmarshalErr {
        return false, unmarshalErr
    }

    redeemed := false
    remaining := make([]string, 0, len(codes))
    for _, candidate := range codes {
        if true == recoveryCodeMatches(candidate, code) {
            redeemed = true

            continue
        }

        remaining = append(remaining, candidate)
    }

    if false == redeemed {
        return false, nil
    }

    encodedCodes, marshalErr := json.Marshal(remaining)
    if nil != marshalErr {
        return false, marshalErr
    }

    enrollment.RecoveryCodes = melodyencrypt.EncryptedStringFor[RecoveryCodesColumn](encodedCodes)

    if _, updateErr := tx.NewUpdate().
        Model(enrollment).
        Column("recovery_codes").
        WherePK().
        Exec(ctx); nil != updateErr {
        return false, updateErr
    }

    return true, instance.record(transactionRuntime, userIdentifier, ChangeRecoveryCodeRedeemed)
}

var _ melodysecuritycontract.TwoFactorEnrollmentStore = (*Store)(nil)
var _ melodysecuritycontract.TwoFactorRecoveryStore = (*Store)(nil)

func recoveryCodeMatches(candidate string, presented string) bool {
    return 1 == subtle.ConstantTimeCompare([]byte(canonicalRecoveryCode(candidate)), []byte(canonicalRecoveryCode(presented)))
}

func canonicalRecoveryCode(code string) string {
    return strings.NewReplacer(" ", "", "-", "").Replace(strings.ToLower(code))
}
