package contract

import (
    "context"
    "reflect"
)

/* RegisterOptions is what a registration declares beyond its name and provider; see .documentation/package/CONTAINER.md. */
type RegisterOptions struct {
    /* BuiltAtBoot has the application build the service inside Boot, in registration order; see .documentation/package/CONTAINER.md. */
    BuiltAtBoot bool
    /* BootFailure is read only with BuiltAtBoot. */
    BootFailure BootFailureMode
    /* TypeRegistrationDisabled keeps the service off the by-type index, so it is resolved by name alone. */
    TypeRegistrationDisabled bool
    /* TypeRegistrationRelaxed admits a second registration under the same type instead of refusing it; by-type resolution then refuses every one of them as ambiguous, while a collection gathers them all. It is read only while the type is registered. */
    TypeRegistrationRelaxed bool
    /* CollectionPriority orders this registration inside AllImplementing collections: a higher priority is collected earlier. Registrations sharing a priority keep the stable type-and-name order. Only a type-registered service can be collected. */
    CollectionPriority int
    /* ReplacesContainerService admits a scoped registration whose name or type the container already claims. */
    ReplacesContainerService bool
    /* TeardownDependencyNames are the container services this registration is closed before, for teardown order alone. */
    TeardownDependencyNames []string
    /* TeardownDependencyTypes are the same declaration keyed by type, written reflect.TypeFor[T](). */
    TeardownDependencyTypes []reflect.Type
    /* OptionalTeardownDependencyNames declare an optional collaborator: the edge orders the teardown when the name is registered and is dropped without a refusal when it is not. Every other rule of TeardownDependencyNames holds. */
    OptionalTeardownDependencyNames []string
    /* OptionalTeardownDependencyTypes are OptionalTeardownDependencyNames keyed by type; every other rule of TeardownDependencyTypes holds. */
    OptionalTeardownDependencyTypes []reflect.Type
    /* TeardownReflectionDisabled keeps the teardown's walk out of this service's memory. */
    TeardownReflectionDisabled bool
    /* Closer closes the service in place of the CloseWithContext door its value carries, and admits a value whose type carries Close alone; the zero Closer is none. A scoped registration refuses one. */
    Closer Closer
    /* LeftOpenByScope declares that a scoped registration answers a value somebody else closes: no scope closes it for this registration, and a type carrying Close alone, or its door on the pointer alone, is admitted. Another registration that answers the same value without the declaration still closes it. A container registration refuses it. */
    LeftOpenByScope bool
}

/* BootFailureMode says what a service built at boot that cannot be built does to the boot. */
type BootFailureMode uint8

const (
    /* BootFailureWarns is the zero value: the boot goes on and the first resolution builds the service again. */
    BootFailureWarns BootFailureMode = iota
    /* BootFailureFailsBoot has the failure fail the boot, naming the service. */
    BootFailureFailsBoot
)

func (instance BootFailureMode) String() string {
    switch instance {
    case BootFailureWarns:
        return "warns"
    case BootFailureFailsBoot:
        return "failsBoot"
    default:
        return "unknown"
    }
}

/* BuiltAtBootRegistration is one registration the application builds at boot, with the mode it declared. */
type BuiltAtBootRegistration struct {
    ServiceName string
    BootFailure BootFailureMode
}

/* Closer is the door a registration closes its value through, built with container.NewCloser; see .documentation/package/CONTAINER.md. */
type Closer struct {
    ValueType reflect.Type
    Close     func(closeContext context.Context, value any) error
}

type Registrar interface {
    Register(serviceName string, provider any, options RegisterOptions) error

    MustRegister(serviceName string, provider any, options RegisterOptions)

    /* ReservePhaseService reserves a name a phase installs into its scopes of kind; see .documentation/package/CONTAINER.md. */
    ReservePhaseService(serviceName string, kind Kind) error

    /* ReservePhaseServiceType binds a type to a reserved name, so a resolution of that type, a pointer for a struct, nothing registered answering it, is judged against the name's phase as a resolution of the name is. The name is reserved first, and a type is bound to one name. */
    ReservePhaseServiceType(serviceName string, serviceType reflect.Type) error
}
