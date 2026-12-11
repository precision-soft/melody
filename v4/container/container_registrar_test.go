package container

import (
    "context"
    "errors"
    "slices"
    "testing"

    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/internal/testhelper"
)

func TestContainer_RegisterAndGetService(t *testing.T) {
    serviceContainer := NewContainer(ContainerConfig{})

    err := serviceContainer.Register(
        "service.test",
        func(resolver containercontract.Resolver) (*testService, error) {
            return &testService{Value: "ok"}, nil
        },
        RegisterOptions{},
    )
    if nil != err {
        t.Fatalf("unexpected error")
    }

    valueAny, err := serviceContainer.Get(t.Context(), "service.test")
    if nil != err {
        t.Fatalf("unexpected get error: %v", err)
    }

    service := valueAny.(*testService)
    if "ok" != service.Value {
        t.Fatalf("unexpected value")
    }
}

func TestContainer_Register_ReturnsErrorOnInvalidArguments(t *testing.T) {
    serviceContainer := NewContainer(ContainerConfig{})

    err := serviceContainer.Register(
        "",
        func(resolver containercontract.Resolver) (*testService, error) {
            return &testService{}, nil
        },
        RegisterOptions{},
    )
    if nil == err || "service name is required to register a service" != err.Error() {
        t.Fatalf("expected the empty name refused by its own refusal, got %v", err)
    }

    if true == serviceContainer.Has("") {
        t.Fatal("expected nothing registered under the empty name")
    }
}

func TestContainer_MustRegister_PanicsOnInvalidArguments(t *testing.T) {
    serviceContainer := NewContainer(ContainerConfig{})

    /* an unqualified recover accepts any panic, so the message names the refusal under test */
    testhelper.AssertPanicsWithError(
        t,
        func() {
            serviceContainer.MustRegister(
                "",
                func(resolver containercontract.Resolver) (*testService, error) {
                    return &testService{}, nil
                },
                RegisterOptions{},
            )
        },
        "service name is required to register a service",
    )
}

func TestContainerRegistrar_UntypedNilProviderIsRefusedByName(t *testing.T) {
    serviceContainer := NewContainer(ContainerConfig{})

    registerErr := serviceContainer.Register("app.nil.provider", nil, RegisterOptions{})
    if nil == registerErr {
        t.Fatalf("expected an untyped nil provider to be refused")
    }

    if "the provider is required to register a service" != registerErr.Error() {
        t.Fatalf("unexpected refusal message: %q", registerErr.Error())
    }
}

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
