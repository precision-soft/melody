package security

import (
    "time"

    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
    securitycontract "github.com/precision-soft/melody/v4/security/contract"
)

/* NewTwoFactorPendingToken wraps a principal that still owes a second factor: unauthenticated to authorization, readable through TwoFactorPending so the application can prompt for a code. */
func NewTwoFactorPendingToken(pending securitycontract.Token) *TwoFactorPendingToken {
    if true == exception.IsNil(pending) {
        exception.Panic(exception.NewError("can not build a two-factor pending token from nil", nil, nil))
    }

    return &TwoFactorPendingToken{pending: pending}
}

/* NewTwoFactorRejectedToken is the pending token of a principal whose second factor the check refused, reporting SecondFactorRejected()=true so the refusal is announced as a login failure. */
func NewTwoFactorRejectedToken(pending securitycontract.Token) *TwoFactorPendingToken {
    token := NewTwoFactorPendingToken(pending)
    token.rejected = true

    return token
}

/* NewTwoFactorLockedToken is the rejected token of an account past its lockout, reporting SecondFactorLocked()=true and the wait answered as 429 with Retry-After; a negative retryAfter panics. */
func NewTwoFactorLockedToken(pending securitycontract.Token, retryAfter time.Duration) *TwoFactorPendingToken {
    if 0 > retryAfter {
        exception.Panic(exception.NewError("a two-factor lockout can not end in the past", exceptioncontract.Context{"argument": "retryAfter"}, nil))
    }

    token := NewTwoFactorRejectedToken(pending)
    token.locked = true
    token.retryAfter = retryAfter

    return token
}

type TwoFactorPendingToken struct {
    pending    securitycontract.Token
    rejected   bool
    locked     bool
    retryAfter time.Duration
}

func (instance *TwoFactorPendingToken) IsAuthenticated() bool {
    return false
}

func (instance *TwoFactorPendingToken) UserIdentifier() string {
    return ""
}

func (instance *TwoFactorPendingToken) Roles() []string {
    return []string{}
}

func (instance *TwoFactorPendingToken) Scope() map[string]any {
    return map[string]any{}
}

func (instance *TwoFactorPendingToken) Attributes() map[string]any {
    return map[string]any{}
}

func (instance *TwoFactorPendingToken) PendingUserIdentifier() string {
    return instance.pending.UserIdentifier()
}

/* SecondFactorRejected reports whether the request supplied a second factor and had it refused, as opposed to a challenge it has not answered yet. */
func (instance *TwoFactorPendingToken) SecondFactorRejected() bool {
    return instance.rejected
}

/* SecondFactorLocked reports whether the account is past its allowance of refused factors, its factor refused unread. */
func (instance *TwoFactorPendingToken) SecondFactorLocked() bool {
    return instance.locked
}

/* SecondFactorRetryAfter answers how long until a locked account may present a factor again; zero when not locked. */
func (instance *TwoFactorPendingToken) SecondFactorRetryAfter() time.Duration {
    return instance.retryAfter
}

/* PendingUserFromToken reports the user awaiting a second factor, returning (\"\", false) for a nil token or one that is not a two-factor challenge. */
func PendingUserFromToken(token securitycontract.Token) (string, bool) {
    if true == exception.IsNil(token) {
        return "", false
    }

    pending, isPending := markedToken(token).(securitycontract.TwoFactorPending)
    if false == isPending {
        return "", false
    }

    return pending.PendingUserIdentifier(), true
}

var _ securitycontract.Token = (*TwoFactorPendingToken)(nil)
var _ securitycontract.TwoFactorPending = (*TwoFactorPendingToken)(nil)
var _ securitycontract.TwoFactorRejection = (*TwoFactorPendingToken)(nil)
