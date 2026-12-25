package security

import (
    "errors"
    "testing"

    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
    melodyhttpcontract "github.com/precision-soft/melody/v4/http/contract"
    melodysecurity "github.com/precision-soft/melody/v4/security"
    securitycontract "github.com/precision-soft/melody/v4/security/contract"
)

func TestLoginAuthentication_GivesTheBudgetBackOnlyForAnAcceptedSignInThatPresentedACode(t *testing.T) {
    budget := budgetOverPassword()
    login := NewLoginAuthentication(melodysecurity.NewAuthenticatorManager([]securitycontract.Authenticator{budget}), budget)

    for attempt := 0; attempt < budgetTestAllowance; attempt++ {
        if _, authenticateErr := login.Authenticate(withItsRuntime(budgetRequestWithHeader(t, "secret", melodysecurity.DefaultTotpCodeHeaderName))); nil != authenticateErr {
            t.Fatalf("expected attempt %d to pass and give the budget back, got %v", attempt, authenticateErr)
        }
    }

    for attempt := 0; attempt < budgetTestAllowance; attempt++ {
        if _, authenticateErr := budget.Authenticate(withItsRuntime(budgetRequestWithHeader(t, "secret", melodysecurity.DefaultTotpCodeHeaderName))); nil != authenticateErr {
            t.Fatalf("expected the budget given back after each accepted sign-in, attempt %d refused: %v", attempt, authenticateErr)
        }
    }
}

type failingAfterTheBudget struct {
    budget *SecondFactorBudget
}

func (instance failingAfterTheBudget) Supports(request melodyhttpcontract.Request) bool {
    return instance.budget.Supports(request)
}

func (instance failingAfterTheBudget) Authenticate(runtimeInstance melodycontainercontract.Runtime, request melodyhttpcontract.Request) (securitycontract.Token, error) {
    if _, budgetErr := instance.budget.Authenticate(runtimeInstance, request); nil != budgetErr {
        return nil, budgetErr
    }

    return nil, errTheEnrollmentStoreIsUnreachable
}

var errTheEnrollmentStoreIsUnreachable = errors.New("the enrollment store is unreachable")

func TestLoginAuthentication_RefundsTheUnitOfAFactorTheChainCouldNotJudge(t *testing.T) {
    budget := budgetOverPassword()
    login := NewLoginAuthentication(melodysecurity.NewAuthenticatorManager([]securitycontract.Authenticator{failingAfterTheBudget{budget: budget}}), budget)

    for attempt := 0; attempt <= budgetTestAllowance; attempt++ {
        if _, authenticateErr := login.Authenticate(withItsRuntime(budgetRequestWithHeader(t, "secret", melodysecurity.DefaultTotpCodeHeaderName))); false == errors.Is(authenticateErr, errTheEnrollmentStoreIsUnreachable) {
            t.Fatalf("expected attempt %d to reach the failing factor with its unit refunded, got %v", attempt, authenticateErr)
        }
    }
}
