package security

import (
    "errors"
    "strings"
    "testing"
    "time"

    "github.com/precision-soft/melody/v4/.example/entity"
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
    melodyexception "github.com/precision-soft/melody/v4/exception"
    melodyhttpmiddleware "github.com/precision-soft/melody/v4/http/middleware"
)

func accountBudgetOverPassword(limiter *scriptedRuntimeLimiter, config AccountSignInBudgetConfig) *AccountSignInBudget {
    password := NewPasswordAuthenticator(func(runtimeInstance melodycontainercontract.Runtime, username string, password string) (*entity.User, bool, error) {
        if "secret" != password {
            return nil, false, nil
        }

        return entity.NewUser("user-"+username, username, "", testPasswordHash, []string{"ROLE_EDITOR"}), true, nil
    })

    return NewAccountSignInBudget(password, limiter, strings.ToLower, config)
}

func TestAccountSignInBudget_KeysOnADigestOfTheFoldedName(t *testing.T) {
    limiter := &scriptedRuntimeLimiter{t: t, allowed: true}

    _, _ = accountBudgetOverPassword(limiter, AccountSignInBudgetConfig{}).Authenticate(withItsRuntime(passwordRequest(t, "EDITOR", "wrong")))

    if 1 != len(limiter.keyList) || AccountSignInBudgetKey("editor") != limiter.keyList[0] {
        t.Fatalf("expected one spend under the folded name's key, got %v", limiter.keyList)
    }

    if true == strings.Contains(limiter.keyList[0], "editor") || 72 != len(limiter.keyList[0]) {
        t.Fatalf("expected the key to carry a sha-256 digest and never the name, got %q", limiter.keyList[0])
    }
}

func TestAccountSignInBudget_ASpentBudgetRefusesBeforeThePasswordIsChecked(t *testing.T) {
    limiter := &scriptedRuntimeLimiter{t: t, allowed: false, retryAfter: 42}

    token, spentErr := accountBudgetOverPassword(limiter, AccountSignInBudgetConfig{}).Authenticate(withItsRuntime(passwordRequest(t, "editor", "secret")))

    var refusal *AccountSignInBudgetSpentError
    if nil != token || false == errors.As(spentErr, &refusal) || 42 != refusal.RetryAfter || false == errors.Is(spentErr, ErrAccountSignInBudgetSpent) {
        t.Fatalf("expected the right password refused as spent with the decision's RetryAfter, got %v %v", token, spentErr)
    }
}

func TestAccountSignInBudget_OnlyAnAcceptedPasswordResetsTheKey(t *testing.T) {
    limiter := &scriptedRuntimeLimiter{t: t, allowed: true}
    budget := accountBudgetOverPassword(limiter, AccountSignInBudgetConfig{})

    _, _ = budget.Authenticate(withItsRuntime(passwordRequest(t, "editor", "wrong")))
    if 1 != len(limiter.keyList) {
        t.Fatalf("expected a refused password to spend without a reset, got %v", limiter.keyList)
    }

    _, _ = budget.Authenticate(withItsRuntime(passwordRequest(t, "editor", "secret")))
    if 3 != len(limiter.keyList) {
        t.Fatalf("expected an accepted password to spend and reset, got %v", limiter.keyList)
    }
}

func TestAccountSignInBudget_AClosedLimiterThatCannotBeReadAnswersUnavailable(t *testing.T) {
    storeErr := melodyexception.NewError("redis rate limiter store failure", nil, melodyexception.MarkInfrastructureFailure(errors.New("connection refused")))
    limiter := &scriptedRuntimeLimiter{t: t, allowed: false, allowErr: storeErr}

    _, authenticateErr := accountBudgetOverPassword(limiter, AccountSignInBudgetConfig{}).Authenticate(withItsRuntime(passwordRequest(t, "editor", "secret")))
    if false == errors.Is(authenticateErr, ErrAccountSignInBudgetUnavailable) || false == melodyexception.AnswersUnavailable(authenticateErr) {
        t.Fatalf("expected the unreadable budget answered as unavailable, got %v", authenticateErr)
    }
}

func TestAccountSignInBudget_DisabledNeverAsksTheLimiter(t *testing.T) {
    limiter := &scriptedRuntimeLimiter{t: t, allowed: false}

    token, authenticateErr := accountBudgetOverPassword(limiter, AccountSignInBudgetConfig{Disabled: true}).Authenticate(withItsRuntime(passwordRequest(t, "editor", "secret")))
    if nil != authenticateErr || nil == token || false == token.IsAuthenticated() || 0 != len(limiter.keyList) {
        t.Fatalf("expected the disabled budget to leave the password unmetered, got %v %v %v", token, authenticateErr, limiter.keyList)
    }
}

func TestAccountSignInBudget_AFailedPasswordCheckRefundsItsUnit(t *testing.T) {
    directoryDown := true
    password := NewPasswordAuthenticator(func(runtimeInstance melodycontainercontract.Runtime, username string, password string) (*entity.User, bool, error) {
        if true == directoryDown {
            return nil, false, errors.New("directory unreachable")
        }

        if "secret" != password {
            return nil, false, nil
        }

        return entity.NewUser("user-"+username, username, "", testPasswordHash, []string{"ROLE_EDITOR"}), true, nil
    })

    limiter := melodyhttpmiddleware.NewSlidingWindowLimiter("account_sign_in", 3, time.Hour, melodyhttpmiddleware.LimiterConfig{})
    budget := NewAccountSignInBudget(password, limiter, strings.ToLower, AccountSignInBudgetConfig{})

    for range 5 {
        if _, checkErr := budget.Authenticate(withItsRuntime(passwordRequest(t, "editor", "secret"))); nil == checkErr || true == errors.Is(checkErr, ErrAccountSignInBudgetSpent) {
            t.Fatalf("expected the failed check answered as the outage, got %v", checkErr)
        }
    }

    directoryDown = false
    token, authenticateErr := budget.Authenticate(withItsRuntime(passwordRequest(t, "editor", "secret")))
    if nil != authenticateErr || nil == token || false == token.IsAuthenticated() {
        t.Fatalf("expected the right password accepted once the directory is back, got %v %v", token, authenticateErr)
    }

    for range 2 {
        _, _ = budget.Authenticate(withItsRuntime(passwordRequest(t, "editor", "wrong")))
    }

    directoryDown = true
    _, _ = budget.Authenticate(withItsRuntime(passwordRequest(t, "editor", "secret")))
    directoryDown = false

    if _, refusedErr := budget.Authenticate(withItsRuntime(passwordRequest(t, "editor", "wrong"))); true == errors.Is(refusedErr, ErrAccountSignInBudgetSpent) {
        t.Fatalf("expected the failed check's unit refunded beside the two refused passwords, got %v", refusedErr)
    }

    if _, spentErr := budget.Authenticate(withItsRuntime(passwordRequest(t, "editor", "wrong"))); false == errors.Is(spentErr, ErrAccountSignInBudgetSpent) {
        t.Fatalf("expected three refused passwords to spend the budget of three, got %v", spentErr)
    }
}

func TestAccountSignInBudget_AFailedCheckRefundsItsUnitAloneBesideAConcurrentRefusedPassword(t *testing.T) {
    var budget *AccountSignInBudget
    concurrentRan := false
    password := NewPasswordAuthenticator(func(runtimeInstance melodycontainercontract.Runtime, username string, password string) (*entity.User, bool, error) {
        if "outage" == password {
            if false == concurrentRan {
                concurrentRan = true
                _, _ = budget.Authenticate(withItsRuntime(passwordRequest(t, "editor", "wrong")))
            }

            return nil, false, errors.New("directory unreachable")
        }

        if "secret" != password {
            return nil, false, nil
        }

        return entity.NewUser("user-"+username, username, "", testPasswordHash, []string{"ROLE_EDITOR"}), true, nil
    })

    limiter := melodyhttpmiddleware.NewSlidingWindowLimiter("account_sign_in", 3, time.Hour, melodyhttpmiddleware.LimiterConfig{})
    budget = NewAccountSignInBudget(password, limiter, strings.ToLower, AccountSignInBudgetConfig{})

    if _, checkErr := budget.Authenticate(withItsRuntime(passwordRequest(t, "editor", "outage"))); nil == checkErr {
        t.Fatalf("expected the failed check answered as the outage")
    }

    for index := range 2 {
        if _, refusedErr := budget.Authenticate(withItsRuntime(passwordRequest(t, "editor", "wrong"))); true == errors.Is(refusedErr, ErrAccountSignInBudgetSpent) {
            t.Fatalf("expected refused password %d admitted beside the concurrent one, got %v", index, refusedErr)
        }
    }

    if _, spentErr := budget.Authenticate(withItsRuntime(passwordRequest(t, "editor", "wrong"))); false == errors.Is(spentErr, ErrAccountSignInBudgetSpent) {
        t.Fatalf("expected the concurrent refused password still counted, so the third refused one spends the budget, got %v", spentErr)
    }
}
