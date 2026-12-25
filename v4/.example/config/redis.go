package config

import (
    "time"

    melodyrueidis "github.com/precision-soft/melody/integrations/rueidis/v4"
    melodyrueidiscache "github.com/precision-soft/melody/integrations/rueidis/v4/cache"
    examplecache "github.com/precision-soft/melody/v4/.example/cache"
    examplesecurity "github.com/precision-soft/melody/v4/.example/security"
    melodyapplicationcontract "github.com/precision-soft/melody/v4/application/contract"
    "github.com/precision-soft/melody/v4/bound"
    melodycontainer "github.com/precision-soft/melody/v4/container"
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
    melodyruntime "github.com/precision-soft/melody/v4/container/runtime"
    melodyhttpcontract "github.com/precision-soft/melody/v4/http/contract"
    melodysecuritycontract "github.com/precision-soft/melody/v4/security/contract"
)

const (
    catalogWriteAllowance = 30

    catalogWriteWindow = time.Minute

    catalogWriteLimiterName = "catalog_write"

    inProcessWriteThrottleMaxAddresses = 10000
)

/* redisTokenStoreKeyPrefix is the token store's default, written out because the token namespace reads the same keys */
func redisTokenStoreKeyPrefix(namespace string) string {
    return namespace + ":token"
}

/* gob decodes an older payload into a newer struct with the new field at zero, silently, so a build reads only under its own layout's token */
func cacheKeyPrefix(namespace string) string {
    return namespace + ":cache:" + examplecache.LayoutToken() + ":"
}

func (instance *Module) buildRedis() {
    address := instance.parameterValue(parameterRedisAddress)
    if "" == address {
        return
    }

    instance.redisProvider = melodyrueidis.NewProvider(instance.namespace(), melodyrueidis.ProviderConfig{
        Retry: melodyrueidis.RetryConfig{
            MaxAttempts: bound.Of(10),
            Backoff:     bound.Backoff{Initial: bound.Of(time.Second), Max: bound.Of(5 * time.Second)},
        },
    })
    instance.redisParameters = melodyrueidis.ConnectionParameters{
        Address:  address,
        User:     instance.parameterValue(parameterRedisUser),
        Password: instance.parameterValue(parameterRedisPassword),
    }
}

func (instance *Module) redisConfigured() bool {
    return nil != instance.redisProvider
}

func redisConnectionFromResolver(resolver melodycontainercontract.Resolver) (*melodyrueidis.Connection, error) {
    return melodycontainer.FromResolver[*melodyrueidis.Connection](resolver.Runtime().Context(), resolver, melodyrueidis.ServiceConnection)
}

type redisInfrastructure struct {
    namespace      string
    provider       *melodyrueidis.Provider
    parameters     melodyrueidis.ConnectionParameters
    sessionStorage *melodyrueidis.SessionStorageConfig
}

func newRedisInfrastructure(
    namespace string,
    provider *melodyrueidis.Provider,
    parameters melodyrueidis.ConnectionParameters,
    sessionStorage *melodyrueidis.SessionStorageConfig,
) *redisInfrastructure {
    return &redisInfrastructure{
        namespace:      namespace,
        provider:       provider,
        parameters:     parameters,
        sessionStorage: sessionStorage,
    }
}

func (instance *redisInfrastructure) openConnection(resolver melodycontainercontract.Resolver) (*melodyrueidis.Connection, error) {
    return instance.provider.Open(resolver.Runtime(), instance.parameters)
}

func (instance *redisInfrastructure) Modules() []melodyapplicationcontract.Module {
    return []melodyapplicationcontract.Module{
        melodyrueidis.NewModule(melodyrueidis.ModuleConfig{
            Connection:            instance.openConnection,
            ConnectionBuiltAtBoot: true, ConnectionBootFailure: melodycontainer.BootFailureFailsBoot,
            Locker:     &melodyrueidis.LockerConfig{},
            TokenStore: &melodyrueidis.TokenStoreConfig{KeyPrefix: redisTokenStoreKeyPrefix(instance.namespace)},
            Session:    instance.sessionStorage,
        }),
        melodyrueidiscache.NewModule(melodyrueidiscache.ModuleConfig{
            Backend: melodyrueidiscache.BackendConfig{
                KeyPrefix: cacheKeyPrefix(instance.namespace),
                /* the default, written out: this budget is what keeps a store that stops answering from holding a request-path read */
                CallTimeout: bound.Of(time.Second),
            },
        }),
    }
}

var _ melodyapplicationcontract.ModuleProvider = (*redisInfrastructure)(nil)

type runtimeResolvedRateLimiter struct {
    serviceName string
}

func (instance *runtimeResolvedRateLimiter) Allow(runtimeInstance melodycontainercontract.Runtime, key string, options melodyhttpcontract.AllowOptions) (melodyhttpcontract.RateLimitDecision, error) {
    limiter, resolveErr := melodyruntime.FromRuntime[melodyhttpcontract.RateLimiter](runtimeInstance, instance.serviceName)
    if nil != resolveErr {
        return melodyhttpcontract.RateLimitDecision{}, resolveErr
    }

    return limiter.Allow(runtimeInstance, key, options)
}

func (instance *runtimeResolvedRateLimiter) Reset(runtimeInstance melodycontainercontract.Runtime, key string) error {
    limiter, resolveErr := melodyruntime.FromRuntime[melodyhttpcontract.RateLimiter](runtimeInstance, instance.serviceName)
    if nil != resolveErr {
        return resolveErr
    }

    return limiter.Reset(runtimeInstance, key)
}

func (instance *runtimeResolvedRateLimiter) Refund(runtimeInstance melodycontainercontract.Runtime, key string, units int, options melodyhttpcontract.RefundOptions) error {
    limiter, resolveErr := melodyruntime.FromRuntime[melodyhttpcontract.RateLimiter](runtimeInstance, instance.serviceName)
    if nil != resolveErr {
        return resolveErr
    }

    return limiter.Refund(runtimeInstance, key, units, options)
}

var _ melodyhttpcontract.RateLimiter = (*runtimeResolvedRateLimiter)(nil)

type runtimeResolvedNonceGuard struct {
    serviceName string
}

func (instance *runtimeResolvedNonceGuard) Remember(runtimeInstance melodycontainercontract.Runtime, nonce string, ttl bound.Duration) (bool, error) {
    guard, resolveErr := melodyruntime.FromRuntime[melodysecuritycontract.NonceGuard](runtimeInstance, instance.serviceName)
    if nil != resolveErr {
        return false, resolveErr
    }

    return guard.Remember(runtimeInstance, nonce, ttl)
}

var _ melodysecuritycontract.NonceGuard = (*runtimeResolvedNonceGuard)(nil)

const (
    serviceCatalogWriteLimiter        = "service.example.redis.catalog_write_limiter"
    serviceSecondFactorBudgetLimiter  = "service.example.redis.second_factor_budget_limiter"
    serviceAccountSignInBudgetLimiter = "service.example.redis.account_sign_in_budget_limiter"
    serviceSecondFactorReplayGuard    = "service.example.redis.second_factor_replay_guard"
    serviceInternalNonceGuard         = "service.example.redis.internal_nonce_guard"
)

func (instance *Module) registerRedisServices(registrar melodyapplicationcontract.ServiceRegistrar) {
    if false == instance.redisConfigured() {
        return
    }

    registrar.RegisterService(
        examplesecurity.ServiceTokenNamespace,
        func(resolver melodycontainercontract.Resolver) (*examplesecurity.TokenNamespace, error) {
            connection, connectionErr := redisConnectionFromResolver(resolver)
            if nil != connectionErr {
                return nil, connectionErr
            }

            return examplesecurity.NewTokenNamespace(connection, redisTokenStoreKeyPrefix(connection.Namespace())), nil
        },
        melodycontainer.RegisterOptions{},
    )

    for _, limiter := range []struct {
        serviceName string
        name        string
        allowance   int
        window      time.Duration
    }{
        {serviceCatalogWriteLimiter, catalogWriteLimiterName, catalogWriteAllowance, catalogWriteWindow},
        {serviceSecondFactorBudgetLimiter, secondFactorBudgetLimiterName, secondFactorBudgetAllowance, secondFactorBudgetWindow},
        {serviceAccountSignInBudgetLimiter, accountSignInBudgetLimiterName, accountSignInBudgetAllowance, accountSignInBudgetWindow},
    } {
        registrar.RegisterService(
            limiter.serviceName,
            func(resolver melodycontainercontract.Resolver) (melodyhttpcontract.RateLimiter, error) {
                connection, connectionErr := redisConnectionFromResolver(resolver)
                if nil != connectionErr {
                    return nil, connectionErr
                }

                return melodyrueidis.NewRateLimiter(connection, limiter.name, limiter.allowance, limiter.window, melodyrueidis.RateLimiterConfig{}), nil
            },
            melodycontainer.RegisterOptions{TypeRegistrationDisabled: true},
        )
    }

    for _, guard := range []struct {
        serviceName string
        keySuffix   string
    }{
        {serviceSecondFactorReplayGuard, secondFactorReplayGuardSuffix},
        {serviceInternalNonceGuard, ""},
    } {
        registrar.RegisterService(
            guard.serviceName,
            func(resolver melodycontainercontract.Resolver) (melodysecuritycontract.NonceGuard, error) {
                connection, connectionErr := redisConnectionFromResolver(resolver)
                if nil != connectionErr {
                    return nil, connectionErr
                }

                keyPrefix := ""
                if "" != guard.keySuffix {
                    keyPrefix = connection.Namespace() + guard.keySuffix
                }

                return melodyrueidis.NewNonceGuard(connection, melodyrueidis.NonceGuardConfig{KeyPrefix: keyPrefix}), nil
            },
            melodycontainer.RegisterOptions{TypeRegistrationDisabled: true},
        )
    }
}
