package config

import (
    "context"
    "errors"
    "fmt"
    nethttp "net/http"
    "net/http/httptest"
    "strings"
    "testing"
    "time"

    "github.com/precision-soft/melody/v4/.example/entity"
    "github.com/precision-soft/melody/v4/.example/security"
    melodyclock "github.com/precision-soft/melody/v4/clock"
    melodycontainer "github.com/precision-soft/melody/v4/container"
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
    melodyruntime "github.com/precision-soft/melody/v4/container/runtime"
    melodyexception "github.com/precision-soft/melody/v4/exception"
    melodyhttp "github.com/precision-soft/melody/v4/http"
    melodysecurity "github.com/precision-soft/melody/v4/security"
    melodysecuritycontract "github.com/precision-soft/melody/v4/security/contract"
)

func signInDoorWithAccountBudget(t *testing.T, budgetConfig security.AccountSignInBudgetConfig) func(peer string, username string, password string) (int, time.Duration) {
    t.Helper()

    moduleInstance := &Module{trustedProxyResolver: newTrustedProxyResolver("", time.Now)}
    password := security.NewPasswordAuthenticator(func(runtimeInstance melodycontainercontract.Runtime, username string, password string) (*entity.User, bool, error) {
        if "secret" != password {
            return nil, false, nil
        }

        return entity.NewUser("user-"+username, username, "", "hash", []string{"ROLE_EDITOR"}), true, nil
    })

    firstFactor := moduleInstance.withAccountSignInBudget(password, melodyclock.NewFrozenClock(time.Unix(1700000000, 0)), budgetConfig)

    door := &security.LoginDoorAuthenticator{}
    door.Bind(security.NewLoginAuthentication(melodysecurity.NewAuthenticatorManager([]melodysecuritycontract.Authenticator{firstFactor}), nil))

    runtimeInstance := melodyruntime.NewRun(context.Background(), melodycontainer.NewContainer(melodycontainer.ContainerConfig{}).NewScope())

    return func(peer string, username string, password string) (int, time.Duration) {
        httpRequest := httptest.NewRequest(nethttp.MethodPost, "/login/check/", strings.NewReader(`{"username":"`+username+`","password":"`+password+`"}`))
        httpRequest.Header.Set("Content-Type", "application/json")
        httpRequest.RemoteAddr = peer + ":41234"
        request := melodyhttp.NewRequest(httpRequest, runtimeInstance, melodyhttp.RequestConfig{RequestContext: melodyhttp.NewRequestContext("account-budget-test", time.Now())})

        token, authenticateErr := door.Authenticate(runtimeInstance, request)
        if nil != authenticateErr {
            var httpError *melodyexception.HttpException
            if false == errors.As(authenticateErr, &httpError) {
                t.Fatalf("expected a token or an http error, got %v", authenticateErr)
            }

            return httpError.StatusCode(), httpError.RetryAfter()
        }

        if true == token.IsAuthenticated() {
            return nethttp.StatusOK, 0
        }

        return nethttp.StatusUnauthorized, 0
    }
}

func TestAccountSignInBudget_AFloodOfOtherUsernamesDoesNotGiveASpentAccountItsBudgetBack(t *testing.T) {
    signIn := signInDoorWithAccountBudget(t, accountSignInBudgetConfig())

    for range accountSignInBudgetAllowance {
        signIn("10.0.0.1", "editor", "wrong")
    }

    for index := range inProcessWriteThrottleMaxAddresses + 100 {
        signIn("10.1.0.1", fmt.Sprintf("flood-%d", index), "wrong")
    }

    if status, retryAfter := signIn("192.0.2.77", "editor", "secret"); nethttp.StatusTooManyRequests != status || 0 >= retryAfter {
        t.Fatalf("expected the guessed account still refused 429 after the flood, got %d %v", status, retryAfter)
    }
}

func TestAccountSignInBudget_RefusesAnAccountGuessedFromManyAddresses(t *testing.T) {
    signIn := signInDoorWithAccountBudget(t, accountSignInBudgetConfig())

    for attempt := 1; attempt <= accountSignInBudgetAllowance; attempt++ {
        if status, _ := signIn(fmt.Sprintf("10.0.%d.1", attempt), "editor", "wrong"); nethttp.StatusUnauthorized != status {
            t.Fatalf("expected refused password %d answered 401, got %d", attempt, status)
        }
    }

    status, retryAfter := signIn("192.0.2.77", "Editor ", "secret")
    if nethttp.StatusTooManyRequests != status || 0 >= retryAfter {
        t.Fatalf("expected the account refused 429 with a Retry-After from a fresh address under another spelling, right password included, got %d %v", status, retryAfter)
    }

    if status, _ := signIn("10.0.0.1", "admin", "wrong"); nethttp.StatusUnauthorized != status {
        t.Fatalf("expected another account to keep its own budget, got %d", status)
    }
}

func TestAccountSignInBudget_AnAcceptedPasswordGivesTheBudgetBack(t *testing.T) {
    signIn := signInDoorWithAccountBudget(t, accountSignInBudgetConfig())

    for round := 0; round < 3; round++ {
        for attempt := 1; attempt < accountSignInBudgetAllowance; attempt++ {
            if status, _ := signIn("10.0.0.1", "editor", "wrong"); nethttp.StatusUnauthorized != status {
                t.Fatalf("expected round %d refused password %d answered 401, got %d", round, attempt, status)
            }
        }

        if status, _ := signIn("10.0.0.1", "editor", "secret"); nethttp.StatusOK != status {
            t.Fatalf("expected round %d's right password accepted inside the budget, got %d", round, status)
        }
    }
}

func TestAccountSignInBudget_TheDoorOffLeavesTheAccountUnmetered(t *testing.T) {
    signIn := signInDoorWithAccountBudget(t, security.AccountSignInBudgetConfig{Disabled: true})

    for attempt := 1; attempt <= 3*accountSignInBudgetAllowance; attempt++ {
        if status, _ := signIn("10.0.0.1", "editor", "wrong"); nethttp.StatusUnauthorized != status {
            t.Fatalf("expected refused password %d answered 401 with the budget off, got %d", attempt, status)
        }
    }
}
