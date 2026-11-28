package config

import (
    "time"

    "github.com/precision-soft/melody/v4/.example/entity"
    "github.com/precision-soft/melody/v4/.example/persistence"
    "github.com/precision-soft/melody/v4/.example/security"
    "github.com/precision-soft/melody/v4/.example/service"
    "github.com/precision-soft/melody/v4/.example/twofactor"
    melodyapplicationcontract "github.com/precision-soft/melody/v4/application/contract"
    melodybound "github.com/precision-soft/melody/v4/bound"
    melodyclock "github.com/precision-soft/melody/v4/clock"
    melodyclockcontract "github.com/precision-soft/melody/v4/clock/contract"
    melodyconfig "github.com/precision-soft/melody/v4/config"
    melodycontainer "github.com/precision-soft/melody/v4/container"
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
    melodyexception "github.com/precision-soft/melody/v4/exception"
    melodyhttpcontract "github.com/precision-soft/melody/v4/http/contract"
    melodyhttpmiddleware "github.com/precision-soft/melody/v4/http/middleware"
    melodysecurity "github.com/precision-soft/melody/v4/security"
    melodysecuritycontract "github.com/precision-soft/melody/v4/security/contract"
    bun "github.com/uptrace/bun"
)

const (
    /* secondFactorReplayGuardSuffix follows the application namespace in the key of the codes the sign-in and the verification door burn, apart from the internal firewall's nonces */
    secondFactorReplayGuardSuffix = ":2fa"

    /* secondFactorBudgetLimiterName keys the per-account budget of presented second factors apart from the per-address write budget under the same prefix */
    secondFactorBudgetLimiterName = "second_factor_budget"

    /* secondFactorBudgetAllowance codes may be presented for one account inside secondFactorBudgetWindow: enough for a user who mistypes, far too few to walk a million six-digit codes */
    secondFactorBudgetAllowance = 5
    secondFactorBudgetWindow    = 15 * time.Minute
)

/* registerTwoFactorStoreService wires the two-factor store, which keeps a user's TOTP secret and single-use recovery codes encrypted at rest, only when a database is configured; the enrollment table belongs to the example's migration set. The store is resolved at the first request that needs it, after the catalogue schema, so a refused migration answers 503 to that request and the next one resolves again. */
func (instance *Module) registerTwoFactorStoreService(registrar melodyapplicationcontract.ServiceRegistrar) {
    if false == instance.catalogueWired {
        return
    }

    pendingLifetime := instance.twoFactorPendingLifetime()

    registrar.RegisterService(
        twofactor.ServiceStore,
        func(resolver melodycontainercontract.Resolver) (*twofactor.Store, error) {
            /* the handle is resolved by name, the way the catalogue storage resolves it, so the store closes ahead of the pool it reads through */
            database, resolveErr := melodycontainer.FromResolver[*bun.DB](resolver.Runtime().Context(), resolver, serviceDatabase)
            if nil != resolveErr {
                return nil, resolveErr
            }

            /* the enrollment table belongs to the catalogue's migration set, which the catalogue schema applies under this resolution's runtime */
            if _, schemaErr := melodycontainer.FromResolver[*persistence.CatalogSchema](resolver.Runtime().Context(), resolver, persistence.ServiceCatalogSchema); nil != schemaErr {
                return nil, schemaErr
            }

            return twofactor.NewStore(database, twofactor.StoreConfig{
                Clock:                     melodyclock.ClockMustFromResolver(resolver.Runtime().Context(), resolver),
                PendingEnrollmentLifetime: pendingLifetime,
            }), nil
        },
        melodycontainer.RegisterOptions{},
    )
}

/* twoFactorPendingLifetime is APP_TWO_FACTOR_PENDING_LIFETIME, the time a set-up stays confirmable */
func (instance *Module) twoFactorPendingLifetime() time.Duration {
    resolved, resolveErr := melodyconfig.ResolveLimitParameter(
        instance.configuration.MustGet(parameterTwoFactorPendingLifetime),
        environmentKeyTwoFactorPendingLifetime,
        twoFactorPendingLifetimeRule,
    )
    if nil != resolveErr {
        melodyexception.Panic(melodyexception.FromError(resolveErr))
    }

    return resolved.Value
}

var twoFactorPendingLifetimeRule = melodybound.Rule[time.Duration]{
    Default: twofactor.DefaultPendingEnrollmentLifetime,
    Minimum: time.Second,
}

/* buildSecondFactorReplayGuard is the one memory of accepted codes both the sign-in and the verification door burn a code in, so a code spent at either door is refused at the other: in redis when the example has one, shared by every replica, and in this process otherwise. */
func (instance *Module) buildSecondFactorReplayGuard(clockInstance melodyclockcontract.Clock) melodysecuritycontract.NonceGuard {
    if false == instance.redisConfigured() {
        return melodysecurity.NewMemoryNonceGuard(melodysecurity.MemoryNonceGuardConfig{Clock: clockInstance})
    }

    return &runtimeResolvedNonceGuard{serviceName: serviceSecondFactorReplayGuard}
}

/* buildLoginAuthentication is the chain the sign-in door authenticates through. Without a database there is no enrollment to read, so the password stands alone; with one, an enrolled account also presents a TOTP code or a recovery code, through the framework's second-factor authenticator, and the code is only read while the account's budget lasts. */
func (instance *Module) buildLoginAuthentication(
    clockInstance melodyclockcontract.Clock,
    replayGuard melodysecuritycontract.NonceGuard,
) *security.LoginAuthentication {
    password := security.NewPasswordAuthenticator(checkLoginPassword)

    if false == instance.catalogueWired {
        return security.NewLoginAuthentication(melodysecurity.NewAuthenticatorManager([]melodysecuritycontract.Authenticator{password}), nil)
    }

    budget := security.NewSecondFactorBudget(
        password,
        instance.buildSecondFactorBudgetLimiter(clockInstance),
        melodysecurity.DefaultTotpCodeHeaderName,
        melodysecurity.DefaultTotpRecoveryHeaderName,
    )

    secondFactor := melodysecurity.NewTotpSecondFactorAuthenticator(
        budget,
        twofactor.NewEnrollments(twofactor.StoreFromRuntime),
        melodysecurity.TotpSecondFactorAuthenticatorConfig{
            ReplayGuard: replayGuard,
            Clock:       clockInstance,
        },
    )

    return security.NewLoginAuthentication(melodysecurity.NewAuthenticatorManager([]melodysecuritycontract.Authenticator{secondFactor}), budget)
}

/* buildSecondFactorBudgetLimiter counts the presented codes in redis when the example has one, so every replica spends one budget, and in this process otherwise; with redis unreachable the limiter fails closed, so a code is refused rather than read uncounted. A store failure is returned to the budget, which journals it on the request's logger. The in-process budget is keyed per account and spent only once the password was accepted, so its 10,000 entries are accounts that presented a code; a full table gives the slot of the account seen longest ago to the next one, and handing one account its budget back early takes the passwords of 10,000 others. */
func (instance *Module) buildSecondFactorBudgetLimiter(clockInstance melodyclockcontract.Clock) melodyhttpcontract.RateLimiter {
    if true == instance.redisConfigured() {
        return &runtimeResolvedRateLimiter{serviceName: serviceSecondFactorBudgetLimiter}
    }

    return melodyhttpmiddleware.NewSlidingWindowLimiter(secondFactorBudgetLimiterName, secondFactorBudgetAllowance, secondFactorBudgetWindow, melodyhttpmiddleware.LimiterConfig{
        MaxKeys: melodybound.Of(inProcessWriteThrottleMaxAddresses),
        Clock:   clockInstance,
    })
}

/* checkLoginPassword checks a username and password against the accounts through the user service of the request's container. */
func checkLoginPassword(runtimeInstance melodycontainercontract.Runtime, username string, password string) (*entity.User, bool, error) {
    return service.MustGetUserService(runtimeInstance.Context(), runtimeInstance.Scope()).AuthenticateByUsernameAndPassword(runtimeInstance.Context(), username, password)
}
