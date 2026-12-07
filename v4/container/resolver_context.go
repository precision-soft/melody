package container

import (
    "context"
    "reflect"
    "runtime"
    "sort"
    "strings"
    "sync"
    "sync/atomic"

    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
)

type providerDebugInfo struct {
    providerTypeString     string
    providerFunctionString string
}

func newResolverContext(containerInstance *container) *resolverContext {
    return &resolverContext{
        containerInstance: containerInstance,
        scopeInstance:     nil,
        contextId:         containerInstance.resolverContextIdCounter.Add(1),
        rootRequestedKey:  "",
        stack:             newResolutionStack(),
        kind:              containercontract.KindDetached,
    }
}

func newScopeResolverContext(containerInstance *container, scopeInstance *scope) *resolverContext {
    return &resolverContext{
        containerInstance: containerInstance,
        scopeInstance:     scopeInstance,
        contextId:         containerInstance.resolverContextIdCounter.Add(1),
        rootRequestedKey:  "",
        stack:             newResolutionStack(),
        kind:              scopeInstance.boundRuntimeKind(),
    }
}

/* resolutionStack is the live chain of node keys one resolution is building, shared by every view of it so the cycle detection reads one chain. types runs parallel to keys, the canonical type of a type node and nil for a name node, compared by identity. */
type resolutionStack struct {
    /* a goroutine a provider starts may reach the chain through a retained view while it still resolves; outside the Lazy contract, but no memory race */
    mutex sync.Mutex
    keys  []string
    types []reflect.Type
}

func newResolutionStack() *resolutionStack {
    return &resolutionStack{
        keys:  make([]string, 0, 8),
        types: make([]reflect.Type, 0, 8),
    }
}

/* chainWithRepeatLocked spells the chain with the key that closes a cycle appended; the caller holds the mutex */
func (instance *resolutionStack) chainWithRepeatLocked(repeatedKey string) string {
    parts := make([]string, 0, len(instance.keys)+1)
    parts = append(parts, instance.keys...)
    parts = append(parts, repeatedKey)

    return strings.Join(parts, " -> ")
}

type resolverContext struct {
    /* set only while the provider that received this view runs, so a retained view keeps nothing of the call that built it */
    ctx               atomic.Pointer[contextHolder]
    containerInstance *container
    scopeInstance     *scope
    contextId         uint64
    rootRequestedKey  string
    stack             *resolutionStack
    /* ownerKey is the node whose provider received this view, so a resolution made after that provider returned is recorded as its dependency; a view over the container itself has no owner */
    ownerKey string
    /* scopeSuspended is set while a container-owned provider builds its service, which may read only what the container holds. Suspension is a refusal: a scope-only service is reported as not existing, and the logger is the container's */
    scopeSuspended bool
    /* the kind a creation started through this view hands its provider's runtime */
    kind containercontract.Kind
    /* providerReturned is set once the provider that received this view has returned; from then on the live chain belongs to the resolution above it, and a resolution through the view starts a chain of its own */
    providerReturned atomic.Bool
}

/* childOwnedBy is the view handed to one node's provider: the same container, scope, resolution id and live stack, with the owning node and the context of the call that started the creation written on it. The suspension rides on the view, so the caller above keeps seeing the scope. */
func (instance *resolverContext) childOwnedBy(ctx context.Context, nodeKey string, scopeSuspended bool) *resolverContext {
    child := &resolverContext{
        containerInstance: instance.containerInstance,
        scopeInstance:     instance.scopeInstance,
        contextId:         instance.contextId,
        rootRequestedKey:  instance.rootRequestedKey,
        stack:             instance.stack,
        ownerKey:          nodeKey,
        scopeSuspended:    scopeSuspended,
        kind:              instance.kind,
    }

    child.ctx.Store(&contextHolder{ctx: ctx})

    return child
}

/* ForGoroutine answers a view for a goroutine the provider starts: it behaves as this view does once its provider has returned, so every resolution through it starts a chain of its own while the owner's dependency edge is still recorded, and it never reads the chain the provider is resolving on. It carries no context, so its Runtime() is detached and the goroutine passes its own context to every door. */
func (instance *resolverContext) ForGoroutine() containercontract.Resolver {
    goroutineView := &resolverContext{
        containerInstance: instance.containerInstance,
        scopeInstance:     instance.scopeInstance,
        contextId:         instance.contextId,
        rootRequestedKey:  "",
        stack:             newResolutionStack(),
        ownerKey:          instance.ownerKey,
        scopeSuspended:    instance.scopeSuspended,
        kind:              instance.lateKind(),
    }

    goroutineView.providerReturned.Store(true)

    return goroutineView
}

/* lateResolution answers the view a resolution through this one starts from once its provider has returned: a chain and a resolution id of its own, with the owner, the scope and the suspension kept, so the owner's dependency edge is still recorded while concurrent resolutions through one retained view — a Lazy built over a provider's resolver — never push onto one chain. The new chain is recorded in the wait graph as awaited by the resolution that handed this view out, so a cycle closed through the retained view while that resolution is still building is refused as circular instead of waiting on a creation its own caller holds; the edge can refuse only a wait on a creation that resolution owns, so it is written only while that resolution owns one, which spares a retained resolver used after the boot the exclusive lock, and the release, deferred by the caller, removes it. A view whose provider is still running answers nil and resolves on the live chain. */
func (instance *resolverContext) lateResolution() (*resolverContext, func()) {
    if false == instance.providerReturned.Load() {
        return nil, nil
    }

    lateResolver := &resolverContext{
        containerInstance: instance.containerInstance,
        scopeInstance:     instance.scopeInstance,
        contextId:         instance.containerInstance.resolverContextIdCounter.Add(1),
        rootRequestedKey:  "",
        stack:             newResolutionStack(),
        ownerKey:          instance.ownerKey,
        scopeSuspended:    instance.scopeSuspended,
        kind:              instance.lateKind(),
    }

    containerInstance := instance.containerInstance

    containerInstance.mutex.RLock()
    ancestorBuilding := containerInstance.ownsCreationInFlightLocked(instance.contextId, instance.scopeInstance)
    containerInstance.mutex.RUnlock()

    if false == ancestorBuilding {
        return lateResolver, func() {}
    }

    containerInstance.mutex.Lock()
    containerInstance.recordResolverWaitEdgeLocked(instance.contextId, lateResolver.contextId)
    containerInstance.mutex.Unlock()

    return lateResolver, func() {
        containerInstance.mutex.Lock()
        defer containerInstance.mutex.Unlock()

        containerInstance.clearResolverWaitLocked(instance.contextId, lateResolver.contextId)
    }
}

/* registerContainerEdgeLocked writes the edge into the container's graph, refusing one that would close a ring, and answers its release: the resolution holds the edge until it answers, keeping it on success. A type standing for one name is written as that name, so a name registered under the type later cannot unfold an edge already resolved. The container mutex is held, at the release too. */
func (instance *resolverContext) registerContainerEdgeLocked(parentKey string, nodeKey string) (func(acquired bool), error) {
    parentKey = instance.containerInstance.ringNodeKeyLocked(parentKey, nil)
    nodeKey = instance.containerInstance.ringNodeKeyLocked(nodeKey, nil)

    if ringErr := instance.containerInstance.refuseDependencyRingLocked(parentKey, nodeKey); nil != ringErr {
        return nil, ringErr
    }

    if parentKey == nodeKey {
        return func(bool) {}, nil
    }

    return holdProvisionalEdge(instance.containerInstance.dependencyGraph, instance.containerInstance.provisionalDependencyEdges, parentKey, nodeKey), nil
}

/* registerScopedEdgeLocked is registerContainerEdgeLocked over the scope's graph. */
func (instance *resolverContext) registerScopedEdgeLocked(scopeInstance *scope, parentKey string, nodeKey string) (func(acquired bool), error) {
    if ringErr := refuseScopedDependencyRingLocked(scopeInstance, parentKey, nodeKey); nil != ringErr {
        return nil, ringErr
    }

    return holdProvisionalEdge(scopeInstance.dependencyGraph, scopeInstance.provisionalDependencyEdges, parentKey, nodeKey), nil
}

/* parentNodeKey answers the node a resolution starting here depends on: the node being built, or the owner once its provider returned. */
func (instance *resolverContext) parentNodeKey() string {
    instance.stack.mutex.Lock()
    defer instance.stack.mutex.Unlock()

    if 0 < len(instance.stack.keys) {
        return instance.stack.keys[len(instance.stack.keys)-1]
    }

    return instance.ownerKey
}

/* claimRootRequestedKey records the key the resolution started from, once, and answers it; it reads and writes under the chain's mutex, since the views sharing one chain can be used from a goroutine the provider started */
func (instance *resolverContext) claimRootRequestedKey(requestedKey string) string {
    instance.stack.mutex.Lock()
    defer instance.stack.mutex.Unlock()

    if "" == instance.rootRequestedKey {
        instance.rootRequestedKey = requestedKey
    }

    return instance.rootRequestedKey
}

/* a suspended view points at its singleton's first creator's scope, possibly long closed, so its late creations are detached */
func (instance *resolverContext) lateKind() containercontract.Kind {
    if true == instance.scopeVisible() {
        return instance.scopeInstance.boundRuntimeKind()
    }

    return containercontract.KindDetached
}

/* bootScopedRefusal refuses at boot a name or type the container's live plan holds as scoped, read from the live plan since the boot scope opens before the registrations, and before the container's own answer, so a scoped service replacing a container one is refused too. It reads the scope even while suspended: a singleton built at boot that depends on a scoped service is the likeliest way here. Once the boot scope closed the boot is over, and the name answers as it does for a singleton built in a request. */
func (instance *resolverContext) bootScopedRefusal(serviceName string, serviceType reflect.Type) error {
    if nil == instance.scopeInstance || false == instance.scopeInstance.boot || nil == instance.scopeInstance.container.Load() {
        return nil
    }

    plan := instance.containerInstance.scopePlanForNewScope()
    _, scopedName := plan.providers[serviceName]
    _, scopedType := plan.typeProviders[serviceType]
    if ("" != serviceName && true == scopedName) || (nil != serviceType && true == scopedType) {
        refusalContext := exceptioncontract.Context{"serviceName": serviceName}
        if nil != serviceType {
            refusalContext = exceptioncontract.Context{"type": serviceType.String()}
        }

        return exception.NewError("a scoped service is not built at boot", refusalContext, ErrScopedServiceAtBoot)
    }

    return nil
}

/* a name no provider and no instance answers is judged against its phase under this caller's own kind before the creation guard, which would hand every caller coalesced on the name the leader's answer */
func (instance *resolverContext) uncoalescedPhaseRefusalLocked(serviceName string, providerExists bool) error {
    if true == providerExists || true == instance.containerInstance.teardownFinished {
        return nil
    }

    if _, exists := instance.lookupByName(serviceName)(); true == exists {
        return nil
    }

    return instance.phaseRefusal(serviceName)
}

/* phaseRefusal judges the kind of the resolution in flight: the visible scope's bound kind, otherwise the kind the chain carries, a late creation or a handle over the container carrying its caller's, so the three sources a name is reached through answer alike */
func (instance *resolverContext) phaseRefusal(serviceName string) error {
    reservedKinds, reserved := instance.containerInstance.phaseReservation(serviceName)
    if false == reserved {
        return nil
    }

    scopeKind := instance.kind
    if true == instance.scopeVisible() {
        scopeKind = instance.scopeInstance.boundRuntimeKind()
    }

    /* a runtime of another implementation may answer the zero kind, read as detached as an unbound scope is */
    if containercontract.KindUnspecified == scopeKind {
        scopeKind = containercontract.KindDetached
    }

    if containercontract.KindDetached == scopeKind {
        return nil
    }

    requiredKindNames := make([]string, 0, len(reservedKinds))
    for _, reservedKind := range reservedKinds {
        if reservedKind == scopeKind && false == instance.scopeVisible() {
            /* a container service is built with the scope suspended, so the phase value the scope may hold is out of its reach: no claim that the phase installed nothing */
            return exception.NewError(
                "the phase service is out of reach of a service built outside the scope",
                exceptioncontract.Context{
                    "serviceName": serviceName,
                    "kind":        scopeKind.String(),
                },
                ErrServiceNotRegistered,
            )
        }

        /* a scope of a phase the name is reserved for that installed nothing: the phase's value is missing, not the registration */
        if reservedKind == scopeKind {
            return exception.NewError(
                "the phase service is not installed in this scope",
                exceptioncontract.Context{
                    "serviceName": serviceName,
                    "kind":        scopeKind.String(),
                },
                ErrPhaseServiceNotInstalled,
            )
        }

        requiredKindNames = append(requiredKindNames, reservedKind.String())
    }

    return exception.NewError(
        "the service is installed by another phase",
        exceptioncontract.Context{
            "serviceName": serviceName,
            "required":    strings.Join(requiredKindNames, ", "),
            "given":       scopeKind.String(),
        },
        containercontract.ErrRuntimeKindRefused,
    )
}

/* scopedMembersRefusal refuses at boot a collection the live plan holds a scoped member of, which a scope would gather and the boot scope would silently omit */
func (instance *resolverContext) scopedMembersRefusal(interfaceType reflect.Type) error {
    if nil == instance.scopeInstance {
        return nil
    }

    return instance.scopeInstance.scopedMembersRefusal(interfaceType)
}

func (instance *resolverContext) scopeVisible() bool {
    return nil != instance.scopeInstance && false == instance.scopeSuspended
}

/* Closed reports whether what this resolution reads has stopped answering resolutions, so a LazyService over a provider's resolver turns terminal with it. A resolution reading the request scope ends with the request; one reading the container, including a container-owned provider's, ends once the teardown has finished. */
func (instance *resolverContext) Closed() bool {
    if true == instance.scopeVisible() {
        return instance.scopeInstance.Closed()
    }

    return instance.containerInstance.resolutionsRefused()
}

/* readsContainer tells a terminal LazyService which sentinel it answers, under the same predicate as Closed. */
func (instance *resolverContext) readsContainer() bool {
    return false == instance.scopeVisible()
}

func (instance *resolverContext) closedScopeCause() error {
    if nil == instance.scopeInstance {
        return ErrScopeClosed
    }

    return instance.scopeInstance.closedCause()
}

/* isScopeClosed lets a collection through this resolver refuse as it refuses through a closed scope, under the same predicate as Closed. */
func (instance *resolverContext) isScopeClosed() bool {
    return true == instance.scopeVisible() && true == instance.scopeInstance.isScopeClosed()
}

/* containerNameStore keeps a finished service under its name, and under the canonical type for a type-keyed resolution, under the container mutex. An override installed while the provider ran wins and the built value is handed back as the loser; otherwise the name is marked container-built. */
func containerNameStore(
    containerInstance *container,
    serviceName string,
    canonicalTargetType reflect.Type,
) instanceStore {
    return instanceStore{
        keep: func(value any) (any, bool, error) {
            if existingValue, exists := containerInstance.instances[serviceName]; true == exists {
                return existingValue, true, nil
            }

            containerInstance.instances[serviceName] = value
            containerInstance.builtServiceNames[serviceName] = struct{}{}
            containerInstance.recordCreationOrderLocked(containerNameNodeKey(serviceName))
            containerInstance.recordHeldIdentitiesLocked(containerNameNodeKey(serviceName), value)

            if nil != canonicalTargetType {
                containerInstance.typeInstances[canonicalTargetType] = value
                containerInstance.recordCreationOrderLocked(containerTypeNodeKey(canonicalTargetType))
                containerInstance.recordHeldIdentitiesLocked(containerTypeNodeKey(canonicalTargetType), value)
            }

            return value, false, nil
        },
    }
}

func (instance *resolverContext) Get(ctx context.Context, serviceName string) (answeredValue any, answeredErr error) {
    if true == exception.IsNil(ctx) {
        return nil, exception.NewError("context is required in get", exceptioncontract.Context{"serviceName": serviceName}, nil)
    }

    if "" == serviceName {
        return nil, exception.NewError("service name is required in get", nil, nil)
    }

    if bootErr := instance.bootScopedRefusal(serviceName, nil); nil != bootErr {
        return nil, bootErr
    }

    if lateResolver, release := instance.lateResolution(); nil != lateResolver {
        defer release()

        return lateResolver.Get(ctx, serviceName)
    }

    requestedKey := instance.claimRootRequestedKey(serviceName)

    /* the node key is settled before the push, since a scoped node must not wear the container's key */
    scopedProvider := providerAny(nil)
    scopedProviderExists := false
    if true == instance.scopeVisible() {
        scopedProvider, scopedProviderExists = instance.scopeInstance.scopedProviderByName(serviceName)
    }

    nodeKey := containerNameNodeKey(serviceName)
    if true == scopedProviderExists {
        nodeKey = scopedNameNodeKey(serviceName)
    }

    parentKey := instance.parentNodeKey()

    pushKeyErr := instance.pushKey(nodeKey, nil)
    if nil != pushKeyErr {
        return nil, pushKeyErr
    }
    defer instance.popKey()

    if true == instance.scopeVisible() {
        value, exists, lookupInstanceByNameErr := instance.scopeInstance.lookupInstanceByName(serviceName)
        if nil != lookupInstanceByNameErr {
            return nil, lookupInstanceByNameErr
        }

        /* an installed override answers before anything is built */
        if true == exists {
            /* the edge is recorded even when the scope already holds the service */
            if "" != parentKey && true == isScopedNodeKey(parentKey) && true == isScopedNodeKey(nodeKey) {
                instance.containerInstance.mutex.Lock()
                releaseEdge, edgeErr := instance.registerScopedEdgeLocked(instance.scopeInstance, parentKey, nodeKey)
                if nil == edgeErr {
                    releaseEdge(true)
                }
                instance.containerInstance.mutex.Unlock()

                if nil != edgeErr {
                    return nil, edgeErr
                }
            }

            return value, nil
        }

        if true == scopedProviderExists {
            scopeInstance := instance.scopeInstance

            instance.containerInstance.mutex.Lock()
            defer instance.containerInstance.mutex.Unlock()

            if "" != parentKey && true == isScopedNodeKey(parentKey) {
                releaseEdge, edgeErr := instance.registerScopedEdgeLocked(scopeInstance, parentKey, nodeKey)
                if nil != edgeErr {
                    return nil, edgeErr
                }

                defer func() { releaseEdge(nil == answeredErr) }()
            }

            return instance.scopedServiceByName(ctx, scopeInstance, serviceName, scopedProvider, nil)
        }
    }

    /* reached past the scope's own override and registration, a resolution with no node to record an edge for answers a built container service under the read lock */
    if "" == parentKey {
        if memoizedValue, memoized, memoizedErr := instance.memoizedContainerValue(serviceName); true == memoized || nil != memoizedErr {
            return memoizedValue, memoizedErr
        }
    }

    instance.containerInstance.mutex.Lock()
    defer instance.containerInstance.mutex.Unlock()

    /* a scoped parent writes no edge into the container's graph, which never reads it */
    if "" != parentKey && false == isScopedNodeKey(parentKey) && false == isScopedNodeKey(nodeKey) {
        releaseEdge, edgeErr := instance.registerContainerEdgeLocked(parentKey, nodeKey)
        if nil != edgeErr {
            return nil, edgeErr
        }

        /* registered after the mutex's deferred unlock, so it runs first, under the lock */
        defer func() { releaseEdge(nil == answeredErr) }()
    }

    /* the provider is read under the mutex, since the create closure runs unlocked */
    provider, providerExists := instance.containerInstance.providers[serviceName]

    if phaseErr := instance.uncoalescedPhaseRefusalLocked(serviceName, providerExists); nil != phaseErr {
        return nil, phaseErr
    }

    return instance.containerInstance.serviceWithCreationGuardLocked(
        guardedCreation{
            waitContext:  ctx,
            requestedKey: requestedKey,
            creatingKey:  serviceName,
            ownerNodeKey: nodeKey,
            getCreatingState: func() (*creationState, bool) {
                state, exists := instance.containerInstance.creatingByName[serviceName]
                return state, exists
            },
            setCreatingState: func(state *creationState) {
                instance.containerInstance.creatingByName[serviceName] = state
            },
            clearCreatingState: func() {
                delete(instance.containerInstance.creatingByName, serviceName)
            },
            lookup: instance.lookupByName(serviceName),
            create: func(resolver containercontract.Resolver) (any, error, *providerDebugInfo) {
                if false == providerExists {
                    if phaseErr := instance.phaseRefusal(serviceName); nil != phaseErr {
                        return nil, phaseErr, nil
                    }

                    return nil, exception.NewError(
                        "service is not registered",
                        exceptioncontract.Context{
                            "serviceName": serviceName,
                        },
                        ErrServiceNotRegistered,
                    ), nil
                }

                providerTypeString := reflect.TypeOf(provider).String()

                providerFunctionString := ""
                providerPointer := reflect.ValueOf(provider).Pointer()
                if 0 != providerPointer {
                    providerFunction := runtime.FuncForPC(providerPointer)
                    if nil != providerFunction {
                        providerFunctionString = providerFunction.Name()
                    }
                }

                createdValue, createErr := provider(resolver)

                return createdValue, createErr, &providerDebugInfo{
                    providerTypeString:     providerTypeString,
                    providerFunctionString: providerFunctionString,
                }
            },
            store:         containerNameStore(instance.containerInstance, serviceName, nil),
            suspendsScope: true,
        },
        instance,
    )
}

/* memoizedContainerValue reads a built container service under the read lock; it answers out of the map, bypassing the creation guard, so it refuses a finished teardown itself */
func (instance *resolverContext) memoizedContainerValue(serviceName string) (any, bool, error) {
    instance.containerInstance.mutex.RLock()
    memoizedValue, memoized := instance.containerInstance.instances[serviceName]
    teardownFinished := instance.containerInstance.teardownFinished
    instance.containerInstance.mutex.RUnlock()

    if true == teardownFinished {
        return nil, false, newContainerClosedError(serviceName)
    }

    return memoizedValue, memoized, nil
}

/* memoizedContainerValueByType is memoizedContainerValue for a type standing for one registered name whose type node is already filed, the only case the exclusive path would answer without writing */
func (instance *resolverContext) memoizedContainerValueByType(canonicalTargetType reflect.Type) (any, bool, error) {
    instance.containerInstance.mutex.RLock()
    defer instance.containerInstance.mutex.RUnlock()

    registeredServiceNames := instance.containerInstance.typeRegistrationNamesByType[canonicalTargetType]
    if 1 != len(registeredServiceNames) {
        return nil, false, nil
    }

    if true == instance.containerInstance.teardownFinished {
        return nil, false, newContainerClosedError(registeredServiceNames[0])
    }

    if _, filed := instance.containerInstance.typeInstances[canonicalTargetType]; false == filed {
        return nil, false, nil
    }

    memoizedValue, memoized := instance.containerInstance.instances[registeredServiceNames[0]]

    return memoizedValue, memoized, nil
}

/* lookupByName finds a named service for the creation guard: this scope's instance first, then the process-wide one. A closed scope reports nothing; the store raises that failure. */
func (instance *resolverContext) lookupByName(serviceName string) createWithGuardLookupFunc {
    return func() (any, bool) {
        if true == instance.scopeVisible() {
            scopeValue, scopeExists, lookupErr := instance.scopeInstance.lookupInstanceByName(serviceName)
            if nil == lookupErr && true == scopeExists {
                return scopeValue, true
            }
        }

        value, exists := instance.containerInstance.instances[serviceName]

        return value, exists
    }
}

func (instance *resolverContext) lookupByType(canonicalTargetType reflect.Type) createWithGuardLookupFunc {
    return func() (any, bool) {
        if true == instance.scopeVisible() {
            scopeValue, scopeExists, lookupErr := instance.scopeInstance.lookupInstanceByType(canonicalTargetType)
            if nil == lookupErr && true == scopeExists {
                return scopeValue, true
            }
        }

        value, exists := instance.containerInstance.typeInstances[canonicalTargetType]

        return value, exists
    }
}

func (instance *resolverContext) MustGet(ctx context.Context, serviceName string) any {
    value, getErr := instance.Get(ctx, serviceName)
    if nil != getErr {
        panicNamingService(getErr, serviceName)
    }

    return value
}

/* panicNamingService is the panic of every Must door resolving a name, told apart by a direct assertion where FromResolver asks errors.As: a melody error whole, the service name in its context unless a nested failure already named the service that failed, and a foreign error, a melody error under a foreign wrapper included, wrapped naming the service. */
func panicNamingService(getErr error, serviceName string) {
    melodyErr, isMelodyErr := getErr.(*exception.Error)
    if true == isMelodyErr && nil != melodyErr {
        if _, named := melodyErr.Context()["serviceName"]; false == named {
            melodyErr.SetContextValue("serviceName", serviceName)
        }

        exception.Panic(melodyErr)
    }

    exception.Panic(
        exception.NewError(
            "failed to get service instance",
            exceptioncontract.Context{
                "serviceName": serviceName,
            },
            getErr,
        ),
    )
}

func (instance *resolverContext) GetByType(ctx context.Context, targetType reflect.Type) (answeredValue any, answeredErr error) {
    if true == exception.IsNil(ctx) {
        return nil, exception.NewError("context is required in get by type", nil, nil)
    }

    if nil == targetType {
        return nil, exception.NewError(
            "service type is required in get by type",
            nil,
            nil,
        )
    }

    canonicalTargetType := canonicalServiceType(targetType)
    if nil == canonicalTargetType {
        return nil, exception.NewError(
            "canonical type is nil in get by type",
            nil,
            nil,
        )
    }

    if bootErr := instance.bootScopedRefusal("", canonicalTargetType); nil != bootErr {
        return nil, bootErr
    }

    if lateResolver, release := instance.lateResolution(); nil != lateResolver {
        defer release()

        return lateResolver.GetByType(ctx, targetType)
    }

    requestedKey := instance.claimRootRequestedKey(containerTypeNodeKey(canonicalTargetType))
    typeKey := typeIdentityKey(canonicalTargetType)

    /* the scoped registrations are looked up before the node key is settled */
    scopedTypeServiceNames := []string(nil)
    scopedTypeNamesExist := false
    scopedTypeProvider := providerAny(nil)
    scopedTypeProviderExists := false
    if true == instance.scopeVisible() {
        scopedTypeServiceNames, scopedTypeNamesExist = instance.scopeInstance.scopedTypeRegistrationNames(canonicalTargetType)
        if false == scopedTypeNamesExist {
            scopedTypeProvider, scopedTypeProviderExists = instance.scopeInstance.scopedProviderByType(canonicalTargetType)
        }
    }

    nodeKey := containerTypeNodeKeyPrefix + typeKey
    if true == scopedTypeNamesExist || true == scopedTypeProviderExists {
        nodeKey = scopedTypeNodeKey(typeKey)
    }

    /* a scoped type standing for one name is that name's node, on the stack and in the graph, as its creation is */
    if 1 == len(scopedTypeServiceNames) {
        nodeKey = scopedNameNodeKey(scopedTypeServiceNames[0])
    }

    parentKey := instance.parentNodeKey()

    pushKeyErr := instance.pushKey(nodeKey, canonicalTargetType)
    if nil != pushKeyErr {
        return nil, pushKeyErr
    }
    defer instance.popKey()

    if true == instance.scopeVisible() {
        value, exists, lookupInstanceByTypeErr := instance.scopeInstance.lookupInstanceByType(canonicalTargetType)
        if nil != lookupInstanceByTypeErr {
            return nil, lookupInstanceByTypeErr
        }

        if true == exists {
            /* an already-held scoped instance is depended on, as in Get */
            if "" != parentKey && true == isScopedNodeKey(parentKey) && true == isScopedNodeKey(nodeKey) {
                instance.containerInstance.mutex.Lock()
                releaseEdge, edgeErr := instance.registerScopedEdgeLocked(instance.scopeInstance, parentKey, nodeKey)
                if nil == edgeErr {
                    releaseEdge(true)
                }
                instance.containerInstance.mutex.Unlock()

                if nil != edgeErr {
                    return nil, edgeErr
                }
            }

            return value, nil
        }

        if true == scopedTypeNamesExist {
            if 1 < len(scopedTypeServiceNames) {
                completeConflicts := make([]string, 0, len(scopedTypeServiceNames))
                completeConflicts = append(completeConflicts, scopedTypeServiceNames...)
                sort.Strings(completeConflicts)

                return nil, exception.NewError(
                    "scoped service type has multiple registrations",
                    exceptioncontract.Context{
                        "type":      canonicalTargetType.String(),
                        "conflicts": completeConflicts,
                    },
                    ErrServiceTypeAmbiguous,
                )
            }

            scopeInstance := instance.scopeInstance
            serviceName := scopedTypeServiceNames[0]

            scopedProvider, scopedProviderExists := scopeInstance.scopedProviderByName(serviceName)
            if false == scopedProviderExists {
                return nil, exception.NewError(
                    "scoped service type names a service that is not registered",
                    exceptioncontract.Context{
                        "type":        canonicalTargetType.String(),
                        "serviceName": serviceName,
                    },
                    ErrServiceNotRegistered,
                )
            }

            instance.containerInstance.mutex.Lock()
            defer instance.containerInstance.mutex.Unlock()

            if "" != parentKey && true == isScopedNodeKey(parentKey) {
                releaseEdge, edgeErr := instance.registerScopedEdgeLocked(scopeInstance, parentKey, nodeKey)
                if nil != edgeErr {
                    return nil, edgeErr
                }

                defer func() { releaseEdge(nil == answeredErr) }()
            }

            /* the type resolves through its registered name, so name and type reach one instance */
            return instance.scopedServiceByName(ctx, scopeInstance, serviceName, scopedProvider, canonicalTargetType)
        }

        if true == scopedTypeProviderExists {
            scopeInstance := instance.scopeInstance

            instance.containerInstance.mutex.Lock()
            defer instance.containerInstance.mutex.Unlock()

            if "" != parentKey && true == isScopedNodeKey(parentKey) {
                releaseEdge, edgeErr := instance.registerScopedEdgeLocked(scopeInstance, parentKey, nodeKey)
                if nil != edgeErr {
                    return nil, edgeErr
                }

                defer func() { releaseEdge(nil == answeredErr) }()
            }

            return instance.scopedServiceByType(ctx, scopeInstance, typeKey, canonicalTargetType, scopedTypeProvider)
        }
    }

    if "" == parentKey {
        if memoizedValue, memoized, memoizedErr := instance.memoizedContainerValueByType(canonicalTargetType); true == memoized || nil != memoizedErr {
            return memoizedValue, memoizedErr
        }
    }

    instance.containerInstance.mutex.Lock()
    defer instance.containerInstance.mutex.Unlock()

    /* a scope-keyed dependent writes no edge into the container's graph, as in Get */
    if "" != parentKey && false == isScopedNodeKey(parentKey) && false == isScopedNodeKey(nodeKey) {
        releaseEdge, edgeErr := instance.registerContainerEdgeLocked(parentKey, nodeKey)
        if nil != edgeErr {
            return nil, edgeErr
        }

        /* registered after the mutex's deferred unlock, so it runs first, under the lock */
        defer func() { releaseEdge(nil == answeredErr) }()
    }

    registeredServiceNames, exists := instance.containerInstance.typeRegistrationNamesByType[canonicalTargetType]
    if true == exists && 0 < len(registeredServiceNames) {
        if 1 < len(registeredServiceNames) {
            completeConflicts := make([]string, 0, len(registeredServiceNames))
            completeConflicts = append(completeConflicts, registeredServiceNames...)
            sort.Strings(completeConflicts)

            return nil, exception.NewError(
                "service type has multiple registrations",
                exceptioncontract.Context{
                    "type":      canonicalTargetType.String(),
                    "conflicts": completeConflicts,
                },
                ErrServiceTypeAmbiguous,
            )
        }

        serviceName := registeredServiceNames[0]

        /* the memoized read answers without the creation guard, so it refuses a finished teardown itself, as the fast path of Get does */
        if true == instance.containerInstance.teardownFinished {
            return nil, newContainerClosedError(serviceName)
        }

        value, valueExists := instance.containerInstance.instances[serviceName]
        if true == valueExists {
            instance.containerInstance.typeInstances[canonicalTargetType] = value
            /* the type node is filed here, after the value was walked under its name: the shared record is handed to it, as the filing paths hand it */
            instance.containerInstance.recordHeldIdentitiesLocked(containerTypeNodeKey(canonicalTargetType), value)
            return value, nil
        }

        /* the provider is read under the mutex, since the create closure runs unlocked */
        provider, providerExists := instance.containerInstance.providers[serviceName]

        if phaseErr := instance.uncoalescedPhaseRefusalLocked(serviceName, providerExists); nil != phaseErr {
            return nil, phaseErr
        }

        return instance.containerInstance.serviceWithCreationGuardLocked(
            guardedCreation{
                waitContext:  ctx,
                requestedKey: requestedKey,
                creatingKey:  serviceName,
                ownerNodeKey: nodeKey,
                getCreatingState: func() (*creationState, bool) {
                    state, exists := instance.containerInstance.creatingByName[serviceName]
                    return state, exists
                },
                setCreatingState: func(state *creationState) {
                    instance.containerInstance.creatingByName[serviceName] = state
                },
                clearCreatingState: func() {
                    delete(instance.containerInstance.creatingByName, serviceName)
                },
                lookup: instance.lookupByName(serviceName),
                create: func(resolver containercontract.Resolver) (any, error, *providerDebugInfo) {
                    if false == providerExists {
                        if phaseErr := instance.phaseRefusal(serviceName); nil != phaseErr {
                            return nil, phaseErr, nil
                        }

                        return nil, exception.NewError(
                            "service is not registered",
                            exceptioncontract.Context{
                                "serviceName": serviceName,
                            },
                            ErrServiceNotRegistered,
                        ), nil
                    }

                    providerTypeString := reflect.TypeOf(provider).String()

                    providerFunctionString := ""
                    providerPointer := reflect.ValueOf(provider).Pointer()
                    if 0 != providerPointer {
                        providerFunction := runtime.FuncForPC(providerPointer)
                        if nil != providerFunction {
                            providerFunctionString = providerFunction.Name()
                        }
                    }

                    createdValue, createErr := provider(resolver)

                    return createdValue, createErr, &providerDebugInfo{
                        providerTypeString:     providerTypeString,
                        providerFunctionString: providerFunctionString,
                    }
                },
                store:         containerNameStore(instance.containerInstance, serviceName, canonicalTargetType),
                suspendsScope: true,
            },
            instance,
        )
    }

    /* a type registers its provider with its name, so a type no name stands for is not registered; refused as the creation guard refuses once the teardown finished */
    if true == instance.containerInstance.teardownFinished {
        return nil, newContainerClosedError(typeKey)
    }

    /* judged as the name is: a registration or a held instance of the reserved name wins over the reservation */
    if reservedName, bound := instance.containerInstance.phaseTypeReservation(canonicalTargetType); true == bound {
        _, providerExists := instance.containerInstance.providers[reservedName]
        if refusal := instance.uncoalescedPhaseRefusalLocked(reservedName, providerExists); nil != refusal {
            return nil, refusal
        }
    }

    return nil, exception.NewError(
        "service type is not registered",
        exceptioncontract.Context{
            "type": canonicalTargetType.String(),
        },
        ErrServiceNotRegistered,
    )
}

func (instance *resolverContext) MustGetByType(ctx context.Context, targetType reflect.Type) any {
    value, getByTypeErr := instance.GetByType(ctx, targetType)
    if nil != getByTypeErr {
        panicNamingServiceType(getByTypeErr, targetType)
    }

    return value
}

/* panicNamingServiceType is the panic of every Must door resolving a type: a melody error whole, the type written under the type key only where no nested failure named one, as panicNamingService writes the name, and a foreign error wrapped naming the type. */
func panicNamingServiceType(getByTypeErr error, targetType reflect.Type) {
    typeString := ""
    if nil != targetType {
        typeString = targetType.String()
    }

    melodyErr, isMelodyErr := getByTypeErr.(*exception.Error)
    if true == isMelodyErr && nil != melodyErr {
        /* a nested failure keeps the type of the service that failed: the outer type would point the reader at a service that is registered */
        if false == failureNamesAnotherType(melodyErr, "type", typeString) {
            melodyErr.SetContextValue("type", typeString)
        }

        exception.Panic(melodyErr)
    }

    exception.Panic(
        exception.NewError(
            "failed to get service instance by type",
            exceptioncontract.Context{
                "type": typeString,
            },
            getByTypeErr,
        ),
    )
}

/* Runtime is a snapshot of the resolution in flight: a provider keeps the resolver, not its runtime */
func (instance *resolverContext) Runtime() containercontract.Runtime {
    holder := instance.ctx.Load()
    if nil == holder || true == exception.IsNil(holder.ctx) {
        return newDetachedRuntime(&suspendedScope{resolver: instance})
    }

    if true == instance.scopeVisible() {
        return &resolutionRuntime{ctx: holder.ctx, kind: instance.kind, scope: newProviderScope(instance, instance.scopeInstance)}
    }

    return &resolutionRuntime{ctx: holder.ctx, kind: instance.kind, scope: &suspendedScope{resolver: instance}}
}

func (instance *resolverContext) markProviderReturned() {
    instance.ctx.Store(nil)
    instance.providerReturned.Store(true)
}

type contextHolder struct {
    ctx context.Context
}

/* Has answers under the same suspension Get enforces. */
func (instance *resolverContext) Has(serviceName string) bool {
    if true == instance.scopeVisible() {
        return instance.scopeInstance.Has(serviceName)
    }

    return instance.containerInstance.Has(serviceName)
}

func (instance *resolverContext) HasType(targetType reflect.Type) bool {
    if true == instance.scopeVisible() {
        return instance.scopeInstance.HasType(targetType)
    }

    return instance.containerInstance.HasType(targetType)
}

func (instance *resolverContext) pushKey(creatingKey string, creatingType reflect.Type) error {
    if "" == creatingKey {
        return exception.NewError(
            "creating key is empty",
            nil,
            nil,
        )
    }

    instance.stack.mutex.Lock()
    defer instance.stack.mutex.Unlock()

    for _, key := range instance.stack.keys {
        if key == creatingKey {
            return exception.NewError(
                "circular service dependency detected",
                exceptioncontract.Context{
                    "creatingKey": creatingKey,
                    "stack":       instance.stack.chainWithRepeatLocked(creatingKey),
                },
                ErrCircularDependency,
            )
        }
    }

    instance.stack.keys = append(instance.stack.keys, creatingKey)
    instance.stack.types = append(instance.stack.types, creatingType)

    return nil
}

func (instance *resolverContext) popKey() {
    instance.stack.mutex.Lock()
    defer instance.stack.mutex.Unlock()

    if 0 == len(instance.stack.keys) {
        return
    }

    instance.stack.keys = instance.stack.keys[:len(instance.stack.keys)-1]
    instance.stack.types = instance.stack.types[:len(instance.stack.types)-1]
}

func (instance *resolverContext) stackStringWithRepeat(repeatedKey string) string {
    instance.stack.mutex.Lock()
    defer instance.stack.mutex.Unlock()

    return instance.stack.chainWithRepeatLocked(repeatedKey)
}

/* TypesImplementing lets a provider collect through the resolver it receives. A resolution seeing its scope collects what the scope reaches; a container provider, its scope suspended, collects only the container's services. */
func (instance *resolverContext) TypesImplementing(interfaceType reflect.Type) []reflect.Type {
    if true == instance.scopeVisible() {
        return instance.scopeInstance.TypesImplementing(interfaceType)
    }

    return instance.containerInstance.TypesImplementing(interfaceType)
}

func (instance *resolverContext) ReferencesImplementing(interfaceType reflect.Type) []containercontract.ServiceReference {
    if true == instance.scopeVisible() {
        return instance.scopeInstance.ReferencesImplementing(interfaceType)
    }

    return instance.containerInstance.ReferencesImplementing(interfaceType)
}

/* isResolvingReference reports whether the reference is the service this context is creating now, the innermost node; only that one is excluded from a collection, so a deeper one fails as the circular dependency it is. On a type node the exclusion narrows to the name held in creation, by reflect.Type identity. */
func (instance *resolverContext) isResolvingReference(reference containercontract.ServiceReference) bool {
    /* a view whose provider returned creates nothing, and the chain it shares is the resolution above it */
    if true == instance.providerReturned.Load() {
        return false
    }

    instance.stack.mutex.Lock()
    if 0 == len(instance.stack.keys) {
        instance.stack.mutex.Unlock()

        return false
    }

    topIndex := len(instance.stack.keys) - 1
    topKey := instance.stack.keys[topIndex]
    topType := instance.stack.types[topIndex]
    instance.stack.mutex.Unlock()

    if containerNameNodeKey(reference.ServiceName) == topKey || scopedNameNodeKey(reference.ServiceName) == topKey {
        return true
    }

    if nil == topType || topType != reference.ServiceType {
        return false
    }

    instance.containerInstance.mutex.RLock()
    state, isCreating := instance.containerInstance.creatingByName[reference.ServiceName]
    instance.containerInstance.mutex.RUnlock()

    if true == isCreating {
        return state.ownerContextId == instance.contextId
    }

    /* an idle sibling name of the collector's type */
    return false
}

var (
    _ containercontract.Resolver   = (*resolverContext)(nil)
    _ containercontract.TypeLister = (*resolverContext)(nil)
    _ referenceResolutionChecker   = (*resolverContext)(nil)
    _ closedScopeChecker           = (*resolverContext)(nil)
)
