package container

import (
    "context"
    "errors"
    "reflect"
    "sync/atomic"
    "testing"
    "time"

    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/exception"
)

type optionsService struct {
    label string
}

func newOptionsServiceProvider(label string) func(resolver containercontract.Resolver) (*optionsService, error) {
    return func(resolver containercontract.Resolver) (*optionsService, error) {
        return &optionsService{label: label}, nil
    }
}

func TestRegisterOptions_TheZeroValueRegistersTheTypeStrictly(t *testing.T) {
    serviceContainer := NewContainer(ContainerConfig{})
    serviceContainer.MustRegister("app.first", newOptionsServiceProvider("first"), RegisterOptions{})

    if false == serviceContainer.HasType(reflect.TypeFor[*optionsService]()) {
        t.Fatalf("expected the zero options to register the service under its type")
    }

    registerErr := serviceContainer.Register("app.second", newOptionsServiceProvider("second"), RegisterOptions{})
    if false == errors.Is(registerErr, ErrServiceTypeAlreadyRegistered) {
        t.Fatalf("expected a second registration of the type refused, got %v", registerErr)
    }
}

func TestRegisterOptions_TypeRegistrationDisabledKeepsTheServiceOffTheTypeIndex(t *testing.T) {
    serviceContainer := NewContainer(ContainerConfig{})
    serviceContainer.MustRegister("app.first", newOptionsServiceProvider("first"), RegisterOptions{TypeRegistrationDisabled: true})

    if true == serviceContainer.HasType(reflect.TypeFor[*optionsService]()) {
        t.Fatalf("expected the service kept off the type index")
    }

    if false == serviceContainer.Has("app.first") {
        t.Fatalf("expected the service registered under its name")
    }
}

func TestRegisterOptions_TypeRegistrationRelaxedAdmitsASecondRegistrationOfTheType(t *testing.T) {
    serviceContainer := NewContainer(ContainerConfig{})
    serviceContainer.MustRegister("app.first", newOptionsServiceProvider("first"), RegisterOptions{TypeRegistrationRelaxed: true})

    if registerErr := serviceContainer.Register("app.second", newOptionsServiceProvider("second"), RegisterOptions{TypeRegistrationRelaxed: true}); nil != registerErr {
        t.Fatalf("expected the relaxed second registration admitted, got %v", registerErr)
    }

    if _, getErr := serviceContainer.GetByType(t.Context(), reflect.TypeFor[*optionsService]()); nil == getErr {
        t.Fatalf("expected the by-type resolution refused as ambiguous")
    }
}

func TestRegisterOptions_TypeRegistrationRelaxedIsInertWhileTheTypeIsNotRegistered(t *testing.T) {
    serviceContainer := NewContainer(ContainerConfig{})
    serviceContainer.MustRegister("app.first", newOptionsServiceProvider("first"), RegisterOptions{TypeRegistrationDisabled: true, TypeRegistrationRelaxed: true})

    if true == serviceContainer.HasType(reflect.TypeFor[*optionsService]()) {
        t.Fatalf("expected the relaxed flag not to register the type")
    }

    serviceContainer.MustRegister("app.second", newOptionsServiceProvider("second"), RegisterOptions{})

    service := MustFromResolverByType[*optionsService](t.Context(), serviceContainer)
    if "second" != service.label {
        t.Fatalf("expected the strict registration to own the type, got %q", service.label)
    }
}

func TestRegisterType_TypeRegistrationDisabledRegistersUnderTheDerivedNameOnly(t *testing.T) {
    serviceContainer := NewContainer(ContainerConfig{})
    MustRegisterType[*optionsService](serviceContainer, newOptionsServiceProvider("first"), RegisterOptions{TypeRegistrationDisabled: true})

    if true == serviceContainer.HasType(reflect.TypeFor[*optionsService]()) {
        t.Fatalf("expected the service kept off the type index")
    }

    if false == serviceContainer.Has(defaultServiceNameForType(reflect.TypeFor[*optionsService]())) {
        t.Fatalf("expected the service registered under the name its type derives")
    }
}

func TestNewCloser_ANilCloserPanics(t *testing.T) {
    defer func() {
        recoveredErr, isError := recover().(*exception.Error)
        if false == isError || "a closer is required" != recoveredErr.Message() {
            t.Fatalf("expected a nil closer refused by name, got %v", recoveredErr)
        }
    }()

    NewCloser[*optionsService](nil)
}

func TestRegisterOptions_ACloserMissingOneOfItsHalvesIsRefusedNamingTheField(t *testing.T) {
    for _, testCase := range []struct {
        name   string
        closer Closer
    }{
        {name: "close without a value type", closer: Closer{Close: func(closeContext context.Context, value any) error { return nil }}},
        {name: "value type without a close", closer: Closer{ValueType: reflect.TypeFor[*optionsService]()}},
    } {
        t.Run(testCase.name, func(t *testing.T) {
            serviceContainer := NewContainer(ContainerConfig{})

            registerErr := serviceContainer.Register("app.first", newOptionsServiceProvider("first"), RegisterOptions{Closer: testCase.closer})
            if false == errors.Is(registerErr, ErrCloserTypeMismatch) {
                t.Fatalf("expected the incomplete closer refused, got %v", registerErr)
            }

            var registerError *exception.Error
            if false == errors.As(registerErr, &registerError) || "RegisterOptions.Closer" != registerError.Context()["field"] {
                t.Fatalf("expected the refusal to name the field, got %v", registerErr)
            }

            if true == serviceContainer.Has("app.first") {
                t.Fatalf("expected nothing written by the refused registration")
            }
        })
    }
}

type foreignClosingService struct {
    ownCloses atomic.Int32
}

func (instance *foreignClosingService) CloseWithContext(closeContext context.Context) error {
    instance.ownCloses.Add(1)

    return nil
}

func TestRegisterOptionsCloser_TheTeardownClosesTheValueThroughTheCloserUnderItsDeadlineAndNotThroughItsOwnClose(t *testing.T) {
    serviceContainer := NewContainer(ContainerConfig{})
    built := &foreignClosingService{}

    var closedValue *foreignClosingService
    var closerHadDeadline bool

    serviceContainer.MustRegister(
        "app.foreign",
        func(resolver containercontract.Resolver) (*foreignClosingService, error) {
            return built, nil
        },
        RegisterOptions{Closer: NewCloser(func(closeContext context.Context, value *foreignClosingService) error {
            closedValue = value
            _, closerHadDeadline = closeContext.Deadline()

            return nil
        })},
    )

    _ = MustFromResolver[*foreignClosingService](t.Context(), serviceContainer, "app.foreign")

    closeContext, cancel := context.WithTimeout(context.Background(), time.Second)
    defer cancel()

    if closeErr := serviceContainer.(containercontract.ContextCloser).CloseWithContext(closeContext); nil != closeErr {
        t.Fatalf("close: %v", closeErr)
    }

    if built != closedValue || false == closerHadDeadline {
        t.Fatalf("expected the closer handed the built value and the teardown's deadline, got %v deadline %v", closedValue, closerHadDeadline)
    }

    if 0 != built.ownCloses.Load() {
        t.Fatalf("expected the value's own Close never called, it was called %d times", built.ownCloses.Load())
    }
}

func TestRegisterOptionsCloser_AServiceWithoutTheOptionIsClosedThroughItsOwnClose(t *testing.T) {
    serviceContainer := NewContainer(ContainerConfig{})
    built := &foreignClosingService{}

    serviceContainer.MustRegister("app.foreign", func(resolver containercontract.Resolver) (*foreignClosingService, error) {
        return built, nil
    }, RegisterOptions{})

    _ = MustFromResolver[*foreignClosingService](t.Context(), serviceContainer, "app.foreign")

    if closeErr := serviceContainer.CloseWithContext(context.Background()); nil != closeErr {
        t.Fatalf("close: %v", closeErr)
    }

    if 1 != built.ownCloses.Load() {
        t.Fatalf("expected the value's own Close called once, got %d", built.ownCloses.Load())
    }
}

func TestRegisterOptionsCloser_AnInstanceAnOverrideEvictedIsClosedThroughTheCloser(t *testing.T) {
    serviceContainer := NewContainer(ContainerConfig{})
    built := &foreignClosingService{}
    closerCalls := atomic.Int32{}

    serviceContainer.MustRegister(
        "app.foreign",
        func(resolver containercontract.Resolver) (*foreignClosingService, error) {
            return built, nil
        },
        RegisterOptions{Closer: NewCloser(func(closeContext context.Context, value *foreignClosingService) error {
            if built == value {
                closerCalls.Add(1)
            }

            return nil
        })},
    )

    _ = MustFromResolver[*foreignClosingService](t.Context(), serviceContainer, "app.foreign")

    if overrideErr := serviceContainer.OverrideInstance("app.foreign", &foreignClosingService{}, OverrideOptions{}); nil != overrideErr {
        t.Fatalf("override: %v", overrideErr)
    }

    if closeErr := serviceContainer.CloseWithContext(context.Background()); nil != closeErr {
        t.Fatalf("close: %v", closeErr)
    }

    if 1 != closerCalls.Load() || 0 != built.ownCloses.Load() {
        t.Fatalf("expected the evicted instance closed once through the closer, got closer %d own %d", closerCalls.Load(), built.ownCloses.Load())
    }
}

type otherClosingService struct {
    ownCloses atomic.Int32
}

func (instance *otherClosingService) CloseWithContext(closeContext context.Context) error {
    instance.ownCloses.Add(1)

    return nil
}

func TestRegisterOptionsCloser_AnOverrideOfATypeTheCloserDoesNotTakeIsClosedThroughItsOwnClose(t *testing.T) {
    serviceContainer := NewContainer(ContainerConfig{})
    built := &foreignClosingService{}
    closerCalls := atomic.Int32{}

    serviceContainer.MustRegister(
        "app.foreign",
        func(resolver containercontract.Resolver) (*foreignClosingService, error) {
            return built, nil
        },
        RegisterOptions{TypeRegistrationDisabled: true, Closer: NewCloser(func(closeContext context.Context, value *foreignClosingService) error {
            closerCalls.Add(1)

            return nil
        })},
    )

    _ = MustFromResolver[*foreignClosingService](t.Context(), serviceContainer, "app.foreign")

    override := &otherClosingService{}
    if overrideErr := serviceContainer.OverrideProtectedInstance("app.foreign", override, OverrideOptions{}); nil != overrideErr {
        t.Fatalf("override: %v", overrideErr)
    }

    if closeErr := serviceContainer.CloseWithContext(context.Background()); nil != closeErr {
        t.Fatalf("close: %v", closeErr)
    }

    if 1 != override.ownCloses.Load() {
        t.Fatalf("expected the override closed once through its own Close, got %d", override.ownCloses.Load())
    }

    if 1 != closerCalls.Load() || 0 != built.ownCloses.Load() {
        t.Fatalf("expected the evicted instance closed once through the closer, got closer %d own %d", closerCalls.Load(), built.ownCloses.Load())
    }
}

func TestRegisterOptionsCloser_AnOverrideOfTheTypeTheCloserTakesIsClosedThroughTheCloser(t *testing.T) {
    serviceContainer := NewContainer(ContainerConfig{})
    override := &foreignClosingService{}
    var closedOverride atomic.Bool

    serviceContainer.MustRegister(
        "app.foreign",
        func(resolver containercontract.Resolver) (*foreignClosingService, error) {
            return &foreignClosingService{}, nil
        },
        RegisterOptions{Closer: NewCloser(func(closeContext context.Context, value *foreignClosingService) error {
            if override == value {
                closedOverride.Store(true)
            }

            return nil
        })},
    )

    if overrideErr := serviceContainer.OverrideInstance("app.foreign", override, OverrideOptions{}); nil != overrideErr {
        t.Fatalf("override: %v", overrideErr)
    }

    if closeErr := serviceContainer.CloseWithContext(context.Background()); nil != closeErr {
        t.Fatalf("close: %v", closeErr)
    }

    if false == closedOverride.Load() || 0 != override.ownCloses.Load() {
        t.Fatalf("expected the override closed through the closer only, got closer %v own %d", closedOverride.Load(), override.ownCloses.Load())
    }
}

func TestRegisterOptionsCloser_ACloserThatDoesNotTakeTheServicesTypeIsRefusedAtRegistration(t *testing.T) {
    serviceContainer := NewContainer(ContainerConfig{})

    registerErr := serviceContainer.Register(
        "app.foreign",
        func(resolver containercontract.Resolver) (*foreignClosingService, error) {
            return &foreignClosingService{}, nil
        },
        RegisterOptions{Closer: NewCloser(func(closeContext context.Context, value string) error { return nil })},
    )

    if false == errors.Is(registerErr, ErrCloserTypeMismatch) {
        t.Fatalf("expected the registration refused with ErrCloserTypeMismatch, got %v", registerErr)
    }
}

func TestRegisterOptionsCloser_TheScopedRegistrationsRefuseEveryFormOfACloser(t *testing.T) {
    serviceContainer := NewContainer(ContainerConfig{})
    scopeInstance := serviceContainer.NewScope()
    defer func() { _ = scopeInstance.CloseWithContext(context.Background()) }()

    provider := func(resolver containercontract.Resolver) (*foreignClosingService, error) {
        return &foreignClosingService{}, nil
    }

    closers := []struct {
        name   string
        closer Closer
    }{
        {name: "complete", closer: NewCloser(func(closeContext context.Context, value *foreignClosingService) error { return nil })},
        {name: "value type only", closer: Closer{ValueType: reflect.TypeFor[*foreignClosingService]()}},
        {name: "close only", closer: Closer{Close: func(closeContext context.Context, value any) error { return nil }}},
    }

    registrars := []struct {
        name      string
        registrar containercontract.ScopedRegistrar
    }{
        {name: "container", registrar: serviceContainer},
        {name: "scope", registrar: scopeInstance},
    }

    for _, registrarCase := range registrars {
        for _, closerCase := range closers {
            t.Run(registrarCase.name+" "+closerCase.name, func(t *testing.T) {
                serviceName := "app.scoped." + registrarCase.name + "." + closerCase.name

                registerErr := registrarCase.registrar.RegisterScoped(serviceName, provider, RegisterOptions{Closer: closerCase.closer})
                if false == errors.Is(registerErr, ErrScopedCloserUnsupported) {
                    t.Fatalf("expected the scoped registration refused, got %v", registerErr)
                }

                if retryErr := registrarCase.registrar.RegisterScoped(serviceName, provider, RegisterOptions{TypeRegistrationDisabled: true}); nil != retryErr {
                    t.Fatalf("expected the refused registration to have written nothing, got %v", retryErr)
                }
            })
        }
    }
}

func TestRegisterOptionsCloser_AValueBuiltByTypeWhileCloseRanIsClosedThroughTheCloser(t *testing.T) {
    serviceContainer := NewContainer(ContainerConfig{})
    built := &foreignClosingService{}
    closerCalls := atomic.Int32{}

    providerStarted := make(chan struct{})
    providerRelease := make(chan struct{})

    serviceContainer.MustRegister(
        "app.foreign",
        func(resolver containercontract.Resolver) (*foreignClosingService, error) {
            close(providerStarted)
            <-providerRelease

            return built, nil
        },
        RegisterOptions{Closer: NewCloser(func(closeContext context.Context, value *foreignClosingService) error {
            if built == value {
                closerCalls.Add(1)
            }

            return nil
        })},
    )

    resultChannel := make(chan error, 1)
    go func() {
        _, getErr := FromResolverByType[*foreignClosingService](t.Context(), serviceContainer)
        resultChannel <- getErr
    }()

    <-providerStarted

    if closeErr := serviceContainer.CloseWithContext(context.Background()); nil != closeErr {
        t.Fatalf("close: %v", closeErr)
    }

    close(providerRelease)

    if getErr := <-resultChannel; nil == getErr {
        t.Fatalf("expected the resolution that finished after Close to fail")
    }

    if 1 != closerCalls.Load() || 0 != built.ownCloses.Load() {
        t.Fatalf("expected the value built while Close ran closed once through the closer, got closer %d own %d", closerCalls.Load(), built.ownCloses.Load())
    }
}

func TestBootFailureMode_EveryRegistrationDoorRefusesAModeWithoutBuiltAtBootAndAnUnknownMode(t *testing.T) {
    for _, testCase := range []struct {
        name     string
        options  RegisterOptions
        expected error
    }{
        {"a mode without built at boot", RegisterOptions{BootFailure: BootFailureFailsBoot}, ErrBootFailureWithoutBuiltAtBoot},
        {"an unknown mode", RegisterOptions{BuiltAtBoot: true, BootFailure: BootFailureFailsBoot + 1}, ErrBootFailureModeUnknown},
        {"an unknown mode without built at boot", RegisterOptions{BootFailure: BootFailureFailsBoot + 1}, ErrBootFailureModeUnknown},
    } {
        serviceContainer := NewContainer(ContainerConfig{})

        if registerErr := serviceContainer.Register("app.mode", bootFailureModeProvider, testCase.options); false == errors.Is(registerErr, testCase.expected) {
            t.Fatalf("%s: expected the container to refuse with %v, got %v", testCase.name, testCase.expected, registerErr)
        }

        if 0 != len(serviceContainer.(*container).BuiltAtBootRegistrations()) {
            t.Fatalf("%s: expected nothing recorded for a refused registration", testCase.name)
        }

        if false == testCase.options.BuiltAtBoot {
            if registerErr := serviceContainer.RegisterScoped("app.mode.scoped", bootFailureModeProvider, testCase.options); false == errors.Is(registerErr, testCase.expected) {
                t.Fatalf("%s: expected the scoped registrar to refuse with %v, got %v", testCase.name, testCase.expected, registerErr)
            }

            scopeInstance := serviceContainer.NewScope()
            if registerErr := scopeInstance.RegisterScoped("app.mode.scope", bootFailureModeProvider, testCase.options); false == errors.Is(registerErr, testCase.expected) {
                t.Fatalf("%s: expected the scope to refuse with %v, got %v", testCase.name, testCase.expected, registerErr)
            }
        }
    }
}

func TestBootFailureMode_AScopedRegistrationBuiltAtBootIsRefusedAsScopedFirst(t *testing.T) {
    serviceContainer := NewContainer(ContainerConfig{})
    options := RegisterOptions{BuiltAtBoot: true, BootFailure: BootFailureFailsBoot + 1}

    if registerErr := serviceContainer.RegisterScoped("app.mode.scoped", bootFailureModeProvider, options); false == errors.Is(registerErr, ErrScopedServiceAtBoot) {
        t.Fatalf("expected the scoped registrar's own refusal, got %v", registerErr)
    }

    if registerErr := serviceContainer.NewScope().RegisterScoped("app.mode.scope", bootFailureModeProvider, options); false == errors.Is(registerErr, ErrScopedServiceAtBoot) {
        t.Fatalf("expected the scope's own refusal, got %v", registerErr)
    }
}

func TestBootFailureMode_TheModeNamesItself(t *testing.T) {
    for mode, expected := range map[BootFailureMode]string{
        BootFailureWarns:         "warns",
        BootFailureFailsBoot:     "failsBoot",
        BootFailureFailsBoot + 1: "unknown",
    } {
        if expected != mode.String() {
            t.Fatalf("expected %d to read %q, got %q", mode, expected, mode.String())
        }
    }
}
