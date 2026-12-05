package mysql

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

type recordingRegistrar struct {
    names     []string
    providers []any
}

func (instance *recordingRegistrar) RegisterService(serviceName string, provider any, options containercontract.RegisterOptions) {
    instance.names = append(instance.names, serviceName)
    instance.providers = append(instance.providers, provider)
}

func TestRegisterLockerServiceUsesCoreLockerName(t *testing.T) {
    registrar := &recordingRegistrar{}

    registerLockerService(registrar, nil, nil, LockerConfig{})

    if 0 == len(registrar.names) || melodylock.ServiceLocker != registrar.names[0] {
        t.Fatalf("expected %q to be registered, got %v", melodylock.ServiceLocker, registrar.names)
    }
}

func TestRegisterLockerService_TheRegisteredLockerCarriesTheConfiguredReleaseTimeout(t *testing.T) {
    registrar := &recordingRegistrar{}

    registerLockerService(registrar, newReleaseRecordingDatabase(t, &releaseRecordingConnector{}), nil, LockerConfig{ReleaseTimeout: bound.Of(2 * time.Second)})

    provider, isProvider := registrar.providers[0].(func(containercontract.Resolver) (lockcontract.Locker, error))
    if false == isProvider {
        t.Fatalf("expected a locker provider, got %T", registrar.providers[0])
    }

    locker, lockerErr := provider(nil)
    if nil != lockerErr || 2*time.Second != locker.(*Locker).releaseTimeout {
        t.Fatalf("expected the configured release timeout on the registered locker, got %v %v", locker, lockerErr)
    }
}

func TestRegisterLockerService_RefusesAReleaseTimeoutOutsideItsRuleAtTheCall(t *testing.T) {
    registrar := &recordingRegistrar{}

    expectPanicNamingField(t, "LockerConfig.ReleaseTimeout", func() {
        registerLockerService(registrar, nil, nil, LockerConfig{ReleaseTimeout: bound.UnlimitedDuration()})
    })

    if 0 != len(registrar.names) {
        t.Fatalf("expected nothing registered under a refused configuration, got %v", registrar.names)
    }
}

func TestRegisterLockerService_AFactoryRegistersAndResolvesItAtTheFirstAcquireOnly(t *testing.T) {
    registrar := &recordingRegistrar{}
    calls := 0
    factoryErr := errors.New("the registry refused the open")
    registerLockerService(registrar, nil, func(runtimeInstance containercontract.Runtime) (*bun.DB, error) {
        calls++
        if 1 == calls {
            return nil, factoryErr
        }

        return newMysqlDatabase(), nil
    }, LockerConfig{})

    provider, isProvider := registrar.providers[0].(func(containercontract.Resolver) (lockcontract.Locker, error))
    if false == isProvider {
        t.Fatalf("expected a locker provider, got %T", registrar.providers[0])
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
