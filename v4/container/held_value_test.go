package container

import (
    "context"
    "errors"
    "reflect"
    "sync/atomic"
    "testing"

    containercontract "github.com/precision-soft/melody/v4/container/contract"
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

type comparableClosingValue struct {
    name     string
    recorder *scopedCloseRecorder
}

func (instance comparableClosingValue) CloseWithContext(context.Context) error {
    instance.recorder.record(instance.name)

    return nil
}

type closeOnlyPool struct {
    closes int
}

func (instance *closeOnlyPool) Ping() string {
    return "pong"
}

func (instance *closeOnlyPool) Close() error {
    instance.closes = instance.closes + 1

    return nil
}

type closeOnlyPoolReader interface {
    Ping() string
}

var zeroSizeValueCloses atomic.Int64

type zeroSizeClosingValue struct{}

func (instance zeroSizeClosingValue) CloseWithContext(context.Context) error {
    zeroSizeValueCloses.Add(1)

    return nil
}

func TestScope_AScopedServiceThatAnswersAContainerServiceLeavesItOpen(t *testing.T) {
    recorder := &scopedCloseRecorder{}
    containerInstance := NewContainer(ContainerConfig{})

    MustRegister[*recordingScopedService](containerInstance, "pool.a", func(containercontract.Resolver) (*recordingScopedService, error) {
        return &recordingScopedService{name: "a", recorder: recorder}, nil
    }, RegisterOptions{TypeRegistrationDisabled: true})
    MustRegister[comparableClosingValue](containerInstance, "pool.value", func(containercontract.Resolver) (comparableClosingValue, error) {
        return comparableClosingValue{name: "value", recorder: recorder}, nil
    }, RegisterOptions{})
    MustRegisterScoped[*recordingScopedService](containerInstance, "pool.current", func(resolver containercontract.Resolver) (*recordingScopedService, error) {
        return FromResolver[*recordingScopedService](context.Background(), resolver, "pool.a")
    }, RegisterOptions{})
    MustRegisterScoped[containercontract.ContextCloser](containerInstance, "pool.current.value", func(resolver containercontract.Resolver) (containercontract.ContextCloser, error) {
        return FromResolver[comparableClosingValue](context.Background(), resolver, "pool.value")
    }, RegisterOptions{})
    MustRegisterScoped[*recordingScopedService](containerInstance, "own", func(containercontract.Resolver) (*recordingScopedService, error) {
        return &recordingScopedService{name: "own", recorder: recorder}, nil
    }, RegisterOptions{TypeRegistrationDisabled: true})

    for request := 0; request < 2; request++ {
        scopeInstance := containerInstance.NewScope()
        for _, serviceName := range []string{"pool.current", "pool.current.value"} {
            if _, getErr := scopeInstance.Get(context.Background(), serviceName); nil != getErr {
                t.Fatalf("unexpected resolution error of %q: %v", serviceName, getErr)
            }
        }

        if closeErr := scopeInstance.CloseWithContext(context.Background()); nil != closeErr {
            t.Fatalf("unexpected scope close error: %v", closeErr)
        }
    }

    requireRecorded(t, recorder, "after two requests")

    /* installed over the built service while a scope still files it */
    scopeInstance := containerInstance.NewScope()
    for _, serviceName := range []string{"pool.current", "own"} {
        if _, getErr := scopeInstance.Get(context.Background(), serviceName); nil != getErr {
            t.Fatalf("unexpected resolution error of %q: %v", serviceName, getErr)
        }
    }

    if overrideErr := containerInstance.OverrideInstance("pool.a", &recordingScopedService{name: "installed", recorder: recorder}, OverrideOptions{}); nil != overrideErr {
        t.Fatalf("unexpected override error: %v", overrideErr)
    }

    if closeErr := scopeInstance.CloseWithContext(context.Background()); nil != closeErr {
        t.Fatalf("unexpected scope close error: %v", closeErr)
    }

    requireRecorded(t, recorder, "after the override", "own")

    /* the index follows the filing: the installed value is the installer's, not the scope's */
    lastScope := containerInstance.NewScope()
    if current, getErr := lastScope.Get(context.Background(), "pool.current"); nil != getErr || "installed" != current.(*recordingScopedService).name {
        t.Fatalf("expected the installed value, got %v %v", current, getErr)
    }
    if closeErr := lastScope.CloseWithContext(context.Background()); nil != closeErr {
        t.Fatalf("unexpected scope close error: %v", closeErr)
    }

    requireRecorded(t, recorder, "after the installed value's scope", "own")

    if closeErr := containerInstance.CloseWithContext(context.Background()); nil != closeErr {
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

func TestCreationGuard_ARefusedAliasOfALiveCloseOnlyServiceIsNotClosed(t *testing.T) {
    background := context.Background()
    provider := func(resolver containercontract.Resolver) (closeOnlyPoolReader, error) {
        return FromResolver[*closeOnlyPool](background, resolver, "pool.a")
    }

    for name, resolve := range map[string]func(containerInstance containercontract.Container) error{
        "a scoped alias": func(containerInstance containercontract.Container) error {
            MustRegisterScoped[closeOnlyPoolReader](containerInstance, "current", provider, RegisterOptions{})
            _, getErr := containerInstance.NewScope().Get(background, "current")

            return getErr
        },
        "a container alias": func(containerInstance containercontract.Container) error {
            MustRegister[closeOnlyPoolReader](containerInstance, "current", provider, RegisterOptions{})
            _, getErr := containerInstance.Get(background, "current")

            return getErr
        },
    } {
        t.Run(name, func(t *testing.T) {
            pool := &closeOnlyPool{}
            containerInstance := NewContainer(ContainerConfig{})
            MustRegister[*closeOnlyPool](containerInstance, "pool.a", func(containercontract.Resolver) (*closeOnlyPool, error) {
                return pool, nil
            }, RegisterOptions{Closer: NewCloser(func(_ context.Context, value *closeOnlyPool) error {
                return value.Close()
            })})

            if resolveErr := resolve(containerInstance); false == errors.Is(resolveErr, ErrCloseDoorRequired) {
                t.Fatalf("expected the alias refused for its close door, got %v", resolveErr)
            }

            if 0 != pool.closes {
                t.Fatalf("expected the shared pool left open, got %d closes", pool.closes)
            }

            if closeErr := containerInstance.CloseWithContext(background); nil != closeErr {
                t.Fatalf("unexpected container close error: %v", closeErr)
            }

            if 1 != pool.closes {
                t.Fatalf("expected the pool closed once by the container, got %d", pool.closes)
            }
        })
    }
}

func TestScope_AnAliasOfAnInstalledValueLeavesItToItsInstaller(t *testing.T) {
    background := context.Background()

    for name, testCase := range map[string]struct {
        lateOverride bool
        expected     []string
    }{
        "installed without a close":                      {expected: nil},
        "installed again to be closed with the scope": {lateOverride: true, expected: []string{"installed"}},
    } {
        t.Run(name, func(t *testing.T) {
            recorder := &scopedCloseRecorder{}
            containerInstance := NewContainer(ContainerConfig{})
            MustRegisterScoped[*recordingScopedService](containerInstance, "alias", func(resolver containercontract.Resolver) (*recordingScopedService, error) {
                return FromResolver[*recordingScopedService](background, resolver, "installed")
            }, RegisterOptions{TypeRegistrationDisabled: true})

            installed := &recordingScopedService{name: "installed", recorder: recorder}
            scopeInstance := containerInstance.NewScope()
            scopeInstance.MustOverrideInstance("installed", installed, OverrideOptions{})

            if _, getErr := scopeInstance.Get(background, "alias"); nil != getErr {
                t.Fatalf("unexpected resolution error: %v", getErr)
            }

            if true == testCase.lateOverride {
                scopeInstance.MustOverrideInstance("installed", installed, OverrideOptions{ClosedWithScope: true})
            }

            if closeErr := scopeInstance.CloseWithContext(background); nil != closeErr {
                t.Fatalf("unexpected scope close error: %v", closeErr)
            }

            requireRecorded(t, recorder, "after the scope's close", testCase.expected...)
        })
    }
}

func TestScope_AnAliasOfAServiceClosedWithItIsClosedOnce(t *testing.T) {
    background := context.Background()
    recorder := &scopedCloseRecorder{}
    containerInstance := NewContainer(ContainerConfig{})

    MustRegisterScoped[*recordingScopedService](containerInstance, "alias", func(resolver containercontract.Resolver) (*recordingScopedService, error) {
        return FromResolver[*recordingScopedService](background, resolver, "installed")
    }, RegisterOptions{TypeRegistrationDisabled: true})

    scopeInstance := containerInstance.NewScope()
    scopeInstance.MustOverrideInstance("installed", &recordingScopedService{name: "installed", recorder: recorder}, OverrideOptions{ClosedWithScope: true})

    if _, getErr := scopeInstance.Get(background, "alias"); nil != getErr {
        t.Fatalf("unexpected resolution error: %v", getErr)
    }

    if closeErr := scopeInstance.CloseWithContext(background); nil != closeErr {
        t.Fatalf("unexpected scope close error: %v", closeErr)
    }

    requireRecorded(t, recorder, "after the scope's close", "installed")
}

func TestScope_AContainerServiceHandedToTheScopeIsClosedWithItWhateverTheOrder(t *testing.T) {
    background := context.Background()

    for name, aliasFirst := range map[string]bool{"the alias first": true, "the installation first": false} {
        t.Run(name, func(t *testing.T) {
            recorder := &scopedCloseRecorder{}
            containerInstance := NewContainer(ContainerConfig{})
            MustRegister[*recordingScopedService](containerInstance, "live", func(containercontract.Resolver) (*recordingScopedService, error) {
                return &recordingScopedService{name: "live", recorder: recorder}, nil
            }, RegisterOptions{TypeRegistrationDisabled: true})
            MustRegisterScoped[*recordingScopedService](containerInstance, "alias", func(resolver containercontract.Resolver) (*recordingScopedService, error) {
                return FromResolver[*recordingScopedService](background, resolver, "live")
            }, RegisterOptions{TypeRegistrationDisabled: true})

            scopeInstance := containerInstance.NewScope()
            live := scopeInstance.MustGet(background, "live")
            if true == aliasFirst {
                _ = scopeInstance.MustGet(background, "alias")
            }

            scopeInstance.MustOverrideInstance("handed", live, OverrideOptions{ClosedWithScope: true})
            _ = scopeInstance.MustGet(background, "alias")

            if closeErr := scopeInstance.CloseWithContext(background); nil != closeErr {
                t.Fatalf("unexpected scope close error: %v", closeErr)
            }

            requireRecorded(t, recorder, "after the scope's close", "live")
        })
    }
}

func TestScope_ItsOwnZeroSizeValueIsClosedBesideTheContainers(t *testing.T) {
    background := context.Background()
    containerInstance := NewContainer(ContainerConfig{})
    provider := func(containercontract.Resolver) (zeroSizeClosingValue, error) {
        return zeroSizeClosingValue{}, nil
    }
    MustRegister[zeroSizeClosingValue](containerInstance, "shared", provider, RegisterOptions{TypeRegistrationDisabled: true})
    MustRegisterScoped[zeroSizeClosingValue](containerInstance, "own", provider, RegisterOptions{TypeRegistrationDisabled: true})

    scopeInstance := containerInstance.NewScope()
    for _, serviceName := range []string{"shared", "own"} {
        if _, getErr := scopeInstance.Get(background, serviceName); nil != getErr {
            t.Fatalf("unexpected resolution error of %q: %v", serviceName, getErr)
        }
    }

    closesBefore := zeroSizeValueCloses.Load()
    if closeErr := scopeInstance.CloseWithContext(background); nil != closeErr {
        t.Fatalf("unexpected scope close error: %v", closeErr)
    }

    if closes := zeroSizeValueCloses.Load() - closesBefore; 1 != closes {
        t.Fatalf("expected the scope's own value closed once, got %d", closes)
    }
}

func TestCreationGuard_ADiscardedAliasOfALiveServiceIsNotClosed(t *testing.T) {
    background := context.Background()

    for name, discard := range map[string]func(containerInstance containercontract.Container, scopeInstance containercontract.Scope) error{
        "an override of the alias": func(_ containercontract.Container, scopeInstance containercontract.Scope) error {
            return scopeInstance.OverrideInstance("alias", &recordingScopedService{name: "override"}, OverrideOptions{})
        },
        "the scope's close": func(_ containercontract.Container, scopeInstance containercontract.Scope) error {
            return scopeInstance.CloseWithContext(background)
        },
    } {
        t.Run(name, func(t *testing.T) {
            recorder := &scopedCloseRecorder{}
            containerInstance := NewContainer(ContainerConfig{})
            scopeInstance := containerInstance.NewScope()

            MustRegister[*recordingScopedService](containerInstance, "live", func(containercontract.Resolver) (*recordingScopedService, error) {
                return &recordingScopedService{name: "live", recorder: recorder}, nil
            }, RegisterOptions{TypeRegistrationDisabled: true})
            MustRegisterScoped[*recordingScopedService](containerInstance, "alias", func(resolver containercontract.Resolver) (*recordingScopedService, error) {
                live, liveErr := FromResolver[*recordingScopedService](background, resolver, "live")
                if nil != liveErr {
                    return nil, liveErr
                }

                return live, discard(containerInstance, scopeInstance)
            }, RegisterOptions{TypeRegistrationDisabled: true})

            scopeInstance = containerInstance.NewScope()
            _, _ = scopeInstance.Get(background, "alias")

            requireRecorded(t, recorder, "after the discard")
        })
    }

    t.Run("an override of a container alias", func(t *testing.T) {
        recorder := &scopedCloseRecorder{}
        containerInstance := NewContainer(ContainerConfig{})

        MustRegister[*recordingScopedService](containerInstance, "live", func(containercontract.Resolver) (*recordingScopedService, error) {
            return &recordingScopedService{name: "live", recorder: recorder}, nil
        }, RegisterOptions{TypeRegistrationDisabled: true})
        MustRegister[*recordingScopedService](containerInstance, "alias", func(resolver containercontract.Resolver) (*recordingScopedService, error) {
            live, liveErr := FromResolver[*recordingScopedService](background, resolver, "live")
            if nil != liveErr {
                return nil, liveErr
            }

            return live, containerInstance.OverrideInstance("alias", &recordingScopedService{name: "override", recorder: recorder}, OverrideOptions{})
        }, RegisterOptions{TypeRegistrationDisabled: true})

        if answered, getErr := containerInstance.Get(background, "alias"); nil != getErr || "override" != answered.(*recordingScopedService).name {
            t.Fatalf("expected the override answered, got %v %v", answered, getErr)
        }

        requireRecorded(t, recorder, "after the override")
    })

    t.Run("a service replaced while a scoped provider answers it", func(t *testing.T) {
        recorder := &scopedCloseRecorder{}
        containerInstance := NewContainer(ContainerConfig{})

        MustRegister[*recordingScopedService](containerInstance, "live", func(containercontract.Resolver) (*recordingScopedService, error) {
            return &recordingScopedService{name: "live", recorder: recorder}, nil
        }, RegisterOptions{TypeRegistrationDisabled: true})
        MustRegisterScoped[*recordingScopedService](containerInstance, "alias", func(resolver containercontract.Resolver) (*recordingScopedService, error) {
            live, liveErr := FromResolver[*recordingScopedService](background, resolver, "live")
            if nil != liveErr {
                return nil, liveErr
            }

            return live, containerInstance.OverrideInstance("live", &recordingScopedService{name: "override", recorder: recorder}, OverrideOptions{})
        }, RegisterOptions{TypeRegistrationDisabled: true})

        scopeInstance := containerInstance.NewScope()
        if _, getErr := scopeInstance.Get(background, "alias"); nil != getErr {
            t.Fatalf("unexpected resolution error: %v", getErr)
        }

        if closeErr := scopeInstance.CloseWithContext(background); nil != closeErr {
            t.Fatalf("unexpected scope close error: %v", closeErr)
        }

        requireRecorded(t, recorder, "after the scope's close")
    })

    t.Run("an override of an alias of a scoped service", func(t *testing.T) {
        recorder := &scopedCloseRecorder{}
        containerInstance := NewContainer(ContainerConfig{})
        var scopeInstance containercontract.Scope

        MustRegisterScoped[*recordingScopedService](containerInstance, "live", func(containercontract.Resolver) (*recordingScopedService, error) {
            return &recordingScopedService{name: "live", recorder: recorder}, nil
        }, RegisterOptions{TypeRegistrationDisabled: true})
        MustRegisterScoped[*recordingScopedService](containerInstance, "alias", func(resolver containercontract.Resolver) (*recordingScopedService, error) {
            live, liveErr := FromResolver[*recordingScopedService](background, resolver, "live")
            if nil != liveErr {
                return nil, liveErr
            }

            return live, scopeInstance.OverrideInstance("alias", &recordingScopedService{name: "override", recorder: recorder}, OverrideOptions{})
        }, RegisterOptions{TypeRegistrationDisabled: true})

        scopeInstance = containerInstance.NewScope()
        if _, getErr := scopeInstance.Get(background, "alias"); nil != getErr {
            t.Fatalf("unexpected resolution error: %v", getErr)
        }

        requireRecorded(t, recorder, "after the override")

        if closeErr := scopeInstance.CloseWithContext(background); nil != closeErr {
            t.Fatalf("unexpected scope close error: %v", closeErr)
        }

        requireRecorded(t, recorder, "after the scope's close", "live")
    })

    t.Run("the close of the scope that built both", func(t *testing.T) {
        recorder := &scopedCloseRecorder{}
        containerInstance := NewContainer(ContainerConfig{})
        var scopeInstance containercontract.Scope

        MustRegisterScoped[*recordingScopedService](containerInstance, "live", func(containercontract.Resolver) (*recordingScopedService, error) {
            return &recordingScopedService{name: "live", recorder: recorder}, nil
        }, RegisterOptions{TypeRegistrationDisabled: true})
        MustRegisterScoped[*recordingScopedService](containerInstance, "alias", func(resolver containercontract.Resolver) (*recordingScopedService, error) {
            live, liveErr := FromResolver[*recordingScopedService](background, resolver, "live")
            if nil != liveErr {
                return nil, liveErr
            }

            return live, scopeInstance.CloseWithContext(background)
        }, RegisterOptions{TypeRegistrationDisabled: true})

        scopeInstance = containerInstance.NewScope()
        if _, getErr := scopeInstance.Get(background, "alias"); false == errors.Is(getErr, ErrScopeClosed) {
            t.Fatalf("expected the scope's refusal, got %v", getErr)
        }

        requireRecorded(t, recorder, "after the scope's close", "live")

        if filing := scopeInstance.(*scope).filingAtClose; nil != filing.installed || nil != filing.created {
            t.Fatalf("expected nothing kept once the creation settled, got %v", filing)
        }
    })

    t.Run("a closed scope lets go of what it filed", func(t *testing.T) {
        containerInstance := NewContainer(ContainerConfig{})
        scopeInstance := containerInstance.NewScope()
        scopeInstance.MustOverrideInstance("installed", &recordingScopedService{name: "installed"}, OverrideOptions{})

        if closeErr := scopeInstance.CloseWithContext(background); nil != closeErr {
            t.Fatalf("unexpected scope close error: %v", closeErr)
        }

        if filing := scopeInstance.(*scope).filingAtClose; nil != filing.installed || nil != filing.created {
            t.Fatalf("expected nothing kept with no creation in flight, got %v", filing)
        }
    })
}
