package security

import (
    "errors"
    "fmt"
    "strings"
    "testing"
    "time"

    "github.com/precision-soft/melody/v4/.example/entity"
    melodycontainer "github.com/precision-soft/melody/v4/container"
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
    melodyexception "github.com/precision-soft/melody/v4/exception"
    melodyhttpcontract "github.com/precision-soft/melody/v4/http/contract"
    melodyhttpmiddleware "github.com/precision-soft/melody/v4/http/middleware"
    melodylogging "github.com/precision-soft/melody/v4/logging"
    melodyloggingcontract "github.com/precision-soft/melody/v4/logging/contract"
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

type spentBudgetJournalLogger struct {
    melodyloggingcontract.Logger
    messages []string
    contexts []melodyloggingcontract.Context
}

func (instance *spentBudgetJournalLogger) Warning(message string, context melodyloggingcontract.Context) {
    instance.messages = append(instance.messages, message)
    instance.contexts = append(instance.contexts, context)
}

func TestAccountSignInBudget_ASpentBudgetIsJournaledNamingTheAccountDigestAndTheClient(t *testing.T) {
    journal := &spentBudgetJournalLogger{Logger: melodylogging.NewNopLogger()}
    request := passwordRequest(t, "Editor", "secret")
    request.RuntimeInstance().Scope().MustOverrideProtectedInstance(melodylogging.ServiceLogger, journal, melodycontainer.OverrideOptions{})

    limiter := &scriptedRuntimeLimiter{t: t, allowed: false}
    if _, spentErr := accountBudgetOverPassword(limiter, AccountSignInBudgetConfig{}).Authenticate(request.RuntimeInstance(), request); false == errors.Is(spentErr, ErrAccountSignInBudgetSpent) {
        t.Fatalf("expected the spent budget refused, got %v", spentErr)
    }

    if 1 != len(journal.messages) || AccountSignInBudgetSpentMessage != journal.messages[0] {
        t.Fatalf("expected one spent budget line, got %v", journal.messages)
    }

    account, _ := journal.contexts[0]["account"].(string)
    if strings.TrimPrefix(AccountSignInBudgetKey("editor"), "account:") != account || true == strings.Contains(fmt.Sprint(journal.contexts[0]), "ditor") {
        t.Fatalf("expected the account named by its digest alone, got %v", journal.contexts[0])
    }

    if _, named := journal.contexts[0]["clientAddress"]; false == named {
        t.Fatalf("expected the client address named, got %v", journal.contexts[0])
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

func TestAccountSignInBudget_ASpentBudgetJournalsTheAddressItsClientAddressResolverCharges(t *testing.T) {
    journal := &spentBudgetJournalLogger{Logger: melodylogging.NewNopLogger()}
    request := passwordRequest(t, "editor", "secret")
    request.HttpRequest().Header.Set("X-Forwarded-For", "198.51.100.9")
    request.RuntimeInstance().Scope().MustOverrideProtectedInstance(melodylogging.ServiceLogger, journal, melodycontainer.OverrideOptions{})

    config := AccountSignInBudgetConfig{ClientAddress: func(melodyhttpcontract.Request) string { return "203.0.113.7" }}
    limiter := &scriptedRuntimeLimiter{t: t, allowed: false}
    if _, spentErr := accountBudgetOverPassword(limiter, config).Authenticate(request.RuntimeInstance(), request); false == errors.Is(spentErr, ErrAccountSignInBudgetSpent) {
        t.Fatalf("expected the spent budget refused, got %v", spentErr)
    }

    if 1 != len(journal.contexts) || "203.0.113.7" != journal.contexts[0]["clientAddress"] {
        t.Fatalf("expected the charged address named, got %v", journal.contexts)
    }
}

func TestAccountSignInBudget_HandsTheLoginFailureLineTheAccountsDigest(t *testing.T) {
    for name, config := range map[string]AccountSignInBudgetConfig{"counted": {}, "disabled": {Disabled: true}} {
        limiter := &scriptedRuntimeLimiter{t: t, allowed: true}
        request := passwordRequest(t, "EDITOR", "wrong")

        _, _ = accountBudgetOverPassword(limiter, config).Authenticate(withItsRuntime(request))

        digest, exists := request.Attributes().Get(RequestAttributeLoginAccountDigest)
        if false == exists || strings.TrimPrefix(AccountSignInBudgetKey("editor"), "account:") != digest {
            t.Fatalf("%s: expected the folded name's digest on the request, got %v", name, digest)
        }
    }
}
