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

/* registerConnectionService registers the factory of the Connection that owns the client, so the container's ordered teardown, which closes what answers CloseWithContext and was resolved at least once, closes the client. Every client-backed provider in this package resolves the connection, so the teardown closes the connection after them. */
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

/* ConnectionMustFromRuntime answers the connection service resolved through the runtime's scope, which the package's constructors taking a *Connection are handed. */
func ConnectionMustFromRuntime(runtimeInstance containercontract.Runtime) *Connection {
    return runtime.MustFromRuntime[*Connection](runtimeInstance, ServiceConnection)
}

func ConnectionMustFromResolver(ctx context.Context, resolver containercontract.Resolver) *Connection {
    return container.MustFromResolver[*Connection](ctx, resolver, ServiceConnection)
}

/* ClientMustFromRuntime answers the client of the connection service resolved through the runtime's scope, dialling a lazy connection under the runtime's context; the connection keeps its lifecycle, and a failed dial panics with its error. */
func ClientMustFromRuntime(runtimeInstance containercontract.Runtime) rueidis.Client {
    return mustClient(runtime.MustFromRuntime[*Connection](runtimeInstance, ServiceConnection), runtimeInstance)
}

/* ClientMustFromResolver answers the client as ClientMustFromRuntime does, a lazy connection dialled under ctx over the resolver's runtime. */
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

/* registerLockerService resolves the configuration at the call, so a configuration outside its rule fails the boot rather than the first resolve; the locker is built over the resolved connection. */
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

/* registerTokenStoreService resolves the configuration at the call, so a limit outside its rule fails the boot rather than the first resolve; the container's clock reaches a store whose config names none. */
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

/* the configuration is resolved here so a refused one fails the boot, not the first resolve; the container's logger reaches a storage whose config names none */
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

            warnOfUnboundedSessionTtl(resolver, storageConfig.logger)

            return newSessionStorageFromResolved(connection, storageConfig), nil
        },
        container.RegisterOptions{},
    )
}

func TokenStoreMustFromResolver(ctx context.Context, resolver containercontract.Resolver) securitycontract.RevocableTokenStore {
    return container.MustFromResolver[securitycontract.RevocableTokenStore](ctx, resolver, ServiceTokenStore)
}

func EpochRevocableTokenStoreMustFromResolver(ctx context.Context, resolver containercontract.Resolver) securitycontract.EpochRevocableTokenStore {
    return container.MustFromResolver[securitycontract.EpochRevocableTokenStore](ctx, resolver, ServiceTokenStore)
}
