package container

import (
    "errors"
    "io"
    "reflect"
    "sync/atomic"
    "testing"

    containercontract "github.com/precision-soft/melody/v3/container/contract"
)

func requireRecorded(t *testing.T, recorder *scopedCloseRecorder, step string, expected ...string) {
    t.Helper()

    recorded := recorder.recorded()
    if 0 == len(recorded) && 0 == len(expected) {
        return
    }

    if false == reflect.DeepEqual(expected, recorded) {
        t.Fatalf("%s: expected the closes %v, got %v", step, expected, recorded)
    }
}

type aliasedCloser interface {
    Close() error
}

type comparableClosingValue struct {
    name     string
    recorder *scopedCloseRecorder
}

func (instance comparableClosingValue) Close() error {
    instance.recorder.record(instance.name)

    return nil
}

type comparableAlias struct {
    comparableClosingValue
}

var zeroSizeValueCloses atomic.Int64

type zeroSizeClosingValue struct{}

func (instance zeroSizeClosingValue) Close() error {
    zeroSizeValueCloses.Add(1)

    return nil
}

func recordingProvider(name string, recorder *scopedCloseRecorder) func(containercontract.Resolver) (*recordingScopedService, error) {
    return func(containercontract.Resolver) (*recordingScopedService, error) {
        return &recordingScopedService{name: name, recorder: recorder}, nil
    }
}

func aliasProvider(serviceName string) func(containercontract.Resolver) (*recordingScopedService, error) {
    return func(resolver containercontract.Resolver) (*recordingScopedService, error) {
        return FromResolver[*recordingScopedService](resolver, serviceName)
    }
}

/* aliasThen answers the named service after doing something else, so the answer is discarded or refused */
func aliasThen(serviceName string, then func() error) func(containercontract.Resolver) (*recordingScopedService, error) {
    return func(resolver containercontract.Resolver) (*recordingScopedService, error) {
        live, liveErr := FromResolver[*recordingScopedService](resolver, serviceName)
        if nil != liveErr {
            return nil, liveErr
        }

        return live, then()
    }
}

func TestScope_AScopedServiceThatAnswersAContainerServiceLeavesItOpen(t *testing.T) {
    recorder := &scopedCloseRecorder{}
    containerInstance := NewContainer()

    MustRegister[*recordingScopedService](containerInstance, "pool.a", recordingProvider("a", recorder), WithoutTypeRegistration())
    MustRegister[comparableClosingValue](containerInstance, "pool.value", func(containercontract.Resolver) (comparableClosingValue, error) {
        return comparableClosingValue{name: "value", recorder: recorder}, nil
    })
    MustRegisterScoped[*recordingScopedService](containerInstance.(containercontract.ScopedRegistrar), "pool.current", aliasProvider("pool.a"))
    MustRegisterScoped[aliasedCloser](containerInstance.(containercontract.ScopedRegistrar), "pool.current.value", func(resolver containercontract.Resolver) (aliasedCloser, error) {
        return FromResolver[comparableClosingValue](resolver, "pool.value")
    })
    MustRegisterScoped[*recordingScopedService](containerInstance.(containercontract.ScopedRegistrar), "own", recordingProvider("own", recorder), WithoutTypeRegistration())

    for request := 0; request < 2; request++ {
        scopeInstance := containerInstance.NewScope()
        for _, serviceName := range []string{"pool.current", "pool.current.value"} {
            if _, getErr := scopeInstance.Get(serviceName); nil != getErr {
                t.Fatalf("unexpected resolution error of %q: %v", serviceName, getErr)
            }
        }

        if closeErr := scopeInstance.Close(); nil != closeErr {
            t.Fatalf("unexpected scope close error: %v", closeErr)
        }
    }

    requireRecorded(t, recorder, "after two requests")

    /* installed over the built service while a scope still files it */
    scopeInstance := containerInstance.NewScope()
    for _, serviceName := range []string{"pool.current", "own"} {
        if _, getErr := scopeInstance.Get(serviceName); nil != getErr {
            t.Fatalf("unexpected resolution error of %q: %v", serviceName, getErr)
        }
    }

    if overrideErr := containerInstance.OverrideInstance("pool.a", &recordingScopedService{name: "installed", recorder: recorder}); nil != overrideErr {
        t.Fatalf("unexpected override error: %v", overrideErr)
    }

    if closeErr := scopeInstance.Close(); nil != closeErr {
        t.Fatalf("unexpected scope close error: %v", closeErr)
    }

    requireRecorded(t, recorder, "after the override", "own")

    /* the index follows the filing: the installed value is the installer's, not the scope's */
    lastScope := containerInstance.NewScope()
    if current, getErr := lastScope.Get("pool.current"); nil != getErr || "installed" != current.(*recordingScopedService).name {
        t.Fatalf("expected the installed value, got %v %v", current, getErr)
    }
    if closeErr := lastScope.Close(); nil != closeErr {
        t.Fatalf("unexpected scope close error: %v", closeErr)
    }

    requireRecorded(t, recorder, "after the installed value's scope", "own")

    if closeErr := containerInstance.Close(); nil != closeErr {
        t.Fatalf("unexpected container close error: %v", closeErr)
    }

    closes := map[string]int{}
    for _, name := range recorder.recorded() {
        closes[name] = closes[name] + 1
    }
    if false == reflect.DeepEqual(map[string]int{"own": 1, "a": 1, "installed": 1, "value": 1}, closes) {
        t.Fatalf("expected each service closed once by its own teardown, got %v", closes)
    }
}

/* a provider kept under its type alone, with no name to file its value under */
func typeProvider[T any](provider func(resolver containercontract.Resolver) (T, error)) (reflect.Type, providerAny) {
    return canonicalServiceType(reflect.TypeOf((*T)(nil)).Elem()), func(resolver containercontract.Resolver) (any, error) {
        return provider(resolver)
    }
}

func TestScope_AServiceKeptUnderItsTypeAloneFollowsTheSameOwnership(t *testing.T) {
    recorder := &scopedCloseRecorder{}
    containerInstance := NewContainer().(*container)

    sharedType, sharedProvider := typeProvider(recordingProvider("shared", recorder))
    containerInstance.typeProviders[sharedType] = sharedProvider
    lateType, lateProvider := typeProvider(func(containercontract.Resolver) (*comparableClosingValue, error) {
        return &comparableClosingValue{name: "late", recorder: recorder}, nil
    })
    containerInstance.typeProviders[lateType] = lateProvider

    for request := 0; request < 2; request++ {
        scopeInstance := containerInstance.NewScope()

        ownType, ownProvider := typeProvider(func(containercontract.Resolver) (comparableAlias, error) {
            return comparableAlias{comparableClosingValue{name: "own", recorder: recorder}}, nil
        })
        scopeInstance.(*scope).ownTypeProviders[ownType] = ownProvider
        aliasType, aliasOfShared := typeProvider(func(resolver containercontract.Resolver) (aliasedCloser, error) {
            return FromResolverByType[*recordingScopedService](resolver)
        })
        scopeInstance.(*scope).ownTypeProviders[aliasType] = aliasOfShared
        lateAliasType, aliasOfLate := typeProvider(func(resolver containercontract.Resolver) (io.Closer, error) {
            return FromResolverByType[*comparableClosingValue](resolver)
        })
        scopeInstance.(*scope).ownTypeProviders[lateAliasType] = aliasOfLate

        resolvedTypes := []reflect.Type{ownType, aliasType}
        if 1 == request {
            /* filed after the first request asked what the container holds */
            resolvedTypes = append(resolvedTypes, lateAliasType)
        }

        for _, resolvedType := range resolvedTypes {
            if _, getErr := scopeInstance.GetByType(resolvedType); nil != getErr {
                t.Fatalf("unexpected resolution error of %s: %v", resolvedType, getErr)
            }
        }

        if closeErr := scopeInstance.Close(); nil != closeErr {
            t.Fatalf("unexpected scope close error: %v", closeErr)
        }
    }

    requireRecorded(t, recorder, "after two requests", "own", "own")
}

func TestScope_ADiscardedAliasKeptUnderItsTypeAloneIsNotClosed(t *testing.T) {
    recorder := &scopedCloseRecorder{}
    scopeInstance := NewContainer().NewScope()

    liveType, liveProvider := typeProvider(recordingProvider("live", recorder))
    scopeInstance.(*scope).ownTypeProviders[liveType] = liveProvider
    aliasType, aliasOfLive := typeProvider(func(resolver containercontract.Resolver) (aliasedCloser, error) {
        live, liveErr := FromResolverByType[*recordingScopedService](resolver)
        if nil != liveErr {
            return nil, liveErr
        }

        return live, scopeInstance.Close()
    })
    scopeInstance.(*scope).ownTypeProviders[aliasType] = aliasOfLive

    if _, getErr := scopeInstance.GetByType(aliasType); nil == getErr {
        t.Fatalf("expected the scope's refusal")
    }

    requireRecorded(t, recorder, "after the scope's close", "live")

    if filing := scopeInstance.(*scope).filingAtClose; nil != filing.installed || nil != filing.createdByType {
        t.Fatalf("expected nothing kept once the creation settled, got %v", filing)
    }
}

func TestScope_AnAliasOfAnInstalledValueStillAnsweredByItsTypeLeavesIt(t *testing.T) {
    recorder := &scopedCloseRecorder{}
    containerInstance := NewContainer()
    MustRegisterScoped[aliasedCloser](containerInstance.(containercontract.ScopedRegistrar), "alias", func(resolver containercontract.Resolver) (aliasedCloser, error) {
        return FromResolverByType[*recordingScopedService](resolver)
    }, WithoutTypeRegistration())

    scopeInstance := containerInstance.NewScope()
    scopeInstance.MustOverrideInstance("installed", &recordingScopedService{name: "first", recorder: recorder})
    scopeInstance.MustOverrideInstance("installed", &comparableClosingValue{name: "second", recorder: recorder})

    if _, getErr := scopeInstance.Get("alias"); nil != getErr {
        t.Fatalf("unexpected resolution error: %v", getErr)
    }

    if closeErr := scopeInstance.Close(); nil != closeErr {
        t.Fatalf("unexpected scope close error: %v", closeErr)
    }

    requireRecorded(t, recorder, "after the scope's close")
}

func TestScope_AnAliasOfAnInstalledValueLeavesItToItsInstaller(t *testing.T) {
    for name, testCase := range map[string]struct {
        lateOverride bool
        expected     []string
    }{
        "installed without a close":                   {expected: nil},
        "installed again to be closed with the scope": {lateOverride: true, expected: []string{"installed"}},
    } {
        t.Run(name, func(t *testing.T) {
            recorder := &scopedCloseRecorder{}
            containerInstance := NewContainer()
            MustRegisterScoped[*recordingScopedService](containerInstance.(containercontract.ScopedRegistrar), "alias", aliasProvider("installed"), WithoutTypeRegistration())

            installed := &recordingScopedService{name: "installed", recorder: recorder}
            scopeInstance := containerInstance.NewScope()
            scopeInstance.MustOverrideInstance("installed", installed)

            if _, getErr := scopeInstance.Get("alias"); nil != getErr {
                t.Fatalf("unexpected resolution error: %v", getErr)
            }

            if true == testCase.lateOverride {
                overrideClosedWithScope(t, scopeInstance, "installed", installed)
            }

            if closeErr := scopeInstance.Close(); nil != closeErr {
                t.Fatalf("unexpected scope close error: %v", closeErr)
            }

            requireRecorded(t, recorder, "after the scope's close", testCase.expected...)
        })
    }
}

func overrideClosedWithScope(t *testing.T, scopeInstance containercontract.Scope, serviceName string, value any) {
    t.Helper()

    if overrideErr := scopeInstance.(*scope).OverrideInstanceWithOptions(serviceName, value, ClosedWithScope()); nil != overrideErr {
        t.Fatalf("unexpected override error: %v", overrideErr)
    }
}

func TestScope_AnAliasOfAServiceClosedWithItIsClosedOnce(t *testing.T) {
    recorder := &scopedCloseRecorder{}
    containerInstance := NewContainer()
    MustRegisterScoped[*recordingScopedService](containerInstance.(containercontract.ScopedRegistrar), "alias", aliasProvider("installed"), WithoutTypeRegistration())

    scopeInstance := containerInstance.NewScope()
    overrideClosedWithScope(t, scopeInstance, "installed", &recordingScopedService{name: "installed", recorder: recorder})

    if _, getErr := scopeInstance.Get("alias"); nil != getErr {
        t.Fatalf("unexpected resolution error: %v", getErr)
    }

    if closeErr := scopeInstance.Close(); nil != closeErr {
        t.Fatalf("unexpected scope close error: %v", closeErr)
    }

    requireRecorded(t, recorder, "after the scope's close", "installed")
}

func TestScope_AContainerServiceHandedToTheScopeIsClosedWithItWhateverTheOrder(t *testing.T) {
    for name, aliasFirst := range map[string]bool{"the alias first": true, "the installation first": false} {
        t.Run(name, func(t *testing.T) {
            recorder := &scopedCloseRecorder{}
            containerInstance := NewContainer()
            MustRegister[*recordingScopedService](containerInstance, "live", recordingProvider("live", recorder), WithoutTypeRegistration())
            MustRegisterScoped[*recordingScopedService](containerInstance.(containercontract.ScopedRegistrar), "alias", aliasProvider("live"), WithoutTypeRegistration())

            scopeInstance := containerInstance.NewScope()
            live := scopeInstance.MustGet("live")
            if true == aliasFirst {
                _ = scopeInstance.MustGet("alias")
            }

            overrideClosedWithScope(t, scopeInstance, "handed", live)
            _ = scopeInstance.MustGet("alias")

            if closeErr := scopeInstance.Close(); nil != closeErr {
                t.Fatalf("unexpected scope close error: %v", closeErr)
            }

            requireRecorded(t, recorder, "after the scope's close", "live")
        })
    }
}

func TestScope_ItsOwnZeroSizeValueIsClosedBesideTheContainers(t *testing.T) {
    containerInstance := NewContainer()
    provider := func(containercontract.Resolver) (zeroSizeClosingValue, error) {
        return zeroSizeClosingValue{}, nil
    }
    MustRegister[zeroSizeClosingValue](containerInstance, "shared", provider, WithoutTypeRegistration())
    MustRegisterScoped[zeroSizeClosingValue](containerInstance.(containercontract.ScopedRegistrar), "own", provider, WithoutTypeRegistration())

    scopeInstance := containerInstance.NewScope()
    for _, serviceName := range []string{"shared", "own"} {
        if _, getErr := scopeInstance.Get(serviceName); nil != getErr {
            t.Fatalf("unexpected resolution error of %q: %v", serviceName, getErr)
        }
    }

    closesBefore := zeroSizeValueCloses.Load()
    if closeErr := scopeInstance.Close(); nil != closeErr {
        t.Fatalf("unexpected scope close error: %v", closeErr)
    }

    if closes := zeroSizeValueCloses.Load() - closesBefore; 1 != closes {
        t.Fatalf("expected the scope's own value closed once, got %d", closes)
    }
}

func TestCreationGuard_ADiscardedAliasOfALiveServiceIsNotClosed(t *testing.T) {
    for name, discard := range map[string]func(containerInstance containercontract.Container, scopeInstance containercontract.Scope) error{
        "an override of the alias": func(_ containercontract.Container, scopeInstance containercontract.Scope) error {
            return scopeInstance.OverrideInstance("alias", &recordingScopedService{name: "override"})
        },
        "the scope's close": func(_ containercontract.Container, scopeInstance containercontract.Scope) error {
            return scopeInstance.Close()
        },
    } {
        t.Run(name, func(t *testing.T) {
            recorder := &scopedCloseRecorder{}
            containerInstance := NewContainer()
            var scopeInstance containercontract.Scope

            MustRegister[*recordingScopedService](containerInstance, "live", recordingProvider("live", recorder), WithoutTypeRegistration())
            MustRegisterScoped[*recordingScopedService](containerInstance.(containercontract.ScopedRegistrar), "alias", aliasThen("live", func() error {
                return discard(containerInstance, scopeInstance)
            }), WithoutTypeRegistration())

            scopeInstance = containerInstance.NewScope()
            _, _ = scopeInstance.Get("alias")

            requireRecorded(t, recorder, "after the discard")
        })
    }

    t.Run("the container's close", func(t *testing.T) {
        recorder := &scopedCloseRecorder{}
        containerInstance := NewContainer()

        MustRegister[*recordingScopedService](containerInstance, "live", recordingProvider("live", recorder), WithoutTypeRegistration())
        MustRegisterScoped[*recordingScopedService](containerInstance.(containercontract.ScopedRegistrar), "alias", aliasThen("live", containerInstance.Close), WithoutTypeRegistration())

        if _, getErr := containerInstance.NewScope().Get("alias"); nil == getErr {
            t.Fatalf("expected the closed container's refusal")
        }

        requireRecorded(t, recorder, "after the container's close", "live")
    })

    t.Run("an override of a container alias", func(t *testing.T) {
        recorder := &scopedCloseRecorder{}
        containerInstance := NewContainer()

        MustRegister[*recordingScopedService](containerInstance, "live", recordingProvider("live", recorder), WithoutTypeRegistration())
        MustRegister[*recordingScopedService](containerInstance, "alias", aliasThen("live", func() error {
            return containerInstance.OverrideInstance("alias", &recordingScopedService{name: "override", recorder: recorder})
        }), WithoutTypeRegistration())

        if answered, getErr := containerInstance.Get("alias"); nil != getErr || "override" != answered.(*recordingScopedService).name {
            t.Fatalf("expected the override answered, got %v %v", answered, getErr)
        }

        requireRecorded(t, recorder, "after the override")
    })

    t.Run("a service replaced while a scoped provider answers it", func(t *testing.T) {
        recorder := &scopedCloseRecorder{}
        containerInstance := NewContainer()

        MustRegister[*recordingScopedService](containerInstance, "live", recordingProvider("live", recorder), WithoutTypeRegistration())
        MustRegisterScoped[*recordingScopedService](containerInstance.(containercontract.ScopedRegistrar), "alias", aliasThen("live", func() error {
            return containerInstance.OverrideInstance("live", &recordingScopedService{name: "override", recorder: recorder})
        }), WithoutTypeRegistration())

        scopeInstance := containerInstance.NewScope()
        if _, getErr := scopeInstance.Get("alias"); nil != getErr {
            t.Fatalf("unexpected resolution error: %v", getErr)
        }

        if closeErr := scopeInstance.Close(); nil != closeErr {
            t.Fatalf("unexpected scope close error: %v", closeErr)
        }

        requireRecorded(t, recorder, "after the scope's close")
    })

    t.Run("an override of an alias of a scoped service", func(t *testing.T) {
        recorder := &scopedCloseRecorder{}
        containerInstance := NewContainer()
        var scopeInstance containercontract.Scope

        MustRegisterScoped[*recordingScopedService](containerInstance.(containercontract.ScopedRegistrar), "live", recordingProvider("live", recorder), WithoutTypeRegistration())
        MustRegisterScoped[*recordingScopedService](containerInstance.(containercontract.ScopedRegistrar), "alias", aliasThen("live", func() error {
            return scopeInstance.OverrideInstance("alias", &recordingScopedService{name: "override", recorder: recorder})
        }), WithoutTypeRegistration())

        scopeInstance = containerInstance.NewScope()
        if _, getErr := scopeInstance.Get("alias"); nil != getErr {
            t.Fatalf("unexpected resolution error: %v", getErr)
        }

        requireRecorded(t, recorder, "after the override")

        if closeErr := scopeInstance.Close(); nil != closeErr {
            t.Fatalf("unexpected scope close error: %v", closeErr)
        }

        requireRecorded(t, recorder, "after the scope's close", "live")
    })

    t.Run("the close of the scope that built both, repeated", func(t *testing.T) {
        recorder := &scopedCloseRecorder{}
        containerInstance := NewContainer()
        var scopeInstance containercontract.Scope

        MustRegisterScoped[*recordingScopedService](containerInstance.(containercontract.ScopedRegistrar), "live", recordingProvider("live", recorder), WithoutTypeRegistration())
        MustRegisterScoped[*recordingScopedService](containerInstance.(containercontract.ScopedRegistrar), "alias", aliasThen("live", func() error {
            return errors.Join(scopeInstance.Close(), scopeInstance.Close())
        }), WithoutTypeRegistration())

        scopeInstance = containerInstance.NewScope()
        if _, getErr := scopeInstance.Get("alias"); nil == getErr {
            t.Fatalf("expected the scope's refusal")
        }

        requireRecorded(t, recorder, "after the scope's close", "live")

        if filing := scopeInstance.(*scope).filingAtClose; nil != filing.installed || nil != filing.created {
            t.Fatalf("expected nothing kept once the creation settled, got %v", filing)
        }
    })

    t.Run("a closed scope lets go of what it filed", func(t *testing.T) {
        scopeInstance := NewContainer().NewScope()
        scopeInstance.MustOverrideInstance("installed", &recordingScopedService{name: "installed"})

        if closeErr := scopeInstance.Close(); nil != closeErr {
            t.Fatalf("unexpected scope close error: %v", closeErr)
        }

        if filing := scopeInstance.(*scope).filingAtClose; nil != filing.installed || nil != filing.created {
            t.Fatalf("expected nothing kept with no creation in flight, got %v", filing)
        }
    })
}

func TestScope_AServiceBuiltAfterTheIndexGrowsItAndAnOverrideDropsIt(t *testing.T) {
    recorder := &scopedCloseRecorder{}
    containerInstance := NewContainer().(*container)

    for _, serviceName := range []string{"pool.a", "pool.b"} {
        MustRegister[*recordingScopedService](containerInstance, serviceName, recordingProvider(serviceName, recorder), WithoutTypeRegistration())
        MustRegisterScoped[*recordingScopedService](containerInstance, serviceName+".current", aliasProvider(serviceName), WithoutTypeRegistration())
    }

    closeScopeOver := func(serviceName string) {
        scopeInstance := containerInstance.NewScope()
        if _, getErr := scopeInstance.Get(serviceName); nil != getErr {
            t.Fatalf("unexpected resolution error of %q: %v", serviceName, getErr)
        }

        if closeErr := scopeInstance.Close(); nil != closeErr {
            t.Fatalf("unexpected scope close error: %v", closeErr)
        }
    }

    closeScopeOver("pool.a.current")
    built := containerInstance.heldValues

    closeScopeOver("pool.b.current")
    if nil == built || built != containerInstance.heldValues {
        t.Fatal("expected the build of a service to grow the index")
    }

    MustRegisterType[*comparableAlias](containerInstance, func(containercontract.Resolver) (*comparableAlias, error) {
        return &comparableAlias{}, nil
    })
    if _, getErr := containerInstance.GetByType(reflect.TypeFor[*comparableAlias]()); nil != getErr || built != containerInstance.heldValues {
        t.Fatalf("expected the build of a type to grow the index, got %v", getErr)
    }

    installed := &recordingScopedService{name: "installed", recorder: recorder}
    if overrideErr := containerInstance.OverrideInstance("pool.a", installed); nil != overrideErr {
        t.Fatalf("unexpected override error: %v", overrideErr)
    }

    if nil != containerInstance.heldValues {
        t.Fatal("expected the override to drop the index")
    }

    closeScopeOver("pool.a.current")
    requireRecorded(t, recorder, "after every scope")
}
