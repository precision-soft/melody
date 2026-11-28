package pgsql

import (
    "errors"
    "testing"
    "time"

    "github.com/precision-soft/melody/v4/bound"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    melodylock "github.com/precision-soft/melody/v4/lock"
    lockcontract "github.com/precision-soft/melody/v4/lock/contract"
    "github.com/uptrace/bun"
)

func TestRegisterLockerServiceUsesTheFrameworkLockerName(t *testing.T) {
    registrar := &spyServiceRegistrar{}

    registerLockerService(registrar, newUndialedDatabase(), nil, LockerConfig{})

    if 1 != len(registrar.names) {
        t.Fatalf("expected exactly one registration, got %v", registrar.names)
    }

    if melodylock.ServiceLocker != registrar.names[0] {
        t.Fatalf("expected %q to be registered, got %q", melodylock.ServiceLocker, registrar.names[0])
    }
}

func TestRegisterLockerServiceProviderAnswersAPgsqlLocker(t *testing.T) {
    var captured any

    registrar := &capturingServiceRegistrar{}
    registerLockerService(registrar, newUndialedDatabase(), nil, LockerConfig{})
    captured = registrar.provider

    provider, ok := captured.(func(containercontract.Resolver) (lockcontract.Locker, error))
    if false == ok {
        t.Fatalf("expected a locker provider, got %T", captured)
    }

    locker, lockerErr := provider(nil)
    if nil != lockerErr {
        t.Fatalf("provider returned an error: %v", lockerErr)
    }

    if _, isPgsql := locker.(*Locker); false == isPgsql {
        t.Fatalf("expected a pgsql Locker, got %T", locker)
    }
}

type capturingServiceRegistrar struct {
    names    []string
    provider any
}

func (instance *capturingServiceRegistrar) RegisterService(serviceName string, provider any, options containercontract.RegisterOptions) {
    instance.names = append(instance.names, serviceName)
    instance.provider = provider
}

func TestRegisterLockerService_TheRegisteredLockerCarriesTheConfiguredReleaseTimeout(t *testing.T) {
    registrar := &capturingServiceRegistrar{}

    registerLockerService(registrar, newUndialedDatabase(), nil, LockerConfig{ReleaseTimeout: bound.Of(2 * time.Second)})

    provider, isProvider := registrar.provider.(func(containercontract.Resolver) (lockcontract.Locker, error))
    if false == isProvider {
        t.Fatalf("expected a locker provider, got %T", registrar.provider)
    }

    locker, lockerErr := provider(nil)
    if nil != lockerErr || 2*time.Second != locker.(*Locker).releaseTimeout {
        t.Fatalf("expected the configured release timeout on the registered locker, got %v %v", locker, lockerErr)
    }
}

func TestRegisterLockerService_RefusesAReleaseTimeoutOutsideItsRuleAtTheCall(t *testing.T) {
    registrar := &capturingServiceRegistrar{}

    expectPanicNamingField(t, "LockerConfig.ReleaseTimeout", func() {
        registerLockerService(registrar, newUndialedDatabase(), nil, LockerConfig{ReleaseTimeout: bound.UnlimitedDuration()})
    })

    if 0 != len(registrar.names) {
        t.Fatalf("expected nothing registered under a refused configuration, got %v", registrar.names)
    }
}

func TestRegisterLockerService_AFactoryRegistersAndResolvesItAtTheFirstAcquireOnly(t *testing.T) {
    registrar := &capturingServiceRegistrar{}
    calls := 0
    factoryErr := errors.New("the registry refused the open")
    registerLockerService(registrar, nil, func(runtimeInstance containercontract.Runtime) (*bun.DB, error) {
        calls++
        if 1 == calls {
            return nil, factoryErr
        }

        return newUndialedDatabase(), nil
    }, LockerConfig{})

    provider, isProvider := registrar.provider.(func(containercontract.Resolver) (lockcontract.Locker, error))
    if false == isProvider {
        t.Fatalf("expected a locker provider, got %T", registrar.provider)
    }

    locker, lockerErr := provider(nil)
    if nil != lockerErr {
        t.Fatalf("provider returned an error: %v", lockerErr)
    }

    if 0 != calls {
        t.Fatalf("expected the factory left unresolved until a lock is acquired, got %d calls", calls)
    }

    lock := mustCreateLock(locker.CreateLock("session", lockcontract.CreateLockOptions{}))
    if _, acquireErr := lock.Acquire(testRuntime()); false == errors.Is(acquireErr, factoryErr) {
        t.Fatalf("expected the factory's refusal, got %v", acquireErr)
    }

    for range 2 {
        _, _ = lock.Acquire(testRuntime())
    }

    if 2 != calls {
        t.Fatalf("expected the factory tried again after its refusal and memoized after its success, got %d calls", calls)
    }
}
