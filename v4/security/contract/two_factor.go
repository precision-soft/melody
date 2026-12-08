package contract

import (
    "time"

    containercontract "github.com/precision-soft/melody/v4/container/contract"
)

/* TwoFactorPending marks the unauthenticated token of an accepted primary credential awaiting its second factor. */
type TwoFactorPending interface {
    PendingUserIdentifier() string
}

/* TwoFactorRejection tells a second factor answered and refused from a challenge never answered; see .documentation/package/SECURITY.md. */
type TwoFactorRejection interface {
    SecondFactorRejected() bool

    SecondFactorLocked() bool

    SecondFactorRetryAfter() time.Duration
}

/* TwoFactorEnrollmentStore answers whether a user has a second factor and its TOTP secret; see .documentation/package/SECURITY.md. */
type TwoFactorEnrollmentStore interface {
    FindTotpSecret(runtimeInstance containercontract.Runtime, userIdentifier string) (secret string, enrolled bool, err error)
}

/* TwoFactorRecoveryStore lets the TOTP authenticator accept a single-use recovery code; see .documentation/package/SECURITY.md. */
type TwoFactorRecoveryStore interface {
    RedeemRecoveryCode(runtimeInstance containercontract.Runtime, userIdentifier string, code string) (redeemed bool, err error)
}
