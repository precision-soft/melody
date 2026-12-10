package security

import (
    "errors"
    "fmt"
    "time"

    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/exception"
    melodyhttpcontract "github.com/precision-soft/melody/v4/http/contract"
    melodylogging "github.com/precision-soft/melody/v4/logging"
    melodysecuritycontract "github.com/precision-soft/melody/v4/security/contract"
)

/* ErrSecondFactorBudgetSpent is the refusal of a sign-in whose account has spent its second-factor budget; the door answers it 429 before any code is verified. */
var ErrSecondFactorBudgetSpent = errors.New("second factor budget spent")

/* SecondFactorBudgetSpentError is Spend's refusal past the allowance: it reads as ErrSecondFactorBudgetSpent and carries the decision's RetryAfter, which both doors serve as Retry-After on their 429. */
type SecondFactorBudgetSpentError struct {
    RetryAfter time.Duration
}

func (instance *SecondFactorBudgetSpentError) Error() string {
    return ErrSecondFactorBudgetSpent.Error()
}

func (instance *SecondFactorBudgetSpentError) Is(target error) bool {
    return ErrSecondFactorBudgetSpent == target
}

/* ErrSecondFactorBudgetUnavailable is the refusal of a sign-in whose second-factor budget could not be read, answered 503. */
var ErrSecondFactorBudgetUnavailable = errors.New("second factor budget unavailable")

/* NewSecondFactorBudget fronts the second factor with a budget per account on the factors it presents, right ones included. */
func NewSecondFactorBudget(
    primary melodysecuritycontract.Authenticator,
    limiter melodyhttpcontract.RateLimiter,
    headerNames ...string,
) *SecondFactorBudget {
    return &SecondFactorBudget{
        primary:     primary,
        limiter:     limiter,
        headerNames: append([]string{}, headerNames...),
    }
}

type SecondFactorBudget struct {
    primary     melodysecuritycontract.Authenticator
    limiter     melodyhttpcontract.RateLimiter
    headerNames []string
}

func (instance *SecondFactorBudget) Supports(request melodyhttpcontract.Request) bool {
    return instance.primary.Supports(request)
}

func (instance *SecondFactorBudget) Authenticate(runtimeInstance melodycontainercontract.Runtime, request melodyhttpcontract.Request) (melodysecuritycontract.Token, error) {
    token, authenticateErr := instance.primary.Authenticate(runtimeInstance, request)
    if nil != authenticateErr {
        return nil, authenticateErr
    }

    if nil == token || false == token.IsAuthenticated() {
        return token, nil
    }

    if false == instance.carriesSecondFactor(request) {
        return token, nil
    }

    decision, spendErr := instance.Spend(runtimeInstance, token.UserIdentifier())
    if nil != spendErr {
        return nil, spendErr
    }

    /* the sign-in refunds this unit when the factor behind could not be judged */
    if attributes := request.Attributes(); nil != attributes {
        attributes.Set(requestAttributeSecondFactorBudgetDecision, spentUnit{userIdentifier: token.UserIdentifier(), decision: decision})
    }

    return token, nil
}

/* refundUnjudged gives back the unit this request spent, for a sign-in whose second factor failed without being judged */
func (instance *SecondFactorBudget) refundUnjudged(runtimeInstance melodycontainercontract.Runtime, request melodyhttpcontract.Request) {
    attributes := request.Attributes()
    if nil == attributes {
        return
    }

    value, exists := attributes.Get(requestAttributeSecondFactorBudgetDecision)
    if false == exists {
        return
    }

    unit, isUnit := value.(spentUnit)
    if false == isUnit {
        return
    }

    attributes.Remove(requestAttributeSecondFactorBudgetDecision)

    if refundErr := instance.Refund(runtimeInstance, unit.userIdentifier, unit.decision); nil != refundErr {
        journalBudgetFailure(runtimeInstance, "second factor budget refund after an unjudged sign-in factor failed", refundErr)
    }
}

type spentUnit struct {
    userIdentifier string
    decision       melodyhttpcontract.RateLimitDecision
}

const requestAttributeSecondFactorBudgetDecision = "example.login.second_factor_budget_decision"

/* Spend counts one presented second factor against the account. */
func (instance *SecondFactorBudget) Spend(runtimeInstance melodycontainercontract.Runtime, userIdentifier string) (melodyhttpcontract.RateLimitDecision, error) {
    decision, allowErr := instance.limiter.Allow(runtimeInstance, secondFactorBudgetKey(userIdentifier), melodyhttpcontract.AllowOptions{})
    if nil != allowErr {
        if true == decision.Allowed {
            journalBudgetFailure(runtimeInstance, "second factor budget unreadable, the code is read uncounted", allowErr)

            return melodyhttpcontract.RateLimitDecision{}, nil
        }

        /* only the limiter's own outage is one: the caller's end and a refused call are not the store's */
        if false == exception.AnswersUnavailable(allowErr) {
            return melodyhttpcontract.RateLimitDecision{}, allowErr
        }

        return melodyhttpcontract.RateLimitDecision{}, exception.MarkInfrastructureFailure(fmt.Errorf("%w: %w", ErrSecondFactorBudgetUnavailable, allowErr))
    }

    if false == decision.Allowed {
        return decision, &SecondFactorBudgetSpentError{RetryAfter: decision.RetryAfter}
    }

    return decision, nil
}

/* Refund gives back the one unit Spend counted under decision, for a door whose check failed without judging the factor; a decision that counted nothing refunds nothing. */
func (instance *SecondFactorBudget) Refund(runtimeInstance melodycontainercontract.Runtime, userIdentifier string, decision melodyhttpcontract.RateLimitDecision) error {
    if false == decision.Allowed {
        return nil
    }

    return instance.limiter.Refund(runtimeInstance, secondFactorBudgetKey(userIdentifier), 1, melodyhttpcontract.RefundOptions{Window: decision.Window})
}

/* Release gives an account its whole budget back once a second factor it presented was accepted. */
func (instance *SecondFactorBudget) Release(runtimeInstance melodycontainercontract.Runtime, userIdentifier string) error {
    return instance.limiter.Reset(runtimeInstance, secondFactorBudgetKey(userIdentifier))
}

func journalBudgetFailure(runtimeInstance melodycontainercontract.Runtime, message string, failureErr error) {
    logger := melodylogging.LoggerFromRuntime(runtimeInstance)
    if nil == logger {
        return
    }

    logger.Error(message, exception.LogContext(failureErr, exception.LogContextOptions{}))
}

func (instance *SecondFactorBudget) carriesSecondFactor(request melodyhttpcontract.Request) bool {
    for _, headerName := range instance.headerNames {
        if "" != request.Header(headerName) {
            return true
        }
    }

    return false
}

func secondFactorBudgetKey(userIdentifier string) string {
    return "account:" + userIdentifier
}

var _ melodysecuritycontract.Authenticator = (*SecondFactorBudget)(nil)
