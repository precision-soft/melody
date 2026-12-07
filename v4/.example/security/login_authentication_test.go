package security

import (
    "testing"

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
