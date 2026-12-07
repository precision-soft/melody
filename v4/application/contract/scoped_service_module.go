package contract

import (
    containercontract "github.com/precision-soft/melody/v4/container/contract"
)

/* ScopedServiceModule is the hook for services whose lifetime is one scope: one http request, one message delivery, one cron tick. What it registers is built on the first resolution through a scope and closed with that scope. */
type ScopedServiceModule interface {
    Module

    RegisterScopedServices(registrar ScopedServiceRegistrar)
}

/* ScopedServiceRegistrar is also a container scoped registrar, so a module can register through container.MustRegisterScopedType and the generated wiring as well as by name. It does not embed containercontract.Registrar, nor ServiceRegistrar the scoped one, so calling the other lifetime's registration door is a compile error; the two share Environment alone. */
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
