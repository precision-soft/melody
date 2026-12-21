package container

import (
    "context"
    "errors"
    "reflect"
    "strings"
    "testing"

    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/exception"
)

func TestRegisterScopedGeneric_RegistersAServiceEveryScopeBuildsOnItsOwn(t *testing.T) {
    serviceContainer := NewContainer(ContainerConfig{})

    registerScopedErr := RegisterScoped[*registerScopedProbe](
        serviceContainer,
        "app.scoped.typed",
        func(resolver containercontract.Resolver) (*registerScopedProbe, error) {
            return &registerScopedProbe{value: "scoped"}, nil
        },
        RegisterOptions{},
    )
    if nil != registerScopedErr {
        t.Fatalf("unexpected scoped register error: %v", registerScopedErr)
    }

    firstScope := serviceContainer.NewScope()
    secondScope := serviceContainer.NewScope()

    firstValue, firstErr := firstScope.Get(t.Context(), "app.scoped.typed")
    if nil != firstErr {
        t.Fatalf("unexpected get error on the first scope: %v", firstErr)
    }

    secondValue, secondErr := secondScope.Get(t.Context(), "app.scoped.typed")
    if nil != secondErr {
        t.Fatalf("unexpected get error on the second scope: %v", secondErr)
    }

    if firstValue == secondValue {
        t.Fatalf("expected each scope to build its own instance of a scoped service")
    }
}

func TestRegisterScopedGeneric_NilRegistrarIsRefusedByName(t *testing.T) {
    registerScopedErr := RegisterScoped[*registerScopedProbe](
        nil,
        "app.scoped.typed",
        func(resolver containercontract.Resolver) (*registerScopedProbe, error) {
            return &registerScopedProbe{value: "scoped"}, nil
        },
        RegisterOptions{},
    )
    if nil == registerScopedErr {
        t.Fatalf("expected a nil scoped registrar to be refused")
    }

    if "scoped registrar is nil" != registerScopedErr.Error() {
        t.Fatalf("unexpected refusal message: %q", registerScopedErr.Error())
    }
}

func TestRegisterScopedGeneric_AnyServiceTypeIsRefusedAtTheDoorUnderEveryOption(t *testing.T) {
    serviceContainer := NewContainer(ContainerConfig{})

    registerScopedErr := RegisterScoped[any](
        serviceContainer,
        "app.scoped.any",
        func(resolver containercontract.Resolver) (any, error) {
            return &registerScopedProbe{value: "scoped"}, nil
        },
        RegisterOptions{},
    )
    if nil == registerScopedErr {
        t.Fatalf("expected an any service type to be refused")
    }

    if "provider must not return any" != registerScopedErr.Error() {
        t.Fatalf("unexpected refusal message: %q", registerScopedErr.Error())
    }

    withoutTypeErr := RegisterScoped[any](
        serviceContainer,
        "app.scoped.any",
        func(resolver containercontract.Resolver) (any, error) {
            return &registerScopedProbe{value: "scoped"}, nil
        },
        RegisterOptions{TypeRegistrationDisabled: true},
    )
    if nil == withoutTypeErr {
        t.Fatalf("expected an any-returning provider refused without the type registration too")
    }

    if "provider must not return any" != withoutTypeErr.Error() {
        t.Fatalf("expected the same refusal without the type registration, got %q", withoutTypeErr.Error())
    }

    if _, reachedRegistrar := exception.LogContext(withoutTypeErr, exception.LogContextOptions{})["serviceType"]; true == reachedRegistrar {
        t.Fatalf("expected the door to refuse before the registrar, got %v", exception.LogContext(withoutTypeErr, exception.LogContextOptions{}))
    }
}

func TestMustRegisterScopedGeneric_PanicNamesTheDeclarationThatFailed(t *testing.T) {
    defer func() {
        recoveredValue := recover()
        if nil == recoveredValue {
            t.Fatalf("expected the failed scoped registration to panic")
        }

        recoveredErr, isError := recoveredValue.(error)
        if false == isError {
            t.Fatalf("expected an error panic value, got %#v", recoveredValue)
        }

        if "failed to register scoped service: scoped registrar is nil" != recoveredErr.Error() {
            t.Fatalf("unexpected panic message: %q", recoveredErr.Error())
        }
    }()

    MustRegisterScoped[*registerScopedProbe](
        nil,
        "app.scoped.typed",
        func(resolver containercontract.Resolver) (*registerScopedProbe, error) {
            return &registerScopedProbe{value: "scoped"}, nil
        },
        RegisterOptions{},
    )
}

func TestMustRegisterScopedGeneric_RegistersOnTheHappyPath(t *testing.T) {
    serviceContainer := NewContainer(ContainerConfig{})

    MustRegisterScoped[*registerScopedProbe](
        serviceContainer,
        "app.scoped.typed",
        func(resolver containercontract.Resolver) (*registerScopedProbe, error) {
            return &registerScopedProbe{value: "scoped"}, nil
        },
        RegisterOptions{},
    )

    scopeInstance := serviceContainer.NewScope()

    value, getErr := scopeInstance.Get(t.Context(), "app.scoped.typed")
    if nil != getErr {
        t.Fatalf("unexpected get error: %v", getErr)
    }

    probe, isProbe := value.(*registerScopedProbe)
    if false == isProbe || "scoped" != probe.value {
        t.Fatalf("expected the registration to build its own service, got %#v", value)
    }
}

func TestRegisterScopedTypeGeneric_DerivesTheNameAndAnswersByType(t *testing.T) {
    serviceContainer := NewContainer(ContainerConfig{})

    registerScopedTypeErr := RegisterScopedType[*registerScopedProbe](
        serviceContainer,
        func(resolver containercontract.Resolver) (*registerScopedProbe, error) {
            return &registerScopedProbe{value: "by type"}, nil
        },
        RegisterOptions{},
    )
    if nil != registerScopedTypeErr {
        t.Fatalf("unexpected scoped register error: %v", registerScopedTypeErr)
    }

    scopeInstance := serviceContainer.NewScope()

    value, getByTypeErr := FromResolverByType[*registerScopedProbe](t.Context(), scopeInstance)
    if nil != getByTypeErr {
        t.Fatalf("unexpected get by type error: %v", getByTypeErr)
    }

    if "by type" != value.value {
        t.Fatalf("unexpected resolved value: %#v", value)
    }

    derivedName := defaultServiceNameForType(reflect.TypeOf((*registerScopedProbe)(nil)))
    if false == scopeInstance.Has(derivedName) {
        t.Fatalf("expected the scope to hold the derived name %q", derivedName)
    }
}

func TestRegisterScopedTypeGeneric_TheZeroOptionsRegisterTheTypeStrictly(t *testing.T) {
    serviceContainer := NewContainer(ContainerConfig{})

    firstErr := RegisterScopedType[*registerScopedProbe](
        serviceContainer,
        func(resolver containercontract.Resolver) (*registerScopedProbe, error) {
            return &registerScopedProbe{value: "first"}, nil
        },
        RegisterOptions{},
    )
    if nil != firstErr {
        t.Fatalf("unexpected scoped register error: %v", firstErr)
    }

    secondErr := RegisterScoped[*registerScopedProbe](
        serviceContainer,
        "app.scoped.second",
        func(resolver containercontract.Resolver) (*registerScopedProbe, error) {
            return &registerScopedProbe{value: "second"}, nil
        },
        RegisterOptions{},
    )
    if nil == secondErr {
        t.Fatalf("expected the second registration of the same type to be refused, which proves the first one registered the type")
    }
}

func TestMustRegisterScopedTypeGeneric_PanicNamesTheDeclarationThatFailed(t *testing.T) {
    serviceContainer := NewContainer(ContainerConfig{})

    MustRegisterScopedType[*registerScopedProbe](
        serviceContainer,
        func(resolver containercontract.Resolver) (*registerScopedProbe, error) {
            return &registerScopedProbe{value: "first"}, nil
        },
        RegisterOptions{},
    )

    defer func() {
        recoveredValue := recover()
        if nil == recoveredValue {
            t.Fatalf("expected the duplicate scoped type registration to panic")
        }

        recoveredErr, isError := recoveredValue.(error)
        if false == isError {
            t.Fatalf("expected an error panic value, got %#v", recoveredValue)
        }

        if false == strings.HasPrefix(recoveredErr.Error(), "failed to register scoped service by type: ") || false == strings.HasSuffix(recoveredErr.Error(), errors.Unwrap(recoveredErr).Error()) {
            t.Fatalf("unexpected panic message: %q", recoveredErr.Error())
        }
    }()

    MustRegisterScopedType[*registerScopedProbe](
        serviceContainer,
        func(resolver containercontract.Resolver) (*registerScopedProbe, error) {
            return &registerScopedProbe{value: "duplicate"}, nil
        },
        RegisterOptions{},
    )
}

func TestMustRegisterScopedTypeGeneric_RegistersOnTheHappyPath(t *testing.T) {
    serviceContainer := NewContainer(ContainerConfig{})

    MustRegisterScopedType[*registerScopedOtherProbe](
        serviceContainer,
        func(resolver containercontract.Resolver) (*registerScopedOtherProbe, error) {
            return &registerScopedOtherProbe{value: "by type"}, nil
        },
        RegisterOptions{},
    )

    scopeInstance := serviceContainer.NewScope()

    value, getByTypeErr := FromResolverByType[*registerScopedOtherProbe](t.Context(), scopeInstance)
    if nil != getByTypeErr {
        t.Fatalf("unexpected get by type error: %v", getByTypeErr)
    }

    if "by type" != value.value {
        t.Fatalf("unexpected resolved value: %#v", value)
    }
}

func TestRegisterScopedTypeGeneric_TypeRegistrationDisabledRegistersUnderTheDerivedNameOnly(t *testing.T) {
    serviceContainer := NewContainer(ContainerConfig{})
    scopeInstance := serviceContainer.NewScope()
    defer func() { _ = scopeInstance.CloseWithContext(context.Background()) }()

    for _, testCase := range []struct {
        name      string
        registrar containercontract.ScopedRegistrar
    }{
        {name: "container", registrar: serviceContainer},
        {name: "scope", registrar: scopeInstance},
    } {
        t.Run(testCase.name, func(t *testing.T) {
            firstErr := RegisterScopedType[*registerScopedProbe](
                testCase.registrar,
                func(resolver containercontract.Resolver) (*registerScopedProbe, error) {
                    return &registerScopedProbe{value: "first"}, nil
                },
                RegisterOptions{TypeRegistrationDisabled: true},
            )
            if nil != firstErr {
                t.Fatalf("unexpected scoped register error: %v", firstErr)
            }

            secondErr := RegisterScoped[*registerScopedProbe](
                testCase.registrar,
                "app.scoped.second."+testCase.name,
                func(resolver containercontract.Resolver) (*registerScopedProbe, error) {
                    return &registerScopedProbe{value: "second"}, nil
                },
                RegisterOptions{},
            )
            if nil != secondErr {
                t.Fatalf("expected the type left free by the first registration, got %v", secondErr)
            }
        })
    }
}
