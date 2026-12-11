package container

import (
    "errors"
    "testing"

    containercontract "github.com/precision-soft/melody/v4/container/contract"
)

func TestErrServiceNotRegistered_IsTheCauseOfEveryNotRegisteredRefusal(t *testing.T) {
    serviceContainer := NewContainer(ContainerConfig{})

    if _, getErr := serviceContainer.Get(t.Context(), "app.never.registered"); false == errors.Is(getErr, ErrServiceNotRegistered) {
        t.Fatalf("expected the container's refusal by name to carry the sentinel, got %v", getErr)
    }

    if _, getErr := FromResolverByType[*unregisteredTypeProbe](t.Context(), serviceContainer); false == errors.Is(getErr, ErrServiceNotRegistered) {
        t.Fatalf("expected the container's refusal by type to carry the sentinel, got %v", getErr)
    }

    if _, getErr := serviceContainer.NewScope().Get(t.Context(), "app.never.registered"); false == errors.Is(getErr, ErrServiceNotRegistered) {
        t.Fatalf("expected the scope's refusal by name to carry the sentinel, got %v", getErr)
    }
}

func TestErrServiceTypeAmbiguous_IsTheCauseOfAnAmbiguousByTypeRefusal(t *testing.T) {
    serviceContainer := NewContainer(ContainerConfig{})
    for _, serviceName := range []string{"app.first", "app.second"} {
        MustRegister[ambiguousTypeProbe](serviceContainer, serviceName, func(resolver containercontract.Resolver) (ambiguousTypeProbe, error) {
            return &bootFailureModeProbe{}, nil
        }, RegisterOptions{TypeRegistrationRelaxed: true})
    }

    if _, getErr := FromResolverByType[ambiguousTypeProbe](t.Context(), serviceContainer); false == errors.Is(getErr, ErrServiceTypeAmbiguous) {
        t.Fatalf("expected the ambiguous type refused with the sentinel, got %v", getErr)
    }
}

func TestErrServiceTypeMismatchAndErrProviderReturnedNil_AreTheCausesOfTheirRefusals(t *testing.T) {
    serviceContainer := NewContainer(ContainerConfig{})
    MustRegister[*bootFailureModeProbe](serviceContainer, "app.probe", bootFailureModeProvider, RegisterOptions{})
    MustRegister[*unregisteredTypeProbe](serviceContainer, "app.nothing", func(resolver containercontract.Resolver) (*unregisteredTypeProbe, error) {
        return nil, nil
    }, RegisterOptions{})

    if _, getErr := FromResolver[*unregisteredTypeProbe](t.Context(), serviceContainer, "app.probe"); false == errors.Is(getErr, ErrServiceTypeMismatch) {
        t.Fatalf("expected the type mismatch refused with its sentinel, got %v", getErr)
    }

    if _, getErr := serviceContainer.Get(t.Context(), "app.nothing"); false == errors.Is(getErr, ErrProviderReturnedNil) {
        t.Fatalf("expected the nil provider refused with its sentinel, got %v", getErr)
    }
}

func TestScopeClosedCause_EveryRefusalOfAClosedBootScopeNamesTheFinishedBoot(t *testing.T) {
    for door, refusal := range closedScopeRefusals(t, true) {
        if "RegisterScoped" == door {
            if false == errors.Is(refusal, ErrScopedServiceAtBoot) {
                t.Fatalf("%s: expected ErrScopedServiceAtBoot, got %v", door, refusal)
            }

            continue
        }

        if false == errors.Is(refusal, ErrScopeClosed) || false == errors.Is(refusal, containercontract.ErrBootFinished) {
            t.Fatalf("%s: expected both ErrScopeClosed and ErrBootFinished, got %v", door, refusal)
        }
    }
}

func TestScopeClosedCause_AClosedRequestScopeDoesNotNameTheBoot(t *testing.T) {
    for door, refusal := range closedScopeRefusals(t, false) {
        if false == errors.Is(refusal, ErrScopeClosed) || true == errors.Is(refusal, containercontract.ErrBootFinished) {
            t.Fatalf("%s: expected ErrScopeClosed alone, got %v", door, refusal)
        }
    }
}

func TestScopeClosedCause_TheBootCauseNamesTheBootScope(t *testing.T) {
    if "the boot scope is closed: the application boot has finished" != errBootScopeClosed.Error() {
        t.Fatalf("the boot cause reads %q", errBootScopeClosed.Error())
    }

    if nil != errors.Unwrap(errBootScopeClosed) {
        t.Fatalf("the boot cause unwraps, so the chain repeats the sentinels")
    }
}
