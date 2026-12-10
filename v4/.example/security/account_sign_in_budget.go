package security

import (
    "crypto/sha256"
    "encoding/hex"
    "errors"
    "fmt"
    "strings"
    "time"

    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/exception"
    melodyhttpcontract "github.com/precision-soft/melody/v4/http/contract"
    melodymiddleware "github.com/precision-soft/melody/v4/http/middleware"
    melodylogging "github.com/precision-soft/melody/v4/logging"
    loggingcontract "github.com/precision-soft/melody/v4/logging/contract"
    melodysecuritycontract "github.com/precision-soft/melody/v4/security/contract"
)

/* ErrAccountSignInBudgetSpent is the refusal of a sign-in whose account has spent its budget of refused passwords; the door answers it 429 before the password is checked. */
var ErrAccountSignInBudgetSpent = errors.New("account sign-in budget spent")

/* AccountSignInBudgetSpentError reads as ErrAccountSignInBudgetSpent and carries the decision's RetryAfter, which the door serves as Retry-After on its 429. */
type AccountSignInBudgetSpentError struct {
    RetryAfter time.Duration
}

func (instance *AccountSignInBudgetSpentError) Error() string {
    return ErrAccountSignInBudgetSpent.Error()
}

func (instance *AccountSignInBudgetSpentError) Is(target error) bool {
    return ErrAccountSignInBudgetSpent == target
}

/* ErrAccountSignInBudgetUnavailable is the refusal of a sign-in whose account budget could not be read, marked with exception.MarkInfrastructureFailure, so the door answers it 503 with Retry-After. */
var ErrAccountSignInBudgetUnavailable = errors.New("account sign-in budget unavailable")

/* UsernameFold is the spelling under which the directory finds an account, so every spelling of one account spends one budget. */
type UsernameFold func(username string) string

/* AccountSignInBudgetConfig declares the per-account budget; Disabled leaves the password unmetered per account, the per-address budget of the door still in front of it. */
type AccountSignInBudgetConfig struct {
    Disabled bool
    /* ClientAddress names the client in the spent budget's journal line; nil reads melodymiddleware.KernelAttestedClientIp. */
    ClientAddress func(request melodyhttpcontract.Request) string
}

/* NewAccountSignInBudget spends one unit per attempt before the password is checked, keyed on a digest of the folded username; an accepted password restores the budget and a failed check refunds its unit, so only refused passwords count. */
func NewAccountSignInBudget(
    primary melodysecuritycontract.Authenticator,
    limiter melodyhttpcontract.RateLimiter,
    fold UsernameFold,
    config AccountSignInBudgetConfig,
) *AccountSignInBudget {
    clientAddress := config.ClientAddress
    if nil == clientAddress {
        clientAddress = melodymiddleware.KernelAttestedClientIp
    }

    return &AccountSignInBudget{
        primary:       primary,
        limiter:       limiter,
        fold:          fold,
        disabled:      config.Disabled,
        clientAddress: clientAddress,
    }
}

type AccountSignInBudget struct {
    primary       melodysecuritycontract.Authenticator
    limiter       melodyhttpcontract.RateLimiter
    fold          UsernameFold
    disabled      bool
    clientAddress func(request melodyhttpcontract.Request) string
}

func (instance *AccountSignInBudget) Supports(request melodyhttpcontract.Request) bool {
    return instance.primary.Supports(request)
}

func (instance *AccountSignInBudget) Authenticate(runtimeInstance melodycontainercontract.Runtime, request melodyhttpcontract.Request) (melodysecuritycontract.Token, error) {
    username, _ := loginCredentials(request)
    key := AccountSignInBudgetKey(instance.fold(username))

    /* the login failure line names the account by this digest, never by the name the client typed */
    if attributes := request.Attributes(); nil != attributes {
        attributes.Set(RequestAttributeLoginAccountDigest, strings.TrimPrefix(key, "account:"))
    }

    if true == instance.disabled {
        return instance.primary.Authenticate(runtimeInstance, request)
    }

    decision, spendErr := instance.spend(runtimeInstance, key)
    if nil != spendErr {
        var spentErr *AccountSignInBudgetSpentError
        if true == errors.As(spendErr, &spentErr) {
            journalAccountSignInBudgetSpent(runtimeInstance, instance.clientAddress(request), key)
        }

        return nil, spendErr
    }

    token, authenticateErr := instance.primary.Authenticate(runtimeInstance, request)
    if nil != authenticateErr {
        instance.refundUnchecked(runtimeInstance, key, decision)

        return nil, authenticateErr
    }

    if nil != token && true == token.IsAuthenticated() {
        /* a failed release never refuses the sign-in it follows */
        if releaseErr := instance.limiter.Reset(runtimeInstance, key); nil != releaseErr {
            journalBudgetFailure(runtimeInstance, "account sign-in budget release failed", releaseErr)
        }
    }

    return token, nil
}

/* a check that failed, the directory unreachable, refused no password, so its unit alone is refunded */
func (instance *AccountSignInBudget) refundUnchecked(runtimeInstance melodycontainercontract.Runtime, key string, decision melodyhttpcontract.RateLimitDecision) {
    if false == decision.Allowed {
        return
    }

    if refundErr := instance.limiter.Refund(runtimeInstance, key, 1, melodyhttpcontract.RefundOptions{Window: decision.Window}); nil != refundErr {
        journalBudgetFailure(runtimeInstance, "account sign-in budget refund after a failed password check failed", refundErr)
    }
}

func (instance *AccountSignInBudget) spend(runtimeInstance melodycontainercontract.Runtime, key string) (melodyhttpcontract.RateLimitDecision, error) {
    decision, allowErr := instance.limiter.Allow(runtimeInstance, key, melodyhttpcontract.AllowOptions{})
    if nil != allowErr {
        if true == decision.Allowed {
            journalBudgetFailure(runtimeInstance, "account sign-in budget unreadable, the password is checked uncounted", allowErr)

            return melodyhttpcontract.RateLimitDecision{}, nil
        }

        if false == exception.AnswersUnavailable(allowErr) {
            return decision, allowErr
        }

        return decision, exception.MarkInfrastructureFailure(fmt.Errorf("%w: %w", ErrAccountSignInBudgetUnavailable, allowErr))
    }

    if false == decision.Allowed {
        return decision, &AccountSignInBudgetSpentError{RetryAfter: decision.RetryAfter}
    }

    return decision, nil
}

/* a spent budget refuses before the password is read, so no login failure names it: this line is its record, naming the account by its digest and the client the door charges */
func journalAccountSignInBudgetSpent(runtimeInstance melodycontainercontract.Runtime, clientAddress string, key string) {
    logger := melodylogging.LoggerFromRuntime(runtimeInstance)
    if nil == logger {
        return
    }

    logger.Warning(
        AccountSignInBudgetSpentMessage,
        loggingcontract.Context{"account": strings.TrimPrefix(key, "account:"), "clientAddress": clientAddress},
    )
}

/* RequestAttributeLoginAccountDigest carries the digest of the folded username the sign-in named, the one the budget is keyed on */
const RequestAttributeLoginAccountDigest = "example.login.account_digest"

/* AccountSignInBudgetSpentMessage is the journal line of a sign-in refused on its account's spent budget */
const AccountSignInBudgetSpentMessage = "account sign-in budget spent"

/* AccountSignInBudgetKey is the limiter key of a folded username: a sha-256 digest, so the counter store never holds an account name. */
func AccountSignInBudgetKey(foldedUsername string) string {
    digest := sha256.Sum256([]byte(foldedUsername))

    return "account:" + hex.EncodeToString(digest[:])
}

var _ melodysecuritycontract.Authenticator = (*AccountSignInBudget)(nil)
