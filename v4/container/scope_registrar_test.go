package container

import (
    "context"
    "errors"
    "reflect"
    "strings"
    "testing"

    containercontract "github.com/precision-soft/melody/v4/container/contract"
)

type scopeRegistrarProbe struct {
    value string
}

func scopeRegistrarProvider(value string) containercontract.Provider[*scopeRegistrarProbe] {
    return func(resolver containercontract.Resolver) (*scopeRegistrarProbe, error) {
        return &scopeRegistrarProbe{value: value}, nil
    }
}

func TestScopeRegisterScoped_ProtectedNameRefused(t *testing.T) {
    serviceContainer := NewContainer(ContainerConfig{})

    scopeInstance := serviceContainer.NewScope()

    plainErr := scopeInstance.RegisterScoped(
        "service.protected.probe",
        func(resolver containercontract.Resolver) (*scopeRegistrarProbe, error) {
            return &scopeRegistrarProbe{value: "scoped"}, nil
        },
        RegisterOptions{},
    )
    if nil == plainErr {
        t.Fatalf("expected the protected name to be refused on a live scope")
    }

    replacingErr := scopeInstance.RegisterScoped(
        "service.protected.probe",
        func(resolver containercontract.Resolver) (*scopeRegistrarProbe, error) {
            return &scopeRegistrarProbe{value: "scoped"}, nil
        },
        RegisterOptions{ReplacesContainerService: true},
    )
    if nil == replacingErr {
        t.Fatalf("expected the protected name to be refused on a live scope even with ReplacesContainerService declared")
    }
}

func TestScopeRegisterScoped_RegistersOnThisScopeAlone(t *testing.T) {
    serviceContainer := NewContainer(ContainerConfig{})

    scopeInstance := serviceContainer.NewScope()
    siblingScope := serviceContainer.NewScope()

    registerErr := scopeInstance.RegisterScoped("app.scope.late", scopeRegistrarProvider("late"), RegisterOptions{})
    if nil != registerErr {
        t.Fatalf("unexpected scope register error: %v", registerErr)
    }

    if false == scopeInstance.Has("app.scope.late") {
        t.Fatalf("expected the registering scope to hold the name")
    }

    value, getErr := scopeInstance.Get(t.Context(), "app.scope.late")
    if nil != getErr {
        t.Fatalf("unexpected get error: %v", getErr)
    }

    probe, isProbe := value.(*scopeRegistrarProbe)
    if false == isProbe || "late" != probe.value {
        t.Fatalf("expected the scope registration to build its own service, got %#v", value)
    }

    byType, byTypeErr := FromResolverByType[*scopeRegistrarProbe](t.Context(), scopeInstance)
    if nil != byTypeErr {
        t.Fatalf("expected the registration to answer by type as well, got %v", byTypeErr)
    }

    if byType != probe {
        t.Fatalf("expected the name and the type to answer with one instance")
    }

    if true == siblingScope.Has("app.scope.late") {
        t.Fatalf("expected a registration made on one scope to stay out of its siblings")
    }
}

func TestScopeRegisterScoped_EmptyNameRefused(t *testing.T) {
    serviceContainer := NewContainer(ContainerConfig{})

    scopeInstance := serviceContainer.NewScope()

    registerErr := scopeInstance.RegisterScoped("", scopeRegistrarProvider("late"), RegisterOptions{})
    if nil == registerErr {
        t.Fatalf("expected an empty service name to be refused")
    }

    if "service name is required to register a scoped service" != registerErr.Error() {
        t.Fatalf("unexpected refusal message: %q", registerErr.Error())
    }
}

func TestScopeRegisterScoped_NilProviderRefused(t *testing.T) {
    serviceContainer := NewContainer(ContainerConfig{})

    scopeInstance := serviceContainer.NewScope()

    registerErr := scopeInstance.RegisterScoped("app.scope.late", nil, RegisterOptions{})
    if nil == registerErr {
        t.Fatalf("expected a nil provider to be refused")
    }

    if "the provider is required to register a scoped service" != registerErr.Error() {
        t.Fatalf("unexpected refusal message: %q", registerErr.Error())
    }
}

func TestScopeRegisterScoped_ClosedScopeRefused(t *testing.T) {
    serviceContainer := NewContainer(ContainerConfig{})

    scopeInstance := serviceContainer.NewScope()

    closeErr := scopeInstance.CloseWithContext(context.Background())
    if nil != closeErr {
        t.Fatalf("unexpected close error: %v", closeErr)
    }

    registerErr := scopeInstance.RegisterScoped("app.scope.late", scopeRegistrarProvider("late"), RegisterOptions{})
    if nil == registerErr {
        t.Fatalf("expected a registration on a closed scope to be refused")
    }

    if "scope is closed" != registerErr.Error() {
        t.Fatalf("unexpected refusal message: %q", registerErr.Error())
    }

    if false == errors.Is(registerErr, ErrScopeClosed) {
        t.Fatalf("expected the refusal to classify as ErrScopeClosed")
    }

    if "entry" != refusalStageOf(t, registerErr) {
        t.Fatalf("expected the entry guard to answer, got %q", refusalStageOf(t, registerErr))
    }
}

func TestScopeRegisterScoped_ClosedDuringTheLockHandOffIsStillRefused(t *testing.T) {
    serviceContainer := NewContainer(ContainerConfig{})
    containerInstance := serviceContainer.(*container)

    scopeInstance := serviceContainer.NewScope().(*scope)

    registrationEntered := make(chan struct{})
    registrationDone := make(chan error, 1)

    containerInstance.mutex.Lock()

    go func() {
        close(registrationEntered)

        registrationDone <- scopeInstance.RegisterScoped("app.scope.late", scopeRegistrarProvider("late"), RegisterOptions{})
    }()

    <-registrationEntered
    waitUntilParkedOnALock(t, "container.(*scope).RegisterScoped(")

    scopeInstance.container.Store(nil)
    containerInstance.mutex.Unlock()

    registerErr := <-registrationDone
    if nil == registerErr {
        t.Fatalf("expected the registration to be refused by the scope that closed under it")
    }

    if false == errors.Is(registerErr, ErrScopeClosed) {
        t.Fatalf("expected the refusal to classify as ErrScopeClosed")
    }

    if "lockHandOff" != refusalStageOf(t, registerErr) {
        t.Fatalf("expected the guard after the lock hand-off to answer, got %q", refusalStageOf(t, registerErr))
    }

    scopeInstance.mutex.RLock()
    _, nameWritten := scopeInstance.ownProviders["app.scope.late"]
    scopeInstance.mutex.RUnlock()

    if true == nameWritten {
        t.Fatalf("expected nothing to be written into a scope that closed during the hand-off")
    }
}

func TestScopeRegisterScoped_RefusesADuplicateOnTheSameScope(t *testing.T) {
    serviceContainer := NewContainer(ContainerConfig{})

    scopeInstance := serviceContainer.NewScope()

    firstErr := scopeInstance.RegisterScoped("app.scope.late", scopeRegistrarProvider("first"), RegisterOptions{})
    if nil != firstErr {
        t.Fatalf("unexpected first register error: %v", firstErr)
    }

    secondErr := scopeInstance.RegisterScoped(
        "app.scope.late",
        scopeRegistrarProvider("second"),
        RegisterOptions{TypeRegistrationDisabled: true},
    )
    if nil == secondErr {
        t.Fatalf("expected the duplicate registration on the scope to be refused")
    }

    if "scoped service already registered on the scope" != secondErr.Error() {
        t.Fatalf("unexpected refusal message: %q", secondErr.Error())
    }

    if false == errors.Is(secondErr, ErrScopedServiceIdAlreadyRegistered) {
        t.Fatalf("expected a scoped duplicate cause, got %v", secondErr)
    }
}

func TestScopeRegisterScoped_RefusesANameThePlanAlreadyHolds(t *testing.T) {
    serviceContainer := NewContainer(ContainerConfig{})

    planErr := serviceContainer.RegisterScoped("app.planned", scopeRegistrarProvider("planned"), RegisterOptions{})
    if nil != planErr {
        t.Fatalf("unexpected scoped register error: %v", planErr)
    }

    scopeInstance := serviceContainer.NewScope()

    registerErr := scopeInstance.RegisterScoped(
        "app.planned",
        scopeRegistrarProvider("late"),
        RegisterOptions{TypeRegistrationDisabled: true},
    )
    if nil == registerErr {
        t.Fatalf("expected the name already in the plan to be refused")
    }

    if "service name is already registered in the container's scope plan" != registerErr.Error() {
        t.Fatalf("unexpected refusal message: %q", registerErr.Error())
    }

    if false == errors.Is(registerErr, ErrScopedServiceIdAlreadyRegistered) {
        t.Fatalf("expected a scoped duplicate cause, got %v", registerErr)
    }
}

func TestScopeRegisterScoped_RefusesANameTheContainerAlreadyHolds(t *testing.T) {
    serviceContainer := NewContainer(ContainerConfig{})

    registerErr := serviceContainer.Register("app.singleton", scopeRegistrarProvider("singleton"), RegisterOptions{})
    if nil != registerErr {
        t.Fatalf("unexpected register error: %v", registerErr)
    }

    scopeInstance := serviceContainer.NewScope()

    scopeErr := scopeInstance.RegisterScoped(
        "app.singleton",
        scopeRegistrarProvider("late"),
        RegisterOptions{TypeRegistrationDisabled: true},
    )
    if nil == scopeErr {
        t.Fatalf("expected the name the container holds to be refused")
    }

    if "service name is already registered on the container" != scopeErr.Error() {
        t.Fatalf("unexpected refusal message: %q", scopeErr.Error())
    }

    if false == errors.Is(scopeErr, ErrServiceIdAlreadyRegistered) {
        t.Fatalf("expected a container duplicate cause, got %v", scopeErr)
    }
}

func TestScopeRegisterScoped_RefusesATypeThePlanAlreadyHolds(t *testing.T) {
    serviceContainer := NewContainer(ContainerConfig{})

    planErr := serviceContainer.RegisterScoped("app.planned", scopeRegistrarProvider("planned"), RegisterOptions{})
    if nil != planErr {
        t.Fatalf("unexpected scoped register error: %v", planErr)
    }

    scopeInstance := serviceContainer.NewScope()

    registerErr := scopeInstance.RegisterScoped("app.scope.late", scopeRegistrarProvider("late"), RegisterOptions{})
    if nil == registerErr {
        t.Fatalf("expected the type already in the plan to be refused")
    }

    if "service type is already registered in the container's scope plan" != registerErr.Error() {
        t.Fatalf("unexpected refusal message: %q", registerErr.Error())
    }

    if false == errors.Is(registerErr, ErrScopedServiceTypeAlreadyRegistered) {
        t.Fatalf("expected a scoped type duplicate cause, got %v", registerErr)
    }
}

func TestScopeRegisterScoped_RefusesATypeTheContainerAlreadyHolds(t *testing.T) {
    serviceContainer := NewContainer(ContainerConfig{})

    registerErr := serviceContainer.Register("app.singleton", scopeRegistrarProvider("singleton"), RegisterOptions{})
    if nil != registerErr {
        t.Fatalf("unexpected register error: %v", registerErr)
    }

    scopeInstance := serviceContainer.NewScope()

    scopeErr := scopeInstance.RegisterScoped("app.scope.late", scopeRegistrarProvider("late"), RegisterOptions{})
    if nil == scopeErr {
        t.Fatalf("expected the type the container holds to be refused")
    }

    if "service type is already registered on the container" != scopeErr.Error() {
        t.Fatalf("unexpected refusal message: %q", scopeErr.Error())
    }

    if false == errors.Is(scopeErr, ErrServiceTypeAlreadyRegistered) {
        t.Fatalf("expected a container type duplicate cause, got %v", scopeErr)
    }
}

func TestScopeRegisterScoped_RefusesADuplicateTypeOnTheSameScope(t *testing.T) {
    serviceContainer := NewContainer(ContainerConfig{})

    scopeInstance := serviceContainer.NewScope()

    firstErr := scopeInstance.RegisterScoped("app.scope.first", scopeRegistrarProvider("first"), RegisterOptions{})
    if nil != firstErr {
        t.Fatalf("unexpected first register error: %v", firstErr)
    }

    secondErr := scopeInstance.RegisterScoped("app.scope.second", scopeRegistrarProvider("second"), RegisterOptions{})
    if nil == secondErr {
        t.Fatalf("expected the duplicate type on the scope to be refused")
    }

    if "scoped service type already registered on the scope" != secondErr.Error() {
        t.Fatalf("unexpected refusal message: %q", secondErr.Error())
    }

    if false == errors.Is(secondErr, ErrScopedServiceTypeAlreadyRegistered) {
        t.Fatalf("expected a scoped type duplicate cause, got %v", secondErr)
    }
}

func TestScopeRegisterScoped_RollsBackTheNameWhenTheTypeRegistrationFails(t *testing.T) {
    serviceContainer := NewContainer(ContainerConfig{})

    scopeInstance := serviceContainer.NewScope().(*scope)

    firstErr := scopeInstance.RegisterScoped("app.scope.first", scopeRegistrarProvider("first"), RegisterOptions{})
    if nil != firstErr {
        t.Fatalf("unexpected first register error: %v", firstErr)
    }

    secondErr := scopeInstance.RegisterScoped(
        "app.scope.second",
        scopeRegistrarProvider("second"),
        RegisterOptions{ReplacesContainerService: true},
    )
    if nil == secondErr {
        t.Fatalf("expected the second registration to fail on the type")
    }

    scopeInstance.mutex.RLock()
    _, nameKept := scopeInstance.ownProviders["app.scope.second"]
    _, replacesKept := scopeInstance.ownReplacesContainerService["app.scope.second"]
    scopeInstance.mutex.RUnlock()

    if true == nameKept {
        t.Fatalf("expected the scope name to be rolled back after the type registration failed")
    }

    if true == replacesKept {
        t.Fatalf("expected the ReplacesContainerService waiver to be rolled back with the name it was declared for")
    }

    if true == scopeInstance.Has("app.scope.second") {
        t.Fatalf("expected the rolled-back name to be absent from the scope")
    }
}

func TestScopeRegisterScoped_NonStrictTypeRegistrationAccumulatesTheNames(t *testing.T) {
    serviceContainer := NewContainer(ContainerConfig{})

    scopeInstance := serviceContainer.NewScope().(*scope)

    firstErr := scopeInstance.RegisterScoped("app.scope.first", scopeRegistrarProvider("first"), RegisterOptions{})
    if nil != firstErr {
        t.Fatalf("unexpected first register error: %v", firstErr)
    }

    secondErr := scopeInstance.RegisterScoped(
        "app.scope.second",
        scopeRegistrarProvider("second"),
        RegisterOptions{TypeRegistrationRelaxed: true},
    )
    if nil != secondErr {
        t.Fatalf("expected a non-strict type registration to be admitted, got %v", secondErr)
    }

    canonicalType := canonicalServiceType(reflect.TypeOf((*scopeRegistrarProbe)(nil)))

    scopeInstance.mutex.RLock()
    registeredNames := scopeInstance.ownTypeRegistrationNamesByType[canonicalType]
    scopeInstance.mutex.RUnlock()

    if 2 != len(registeredNames) {
        t.Fatalf("expected both names to be filed under the shared type, got %v", registeredNames)
    }

    _, byTypeErr := FromResolverByType[*scopeRegistrarProbe](t.Context(), scopeInstance)
    if nil == byTypeErr {
        t.Fatalf("expected a type two scoped names share to be refused rather than answered arbitrarily")
    }

    if "scoped service type has multiple registrations" != byTypeErr.Error() {
        t.Fatalf("unexpected refusal message: %q", byTypeErr.Error())
    }
}

func TestScopeRegisterScoped_ReplacingAdmitsWhatTheContainerHolds(t *testing.T) {
    serviceContainer := NewContainer(ContainerConfig{})

    registerErr := serviceContainer.Register("app.singleton", scopeRegistrarProvider("singleton"), RegisterOptions{})
    if nil != registerErr {
        t.Fatalf("unexpected register error: %v", registerErr)
    }

    scopeInstance := serviceContainer.NewScope().(*scope)

    scopeErr := scopeInstance.RegisterScoped(
        "app.singleton",
        scopeRegistrarProvider("scoped"),
        RegisterOptions{ReplacesContainerService: true},
    )
    if nil != scopeErr {
        t.Fatalf("expected ReplacesContainerService to admit the collision, got %v", scopeErr)
    }

    value, getErr := scopeInstance.Get(t.Context(), "app.singleton")
    if nil != getErr {
        t.Fatalf("unexpected get error: %v", getErr)
    }

    probe, isProbe := value.(*scopeRegistrarProbe)
    if false == isProbe || "scoped" != probe.value {
        t.Fatalf("expected the scope registration to shadow the container singleton, got %#v", value)
    }

    scopeInstance.mutex.RLock()
    replacesRecorded := scopeInstance.ownReplacesContainerService["app.singleton"]
    scopeInstance.mutex.RUnlock()

    if false == replacesRecorded {
        t.Fatalf("expected the waiver to be recorded for the name it was declared for")
    }
}

func TestScopeMustRegisterScoped_PanicsWithTheRefusalWhole(t *testing.T) {
    serviceContainer := NewContainer(ContainerConfig{})

    scopeInstance := serviceContainer.NewScope()

    defer func() {
        recoveredValue := recover()
        if nil == recoveredValue {
            t.Fatalf("expected the failed scope registration to panic")
        }

        recoveredErr, isError := recoveredValue.(error)
        if false == isError {
            t.Fatalf("expected an error panic value, got %#v", recoveredValue)
        }

        if "service name is required to register a scoped service" != recoveredErr.Error() {
            t.Fatalf("unexpected panic message: %q", recoveredErr.Error())
        }
    }()

    scopeInstance.MustRegisterScoped("", scopeRegistrarProvider("late"), RegisterOptions{})
}

func TestScopeMustRegisterScoped_RegistersOnTheHappyPath(t *testing.T) {
    serviceContainer := NewContainer(ContainerConfig{})

    scopeInstance := serviceContainer.NewScope()

    scopeInstance.MustRegisterScoped("app.scope.late", scopeRegistrarProvider("late"), RegisterOptions{})

    value, getErr := scopeInstance.Get(t.Context(), "app.scope.late")
    if nil != getErr {
        t.Fatalf("unexpected get error: %v", getErr)
    }

    probe, isProbe := value.(*scopeRegistrarProbe)
    if false == isProbe || "late" != probe.value {
        t.Fatalf("expected the registration to build its own service, got %#v", value)
    }
}

func TestScopeRegisterScoped_RefusesAProviderWithTheWrongSignature(t *testing.T) {
    serviceContainer := NewContainer(ContainerConfig{})

    scopeInstance := serviceContainer.NewScope()

    registerErr := scopeInstance.RegisterScoped(
        "app.scope.late",
        func() (*scopeRegistrarProbe, error) {
            return &scopeRegistrarProbe{value: "late"}, nil
        },
        RegisterOptions{},
    )
    if nil == registerErr {
        t.Fatalf("expected a provider taking no resolver to be refused")
    }

    if "provider must accept exactly one argument" != registerErr.Error() {
        t.Fatalf("unexpected refusal message: %q", registerErr.Error())
    }
}

func TestScopeRegisterScoped_RefusedAfterTheContainerIsClosed(t *testing.T) {
    serviceContainer := NewContainer(ContainerConfig{})

    scopeInstance := serviceContainer.NewScope()

    closeErr := serviceContainer.CloseWithContext(context.Background())
    if nil != closeErr {
        t.Fatalf("unexpected close error: %v", closeErr)
    }

    registerErr := scopeInstance.RegisterScoped("app.scope.late", scopeRegistrarProvider("late"), RegisterOptions{})
    if nil == registerErr {
        t.Fatalf("expected a registration on a live scope of a closed container to be refused")
    }

    if "container is closed" != registerErr.Error() {
        t.Fatalf("expected the same refusal the other two registration doors give, got %q", registerErr.Error())
    }

    if true == scopeInstance.Has("app.scope.late") {
        t.Fatalf("expected the refused registration to leave nothing behind on the scope")
    }
}

func TestScopeRegisterScoped_TypeIdentityKeyCollisionRefusedOnTheLiveScope(t *testing.T) {
    serviceContainer := NewContainer(ContainerConfig{})
    scopeInstance := serviceContainer.NewScope()

    firstErr := scopeInstance.RegisterScoped(
        "app.live.collision.alpha",
        localCollisionProviderFirst(),
        RegisterOptions{},
    )
    if nil != firstErr {
        t.Fatalf("unexpected register error: %v", firstErr)
    }

    secondErr := scopeInstance.RegisterScoped(
        "app.live.collision.beta",
        localCollisionProviderSecond(),
        RegisterOptions{},
    )
    if nil == secondErr {
        t.Fatalf("expected the colliding identity key to be refused at the live scoped door, as the container and plan doors already refuse it")
    }
}

type scopedEarlyHandler struct {
}

func (instance *scopedEarlyHandler) Handle() string {
    return "early"
}

type scopedLateHandler struct {
}

func (instance *scopedLateHandler) Handle() string {
    return "late"
}

func TestRegisterScoped_OnTheScopeHonoursTheCollectionPriority(t *testing.T) {
    serviceContainer := NewContainer(ContainerConfig{})

    requestScope := serviceContainer.NewScope()
    defer func() {
        _ = requestScope.CloseWithContext(context.Background())
    }()

    requestScope.MustRegisterScoped(
        "scoped.late",
        func(resolver containercontract.Resolver) (*scopedLateHandler, error) {
            return &scopedLateHandler{}, nil
        },
        RegisterOptions{CollectionPriority: 20},
    )

    requestScope.MustRegisterScoped(
        "scoped.early",
        func(resolver containercontract.Resolver) (*scopedEarlyHandler, error) {
            return &scopedEarlyHandler{}, nil
        },
        RegisterOptions{CollectionPriority: 10},
    )

    handlers, allImplementingErr := AllImplementing[collectableHandler](t.Context(), requestScope)
    if nil != allImplementingErr {
        t.Fatalf("expected the collection to succeed, got %v", allImplementingErr)
    }

    collected := make([]string, 0, len(handlers))
    for _, handler := range handlers {
        collected = append(collected, handler.Handle())
    }

    if 2 != len(collected) {
        t.Fatalf("expected both scoped handlers, got %v", collected)
    }

    if "late" != collected[0] || "early" != collected[1] {
        t.Fatalf("expected the scoped registrations ordered by descending priority, got %v", collected)
    }
}

func TestRegisterScoped_OnTheScopeRefusesATeardownDependency(t *testing.T) {
    serviceContainer := NewContainer(ContainerConfig{})

    requestScope := serviceContainer.NewScope()
    defer func() {
        _ = requestScope.CloseWithContext(context.Background())
    }()

    registerErr := requestScope.RegisterScoped(
        "scoped.late",
        func(resolver containercontract.Resolver) (*scopedLateHandler, error) {
            return &scopedLateHandler{}, nil
        },
        RegisterOptions{TeardownDependencyNames: []string{"scoped.early"}},
    )

    if nil == registerErr {
        t.Fatalf("expected a teardown declaration on the live scope to be refused")
    }

    if false == errors.Is(registerErr, ErrScopedTeardownDependencyUnsupported) {
        t.Fatalf("expected the refusal to carry ErrScopedTeardownDependencyUnsupported, got %v", registerErr)
    }
}

func TestRegisterScoped_OnTheScopeRefusesATeardownDependencyKeyedByType(t *testing.T) {
    serviceContainer := NewContainer(ContainerConfig{})

    requestScope := serviceContainer.NewScope()
    defer func() {
        _ = requestScope.CloseWithContext(context.Background())
    }()

    registerErr := requestScope.RegisterScoped(
        "scoped.late",
        func(resolver containercontract.Resolver) (*scopedLateHandler, error) {
            return &scopedLateHandler{}, nil
        },
        RegisterOptions{TeardownDependencyTypes: []reflect.Type{reflect.TypeFor[*closeOrderServiceA]()}},
    )

    if false == errors.Is(registerErr, ErrScopedTeardownDependencyUnsupported) {
        t.Fatalf("expected the refusal to carry ErrScopedTeardownDependencyUnsupported for the type form, got %v", registerErr)
    }
}

func TestScope_RegisterScoped_RefusesAnOptionalTeardownDependency(t *testing.T) {
    for _, options := range []RegisterOptions{
        {OptionalTeardownDependencyNames: []string{"scoped.early"}},
        {OptionalTeardownDependencyTypes: []reflect.Type{reflect.TypeFor[*closeOrderServiceA]()}},
    } {
        serviceContainer := NewContainer(ContainerConfig{})

        requestScope := serviceContainer.NewScope()

        registerErr := requestScope.RegisterScoped(
            "scoped.late",
            func(resolver containercontract.Resolver) (*scopedLateHandler, error) {
                return &scopedLateHandler{}, nil
            },
            options,
        )

        _ = requestScope.CloseWithContext(context.Background())

        if false == errors.Is(registerErr, ErrScopedTeardownDependencyUnsupported) {
            t.Fatalf("expected the refusal to carry ErrScopedTeardownDependencyUnsupported for %+v, got %v", options, registerErr)
        }
    }
}

func scopeRegistrarLocalTypeOnTheContainer(serviceContainer containercontract.Container) {
    type localCollidingProbe struct{ first bool }

    MustRegister[*localCollidingProbe](serviceContainer, "app.local.container", func(resolver containercontract.Resolver) (*localCollidingProbe, error) {
        return &localCollidingProbe{}, nil
    }, RegisterOptions{})
}

func scopeRegistrarLocalTypeOnTheScope(scopeInstance containercontract.Scope) error {
    type localCollidingProbe struct{ second bool }

    return scopeInstance.RegisterScoped("app.local.scope", func(resolver containercontract.Resolver) (*localCollidingProbe, error) {
        return &localCollidingProbe{}, nil
    }, RegisterOptions{})
}

func TestScopeRegisterScoped_ATypeWhoseIdentityKeyTheContainerClaimedIsRefused(t *testing.T) {
    serviceContainer := NewContainer(ContainerConfig{})
    scopeRegistrarLocalTypeOnTheContainer(serviceContainer)

    scopeInstance := serviceContainer.NewScope()
    defer scopeInstance.CloseWithContext(context.Background())

    registerErr := scopeRegistrarLocalTypeOnTheScope(scopeInstance)
    if nil == registerErr || false == strings.Contains(registerErr.Error(), "identity key collides") {
        t.Fatalf("expected the scope to refuse a type whose identity key the container claimed, got %v", registerErr)
    }
}

func TestScopeRegisterScoped_ANameTheScopeAlreadyHoldsIsRefused(t *testing.T) {
    serviceContainer := NewContainer(ContainerConfig{})
    MustRegister[*scopeRegistrarHeldProbe](serviceContainer, "app.scope.held", func(resolver containercontract.Resolver) (*scopeRegistrarHeldProbe, error) {
        return &scopeRegistrarHeldProbe{}, nil
    }, RegisterOptions{})

    scopeInstance := serviceContainer.NewScope()
    defer scopeInstance.CloseWithContext(context.Background())

    if overrideErr := scopeInstance.OverrideInstance("app.scope.held", &scopeRegistrarHeldProbe{}, OverrideOptions{}); nil != overrideErr {
        t.Fatalf("unexpected override error: %v", overrideErr)
    }

    registerErr := scopeInstance.RegisterScoped("app.scope.held", func(resolver containercontract.Resolver) (*scopeRegistrarHeldProbe, error) {
        return &scopeRegistrarHeldProbe{}, nil
    }, RegisterOptions{ReplacesContainerService: true})
    if false == errors.Is(registerErr, ErrScopedServiceIdAlreadyRegistered) {
        t.Fatalf("expected a registration of a name the scope already holds refused, got %v", registerErr)
    }
}

type scopeRegistrarHeldProbe struct{}

type scopeRegistrarCreatedProbe struct {
    value string
}

func TestScopeRegisterScoped_ANameOrATypeTheScopeAlreadyBuiltIsRefused(t *testing.T) {
    serviceContainer := NewContainer(ContainerConfig{})

    serviceContainer.MustRegisterScoped("app.scope.built", func(resolver containercontract.Resolver) (*scopeRegistrarCreatedProbe, error) {
        return &scopeRegistrarCreatedProbe{value: "plan"}, nil
    }, RegisterOptions{})

    scopeInstance := serviceContainer.NewScope()
    if _, getErr := scopeInstance.Get(t.Context(), "app.scope.built"); nil != getErr {
        t.Fatalf("unexpected get error: %v", getErr)
    }

    nameErr := scopeInstance.RegisterScoped("app.scope.built", func(resolver containercontract.Resolver) (*scopeRegistrarCreatedProbe, error) {
        return &scopeRegistrarCreatedProbe{value: "late"}, nil
    }, RegisterOptions{ReplacesContainerService: true})
    if false == errors.Is(nameErr, ErrScopedServiceIdAlreadyRegistered) {
        t.Fatalf("expected a registration of a name the scope already built refused, got %v", nameErr)
    }

    typeErr := scopeInstance.RegisterScoped("app.scope.other", func(resolver containercontract.Resolver) (*scopeRegistrarCreatedProbe, error) {
        return &scopeRegistrarCreatedProbe{value: "other"}, nil
    }, RegisterOptions{})
    if false == errors.Is(typeErr, ErrScopedServiceTypeAlreadyRegistered) {
        t.Fatalf("expected a registration of a type the scope already built refused, got %v", typeErr)
    }

    value, getErr := scopeInstance.Get(t.Context(), "app.scope.built")
    if nil != getErr || "plan" != value.(*scopeRegistrarCreatedProbe).value {
        t.Fatalf("expected the built service still answered, got %v, %v", value, getErr)
    }
}

type scopeRegistrarOtherProbe struct {
    value string
}

func TestScopeGetByType_APlanNameTheScopeReplacesUnderAnotherTypeIsNotAnsweredForThePlansType(t *testing.T) {
    serviceContainer := NewContainer(ContainerConfig{})
    MustRegisterScoped[*scopeRegistrarProbe](serviceContainer, "app.scope.replaced", scopeRegistrarProvider("plan"), RegisterOptions{})

    scopeInstance := serviceContainer.NewScope()
    defer func() {
        _ = scopeInstance.CloseWithContext(context.Background())
    }()

    registerErr := scopeInstance.(containercontract.ScopedRegistrar).RegisterScoped(
        "app.scope.replaced",
        func(_ containercontract.Resolver) (*scopeRegistrarOtherProbe, error) {
            return &scopeRegistrarOtherProbe{value: "scope"}, nil
        },
        RegisterOptions{ReplacesContainerService: true, TypeRegistrationDisabled: true},
    )
    if nil != registerErr {
        t.Fatalf("unexpected register error: %v", registerErr)
    }

    _, getErr := scopeInstance.GetByType(t.Context(), reflect.TypeFor[*scopeRegistrarProbe]())
    if false == errors.Is(getErr, ErrServiceNotRegistered) || true == errors.Is(getErr, ErrServiceTypeMismatch) {
        t.Fatalf("expected the plan's type answered as not registered, got %v", getErr)
    }

    value, getErr := scopeInstance.Get(t.Context(), "app.scope.replaced")
    if nil != getErr || "scope" != value.(*scopeRegistrarOtherProbe).value {
        t.Fatalf("expected the name to answer the scope's own service, got %v %v", value, getErr)
    }
}

func TestScope_AScopeWithoutItsOwnRegistrationsAnswersThePlansTypeNamesWithoutAllocating(t *testing.T) {
    serviceContainer := NewContainer(ContainerConfig{})
    MustRegisterScoped[*scopeRegistrarProbe](serviceContainer, "app.scope.planned", scopeRegistrarProvider("plan"), RegisterOptions{})

    scopeInstance := serviceContainer.NewScope()
    defer func() {
        _ = scopeInstance.CloseWithContext(context.Background())
    }()

    canonicalType := reflect.TypeFor[*scopeRegistrarProbe]()
    serviceNames, exists := scopeInstance.(*scope).scopedTypeRegistrationNames(canonicalType)
    if false == exists || 1 != len(serviceNames) || "app.scope.planned" != serviceNames[0] {
        t.Fatalf("expected the plan's name, got %v %v", serviceNames, exists)
    }

    allocations := testing.AllocsPerRun(100, func() {
        _, _ = scopeInstance.(*scope).scopedTypeRegistrationNames(canonicalType)
    })
    if 0 != allocations {
        t.Fatalf("expected no allocation per resolution, got %v", allocations)
    }
}
