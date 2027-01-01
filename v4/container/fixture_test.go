package container

import (
    "context"
    "errors"
    "io"
    "reflect"
    "runtime"
    "strings"
    "sync"
    "testing"
    "time"

    "github.com/precision-soft/melody/v4/bound"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/container/internal/runtimeseam"
    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
)

func refusalStageOf(t *testing.T, err error) string {
    t.Helper()

    melodyErr, isMelodyErr := err.(*exception.Error)
    if false == isMelodyErr {
        t.Fatalf("expected a melody error carrying the refusal stage, got %T", err)
    }

    stage, _ := melodyErr.Context()["refusedAt"].(string)

    return stage
}

func verifyDeclaredTeardownDependencies(t *testing.T, serviceContainer containercontract.Container) {
    t.Helper()

    verifier, verifies := serviceContainer.(declaredTeardownVerifier)
    if false == verifies {
        t.Fatalf("expected the container to carry the declared teardown dependency door")
    }

    if verifyErr := verifier.VerifyDeclaredTeardownDependencies(); nil != verifyErr {
        t.Fatalf("unexpected verify error: %v", verifyErr)
    }
}

func buildEveryRegisteredService(t *testing.T, serviceContainer containercontract.Container, serviceNames ...string) {
    t.Helper()

    for _, serviceName := range serviceNames {
        if _, getErr := serviceContainer.Get(t.Context(), serviceName); nil != getErr {
            t.Fatalf("unexpected get error for %s: %v", serviceName, getErr)
        }
    }
}

type scopedCloseRecorder struct {
    mutex sync.Mutex
    order []string
}

func (instance *scopedCloseRecorder) record(name string) {
    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    instance.order = append(instance.order, name)
}

func (instance *scopedCloseRecorder) recorded() []string {
    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    copied := make([]string, len(instance.order))
    copy(copied, instance.order)

    return copied
}

type recordingScopedService struct {
    name     string
    recorder *scopedCloseRecorder
}

func (instance *recordingScopedService) CloseWithContext(closeContext context.Context) error {
    instance.recorder.record(instance.name)

    return nil
}

type contextClosingScopedProbe struct {
    plainCalls int
    contexts   []context.Context
}

func (instance *contextClosingScopedProbe) Close() error {
    instance.plainCalls = instance.plainCalls + 1

    return nil
}

func (instance *contextClosingScopedProbe) CloseWithContext(closeContext context.Context) error {
    instance.contexts = append(instance.contexts, closeContext)

    return nil
}

type reflectionGraphNode struct {
    left  *reflectionGraphNode
    right *reflectionGraphNode
    value int
}

func (instance *reflectionGraphNode) CloseWithContext(closeContext context.Context) error {
    return nil
}

type closeOrderRecorder struct {
    mutex         *sync.Mutex
    closeSequence *[]string
}

func (instance *closeOrderRecorder) record(value string) {
    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    *instance.closeSequence = append(*instance.closeSequence, value)
}

type closeOrderServiceA struct {
    recorder *closeOrderRecorder
}

func (instance *closeOrderServiceA) CloseWithContext(closeContext context.Context) error {
    instance.recorder.record("a")
    return nil
}

type closeOrderServiceB struct {
    recorder *closeOrderRecorder
}

func (instance *closeOrderServiceB) CloseWithContext(closeContext context.Context) error {
    instance.recorder.record("b")
    return nil
}

type closeOrderServiceC struct {
    recorder *closeOrderRecorder
}

func (instance *closeOrderServiceC) CloseWithContext(closeContext context.Context) error {
    instance.recorder.record("c")
    return nil
}

type panickingCloseWithCauseService struct {
    cause error
}

func (instance *panickingCloseWithCauseService) CloseWithContext(closeContext context.Context) error {
    panic(instance.cause)
}

func assertCloseFailureDetails(t *testing.T, context exceptioncontract.Context, nodeKey string) {
    t.Helper()

    failures, hasFailures := context["failures"].(map[string]string)
    if false == hasFailures || "service close panicked" != failures[nodeKey] {
        t.Fatalf("expected the failure line under %q, got %v", nodeKey, context["failures"])
    }

    failureDetails, hasDetails := context["failureDetails"].(map[string]exceptioncontract.Context)
    if false == hasDetails {
        t.Fatalf("expected the failure details beside the failure map, got %v", context["failureDetails"])
    }

    details := failureDetails[nodeKey]
    if "the drain buffer was nil" != details["recoveredValue"] {
        t.Fatalf("expected the recovered value under %q, got %v", nodeKey, details)
    }

    panicStack, hasStack := details["panicStack"].(string)
    if false == hasStack || false == strings.Contains(panicStack, "panickingCloseWithCauseService") {
        t.Fatalf("expected the frames that ran under %q, got %v", nodeKey, details["panicStack"])
    }
}

type panickingUnwrapCloseService struct{}

func (instance *panickingUnwrapCloseService) CloseWithContext(closeContext context.Context) error {
    return panickingUnwrapError{}
}

type sharedPoolService struct {
    label string
}

func (instance *sharedPoolService) CloseWithContext(closeContext context.Context) error { return nil }

type poolDeclarerService struct {
    label string
}

func (instance *poolDeclarerService) CloseWithContext(closeContext context.Context) error { return nil }

type registerScopedProbe struct {
    value string
}

type registerScopedOtherProbe struct {
    value string
}

type testService struct {
    Value string
}

type testInterface interface {
    Name() string
}

type testImplementation struct {
    name string
}

func (instance *testImplementation) Name() string {
    return instance.name
}

type providerContractProbe struct {
    value string
}

func renderedCauseChain(err error) string {
    rendered := ""
    for current := err; nil != current; current = errors.Unwrap(current) {
        rendered = rendered + current.Error() + "\n"
    }

    return rendered
}

type collectableHandler interface {
    Handle() string
}

type unrelatedContract interface {
    Unrelated()
}

type invoiceHandler struct {
}

func (instance *invoiceHandler) Handle() string {
    return "invoice"
}

type auditHandler struct {
}

func (instance *auditHandler) Handle() string {
    return "audit"
}

func newCollectionContainer(t *testing.T) containercontract.Container {
    t.Helper()

    serviceContainer := NewContainer(ContainerConfig{})

    MustRegisterType(serviceContainer, func(resolver containercontract.Resolver) (*invoiceHandler, error) {
        return &invoiceHandler{}, nil
    }, RegisterOptions{})

    MustRegisterType(serviceContainer, func(resolver containercontract.Resolver) (*auditHandler, error) {
        return &auditHandler{}, nil
    }, RegisterOptions{})

    MustRegisterType(serviceContainer, func(resolver containercontract.Resolver) (*plainService, error) {
        return &plainService{}, nil
    }, RegisterOptions{})

    return serviceContainer
}

type scopeTestService struct {
    value string
}

type capturingHolder struct {
    recorder *closeOrderRecorder
    held     *closeOrderServiceB
}

func (instance *capturingHolder) CloseWithContext(closeContext context.Context) error {
    instance.recorder.record("holder")

    return nil
}

func registerCapturingPair(t *testing.T, serviceContainer containercontract.Container, recorder *closeOrderRecorder) {
    t.Helper()

    registerCapturingPairInOrder(t, serviceContainer, recorder, false)
}

/* registerCapturingPairInOrder files the holder first when asked, so the walk of the holder runs before the storage it captured is filed */
func registerCapturingPairInOrder(t *testing.T, serviceContainer containercontract.Container, recorder *closeOrderRecorder, holderFirst bool) {
    t.Helper()

    captured := &closeOrderServiceB{recorder: recorder}

    if registerErr := serviceContainer.Register(
        "app.storage",
        func(resolver containercontract.Resolver) (*closeOrderServiceB, error) {
            return captured, nil
        },
        RegisterOptions{},
    ); nil != registerErr {
        t.Fatalf("unexpected register error: %v", registerErr)
    }

    if registerErr := serviceContainer.Register(
        "app.holder",
        func(resolver containercontract.Resolver) (*capturingHolder, error) {
            return &capturingHolder{recorder: recorder, held: captured}, nil
        },
        RegisterOptions{},
    ); nil != registerErr {
        t.Fatalf("unexpected register error: %v", registerErr)
    }

    resolveHolder := func() {
        if _, getErr := FromResolver[*capturingHolder](t.Context(), serviceContainer, "app.holder"); nil != getErr {
            t.Fatalf("unexpected get error: %v", getErr)
        }
    }

    if true == holderFirst {
        resolveHolder()
    }

    if _, getErr := FromResolver[*closeOrderServiceB](t.Context(), serviceContainer, "app.storage"); nil != getErr {
        t.Fatalf("unexpected get error: %v", getErr)
    }

    if false == holderFirst {
        resolveHolder()
    }
}

type fitsProbeGreeter interface {
    Greet() string
}

type fitsProbeImplementer struct{}

func (instance *fitsProbeImplementer) Greet() string {
    return "fits"
}

func localCollisionProviderFirst() any {
    type Local struct{ A int }

    return func(resolver containercontract.Resolver) (*Local, error) {
        return &Local{}, nil
    }
}

func localCollisionProviderSecond() any {
    type Local struct{ A int }

    return func(resolver containercontract.Resolver) (*Local, error) {
        return &Local{}, nil
    }
}

type lazyRingHolder struct {
    recorder      *closeOrderRecorder
    partner       *LazyService[*lazyRingPartner]
    partnerByType *LazyService[*lazyRingPartner]
}

func (instance *lazyRingHolder) CloseWithContext(closeContext context.Context) error {
    if nil != instance.recorder {
        instance.recorder.record("holder")
    }
    return nil
}

type lazyRingPartner struct {
    recorder     *closeOrderRecorder
    holder       *lazyRingHolder
    holderHandle *LazyService[*lazyRingHolder]
}

func (instance *lazyRingPartner) CloseWithContext(closeContext context.Context) error {
    if nil != instance.recorder {
        instance.recorder.record("partner")
    }
    return nil
}

func registerLazyRing(t *testing.T, serviceContainer *container, recorder *closeOrderRecorder, withPartnerDependency bool, partnerRegistersType bool, holderOptions containercontract.RegisterOptions) {
    t.Helper()

    partnerTypeOption := RegisterOptions{TypeRegistrationDisabled: false == partnerRegistersType}
    holderOptions.TypeRegistrationDisabled = true

    if registerErr := serviceContainer.Register(
        "app.lazy.holder",
        func(resolver containercontract.Resolver) (*lazyRingHolder, error) {
            return &lazyRingHolder{recorder: recorder, partner: Lazy[*lazyRingPartner](resolver, "app.lazy.partner")}, nil
        },
        holderOptions,
    ); nil != registerErr {
        t.Fatalf("unexpected register error: %v", registerErr)
    }

    if registerErr := serviceContainer.Register(
        "app.lazy.partner",
        func(resolver containercontract.Resolver) (*lazyRingPartner, error) {
            partner := &lazyRingPartner{recorder: recorder}
            if true == withPartnerDependency {
                holder, getErr := FromResolver[*lazyRingHolder](resolver.Runtime().Context(), resolver, "app.lazy.holder")
                if nil != getErr {
                    return nil, getErr
                }

                partner.holder = holder
            }

            return partner, nil
        },
        partnerTypeOption,
    ); nil != registerErr {
        t.Fatalf("unexpected register error: %v", registerErr)
    }
}

func writeDependencyRingEdge(t *testing.T, serviceContainer containercontract.Container, dependentName string, dependencyName string) {
    t.Helper()

    concrete := serviceContainer.(*container)

    concrete.mutex.Lock()
    defer concrete.mutex.Unlock()

    concrete.registerDependencyLocked(containerNameNodeKey(dependentName), containerNameNodeKey(dependencyName))
}

func defaultTeardownWalk() teardownWalkLimits {
    return teardownWalkLimits{depth: TeardownWalkDepthRule().Default, elements: TeardownWalkElementsRule().Default, nodes: TeardownWalkNodesRule().Default}
}

func walkHeldPointers(root any, opaqueIdentities map[pointerIdentity]any, opaqueTypes map[reflect.Type]struct{}) []pointerIdentity {
    found, _ := heldPointerIdentities(root, opaqueIdentities, opaqueTypes, defaultTeardownWalk())

    return heldIdentitiesOf(found)
}

func heldIdentitiesOf(held []heldPointer) []pointerIdentity {
    identities := make([]pointerIdentity, 0, len(held))

    for _, reached := range held {
        identities = append(identities, reached.identity)
    }

    return identities
}

func defaultCloseFailureStackBytes() bound.Resolved[int] {
    return bound.Resolved[int]{Value: CloseFailureStackBytesRule().Default}
}

type bootFailureModeProbe struct{}

type unregisteredTypeProbe struct{}

func bootFailureModeProvider(resolver containercontract.Resolver) (*bootFailureModeProbe, error) {
    return &bootFailureModeProbe{}, nil
}

type ambiguousTypeProbe interface {
    probe()
}

func (instance *bootFailureModeProbe) probe() {}

type closedCauseCloser struct{}

func (instance *closedCauseCloser) Close() error { return nil }

func (instance *closedCauseCloser) CloseWithContext(closeContext context.Context) error { return nil }

func closedScopeRefusals(t *testing.T, boot bool) map[string]error {
    t.Helper()

    serviceContainer := NewContainer(ContainerConfig{}).(*container)
    MustRegister[*closedCauseCloser](serviceContainer, "app.closed.cause.closer", func(resolver containercontract.Resolver) (*closedCauseCloser, error) {
        return &closedCauseCloser{}, nil
    }, RegisterOptions{})

    var closedScope containercontract.Scope
    if true == boot {
        closedScope = serviceContainer.NewBootScope()
    } else {
        closedScope = serviceContainer.NewScope()
    }

    retainedView := newScopeResolverContext(serviceContainer, closedScope.(*scope))
    handle := Lazy[*closedCauseCloser](closedScope, "app.closed.cause.closer")

    if closeErr := closedScope.CloseWithContext(context.Background()); nil != closeErr {
        t.Fatalf("close the scope: %v", closeErr)
    }

    refusals := map[string]error{}
    _, refusals["Get"] = closedScope.Get(t.Context(), "app.closed.cause.closer")
    _, refusals["GetByType"] = closedScope.GetByType(t.Context(), reflect.TypeOf((*closedCauseCloser)(nil)))
    refusals["OverrideProtectedInstance"] = closedScope.OverrideProtectedInstance("app.closed.cause.closer", &closedCauseCloser{}, containercontract.OverrideOptions{})
    refusals["RegisterScoped"] = closedScope.RegisterScoped("app.closed.cause.scoped", func(resolver containercontract.Resolver) (string, error) { return "", nil }, containercontract.RegisterOptions{})
    _, refusals["AllImplementing"] = AllImplementing[io.Closer](t.Context(), closedScope)
    _, refusals["Lazy"] = handle.Resolve(serviceContainer.Runtime())
    _, refusals["retained view"] = retainedView.Get(t.Context(), "app.closed.cause.closer")

    return refusals
}

type bootScopedProbe struct{}

type bootLateScopedProbe struct{}

type bootSingletonProbe struct{}

type bootDependentSingletonProbe struct {
    err error
}

type bootReplacingProbe struct {
    scoped bool
}

type bootCollectedMember interface {
    BootMember() string
}

type bootContainerMember struct{}

func (instance *bootContainerMember) BootMember() string { return "container" }

type bootScopedMember struct{}

func (instance *bootScopedMember) BootMember() string { return "scoped" }

type builtAtBootRecordProbe struct{}

type builtAtBootSecondRecordProbe struct{}

type phaseTypedValue struct{}

func (instance *phaseTypedValue) PhaseTyped() {}

type phaseTypedContract interface {
    PhaseTyped()
}

type phaseSingleton struct{}

type bootHeldResolverProbe struct {
    resolver containercontract.Resolver
}

type takeoverCallerKey struct{}

type takeoverProvider struct {
    mutex    sync.Mutex
    runs     int
    entered  map[int]chan struct{}
    blocked  map[int]chan struct{}
    failures map[int]func(ctx context.Context) error
    callers  []any
}

func newTakeoverProvider() *takeoverProvider {
    return &takeoverProvider{
        entered:  make(map[int]chan struct{}),
        blocked:  make(map[int]chan struct{}),
        failures: make(map[int]func(ctx context.Context) error),
    }
}

func (instance *takeoverProvider) blockRun(run int) (entered chan struct{}, release chan struct{}) {
    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    instance.entered[run] = make(chan struct{})
    instance.blocked[run] = make(chan struct{})

    return instance.entered[run], instance.blocked[run]
}

func (instance *takeoverProvider) failRun(run int, failure func(ctx context.Context) error) {
    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    instance.failures[run] = failure
}

func (instance *takeoverProvider) runCount() int {
    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    return instance.runs
}

func (instance *takeoverProvider) provide(resolver containercontract.Resolver) (*waitingResolverProbe, error) {
    instance.mutex.Lock()
    instance.runs = instance.runs + 1
    run := instance.runs
    ctx := resolver.Runtime().Context()
    instance.callers = append(instance.callers, ctx.Value(takeoverCallerKey{}))
    entered := instance.entered[run]
    blocked := instance.blocked[run]
    failure := instance.failures[run]
    instance.mutex.Unlock()

    if nil != entered {
        close(entered)
        <-blocked
    }

    if nil != failure {
        return nil, failure(ctx)
    }

    return &waitingResolverProbe{value: "built"}, nil
}

func takeoverCallerContext(parent context.Context, caller string) (context.Context, context.CancelFunc) {
    return context.WithCancel(context.WithValue(parent, takeoverCallerKey{}, caller))
}

func markScopeClosedForTest(scopeInstance containercontract.Scope) func() {
    concrete := scopeInstance.(*scope)
    saved := concrete.container.Load()
    concrete.container.Store(nil)

    return func() {
        concrete.container.Store(saved)
    }
}

func awaitCreationWaiterOnAnyKey(t *testing.T, serviceContainer *container, waiterCount int) {
    t.Helper()

    deadline := time.Now().Add(creationWaiterBudget)
    for {
        serviceContainer.mutex.RLock()
        waiters := 0
        for _, state := range serviceContainer.creatingByName {
            waiters += len(state.waiterContextIds)
        }
        serviceContainer.mutex.RUnlock()

        if waiterCount <= waiters {
            return
        }

        if true == time.Now().After(deadline) {
            t.Fatalf("expected %d waiters on a creation within %s", waiterCount, creationWaiterBudget)
        }

        time.Sleep(time.Millisecond)
    }
}

func (instance *LazyService[T]) runtimeOver(ctx context.Context) containercontract.Runtime {
    instance.mutex.Lock()
    source := instance.source
    instance.mutex.Unlock()

    sourceResolver, isResolver := source.(containercontract.Resolver)
    if false == isResolver || nil == sourceResolver {
        return &resolutionRuntime{ctx: ctx, kind: containercontract.KindDetached, scope: &suspendedScope{}}
    }

    sourceRuntime := sourceResolver.Runtime()

    return &resolutionRuntime{ctx: ctx, kind: sourceRuntime.Kind(), scope: sourceRuntime.Scope()}
}

func (instance *LazyService[T]) getOver(ctx context.Context) T {
    return instance.Get(instance.runtimeOver(ctx))
}

func (instance *LazyService[T]) resolveOver(ctx context.Context) (T, error) {
    return instance.Resolve(instance.runtimeOver(ctx))
}

type typedNilService struct{}

type typedNilContract interface {
    TypedNil()
}

func (instance *typedNilService) TypedNil() {}

type typedNilResolver struct {
    containercontract.Resolver
    value any
}

func (instance *typedNilResolver) Get(ctx context.Context, serviceName string) (any, error) {
    return instance.value, nil
}

func (instance *typedNilResolver) GetByType(ctx context.Context, targetType reflect.Type) (any, error) {
    return instance.value, nil
}

func awaitCreationWaiter(t *testing.T, serviceContainer *container, serviceName string, waiterCount int) {
    t.Helper()

    deadline := time.Now().Add(creationWaiterBudget)
    for {
        serviceContainer.mutex.RLock()
        state, exists := serviceContainer.creatingByName[serviceName]
        registered := 0
        if true == exists && nil != state {
            registered = len(state.waiterContextIds)
        }
        serviceContainer.mutex.RUnlock()

        if waiterCount <= registered {
            return
        }

        if true == time.Now().After(deadline) {
            t.Fatalf("expected %d waiters on the creation of %q within %s", waiterCount, serviceName, creationWaiterBudget)
        }

        time.Sleep(time.Millisecond)
    }
}

func awaitScopedCreationWaiter(t *testing.T, serviceContainer *container, scopeInstance *scope, serviceName string, waiterCount int) {
    t.Helper()

    deadline := time.Now().Add(creationWaiterBudget)
    for {
        serviceContainer.mutex.RLock()
        state, exists := scopeInstance.creatingByName[serviceName]
        registered := 0
        if true == exists && nil != state {
            registered = len(state.waiterContextIds)
        }
        serviceContainer.mutex.RUnlock()

        if waiterCount <= registered {
            return
        }

        if true == time.Now().After(deadline) {
            t.Fatalf("expected %d waiters on the scoped creation of %q within %s", waiterCount, serviceName, creationWaiterBudget)
        }

        time.Sleep(time.Millisecond)
    }
}

type blockingCloser struct {
    release  chan struct{}
    observed chan struct{}
}

func (instance *blockingCloser) CloseWithContext(closeContext context.Context) error {
    instance.observed <- struct{}{}
    <-instance.release

    return errBlockingCloserFailed
}

func boundScope(t *testing.T, serviceContainer containercontract.Container, kind containercontract.Kind) containercontract.Scope {
    t.Helper()

    scopeInstance := serviceContainer.NewScope()
    t.Cleanup(func() {
        _ = scopeInstance.CloseWithContext(context.Background())
    })

    if bindErr := scopeInstance.(runtimeseam.KindBinder).BindRuntimeKind(runtimeseam.Token{}, kind); nil != bindErr {
        t.Fatalf("unexpected bind error: %v", bindErr)
    }

    return scopeInstance
}

type chainFirstRoot struct {
    chain  *chainLink
    direct *chainLink
}

type chainLink struct {
    next *chainLink
    held *closeOrderServiceB
}

func chainOfLinks(length int, tail *chainLink) *chainLink {
    head := tail

    for count := 0; count < length; count = count + 1 {
        head = &chainLink{next: head}
    }

    return head
}

type contextDoorOnlyService struct {
    closes      int
    hadDeadline bool
}

func (instance *contextDoorOnlyService) CloseWithContext(closeContext context.Context) error {
    instance.closes = instance.closes + 1
    _, instance.hadDeadline = closeContext.Deadline()

    return nil
}

type scopedContextDoorOnlyService struct {
    closes      int
    hadDeadline bool
}

func (instance *scopedContextDoorOnlyService) CloseWithContext(closeContext context.Context) error {
    instance.closes = instance.closes + 1
    _, instance.hadDeadline = closeContext.Deadline()

    return nil
}

func teardownDependenciesOf(t *testing.T, serviceContainer containercontract.Container, nodeKey string) []string {
    t.Helper()

    for _, entry := range serviceContainer.(teardownPlanner).TeardownPlan() {
        if nodeKey == entry.NodeKey {
            return entry.Dependencies
        }
    }

    t.Fatalf("expected %s in the teardown plan", nodeKey)

    return nil
}

type typedNodeProbeService struct {
    label string
}

func (instance *typedNodeProbeService) CloseWithContext(closeContext context.Context) error {
    return nil
}

type waitingResolverProbe struct {
    value string
}

func waitUntilParkedOnALock(t *testing.T, frame string) {
    t.Helper()

    buffer := make([]byte, 1<<20)
    deadline := time.Now().Add(5 * time.Second)
    for time.Now().Before(deadline) {
        written := runtime.Stack(buffer, true)
        for _, goroutineStack := range strings.Split(string(buffer[:written]), "\n\n") {
            header, _, _ := strings.Cut(goroutineStack, "\n")
            parked := strings.Contains(header, "[sync.Mutex.Lock") || strings.Contains(header, "[sync.RWMutex.Lock") || strings.Contains(header, "[sync.RWMutex.RLock")
            if true == parked && true == strings.Contains(goroutineStack, frame) {
                return
            }
        }

        time.Sleep(time.Millisecond)
    }

    t.Fatalf("expected a goroutine in %s parked on a lock", frame)
}

type panickingUnwrapError struct{}

func (instance panickingUnwrapError) Error() string { return "the drain refused" }

func (instance panickingUnwrapError) Unwrap() error { panic("unwrap of a half-built error") }

type plainService struct {
}
