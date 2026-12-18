package container

import (
    "context"
    "errors"
    "reflect"
    "strings"
    "sync"
    "sync/atomic"
    "testing"
    "time"

    "github.com/precision-soft/melody/v4/bound"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    collisionalpha "github.com/precision-soft/melody/v4/container/internal/collisionalpha/contract"
    collisionbeta "github.com/precision-soft/melody/v4/container/internal/collisionbeta/contract"
    "github.com/precision-soft/melody/v4/exception"
)

func TestContainer_SingletonInstantiation(t *testing.T) {
    serviceContainer := NewContainer(ContainerConfig{})

    calls := 0

    err := serviceContainer.Register(
        "service.singleton",
        func(resolver containercontract.Resolver) (*testService, error) {
            calls = calls + 1
            return &testService{Value: "ok"}, nil
        },
        RegisterOptions{},
    )
    if nil != err {
        t.Fatalf("unexpected error")
    }

    _, err = serviceContainer.Get(t.Context(), "service.singleton")
    if nil != err {
        t.Fatalf("unexpected error")
    }

    _, err = serviceContainer.Get(t.Context(), "service.singleton")
    if nil != err {
        t.Fatalf("unexpected error")
    }

    if 1 != calls {
        t.Fatalf("expected factory to be called once")
    }
}

func TestContainer_FactoryErrorIsPropagated(t *testing.T) {
    serviceContainer := NewContainer(ContainerConfig{})

    expectedErr := errors.New("factory error")

    err := serviceContainer.Register(
        "service.fail",
        func(resolver containercontract.Resolver) (*testService, error) {
            return nil, expectedErr
        },
        RegisterOptions{},
    )
    if nil != err {
        t.Fatalf("unexpected register error")
    }

    _, err = serviceContainer.Get(t.Context(), "service.fail")
    if nil == err {
        t.Fatalf("expected get error")
    }
}

func TestContainer_Has(t *testing.T) {
    serviceContainer := NewContainer(ContainerConfig{})

    if true == serviceContainer.Has("a") {
        t.Fatalf("expected false")
    }

    _ = serviceContainer.Register(
        "a",
        func(resolver containercontract.Resolver) (*testService, error) {
            return &testService{}, nil
        },
        RegisterOptions{},
    )

    if false == serviceContainer.Has("a") {
        t.Fatalf("expected true")
    }
}

func TestContainer_OverrideInstance(t *testing.T) {
    serviceContainer := NewContainer(ContainerConfig{})

    err := serviceContainer.Register(
        "test.service",
        func(resolver containercontract.Resolver) (*testService, error) {
            return &testService{Value: "original"}, nil
        },
        RegisterOptions{},
    )
    if nil != err {
        t.Fatalf("unexpected error")
    }

    err = serviceContainer.OverrideInstance(
        "test.service",
        &testService{Value: "override"},
        OverrideOptions{},
    )
    if nil != err {
        t.Fatalf("unexpected override error: %v", err)
    }

    valueAny, err := serviceContainer.Get(t.Context(), "test.service")
    if nil != err {
        t.Fatalf("unexpected get error: %v", err)
    }

    service := valueAny.(*testService)
    if "override" != service.Value {
        t.Fatalf("expected override to win")
    }
}

func TestContainer_OverrideInstance_OverridesRegisteredTypeMappings(t *testing.T) {
    serviceContainer := NewContainer(ContainerConfig{})

    err := serviceContainer.Register(
        "service.interface",
        func(resolver containercontract.Resolver) (testInterface, error) {
            return &testImplementation{name: "original"}, nil
        },
        RegisterOptions{},
    )
    if nil != err {
        t.Fatalf("unexpected error: %v", err)
    }

    err = serviceContainer.OverrideProtectedInstance(
        "service.interface",
        &testImplementation{name: "override"},
        OverrideOptions{},
    )
    if nil != err {
        t.Fatalf("unexpected override error: %v", err)
    }

    resolved := MustFromResolverByType[testInterface](t.Context(), serviceContainer)
    if "override" != resolved.Name() {
        t.Fatalf("expected override to win for type resolution")
    }
}

func TestContainer_GetByType_ReturnsCompleteConflictReport(t *testing.T) {
    serviceContainer := NewContainer(ContainerConfig{})

    err := serviceContainer.Register(
        "service.a",
        func(resolver containercontract.Resolver) (*testService, error) {
            return &testService{Value: "a"}, nil
        },
        RegisterOptions{TypeRegistrationRelaxed: true},
    )
    if nil != err {
        t.Fatalf("unexpected error: %v", err)
    }

    err = serviceContainer.Register(
        "service.b",
        func(resolver containercontract.Resolver) (*testService, error) {
            return &testService{Value: "b"}, nil
        },
        RegisterOptions{TypeRegistrationRelaxed: true},
    )
    if nil != err {
        t.Fatalf("unexpected error: %v", err)
    }

    _, err = serviceContainer.GetByType(t.Context(), reflect.TypeOf((*testService)(nil)))
    if nil == err {
        t.Fatalf("expected error")
    }

    var conflicts []string

    currentErr := err
    for nil != currentErr {
        melodyError, ok := currentErr.(*exception.Error)
        if true == ok {
            context := melodyError.Context()
            conflictsAny, exists := context["conflicts"]
            if true == exists {
                typedConflicts, ok := conflictsAny.([]string)
                if false == ok {
                    t.Fatalf("expected conflicts to be []string")
                }
                conflicts = typedConflicts
                break
            }
        }

        currentErr = errors.Unwrap(currentErr)
    }

    if nil == conflicts {
        t.Fatalf("expected conflicts in error chain")
    }

    if 2 != len(conflicts) {
        t.Fatalf("expected 2 conflicts")
    }

    foundA := false
    foundB := false

    for _, conflictName := range conflicts {
        if "service.a" == conflictName {
            foundA = true
        }
        if "service.b" == conflictName {
            foundB = true
        }
    }

    if false == foundA {
        t.Fatalf("expected conflicts to include service.a")
    }
    if false == foundB {
        t.Fatalf("expected conflicts to include service.b")
    }
}

func TestContainer_ConcurrentGet_SingleFactoryCall(t *testing.T) {
    serviceContainer := NewContainer(ContainerConfig{})

    var calls atomic.Int64

    err := serviceContainer.Register(
        "service.concurrent",
        func(resolver containercontract.Resolver) (*testService, error) {
            calls.Add(1)
            return &testService{Value: "ok"}, nil
        },
        RegisterOptions{},
    )
    if nil != err {
        t.Fatalf("unexpected error")
    }

    errorChannel := make(chan error, 32)

    var waitGroup sync.WaitGroup
    waitGroup.Add(32)

    for index := 0; index < 32; index = index + 1 {
        go func() {
            defer waitGroup.Done()

            _, err := serviceContainer.Get(t.Context(), "service.concurrent")
            if nil != err {
                errorChannel <- err
            }
        }()
    }

    waitGroup.Wait()
    close(errorChannel)

    for err := range errorChannel {
        if nil != err {
            t.Fatalf("unexpected error: %v", err)
        }
    }

    if 1 != calls.Load() {
        t.Fatalf("expected factory to be called once")
    }
}

type hasTypeProbe struct {
    value string
}

func TestHasType_AnswersForTheValueTypeOfAPointerRegistration(t *testing.T) {
    serviceContainer := NewContainer(ContainerConfig{})

    registerErr := serviceContainer.Register(
        "app.probe",
        func(resolver containercontract.Resolver) (*hasTypeProbe, error) {
            return &hasTypeProbe{value: "probe"}, nil
        },
        RegisterOptions{},
    )
    if nil != registerErr {
        t.Fatalf("unexpected register error: %v", registerErr)
    }

    valueType := reflect.TypeOf(hasTypeProbe{})

    if false == serviceContainer.HasType(valueType) {
        t.Fatalf("expected HasType to answer for the value type of a pointer registration")
    }

    _, getByTypeErr := serviceContainer.GetByType(t.Context(), valueType)
    if nil != getByTypeErr {
        t.Fatalf("expected GetByType to resolve the same type HasType reported: %v", getByTypeErr)
    }

    scopeInstance := serviceContainer.NewScope()

    if false == scopeInstance.HasType(valueType) {
        t.Fatalf("expected the scope to answer the same way the container does")
    }

    _, scopeGetErr := scopeInstance.GetByType(t.Context(), valueType)
    if nil != scopeGetErr {
        t.Fatalf("expected the scope to resolve the type it reported: %v", scopeGetErr)
    }
}

func TestHasType_AnswersForTheValueTypeOfAScopeOverride(t *testing.T) {
    serviceContainer := NewContainer(ContainerConfig{})

    scopeInstance := serviceContainer.NewScope()

    overrideErr := scopeInstance.OverrideInstance("app.override", &hasTypeProbe{value: "override"}, OverrideOptions{})
    if nil != overrideErr {
        t.Fatalf("unexpected override error: %v", overrideErr)
    }

    if false == scopeInstance.HasType(reflect.TypeOf(hasTypeProbe{})) {
        t.Fatalf("expected the scope to answer for the value type of an installed override")
    }
}

func TestContainer_RegisterAndOverrideRefusedAfterClose(t *testing.T) {
    serviceContainer := NewContainer(ContainerConfig{})

    registerErr := serviceContainer.Register(
        "app.pre.close",
        func(resolver containercontract.Resolver) (*testService, error) {
            return &testService{Value: "alive"}, nil
        },
        RegisterOptions{},
    )
    if nil != registerErr {
        t.Fatalf("unexpected register error: %v", registerErr)
    }

    if closeErr := serviceContainer.CloseWithContext(context.Background()); nil != closeErr {
        t.Fatalf("unexpected close error: %v", closeErr)
    }

    lateRegisterErr := serviceContainer.Register(
        "app.post.close",
        func(resolver containercontract.Resolver) (*testService, error) {
            return &testService{Value: "late"}, nil
        },
        RegisterOptions{TypeRegistrationDisabled: true},
    )
    if nil == lateRegisterErr {
        t.Fatalf("expected the registration on a closed container to be refused")
    }

    lateOverrideErr := serviceContainer.OverrideProtectedInstance("app.pre.close", &testService{Value: "late"}, OverrideOptions{})
    if nil == lateOverrideErr {
        t.Fatalf("expected the override on a closed container to be refused")
    }
}

func TestContainer_OverrideTypeIncompatibleValueRefused(t *testing.T) {
    serviceContainer := NewContainer(ContainerConfig{})

    registerErr := serviceContainer.Register(
        "app.typed.override",
        func(resolver containercontract.Resolver) (*testService, error) {
            return &testService{Value: "real"}, nil
        },
        RegisterOptions{},
    )
    if nil != registerErr {
        t.Fatalf("unexpected register error: %v", registerErr)
    }

    overrideErr := serviceContainer.OverrideInstance("app.typed.override", "a plain string", OverrideOptions{})
    if nil == overrideErr {
        t.Fatalf("expected the type-incompatible override to be refused")
    }

    value, getErr := serviceContainer.GetByType(t.Context(), reflect.TypeOf((*testService)(nil)))
    if nil != getErr {
        t.Fatalf("unexpected get by type error: %v", getErr)
    }

    if _, isTyped := value.(*testService); false == isTyped {
        t.Fatalf("expected GetByType to keep answering with the registered type, got %T", value)
    }
}

func TestContainer_OverrideOfOneNameDoesNotAnswerAnotherServicesGetByType(t *testing.T) {
    serviceContainer := NewContainer(ContainerConfig{})

    interfaceRegisterErr := serviceContainer.Register(
        "app.poison.contract",
        func(resolver containercontract.Resolver) (testInterface, error) {
            return &testImplementation{name: "contract owner"}, nil
        },
        RegisterOptions{},
    )
    if nil != interfaceRegisterErr {
        t.Fatalf("unexpected register error: %v", interfaceRegisterErr)
    }

    concreteRegisterErr := serviceContainer.Register(
        "app.poison.concrete",
        func(resolver containercontract.Resolver) (*testImplementation, error) {
            return &testImplementation{name: "concrete owner"}, nil
        },
        RegisterOptions{},
    )
    if nil != concreteRegisterErr {
        t.Fatalf("unexpected register error: %v", concreteRegisterErr)
    }

    overrideErr := serviceContainer.OverrideProtectedInstance("app.poison.contract", &testImplementation{name: "override"}, OverrideOptions{})
    if nil != overrideErr {
        t.Fatalf("unexpected override error: %v", overrideErr)
    }

    concreteValue, concreteErr := serviceContainer.GetByType(t.Context(), reflect.TypeOf((*testImplementation)(nil)))
    if nil != concreteErr {
        t.Fatalf("unexpected get by type error: %v", concreteErr)
    }
    if implementation, isTyped := concreteValue.(*testImplementation); false == isTyped || "concrete owner" != implementation.name {
        t.Fatalf("expected the concrete service to keep answering its own type, got %#v", concreteValue)
    }

    contractValue, contractErr := serviceContainer.GetByType(t.Context(), reflect.TypeOf((*testInterface)(nil)).Elem())
    if nil != contractErr {
        t.Fatalf("unexpected get by type error: %v", contractErr)
    }
    if implementation, isTyped := contractValue.(*testImplementation); false == isTyped || "override" != implementation.name {
        t.Fatalf("expected the overridden name's own type to answer the override, got %#v", contractValue)
    }
}

func TestContainer_RegisterTypeIdentityKeyCollisionRefused(t *testing.T) {
    serviceContainer := NewContainer(ContainerConfig{})

    firstRegisterErr := serviceContainer.Register(
        "app.collision.alpha",
        localCollisionProviderFirst(),
        RegisterOptions{},
    )
    if nil != firstRegisterErr {
        t.Fatalf("unexpected register error: %v", firstRegisterErr)
    }

    secondRegisterErr := serviceContainer.Register(
        "app.collision.beta",
        localCollisionProviderSecond(),
        RegisterOptions{},
    )
    if nil == secondRegisterErr {
        t.Fatalf("expected the colliding identity key to be refused")
    }
}

func TestContainer_MustGetByType_AnswersAndNamesItsOwnFailure(t *testing.T) {
    serviceContainer := NewContainer(ContainerConfig{})

    registerErr := serviceContainer.Register(
        "app.typed",
        func(resolver containercontract.Resolver) (*testService, error) {
            return &testService{Value: "typed"}, nil
        },
        RegisterOptions{},
    )
    if nil != registerErr {
        t.Fatalf("unexpected register error: %v", registerErr)
    }

    value := serviceContainer.MustGetByType(t.Context(), reflect.TypeOf((*testService)(nil)))

    service, isService := value.(*testService)
    if false == isService || "typed" != service.Value {
        t.Fatalf("unexpected resolved value: %#v", value)
    }

    defer func() {
        recoveredValue := recover()
        if nil == recoveredValue {
            t.Fatalf("expected the missing type to panic")
        }

        recoveredErr, isError := recoveredValue.(error)
        if false == isError {
            t.Fatalf("expected an error panic value, got %#v", recoveredValue)
        }

        if "service type is not registered" != recoveredErr.Error() {
            t.Fatalf("unexpected panic message: %q", recoveredErr.Error())
        }

        melodyErr, isMelodyErr := recoveredValue.(*exception.Error)
        if false == isMelodyErr || nil == melodyErr {
            t.Fatalf("expected the original melody error to travel out whole, got %#v", recoveredValue)
        }

        typeContextValue, hasTypeContextValue := melodyErr.Context()["type"].(string)
        if false == hasTypeContextValue || "" == typeContextValue {
            t.Fatalf("expected the type written into the original failure's context, got %#v", melodyErr.Context())
        }
    }()

    _ = serviceContainer.MustGetByType(t.Context(), reflect.TypeOf((*testImplementation)(nil)))
}

func TestContainer_MustOverrideInstance_InstallsAndNamesItsOwnFailure(t *testing.T) {
    serviceContainer := NewContainer(ContainerConfig{})

    registerErr := serviceContainer.Register(
        "app.overridable",
        func(resolver containercontract.Resolver) (*testService, error) {
            return &testService{Value: "real"}, nil
        },
        RegisterOptions{},
    )
    if nil != registerErr {
        t.Fatalf("unexpected register error: %v", registerErr)
    }

    serviceContainer.MustOverrideInstance("app.overridable", &testService{Value: "installed"}, OverrideOptions{})

    value, getErr := serviceContainer.Get(t.Context(), "app.overridable")
    if nil != getErr {
        t.Fatalf("unexpected get error: %v", getErr)
    }

    service, isService := value.(*testService)
    if false == isService || "installed" != service.Value {
        t.Fatalf("expected the installed override to answer, got %#v", value)
    }

    defer func() {
        recoveredValue := recover()
        if nil == recoveredValue {
            t.Fatalf("expected the protected name to panic")
        }

        recoveredErr, isError := recoveredValue.(error)
        if false == isError {
            t.Fatalf("expected an error panic value, got %#v", recoveredValue)
        }

        if "failed to override service instance" != recoveredErr.Error() {
            t.Fatalf("unexpected panic message: %q", recoveredErr.Error())
        }
    }()

    serviceContainer.MustOverrideInstance("service.protected", &testService{Value: "installed"}, OverrideOptions{})
}

func TestContainer_OverrideInstance_ProtectedNameRefused(t *testing.T) {
    serviceContainer := NewContainer(ContainerConfig{})

    registerErr := serviceContainer.Register(
        "service.protected",
        func(resolver containercontract.Resolver) (*testService, error) {
            return &testService{Value: "framework"}, nil
        },
        RegisterOptions{},
    )
    if nil != registerErr {
        t.Fatalf("unexpected register error: %v", registerErr)
    }

    overrideErr := serviceContainer.OverrideInstance("service.protected", &testService{Value: "substitute"}, OverrideOptions{})
    if nil == overrideErr {
        t.Fatalf("expected the protected name to be refused by the unprotected override door")
    }

    if "service is protected and cannot be overridden" != overrideErr.Error() {
        t.Fatalf("unexpected refusal message: %q", overrideErr.Error())
    }

    protectedErr := serviceContainer.OverrideProtectedInstance("service.protected", &testService{Value: "substitute"}, OverrideOptions{})
    if nil != protectedErr {
        t.Fatalf("expected the protected door to admit the same name, got %v", protectedErr)
    }
}

func TestContainer_OverrideProtectedInstance_EmptyNameRefused(t *testing.T) {
    serviceContainer := NewContainer(ContainerConfig{})

    overrideErr := serviceContainer.OverrideProtectedInstance("", &testService{Value: "installed"}, OverrideOptions{})
    if nil == overrideErr {
        t.Fatalf("expected an empty name to be refused")
    }

    if "service name is empty in override instance" != overrideErr.Error() {
        t.Fatalf("unexpected refusal message: %q", overrideErr.Error())
    }
}

func TestContainer_OverrideProtectedInstance_NilValueRefusedInBothSpellings(t *testing.T) {
    serviceContainer := NewContainer(ContainerConfig{})

    registerErr := serviceContainer.Register(
        "app.overridable",
        func(resolver containercontract.Resolver) (*testService, error) {
            return &testService{Value: "real"}, nil
        },
        RegisterOptions{},
    )
    if nil != registerErr {
        t.Fatalf("unexpected register error: %v", registerErr)
    }

    untypedErr := serviceContainer.OverrideProtectedInstance("app.overridable", nil, OverrideOptions{})
    if nil == untypedErr {
        t.Fatalf("expected an untyped nil override to be refused")
    }

    if "value is nil in override instance" != untypedErr.Error() {
        t.Fatalf("unexpected refusal message: %q", untypedErr.Error())
    }

    var typedNil *testService

    typedErr := serviceContainer.OverrideProtectedInstance("app.overridable", typedNil, OverrideOptions{})
    if nil == typedErr {
        t.Fatalf("expected a typed nil override to be refused")
    }

    if "value is nil in override instance" != typedErr.Error() {
        t.Fatalf("unexpected refusal message: %q", typedErr.Error())
    }
}

func TestContainer_OverrideProtectedInstance_UnregisteredNameRefused(t *testing.T) {
    serviceContainer := NewContainer(ContainerConfig{})

    overrideErr := serviceContainer.OverrideProtectedInstance("app.never.declared", &testService{Value: "installed"}, OverrideOptions{})
    if nil == overrideErr {
        t.Fatalf("expected an override of an unregistered name to be refused")
    }

    if "service not registered in container" != overrideErr.Error() {
        t.Fatalf("unexpected refusal message: %q", overrideErr.Error())
    }
}

func TestContainer_Register_RefusesADuplicateName(t *testing.T) {
    serviceContainer := NewContainer(ContainerConfig{})

    firstErr := serviceContainer.Register(
        "app.thing",
        func(resolver containercontract.Resolver) (*testService, error) {
            return &testService{Value: "first"}, nil
        },
        RegisterOptions{},
    )
    if nil != firstErr {
        t.Fatalf("unexpected register error: %v", firstErr)
    }

    secondErr := serviceContainer.Register(
        "app.thing",
        func(resolver containercontract.Resolver) (*testService, error) {
            return &testService{Value: "second"}, nil
        },
        RegisterOptions{TypeRegistrationDisabled: true},
    )
    if nil == secondErr {
        t.Fatalf("expected the duplicate name to be refused")
    }

    if "service already registered" != secondErr.Error() {
        t.Fatalf("unexpected refusal message: %q", secondErr.Error())
    }

    if false == errors.Is(secondErr, ErrServiceIdAlreadyRegistered) {
        t.Fatalf("expected a duplicate name cause, got %v", secondErr)
    }
}

func TestContainer_RegisterType_StrictDuplicateTypeRefused(t *testing.T) {
    serviceContainer := NewContainer(ContainerConfig{})

    firstErr := serviceContainer.Register(
        "app.first",
        func(resolver containercontract.Resolver) (*testService, error) {
            return &testService{Value: "first"}, nil
        },
        RegisterOptions{},
    )
    if nil != firstErr {
        t.Fatalf("unexpected register error: %v", firstErr)
    }

    strictErr := serviceContainer.Register(
        "app.second",
        func(resolver containercontract.Resolver) (*testService, error) {
            return &testService{Value: "second"}, nil
        },
        RegisterOptions{},
    )
    if nil == strictErr {
        t.Fatalf("expected the strict duplicate type to be refused")
    }

    if "service type already registered" != strictErr.Error() {
        t.Fatalf("unexpected refusal message: %q", strictErr.Error())
    }

    if false == errors.Is(strictErr, ErrServiceTypeAlreadyRegistered) {
        t.Fatalf("expected a duplicate type cause, got %v", strictErr)
    }

    lenientErr := serviceContainer.Register(
        "app.third",
        func(resolver containercontract.Resolver) (*testService, error) {
            return &testService{Value: "third"}, nil
        },
        RegisterOptions{TypeRegistrationRelaxed: true},
    )
    if nil != lenientErr {
        t.Fatalf("expected a non-strict registration to share the type, got %v", lenientErr)
    }
}

func TestContainer_Names_ListsTheDeclaredContainerNamesSorted(t *testing.T) {
    serviceContainer := NewContainer(ContainerConfig{})

    if 0 != len(serviceContainer.Names()) {
        t.Fatalf("expected a fresh container to declare no names, got %v", serviceContainer.Names())
    }

    registerErr := serviceContainer.Register(
        "app.zebra",
        func(resolver containercontract.Resolver) (*testService, error) {
            return &testService{Value: "zebra"}, nil
        },
        RegisterOptions{},
    )
    if nil != registerErr {
        t.Fatalf("unexpected register error: %v", registerErr)
    }

    registerErr = serviceContainer.Register(
        "app.alpaca",
        func(resolver containercontract.Resolver) (*testImplementation, error) {
            return &testImplementation{name: "alpaca"}, nil
        },
        RegisterOptions{},
    )
    if nil != registerErr {
        t.Fatalf("unexpected register error: %v", registerErr)
    }

    registerScopedErr := serviceContainer.RegisterScoped(
        "app.scoped.mole",
        func(resolver containercontract.Resolver) (*collisionalpha.Bus, error) {
            return &collisionalpha.Bus{Region: "mole"}, nil
        },
        RegisterOptions{},
    )
    if nil != registerScopedErr {
        t.Fatalf("unexpected scoped register error: %v", registerScopedErr)
    }

    serviceNames := serviceContainer.Names()

    if 2 != len(serviceNames) {
        t.Fatalf("expected only the two container registrations, got %v", serviceNames)
    }

    if "app.alpaca" != serviceNames[0] || "app.zebra" != serviceNames[1] {
        t.Fatalf("expected the names sorted so the listing is stable between runs, got %v", serviceNames)
    }
}

func TestContainer_HasAndHasType_AnswerFalseForTheEmptyNameAndTheNilType(t *testing.T) {
    serviceContainer := NewContainer(ContainerConfig{})

    registerErr := serviceContainer.Register(
        "app.thing",
        func(resolver containercontract.Resolver) (*testService, error) {
            return &testService{Value: "thing"}, nil
        },
        RegisterOptions{},
    )
    if nil != registerErr {
        t.Fatalf("unexpected register error: %v", registerErr)
    }

    if true == serviceContainer.Has("") {
        t.Fatalf("expected the empty name to be absent")
    }

    if true == serviceContainer.HasType(nil) {
        t.Fatalf("expected the nil type to be absent")
    }

    if false == serviceContainer.Has("app.thing") {
        t.Fatalf("expected the declared name to be present")
    }

    if false == serviceContainer.HasType(reflect.TypeOf((*testService)(nil))) {
        t.Fatalf("expected the declared type to be present")
    }
}

func TestContainerOverride_AcceptsAValueTypedOverrideForAValueTypedService(t *testing.T) {
    serviceContainer := NewContainer(ContainerConfig{})

    registerErr := serviceContainer.Register(
        "app.label",
        func(resolver containercontract.Resolver) (string, error) {
            return "built", nil
        },
        RegisterOptions{},
    )
    if nil != registerErr {
        t.Fatalf("unexpected register error: %v", registerErr)
    }

    if overrideErr := serviceContainer.OverrideProtectedInstance("app.label", "overridden", OverrideOptions{}); nil != overrideErr {
        t.Fatalf("expected the value-typed override to be accepted, got %v", overrideErr)
    }

    if "overridden" != serviceContainer.MustGet(t.Context(), "app.label") {
        t.Fatalf("expected the override to answer the name")
    }
}

type containerOverrideOutsideValue struct{}

func TestContainerOverride_RefusesAValueTheRegisteredTypeCannotHold(t *testing.T) {
    serviceContainer := NewContainer(ContainerConfig{})

    registerErr := serviceContainer.Register(
        "app.greeter",
        func(resolver containercontract.Resolver) (fitsProbeGreeter, error) {
            return &fitsProbeImplementer{}, nil
        },
        RegisterOptions{},
    )
    if nil != registerErr {
        t.Fatalf("unexpected register error: %v", registerErr)
    }

    overrideErr := serviceContainer.OverrideProtectedInstance("app.greeter", &containerOverrideOutsideValue{}, OverrideOptions{})
    if nil == overrideErr {
        t.Fatalf("expected the unassignable override to be refused")
    }

    if false == strings.Contains(overrideErr.Error(), "override value is not assignable to the registered service type") {
        t.Fatalf("expected the assignability refusal, got %q", overrideErr.Error())
    }
}

func TestServiceDescriptions_DescribesBothLifetimesWithoutBuilding(t *testing.T) {
    buildCount := 0

    instance := NewContainer(ContainerConfig{})

    instance.MustRegister(
        "described.container",
        func(resolver containercontract.Resolver) (string, error) {
            buildCount = buildCount + 1

            return "built value", nil
        },
        RegisterOptions{},
    )

    instance.MustRegisterScoped(
        "described.scoped",
        func(resolver containercontract.Resolver) (int, error) {
            buildCount = buildCount + 1

            return 7, nil
        },
        RegisterOptions{},
    )

    reporter, ok := instance.(interface {
        ServiceDescriptions() []containercontract.ServiceDescription
    })
    if false == ok {
        t.Fatalf("expected the container to describe its registrations")
    }

    descriptionByName := map[string]containercontract.ServiceDescription{}
    for _, description := range reporter.ServiceDescriptions() {
        descriptionByName[description.Name] = description
    }

    if 0 != buildCount {
        t.Fatalf("expected the descriptions to run no provider, ran %d times", buildCount)
    }

    containerDescription, exists := descriptionByName["described.container"]
    if false == exists || containercontract.ServiceLifetimeContainer != containerDescription.Lifetime {
        t.Fatalf("expected the container-lifetime description, got %+v", containerDescription)
    }
    if true == containerDescription.IsBuilt || "string" != containerDescription.TypeName {
        t.Fatalf("expected the unbuilt declared type, got %+v", containerDescription)
    }

    scopedDescription, exists := descriptionByName["described.scoped"]
    if false == exists || containercontract.ServiceLifetimeScoped != scopedDescription.Lifetime || "int" != scopedDescription.TypeName {
        t.Fatalf("expected the scoped description with its declared type, got %+v", scopedDescription)
    }

    if _, getErr := instance.Get(t.Context(), "described.container"); nil != getErr {
        t.Fatalf("unexpected build error: %v", getErr)
    }

    describedBuiltService := false
    for _, description := range reporter.ServiceDescriptions() {
        if "described.container" != description.Name {
            continue
        }

        describedBuiltService = true
        if false == description.IsBuilt || "string" != description.TypeName {
            t.Fatalf("expected the built service to be described as built, got %+v", description)
        }
    }

    if false == describedBuiltService {
        t.Fatalf("expected the built service to be described at all, got %+v", reporter.ServiceDescriptions())
    }
}

func TestContainer_MustGet_PassesTheOriginalMelodyErrorThroughWhole(t *testing.T) {
    serviceContainer := NewContainer(ContainerConfig{})

    registerErr := serviceContainer.Register(
        "app.must.get.failure",
        func(resolver containercontract.Resolver) (*testService, error) {
            return nil, exception.NewError(
                "the provider refused",
                map[string]any{
                    "detail": "kept",
                },
                nil,
            )
        },
        RegisterOptions{},
    )
    if nil != registerErr {
        t.Fatalf("unexpected register error: %v", registerErr)
    }

    defer func() {
        recoveredValue := recover()
        if nil == recoveredValue {
            t.Fatalf("expected the failing provider to panic through MustGet")
        }

        melodyErr, isMelodyErr := recoveredValue.(*exception.Error)
        if false == isMelodyErr || nil == melodyErr {
            t.Fatalf("expected the original melody error to travel out whole, got %#v", recoveredValue)
        }

        if "the provider refused" != melodyErr.Message() {
            t.Fatalf("expected the original message to survive, got %q", melodyErr.Message())
        }

        if "kept" != melodyErr.Context()["detail"] {
            t.Fatalf("expected the original context to survive, got %#v", melodyErr.Context())
        }

        serviceNameContextValue, hasServiceNameContextValue := melodyErr.Context()["serviceName"].(string)
        if false == hasServiceNameContextValue || "" == serviceNameContextValue {
            t.Fatalf("expected the service name written into the original failure's context, got %#v", melodyErr.Context())
        }
    }()

    _ = serviceContainer.MustGet(t.Context(), "app.must.get.failure")
}

/* a field, so two instances are two allocations: every zero-size allocation shares one address */
type wavesTypedProbe struct{ label string }

func (instance *wavesTypedProbe) CloseWithContext(closeContext context.Context) error { return nil }

func TestContainer_Register_AdmitsAForwardDeclarationTheVerificationChecks(t *testing.T) {
    serviceContainer := NewContainer(ContainerConfig{})

    registerErr := serviceContainer.Register(
        "app.late",
        func(resolver containercontract.Resolver) (*wavesTypedProbe, error) { return &wavesTypedProbe{}, nil },
        RegisterOptions{TypeRegistrationDisabled: true, TeardownDependencyNames: []string{"app.missing"}},
    )
    if nil != registerErr {
        t.Fatalf("expected the forward declaration to be admitted, got %v", registerErr)
    }

    if verifyErr := serviceContainer.(declaredTeardownVerifier).VerifyDeclaredTeardownDependencies(); false == errors.Is(verifyErr, ErrTeardownDependencyWasNeverRegistered) {
        t.Fatalf("expected the verification to refuse the declaration nothing answers, got %v", verifyErr)
    }

    serviceContainer.MustRegister(
        "app.missing",
        func(resolver containercontract.Resolver) (*wavesTypedProbe, error) { return &wavesTypedProbe{}, nil },
        RegisterOptions{TypeRegistrationDisabled: true},
    )

    verifyDeclaredTeardownDependencies(t, serviceContainer)
}

func TestContainer_Register_AdmitsADeclaredDependencyOnARegisteredService(t *testing.T) {
    serviceContainer := NewContainer(ContainerConfig{})

    if registerErr := serviceContainer.Register(
        "app.store",
        func(resolver containercontract.Resolver) (*wavesTypedProbe, error) { return &wavesTypedProbe{}, nil },
        RegisterOptions{TypeRegistrationDisabled: true},
    ); nil != registerErr {
        t.Fatalf("unexpected register error: %v", registerErr)
    }

    verifyDeclaredTeardownDependencies(t, serviceContainer)

    if registerErr := serviceContainer.Register(
        "app.late",
        func(resolver containercontract.Resolver) (*wavesTypedProbe, error) { return &wavesTypedProbe{}, nil },
        RegisterOptions{TypeRegistrationDisabled: true, TeardownDependencyNames: []string{"app.store"}},
    ); nil != registerErr {
        t.Fatalf("expected the late declaration on a registered service to be admitted, got %v", registerErr)
    }

    buildEveryRegisteredService(t, serviceContainer, "app.store", "app.late")

    entries := serviceContainer.(interface {
        TeardownPlan() []containercontract.TeardownPlanEntry
    }).TeardownPlan()

    storePlanned := false

    for _, entry := range entries {
        if "service:app.store" != entry.NodeKey {
            continue
        }

        storePlanned = true

        if 1 != entry.WaveIndex {
            t.Fatalf("expected the late declaration to order the store one wave past its dependent, got %+v", entries)
        }
    }

    if false == storePlanned {
        t.Fatalf("expected the store in the plan, got %+v", entries)
    }
}

func TestContainer_Register_RefusesASecondRegistrationUnderADeclaredType(t *testing.T) {
    serviceContainer := NewContainer(ContainerConfig{})

    if registerErr := serviceContainer.Register(
        "app.declarer",
        func(resolver containercontract.Resolver) (*closeOrderServiceA, error) { return &closeOrderServiceA{}, nil },
        RegisterOptions{TypeRegistrationDisabled: true, TeardownDependencyTypes: []reflect.Type{reflect.TypeFor[*wavesTypedProbe]()}},
    ); nil != registerErr {
        t.Fatalf("unexpected register error: %v", registerErr)
    }

    if registerErr := serviceContainer.Register(
        "app.first",
        func(resolver containercontract.Resolver) (*wavesTypedProbe, error) { return &wavesTypedProbe{}, nil },
        RegisterOptions{TypeRegistrationRelaxed: true},
    ); nil != registerErr {
        t.Fatalf("unexpected register error: %v", registerErr)
    }

    verifyDeclaredTeardownDependencies(t, serviceContainer)

    registerErr := serviceContainer.Register(
        "app.second",
        func(resolver containercontract.Resolver) (*wavesTypedProbe, error) { return &wavesTypedProbe{}, nil },
        RegisterOptions{TypeRegistrationRelaxed: true},
    )

    if false == errors.Is(registerErr, ErrTeardownDependencyTypeIsAmbiguous) {
        t.Fatalf("expected the second registration under the declared type to be refused as ambiguous, got %v", registerErr)
    }

    buildEveryRegisteredService(t, serviceContainer, "app.declarer", "app.first")

    entries := serviceContainer.(interface {
        TeardownPlan() []containercontract.TeardownPlanEntry
    }).TeardownPlan()

    firstPlanned := false

    for _, entry := range entries {
        if "service:app.first" != entry.NodeKey {
            continue
        }

        firstPlanned = true

        if 1 != entry.WaveIndex {
            t.Fatalf("expected the declaration to keep ordering the one service the type names, got %+v", entries)
        }
    }

    if false == firstPlanned {
        t.Fatalf("expected the first service in the plan, got %+v", entries)
    }
}

func TestContainer_OverrideProtectedInstance_WavesRecordsWhatTheOverrideHolds(t *testing.T) {
    serviceContainer := NewContainer(ContainerConfig{})

    recorder := &closeOrderRecorder{mutex: &sync.Mutex{}, closeSequence: &[]string{}}
    held := &closeOrderServiceB{recorder: recorder}

    if registerErr := serviceContainer.Register(
        "app.held",
        func(resolver containercontract.Resolver) (*closeOrderServiceB, error) { return held, nil },
        RegisterOptions{TypeRegistrationDisabled: true},
    ); nil != registerErr {
        t.Fatalf("unexpected register error: %v", registerErr)
    }

    if registerErr := serviceContainer.Register(
        "app.holder",
        func(resolver containercontract.Resolver) (*capturingHolder, error) { return &capturingHolder{recorder: recorder}, nil },
        RegisterOptions{TypeRegistrationDisabled: true},
    ); nil != registerErr {
        t.Fatalf("unexpected register error: %v", registerErr)
    }

    buildEveryRegisteredService(t, serviceContainer, "app.held", "app.holder")

    if overrideErr := serviceContainer.OverrideProtectedInstance("app.holder", &capturingHolder{recorder: recorder, held: held}, OverrideOptions{}); nil != overrideErr {
        t.Fatalf("unexpected override error: %v", overrideErr)
    }

    entries := serviceContainer.(interface {
        TeardownPlan() []containercontract.TeardownPlanEntry
    }).TeardownPlan()

    heldPlanned := false

    for _, entry := range entries {
        if "service:app.held" != entry.NodeKey {
            continue
        }

        heldPlanned = true

        if 1 != entry.WaveIndex {
            t.Fatalf("expected the held service to be one wave past the override holding it, got %+v", entries)
        }
    }

    if false == heldPlanned {
        t.Fatalf("expected the held service in the plan, got %+v", entries)
    }
}

func TestContainer_OverrideProtectedInstance_ReplacesTheRecordOfTheValueItEvicted(t *testing.T) {
    serviceContainer := NewContainer(ContainerConfig{})

    recorder := &closeOrderRecorder{mutex: &sync.Mutex{}, closeSequence: &[]string{}}
    held := &closeOrderServiceB{recorder: recorder}

    if registerErr := serviceContainer.Register(
        "app.held",
        func(resolver containercontract.Resolver) (*closeOrderServiceB, error) { return held, nil },
        RegisterOptions{TypeRegistrationDisabled: true},
    ); nil != registerErr {
        t.Fatalf("unexpected register error: %v", registerErr)
    }

    if registerErr := serviceContainer.Register(
        "app.holder",
        func(resolver containercontract.Resolver) (*capturingHolder, error) { return &capturingHolder{recorder: recorder, held: held}, nil },
        RegisterOptions{TypeRegistrationDisabled: true},
    ); nil != registerErr {
        t.Fatalf("unexpected register error: %v", registerErr)
    }

    buildEveryRegisteredService(t, serviceContainer, "app.held", "app.holder")

    if overrideErr := serviceContainer.OverrideProtectedInstance("app.holder", &capturingHolder{recorder: recorder}, OverrideOptions{}); nil != overrideErr {
        t.Fatalf("unexpected override error: %v", overrideErr)
    }

    entries := serviceContainer.(interface {
        TeardownPlan() []containercontract.TeardownPlanEntry
    }).TeardownPlan()

    holderPlanned := false

    for _, entry := range entries {
        if "service:app.holder" != entry.NodeKey {
            continue
        }

        holderPlanned = true

        if 0 != len(entry.Dependencies) {
            t.Fatalf("expected the evicted value's record to go with it, got %+v", entries)
        }
    }

    if false == holderPlanned {
        t.Fatalf("expected the holder in the plan, got %+v", entries)
    }
}

func TestContainer_OverrideProtectedInstance_WavesReleasesTheMemoOfTheValueItEvicted(t *testing.T) {
    serviceContainer := NewContainer(ContainerConfig{})

    serviceContainer.MustRegister(
        "app.holder",
        func(_ containercontract.Resolver) (*capturingHolder, error) { return &capturingHolder{}, nil },
        RegisterOptions{TypeRegistrationDisabled: true},
    )

    first := &capturingHolder{held: &closeOrderServiceB{}}

    if overrideErr := serviceContainer.OverrideProtectedInstance("app.holder", first, OverrideOptions{}); nil != overrideErr {
        t.Fatalf("unexpected override error: %v", overrideErr)
    }

    firstKey, _ := pointerKeyOf(first)

    concrete := serviceContainer.(*container)

    concrete.mutex.RLock()
    _, memoised := concrete.heldIdentitiesByValue[firstKey]
    concrete.mutex.RUnlock()

    if false == memoised {
        t.Fatalf("expected the installed value's walk memoised while it is installed")
    }

    if overrideErr := serviceContainer.OverrideProtectedInstance("app.holder", &capturingHolder{held: &closeOrderServiceB{}}, OverrideOptions{}); nil != overrideErr {
        t.Fatalf("unexpected override error: %v", overrideErr)
    }

    concrete.mutex.RLock()
    _, stillMemoised := concrete.heldIdentitiesByValue[firstKey]
    concrete.mutex.RUnlock()

    if true == stillMemoised {
        t.Fatalf("expected the evicted value's memo released with it")
    }
}

func TestContainer_Register_AdmitsADeclaredDependencyOnARegisteredType(t *testing.T) {
    serviceContainer := NewContainer(ContainerConfig{})

    serviceContainer.MustRegister(
        "app.pool",
        func(_ containercontract.Resolver) (*sharedPoolService, error) { return &sharedPoolService{label: "pool"}, nil },
        RegisterOptions{},
    )

    verifyDeclaredTeardownDependencies(t, serviceContainer)

    if registerErr := serviceContainer.Register(
        "app.declarer",
        func(_ containercontract.Resolver) (*poolDeclarerService, error) { return &poolDeclarerService{label: "declarer"}, nil },
        RegisterOptions{TeardownDependencyTypes: []reflect.Type{reflect.TypeFor[*sharedPoolService]()}},
    ); nil != registerErr {
        t.Fatalf("expected the declaration on a registered type admitted, got %v", registerErr)
    }

    MustFromResolver[*poolDeclarerService](t.Context(), serviceContainer, "app.declarer")
    MustFromResolver[*sharedPoolService](t.Context(), serviceContainer, "app.pool")

    declarerPlanned := false

    for _, entry := range serviceContainer.(interface {
        TeardownPlan() []containercontract.TeardownPlanEntry
    }).TeardownPlan() {
        if "service:app.declarer" != entry.NodeKey {
            continue
        }

        declarerPlanned = true

        if 1 != len(entry.Dependencies) || "service:app.pool" != entry.Dependencies[0] {
            t.Fatalf("expected the declared type edge in the plan, got %+v", entry)
        }
    }

    if false == declarerPlanned {
        t.Fatalf("expected the declarer in the plan")
    }
}

func TestContainer_AcceptsTheCompositeTwinsOfTwoPackages(t *testing.T) {
    serviceContainer := NewContainer(ContainerConfig{})

    MustRegister[func(collisionalpha.Bus)](serviceContainer, "app.twin.alpha", func(resolver containercontract.Resolver) (func(collisionalpha.Bus), error) {
        return func(collisionalpha.Bus) {}, nil
    }, RegisterOptions{})

    if registerErr := serviceContainer.Register(
        "app.twin.beta",
        func(resolver containercontract.Resolver) (func(collisionbeta.Bus), error) {
            return func(collisionbeta.Bus) {}, nil
        },
        RegisterOptions{},
    ); nil != registerErr {
        t.Fatalf("expected the other package's twin to be registered, got %v", registerErr)
    }

    MustRegister[*typedNodeProbeService](serviceContainer, "app.dependent", func(resolver containercontract.Resolver) (*typedNodeProbeService, error) {
        return &typedNodeProbeService{label: "dependent"}, nil
    }, RegisterOptions{TeardownDependencyTypes: []reflect.Type{reflect.TypeFor[func(collisionalpha.Bus)]()}})

    MustFromResolver[func(collisionalpha.Bus)](t.Context(), serviceContainer, "app.twin.alpha")
    MustFromResolver[func(collisionbeta.Bus)](t.Context(), serviceContainer, "app.twin.beta")
    MustFromResolver[*typedNodeProbeService](t.Context(), serviceContainer, "app.dependent")

    for _, entry := range serviceContainer.(teardownPlanner).TeardownPlan() {
        if "service:app.dependent" != entry.NodeKey {
            continue
        }

        if 1 != len(entry.Dependencies) || "service:app.twin.alpha" != entry.Dependencies[0] {
            t.Fatalf("expected the declaration to order against its own type's service only, got %v", entry.Dependencies)
        }

        return
    }

    t.Fatalf("expected the plan to list the dependent")
}

func TestContainer_DeclaredCompositeTypeDoesNotBindToTheOtherPackagesTwin(t *testing.T) {
    registerTwin := func(serviceContainer containercontract.Container) {
        MustRegister[func(collisionbeta.Bus)](serviceContainer, "app.twin.beta", func(resolver containercontract.Resolver) (func(collisionbeta.Bus), error) {
            return func(collisionbeta.Bus) {}, nil
        }, RegisterOptions{})
    }

    registerDependent := func(serviceContainer containercontract.Container) {
        MustRegister[*typedNodeProbeService](serviceContainer, "app.dependent", func(resolver containercontract.Resolver) (*typedNodeProbeService, error) {
            return &typedNodeProbeService{label: "dependent"}, nil
        }, RegisterOptions{TeardownDependencyTypes: []reflect.Type{reflect.TypeFor[func(collisionalpha.Bus)]()}})
    }

    for name, register := range map[string]func(serviceContainer containercontract.Container){
        "twin first": func(serviceContainer containercontract.Container) {
            registerTwin(serviceContainer)
            registerDependent(serviceContainer)
        },
        "declaration first": func(serviceContainer containercontract.Container) {
            registerDependent(serviceContainer)
            registerTwin(serviceContainer)
        },
    } {
        t.Run(name, func(t *testing.T) {
            serviceContainer := NewContainer(ContainerConfig{})
            register(serviceContainer)

            MustFromResolver[func(collisionbeta.Bus)](t.Context(), serviceContainer, "app.twin.beta")
            MustFromResolver[*typedNodeProbeService](t.Context(), serviceContainer, "app.dependent")

            for _, entry := range serviceContainer.(teardownPlanner).TeardownPlan() {
                if "service:app.dependent" == entry.NodeKey && 0 != len(entry.Dependencies) {
                    t.Fatalf("expected the declaration to order nothing, got %v", entry.Dependencies)
                }
            }

            if verifyErr := serviceContainer.(declaredTeardownVerifier).VerifyDeclaredTeardownDependencies(); false == errors.Is(verifyErr, ErrTeardownDependencyWasNeverRegistered) {
                t.Fatalf("expected the verification to refuse the declaration, got %v", verifyErr)
            }
        })
    }
}

func TestContainer_DeclaredTypeEdgeBindsOnlyToTheTypeItDeclares(t *testing.T) {
    serviceContainer := NewContainer(ContainerConfig{})

    MustRegister[func(collisionbeta.Bus)](serviceContainer, "app.twin.beta", func(resolver containercontract.Resolver) (func(collisionbeta.Bus), error) {
        return func(collisionbeta.Bus) {}, nil
    }, RegisterOptions{})

    MustRegister[*typedNodeProbeService](serviceContainer, "app.dependent", func(resolver containercontract.Resolver) (*typedNodeProbeService, error) {
        return &typedNodeProbeService{label: "dependent"}, nil
    }, RegisterOptions{TeardownDependencyTypes: []reflect.Type{reflect.TypeFor[func(collisionalpha.Bus)]()}})

    containerInstance := serviceContainer.(*container)

    containerInstance.mutex.Lock()
    declaredKey := strings.TrimPrefix(containerInstance.declaredTeardownEdges[0].dependencyNodeKey, containerTypeNodeKeyPrefix)
    otherType := canonicalServiceType(reflect.TypeOf(func(collisionbeta.Bus) {}))
    containerInstance.typeIdentityKeyToType[declaredKey] = otherType
    otherNames := containerInstance.typeRegistrationNamesByType[otherType]
    expanded := containerInstance.expandedDeclaredTypeEdgesLocked()
    containerInstance.mutex.Unlock()

    if 1 != len(otherNames) {
        t.Fatalf("expected the other type to name its one service, which is what makes this test able to see a binding, got %v", otherNames)
    }

    if 0 != len(expanded) {
        t.Fatalf("expected the declaration not to expand onto another type's service, got %v", expanded)
    }

    if verifyErr := serviceContainer.(declaredTeardownVerifier).VerifyDeclaredTeardownDependencies(); false == errors.Is(verifyErr, ErrTeardownDependencyWasNeverRegistered) {
        t.Fatalf("expected the verification to refuse the declaration, got %v", verifyErr)
    }
}

func TestContainer_RefuseDependencyRing_FoldsATypeOntoItsOneName(t *testing.T) {
    serviceContainer := NewContainer(ContainerConfig{}).(*container)
    serviceContainer.MustRegister("app.first", func(_ containercontract.Resolver) (*closeOrderServiceA, error) { return &closeOrderServiceA{}, nil }, RegisterOptions{})
    serviceContainer.MustRegister("app.second", func(_ containercontract.Resolver) (*closeOrderServiceB, error) { return &closeOrderServiceB{}, nil }, RegisterOptions{})

    serviceContainer.mutex.Lock()
    defer serviceContainer.mutex.Unlock()

    secondTypeKey := containerTypeNodeKey(reflect.TypeFor[*closeOrderServiceB]())
    serviceContainer.registerDependencyLocked("service:app.first", secondTypeKey)

    if ringErr := serviceContainer.refuseDependencyRingLocked("service:app.second", "service:app.first"); false == errors.Is(ringErr, ErrCircularDependency) {
        t.Fatalf("expected the name edge closing a ring through the type edge refused, got %v", ringErr)
    }

    if ringErr := serviceContainer.refuseDependencyRingLocked(secondTypeKey, "service:app.second"); nil != ringErr {
        t.Fatalf("expected an edge folding onto itself admitted, got %v", ringErr)
    }

    if ringErr := serviceContainer.refuseDependencyRingLocked("service:app.first", "service:app.second"); nil != ringErr {
        t.Fatalf("expected an edge closing no ring admitted, got %v", ringErr)
    }
}

func TestContainer_OverrideDoors_RefuseClosedWithScopeNamingTheField(t *testing.T) {
    findRefusal := func(err error) *exception.Error {
        for currentErr := err; nil != currentErr; currentErr = errors.Unwrap(currentErr) {
            var currentError *exception.Error
            if true == errors.As(currentErr, &currentError) && "the container has no scope to close an override with" == currentError.Message() {
                return currentError
            }
        }

        return nil
    }

    recoverRefusal := func(callback func()) (refusal *exception.Error) {
        defer func() {
            recoveredErr, isError := recover().(error)
            if true == isError {
                refusal = findRefusal(recoveredErr)
            }
        }()

        callback()

        return nil
    }

    closedWithScope := OverrideOptions{ClosedWithScope: true}

    for _, testCase := range []struct {
        name     string
        override func(serviceContainer containercontract.Container) *exception.Error
    }{
        {name: "OverrideInstance", override: func(serviceContainer containercontract.Container) *exception.Error {
            return findRefusal(serviceContainer.OverrideInstance("app.overridable", &testService{Value: "installed"}, closedWithScope))
        }},
        {name: "MustOverrideInstance", override: func(serviceContainer containercontract.Container) *exception.Error {
            return recoverRefusal(func() {
                serviceContainer.MustOverrideInstance("app.overridable", &testService{Value: "installed"}, closedWithScope)
            })
        }},
        {name: "OverrideProtectedInstance", override: func(serviceContainer containercontract.Container) *exception.Error {
            return findRefusal(serviceContainer.OverrideProtectedInstance("app.overridable", &testService{Value: "installed"}, closedWithScope))
        }},
        {name: "MustOverrideProtectedInstance", override: func(serviceContainer containercontract.Container) *exception.Error {
            return recoverRefusal(func() {
                serviceContainer.MustOverrideProtectedInstance("app.overridable", &testService{Value: "installed"}, closedWithScope)
            })
        }},
    } {
        t.Run(testCase.name, func(t *testing.T) {
            serviceContainer := NewContainer(ContainerConfig{})

            serviceContainer.MustRegister(
                "app.overridable",
                func(resolver containercontract.Resolver) (*testService, error) {
                    return &testService{Value: "real"}, nil
                },
                RegisterOptions{},
            )

            refusal := testCase.override(serviceContainer)
            if nil == refusal {
                t.Fatalf("expected ClosedWithScope refused on the container")
            }

            if "OverrideOptions.ClosedWithScope" != refusal.Context()["field"] || "app.overridable" != refusal.Context()["serviceName"] {
                t.Fatalf("expected the refusal to name the field and the service, got %v", refusal.Context())
            }

            value := serviceContainer.MustGet(t.Context(), "app.overridable")
            if service, isService := value.(*testService); false == isService || "real" != service.Value {
                t.Fatalf("expected nothing installed by the refused override, got %#v", value)
            }

            if overrideErr := serviceContainer.OverrideProtectedInstance("app.overridable", &testService{Value: "installed"}, OverrideOptions{}); nil != overrideErr {
                t.Fatalf("expected the zero options to install, got %v", overrideErr)
            }
        })
    }
}

func TestNewContainer_ResolvesTheCreationWaitersBound(t *testing.T) {
    defaulted := NewContainer(ContainerConfig{}).(*container)
    if false != defaulted.creationWaiters.Unlimited || DefaultCreationWaiters != defaulted.creationWaiters.Value || 1024 != DefaultCreationWaiters {
        t.Fatalf("expected a left-out bound to resolve to 1,024, got %+v", defaulted.creationWaiters)
    }

    given := NewContainer(ContainerConfig{CreationWaiters: bound.Of(1)}).(*container)
    if 1 != given.creationWaiters.Value {
        t.Fatalf("expected the minimum of 1 to be admitted, got %+v", given.creationWaiters)
    }

    unlimited := NewContainer(ContainerConfig{CreationWaiters: bound.UnlimitedCount()}).(*container)
    if false == unlimited.creationWaiters.Unlimited {
        t.Fatalf("expected unlimited to be admitted, got %+v", unlimited.creationWaiters)
    }
}

func TestNewContainer_RefusesACreationWaitersBoundBelowOneNamingTheField(t *testing.T) {
    defer func() {
        recoveredErr, isError := recover().(error)
        if false == isError || "the limit is below its minimum" != recoveredErr.Error() {
            t.Fatalf("expected the bound below its minimum to be refused, got %v", recoveredErr)
        }

        if "ContainerConfig.CreationWaiters" != exception.LogContext(recoveredErr, exception.LogContextOptions{})["field"] {
            t.Fatalf("expected the refusal to name ContainerConfig.CreationWaiters, got %v", exception.LogContext(recoveredErr, exception.LogContextOptions{}))
        }
    }()

    NewContainer(ContainerConfig{CreationWaiters: bound.Of(0)})
}

func TestNewContainer_ResolvesTheScopeTeardownTimeout(t *testing.T) {
    defaulted := NewContainer(ContainerConfig{}).(*container)
    if false != defaulted.scopeTeardownTimeout.Unlimited || 3*time.Second != defaulted.scopeTeardownTimeout.Value {
        t.Fatalf("expected a left-out timeout to resolve to 3s, got %+v", defaulted.scopeTeardownTimeout)
    }

    given := NewContainer(ContainerConfig{ScopeTeardownTimeout: bound.Of(time.Millisecond)}).(*container)
    if time.Millisecond != given.scopeTeardownTimeout.Value {
        t.Fatalf("expected the minimum of 1ms to be admitted, got %+v", given.scopeTeardownTimeout)
    }

    unlimited := NewContainer(ContainerConfig{ScopeTeardownTimeout: bound.UnlimitedDuration()}).(*container)
    if false == unlimited.scopeTeardownTimeout.Unlimited {
        t.Fatalf("expected unlimited to be admitted, got %+v", unlimited.scopeTeardownTimeout)
    }
}

func TestNewContainer_RefusesAScopeTeardownTimeoutBelowItsMinimumNamingTheField(t *testing.T) {
    defer func() {
        recoveredErr, isError := recover().(error)
        if false == isError || "the limit is below its minimum" != recoveredErr.Error() {
            t.Fatalf("expected the timeout below its minimum to be refused, got %v", recoveredErr)
        }

        if "ContainerConfig.ScopeTeardownTimeout" != exception.LogContext(recoveredErr, exception.LogContextOptions{})["field"] {
            t.Fatalf("expected the refusal to name ContainerConfig.ScopeTeardownTimeout, got %v", exception.LogContext(recoveredErr, exception.LogContextOptions{}))
        }
    }()

    NewContainer(ContainerConfig{ScopeTeardownTimeout: bound.Of(time.Duration(0))})
}

type closeCountingService struct {
    closes atomic.Int32
}

func (instance *closeCountingService) CloseWithContext(closeContext context.Context) error {
    instance.closes.Add(1)

    return nil
}

func TestContainer_CloseWithContextRefusesANilContextAndLeavesTheTeardownToALaterCall(t *testing.T) {
    serviceContainer := NewContainer(ContainerConfig{})
    MustRegister[*closeCountingService](
        serviceContainer,
        "app.counting",
        func(resolver containercontract.Resolver) (*closeCountingService, error) {
            return &closeCountingService{}, nil
        },
        containercontract.RegisterOptions{},
    )
    service := MustFromResolver[*closeCountingService](context.Background(), serviceContainer, "app.counting")

    //nolint:staticcheck // the nil context is the input under test
    if closeErr := serviceContainer.CloseWithContext(nil); nil == closeErr || "the close context is nil" != closeErr.Error() {
        t.Fatalf("expected the nil context refused, got %v", closeErr)
    }

    if closeErr := serviceContainer.CloseWithContext(context.Background()); nil != closeErr {
        t.Fatalf("unexpected close error: %v", closeErr)
    }

    if 1 != service.closes.Load() {
        t.Fatalf("expected the later close to close the service once, got %d", service.closes.Load())
    }
}

func recoveredRefusalField(t *testing.T, recovered any, wantedMessage string) any {
    t.Helper()

    recoveredErr, isError := recovered.(error)
    if false == isError || wantedMessage != recoveredErr.Error() {
        t.Fatalf("expected the refusal %q, got %v", wantedMessage, recovered)
    }

    return exception.LogContext(recoveredErr, exception.LogContextOptions{})["field"]
}

func TestNewContainer_ResolvesTheTeardownWalkAndTheCloseFailureStackBytes(t *testing.T) {
    defaulted := NewContainer(ContainerConfig{}).(*container)
    if (teardownWalkLimits{depth: 12, elements: 256, nodes: 65_536}) != defaulted.teardownWalk {
        t.Fatalf("expected a left-out walk to resolve to 12 / 256 / 65536, got %+v", defaulted.teardownWalk)
    }

    if false != defaulted.closeFailureStackBytes.Unlimited || 2048 != defaulted.closeFailureStackBytes.Value {
        t.Fatalf("expected a left-out stack cut to resolve to 2048 bytes, got %+v", defaulted.closeFailureStackBytes)
    }

    given := NewContainer(ContainerConfig{
        TeardownWalk:           TeardownWalkConfig{Depth: bound.Of(30), Elements: bound.Of(1), Nodes: bound.Of(1)},
        CloseFailureStackBytes: bound.Of(4),
    }).(*container)
    if (teardownWalkLimits{depth: 30, elements: 1, nodes: 1}) != given.teardownWalk || 4 != given.closeFailureStackBytes.Value {
        t.Fatalf("expected the given walk and stack cut to be kept, got %+v and %+v", given.teardownWalk, given.closeFailureStackBytes)
    }

    unlimited := NewContainer(ContainerConfig{CloseFailureStackBytes: bound.UnlimitedCount()}).(*container)
    if false == unlimited.closeFailureStackBytes.Unlimited {
        t.Fatalf("expected an unlimited stack cut to be admitted, got %+v", unlimited.closeFailureStackBytes)
    }
}

func TestNewContainer_RefusesATeardownWalkOutsideItsRuleNamingTheField(t *testing.T) {
    cases := []struct {
        name    string
        config  ContainerConfig
        message string
        field   string
    }{
        {"depth below its minimum", ContainerConfig{TeardownWalk: TeardownWalkConfig{Depth: bound.Of(0)}}, "the limit is below its minimum", "ContainerConfig.TeardownWalk.Depth"},
        {"elements below its minimum", ContainerConfig{TeardownWalk: TeardownWalkConfig{Elements: bound.Of(0)}}, "the limit is below its minimum", "ContainerConfig.TeardownWalk.Elements"},
        {"nodes below its minimum", ContainerConfig{TeardownWalk: TeardownWalkConfig{Nodes: bound.Of(0)}}, "the limit is below its minimum", "ContainerConfig.TeardownWalk.Nodes"},
        {"an unlimited depth", ContainerConfig{TeardownWalk: TeardownWalkConfig{Depth: bound.UnlimitedCount()}}, "the limit does not admit unlimited", "ContainerConfig.TeardownWalk.Depth"},
        {"unlimited elements", ContainerConfig{TeardownWalk: TeardownWalkConfig{Elements: bound.UnlimitedCount()}}, "the limit does not admit unlimited", "ContainerConfig.TeardownWalk.Elements"},
        {"unlimited nodes", ContainerConfig{TeardownWalk: TeardownWalkConfig{Nodes: bound.UnlimitedCount()}}, "the limit does not admit unlimited", "ContainerConfig.TeardownWalk.Nodes"},
        {"a stack cut below a rune", ContainerConfig{CloseFailureStackBytes: bound.Of(3)}, "the limit is below its minimum", "ContainerConfig.CloseFailureStackBytes"},
    }

    for _, testCase := range cases {
        t.Run(testCase.name, func(t *testing.T) {
            defer func() {
                if field := recoveredRefusalField(t, recover(), testCase.message); testCase.field != field {
                    t.Fatalf("expected the refusal to name %s, got %v", testCase.field, field)
                }
            }()

            NewContainer(testCase.config)
        })
    }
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
