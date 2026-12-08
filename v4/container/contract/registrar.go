package contract

import (
    "context"
    "reflect"
)

/* RegisterOptions is what a registration declares beyond its name and provider. The zero value is the default: the service is registered under its name and, strictly, under the type its provider declares, collected at priority zero, substituting nothing, walked by the teardown, and closed through the CloseWithContext door its value carries. */
type RegisterOptions struct {
    /* BuiltAtBoot has the application build the service inside Boot, under the boot runtime, after every registration is in, in registration order; BootFailure says what a provider that fails does to the boot. A scoped registration refuses it, and a scoped service replacing it fails the boot. The application reads it from the framework's container; a container of another implementation builds nothing at boot. */
    BuiltAtBoot bool
    /* BootFailure is read only with BuiltAtBoot. The zero value, BootFailureWarns, keeps the boot going on the boot warning application.service.builtAtBootFailed, and the first resolution builds the service again under its own runtime; a cli process builds such a service at its first use, not at boot. BootFailureFailsBoot fails the boot, in every process. A refusal of the container's wiring fails the boot whatever the mode. A service that warns heals only where something resolves it, so one built for its effect alone sits on the resolution path of what uses that effect, and its provider is safe to run more than once. A mode without BuiltAtBoot and a mode that is none of the two are refused at the registration. */
    BootFailure BootFailureMode
    /* TypeRegistrationDisabled keeps the service off the by-type index, so it is resolved by name alone. */
    TypeRegistrationDisabled bool
    /* TypeRegistrationRelaxed admits a second registration under the same type instead of refusing it; by-type resolution then refuses every one of them as ambiguous, while a collection gathers them all. It is read only while the type is registered. */
    TypeRegistrationRelaxed bool
    /* CollectionPriority orders this registration inside AllImplementing collections: a higher priority is collected earlier. Registrations sharing a priority keep the stable type-and-name order. Only a type-registered service can be collected. */
    CollectionPriority int
    /* ReplacesContainerService admits a scoped registration whose name or type the container already claims: the scoped one answers inside a scope and the container's outside. Without it the collision is refused. Only the scoped registration paths read it. The waiver is remembered, so a later container registration of the same name is admitted, and it covers the registered type too unless TypeRegistrationDisabled is set. It admits substitution, not decoration: a scoped provider resolving the name it replaces is reported as a circular dependency. Registered on a scope that already resolved the container's service, it answers from then on; what the scope handed out before stays the container's. */
    ReplacesContainerService bool
    /* TeardownDependencyNames are the container services this registration is closed before, for teardown order alone, for a provider that captures a pre-built collaborator instead of resolving it; resolving is preferred wherever possible. It builds nothing and does not enter the cycle report; an edge to a service registered and never created is dropped. An empty name and the service's own name are refused, and a scoped registration refuses the list. A name may be written before its service is registered; a name nothing registered is refused with ErrTeardownDependencyWasNeverRegistered by VerifyDeclaredTeardownDependencies and at Close, and a scoped one with ErrTeardownDependencyIsScoped at the registration when the scoped service is already registered. Under ContainerConfig.TeardownSequential none of the three is refused. */
    TeardownDependencyNames []string
    /* TeardownDependencyTypes are the same declaration keyed by type, written reflect.TypeFor[T](); T and *T name the same node. A nil entry is refused. A type nothing is registered under is refused as a name is, with ErrTeardownDependencyWasNeverRegistered; a type more than one service is registered under with ErrTeardownDependencyTypeIsAmbiguous, at the registration that makes it so; a scoped-only type with ErrTeardownDependencyIsScoped, and a registration filing the type it declares against with ErrTeardownDependencyIsSelf. Under ContainerConfig.TeardownSequential such a type orders nothing and is not refused. */
    TeardownDependencyTypes []reflect.Type
    /* OptionalTeardownDependencyNames declare an optional collaborator: the edge orders the teardown when the name is registered and is dropped without a refusal when it is not. Every other rule of TeardownDependencyNames holds. */
    OptionalTeardownDependencyNames []string
    /* OptionalTeardownDependencyTypes are OptionalTeardownDependencyNames keyed by type; every other rule of TeardownDependencyTypes holds. */
    OptionalTeardownDependencyTypes []reflect.Type
    /* TeardownReflectionDisabled keeps the teardown's walk out of this service's memory, for a service whose own goroutines rewrite its pointer fields: its value is not walked where it is filed, and a walk that reaches it records the edge and does not enter it — from the registration on for every value of the concrete pointer type its provider declares, another registration's of that type included, from its filing for a provider declaring an interface — so what it holds is declared with TeardownDependencyNames instead. It also covers a value installed over the name; the scoped registration paths do not read it. */
    TeardownReflectionDisabled bool
    /* Closer closes the service in place of the CloseWithContext door its value carries, and admits a value whose type carries Close alone; the zero Closer is none. A scoped registration refuses one. */
    Closer Closer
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

/* Closer is the door a registration closes its value through, handed the teardown's remaining budget: the door for a value of a type the application does not own, whose own close cannot be bounded. ValueType is the type Close takes, which the provider's declared type must be assignable to. It is built with container.NewCloser; a Closer with only one of its two fields set is refused at registration. */
type Closer struct {
    ValueType reflect.Type
    Close     func(closeContext context.Context, value any) error
}

type Registrar interface {
    Register(serviceName string, provider any, options RegisterOptions) error

    MustRegister(serviceName string, provider any, options RegisterOptions)

    /* ReservePhaseService reserves a name a phase installs into its scopes, so a scope a runtime of another kind bound refuses it under ErrRuntimeKindRefused, and a scope of the reserved kind that installed nothing answers that the phase did not install it, instead of either answering it is not registered; Has stays false. A second kind widens the reservation, the same kind again changes nothing. A registration of the name wins over the reservation. */
    ReservePhaseService(serviceName string, kind Kind) error

    /* ReservePhaseServiceType binds a type to a reserved name, so a resolution of that type, a pointer for a struct, nothing registered answering it, is judged against the name's phase as a resolution of the name is. The name is reserved first, and a type is bound to one name. */
    ReservePhaseServiceType(serviceName string, serviceType reflect.Type) error
}
