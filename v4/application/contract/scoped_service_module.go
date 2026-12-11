package contract

import (
    containercontract "github.com/precision-soft/melody/v4/container/contract"
)

/* ScopedServiceModule is the hook for services whose lifetime is one scope: one http request, one message delivery, one cron tick. What it registers is built on the first resolution through a scope and closed with that scope. */
type ScopedServiceModule interface {
    Module

    RegisterScopedServices(registrar ScopedServiceRegistrar)
}

/* ScopedServiceRegistrar is the scoped registrar a module registers its scoped services through. */
type ScopedServiceRegistrar interface {
    containercontract.ScopedRegistrar

    RegisterScopedService(
        serviceName string,
        provider any,
        options containercontract.RegisterOptions,
    )

    /* Environment is the kernel environment the loaded configuration names, as ServiceRegistrar.Environment answers it, so a scoped module refuses at registration what that environment forbids. */
    Environment() string
}
