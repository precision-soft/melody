package config

import (
    "time"

    "github.com/precision-soft/melody/v4/.example/repository"
    "github.com/precision-soft/melody/v4/.example/security"
    melodybound "github.com/precision-soft/melody/v4/bound"
    melodyclockcontract "github.com/precision-soft/melody/v4/clock/contract"
    melodyhttpcontract "github.com/precision-soft/melody/v4/http/contract"
    melodyhttpmiddleware "github.com/precision-soft/melody/v4/http/middleware"
    melodysecuritycontract "github.com/precision-soft/melody/v4/security/contract"
)

const (
    /* accountSignInBudgetLimiterName keys the per-account sign-in budget's counters */
    accountSignInBudgetLimiterName = "account_sign_in"

    /* ten refused passwords in fifteen minutes: a person mistyping stays well under it, a guess spread over many addresses reaches forty an hour per account at most */
    accountSignInBudgetAllowance = 10
    accountSignInBudgetWindow    = 15 * time.Minute
)

/* accountSignInBudgetConfig is the per-account sign-in budget's declaration. The off door is Go alone: Disabled: true written here. */
func accountSignInBudgetConfig() security.AccountSignInBudgetConfig {
    return security.AccountSignInBudgetConfig{}
}

func (instance *Module) withAccountSignInBudget(
    password melodysecuritycontract.Authenticator,
    clockInstance melodyclockcontract.Clock,
    config security.AccountSignInBudgetConfig,
) melodysecuritycontract.Authenticator {
    if nil == config.ClientAddress {
        config.ClientAddress = func(request melodyhttpcontract.Request) string {
            return instance.trustedProxyResolver.Resolve(request)
        }
    }

    return security.NewAccountSignInBudget(password, instance.buildAccountSignInBudgetLimiter(clockInstance), repository.NormalizedUsername, config)
}

func (instance *Module) buildAccountSignInBudgetLimiter(clockInstance melodyclockcontract.Clock) melodyhttpcontract.RateLimiter {
    if true == instance.redisConfigured() {
        return &runtimeResolvedRateLimiter{serviceName: serviceAccountSignInBudgetLimiter}
    }

    return melodyhttpmiddleware.NewSlidingWindowLimiter(accountSignInBudgetLimiterName, accountSignInBudgetAllowance, accountSignInBudgetWindow, melodyhttpmiddleware.LimiterConfig{
        MaxKeys:   melodybound.Of(inProcessWriteThrottleMaxAddresses),
        FullTable: melodyhttpmiddleware.LimiterFullTableKeepSpent,
        Clock:     clockInstance,
    })
}
