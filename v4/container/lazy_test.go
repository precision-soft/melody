package container

import (
    "context"
    "errors"
    "strings"
    "sync"
    "testing"
    "time"

    containercontract "github.com/precision-soft/melody/v4/container/contract"
)

func TestLazyService_DefersResolutionUntilFirstGet(t *testing.T) {
    serviceContainer := NewContainer(ContainerConfig{})

    resolveCount := 0
    MustRegister[string](serviceContainer, "service.lazy.value", func(resolver containercontract.Resolver) (string, error) {
        resolveCount++

        return "resolved", nil
    }, RegisterOptions{})

    lazy := Lazy[string](serviceContainer, "service.lazy.value")
    if 0 != resolveCount {
        t.Fatalf("expected no resolution before the first Get, got %d", resolveCount)
    }

    if "resolved" != lazy.getOver(t.Context()) {
        t.Fatalf("expected the resolved value on first Get")
    }

    if "resolved" != lazy.getOver(t.Context()) {
        t.Fatalf("expected the memoized value on the second Get")
    }

    if 1 != resolveCount {
        t.Fatalf("expected exactly one resolution, got %d", resolveCount)
    }
}

func TestLazyService_ResolvesProviderRegisteredAfterTheHandle(t *testing.T) {
    serviceContainer := NewContainer(ContainerConfig{})

    lazy := Lazy[string](serviceContainer, "service.lazy.late")

    MustRegister[string](serviceContainer, "service.lazy.late", func(resolver containercontract.Resolver) (string, error) {
        return "late", nil
    }, RegisterOptions{})

    if "late" != lazy.getOver(t.Context()) {
        t.Fatalf("expected the lazily-registered value")
    }
}

func TestLazyService_ResolveReportsMissingService(t *testing.T) {
    serviceContainer := NewContainer(ContainerConfig{})

    lazy := Lazy[string](serviceContainer, "service.lazy.absent")

    _, resolveErr := lazy.resolveOver(t.Context())
    if nil == resolveErr {
        t.Fatalf("expected an error resolving an unregistered service")
    }
}

func TestLazyService_RetriesResolutionAfterFailure(t *testing.T) {
    serviceContainer := NewContainer(ContainerConfig{})

    resolveCount := 0
    MustRegister[string](serviceContainer, "service.lazy.flaky", func(resolver containercontract.Resolver) (string, error) {
        resolveCount++

        if 1 == resolveCount {
            return "", errors.New("store not reachable yet")
        }

        return "recovered", nil
    }, RegisterOptions{})

    lazy := Lazy[string](serviceContainer, "service.lazy.flaky")

    _, firstErr := lazy.resolveOver(t.Context())
    if nil == firstErr {
        t.Fatalf("expected the first resolution failure to surface")
    }

    value, secondErr := lazy.resolveOver(t.Context())
    if nil != secondErr {
        t.Fatalf("expected the second resolution to retry the resolver and succeed, got %v", secondErr)
    }

    if "recovered" != value {
        t.Fatalf("expected the recovered value, got %q", value)
    }

    if "recovered" != lazy.getOver(t.Context()) {
        t.Fatalf("expected the memoized value after the successful resolution")
    }

    if 2 != resolveCount {
        t.Fatalf("expected the success to be memoized after two attempts, got %d", resolveCount)
    }
}

func TestLazyService_ResolverReachingBackIntoTheHandleIsNotDeadlocked(t *testing.T) {
    depth := 0
    var handle *LazyService[string]
    handle = &LazyService[string]{
        resolve: func(runtimeInstance containercontract.Runtime) (string, error) {
            depth++
            if 1 < depth {
                return "", errors.New("cycle detected by the resolution stack")
            }

            _, innerErr := handle.resolveOver(t.Context())
            if nil != innerErr {
                return "", innerErr
            }

            return "unreachable", nil
        },
    }

    resolved := make(chan error, 1)
    go func() {
        _, resolveErr := handle.resolveOver(t.Context())
        resolved <- resolveErr
    }()

    select {
    case resolveErr := <-resolved:
        if nil == resolveErr {
            t.Fatal("expected the reentrant resolution to surface the cycle error")
        }
    case <-time.After(2 * time.Second):
        t.Fatal("expected the reentrant resolution to return instead of deadlocking on the handle's lock")
    }
}

type lazyProbeItem struct {
    name string
}

func TestLazyService_NilYieldIsNotMemoized(t *testing.T) {
    resolveCount := 0
    handle := &LazyService[*lazyProbeItem]{
        resolve: func(runtimeInstance containercontract.Runtime) (*lazyProbeItem, error) {
            resolveCount++
            if 1 == resolveCount {
                return nil, nil
            }

            return &lazyProbeItem{name: "real"}, nil
        },
    }

    firstValue, firstErr := handle.resolveOver(t.Context())
    if nil != firstErr {
        t.Fatalf("expected the nil yield to pass through without an error, got %v", firstErr)
    }

    if nil != firstValue {
        t.Fatalf("expected the first resolution to yield nil, got %+v", firstValue)
    }

    secondValue, secondErr := handle.resolveOver(t.Context())
    if nil != secondErr {
        t.Fatalf("expected the second resolution to retry the resolver, got %v", secondErr)
    }

    if nil == secondValue || "real" != secondValue.name {
        t.Fatalf("expected the retried resolution to yield the real value, got %+v", secondValue)
    }

    if "real" != handle.getOver(t.Context()).name {
        t.Fatalf("expected the memoized value after the successful resolution")
    }

    if 2 != resolveCount {
        t.Fatalf("expected the nil yield not to be memoized and the success to be, got %d resolutions", resolveCount)
    }
}

/* asserts race-freedom only: the value assertion holds whether or not Resolve synchronizes its memo */
func TestLazyService_GetIsSafeForConcurrentUse(t *testing.T) {
    serviceContainer := NewContainer(ContainerConfig{})

    MustRegister[string](serviceContainer, "service.lazy.concurrent", func(resolver containercontract.Resolver) (string, error) {
        return "shared", nil
    }, RegisterOptions{})

    lazy := Lazy[string](serviceContainer, "service.lazy.concurrent")

    var waitGroup sync.WaitGroup
    for index := 0; index < 32; index++ {
        waitGroup.Add(1)
        go func() {
            defer waitGroup.Done()

            if "shared" != lazy.getOver(t.Context()) {
                t.Errorf("expected the shared value under concurrent Get")
            }
        }()
    }

    waitGroup.Wait()
}

func TestLazyService_GetRefusesANilYieldByName(t *testing.T) {
    handle := &LazyService[*lazyProbeItem]{
        resolve: func(runtimeInstance containercontract.Runtime) (*lazyProbeItem, error) {
            return nil, nil
        },
    }

    defer func() {
        recoveredValue := recover()
        if nil == recoveredValue {
            t.Fatalf("expected the nil yield to panic on the Get door")
        }

        recoveredErr, isError := recoveredValue.(error)
        if false == isError {
            t.Fatalf("expected an error panic value, got %#v", recoveredValue)
        }

        if "lazy service resolved to nil" != recoveredErr.Error() {
            t.Fatalf("unexpected panic message: %q", recoveredErr.Error())
        }
    }()

    _ = handle.getOver(t.Context())
}

func TestLazyService_GetCarriesTheResolversOwnFailure(t *testing.T) {
    handle := &LazyService[*lazyProbeItem]{
        resolve: func(runtimeInstance containercontract.Runtime) (*lazyProbeItem, error) {
            return nil, errors.New("the resolver refused")
        },
    }

    defer func() {
        recoveredValue := recover()
        if nil == recoveredValue {
            t.Fatalf("expected the failed resolution to panic on the Get door")
        }

        recoveredErr, isError := recoveredValue.(error)
        if false == isError {
            t.Fatalf("expected an error panic value, got %#v", recoveredValue)
        }

        if "the resolver refused" != recoveredErr.Error() {
            t.Fatalf("unexpected panic message: %q", recoveredErr.Error())
        }
    }()

    _ = handle.getOver(t.Context())
}

func TestLazyByType_ResolvesTheServiceOnFirstUse(t *testing.T) {
    serviceContainer := NewContainer(ContainerConfig{})

    resolutionCount := 0

    registerErr := RegisterType[*registerScopedProbe](
        serviceContainer,
        func(resolver containercontract.Resolver) (*registerScopedProbe, error) {
            resolutionCount++

            return &registerScopedProbe{value: "lazy by type"}, nil
        },
        RegisterOptions{},
    )
    if nil != registerErr {
        t.Fatalf("unexpected register error: %v", registerErr)
    }

    lazyService := LazyByType[*registerScopedProbe](serviceContainer)

    if 0 != resolutionCount {
        t.Fatalf("expected the handle to resolve nothing before its first use, got %d resolutions", resolutionCount)
    }

    value := lazyService.getOver(t.Context())
    if "lazy by type" != value.value {
        t.Fatalf("unexpected resolved value: %#v", value)
    }

    if value != lazyService.getOver(t.Context()) {
        t.Fatalf("expected the second use to answer with the memoized value")
    }
}

func TestLazyByType_MissingRegistrationFailsThroughTheByTypeResolution(t *testing.T) {
    serviceContainer := NewContainer(ContainerConfig{})

    lazyService := LazyByType[*registerScopedOtherProbe](serviceContainer)

    _, resolveErr := lazyService.resolveOver(t.Context())
    if nil == resolveErr {
        t.Fatalf("expected the by-type resolution of an unregistered type to fail")
    }

    if false == strings.Contains(resolveErr.Error(), "service type is not registered") {
        t.Fatalf("expected the by-type refusal, got %q", resolveErr.Error())
    }
}

func TestLazyService_AClosedScopeTurnsTheHandleTerminal(t *testing.T) {
    serviceContainer := NewContainer(ContainerConfig{})

    registerErr := serviceContainer.RegisterScoped(
        "app.unit",
        func(resolver containercontract.Resolver) (*lazyProbeItem, error) {
            return &lazyProbeItem{}, nil
        },
        RegisterOptions{},
    )
    if nil != registerErr {
        t.Fatalf("unexpected register error: %v", registerErr)
    }

    requestScope := serviceContainer.NewScope()

    lazyService := Lazy[*lazyProbeItem](requestScope, "app.unit")

    if nil == lazyService.getOver(t.Context()) {
        t.Fatalf("expected the live scope to serve the value")
    }

    if closeErr := requestScope.CloseWithContext(context.Background()); nil != closeErr {
        t.Fatalf("unexpected close error: %v", closeErr)
    }

    _, resolveErr := lazyService.resolveOver(t.Context())
    if nil == resolveErr {
        t.Fatalf("expected a closed scope to end the handle")
    }

    if false == strings.Contains(resolveErr.Error(), "lazy service scope is closed") {
        t.Fatalf("expected the scope-is-closed refusal, got %q", resolveErr.Error())
    }

    if false == errors.Is(resolveErr, ErrScopeClosed) {
        t.Fatalf("expected the refusal to classify as ErrScopeClosed")
    }

    _, secondErr := lazyService.resolveOver(t.Context())
    if nil == secondErr || false == strings.Contains(secondErr.Error(), "lazy service scope is closed") {
        t.Fatalf("expected the terminal state to answer the same on every later call, got %v", secondErr)
    }

    if false == errors.Is(secondErr, ErrScopeClosed) {
        t.Fatalf("expected the terminal refusal to classify as ErrScopeClosed too")
    }
}

func TestLazyService_AScopeClosedBeforeFirstUseNeverRunsTheResolver(t *testing.T) {
    serviceContainer := NewContainer(ContainerConfig{})

    resolverRan := false
    registerErr := serviceContainer.RegisterScoped(
        "app.unit",
        func(resolver containercontract.Resolver) (*lazyProbeItem, error) {
            resolverRan = true
            return &lazyProbeItem{}, nil
        },
        RegisterOptions{},
    )
    if nil != registerErr {
        t.Fatalf("unexpected register error: %v", registerErr)
    }

    requestScope := serviceContainer.NewScope()

    lazyService := Lazy[*lazyProbeItem](requestScope, "app.unit")

    if closeErr := requestScope.CloseWithContext(context.Background()); nil != closeErr {
        t.Fatalf("unexpected close error: %v", closeErr)
    }

    _, resolveErr := lazyService.resolveOver(t.Context())
    if nil == resolveErr || false == strings.Contains(resolveErr.Error(), "lazy service scope is closed") {
        t.Fatalf("expected the scope-is-closed refusal before any resolution, got %v", resolveErr)
    }

    if true == resolverRan {
        t.Fatalf("expected the resolver never to run over a closed scope")
    }
}

func TestLazyService_TheTerminalHandleDropsItsReferences(t *testing.T) {
    serviceContainer := NewContainer(ContainerConfig{})

    registerErr := serviceContainer.RegisterScoped(
        "app.unit",
        func(resolver containercontract.Resolver) (*lazyProbeItem, error) {
            return &lazyProbeItem{}, nil
        },
        RegisterOptions{},
    )
    if nil != registerErr {
        t.Fatalf("unexpected register error: %v", registerErr)
    }

    requestScope := serviceContainer.NewScope()

    lazyService := Lazy[*lazyProbeItem](requestScope, "app.unit")
    _ = lazyService.getOver(t.Context())

    if closeErr := requestScope.CloseWithContext(context.Background()); nil != closeErr {
        t.Fatalf("unexpected close error: %v", closeErr)
    }

    _, _ = lazyService.resolveOver(t.Context())

    lazyService.mutex.Lock()
    defer lazyService.mutex.Unlock()

    if nil != lazyService.resolve || nil != lazyService.source {
        t.Fatalf("expected the closure and the resolver to be dropped")
    }

    if true == lazyService.resolved || nil != lazyService.value {
        t.Fatalf("expected the memoized value to be dropped")
    }
}

func TestLazyService_AContainerBackedHandleIsUntouchedByScopeLifecycles(t *testing.T) {
    serviceContainer := NewContainer(ContainerConfig{})

    buildCount := 0
    registerErr := serviceContainer.Register(
        "app.shared",
        func(resolver containercontract.Resolver) (*lazyProbeItem, error) {
            buildCount = buildCount + 1
            return &lazyProbeItem{}, nil
        },
        RegisterOptions{},
    )
    if nil != registerErr {
        t.Fatalf("unexpected register error: %v", registerErr)
    }

    lazyService := Lazy[*lazyProbeItem](serviceContainer, "app.shared")

    first := lazyService.getOver(t.Context())

    requestScope := serviceContainer.NewScope()
    if closeErr := requestScope.CloseWithContext(context.Background()); nil != closeErr {
        t.Fatalf("unexpected close error: %v", closeErr)
    }

    if first != lazyService.getOver(t.Context()) {
        t.Fatalf("expected the container-backed handle to keep serving its memoized value")
    }

    if 1 != buildCount {
        t.Fatalf("expected one build, got %d", buildCount)
    }
}

func TestLazyService_AContainerBackedHandleTurnsTerminalAfterContainerClose(t *testing.T) {
    serviceContainer := NewContainer(ContainerConfig{})

    registerErr := serviceContainer.Register(
        "app.shared",
        func(resolver containercontract.Resolver) (*lazyProbeItem, error) {
            return &lazyProbeItem{}, nil
        },
        RegisterOptions{},
    )
    if nil != registerErr {
        t.Fatalf("unexpected register error: %v", registerErr)
    }

    lazyService := Lazy[*lazyProbeItem](serviceContainer, "app.shared")

    _ = lazyService.getOver(t.Context())

    if closeErr := serviceContainer.CloseWithContext(context.Background()); nil != closeErr {
        t.Fatalf("unexpected close error: %v", closeErr)
    }

    _, resolveErr := lazyService.resolveOver(t.Context())
    if nil == resolveErr {
        t.Fatalf("expected the container-backed handle to refuse after the container closed, not serve the dead value")
    }

    if false == errors.Is(resolveErr, ErrContainerClosed) || true == errors.Is(resolveErr, ErrScopeClosed) {
        t.Fatalf("expected the container-backed handle to answer the container's sentinel, got %v", resolveErr)
    }

    if _, secondErr := lazyService.resolveOver(t.Context()); false == errors.Is(secondErr, ErrContainerClosed) {
        t.Fatalf("expected the terminal handle to answer the container's sentinel on every later call, got %v", secondErr)
    }
}

func TestLazyService_AHandleOverAContainerProvidersResolverAnswersTheContainersSentinelAfterClose(t *testing.T) {
    serviceContainer := NewContainer(ContainerConfig{})

    MustRegister[*lazyProbeItem](serviceContainer, "app.dependency", func(resolver containercontract.Resolver) (*lazyProbeItem, error) {
        return &lazyProbeItem{name: "dependency"}, nil
    }, RegisterOptions{})

    capturedHandle := (*LazyService[*lazyProbeItem])(nil)
    MustRegister[string](serviceContainer, "app.holder", func(resolver containercontract.Resolver) (string, error) {
        capturedHandle = Lazy[*lazyProbeItem](resolver, "app.dependency")

        return "holder", nil
    }, RegisterOptions{})

    MustFromResolver[string](t.Context(), serviceContainer, "app.holder")

    if _, resolveErr := capturedHandle.resolveOver(t.Context()); nil != resolveErr {
        t.Fatalf("expected the live container to serve the value, got %v", resolveErr)
    }

    if closeErr := serviceContainer.CloseWithContext(context.Background()); nil != closeErr {
        t.Fatalf("unexpected close error: %v", closeErr)
    }

    if _, resolveErr := capturedHandle.resolveOver(t.Context()); false == errors.Is(resolveErr, ErrContainerClosed) || true == errors.Is(resolveErr, ErrScopeClosed) {
        t.Fatalf("expected the handle over a container provider's resolver to answer the container's sentinel, got %v", resolveErr)
    }
}

type lazyTeardownReader struct {
    lazyHandle    *LazyService[*lazyProbeItem]
    directResolve func() (*lazyProbeItem, error)

    lazyErr   error
    directErr error
    ran       bool
}

func (instance *lazyTeardownReader) CloseWithContext(closeContext context.Context) error {
    instance.ran = true
    _, instance.lazyErr = instance.lazyHandle.resolveOver(context.Background())
    _, instance.directErr = instance.directResolve()

    return nil
}

func TestLazyService_AContainerBackedHandleServesTheClosingServiceDuringTheTeardown(t *testing.T) {
    serviceContainer := NewContainer(ContainerConfig{})

    MustRegister[*lazyProbeItem](serviceContainer, "app.dependency", func(resolver containercontract.Resolver) (*lazyProbeItem, error) {
        return &lazyProbeItem{name: "dependency"}, nil
    }, RegisterOptions{})

    reader := &lazyTeardownReader{
        lazyHandle: Lazy[*lazyProbeItem](serviceContainer, "app.dependency"),
        directResolve: func() (*lazyProbeItem, error) {
            return FromResolver[*lazyProbeItem](t.Context(), serviceContainer, "app.dependency")
        },
    }

    if _, resolveErr := reader.lazyHandle.resolveOver(t.Context()); nil != resolveErr {
        t.Fatalf("unexpected resolve error before the teardown: %v", resolveErr)
    }

    MustRegister[*lazyTeardownReader](serviceContainer, "app.reader", func(resolver containercontract.Resolver) (*lazyTeardownReader, error) {
        return reader, nil
    }, RegisterOptions{})
    MustFromResolver[*lazyTeardownReader](t.Context(), serviceContainer, "app.reader")

    if closeErr := serviceContainer.CloseWithContext(context.Background()); nil != closeErr {
        t.Fatalf("unexpected close error: %v", closeErr)
    }

    if false == reader.ran {
        t.Fatalf("the closing service never ran, so the teardown window was never observed")
    }

    if nil != reader.directErr {
        t.Fatalf("the direct door is expected to answer a closing service, got %v", reader.directErr)
    }

    if nil != reader.lazyErr {
        t.Fatalf("expected the handle to answer the closing service exactly as the direct door did, got %v", reader.lazyErr)
    }
}

func TestLazyService_AProviderResolverBackedHandleServesTheClosingServiceDuringTheTeardown(t *testing.T) {
    serviceContainer := NewContainer(ContainerConfig{})

    MustRegister[*lazyProbeItem](serviceContainer, "app.dependency", func(resolver containercontract.Resolver) (*lazyProbeItem, error) {
        return &lazyProbeItem{name: "dependency"}, nil
    }, RegisterOptions{})

    reader := &lazyTeardownReader{}

    MustRegister[*lazyTeardownReader](serviceContainer, "app.reader", func(resolver containercontract.Resolver) (*lazyTeardownReader, error) {
        reader.lazyHandle = Lazy[*lazyProbeItem](resolver, "app.dependency")
        reader.directResolve = func() (*lazyProbeItem, error) {
            return FromResolver[*lazyProbeItem](resolver.Runtime().Context(), resolver, "app.dependency")
        }

        return reader, nil
    }, RegisterOptions{})
    MustFromResolver[*lazyTeardownReader](t.Context(), serviceContainer, "app.reader")

    if _, resolveErr := reader.lazyHandle.resolveOver(t.Context()); nil != resolveErr {
        t.Fatalf("unexpected resolve error before the teardown: %v", resolveErr)
    }

    if closeErr := serviceContainer.CloseWithContext(context.Background()); nil != closeErr {
        t.Fatalf("unexpected close error: %v", closeErr)
    }

    if false == reader.ran {
        t.Fatalf("the closing service never ran, so the teardown window was never observed")
    }

    if nil != reader.directErr {
        t.Fatalf("the direct door is expected to answer a closing service, got %v", reader.directErr)
    }

    if nil != reader.lazyErr {
        t.Fatalf("expected the handle to answer the closing service exactly as the direct door did, got %v", reader.lazyErr)
    }
}

func TestLazyService_AScopeBackedHandleAndTheScopeDoorRefuseTogetherDuringTheScopeTeardown(t *testing.T) {
    serviceContainer := NewContainer(ContainerConfig{})

    MustRegisterScoped[*lazyProbeItem](serviceContainer, "scoped.dependency", func(resolver containercontract.Resolver) (*lazyProbeItem, error) {
        return &lazyProbeItem{name: "dependency"}, nil
    }, RegisterOptions{})

    reader := &lazyTeardownReader{}

    MustRegisterScoped[*lazyTeardownReader](serviceContainer, "scoped.reader", func(resolver containercontract.Resolver) (*lazyTeardownReader, error) {
        return reader, nil
    }, RegisterOptions{})

    scopeInstance := serviceContainer.NewScope()

    reader.lazyHandle = Lazy[*lazyProbeItem](scopeInstance, "scoped.dependency")
    reader.directResolve = func() (*lazyProbeItem, error) {
        return FromResolver[*lazyProbeItem](t.Context(), scopeInstance, "scoped.dependency")
    }

    if _, resolveErr := reader.lazyHandle.resolveOver(t.Context()); nil != resolveErr {
        t.Fatalf("unexpected resolve error before the teardown: %v", resolveErr)
    }

    MustFromResolver[*lazyTeardownReader](t.Context(), scopeInstance, "scoped.reader")

    if closeErr := scopeInstance.CloseWithContext(context.Background()); nil != closeErr {
        t.Fatalf("unexpected scope close error: %v", closeErr)
    }

    if false == reader.ran {
        t.Fatalf("the closing service never ran, so the scope teardown was never observed")
    }

    if nil == reader.directErr {
        t.Fatalf("expected the scope door to refuse a resolution during its own teardown")
    }

    if nil == reader.lazyErr || false == errors.Is(reader.lazyErr, ErrScopeClosed) {
        t.Fatalf("expected the scope-backed handle to stay terminal with the scope-is-closed refusal, got %v", reader.lazyErr)
    }
}

func TestLazyService_AScopedProviderResolverBackedHandleTurnsTerminalWithTheScope(t *testing.T) {
    serviceContainer := NewContainer(ContainerConfig{})

    MustRegisterScoped[*lazyProbeItem](serviceContainer, "scoped.unit", func(resolver containercontract.Resolver) (*lazyProbeItem, error) {
        return &lazyProbeItem{name: "per-request"}, nil
    }, RegisterOptions{})

    /* the holder carries its own type: two scoped registrations of one type collide on the canonical key */
    capturedHandle := (*LazyService[*lazyProbeItem])(nil)
    MustRegisterScoped[string](serviceContainer, "scoped.holder", func(resolver containercontract.Resolver) (string, error) {
        capturedHandle = Lazy[*lazyProbeItem](resolver, "scoped.unit")

        return "holder", nil
    }, RegisterOptions{})

    requestScope := serviceContainer.NewScope()
    MustFromResolver[string](t.Context(), requestScope, "scoped.holder")

    if nil == capturedHandle {
        t.Fatalf("the scoped provider never ran, so no handle was captured")
    }

    if _, resolveErr := capturedHandle.resolveOver(t.Context()); nil != resolveErr {
        t.Fatalf("expected the live scope to serve the value, got %v", resolveErr)
    }

    if closeErr := requestScope.CloseWithContext(context.Background()); nil != closeErr {
        t.Fatalf("unexpected scope close error: %v", closeErr)
    }

    _, resolveErr := capturedHandle.resolveOver(t.Context())
    if nil == resolveErr {
        t.Fatalf("expected the handle to turn terminal with the request scope, not serve the dead request's value")
    }

    if false == errors.Is(resolveErr, ErrScopeClosed) {
        t.Fatalf("expected the scope-is-closed refusal, got %v", resolveErr)
    }
}

func TestLazyService_ASingletonsCapturedHandleOutlivesTheRequestThatBuiltIt(t *testing.T) {
    serviceContainer := NewContainer(ContainerConfig{})

    MustRegister[string](serviceContainer, "app.dependency", func(resolver containercontract.Resolver) (string, error) {
        return "process-lifetime-dependency", nil
    }, RegisterOptions{})

    capturedHandle := (*LazyService[string])(nil)
    MustRegister[*lazyProbeItem](serviceContainer, "app.singleton", func(resolver containercontract.Resolver) (*lazyProbeItem, error) {
        capturedHandle = Lazy[string](resolver, "app.dependency")

        return &lazyProbeItem{name: "singleton"}, nil
    }, RegisterOptions{})

    firstRequest := serviceContainer.NewScope()
    MustFromResolver[*lazyProbeItem](t.Context(), firstRequest, "app.singleton")

    if nil == capturedHandle {
        t.Fatalf("the singleton's provider never ran, so no handle was captured")
    }

    if _, resolveErr := capturedHandle.resolveOver(t.Context()); nil != resolveErr {
        t.Fatalf("unexpected resolve error inside the first request: %v", resolveErr)
    }

    if closeErr := firstRequest.CloseWithContext(context.Background()); nil != closeErr {
        t.Fatalf("unexpected scope close error: %v", closeErr)
    }

    value, resolveErr := capturedHandle.resolveOver(t.Context())
    if nil != resolveErr {
        t.Fatalf("expected the singleton's handle to outlive the request that built it, got %v", resolveErr)
    }

    if "process-lifetime-dependency" != value {
        t.Fatalf("expected the process-lifetime value, got %q", value)
    }
}

/* distinct types for the three services of the race pin below, since the container registers one provider per type */
type lazyRaceDependency string

type lazyRaceOther string

type lazyRaceWorker string

func TestLazyService_AGoroutineStartedByAProviderDoesNotRaceItsChain(t *testing.T) {
    for attempt := 0; 20 > attempt; attempt++ {
        serviceContainer := NewContainer(ContainerConfig{})

        MustRegister[lazyRaceDependency](serviceContainer, "service.dependency", func(resolver containercontract.Resolver) (lazyRaceDependency, error) {
            return "dependency", nil
        }, RegisterOptions{})
        MustRegister[lazyRaceOther](serviceContainer, "service.other", func(resolver containercontract.Resolver) (lazyRaceOther, error) {
            return "other", nil
        }, RegisterOptions{})
        MustRegister[lazyRaceWorker](serviceContainer, "service.worker", func(resolver containercontract.Resolver) (lazyRaceWorker, error) {
            handle := Lazy[lazyRaceDependency](resolver, "service.dependency")

            done := make(chan struct{})
            go func() {
                defer close(done)

                _, _ = handle.resolveOver(resolver.Runtime().Context())
            }()

            for resolution := 0; 50 > resolution; resolution++ {
                if _, otherErr := FromResolver[lazyRaceOther](resolver.Runtime().Context(), resolver, "service.other"); nil != otherErr {
                    return "", otherErr
                }
            }

            <-done

            return "worker", nil
        }, RegisterOptions{})

        worker, workerErr := FromResolver[lazyRaceWorker](t.Context(), serviceContainer, "service.worker")
        if nil == workerErr && "worker" != worker {
            t.Fatalf("expected the worker's own value when it resolves, got %q", worker)
        }
    }
}

func TestLazy_ACancelledResolutionIsNotMemoizedAndTheNextOneResolves(t *testing.T) {
    serviceContainer := NewContainer(ContainerConfig{}).(*container)

    providerEntered := make(chan struct{})
    releaseProvider := make(chan struct{})

    MustRegister[*lazyProbeItem](serviceContainer, "app.lazy.cancelled", func(resolver containercontract.Resolver) (*lazyProbeItem, error) {
        close(providerEntered)
        <-releaseProvider

        return &lazyProbeItem{}, nil
    }, RegisterOptions{})

    ownerDone := make(chan error, 1)
    go func() {
        _, ownerErr := serviceContainer.Get(context.Background(), "app.lazy.cancelled")
        ownerDone <- ownerErr
    }()

    <-providerEntered

    handle := Lazy[*lazyProbeItem](serviceContainer, "app.lazy.cancelled")

    cancelledContext, cancel := context.WithCancel(context.Background())
    cancel()

    if _, resolveErr := handle.resolveOver(cancelledContext); false == errors.Is(resolveErr, context.Canceled) {
        t.Fatalf("expected the cancelled resolution to answer context.Canceled, got %v", resolveErr)
    }

    close(releaseProvider)

    if ownerErr := <-ownerDone; nil != ownerErr {
        t.Fatalf("expected the owner to finish its build, got %v", ownerErr)
    }

    value, resolveErr := handle.resolveOver(context.Background())
    if nil != resolveErr || nil == value {
        t.Fatalf("expected the next resolution to answer the built value, got %v, %v", value, resolveErr)
    }
}

type lazyParkedCreated struct {
    kind containercontract.Kind
}

func TestLazy_ACallerCancelledWhileAnotherGoroutineCreatesLeavesTheWaitUnmemoized(t *testing.T) {
    serviceContainer := NewContainer(ContainerConfig{}).(*container)
    release := make(chan struct{})
    started := make(chan struct{})
    MustRegister[*lazyParkedCreated](serviceContainer, "app.lazy.parked", func(resolver containercontract.Resolver) (*lazyParkedCreated, error) {
        close(started)
        <-release

        return &lazyParkedCreated{kind: resolver.Runtime().Kind()}, nil
    }, RegisterOptions{})
    handle := Lazy[*lazyParkedCreated](serviceContainer, "app.lazy.parked")

    creatorDone := make(chan *lazyParkedCreated, 1)
    go func() {
        creatorDone <- handle.Get(&resolutionRuntime{ctx: t.Context(), kind: containercontract.KindRun, scope: serviceContainer.NewScope()})
    }()
    <-started

    waiterContext, cancelWaiter := context.WithCancel(t.Context())
    waiterDone := make(chan error, 1)
    go func() {
        _, waitErr := handle.Resolve(&resolutionRuntime{ctx: waiterContext, kind: containercontract.KindRequest, scope: serviceContainer.NewScope()})
        waiterDone <- waitErr
    }()

    awaitCreationWaiter(t, serviceContainer, "app.lazy.parked", 1)
    cancelWaiter()
    if waitErr := <-waiterDone; false == errors.Is(waitErr, context.Canceled) {
        close(release)
        t.Fatalf("expected the parked waiter to leave with its context's error, got %v", waitErr)
    }

    close(release)
    created := <-creatorDone
    if containercontract.KindRun != created.kind {
        t.Fatalf("the creation read %s, wanted the creator's run", created.kind)
    }

    if again := handle.Get(&resolutionRuntime{ctx: t.Context(), kind: containercontract.KindRequest, scope: serviceContainer.NewScope()}); again != created {
        t.Fatalf("the cancelled waiter's failure was memoized or the value was not")
    }
}
