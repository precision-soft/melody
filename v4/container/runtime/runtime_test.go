package runtime

import (
    "context"
    "errors"
    "testing"
    "time"

    "github.com/precision-soft/melody/v4/container"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/container/internal/runtimeseam"
    "github.com/precision-soft/melody/v4/exception"
    "github.com/precision-soft/melody/v4/internal/testhelper"
)

func TestNewRequestAndNewRun_AnswerTheirKindOverTheContextAndScopeGiven(t *testing.T) {
    ctx, cancel := context.WithCancel(context.Background())
    defer cancel()

    serviceContainer := container.NewContainer(container.ContainerConfig{})

    for expectedKind, constructor := range map[containercontract.Kind]func(context.Context, containercontract.Scope) containercontract.Runtime{
        containercontract.KindRequest: NewRequest,
        containercontract.KindRun:     NewRun,
    } {
        scope := serviceContainer.NewScope()
        runtimeInstance := constructor(ctx, scope)

        if expectedKind != runtimeInstance.Kind() {
            t.Fatalf("expected kind %s, got %s", expectedKind, runtimeInstance.Kind())
        }

        if ctx != runtimeInstance.Context() {
            t.Fatalf("expected the context given on the %s runtime", expectedKind)
        }

        if scope != runtimeInstance.Scope() {
            t.Fatalf("expected the scope given on the %s runtime", expectedKind)
        }
    }
}

func TestWithContext_KeepsTheKindAndTheScopeAndAnswersTheContextGiven(t *testing.T) {
    serviceContainer := container.NewContainer(container.ContainerConfig{})

    derivedContext, cancel := context.WithTimeout(context.Background(), time.Minute)
    defer cancel()

    for _, parent := range []containercontract.Runtime{
        NewRequest(context.Background(), serviceContainer.NewScope()),
        NewRun(context.Background(), serviceContainer.NewScope()),
    } {
        derived := WithContext(parent, derivedContext)

        if parent.Kind() != derived.Kind() {
            t.Fatalf("expected the derived runtime to keep kind %s, got %s", parent.Kind(), derived.Kind())
        }

        if parent.Scope() != derived.Scope() {
            t.Fatalf("expected the derived runtime to keep the scope")
        }

        if derivedContext != derived.Context() {
            t.Fatalf("expected the derived runtime to answer the context given")
        }
    }
}

func TestWithContext_PanicsOnANilRuntimeOrContext(t *testing.T) {
    serviceContainer := container.NewContainer(container.ContainerConfig{})

    testhelper.AssertPanicsWithError(t, func() {
        WithContext(nil, context.Background())
    }, "runtime may not be nil on with context")

    testhelper.AssertPanicsWithError(t, func() {
        WithContext(NewRun(context.Background(), serviceContainer.NewScope()), nil)
    }, "context may not be nil on runtime")
}

func TestNewChildRun_OpensANewScopeOfTheSameContainer(t *testing.T) {
    serviceContainer := container.NewContainer(container.ContainerConfig{})
    serviceContainer.MustRegister(
        "service.shared",
        func(resolver containercontract.Resolver) (string, error) {
            return "shared", nil
        },
        container.RegisterOptions{},
    )

    parentScope := serviceContainer.NewScope()
    parent := NewRequest(context.Background(), parentScope)

    childContext, cancel := context.WithCancel(context.Background())
    defer cancel()

    child, childErr := NewChildRun(childContext, parent)
    if nil != childErr {
        t.Fatalf("expected the child run, got %v", childErr)
    }

    if containercontract.KindRun != child.Kind() {
        t.Fatalf("expected the child to be a run, got %s", child.Kind())
    }

    if parentScope == child.Scope() {
        t.Fatalf("expected the child to hold a scope of its own")
    }

    if childContext != child.Context() {
        t.Fatalf("expected the child to answer the context given")
    }

    value, resolveErr := FromRuntime[string](child, "service.shared")
    if nil != resolveErr || "shared" != value {
        t.Fatalf("expected the child scope to resolve the container's service, got %q, %v", value, resolveErr)
    }

    if closeErr := child.Scope().CloseWithContext(context.Background()); nil != closeErr {
        t.Fatalf("expected the child scope to close, got %v", closeErr)
    }

    if _, parentErr := parentScope.Get(context.Background(), "service.shared"); nil != parentErr {
        t.Fatalf("expected the parent scope to outlive its child, got %v", parentErr)
    }
}

func TestNewChildRun_AProvidersRuntimeOpensAChildRunOverTheContainerBehindIt(t *testing.T) {
    serviceContainer := container.NewContainer(container.ContainerConfig{})
    serviceContainer.MustRegister(
        "service.shared",
        func(resolver containercontract.Resolver) (string, error) {
            return "shared", nil
        },
        container.RegisterOptions{},
    )

    var providerRuntime containercontract.Runtime
    serviceContainer.MustRegister(
        "service.holder",
        func(resolver containercontract.Resolver) (int, error) {
            providerRuntime = resolver.Runtime()

            return 1, nil
        },
        container.RegisterOptions{},
    )

    requestScope := serviceContainer.NewScope()
    if _, resolveErr := requestScope.Get(context.Background(), "service.holder"); nil != resolveErr {
        t.Fatalf("expected the holder resolved, got %v", resolveErr)
    }

    _ = requestScope.CloseWithContext(context.Background())

    child, childErr := NewChildRun(context.Background(), providerRuntime)
    if nil != childErr {
        t.Fatalf("expected a provider's runtime to open a child run after the request that built it ended, got %v", childErr)
    }

    if containercontract.KindRun != child.Kind() {
        t.Fatalf("expected the child to be a run, got %s", child.Kind())
    }

    value, resolveErr := FromRuntime[string](child, "service.shared")
    if nil != resolveErr || "shared" != value {
        t.Fatalf("expected the child scope to resolve the container's service, got %q, %v", value, resolveErr)
    }

    if closeErr := child.Scope().CloseWithContext(context.Background()); nil != closeErr {
        t.Fatalf("expected the child scope to close, got %v", closeErr)
    }

    if closeErr := serviceContainer.CloseWithContext(context.Background()); nil != closeErr {
        t.Fatalf("expected the container to close, got %v", closeErr)
    }

    if _, closedErr := NewChildRun(context.Background(), providerRuntime); false == errors.Is(closedErr, container.ErrContainerClosed) {
        t.Fatalf("expected a closed container to answer ErrContainerClosed, got %v", closedErr)
    }
}

func TestNewChildRun_RefusesAClosedParentScopeAndAForeignScope(t *testing.T) {
    serviceContainer := container.NewContainer(container.ContainerConfig{})

    closedScope := serviceContainer.NewScope()
    _ = closedScope.CloseWithContext(context.Background())

    if _, childErr := NewChildRun(context.Background(), NewRun(context.Background(), closedScope)); false == errors.Is(childErr, container.ErrScopeClosed) {
        t.Fatalf("expected a closed parent scope to answer ErrScopeClosed, got %v", childErr)
    }

    if _, childErr := NewChildRun(context.Background(), NewRun(context.Background(), &nilableScope{})); nil == childErr {
        t.Fatalf("expected a scope of another implementation to be refused")
    }

    if child, childErr := NewChildRun(context.Background(), nil); nil != child || nil == childErr || "parent runtime may not be nil on child run" != childErr.Error() {
        t.Fatalf("expected a nil parent answered as an error, got %v / %v", child, childErr)
    }
}

func TestNewChildRun_RefusesANilContextBeforeOpeningTheChildScope(t *testing.T) {
    serviceContainer := container.NewContainer(container.ContainerConfig{})
    countingScope := &spawnCountingScope{Scope: serviceContainer.NewScope()}

    if child, childErr := NewChildRun(nil, NewRun(context.Background(), countingScope)); nil != child || nil == childErr || "context may not be nil on child run" != childErr.Error() {
        t.Fatalf("expected a nil context answered as an error, got %v / %v", child, childErr)
    }

    if 0 != countingScope.spawned {
        t.Fatalf("expected no child scope opened for a nil context, opened %d", countingScope.spawned)
    }
}

type spawnCountingScope struct {
    containercontract.Scope
    spawned int
}

func (instance *spawnCountingScope) SpawnChildScope(token runtimeseam.Token) (containercontract.Scope, error) {
    instance.spawned = instance.spawned + 1

    return instance.Scope.(runtimeseam.ChildScopeSpawner).SpawnChildScope(token)
}

func TestRuntime_ScopeCloseReturnsErrorOnGet(t *testing.T) {
    serviceContainer := container.NewContainer(container.ContainerConfig{})

    runtimeInstance := NewRun(context.Background(), serviceContainer.NewScope())

    _ = runtimeInstance.Scope().CloseWithContext(context.Background())

    _, getErr := runtimeInstance.Scope().Get(runtimeInstance.Context(), "x")
    if nil == getErr {
        t.Fatalf("expected closed-scope error")
    }

    testhelper.AssertPanicsWithError(t, func() {
        _ = runtimeInstance.Scope().MustGet(runtimeInstance.Context(), "x")
    }, "scope is closed")
}

type typedNilContext struct{}

func (instance *typedNilContext) Deadline() (time.Time, bool) {
    return time.Time{}, false
}

func (instance *typedNilContext) Done() <-chan struct{} {
    return nil
}

func (instance *typedNilContext) Err() error {
    return nil
}

func (instance *typedNilContext) Value(key any) any {
    return nil
}

func TestNewRequestAndNewRun_RefuseANilAndATypedNilContext(t *testing.T) {
    serviceContainer := container.NewContainer(container.ContainerConfig{})

    for _, constructor := range []func(context.Context, containercontract.Scope) containercontract.Runtime{NewRequest, NewRun} {
        testhelper.AssertPanicsWithError(t, func() {
            constructor(nil, serviceContainer.NewScope())
        }, "context may not be nil on runtime")

        testhelper.AssertPanicsWithError(t, func() {
            constructor((*typedNilContext)(nil), serviceContainer.NewScope())
        }, "context may not be nil on runtime")
    }
}

func TestNewRequestAndNewRun_RefuseANilAndATypedNilScope(t *testing.T) {
    for _, constructor := range []func(context.Context, containercontract.Scope) containercontract.Runtime{NewRequest, NewRun} {
        testhelper.AssertPanicsWithError(t, func() {
            constructor(context.Background(), nil)
        }, "scope may not be nil on runtime")

        testhelper.AssertPanicsWithError(t, func() {
            constructor(context.Background(), (*nilableScope)(nil))
        }, "scope may not be nil on runtime")
    }
}

func TestNewBoot_IsLiveUntilFinishThenDoneWithErrBootFinishedAndAClosedScope(t *testing.T) {
    serviceContainer := container.NewContainer(container.ContainerConfig{})
    container.MustRegister[*bootServiceProbe](serviceContainer, "app.boot.service", func(resolver containercontract.Resolver) (*bootServiceProbe, error) {
        return &bootServiceProbe{}, nil
    }, containercontract.RegisterOptions{})

    container.MustRegisterScoped[*bootScopedServiceProbe](serviceContainer, "app.boot.scoped", func(resolver containercontract.Resolver) (*bootScopedServiceProbe, error) {
        return &bootScopedServiceProbe{}, nil
    }, containercontract.RegisterOptions{})

    bootRuntime, finish := NewBoot(context.Background(), serviceContainer)

    if _, scopedErr := FromRuntime[*bootScopedServiceProbe](bootRuntime, "app.boot.scoped"); false == errors.Is(scopedErr, container.ErrScopedServiceAtBoot) {
        t.Fatalf("expected the boot runtime's scope to refuse a scoped service, got %v", scopedErr)
    }

    if containercontract.KindBoot != bootRuntime.Kind() {
        t.Fatalf("expected kind boot, got %s", bootRuntime.Kind())
    }

    if nil != bootRuntime.Context().Err() {
        t.Fatalf("expected a live boot context before finish")
    }

    if _, resolveErr := FromRuntime[*bootServiceProbe](bootRuntime, "app.boot.service"); nil != resolveErr {
        t.Fatalf("expected the boot scope to resolve a container service, got %v", resolveErr)
    }

    if finishErr := finish(); nil != finishErr {
        t.Fatalf("unexpected finish error: %v", finishErr)
    }

    if false == errors.Is(bootRuntime.Context().Err(), context.Canceled) || false == errors.Is(context.Cause(bootRuntime.Context()), containercontract.ErrBootFinished) {
        t.Fatalf("expected the boot context done with ErrBootFinished, got %v / %v", bootRuntime.Context().Err(), context.Cause(bootRuntime.Context()))
    }

    if _, resolveErr := FromRuntime[*bootServiceProbe](bootRuntime, "app.boot.service"); false == errors.Is(resolveErr, container.ErrScopeClosed) || false == errors.Is(resolveErr, containercontract.ErrBootFinished) {
        t.Fatalf("expected the finished boot scope to answer ErrScopeClosed naming ErrBootFinished, got %v", resolveErr)
    }

    if overrideErr := bootRuntime.Scope().OverrideProtectedInstance("app.boot.late", 1, containercontract.OverrideOptions{}); false == errors.Is(overrideErr, containercontract.ErrBootFinished) {
        t.Fatalf("expected an override on the finished boot scope to name ErrBootFinished, got %v", overrideErr)
    }

    if containercontract.KindBoot != bootRuntime.Kind() {
        t.Fatalf("expected the finished boot runtime to keep kind boot")
    }

    if finishErr := finish(); nil != finishErr {
        t.Fatalf("expected a second finish to answer nil, got %v", finishErr)
    }
}

func TestNewBoot_FinishAnswersTheScopeCloseFailureAndStillEndsTheContext(t *testing.T) {
    serviceContainer := container.NewContainer(container.ContainerConfig{})

    bootRuntime, finish := NewBoot(context.Background(), serviceContainer)

    if overrideErr := bootRuntime.Scope().OverrideInstance("app.boot.closer", &failingBootCloser{}, containercontract.OverrideOptions{ClosedWithScope: true}); nil != overrideErr {
        t.Fatalf("unexpected override error: %v", overrideErr)
    }

    if finishErr := finish(); nil == finishErr {
        t.Fatalf("expected finish to answer the close failure")
    }

    if false == errors.Is(context.Cause(bootRuntime.Context()), containercontract.ErrBootFinished) {
        t.Fatalf("expected the boot context ended with ErrBootFinished despite the close failure")
    }
}

func TestNewBoot_PanicsOnANilContextOrContainer(t *testing.T) {
    var nilContext context.Context

    testhelper.AssertPanicsWithError(t, func() {
        NewBoot(nilContext, container.NewContainer(container.ContainerConfig{}))
    }, "context may not be nil on runtime")

    testhelper.AssertPanicsWithError(t, func() {
        NewBoot(context.Background(), nil)
    }, "container may not be nil on boot runtime")
}

func TestNewChildRun_RefusesABootParent(t *testing.T) {
    bootRuntime, finish := NewBoot(context.Background(), container.NewContainer(container.ContainerConfig{}))
    defer func() {
        _ = finish()
    }()

    if _, childErr := NewChildRun(context.Background(), bootRuntime); false == errors.Is(childErr, containercontract.ErrRuntimeKindRefused) {
        t.Fatalf("expected a boot parent to open no child run, got %v", childErr)
    }
}

func TestNewRequestAndNewRun_BindTheirKindSoAProviderEnteringThroughTheScopeReadsIt(t *testing.T) {
    for expectedKind, constructor := range map[containercontract.Kind]func(context.Context, containercontract.Scope) containercontract.Runtime{
        containercontract.KindRequest: NewRequest,
        containercontract.KindRun:     NewRun,
    } {
        serviceContainer := container.NewContainer(container.ContainerConfig{})
        container.MustRegister[*phaseProbe](serviceContainer, "app.phase", func(resolver containercontract.Resolver) (*phaseProbe, error) {
            return &phaseProbe{kind: resolver.Runtime().Kind()}, nil
        }, containercontract.RegisterOptions{})

        runtimeInstance := constructor(context.Background(), serviceContainer.NewScope())

        probe := MustFromRuntime[*phaseProbe](runtimeInstance, "app.phase")
        if expectedKind != probe.kind {
            t.Fatalf("expected the provider to read kind %s, got %s", expectedKind, probe.kind)
        }
    }
}

func TestNewRun_OverAScopeANewRequestBoundPanicsNamingBothKinds(t *testing.T) {
    serviceContainer := container.NewContainer(container.ContainerConfig{})
    scope := serviceContainer.NewScope()

    NewRequest(context.Background(), scope)

    var recovered any
    func() {
        defer func() {
            recovered = recover()
        }()

        NewRun(context.Background(), scope)
    }()

    refusal, isError := recovered.(error)
    if false == isError {
        t.Fatalf("expected NewRun over a request scope to panic with an error, got %v", recovered)
    }

    var bindErr *exception.Error
    if false == errors.As(errors.Unwrap(refusal), &bindErr) || "request" != bindErr.Context()["boundKind"] || "run" != bindErr.Context()["kind"] {
        t.Fatalf("expected the refusal to name the bound kind request and the kind run, got %v", refusal)
    }
}

func TestNewRequest_TheSameKindTwiceAndWithContextBindNothingNew(t *testing.T) {
    serviceContainer := container.NewContainer(container.ContainerConfig{})
    scope := serviceContainer.NewScope()

    first := NewRequest(context.Background(), scope)
    NewRequest(context.Background(), scope)

    derived := WithContext(first, context.Background())
    if containercontract.KindRequest != derived.Kind() {
        t.Fatalf("expected WithContext to keep kind request, got %s", derived.Kind())
    }

    testhelper.AssertPanicsWithError(t, func() {
        NewRun(context.Background(), derived.Scope())
    }, "scope cannot serve the runtime")
}

func TestNewRun_AScopeOfAnotherImplementationIsAcceptedUnbound(t *testing.T) {
    serviceContainer := container.NewContainer(container.ContainerConfig{})
    foreign := &nilableScope{Scope: serviceContainer.NewScope()}

    requestRuntime := NewRequest(context.Background(), foreign)
    runRuntime := NewRun(context.Background(), foreign)

    if containercontract.KindRequest != requestRuntime.Kind() || containercontract.KindRun != runRuntime.Kind() {
        t.Fatalf("expected each runtime over a foreign scope to answer its own kind")
    }
}
