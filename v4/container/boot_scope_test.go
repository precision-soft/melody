package container

import (
    "context"
    "errors"
    "reflect"
    "slices"
    "testing"

    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/exception"
)

type bootScopedProbe struct{}

type bootLateScopedProbe struct{}

type bootSingletonProbe struct{}

type bootDependentSingletonProbe struct {
    err error
}

func TestNewBootScope_RefusesAScopedServiceByNameAndByTypeAndAScopedRegistration(t *testing.T) {
    serviceContainer := NewContainer(ContainerConfig{})

    MustRegisterScoped[*bootScopedProbe](serviceContainer, "app.boot.scoped", func(resolver containercontract.Resolver) (*bootScopedProbe, error) {
        return &bootScopedProbe{}, nil
    }, RegisterOptions{})
    MustRegister[*bootSingletonProbe](serviceContainer, "app.boot.singleton", func(resolver containercontract.Resolver) (*bootSingletonProbe, error) {
        return &bootSingletonProbe{}, nil
    }, RegisterOptions{})

    bootScope := serviceContainer.NewBootScope()
    defer func() {
        _ = bootScope.CloseWithContext(context.Background())
    }()

    MustRegisterScopedType[*bootLateScopedProbe](serviceContainer, func(resolver containercontract.Resolver) (*bootLateScopedProbe, error) {
        return &bootLateScopedProbe{}, nil
    }, RegisterOptions{})
    MustRegister[*bootDependentSingletonProbe](serviceContainer, "app.boot.dependent", func(resolver containercontract.Resolver) (*bootDependentSingletonProbe, error) {
        _, scopedErr := resolver.Get(resolver.Runtime().Context(), "app.boot.scoped")

        return &bootDependentSingletonProbe{err: scopedErr}, nil
    }, RegisterOptions{})

    if containercontract.KindBoot != bootScope.(*scope).boundRuntimeKind() {
        t.Fatalf("expected the boot scope to serve kind boot")
    }

    if _, nameErr := bootScope.Get(context.Background(), "app.boot.scoped"); false == errors.Is(nameErr, ErrScopedServiceAtBoot) {
        t.Fatalf("expected a scoped name to be refused at boot, got %v", nameErr)
    }

    if _, typeErr := bootScope.GetByType(context.Background(), reflect.TypeOf((*bootLateScopedProbe)(nil))); false == errors.Is(typeErr, ErrScopedServiceAtBoot) {
        t.Fatalf("expected a scoped type registered after the boot scope opened to be refused, got %v", typeErr)
    }

    dependent := MustFromResolver[*bootDependentSingletonProbe](context.Background(), bootScope, "app.boot.dependent")
    if false == errors.Is(dependent.err, ErrScopedServiceAtBoot) {
        t.Fatalf("expected a container-owned provider built at boot to read the refusal, got %v", dependent.err)
    }

    if true == bootScope.Has("app.boot.scoped") {
        t.Fatalf("expected Has to answer false for a scoped name at boot")
    }

    if _, singletonErr := bootScope.Get(context.Background(), "app.boot.singleton"); nil != singletonErr {
        t.Fatalf("expected a container service to resolve through the boot scope, got %v", singletonErr)
    }

    registerErr := bootScope.RegisterScoped("app.boot.own", func(resolver containercontract.Resolver) (*bootScopedProbe, error) {
        return &bootScopedProbe{}, nil
    }, RegisterOptions{})
    if false == errors.Is(registerErr, ErrScopedServiceAtBoot) {
        t.Fatalf("expected a scoped registration on the boot scope to be refused, got %v", registerErr)
    }

    if _, missingErr := bootScope.Get(context.Background(), "app.boot.missing"); nil == missingErr || true == errors.Is(missingErr, ErrScopedServiceAtBoot) {
        t.Fatalf("expected a name nothing registered to answer not registered, got %v", missingErr)
    }
}

func TestReservePhaseService_AScopeOfAnotherKindRefusesTheNameNamingBothKinds(t *testing.T) {
    serviceContainer := NewContainer(ContainerConfig{})

    if reserveErr := serviceContainer.ReservePhaseService("app.phase.request", containercontract.KindRequest); nil != reserveErr {
        t.Fatalf("unexpected reserve error: %v", reserveErr)
    }

    bootScope := serviceContainer.NewBootScope()
    defer func() {
        _ = bootScope.CloseWithContext(context.Background())
    }()

    _, bootErr := bootScope.Get(context.Background(), "app.phase.request")
    if false == errors.Is(bootErr, containercontract.ErrRuntimeKindRefused) {
        t.Fatalf("expected the boot scope to refuse a request name, got %v", bootErr)
    }

    var refusal *exception.Error
    if false == errors.As(bootErr, &refusal) || "request" != refusal.Context()["required"] || "boot" != refusal.Context()["given"] {
        t.Fatalf("expected the refusal to name both kinds, got %v", bootErr)
    }

    if true == bootScope.Has("app.phase.request") {
        t.Fatalf("expected Has to stay false for a reserved name")
    }

    unboundScope := serviceContainer.NewScope()
    defer func() {
        _ = unboundScope.CloseWithContext(context.Background())
    }()

    for name, resolver := range map[string]containercontract.Resolver{
        "request scope":  boundScope(t, serviceContainer, containercontract.KindRequest),
        "unbound scope":  unboundScope,
        "container door": serviceContainer,
    } {
        if _, lookupErr := resolver.Get(context.Background(), "app.phase.request"); nil == lookupErr || true == errors.Is(lookupErr, containercontract.ErrRuntimeKindRefused) {
            t.Fatalf("expected the %s without the name installed to answer not registered, got %v", name, lookupErr)
        }
    }
}

func TestReservePhaseService_RefusesAnEmptyNameAndAKindThatIsNoPhase(t *testing.T) {
    serviceContainer := NewContainer(ContainerConfig{})

    if nil == serviceContainer.ReservePhaseService("", containercontract.KindRun) {
        t.Fatalf("expected an empty name to be refused")
    }

    for _, kind := range []containercontract.Kind{containercontract.KindUnspecified, containercontract.KindDetached} {
        if nil == serviceContainer.ReservePhaseService("app.phase", kind) {
            t.Fatalf("expected kind %s to be refused", kind)
        }
    }

    if reserveErr := serviceContainer.ReservePhaseService("app.phase", containercontract.KindRun); nil != reserveErr {
        t.Fatalf("unexpected reserve error: %v", reserveErr)
    }

    if reserveErr := serviceContainer.ReservePhaseService("app.phase", containercontract.KindRun); nil != reserveErr {
        t.Fatalf("expected the same reservation again to be admitted, got %v", reserveErr)
    }

}

func TestReservePhaseService_ASecondKindWidensTheReservation(t *testing.T) {
    serviceContainer := NewContainer(ContainerConfig{})

    for _, kind := range []containercontract.Kind{containercontract.KindRun, containercontract.KindRequest, containercontract.KindRun} {
        if reserveErr := serviceContainer.ReservePhaseService("app.phase.shared", kind); nil != reserveErr {
            t.Fatalf("%s: unexpected reserve error: %v", kind, reserveErr)
        }
    }

    for _, kind := range []containercontract.Kind{containercontract.KindRun, containercontract.KindRequest} {
        _, lookupErr := boundScope(t, serviceContainer, kind).Get(context.Background(), "app.phase.shared")

        var refusal *exception.Error
        if false == errors.Is(lookupErr, ErrPhaseServiceNotInstalled) || false == errors.Is(lookupErr, ErrServiceNotRegistered) || true == errors.Is(lookupErr, containercontract.ErrRuntimeKindRefused) || false == errors.As(lookupErr, &refusal) || kind.String() != refusal.Context()["kind"] {
            t.Fatalf("%s: expected the reserved phase without its value answered not installed, got %v", kind, lookupErr)
        }
    }

    bootScope := serviceContainer.NewBootScope()
    defer func() {
        _ = bootScope.CloseWithContext(context.Background())
    }()

    _, bootErr := bootScope.Get(context.Background(), "app.phase.shared")

    var refusal *exception.Error
    if false == errors.Is(bootErr, containercontract.ErrRuntimeKindRefused) || false == errors.As(bootErr, &refusal) || "run, request" != refusal.Context()["required"] {
        t.Fatalf("expected the boot scope refused naming both kinds in reservation order, got %v", bootErr)
    }

    if _, detachedErr := serviceContainer.Get(context.Background(), "app.phase.shared"); false == errors.Is(detachedErr, ErrServiceNotRegistered) || true == errors.Is(detachedErr, ErrPhaseServiceNotInstalled) {
        t.Fatalf("expected the container door to answer not registered, got %v", detachedErr)
    }
}

type bootReplacingProbe struct {
    scoped bool
}

type bootCollectedMember interface {
    BootMember() string
}

type bootContainerMember struct{}

func (instance *bootContainerMember) BootMember() string { return "container" }

type bootScopedMember struct{}

func (instance *bootScopedMember) BootMember() string { return "scoped" }

func TestNewBootScope_RefusesAScopedServiceThatReplacesAContainerOne(t *testing.T) {
    serviceContainer := NewContainer(ContainerConfig{})

    MustRegister[*bootReplacingProbe](serviceContainer, "app.boot.replaced", func(resolver containercontract.Resolver) (*bootReplacingProbe, error) {
        return &bootReplacingProbe{}, nil
    }, RegisterOptions{})
    MustRegisterScoped[*bootReplacingProbe](serviceContainer, "app.boot.replaced", func(resolver containercontract.Resolver) (*bootReplacingProbe, error) {
        return &bootReplacingProbe{scoped: true}, nil
    }, RegisterOptions{ReplacesContainerService: true})

    bootScope := serviceContainer.NewBootScope()
    defer func() {
        _ = bootScope.CloseWithContext(context.Background())
    }()

    if _, nameErr := bootScope.Get(context.Background(), "app.boot.replaced"); false == errors.Is(nameErr, ErrScopedServiceAtBoot) {
        t.Fatalf("expected a scoped service replacing a container one to be refused at boot by name, got %v", nameErr)
    }

    if _, typeErr := bootScope.GetByType(context.Background(), reflect.TypeOf((*bootReplacingProbe)(nil))); false == errors.Is(typeErr, ErrScopedServiceAtBoot) {
        t.Fatalf("expected it refused at boot by type, got %v", typeErr)
    }
}

func TestNewBootScope_RefusesACollectionWithAScopedMember(t *testing.T) {
    serviceContainer := NewContainer(ContainerConfig{})

    MustRegisterType[*bootContainerMember](serviceContainer, func(resolver containercontract.Resolver) (*bootContainerMember, error) {
        return &bootContainerMember{}, nil
    }, RegisterOptions{})
    MustRegisterScopedType[*bootScopedMember](serviceContainer, func(resolver containercontract.Resolver) (*bootScopedMember, error) {
        return &bootScopedMember{}, nil
    }, RegisterOptions{})

    bootScope := serviceContainer.NewBootScope()
    defer func() {
        _ = bootScope.CloseWithContext(context.Background())
    }()

    if _, collectErr := AllImplementing[bootCollectedMember](context.Background(), bootScope); false == errors.Is(collectErr, ErrScopedServiceAtBoot) {
        t.Fatalf("expected a collection with a scoped member refused at boot, got %v", collectErr)
    }

    requestScope := serviceContainer.NewScope()
    defer func() {
        _ = requestScope.CloseWithContext(context.Background())
    }()

    members, collectErr := AllImplementing[bootCollectedMember](context.Background(), requestScope)
    if nil != collectErr || 2 != len(members) {
        t.Fatalf("expected a scope to gather both members, got %d, %v", len(members), collectErr)
    }
}

type builtAtBootRecordProbe struct{}

type builtAtBootSecondRecordProbe struct{}

func TestBuiltAtBoot_IsRecordedInRegistrationOrderOnlyWhenTheRegistrationSucceedsAndAScopedDoorRefusesIt(t *testing.T) {
    serviceContainer := NewContainer(ContainerConfig{})
    lister := serviceContainer.(*container)

    MustRegister[*builtAtBootRecordProbe](serviceContainer, "app.built.b", func(resolver containercontract.Resolver) (*builtAtBootRecordProbe, error) {
        return &builtAtBootRecordProbe{}, nil
    }, RegisterOptions{BuiltAtBoot: true})
    MustRegister[*builtAtBootSecondRecordProbe](serviceContainer, "app.built.a", func(resolver containercontract.Resolver) (*builtAtBootSecondRecordProbe, error) {
        return &builtAtBootSecondRecordProbe{}, nil
    }, RegisterOptions{BuiltAtBoot: true, BootFailure: BootFailureFailsBoot})

    if duplicateErr := serviceContainer.Register("app.built.b", func(resolver containercontract.Resolver) (*builtAtBootRecordProbe, error) {
        return &builtAtBootRecordProbe{}, nil
    }, RegisterOptions{BuiltAtBoot: true}); nil == duplicateErr {
        t.Fatalf("expected a duplicate registration to be refused")
    }

    registrations := lister.BuiltAtBootRegistrations()
    expected := []containercontract.BuiltAtBootRegistration{
        {ServiceName: "app.built.b", BootFailure: BootFailureWarns},
        {ServiceName: "app.built.a", BootFailure: BootFailureFailsBoot},
    }
    if false == slices.Equal(expected, registrations) {
        t.Fatalf("expected the two accepted registrations with their modes in registration order, got %v", registrations)
    }

    registrations[0].ServiceName = "changed"
    if "app.built.b" != lister.BuiltAtBootRegistrations()[0].ServiceName {
        t.Fatalf("expected the registrations answered as a copy")
    }

    if scopedErr := serviceContainer.RegisterScoped("app.built.scoped", func(resolver containercontract.Resolver) (*builtAtBootRecordProbe, error) {
        return &builtAtBootRecordProbe{}, nil
    }, RegisterOptions{BuiltAtBoot: true}); false == errors.Is(scopedErr, ErrScopedServiceAtBoot) {
        t.Fatalf("expected the container's scoped door to refuse BuiltAtBoot, got %v", scopedErr)
    }

    liveScope := serviceContainer.NewScope()
    defer func() {
        _ = liveScope.CloseWithContext(context.Background())
    }()

    if scopedErr := liveScope.RegisterScoped("app.built.scope.own", func(resolver containercontract.Resolver) (*builtAtBootRecordProbe, error) {
        return &builtAtBootRecordProbe{}, nil
    }, RegisterOptions{BuiltAtBoot: true}); false == errors.Is(scopedErr, ErrScopedServiceAtBoot) {
        t.Fatalf("expected a scope's own door to refuse BuiltAtBoot, got %v", scopedErr)
    }
}

type phaseTypedValue struct{}

func (instance *phaseTypedValue) PhaseTyped() {}

type phaseTypedContract interface {
    PhaseTyped()
}

func TestReservePhaseServiceType_ABootScopeRefusesTheTypeAsItRefusesTheName(t *testing.T) {
    serviceContainer := NewContainer(ContainerConfig{})

    if reserveErr := serviceContainer.ReservePhaseService("app.phase.request", containercontract.KindRequest); nil != reserveErr {
        t.Fatalf("unexpected reserve error: %v", reserveErr)
    }

    concreteType := reflect.TypeOf(phaseTypedValue{})
    contractType := reflect.TypeOf((*phaseTypedContract)(nil)).Elem()
    for _, serviceType := range []reflect.Type{concreteType, contractType} {
        if bindErr := serviceContainer.ReservePhaseServiceType("app.phase.request", serviceType); nil != bindErr {
            t.Fatalf("unexpected bind error: %v", bindErr)
        }
    }

    bootScope := serviceContainer.NewBootScope()
    defer func() {
        _ = bootScope.CloseWithContext(context.Background())
    }()

    for _, serviceType := range []reflect.Type{concreteType, reflect.PointerTo(concreteType), contractType} {
        _, bootErr := bootScope.GetByType(context.Background(), serviceType)

        var refusal *exception.Error
        if false == errors.Is(bootErr, containercontract.ErrRuntimeKindRefused) || false == errors.As(bootErr, &refusal) || "app.phase.request" != refusal.Context()["serviceName"] {
            t.Fatalf("%s: expected the boot scope to refuse the type naming the reserved name, got %v", serviceType, bootErr)
        }
    }

    for name, resolver := range map[string]containercontract.Resolver{
        "request scope":  boundScope(t, serviceContainer, containercontract.KindRequest),
        "container door": serviceContainer,
    } {
        if _, lookupErr := resolver.GetByType(context.Background(), concreteType); nil == lookupErr || true == errors.Is(lookupErr, containercontract.ErrRuntimeKindRefused) {
            t.Fatalf("expected the %s without the value installed to answer not registered, got %v", name, lookupErr)
        }
    }

    if _, lookupErr := bootScope.GetByType(context.Background(), reflect.TypeOf(struct{ Other bool }{})); nil == lookupErr || true == errors.Is(lookupErr, containercontract.ErrRuntimeKindRefused) {
        t.Fatalf("expected an unbound type to answer not registered, got %v", lookupErr)
    }
}

func TestReservePhaseServiceType_RefusesANilTypeAnUnreservedNameAndASecondName(t *testing.T) {
    serviceContainer := NewContainer(ContainerConfig{})
    _ = serviceContainer.ReservePhaseService("app.phase.request", containercontract.KindRequest)
    _ = serviceContainer.ReservePhaseService("app.phase.run", containercontract.KindRun)

    if nil == serviceContainer.ReservePhaseServiceType("app.phase.request", nil) {
        t.Fatalf("expected a nil type refused")
    }

    if nil == serviceContainer.ReservePhaseServiceType("app.phase.unreserved", reflect.TypeOf(phaseTypedValue{})) {
        t.Fatalf("expected a type bound to an unreserved name refused")
    }

    if bindErr := serviceContainer.ReservePhaseServiceType("app.phase.request", reflect.TypeOf(phaseTypedValue{})); nil != bindErr {
        t.Fatalf("unexpected bind error: %v", bindErr)
    }

    if bindErr := serviceContainer.ReservePhaseServiceType("app.phase.request", reflect.TypeOf(&phaseTypedValue{})); nil != bindErr {
        t.Fatalf("expected the same type bound again to the same name admitted, got %v", bindErr)
    }

    var refusal *exception.Error
    if bindErr := serviceContainer.ReservePhaseServiceType("app.phase.run", reflect.TypeOf(phaseTypedValue{})); false == errors.As(bindErr, &refusal) || "app.phase.request" != refusal.Context()["boundName"] {
        t.Fatalf("expected a second name refused naming the first, got %v", bindErr)
    }
}

func TestReservePhaseServiceType_AnInstalledValueAndARegisteredNameWinOverTheReservation(t *testing.T) {
    serviceContainer := NewContainer(ContainerConfig{})
    _ = serviceContainer.ReservePhaseService("app.phase.request", containercontract.KindRequest)
    if bindErr := serviceContainer.ReservePhaseServiceType("app.phase.request", reflect.TypeOf(phaseTypedValue{})); nil != bindErr {
        t.Fatalf("unexpected bind error: %v", bindErr)
    }

    requestScope := boundScope(t, serviceContainer, containercontract.KindRequest)
    installed := &phaseTypedValue{}
    if overrideErr := requestScope.OverrideProtectedInstance("app.phase.request", installed, containercontract.OverrideOptions{}); nil != overrideErr {
        t.Fatalf("unexpected override error: %v", overrideErr)
    }

    if resolved, lookupErr := requestScope.GetByType(context.Background(), reflect.TypeOf(installed)); nil != lookupErr || installed != resolved {
        t.Fatalf("expected the installed value resolved by its type in its own phase, got %v %v", resolved, lookupErr)
    }

    registered := NewContainer(ContainerConfig{})
    _ = registered.ReservePhaseService("app.phase.registered", containercontract.KindRequest)
    if bindErr := registered.ReservePhaseServiceType("app.phase.registered", reflect.TypeOf(phaseTypedValue{})); nil != bindErr {
        t.Fatalf("unexpected bind error: %v", bindErr)
    }
    registered.MustRegister("app.phase.registered", func(resolver containercontract.Resolver) (string, error) {
        return "registered", nil
    }, containercontract.RegisterOptions{TypeRegistrationDisabled: true})

    runScope := boundScope(t, registered, containercontract.KindRun)
    if _, lookupErr := runScope.GetByType(context.Background(), reflect.TypeOf(phaseTypedValue{})); true == errors.Is(lookupErr, containercontract.ErrRuntimeKindRefused) {
        t.Fatalf("expected a registered name to win over its type's reservation, got %v", lookupErr)
    }
}

func TestOverrideProtectedInstance_APhaseInstallIsExposedUnderEveryTypeBoundToItsName(t *testing.T) {
    serviceContainer := NewContainer(ContainerConfig{})
    _ = serviceContainer.ReservePhaseService("app.phase.request", containercontract.KindRequest)

    contractType := reflect.TypeOf((*phaseTypedContract)(nil)).Elem()
    for _, serviceType := range []reflect.Type{reflect.TypeOf(phaseTypedValue{}), contractType} {
        if bindErr := serviceContainer.ReservePhaseServiceType("app.phase.request", serviceType); nil != bindErr {
            t.Fatalf("unexpected bind error: %v", bindErr)
        }
    }

    requestScope := boundScope(t, serviceContainer, containercontract.KindRequest)
    if _, lookupErr := requestScope.GetByType(context.Background(), contractType); false == errors.Is(lookupErr, ErrPhaseServiceNotInstalled) {
        t.Fatalf("expected the contract type answered not installed before the phase installs it, got %v", lookupErr)
    }

    installed := &phaseTypedValue{}
    if overrideErr := requestScope.OverrideProtectedInstance("app.phase.request", installed, containercontract.OverrideOptions{}); nil != overrideErr {
        t.Fatalf("unexpected override error: %v", overrideErr)
    }

    for _, serviceType := range []reflect.Type{reflect.TypeOf(installed), contractType} {
        if resolved, lookupErr := requestScope.GetByType(context.Background(), serviceType); nil != lookupErr || any(installed) != resolved {
            t.Fatalf("%s: expected the installed value, got %v %v", serviceType, resolved, lookupErr)
        }
    }

    if false == requestScope.HasType(contractType) {
        t.Fatalf("expected the contract type held once the phase installed it")
    }

    otherScope := boundScope(t, serviceContainer, containercontract.KindRequest)
    if overrideErr := otherScope.OverrideProtectedInstance("app.phase.request", struct{ Other bool }{}, containercontract.OverrideOptions{}); nil == overrideErr {
        t.Fatalf("expected a value the bound contract cannot hold refused")
    }
}

func TestOverrideProtectedInstance_AScopeOfAnotherKindHoldingTheValueResolvesItsBoundType(t *testing.T) {
    serviceContainer := NewContainer(ContainerConfig{})
    _ = serviceContainer.ReservePhaseService("app.phase.request", containercontract.KindRequest)
    if bindErr := serviceContainer.ReservePhaseServiceType("app.phase.request", reflect.TypeOf(phaseTypedValue{})); nil != bindErr {
        t.Fatalf("unexpected bind error: %v", bindErr)
    }

    runScope := boundScope(t, serviceContainer, containercontract.KindRun)
    installed := &phaseTypedValue{}
    if overrideErr := runScope.OverrideProtectedInstance("app.phase.request", installed, containercontract.OverrideOptions{}); nil != overrideErr {
        t.Fatalf("unexpected override error: %v", overrideErr)
    }

    if resolved, lookupErr := runScope.GetByType(context.Background(), reflect.TypeOf(installed)); nil != lookupErr || any(installed) != resolved {
        t.Fatalf("expected the held value to win over the reservation, got %v %v", resolved, lookupErr)
    }
}

func TestPhaseServiceType_ARegistrationUnderABoundTypeOfAnotherNameIsRefusedNamingBoth(t *testing.T) {
    contractType := reflect.TypeOf((*phaseTypedContract)(nil)).Elem()

    newReserved := func(t *testing.T) containercontract.Container {
        serviceContainer := NewContainer(ContainerConfig{})
        _ = serviceContainer.ReservePhaseService("app.phase.request", containercontract.KindRequest)
        if bindErr := serviceContainer.ReservePhaseServiceType("app.phase.request", contractType); nil != bindErr {
            t.Fatalf("unexpected bind error: %v", bindErr)
        }

        return serviceContainer
    }

    provider := func(resolver containercontract.Resolver) (phaseTypedContract, error) {
        return &phaseTypedValue{}, nil
    }

    assertRefused := func(t *testing.T, door string, registerErr error) {
        t.Helper()

        var refusal *exception.Error
        if false == errors.Is(registerErr, ErrPhaseServiceTypeReserved) || false == errors.As(registerErr, &refusal) || "app.own.contract" != refusal.Context()["serviceName"] || "app.phase.request" != refusal.Context()["reservedName"] {
            t.Fatalf("%s: expected the registration refused naming both names, got %v", door, registerErr)
        }
    }

    assertRefused(t, "Register", newReserved(t).Register("app.own.contract", provider, containercontract.RegisterOptions{}))
    assertRefused(t, "RegisterScoped", newReserved(t).RegisterScoped("app.own.contract", provider, containercontract.RegisterOptions{}))
    assertRefused(t, "scope RegisterScoped", boundScope(t, newReserved(t), containercontract.KindRequest).RegisterScoped("app.own.contract", provider, containercontract.RegisterOptions{}))

    if registerErr := newReserved(t).Register("app.own.contract", provider, containercontract.RegisterOptions{TypeRegistrationDisabled: true}); nil != registerErr {
        t.Fatalf("expected a registration that binds no type admitted, got %v", registerErr)
    }

    if registerErr := boundScope(t, newReserved(t), containercontract.KindRequest).RegisterScoped("app.own.contract", provider, containercontract.RegisterOptions{TypeRegistrationDisabled: true}); nil != registerErr {
        t.Fatalf("expected a scope registration that binds no type admitted, got %v", registerErr)
    }

    if registerErr := newReserved(t).Register("app.phase.request", provider, containercontract.RegisterOptions{}); nil != registerErr {
        t.Fatalf("expected a registration under the reserved name itself admitted, got %v", registerErr)
    }

    for door, register := range map[string]func(containercontract.Container) error{
        "Register":       func(serviceContainer containercontract.Container) error { return serviceContainer.Register("app.own.contract", provider, containercontract.RegisterOptions{}) },
        "RegisterScoped": func(serviceContainer containercontract.Container) error { return serviceContainer.RegisterScoped("app.own.contract", provider, containercontract.RegisterOptions{}) },
    } {
        registeredFirst := NewContainer(ContainerConfig{})
        _ = registeredFirst.ReservePhaseService("app.phase.request", containercontract.KindRequest)
        if registerErr := register(registeredFirst); nil != registerErr {
            t.Fatalf("%s: unexpected register error: %v", door, registerErr)
        }

        var refusal *exception.Error
        if bindErr := registeredFirst.ReservePhaseServiceType("app.phase.request", contractType); false == errors.Is(bindErr, ErrPhaseServiceTypeReserved) || false == errors.As(bindErr, &refusal) || "app.own.contract" != refusal.Context()["registeredName"] {
            t.Fatalf("%s: expected a binding of a type another name registered refused naming it, got %v", door, bindErr)
        }
    }
}

func TestPhaseRefusal_AContainerServiceBuiltThroughAScopeHoldingTheValueIsNotToldThePhaseInstalledNothing(t *testing.T) {
    serviceContainer := NewContainer(ContainerConfig{})
    _ = serviceContainer.ReservePhaseService("app.phase.request", containercontract.KindRequest)
    if bindErr := serviceContainer.ReservePhaseServiceType("app.phase.request", reflect.TypeOf(&phaseTypedValue{})); nil != bindErr {
        t.Fatalf("unexpected bind error: %v", bindErr)
    }

    if registerErr := serviceContainer.Register("app.singleton.over.phase", func(resolver containercontract.Resolver) (*phaseSingleton, error) {
        _, getErr := resolver.Get(context.Background(), "app.phase.request")

        return nil, getErr
    }, containercontract.RegisterOptions{}); nil != registerErr {
        t.Fatalf("unexpected register error: %v", registerErr)
    }

    requestScope := boundScope(t, serviceContainer, containercontract.KindRequest)
    if overrideErr := requestScope.OverrideProtectedInstance("app.phase.request", &phaseTypedValue{}, containercontract.OverrideOptions{}); nil != overrideErr {
        t.Fatalf("unexpected override error: %v", overrideErr)
    }

    _, getErr := requestScope.Get(context.Background(), "app.singleton.over.phase")
    if nil == getErr || true == errors.Is(getErr, ErrPhaseServiceNotInstalled) || false == errors.Is(getErr, ErrServiceNotRegistered) {
        t.Fatalf("expected the value out of a container service's reach answered as not registered, never as not installed, got %v", getErr)
    }
}

type phaseSingleton struct{}

type bootHeldResolverProbe struct {
    resolver containercontract.Resolver
}

func TestBootScopedRefusal_ASingletonBuiltAtBootStopsReadingTheRefusalOnceTheBootScopeClosed(t *testing.T) {
    serviceContainer := NewContainer(ContainerConfig{})

    MustRegisterScoped[*bootScopedProbe](serviceContainer, "app.boot.scoped", func(resolver containercontract.Resolver) (*bootScopedProbe, error) {
        return &bootScopedProbe{}, nil
    }, RegisterOptions{})
    MustRegister[*bootHeldResolverProbe](serviceContainer, "app.boot.holder", func(resolver containercontract.Resolver) (*bootHeldResolverProbe, error) {
        return &bootHeldResolverProbe{resolver: resolver}, nil
    }, RegisterOptions{})

    bootScope := serviceContainer.NewBootScope()
    holder := MustFromResolver[*bootHeldResolverProbe](context.Background(), bootScope, "app.boot.holder")

    if _, duringBootErr := holder.resolver.Get(context.Background(), "app.boot.scoped"); false == errors.Is(duringBootErr, ErrScopedServiceAtBoot) {
        t.Fatalf("expected the refusal while the boot scope is open, got %v", duringBootErr)
    }

    if closeErr := bootScope.CloseWithContext(context.Background()); nil != closeErr {
        t.Fatalf("unexpected close error: %v", closeErr)
    }

    _, afterBootErr := holder.resolver.Get(context.Background(), "app.boot.scoped")
    if nil == afterBootErr || true == errors.Is(afterBootErr, ErrScopedServiceAtBoot) {
        t.Fatalf("expected a closed boot scope to stop answering the boot refusal, got %v", afterBootErr)
    }
}
