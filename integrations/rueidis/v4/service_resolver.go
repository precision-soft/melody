package rueidis

import (
    "context"
    "errors"

    melodyclock "github.com/precision-soft/melody/v4/clock"
    clockcontract "github.com/precision-soft/melody/v4/clock/contract"
    "github.com/precision-soft/melody/v4/container"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/container/runtime"
    "github.com/precision-soft/melody/v4/exception"
    melodylock "github.com/precision-soft/melody/v4/lock"
    lockcontract "github.com/precision-soft/melody/v4/lock/contract"
    "github.com/precision-soft/melody/v4/logging"
    loggingcontract "github.com/precision-soft/melody/v4/logging/contract"
    securitycontract "github.com/precision-soft/melody/v4/security/contract"
    "github.com/precision-soft/melody/v4/session"
    sessioncontract "github.com/precision-soft/melody/v4/session/contract"
    "github.com/redis/rueidis"
)

const (
    ServiceConnection = "service.rueidis.connection"
    ServiceTokenStore = "service.rueidis.token_store"
)

type serviceRegistrar interface {
    RegisterService(serviceName string, provider any, options containercontract.RegisterOptions)
}

func registerConnectionService(
    registrar serviceRegistrar,
    connection func(resolver containercontract.Resolver) (*Connection, error),
    options containercontract.RegisterOptions,
) {
    registrar.RegisterService(ServiceConnection, connection, options)
}

func resolveConnection(resolver containercontract.Resolver) (*Connection, error) {
    return container.FromResolver[*Connection](resolver.Runtime().Context(), resolver, ServiceConnection)
}

/* ConnectionMustFromRuntime answers the connection service resolved through the runtime's scope. */
func ConnectionMustFromRuntime(runtimeInstance containercontract.Runtime) *Connection {
    return runtime.MustFromRuntime[*Connection](runtimeInstance, ServiceConnection)
}

func ConnectionMustFromResolver(ctx context.Context, resolver containercontract.Resolver) *Connection {
    return container.MustFromResolver[*Connection](ctx, resolver, ServiceConnection)
}

/* ClientMustFromRuntime answers the connection service's client, dialling a lazy connection under the runtime's context; a failed dial panics with its error. */
func ClientMustFromRuntime(runtimeInstance containercontract.Runtime) rueidis.Client {
    return mustClient(runtime.MustFromRuntime[*Connection](runtimeInstance, ServiceConnection), runtimeInstance)
}

/* ClientMustFromResolver answers the client as ClientMustFromRuntime does, a lazy connection dialled under ctx. */
func ClientMustFromResolver(ctx context.Context, resolver containercontract.Resolver) rueidis.Client {
    return mustClient(container.MustFromResolver[*Connection](ctx, resolver, ServiceConnection), runtime.WithContext(resolver.Runtime(), ctx))
}

func mustClient(connection *Connection, runtimeInstance containercontract.Runtime) rueidis.Client {
    client, clientErr := connection.ClientWithRuntime(runtimeInstance)
    if nil != clientErr {
        exception.Panic(exception.FromError(clientErr))
    }

    return client
}

/* the configuration is resolved here so a refused one fails the boot, not the first resolve */
func registerLockerService(registrar serviceRegistrar, config LockerConfig) {
    callTimeout, keyPrefix := resolveLockerConfig(config)

    registrar.RegisterService(
        melodylock.ServiceLocker,
        func(resolver containercontract.Resolver) (lockcontract.Locker, error) {
            connection, connectionErr := resolveConnection(resolver)
            if nil != connectionErr {
                return nil, connectionErr
            }

            return newLockerFromResolved(connection, callTimeout, keyPrefix), nil
        },
        container.RegisterOptions{},
    )
}

/* the configuration is resolved here so a refused one fails the boot, not the first resolve */
func registerTokenStoreService(registrar serviceRegistrar, config TokenStoreConfig) {
    resolved, resolveErr := resolveTokenStoreConfig(config)
    if nil != resolveErr {
        exception.Panic(exception.FromError(resolveErr))
    }

    registrar.RegisterService(
        ServiceTokenStore,
        func(resolver containercontract.Resolver) (securitycontract.RevocableTokenStore, error) {
            connection, connectionErr := resolveConnection(resolver)
            if nil != connectionErr {
                return nil, connectionErr
            }

            storeConfig := resolved
            if nil == storeConfig.clock {
                clockInstance, clockErr := container.FromResolver[clockcontract.Clock](resolver.Runtime().Context(), resolver, melodyclock.ServiceClock)
                if nil != clockErr && false == errors.Is(clockErr, container.ErrServiceNotRegistered) {
                    return nil, clockErr
                }

                if nil == clockErr {
                    storeConfig.clock = clockInstance
                }
            }

            return newTokenStoreFromResolved(connection, storeConfig), nil
        },
        container.RegisterOptions{},
    )
}

/* the configuration is resolved here so a refused one fails the boot, not the first resolve */
func registerSessionStorageService(registrar serviceRegistrar, config SessionStorageConfig) {
    resolved, resolveErr := resolveSessionStorageConfig(config)
    if nil != resolveErr {
        exception.Panic(exception.FromError(resolveErr))
    }

    registrar.RegisterService(
        session.ServiceSessionStorage,
        func(resolver containercontract.Resolver) (sessioncontract.Storage, error) {
            connection, connectionErr := resolveConnection(resolver)
            if nil != connectionErr {
                return nil, connectionErr
            }

            storageConfig := resolved
            if nil == storageConfig.logger {
                logger, loggerErr := container.FromResolver[loggingcontract.Logger](resolver.Runtime().Context(), resolver, logging.ServiceLogger)
                if nil != loggerErr && false == errors.Is(loggerErr, container.ErrServiceNotRegistered) {
                    return nil, loggerErr
                }

                if nil == loggerErr {
                    storageConfig.logger = logger
                }
            }

            warnOfUnboundedSessionTtl(resolver, storageConfig.logger, storageConfig.maxSessions)

            return newSessionStorageFromResolved(connection, storageConfig), nil
        },
        container.RegisterOptions{},
    )
}

func TokenStoreMustFromResolver(ctx context.Context, resolver containercontract.Resolver) securitycontract.RevocableTokenStore {
    return container.MustFromResolver[securitycontract.RevocableTokenStore](ctx, resolver, ServiceTokenStore)
}

func GenerationRevocableTokenStoreMustFromResolver(ctx context.Context, resolver containercontract.Resolver) securitycontract.GenerationRevocableTokenStore {
    return container.MustFromResolver[securitycontract.GenerationRevocableTokenStore](ctx, resolver, ServiceTokenStore)
}
