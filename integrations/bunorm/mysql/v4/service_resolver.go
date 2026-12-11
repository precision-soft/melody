package mysql

import (
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    melodylock "github.com/precision-soft/melody/v4/lock"
    lockcontract "github.com/precision-soft/melody/v4/lock/contract"
    "github.com/uptrace/bun"
)

type serviceRegistrar interface {
    RegisterService(serviceName string, provider any, options containercontract.RegisterOptions)
}

/* registerLockerService publishes the MySQL Locker under the framework's own locker service name, built with config when it is first resolved; the configuration is resolved here, so a ReleaseTimeout outside its rule panics at the wiring, naming the field, not at the first lock. */
func registerLockerService(registrar serviceRegistrar, database *bun.DB, databaseFactory func(runtimeInstance containercontract.Runtime) (*bun.DB, error), config LockerConfig) {
    releaseTimeout := mustResolveLockerReleaseTimeout(config)

    registrar.RegisterService(
        melodylock.ServiceLocker,
        func(resolver containercontract.Resolver) (lockcontract.Locker, error) {
            if nil != databaseFactory {
                return newLockerFromFactory(databaseFactory, releaseTimeout, config.Namespace), nil
            }

            return newLocker(database, releaseTimeout, config.Namespace), nil
        },
        containercontract.RegisterOptions{},
    )
}
