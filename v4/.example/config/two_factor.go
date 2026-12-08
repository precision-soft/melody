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
    melodyruntime "github.com/precision-soft/melody/v4/container/runtime"
    melodyexception "github.com/precision-soft/melody/v4/exception"
    melodyhttpcontract "github.com/precision-soft/melody/v4/http/contract"
    melodyhttpmiddleware "github.com/precision-soft/melody/v4/http/middleware"
    melodysecurity "github.com/precision-soft/melody/v4/security"
    melodysecuritycontract "github.com/precision-soft/melody/v4/security/contract"
    bun "github.com/uptrace/bun"
)

const (
    secondFactorReplayGuardSuffix = ":2fa"

    secondFactorBudgetLimiterName = "second_factor_budget"

    secondFactorBudgetAllowance = 5
    secondFactorBudgetWindow    = 15 * time.Minute
)

func (instance *Module) registerTwoFactorStoreService(registrar melodyapplicationcontract.ServiceRegistrar) {
    if false == instance.catalogueWired {
        return
    }

    pendingLifetime := instance.twoFactorPendingLifetime()

    registrar.RegisterService(
        twofactor.ServiceStore,
        func(resolver melodycontainercontract.Resolver) (*twofactor.Store, error) {
            /* resolved by name, so the store closes ahead of the pool it reads through */
            database, resolveErr := melodycontainer.FromResolver[*bun.DB](resolver.Runtime().Context(), resolver, serviceDatabase)
            if nil != resolveErr {
                return nil, resolveErr
            }

            if _, schemaErr := melodycontainer.FromResolver[*persistence.CatalogSchema](resolver.Runtime().Context(), resolver, persistence.ServiceCatalogSchema); nil != schemaErr {
                return nil, schemaErr
            }

            return twofactor.NewStore(database, twofactor.StoreConfig{
                Clock:                     melodyclock.ClockMustFromResolver(resolver.Runtime().Context(), resolver),
                PendingEnrollmentLifetime: pendingLifetime,
                ChangeRecord:              recordTwoFactorChange,
            }), nil
        },
        melodycontainer.RegisterOptions{},
    )
}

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

func (instance *Module) buildSecondFactorReplayGuard(clockInstance melodyclockcontract.Clock) melodysecuritycontract.NonceGuard {
    if false == instance.redisConfigured() {
        return melodysecurity.NewMemoryNonceGuard(melodysecurity.MemoryNonceGuardConfig{Clock: clockInstance})
    }

    return &runtimeResolvedNonceGuard{serviceName: serviceSecondFactorReplayGuard}
}

func (instance *Module) buildLoginAuthentication(
    clockInstance melodyclockcontract.Clock,
    replayGuard melodysecuritycontract.NonceGuard,
) *security.LoginAuthentication {
    password := instance.withAccountSignInBudget(security.NewPasswordAuthenticator(checkLoginPassword), clockInstance, accountSignInBudgetConfig())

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

func (instance *Module) buildSecondFactorBudgetLimiter(clockInstance melodyclockcontract.Clock) melodyhttpcontract.RateLimiter {
    if true == instance.redisConfigured() {
        return &runtimeResolvedRateLimiter{serviceName: serviceSecondFactorBudgetLimiter}
    }

    return melodyhttpmiddleware.NewSlidingWindowLimiter(secondFactorBudgetLimiterName, secondFactorBudgetAllowance, secondFactorBudgetWindow, melodyhttpmiddleware.LimiterConfig{
        MaxKeys:   melodybound.Of(inProcessWriteThrottleMaxAddresses),
        FullTable: melodyhttpmiddleware.LimiterFullTableKeepSpent,
        Clock:     clockInstance,
    })
}

func checkLoginPassword(runtimeInstance melodycontainercontract.Runtime, username string, password string) (*entity.User, bool, error) {
    return service.MustGetUserService(runtimeInstance.Context(), runtimeInstance.Scope()).AuthenticateByUsernameAndPassword(runtimeInstance, username, password)
}

func checkEnrollmentPassword(runtimeInstance melodycontainercontract.Runtime, userIdentifier string, password string) (bool, error) {
    return service.MustGetUserService(runtimeInstance.Context(), runtimeInstance.Scope()).PasswordMatchesById(runtimeInstance, userIdentifier, password)
}

/* the web doors act on the caller's own factor, so the account is the actor */
func recordTwoFactorChange(transactionRuntime melodycontainercontract.Runtime, userIdentifier string, change twofactor.Change) error {
    storage, resolveErr := melodyruntime.FromRuntime[*persistence.CatalogStorage](transactionRuntime, persistence.ServiceCatalogStorage)
    if nil != resolveErr {
        return resolveErr
    }

    return storage.RecordTwoFactorChange(transactionRuntime.Context(), userIdentifier, userIdentifier, string(change), twofactor.ChangeFactorEnrolled == change)
}
