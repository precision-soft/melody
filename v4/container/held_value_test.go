package container

import (
    "context"
    "errors"
    "fmt"
    "reflect"
    "slices"
    "strings"
    "sync"
    "sync/atomic"
    "testing"
    "time"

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

func requireClosed(t *testing.T, closer containercontract.ContextCloser) {
    t.Helper()

    if closeErr := closer.CloseWithContext(context.Background()); nil != closeErr {
        t.Fatalf("unexpected close error: %v", closeErr)
    }
}

func TestScope_ACapturedValueTheContainerHoldsByTheCloseIsLeftOpen(t *testing.T) {
    background := context.Background()

    for name, file := range map[string]func(containerInstance containercontract.Container, scopeInstance containercontract.Scope, shared *recordingScopedService){
        "built by the container": func(containerInstance containercontract.Container, scopeInstance containercontract.Scope, shared *recordingScopedService) {
            _ = containerInstance.MustGet(background, "shared")
        },
        "built by the container through the scope": func(containerInstance containercontract.Container, scopeInstance containercontract.Scope, shared *recordingScopedService) {
            _ = scopeInstance.MustGet(background, "shared")
        },
        "installed on the container": func(containerInstance containercontract.Container, scopeInstance containercontract.Scope, shared *recordingScopedService) {
            containerInstance.MustOverrideInstance("shared", shared, OverrideOptions{})
        },
        "built and replaced on the container": func(containerInstance containercontract.Container, scopeInstance containercontract.Scope, shared *recordingScopedService) {
            _ = containerInstance.MustGet(background, "shared")
            containerInstance.MustOverrideInstance("shared", &recordingScopedService{name: "replacement", recorder: shared.recorder}, OverrideOptions{})
        },
        "evicted from the scope": func(containerInstance containercontract.Container, scopeInstance containercontract.Scope, shared *recordingScopedService) {
            scopeInstance.MustOverrideInstance("current", &recordingScopedService{name: "handed", recorder: shared.recorder}, OverrideOptions{ClosedWithScope: true})
            _ = containerInstance.MustGet(background, "shared")
        },
    } {
        for _, warmIndex := range []bool{true, false} {
            t.Run(fmt.Sprintf("%s, warm index %v", name, warmIndex), func(t *testing.T) {
                recorder := &scopedCloseRecorder{}
                shared := &recordingScopedService{name: "shared", recorder: recorder}
                containerInstance := NewContainer(ContainerConfig{})

                MustRegister[*recordingScopedService](
                    containerInstance,
                    "shared",
                    func(containercontract.Resolver) (*recordingScopedService, error) {
                        return shared, nil
                    },
                    RegisterOptions{TypeRegistrationDisabled: true},
                )
                MustRegisterScoped[*recordingScopedService](
                    containerInstance,
                    "current",
                    func(containercontract.Resolver) (*recordingScopedService, error) {
                        return shared, nil
                    },
                    RegisterOptions{},
                )
                MustRegisterScoped[*recordingScopedService](
                    containerInstance,
                    "own",
                    func(containercontract.Resolver) (*recordingScopedService, error) {
                        return &recordingScopedService{name: "own", recorder: recorder}, nil
                    },
                    RegisterOptions{TypeRegistrationDisabled: true},
                )

                scopeInstance := containerInstance.NewScope()
                _ = MustFromResolverByType[*recordingScopedService](background, scopeInstance)
                file(containerInstance, scopeInstance, shared)

                if true == warmIndex {
                    _ = scopeInstance.MustGet(background, "own")
                }

                requireClosed(t, scopeInstance)

                if true == slices.Contains(recorder.recorded(), "shared") {
                    t.Fatalf("expected the shared service left open, got %v", recorder.recorded())
                }

                if warmIndex != slices.Contains(recorder.recorded(), "own") {
                    t.Fatalf("expected the scope's own service closed, got %v", recorder.recorded())
                }

                requireClosed(t, containerInstance)

                closes := 0
                for _, closed := range recorder.recorded() {
                    if "shared" == closed {
                        closes = closes + 1
                    }
                }
                if 1 != closes {
                    t.Fatalf("expected the shared service closed once by the container, got %d", closes)
                }
            })
        }
    }
}

func TestScope_ACapturedValueNoContainerHoldsIsClosedWithTheScope(t *testing.T) {
    background := context.Background()
    recorder := &scopedCloseRecorder{}
    captured := &recordingScopedService{name: "captured", recorder: recorder}
    containerInstance := NewContainer(ContainerConfig{})
    MustRegisterScoped[*recordingScopedService](
        containerInstance,
        "current",
        func(containercontract.Resolver) (*recordingScopedService, error) {
            return captured, nil
        },
        RegisterOptions{},
    )

    scopeInstance := containerInstance.NewScope()
    _ = scopeInstance.MustGet(background, "current")
    requireClosed(t, scopeInstance)

    requireRecorded(t, recorder, "after the scope's close", "captured")
}

func TestScope_AValueHandedToTheScopeIsClosedWithItWhenTheContainerFilesItLater(t *testing.T) {
    background := context.Background()

    for name, evict := range map[string]bool{"still installed": false, "evicted by a later installation": true} {
        t.Run(name, func(t *testing.T) {
            recorder := &scopedCloseRecorder{}
            handed := &recordingScopedService{name: "handed", recorder: recorder}
            containerInstance := NewContainer(ContainerConfig{})
            MustRegister[*recordingScopedService](
                containerInstance,
                "shared",
                func(containercontract.Resolver) (*recordingScopedService, error) {
                    return handed, nil
                },
                RegisterOptions{TypeRegistrationDisabled: true},
            )

            scopeInstance := containerInstance.NewScope()
            scopeInstance.MustOverrideInstance("handed", handed, OverrideOptions{ClosedWithScope: true})
            _ = containerInstance.MustGet(background, "shared")

            expected := []string{"handed"}
            if true == evict {
                scopeInstance.MustOverrideInstance("handed", &recordingScopedService{name: "later", recorder: recorder}, OverrideOptions{ClosedWithScope: true})
                expected = []string{"later", "handed"}
            }

            requireClosed(t, scopeInstance)
            requireRecorded(t, recorder, "after the scope's close", expected...)
        })
    }
}

func TestScope_ACapturedValueIsLeftOpenWhenTheContainerClosedFirst(t *testing.T) {
    background := context.Background()
    recorder := &scopedCloseRecorder{}
    shared := &recordingScopedService{name: "shared", recorder: recorder}
    containerInstance := NewContainer(ContainerConfig{})
    MustRegister[*recordingScopedService](
        containerInstance,
        "shared",
        func(containercontract.Resolver) (*recordingScopedService, error) {
            return shared, nil
        },
        RegisterOptions{TypeRegistrationDisabled: true},
    )
    MustRegisterScoped[*recordingScopedService](
        containerInstance,
        "current",
        func(containercontract.Resolver) (*recordingScopedService, error) {
            return shared, nil
        },
        RegisterOptions{TypeRegistrationDisabled: true},
    )

    scopeInstance := containerInstance.NewScope()
    _ = scopeInstance.MustGet(background, "current")
    _ = containerInstance.MustGet(background, "shared")

    requireClosed(t, containerInstance)
    requireClosed(t, scopeInstance)

    requireRecorded(t, recorder, "after both closes", "shared")
}

func TestScope_ClosesWhileTheContainerFilesLeaveTheSharedServicesOpen(t *testing.T) {
    background := context.Background()
    recorder := &scopedCloseRecorder{}
    shared := &recordingScopedService{name: "shared", recorder: recorder}
    containerInstance := NewContainer(ContainerConfig{})
    MustRegister[*recordingScopedService](
        containerInstance,
        "shared",
        func(containercontract.Resolver) (*recordingScopedService, error) {
            return shared, nil
        },
        RegisterOptions{TypeRegistrationDisabled: true},
    )
    MustRegisterScoped[*recordingScopedService](
        containerInstance,
        "current",
        func(containercontract.Resolver) (*recordingScopedService, error) {
            return shared, nil
        },
        RegisterOptions{TypeRegistrationDisabled: true},
    )
    _ = containerInstance.MustGet(background, "shared")

    var waitGroup sync.WaitGroup
    for worker := 0; worker < 8; worker++ {
        filedName := fmt.Sprintf("filed.%d", worker)
        MustRegister[*recordingScopedService](
            containerInstance,
            filedName,
            func(containercontract.Resolver) (*recordingScopedService, error) {
                return nil, errors.New("only installed")
            },
            RegisterOptions{TypeRegistrationDisabled: true},
        )

        waitGroup.Add(1)
        go func() {
            defer waitGroup.Done()

            for round := 0; round < 50; round++ {
                scopeInstance := containerInstance.NewScope()
                if _, getErr := scopeInstance.Get(background, "current"); nil != getErr {
                    t.Errorf("unexpected resolution error: %v", getErr)
                }
                if overrideErr := containerInstance.OverrideInstance(filedName, &recordingScopedService{name: "filed", recorder: recorder}, OverrideOptions{}); nil != overrideErr {
                    t.Errorf("unexpected override error: %v", overrideErr)
                }

                var closes sync.WaitGroup
                closes.Add(1)
                go func() {
                    defer closes.Done()
                    _ = scopeInstance.CloseWithContext(background)
                }()
                _ = scopeInstance.CloseWithContext(background)
                closes.Wait()
            }
        }()
    }
    waitGroup.Wait()

    requireRecorded(t, recorder, "after the scopes' closes")
}

func BenchmarkScope_OneLazyServiceBuiltPerScope(b *testing.B) {
    background := context.Background()
    const serviceCount = 2000

    b.ReportAllocs()
    for b.Loop() {
        containerInstance := NewContainer(ContainerConfig{})
        recorder := &scopedCloseRecorder{}
        MustRegisterScoped[*recordingScopedService](
            containerInstance,
            "own",
            func(containercontract.Resolver) (*recordingScopedService, error) {
                return &recordingScopedService{recorder: recorder}, nil
            },
            RegisterOptions{TypeRegistrationDisabled: true},
        )

        for serviceIndex := 0; serviceIndex < serviceCount; serviceIndex++ {
            serviceName := fmt.Sprintf("held.%d", serviceIndex)
            MustRegister[*recordingScopedService](
                containerInstance,
                serviceName,
                func(containercontract.Resolver) (*recordingScopedService, error) {
                    return &recordingScopedService{recorder: recorder}, nil
                },
                RegisterOptions{TypeRegistrationDisabled: true},
            )

            scopeInstance := containerInstance.NewScope()
            _ = scopeInstance.MustGet(background, serviceName)
            _ = scopeInstance.MustGet(background, "own")
            _ = scopeInstance.CloseWithContext(background)
        }
    }
}

func BenchmarkScope_CloseWithOneScopedService(b *testing.B) {
    background := context.Background()

    for name, coldIndex := range map[string]bool{"warm index": false, "cold index": true} {
        b.Run(name, func(b *testing.B) {
            containerInstance := NewContainer(ContainerConfig{})
            recorder := &scopedCloseRecorder{}
            heldNames := []string{"filed"}
            for serviceIndex := 0; serviceIndex < 60; serviceIndex++ {
                heldNames = append(heldNames, fmt.Sprintf("held.%d", serviceIndex))
            }
            for _, heldName := range heldNames {
                MustRegister[*recordingScopedService](
                    containerInstance,
                    heldName,
                    func(containercontract.Resolver) (*recordingScopedService, error) {
                        return &recordingScopedService{recorder: recorder}, nil
                    },
                    RegisterOptions{TypeRegistrationDisabled: true},
                )
                _ = containerInstance.MustGet(background, heldName)
            }
            MustRegisterScoped[*recordingScopedService](
                containerInstance,
                "own",
                func(containercontract.Resolver) (*recordingScopedService, error) {
                    return &recordingScopedService{recorder: recorder}, nil
                },
                RegisterOptions{TypeRegistrationDisabled: true},
            )
            filed := &recordingScopedService{recorder: recorder}

            b.ReportAllocs()
            for b.Loop() {
                scopeInstance := containerInstance.NewScope()
                _ = scopeInstance.MustGet(background, "own")
                if true == coldIndex {
                    containerInstance.MustOverrideInstance("filed", filed, OverrideOptions{})
                }
                _ = scopeInstance.CloseWithContext(background)
                recorder.order = nil
            }
        })
    }
}

type unidentifiedClosingValue struct {
    recorder *scopedCloseRecorder
    names    []string
}

func (instance unidentifiedClosingValue) CloseWithContext(context.Context) error {
    instance.recorder.record(instance.names[0])

    return nil
}

func leftOpenDoors() map[string]func(containerInstance containercontract.Container) (containercontract.ScopedRegistrar, func() containercontract.Scope) {
    return map[string]func(containerInstance containercontract.Container) (containercontract.ScopedRegistrar, func() containercontract.Scope){
        "the container's door": func(containerInstance containercontract.Container) (containercontract.ScopedRegistrar, func() containercontract.Scope) {
            return containerInstance.(containercontract.ScopedRegistrar), containerInstance.NewScope
        },
        "the scope's door": func(containerInstance containercontract.Container) (containercontract.ScopedRegistrar, func() containercontract.Scope) {
            scopeInstance := containerInstance.NewScope()

            return scopeInstance.(containercontract.ScopedRegistrar), func() containercontract.Scope { return scopeInstance }
        },
    }
}

func TestScope_AServiceDeclaredLeftOpenIsNeverClosedByTheScope(t *testing.T) {
    background := context.Background()

    for door, open := range leftOpenDoors() {
        for name, use := range map[string]func(scopeInstance containercontract.Scope, recorder *scopedCloseRecorder){
            "resolved by name": func(scopeInstance containercontract.Scope, _ *scopedCloseRecorder) {
                _ = scopeInstance.MustGet(background, "declared")
                _ = scopeInstance.MustGet(background, "declared.unidentified")
            },
            "resolved by type": func(scopeInstance containercontract.Scope, _ *scopedCloseRecorder) {
                _ = MustFromResolverByType[*recordingScopedService](background, scopeInstance)
                _ = MustFromResolverByType[unidentifiedClosingValue](background, scopeInstance)
            },
            "evicted by the installation of its name": func(scopeInstance containercontract.Scope, recorder *scopedCloseRecorder) {
                _ = MustFromResolverByType[*recordingScopedService](background, scopeInstance)
                _ = MustFromResolverByType[unidentifiedClosingValue](background, scopeInstance)
                scopeInstance.MustOverrideInstance("declared", &recordingScopedService{name: "handed", recorder: recorder}, OverrideOptions{ClosedWithScope: true})
                scopeInstance.MustOverrideInstance("declared.unidentified", unidentifiedClosingValue{recorder: recorder, names: []string{"handed unidentified"}}, OverrideOptions{ClosedWithScope: true})
            },
        } {
            t.Run(door+", "+name, func(t *testing.T) {
                recorder := &scopedCloseRecorder{}
                containerInstance := NewContainer(ContainerConfig{})
                registrar, scopeOf := open(containerInstance)
                MustRegisterScoped[*recordingScopedService](
                    registrar,
                    "declared",
                    func(containercontract.Resolver) (*recordingScopedService, error) {
                        return &recordingScopedService{name: "shared", recorder: recorder}, nil
                    },
                    RegisterOptions{LeftOpenByScope: true},
                )
                MustRegisterScoped[unidentifiedClosingValue](
                    registrar,
                    "declared.unidentified",
                    func(containercontract.Resolver) (unidentifiedClosingValue, error) {
                        return unidentifiedClosingValue{recorder: recorder, names: []string{"shared unidentified"}}, nil
                    },
                    RegisterOptions{LeftOpenByScope: true},
                )

                scopeInstance := scopeOf()
                use(scopeInstance, recorder)
                requireClosed(t, scopeInstance)

                recorded := recorder.recorded()
                slices.Sort(recorded)
                expected := []string{}
                if "evicted by the installation of its name" == name {
                    expected = []string{"handed", "handed unidentified"}
                }
                if false == slices.Equal(expected, recorded) {
                    t.Fatalf("expected the closes %v, got %v", expected, recorded)
                }
            })
        }
    }
}

func TestScope_AnAliasDeclaredLeftOpenLeavesTheScopesOwnServiceToItsRegistration(t *testing.T) {
    background := context.Background()

    for door, open := range leftOpenDoors() {
        for name, order := range map[string][]string{
            "the owner first": {"owner", "alias"},
            "the alias first": {"alias", "owner"},
        } {
            t.Run(door+", "+name, func(t *testing.T) {
                recorder := &scopedCloseRecorder{}
                registrar, scopeOf := open(NewContainer(ContainerConfig{}))
                MustRegisterScoped[*recordingScopedService](
                    registrar,
                    "owner",
                    func(containercontract.Resolver) (*recordingScopedService, error) {
                        return &recordingScopedService{name: "owned", recorder: recorder}, nil
                    },
                    RegisterOptions{},
                )
                MustRegisterScoped[containercontract.ContextCloser](
                    registrar,
                    "alias",
                    func(resolver containercontract.Resolver) (containercontract.ContextCloser, error) {
                        return MustFromResolver[*recordingScopedService](background, resolver, "owner"), nil
                    },
                    RegisterOptions{LeftOpenByScope: true},
                )

                scopeInstance := scopeOf()
                for _, serviceName := range order {
                    _ = scopeInstance.MustGet(background, serviceName)
                }
                requireClosed(t, scopeInstance)

                requireRecorded(t, recorder, "the scope's close", "owned")
            })
        }
    }
}

func TestScope_ACloseThatCreatedNothingLeavesTheIndexBuiltForTheNext(t *testing.T) {
    containerInstance := NewContainer(ContainerConfig{}).(*container)

    requireClosed(t, containerInstance.NewScope())

    if nil == containerInstance.heldValues {
        t.Fatal("expected the first close to build the index, so the next one takes the container's lock for reading")
    }

    built := containerInstance.heldValues
    closed := make(chan error, 1)
    scopeInstance := containerInstance.NewScope()

    containerInstance.mutex.RLock()
    defer containerInstance.mutex.RUnlock()

    go func() {
        closed <- scopeInstance.CloseWithContext(context.Background())
    }()

    select {
    case closeErr := <-closed:
        if nil != closeErr || built != containerInstance.heldValues {
            t.Fatalf("expected the second close to read the index the first one built, got %v", closeErr)
        }
    case <-time.After(5 * time.Second):
        t.Fatal("expected the second close to share the container's lock with a reader")
    }
}

func TestScope_AServiceBuiltAfterTheIndexGrowsItInsteadOfDroppingIt(t *testing.T) {
    background := context.Background()
    recorder := &scopedCloseRecorder{}
    containerInstance := NewContainer(ContainerConfig{}).(*container)

    MustRegister[*recordingScopedService](
        containerInstance,
        "pool",
        func(containercontract.Resolver) (*recordingScopedService, error) {
            return &recordingScopedService{name: "pool", recorder: recorder}, nil
        },
        RegisterOptions{TypeRegistrationDisabled: true},
    )
    MustRegisterScoped[*recordingScopedService](
        containerInstance,
        "pool.current",
        func(resolver containercontract.Resolver) (*recordingScopedService, error) {
            return resolver.MustGet(background, "pool").(*recordingScopedService), nil
        },
        RegisterOptions{TypeRegistrationDisabled: true},
    )

    requireClosed(t, containerInstance.NewScope())
    built := containerInstance.heldValues

    scopeInstance := containerInstance.NewScope()
    _ = scopeInstance.MustGet(background, "pool.current")
    requireClosed(t, scopeInstance)

    if nil == built || built != containerInstance.heldValues {
        t.Fatal("expected the build to keep the index")
    }

    requireRecorded(t, recorder, "the scope's close")
}

func TestScope_AValueDeclaredLeftOpenAndHandedToTheScopeIsClosedWithIt(t *testing.T) {
    background := context.Background()

    for name, handedFirst := range map[string]bool{"handed first": true, "declared first": false} {
        t.Run(name, func(t *testing.T) {
            recorder := &scopedCloseRecorder{}
            shared := &recordingScopedService{name: "shared", recorder: recorder}
            containerInstance := NewContainer(ContainerConfig{})
            MustRegisterScoped[*recordingScopedService](
                containerInstance,
                "declared",
                func(containercontract.Resolver) (*recordingScopedService, error) {
                    return shared, nil
                },
                RegisterOptions{TypeRegistrationDisabled: true, LeftOpenByScope: true},
            )

            scopeInstance := containerInstance.NewScope()
            if false == handedFirst {
                _ = scopeInstance.MustGet(background, "declared")
            }
            scopeInstance.MustOverrideInstance("handed", shared, OverrideOptions{ClosedWithScope: true})
            _ = scopeInstance.MustGet(background, "declared")

            requireClosed(t, scopeInstance)
            requireRecorded(t, recorder, "after the scope's close", "shared")
        })
    }
}

func TestScope_ADiscardedValueDeclaredLeftOpenIsNotClosed(t *testing.T) {
    background := context.Background()

    for name, discard := range map[string]func(scopeInstance containercontract.Scope) error{
        "beaten by an override": func(scopeInstance containercontract.Scope) error {
            return scopeInstance.OverrideInstance("declared", &recordingScopedService{name: "override"}, OverrideOptions{})
        },
        "answered to a closed scope": func(scopeInstance containercontract.Scope) error {
            return scopeInstance.CloseWithContext(background)
        },
    } {
        t.Run(name, func(t *testing.T) {
            recorder := &scopedCloseRecorder{}
            containerInstance := NewContainer(ContainerConfig{})
            var scopeInstance containercontract.Scope
            MustRegisterScoped[*recordingScopedService](
                containerInstance,
                "declared",
                func(containercontract.Resolver) (*recordingScopedService, error) {
                    return &recordingScopedService{name: "shared", recorder: recorder}, discard(scopeInstance)
                },
                RegisterOptions{TypeRegistrationDisabled: true, LeftOpenByScope: true},
            )

            scopeInstance = containerInstance.NewScope()
            _, _ = scopeInstance.Get(background, "declared")
            requireClosed(t, scopeInstance)

            requireRecorded(t, recorder, "after the discard")
        })
    }
}

func TestScope_AValueCarryingCloseAloneIsAdmittedWhenDeclaredLeftOpen(t *testing.T) {
    background := context.Background()

    for door, open := range leftOpenDoors() {
        t.Run(door, func(t *testing.T) {
            pool := &closeOnlyPool{}
            registrar, scopeOf := open(NewContainer(ContainerConfig{}))
            MustRegisterScoped[*closeOnlyPool](
                registrar,
                "pool",
                func(containercontract.Resolver) (*closeOnlyPool, error) {
                    return pool, nil
                },
                RegisterOptions{LeftOpenByScope: true},
            )
            MustRegisterScoped[closeOnlyPoolReader](
                registrar,
                "pool.reader",
                func(containercontract.Resolver) (closeOnlyPoolReader, error) {
                    return pool, nil
                },
                RegisterOptions{LeftOpenByScope: true},
            )

            scopeInstance := scopeOf()
            for _, serviceName := range []string{"pool", "pool.reader"} {
                if answered, getErr := scopeInstance.Get(background, serviceName); nil != getErr || pool != answered {
                    t.Fatalf("expected the pool of %q, got %v %v", serviceName, answered, getErr)
                }
            }
            requireClosed(t, scopeInstance)

            if 0 != pool.closes {
                t.Fatalf("expected the pool left open, got %d closes", pool.closes)
            }
        })
    }
}

func TestRegister_AContainerRegistrationRefusesLeftOpenByScope(t *testing.T) {
    containerInstance := NewContainer(ContainerConfig{})
    registerErr := Register[*recordingScopedService](
        containerInstance,
        "shared",
        func(containercontract.Resolver) (*recordingScopedService, error) {
            return &recordingScopedService{}, nil
        },
        RegisterOptions{LeftOpenByScope: true},
    )

    if nil == registerErr || false == strings.Contains(registerErr.Error(), "LeftOpenByScope") {
        t.Fatalf("expected the option refused by name, got %v", registerErr)
    }

    if true == containerInstance.Has("shared") {
        t.Fatalf("expected nothing registered")
    }
}

func TestRegisterScoped_ARefusedRegistrationLeavesNoLeftOpenDeclaration(t *testing.T) {
    background := context.Background()

    for door, open := range leftOpenDoors() {
        t.Run(door, func(t *testing.T) {
            recorder := &scopedCloseRecorder{}
            registrar, scopeOf := open(NewContainer(ContainerConfig{}))
            provider := func(containercontract.Resolver) (*recordingScopedService, error) {
                return &recordingScopedService{name: "own", recorder: recorder}, nil
            }
            MustRegisterScoped[*recordingScopedService](registrar, "first", provider, RegisterOptions{})

            if registerErr := RegisterScoped[*recordingScopedService](registrar, "second", provider, RegisterOptions{LeftOpenByScope: true}); nil == registerErr {
                t.Fatalf("expected the second registration of the type refused")
            }
            MustRegisterScoped[*recordingScopedService](registrar, "second", provider, RegisterOptions{TypeRegistrationDisabled: true})

            scopeInstance := scopeOf()
            _ = scopeInstance.MustGet(background, "second")
            requireClosed(t, scopeInstance)
            requireRecorded(t, recorder, "after the scope's close", "own")
        })
    }
}

func TestScope_AServiceKeptUnderItsTypeAloneFollowsTheSameOwnership(t *testing.T) {
    recorder := &scopedCloseRecorder{}
    scopeInstance := NewContainer(ContainerConfig{}).NewScope()

    for _, filing := range []struct {
        serviceType     reflect.Type
        value           any
        heldByContainer bool
    }{
        {serviceType: reflect.TypeOf((*comparableClosingValue)(nil)), value: comparableClosingValue{name: "own", recorder: recorder}},
        {serviceType: reflect.TypeOf((*containercontract.ContextCloser)(nil)).Elem(), value: &recordingScopedService{name: "shared", recorder: recorder}, heldByContainer: true},
    } {
        if _, _, storeErr := scopeInstance.(*scope).storeCreatedInstance("", filing.serviceType, filing.value, filing.heldByContainer, false); nil != storeErr {
            t.Fatalf("unexpected filing error of %s: %v", filing.serviceType, storeErr)
        }
    }

    requireClosed(t, scopeInstance)
    requireRecorded(t, recorder, "after the scope's close", "own")
}

func TestScope_ADiscardedAliasOfAServiceKeptUnderItsTypeAloneIsNotClosed(t *testing.T) {
    background := context.Background()
    recorder := &scopedCloseRecorder{}
    containerInstance := NewContainer(ContainerConfig{})
    var scopeInstance containercontract.Scope

    live := &recordingScopedService{name: "live", recorder: recorder}
    MustRegisterScoped[*recordingScopedService](
        containerInstance,
        "alias",
        func(containercontract.Resolver) (*recordingScopedService, error) {
            return live, scopeInstance.CloseWithContext(background)
        },
        RegisterOptions{TypeRegistrationDisabled: true},
    )

    scopeInstance = containerInstance.NewScope()
    if _, _, storeErr := scopeInstance.(*scope).storeCreatedInstance("", reflect.TypeOf(live), live, false, false); nil != storeErr {
        t.Fatalf("unexpected filing error: %v", storeErr)
    }

    if _, getErr := scopeInstance.Get(background, "alias"); false == errors.Is(getErr, ErrScopeClosed) {
        t.Fatalf("expected the scope's refusal, got %v", getErr)
    }

    requireRecorded(t, recorder, "after the scope's close", "live")

    if filing := scopeInstance.(*scope).filingAtClose; nil != filing.installed || nil != filing.createdByType {
        t.Fatalf("expected nothing kept once the creation settled, got %v", filing)
    }
}
