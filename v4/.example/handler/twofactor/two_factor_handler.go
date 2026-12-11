package twofactor

import (
    "crypto/sha256"
    "encoding/hex"
    "errors"
    nethttp "net/http"
    "strings"
    "time"

    "github.com/precision-soft/melody/v4/.example/page"
    "github.com/precision-soft/melody/v4/.example/presenter"
    examplesecurity "github.com/precision-soft/melody/v4/.example/security"
    store2fa "github.com/precision-soft/melody/v4/.example/twofactor"
    "github.com/precision-soft/melody/v4/bound"
    melodyclockcontract "github.com/precision-soft/melody/v4/clock/contract"
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
    melodyexception "github.com/precision-soft/melody/v4/exception"
    melodyhttp "github.com/precision-soft/melody/v4/http"
    melodyhttpcontract "github.com/precision-soft/melody/v4/http/contract"
    melodylogging "github.com/precision-soft/melody/v4/logging"
    melodysecurity "github.com/precision-soft/melody/v4/security"
    melodysecuritycontract "github.com/precision-soft/melody/v4/security/contract"
    "github.com/precision-soft/melody/v4/security/totp"
)

/* enrolledIdentifier answers the account both doors act on: the authenticated token's identifier, never a name the request chose, so the enrollment door writes the caller's own row and the verification door reads it. */
func enrolledIdentifier(runtimeInstance melodycontainercontract.Runtime) (string, bool) {
    token, exists := examplesecurity.TokenFromRuntime(runtimeInstance)
    if false == exists {
        return "", false
    }

    identifier := token.UserIdentifier()
    if "" == identifier {
        return "", false
    }

    return identifier, true
}

/* PageHandler serves the caller's second-factor page: the state, the enrollment with its QR code and recovery codes, and the confirmation. */
func PageHandler() melodyhttpcontract.Handler {
    return func(runtimeInstance melodycontainercontract.Runtime, writer nethttp.ResponseWriter, request melodyhttpcontract.Request) (melodyhttpcontract.Response, error) {
        return page.Html(runtimeInstance, request, nethttp.StatusOK, page.TwoFactorHtml), nil
    }
}

type EnrollPayload struct {
    UserIdentifier string   `json:"userIdentifier"`
    Secret         string   `json:"secret"`
    OtpauthUri     string   `json:"otpauthUri"`
    RecoveryCodes  []string `json:"recoveryCodes"`
    Pending        bool     `json:"pending"`
    PendingId      string   `json:"pendingId"`
}

/* PendingHeaderName names, on a confirmation, the set-up it confirms: the pendingId the enrollment answered */
const PendingHeaderName = "X-2FA-Pending"

/* pendingIdentifierOf names a set-up without echoing its secret: a confirmation carrying it is refused 409 once a later enroll replaced that set-up, rather than 401 against a secret its sender never saw */
func pendingIdentifierOf(secret string) string {
    sum := sha256.Sum256([]byte(secret))

    return hex.EncodeToString(sum[:8])
}

/* the password travels in the body, never in a header a proxy may journal */
type EnrollRequest struct {
    CurrentPassword string `json:"currentPassword"`
}

/* PasswordCheck answers whether password is the current one of the account userIdentifier names */
type PasswordCheck func(runtimeInstance melodycontainercontract.Runtime, userIdentifier string, password string) (bool, error)

/* EnrollHandler asks the account's password, and a factor to replace an active one, so a session alone cannot bind a thief's authenticator. */
func EnrollHandler(storeSource store2fa.StoreSource, replayGuard melodysecuritycontract.NonceGuard, budget FactorBudget, passwordCheck PasswordCheck) melodyhttpcontract.Handler {
    if nil == replayGuard {
        replayGuard = melodysecurity.NewMemoryNonceGuard(melodysecurity.MemoryNonceGuardConfig{})
    }

    return func(runtimeInstance melodycontainercontract.Runtime, writer nethttp.ResponseWriter, request melodyhttpcontract.Request) (melodyhttpcontract.Response, error) {
        user, authenticated := enrolledIdentifier(runtimeInstance)
        if false == authenticated {
            return presenter.ApiError(runtimeInstance, request, nethttp.StatusUnauthorized, "unauthorized"), nil
        }

        if refusal := refuseWithoutCurrentPassword(runtimeInstance, request, user, budget, passwordCheck); nil != refusal {
            return refusal, nil
        }

        store, storeErr := storeSource(runtimeInstance)
        if nil != storeErr {
            return unavailableStore(runtimeInstance, request, storeErr), nil
        }

        _, enrolled, findErr := store.FindTotpSecret(runtimeInstance, user)
        if nil != findErr {
            return presenter.ApiErrorWithErr(runtimeInstance, request, nethttp.StatusInternalServerError, "could not look up the enrollment", findErr), nil
        }

        /* the recovery code is spent in the transaction that writes the replacing set-up, so a refused write leaves it unspent */
        if recoveryCode := request.Header(melodysecurity.DefaultTotpRecoveryHeaderName); true == enrolled && "" != recoveryCode {
            decision, refusal := spendFactorBudget(runtimeInstance, request, user, budget)
            if nil != refusal {
                return refusal, nil
            }

            secret, uri, recoveryCodes, redeemed, enrollErr := store.EnrollReplacingWithRecoveryCode(runtimeInstance, user, "Melody Example", recoveryCode)
            if nil != enrollErr {
                /* a write that failed judged no recovery code, so its unit is refunded */
                refundFactorBudget(runtimeInstance, budget, user, decision, "second factor budget refund after a failed replacement failed")

                return presenter.ApiErrorWithErr(runtimeInstance, request, nethttp.StatusInternalServerError, "could not enroll the second factor", enrollErr), nil
            }

            if false == redeemed {
                return presenter.ApiError(runtimeInstance, request, nethttp.StatusUnauthorized, "invalid recovery code"), nil
            }

            if nil != budget {
                releaseFactorBudget(runtimeInstance, budget, user)
            }

            return enrolledPayload(runtimeInstance, request, user, secret, uri, recoveryCodes), nil
        }

        if true == enrolled {
            refusal := currentFactor(runtimeInstance, request, store, user, replayGuard, budget, func() melodyhttpcontract.Response {
                return presenter.ApiErrorWithPayload(runtimeInstance, request, nethttp.StatusUnauthorized, presenter.RefusalPayload{Factor: presenter.RefusalFactorTotp}, "second factor required")
            })
            if nil != refusal {
                return refusal, nil
            }
        }

        secret, uri, recoveryCodes, enrollErr := store.Enroll(runtimeInstance.Context(), user, "Melody Example", enrolled)
        if nil != enrollErr {
            return presenter.ApiErrorWithErr(runtimeInstance, request, nethttp.StatusInternalServerError, "could not enroll the second factor", enrollErr), nil
        }

        return enrolledPayload(runtimeInstance, request, user, secret, uri, recoveryCodes), nil
    }
}

func enrolledPayload(runtimeInstance melodycontainercontract.Runtime, request melodyhttpcontract.Request, user string, secret string, uri string, recoveryCodes []string) melodyhttpcontract.Response {
    return presenter.ApiSuccess(runtimeInstance, request, nethttp.StatusOK, EnrollPayload{
        UserIdentifier: user,
        Secret:         secret,
        OtpauthUri:     uri,
        RecoveryCodes:  recoveryCodes,
        Pending:        true,
        PendingId:      pendingIdentifierOf(secret),
    })
}

func refuseWithoutCurrentPassword(runtimeInstance melodycontainercontract.Runtime, request melodyhttpcontract.Request, user string, budget FactorBudget, passwordCheck PasswordCheck) melodyhttpcontract.Response {
    passwordRequired := func() melodyhttpcontract.Response {
        return presenter.ApiErrorWithPayload(runtimeInstance, request, nethttp.StatusUnauthorized, presenter.RefusalPayload{Factor: presenter.RefusalFactorPassword}, "the current password is required")
    }

    binder, isBinder := request.(interface{ BindJson(target any) error })
    if false == isBinder || nil == passwordCheck {
        return passwordRequired()
    }

    body := EnrollRequest{}
    /* trimmed as the sign-in and the account forms trim it, so the password that signs in is the one the enrollment accepts */
    password := ""
    if bindErr := binder.BindJson(&body); nil == bindErr {
        password = strings.TrimSpace(body.CurrentPassword)
    }

    if "" == password {
        return passwordRequired()
    }

    decision, refusal := spendFactorBudget(runtimeInstance, request, user, budget)
    if nil != refusal {
        return refusal
    }

    matches, checkErr := passwordCheck(runtimeInstance, user, password)
    if nil != checkErr {
        /* a check that failed judged no password, so its unit alone is refunded */
        refundFactorBudget(runtimeInstance, budget, user, decision, "second factor budget refund after a failed password check failed")

        return presenter.ApiErrorWithErr(runtimeInstance, request, nethttp.StatusInternalServerError, "could not check the password", checkErr)
    }

    if false == matches {
        return passwordRequired()
    }

    /* the budget is not given back here: a matched password releasing it would reopen unlimited guesses at the current factor behind it */
    return nil
}

/* ConfirmHandler makes the pending enrollment named by X-2FA-Pending the caller's factor on a TOTP code computed from its secret; 200, 400 without a code, 401 on a wrong or replayed one, 409 when nothing or another set-up is pending. */
func ConfirmHandler(storeSource store2fa.StoreSource, replayGuard melodysecuritycontract.NonceGuard, budget FactorBudget) melodyhttpcontract.Handler {
    if nil == replayGuard {
        replayGuard = melodysecurity.NewMemoryNonceGuard(melodysecurity.MemoryNonceGuardConfig{})
    }

    return func(runtimeInstance melodycontainercontract.Runtime, writer nethttp.ResponseWriter, request melodyhttpcontract.Request) (melodyhttpcontract.Response, error) {
        user, authenticated := enrolledIdentifier(runtimeInstance)
        if false == authenticated {
            return presenter.ApiError(runtimeInstance, request, nethttp.StatusUnauthorized, "unauthorized"), nil
        }

        code := request.Header(melodysecurity.DefaultTotpCodeHeaderName)
        if "" == code {
            return presenter.ApiError(runtimeInstance, request, nethttp.StatusBadRequest, "a TOTP code header is required"), nil
        }

        store, storeErr := storeSource(runtimeInstance)
        if nil != storeErr {
            return unavailableStore(runtimeInstance, request, storeErr), nil
        }

        secret, pending, findErr := store.FindPendingSecret(runtimeInstance.Context(), user)
        if nil != findErr {
            return presenter.ApiErrorWithErr(runtimeInstance, request, nethttp.StatusInternalServerError, "could not look up the pending enrollment", findErr), nil
        }

        if false == pending {
            return presenter.ApiError(runtimeInstance, request, nethttp.StatusConflict, "no enrollment is pending"), nil
        }

        if named := request.Header(PendingHeaderName); "" != named && named != pendingIdentifierOf(secret) {
            return presenter.ApiError(runtimeInstance, request, nethttp.StatusConflict, "the set-up was replaced by a later one"), nil
        }

        /* spent only once a pending set-up stands, so a door that judges no code costs the account nothing */
        decision, refusal := spendFactorBudget(runtimeInstance, request, user, budget)
        if nil != refusal {
            return refusal, nil
        }

        if refusal, judged := acceptTotpCode(runtimeInstance, request, user, secret, code, store.Clock(), replayGuard); nil != refusal {
            if false == judged {
                refundFactorBudget(runtimeInstance, budget, user, decision, "second factor budget refund after an unjudged code failed")
            }

            return refusal, nil
        }

        outcome, confirmErr := store.ConfirmEnrollment(runtimeInstance, user, secret)
        if nil != confirmErr {
            refundFactorBudget(runtimeInstance, budget, user, decision, "second factor budget refund after a failed confirmation failed")

            return presenter.ApiErrorWithErr(runtimeInstance, request, nethttp.StatusInternalServerError, "could not confirm the enrollment", confirmErr), nil
        }

        if conflict := confirmConflict(runtimeInstance, request, outcome); nil != conflict {
            /* the code was right; only the set-up moved, which is no guess */
            refundFactorBudget(runtimeInstance, budget, user, decision, "second factor budget refund after a moved set-up failed")

            return conflict, nil
        }

        if nil != budget {
            releaseFactorBudget(runtimeInstance, budget, user)
        }

        return presenter.ApiSuccess(runtimeInstance, request, nethttp.StatusOK, ConfirmPayload{UserIdentifier: user, Enrolled: true}), nil
    }
}

func confirmConflict(runtimeInstance melodycontainercontract.Runtime, request melodyhttpcontract.Request, outcome store2fa.ConfirmOutcome) melodyhttpcontract.Response {
    switch outcome {
    case store2fa.ConfirmNothingPending:
        return presenter.ApiError(runtimeInstance, request, nethttp.StatusConflict, "no enrollment is pending")
    case store2fa.ConfirmReplaced:
        return presenter.ApiError(runtimeInstance, request, nethttp.StatusConflict, "the set-up was replaced by a later one")
    case store2fa.ConfirmFactorBecameActive:
        return presenter.ApiError(runtimeInstance, request, nethttp.StatusConflict, "a factor became active since the set-up started; replacing it asks for it")
    }

    return nil
}

type ConfirmPayload struct {
    UserIdentifier string `json:"userIdentifier"`
    Enrolled       bool   `json:"enrolled"`
}

const (
    VerifiedFactorTotp = "totp"
)

/* VerifyPayload carries Verified for a totp code. */
type VerifyPayload struct {
    Factor   string `json:"factor"`
    Verified bool   `json:"verified,omitempty"`
}

type StatusPayload struct {
    Enrolled bool `json:"enrolled"`
    Pending  bool `json:"pending"`
}

/* StatusHandler answers whether the caller has an active factor and whether an enrollment waits for its confirmation, for the account page; it opens no sealed column. */
func StatusHandler(storeSource store2fa.StoreSource) melodyhttpcontract.Handler {
    return func(runtimeInstance melodycontainercontract.Runtime, writer nethttp.ResponseWriter, request melodyhttpcontract.Request) (melodyhttpcontract.Response, error) {
        user, authenticated := enrolledIdentifier(runtimeInstance)
        if false == authenticated {
            return presenter.ApiError(runtimeInstance, request, nethttp.StatusUnauthorized, "unauthorized"), nil
        }

        store, storeErr := storeSource(runtimeInstance)
        if nil != storeErr {
            return unavailableStore(runtimeInstance, request, storeErr), nil
        }

        enrolled, pending, stateErr := store.EnrollmentState(runtimeInstance.Context(), user)
        if nil != stateErr {
            return presenter.ApiErrorWithErr(runtimeInstance, request, nethttp.StatusInternalServerError, "could not look up the enrollment", stateErr), nil
        }

        return presenter.ApiSuccess(runtimeInstance, request, nethttp.StatusOK, StatusPayload{Enrolled: enrolled, Pending: pending}), nil
    }
}

/* VerifyHandler verifies a TOTP code on X-2FA-Code for the caller's own enrollment; 200 on success, 401 on a wrong or replayed code; a recovery code is refused 400 unread, since a door that grants nothing must not spend one. */
func VerifyHandler(storeSource store2fa.StoreSource, replayGuard melodysecuritycontract.NonceGuard, budget FactorBudget) melodyhttpcontract.Handler {
    if nil == replayGuard {
        replayGuard = melodysecurity.NewMemoryNonceGuard(melodysecurity.MemoryNonceGuardConfig{})
    }

    return func(runtimeInstance melodycontainercontract.Runtime, writer nethttp.ResponseWriter, request melodyhttpcontract.Request) (melodyhttpcontract.Response, error) {
        user, authenticated := enrolledIdentifier(runtimeInstance)
        if false == authenticated {
            return presenter.ApiError(runtimeInstance, request, nethttp.StatusUnauthorized, "unauthorized"), nil
        }

        if "" != request.Header(melodysecurity.DefaultTotpRecoveryHeaderName) {
            return presenter.ApiError(runtimeInstance, request, nethttp.StatusBadRequest, "a recovery code is not verified here: it is redeemed at sign-in or to replace an enrollment"), nil
        }

        store, storeErr := storeSource(runtimeInstance)
        if nil != storeErr {
            return unavailableStore(runtimeInstance, request, storeErr), nil
        }

        refusal := currentFactor(runtimeInstance, request, store, user, replayGuard, budget, func() melodyhttpcontract.Response {
            return presenter.ApiError(runtimeInstance, request, nethttp.StatusBadRequest, "a TOTP code header is required")
        })
        if nil != refusal {
            return refusal, nil
        }

        return presenter.ApiSuccess(runtimeInstance, request, nethttp.StatusOK, VerifyPayload{Factor: VerifiedFactorTotp, Verified: true}), nil
    }
}

/* a recovery code is handled by each door before */
func currentFactor(
    runtimeInstance melodycontainercontract.Runtime,
    request melodyhttpcontract.Request,
    store *store2fa.Store,
    user string,
    replayGuard melodysecuritycontract.NonceGuard,
    budget FactorBudget,
    absent func() melodyhttpcontract.Response,
) melodyhttpcontract.Response {
    refusal := presentedCode(runtimeInstance, request, store, user, replayGuard, budget, absent)
    if nil == refusal && nil != budget {
        releaseFactorBudget(runtimeInstance, budget, user)
    }

    return refusal
}

/* FactorBudget is the per-account allowance of presented second factors the sign-in spends too, so a session cannot walk the codes at these doors: Spend counts one, Release gives the allowance back once a factor was accepted. */
type FactorBudget interface {
    Spend(runtimeInstance melodycontainercontract.Runtime, userIdentifier string) (melodyhttpcontract.RateLimitDecision, error)

    /* Refund gives back the unit Spend counted under decision, when the check it paid for failed without judging anything */
    Refund(runtimeInstance melodycontainercontract.Runtime, userIdentifier string, decision melodyhttpcontract.RateLimitDecision) error

    Release(runtimeInstance melodycontainercontract.Runtime, userIdentifier string) error
}

/* releaseFactorBudget journals a failed release, which never refuses the factor that was accepted */
func releaseFactorBudget(runtimeInstance melodycontainercontract.Runtime, budget FactorBudget, user string) {
    releaseErr := budget.Release(runtimeInstance, user)
    if nil == releaseErr {
        return
    }

    if logger := melodylogging.LoggerFromRuntime(runtimeInstance); nil != logger {
        logger.Error("second factor budget release failed", melodyexception.LogContext(releaseErr, melodyexception.LogContextOptions{}))
    }
}

func refundFactorBudget(runtimeInstance melodycontainercontract.Runtime, budget FactorBudget, user string, decision melodyhttpcontract.RateLimitDecision, failureMessage string) {
    if nil == budget {
        return
    }

    refundErr := budget.Refund(runtimeInstance, user, decision)
    if nil == refundErr {
        return
    }

    if logger := melodylogging.LoggerFromRuntime(runtimeInstance); nil != logger {
        logger.Error(failureMessage, melodyexception.LogContext(refundErr, melodyexception.LogContextOptions{}))
    }
}

/* spendFactorBudget counts the presented factor and answers the refusal of an account past its allowance, 429 with the budget's Retry-After, of a budget whose store could not answer, 503, or of any other failure, 500. */
func spendFactorBudget(runtimeInstance melodycontainercontract.Runtime, request melodyhttpcontract.Request, user string, budget FactorBudget) (melodyhttpcontract.RateLimitDecision, melodyhttpcontract.Response) {
    if nil == budget {
        return melodyhttpcontract.RateLimitDecision{}, nil
    }

    decision, spendErr := budget.Spend(runtimeInstance, user)
    if nil == spendErr {
        return decision, nil
    }

    return melodyhttpcontract.RateLimitDecision{}, budgetRefusal(runtimeInstance, request, spendErr)
}

func budgetRefusal(runtimeInstance melodycontainercontract.Runtime, request melodyhttpcontract.Request, spendErr error) melodyhttpcontract.Response {

    var spentErr *examplesecurity.SecondFactorBudgetSpentError
    if true == errors.As(spendErr, &spentErr) {
        refusal := presenter.ApiError(runtimeInstance, request, nethttp.StatusTooManyRequests, "too many attempts")
        melodyhttp.SetRetryAfter(refusal, spentErr.RetryAfter)

        return refusal
    }

    if false == melodyexception.AnswersUnavailable(spendErr) {
        return presenter.ApiErrorWithErr(runtimeInstance, request, nethttp.StatusInternalServerError, "the second factor budget failed", spendErr)
    }

    return unavailableStore(runtimeInstance, request, spendErr)
}

func presentedCode(
    runtimeInstance melodycontainercontract.Runtime,
    request melodyhttpcontract.Request,
    store *store2fa.Store,
    user string,
    replayGuard melodysecuritycontract.NonceGuard,
    budget FactorBudget,
    absent func() melodyhttpcontract.Response,
) melodyhttpcontract.Response {
    code := request.Header(melodysecurity.DefaultTotpCodeHeaderName)
    if "" == code {
        return absent()
    }

    secret, enrolled, findErr := store.FindTotpSecret(runtimeInstance, user)
    if nil != findErr {
        return presenter.ApiErrorWithErr(runtimeInstance, request, nethttp.StatusInternalServerError, "could not look up the enrollment", findErr)
    }

    if false == enrolled {
        return presenter.ApiError(runtimeInstance, request, nethttp.StatusUnauthorized, "user is not enrolled")
    }

    decision, refusal := spendFactorBudget(runtimeInstance, request, user, budget)
    if nil != refusal {
        return refusal
    }

    if refusal, judged := acceptTotpCode(runtimeInstance, request, user, secret, code, store.Clock(), replayGuard); nil != refusal {
        if false == judged {
            refundFactorBudget(runtimeInstance, budget, user, decision, "second factor budget refund after an unjudged code failed")
        }

        return refusal
    }

    return nil
}

/* acceptTotpCode verifies on the store's clock, the one the sign-in verifies on, and burns the code in the replay guard. */
func acceptTotpCode(
    runtimeInstance melodycontainercontract.Runtime,
    request melodyhttpcontract.Request,
    user string,
    secret string,
    code string,
    clockInstance melodyclockcontract.Clock,
    replayGuard melodysecuritycontract.NonceGuard,
) (melodyhttpcontract.Response, bool) {
    verified, verifyErr := totp.Verify(secret, code, totp.Options{Clock: clockInstance})
    if nil != verifyErr {
        return presenter.ApiErrorWithErr(runtimeInstance, request, nethttp.StatusInternalServerError, "could not verify the code", verifyErr), false
    }

    if false == verified {
        return presenter.ApiError(runtimeInstance, request, nethttp.StatusUnauthorized, "invalid code"), true
    }

    window, windowErr := totpCodeValidityWindow()
    if nil != windowErr {
        return presenter.ApiErrorWithErr(runtimeInstance, request, nethttp.StatusInternalServerError, "could not verify the code", windowErr), false
    }

    seen, rememberErr := replayGuard.Remember(runtimeInstance, "2fa:"+user+":"+totp.NormalizeCode(code), bound.Of(window))
    if nil != rememberErr {
        return presenter.ApiErrorWithErr(runtimeInstance, request, nethttp.StatusInternalServerError, "could not verify the code", rememberErr), false
    }

    if true == seen {
        return presenter.ApiError(runtimeInstance, request, nethttp.StatusUnauthorized, "code already used"), true
    }

    return nil, true
}

/* unavailableStore answers a door whose store could not be resolved with 503 and the cause journaled; the next request resolves the store again. */
func unavailableStore(runtimeInstance melodycontainercontract.Runtime, request melodyhttpcontract.Request, storeErr error) melodyhttpcontract.Response {
    return presenter.ApiErrorWithErr(runtimeInstance, request, nethttp.StatusServiceUnavailable, "the second factor is unavailable", storeErr)
}

/* totpCodeValidityWindow is how long an accepted code stays verifiable, (2*skew+1) periods, and so how long a spent code stays burned; it resolves through the totp package, so it matches what Verify honours. */
func totpCodeValidityWindow() (time.Duration, error) {
    resolved, resolveErr := totp.Options{}.Resolve()
    if nil != resolveErr {
        return 0, resolveErr
    }

    return time.Duration(2*resolved.Skew+1) * resolved.Period, nil
}
