package twofactor

import (
    "context"
    "crypto/subtle"
    "database/sql"
    "encoding/json"
    "errors"
    "strings"
    "time"

    melodyencrypt "github.com/precision-soft/melody/integrations/bunorm/v3/encrypt"
    melodycontainer "github.com/precision-soft/melody/v3/container"
    "github.com/precision-soft/melody/v3/exception"
    melodyruntimecontract "github.com/precision-soft/melody/v3/runtime/contract"
    melodysecuritycontract "github.com/precision-soft/melody/v3/security/contract"
    "github.com/precision-soft/melody/v3/security/totp"
    bun "github.com/uptrace/bun"
)

/* Enrollment is a user's TOTP second factor, its secret and its recovery codes, an encrypted JSON array, encrypted at rest through bunorm's EncryptedString. */
type Enrollment struct {
    bun.BaseModel `bun:"table:melody_example_v3_two_factor"`

    UserIdentifier string                        `bun:"user_identifier,pk"`
    Secret         melodyencrypt.EncryptedString `bun:"secret,type:varbinary(512),notnull"`
    RecoveryCodes  melodyencrypt.EncryptedString `bun:"recovery_codes,type:varbinary(2048),notnull"`
    CreatedAt      time.Time                     `bun:"created_at,notnull"`
}

func NewStore(database *bun.DB) *Store {
    return &Store{database: database}
}

/* ServiceStore is the container name of the store the two doors and the enrollment release read. */
const ServiceStore = "service-example-two-factor-store"

/* StoreSource answers the store a door acts on, at the moment it acts: StoreFromRuntime in production, a fixed store in tests. */
type StoreSource func(runtimeInstance melodyruntimecontract.Runtime) (*Store, error)

/* StoreFromRuntime resolves the store through the container, the single door that does so, when a request or a deletion needs it. Building the store applies the migration set to the catalogue's database, and the container keeps only a successful resolution, so a refusal is answered to the caller who met it and the next one asks again. */
func StoreFromRuntime(runtimeInstance melodyruntimecontract.Runtime) (*Store, error) {
    store, storeErr := melodycontainer.FromResolver[*Store](runtimeInstance.Container(), ServiceStore)
    if nil != storeErr {
        return nil, storeErr
    }

    if nil == store {
        return nil, exception.NewError("the two-factor store resolved to nothing", nil, nil)
    }

    return store, nil
}

type Store struct {
    database *bun.DB
}

/* Enroll generates a fresh secret and recovery codes for a user, persists them encrypted, and answers the secret, the otpauth URI to render as a QR code and the plaintext recovery codes to show once. It replaces an existing enrollment, since a lost authenticator is the ordinary reason to enroll again; that is safe because the handler takes the identifier from the authenticated token, so the row replaced is the caller's own, and the previous secret and unused codes stop verifying at once. */
func (instance *Store) Enroll(
    ctx context.Context,
    userIdentifier string,
    issuer string,
) (string, string, []string, error) {
    enrollment, secret, recoveryCodes, buildErr := newEnrollment(userIdentifier)
    if nil != buildErr {
        return "", "", nil, buildErr
    }

    if _, insertErr := instance.enrollmentUpsert(instance.database, enrollment).Exec(ctx); nil != insertErr {
        return "", "", nil, insertErr
    }

    return secret, totp.OtpauthUri(issuer, userIdentifier, secret, totp.Config{}), recoveryCodes, nil
}

/* EnrollReplacingWithRecoveryCode redeems recoveryCode and writes the replacing enrollment in one transaction, so a refused write leaves the code unspent; it answers false and writes nothing when the code is not one of the account's. */
func (instance *Store) EnrollReplacingWithRecoveryCode(
    runtimeInstance melodyruntimecontract.Runtime,
    userIdentifier string,
    issuer string,
    recoveryCode string,
) (string, string, []string, bool, error) {
    enrollment, secret, recoveryCodes, buildErr := newEnrollment(userIdentifier)
    if nil != buildErr {
        return "", "", nil, false, buildErr
    }

    redeemed := false

    txErr := instance.database.RunInTx(
        runtimeInstance.Context(),
        nil,
        func(ctx context.Context, tx bun.Tx) error {
            var redeemErr error
            redeemed, redeemErr = redeemRecoveryCodeWithin(ctx, tx, userIdentifier, recoveryCode)
            if nil != redeemErr || false == redeemed {
                return redeemErr
            }

            _, insertErr := instance.enrollmentUpsert(tx, enrollment).Exec(ctx)

            return insertErr
        },
    )
    if nil != txErr {
        return "", "", nil, false, txErr
    }

    if false == redeemed {
        return "", "", nil, false, nil
    }

    return secret, totp.OtpauthUri(issuer, userIdentifier, secret, totp.Config{}), recoveryCodes, true, nil
}

/* newEnrollment mints a fresh secret and recovery codes for a user, the row to write and the plaintext to answer once. */
func newEnrollment(userIdentifier string) (*Enrollment, string, []string, error) {
    secret, secretErr := totp.GenerateSecret()
    if nil != secretErr {
        return nil, "", nil, secretErr
    }

    recoveryCodes, recoveryErr := totp.GenerateRecoveryCodes(0)
    if nil != recoveryErr {
        return nil, "", nil, recoveryErr
    }

    encodedCodes, marshalErr := json.Marshal(recoveryCodes)
    if nil != marshalErr {
        return nil, "", nil, marshalErr
    }

    enrollment := &Enrollment{
        UserIdentifier: userIdentifier,
        Secret:         melodyencrypt.EncryptedString(secret),
        RecoveryCodes:  melodyencrypt.EncryptedString(encodedCodes),
        CreatedAt:      time.Now(),
    }

    return enrollment, secret, recoveryCodes, nil
}

/* enrollmentUpsert is the write kept as a query, so the clause that makes a second enrollment a replacement is readable on its own. All three columns are written: the recovery codes belong to the secret they were minted beside. */
func (instance *Store) enrollmentUpsert(executor bun.IDB, enrollment *Enrollment) *bun.InsertQuery {
    return executor.
        NewInsert().
        Model(enrollment).
        On("DUPLICATE KEY UPDATE").
        Set("secret = VALUES(secret)").
        Set("recovery_codes = VALUES(recovery_codes)").
        Set("created_at = VALUES(created_at)")
}

/* DeleteEnrollment removes an account's second factor, secret and recovery codes together. A deleted account's identifier is not minted again, but example:db:reset hands identifiers out anew, and an account must not start enrolled. Deleting nothing is not a failure. */
func (instance *Store) DeleteEnrollment(
    runtimeInstance melodyruntimecontract.Runtime,
    userIdentifier string,
) (bool, error) {
    result, deleteErr := instance.enrollmentDelete(userIdentifier).Exec(runtimeInstance.Context())
    if nil != deleteErr {
        return false, deleteErr
    }

    affected, affectedErr := result.RowsAffected()
    if nil != affectedErr {
        return false, affectedErr
    }

    return 0 < affected, nil
}

func (instance *Store) enrollmentDelete(userIdentifier string) *bun.DeleteQuery {
    return instance.database.
        NewDelete().
        Model((*Enrollment)(nil)).
        Where("user_identifier = ?", userIdentifier)
}

/* FindTotpSecret implements securitycontract.TwoFactorEnrollmentStore, decrypting the stored secret through EncryptedString. */
func (instance *Store) FindTotpSecret(
    runtimeInstance melodyruntimecontract.Runtime,
    userIdentifier string,
) (string, bool, error) {
    enrollment := &Enrollment{}

    selectErr := instance.database.NewSelect().
        Model(enrollment).
        Where("user_identifier = ?", userIdentifier).
        Limit(1).
        Scan(runtimeInstance.Context())
    if nil != selectErr {
        /* a missing row means no second factor; any other error fails closed rather than reading as "not enrolled", which would let primary authentication stand alone */
        if true == errors.Is(selectErr, sql.ErrNoRows) {
            return "", false, nil
        }

        return "", false, selectErr
    }

    return string(enrollment.Secret), true, nil
}

/* RedeemRecoveryCode implements securitycontract.TwoFactorRecoveryStore. Inside a transaction it loads the enrollment FOR UPDATE and, on a constant-time match, removes the code and writes the re-encrypted remainder back, so a code is never redeemed twice even under concurrent requests. The code is compared in its canonical form: case, spaces and the hyphen do not count. It reports false with a nil error when there is no enrollment or the code is not an unused one. */
func (instance *Store) RedeemRecoveryCode(
    runtimeInstance melodyruntimecontract.Runtime,
    userIdentifier string,
    code string,
) (bool, error) {
    if "" == code {
        return false, nil
    }

    redeemed := false

    txErr := instance.database.RunInTx(
        runtimeInstance.Context(),
        nil,
        func(ctx context.Context, tx bun.Tx) error {
            var redeemErr error
            redeemed, redeemErr = redeemRecoveryCodeWithin(ctx, tx, userIdentifier, code)

            return redeemErr
        },
    )
    if nil != txErr {
        return false, txErr
    }

    return redeemed, nil
}

/* redeemRecoveryCodeWithin is the redemption inside the caller's transaction: the enrollment loaded FOR UPDATE, the matching code removed and the remainder written back. */
func redeemRecoveryCodeWithin(
    ctx context.Context,
    tx bun.Tx,
    userIdentifier string,
    code string,
) (bool, error) {
    enrollment := &Enrollment{}

    selectErr := tx.NewSelect().
        Model(enrollment).
        Where("user_identifier = ?", userIdentifier).
        For("UPDATE").
        Limit(1).
        Scan(ctx)
    if nil != selectErr {
        /* a missing row means no second factor: nothing to redeem, as in FindTotpSecret */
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

    enrollment.RecoveryCodes = melodyencrypt.EncryptedString(encodedCodes)

    if _, updateErr := tx.NewUpdate().
        Model(enrollment).
        Column("recovery_codes").
        WherePK().
        Exec(ctx); nil != updateErr {
        return false, updateErr
    }

    return true, nil
}

var _ melodysecuritycontract.TwoFactorEnrollmentStore = (*Store)(nil)
var _ melodysecuritycontract.TwoFactorRecoveryStore = (*Store)(nil)

/* recoveryCodeMatches compares a stored recovery code with the one presented in their canonical form, in constant time, so timing does not reveal how much of a code matched; the stored side is canonicalised too, so a hand-edited row compares as honestly as a minted one */
func recoveryCodeMatches(candidate string, presented string) bool {
    return 1 == subtle.ConstantTimeCompare([]byte(canonicalRecoveryCode(candidate)), []byte(canonicalRecoveryCode(presented)))
}

/* canonicalRecoveryCode is a recovery code as it is minted: lower case, without the hyphen or a space a reader copying it may add or drop */
func canonicalRecoveryCode(code string) string {
    return strings.NewReplacer(" ", "", "-", "").Replace(strings.ToLower(code))
}
