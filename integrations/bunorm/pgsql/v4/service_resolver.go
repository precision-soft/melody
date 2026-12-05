package pgsql

import (
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    melodylock "github.com/precision-soft/melody/v4/lock"
    lockcontract "github.com/precision-soft/melody/v4/lock/contract"
    "github.com/uptrace/bun"
)

type serviceRegistrar interface {
    RegisterService(serviceName string, provider any, options containercontract.RegisterOptions)
}

/* registerLockerService publishes the PostgreSQL advisory-lock Locker under the framework's own locker service name, the one lock.LockerMustFromResolver reads, so the backend is a matter of configuration. It is built with config when it is first resolved; the configuration is resolved here, so a ReleaseTimeout outside its rule panics at the wiring, naming the field, not at the first lock. A process wiring two backends registers the second under a name of its own. */
func registerLockerService(registrar serviceRegistrar, database *bun.DB, databaseFactory func(runtimeInstance containercontract.Runtime) (*bun.DB, error), config LockerConfig) {
    releaseTimeout := mustResolveLockerReleaseTimeout(config)

    registrar.RegisterService(
        melodylock.ServiceLocker,
        func(resolver containercontract.Resolver) (lockcontract.Locker, error) {
            if nil != databaseFactory {
                return newLockerFromFactory(databaseFactory, releaseTimeout), nil
            }

            return newLocker(database, releaseTimeout), nil
        },
        containercontract.RegisterOptions{},
    )
}
