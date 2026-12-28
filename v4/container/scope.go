package container

import (
    "context"
    "fmt"
    "reflect"
    "runtime"
    "slices"
    "sort"
    "strconv"
    "strings"
    "sync"
    "sync/atomic"
    "time"

    "github.com/precision-soft/melody/v4/bound"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
)

/* scopeFiling is every value a scope files, installed, created or evicted */
type scopeFiling struct {
    installed     map[string]any
    created       map[string]any
    createdByType map[reflect.Type]any
    evicted       []any
}

func (instance scopeFiling) holds(value any) bool {
    index := newHeldValueIndex(len(instance.created))
    for _, installedValue := range instance.installed {
        index.add(installedValue)
    }
    for _, createdValue := range instance.created {
        index.add(createdValue)
    }
    for _, createdValue := range instance.createdByType {
        index.add(createdValue)
    }
    for _, evictedValue := range instance.evicted {
        index.add(evictedValue)
    }

    return index.holds(value)
}

func newScope(containerInstance *container, plan *scopePlan) containercontract.Scope {
    if nil == plan {
        plan = newEmptyScopePlan()
    }

    scopeInstance := &scope{
        teardownTimeout:      containerInstance.scopeTeardownTimeout,
        plan:                 plan,
        instances:            make(map[string]any),
        typeInstances:        make(map[reflect.Type]any),
        createdInstances:     make(map[string]any),
        createdTypeInstances: make(map[reflect.Type]any),
        createdAliasNodeKeys: make(map[string]string),

        ownProviders:                   make(map[string]providerAny),
        ownTypeRegistrationNamesByType: make(map[reflect.Type][]string),
        ownReplacesContainerService:    make(map[string]bool),
        ownCollectionPriorityByName:    make(map[string]int),
        ownLeftOpenByName:              make(map[string]bool),

        creatingByName:             make(map[string]*creationState),
        dependencyGraph:            make(map[string]map[string]struct{}),
        provisionalDependencyEdges: make(map[string]map[string]int),

        creationOrderByNodeKey: make(map[string]int),

        doneChannel: make(chan struct{}),
    }
    scopeInstance.container.Store(containerInstance)

    return scopeInstance
}

type scope struct {
    mutex     sync.RWMutex
    container atomic.Pointer[container]
    /* the containercontract.Kind of the runtime built over this scope: KindUnspecified until a runtime constructor binds it, then fixed */
    runtimeKind atomic.Uint32
    /* the boot scope builds no scoped service */
    boot bool
    /* the immutable plan this scope was created against, shared by reference so creating a scope is O(1) */
    plan *scopePlan

    teardownTimeout bound.Resolved[time.Duration]
    instances       map[string]any
    typeInstances   map[reflect.Type]any
    /* made by the first close and closed when its services are closed */
    closeFinishedChannel chan struct{}
    /* the goroutine running the first close's teardown, so a close reached from a closing service answers at once instead of waiting on itself */
    closingGoroutine uint64
    /* the first close's answer, written before closeFinishedChannel closes */
    closeErr error
    /* the names whose overrides filed an unclaimed canonical type; two make a by-type resolution of it ambiguous, as two registrations do */
    overrideNamesByCanonicalType map[reflect.Type][]string
    /* the services built through this scope, apart from the overrides installed into it, which outlive the scope */
    createdInstances     map[string]any
    createdTypeInstances map[reflect.Type]any
    /* the type→name link of an instance filed under both, written at the dual filing; the teardown collapses along it so the instance closes once, after its dependents */
    createdAliasNodeKeys map[string]string
    /* a created instance evicted by a ClosedWithScope override is still the scope's to close, after the ordered walk */
    evictedCreatedInstances []any
    /* heldElsewhereInstances are the created instances the container or an installer held when they were filed: a provider that answered one hands the scope nothing to close */
    heldElsewhereInstances []any
    /* handedOverInstances are the values installed ClosedWithScope, the scope's to close whoever else holds them */
    handedOverInstances []any
    /* leftOpenNodeKeys are the name nodes, which their type filings follow, of LeftOpenByScope registrations: the declaration is the registration's, so another one that answers the same value still closes it */
    leftOpenNodeKeys map[string]struct{}
    /* filingAtClose is what the scope filed when it closed, kept while a creation is in flight, whose provider may answer one of those values */
    filingAtClose scopeFiling
    /* registrations made on this scope itself, layered over the plan */
    ownProviders                   map[string]providerAny
    ownTypeRegistrationNamesByType map[reflect.Type][]string
    ownReplacesContainerService    map[string]bool
    ownCollectionPriorityByName    map[string]int
    ownLeftOpenByName              map[string]bool
    /* creatingByName and dependencyGraph are guarded by the container mutex, not this scope's; Close must never nil them */
    creatingByName  map[string]*creationState
    dependencyGraph map[string]map[string]struct{}
    /* provisionalDependencyEdges is the container's for this scope's graph, guarded like it */
    provisionalDependencyEdges map[string]map[string]int
    /* the order this scope's teardown nodes came into being, written under the scope mutex */
    creationOrderByNodeKey map[string]int
    creationOrderCounter   int
    /* doneChannel is closed once, when the scope closes, so a resolution parked on one of this scope's creations leaves with ErrScopeClosed */
    doneChannel chan struct{}
    doneOnce    sync.Once
}

/* the first time only; the scope mutex is held */
func (instance *scope) recordCreationOrderLocked(nodeKey string) {
    if _, stamped := instance.creationOrderByNodeKey[nodeKey]; true == stamped {
        return
    }

    instance.creationOrderCounter = instance.creationOrderCounter + 1
    instance.creationOrderByNodeKey[nodeKey] = instance.creationOrderCounter
}

/* closedCause is the sentinel a closed scope refuses under; the boot scope names the finished boot as well. */
func (instance *scope) closedCause() error {
    if true == instance.boot {
        return errBootScopeClosed
    }

    return ErrScopeClosed
}

func (instance *scope) Get(ctx context.Context, serviceName string) (any, error) {
    if "" == serviceName {
        return nil, exception.NewError(
            "service name is empty in get",
            nil,
            nil,
        )
    }

    containerInstance := instance.container.Load()
    if nil == containerInstance {
        /* a closed scope answers an error, not a panic: a goroutine outliving its request has no recover; the Must wrappers still panic */
        return nil, exception.NewError(
            "scope is closed",
            nil,
            instance.closedCause(),
        )
    }

    resolver := newScopeResolverContext(containerInstance, instance)

    return resolver.Get(ctx, serviceName)
}

func (instance *scope) MustGet(ctx context.Context, serviceName string) any {
    value, getErr := instance.Get(ctx, serviceName)
    if nil != getErr {
        panicNamingService(getErr, serviceName)
    }

    return value
}

func (instance *scope) GetByType(ctx context.Context, targetType reflect.Type) (any, error) {
    if nil == targetType {
        return nil, exception.NewError(
            "service type is required in get by type",
            nil,
            nil,
        )
    }

    containerInstance := instance.container.Load()
    if nil == containerInstance {
        /* a closed scope answers an error, as in Get */
        return nil, exception.NewError(
            "scope is closed",
            nil,
            instance.closedCause(),
        )
    }

    resolver := newScopeResolverContext(containerInstance, instance)

    return resolver.GetByType(ctx, targetType)
}

func (instance *scope) MustGetByType(ctx context.Context, targetType reflect.Type) any {
    value, getByTypeErr := instance.GetByType(ctx, targetType)
    if nil != getByTypeErr {
        panicNamingServiceType(getByTypeErr, targetType)
    }

    return value
}

func (instance *scope) scopedMembersRefusal(interfaceType reflect.Type) error {
    if false == instance.boot {
        return nil
    }

    containerInstance := instance.container.Load()
    if nil == containerInstance {
        return nil
    }

    for scopedType := range containerInstance.scopePlanForNewScope().typeRegistrationNamesByType {
        if true == scopedType.Implements(interfaceType) {
            return exception.NewError(
                "a scoped service is not built at boot",
                exceptioncontract.Context{"interface": interfaceType.String(), "type": scopedType.String()},
                ErrScopedServiceAtBoot,
            )
        }
    }

    return nil
}

/* the caller already holds the scope, so its detached runtime answers it unsuspended */
func (instance *scope) Runtime() containercontract.Runtime {
    return newDetachedRuntime(instance)
}

func (instance *scope) Has(serviceName string) bool {
    if "" == serviceName {
        return false
    }

    containerInstance := instance.container.Load()
    if nil == containerInstance {
        return false
    }

    /* the scope's answer is read and its lock released before the container is asked, since the container reaches into the scope under its own lock */
    instance.mutex.RLock()
    _, exists := instance.instances[serviceName]
    if false == exists {
        _, exists = instance.createdInstances[serviceName]
    }
    if false == exists {
        _, exists = instance.ownProviders[serviceName]
    }
    instance.mutex.RUnlock()

    if true == exists {
        return true
    }

    /* a scoped registration answers before it is built; the plan is immutable and needs no lock */
    if _, planned := instance.plan.providers[serviceName]; true == planned {
        return true
    }

    return containerInstance.Has(serviceName)
}

func (instance *scope) HasType(targetType reflect.Type) bool {
    if nil == targetType {
        return false
    }

    containerInstance := instance.container.Load()
    if nil == containerInstance {
        return false
    }

    /* every lookup is canonical, as the overrides and registrations are filed */
    canonicalType := canonicalServiceType(targetType)
    if nil == canonicalType {
        return false
    }

    /* the scope answers first and releases its lock before the container is asked */
    instance.mutex.RLock()
    _, exists := instance.typeInstances[canonicalType]
    if false == exists {
        _, exists = instance.createdTypeInstances[canonicalType]
    }
    if false == exists {
        _, exists = instance.ownTypeRegistrationNamesByType[canonicalType]
    }
    instance.mutex.RUnlock()

    if true == exists {
        return true
    }

    if _, planned := instance.plan.typeRegistrationNamesByType[canonicalType]; true == planned {
        return true
    }

    return containerInstance.HasType(canonicalType)
}

func (instance *scope) OverrideInstance(serviceName string, value any, options containercontract.OverrideOptions) error {
    if "" == serviceName {
        return exception.NewError(
            "service name is empty in override instance",
            nil,
            nil,
        )
    }

    if true == strings.HasPrefix(serviceName, ProtectedServicePrefix) {
        return exception.NewError(
            "service is protected and cannot be overridden",
            map[string]any{
                "serviceName": serviceName,
            },
            nil,
        )
    }

    return instance.OverrideProtectedInstance(serviceName, value, options)
}

func (instance *scope) MustOverrideInstance(serviceName string, value any, options containercontract.OverrideOptions) {
    overrideInstanceErr := instance.OverrideInstance(serviceName, value, options)
    if nil != overrideInstanceErr {
        exception.Panic(
            exception.NewError(
                "failed to override service instance",
                map[string]any{
                    "serviceName": serviceName,
                },
                overrideInstanceErr,
            ),
        )
    }
}

func (instance *scope) OverrideProtectedInstance(serviceName string, value any, options containercontract.OverrideOptions) error {
    if "" == serviceName {
        return exception.NewError(
            "service name is empty in override instance",
            nil,
            nil,
        )
    }

    if true == exception.IsNil(value) {
        return exception.NewError(
            "value is nil in override instance",
            map[string]any{
                "serviceName": serviceName,
            },
            nil,
        )
    }

    /* an override closed with the scope is closed by its teardown, so a value carrying Close alone is refused */
    if true == options.ClosedWithScope && true == closeOnlyValueRefused(value, nil) {
        return newCloseDoorRequiredError("the override's value", serviceName, reflect.TypeOf(value))
    }

    valueType := reflect.TypeOf(value)
    if nil == valueType {
        return exception.NewError(
            "service type is nil in override instance",
            map[string]any{
                "serviceName": serviceName,
            },
            nil,
        )
    }

    canonicalType := canonicalServiceType(valueType)
    if nil == canonicalType {
        return exception.NewError(
            "canonical type is nil in override instance",
            map[string]any{
                "serviceName": serviceName,
                "valueType":   valueType.String(),
            },
            nil,
        )
    }

    /* the container's registered types are read before the scope lock, container before scope being the only lock order */
    containerInstance := instance.container.Load()
    if nil == containerInstance {
        return exception.NewError(
            "scope is closed",
            map[string]any{
                "refusedAt":   "entry",
                "serviceName": serviceName,
            },
            instance.closedCause(),
        )
    }

    /* a type bound to a reserved phase name answers that phase's value, so an override of another name under it is refused as a registration is */
    if reservedName, reservedForAnother := containerInstance.phaseTypeReservedForAnotherName(canonicalType, serviceName); true == reservedForAnother {
        return newPhaseServiceTypeReservedError(serviceName, canonicalType, reservedName)
    }

    propagatedTypes := containerInstance.registeredTypesForServiceName(serviceName)

    /* a phase install is exposed under every type bound to its name, the contract types beside the concrete one, so a resolution by type finds the value in its phase */
    propagatedTypes = append(propagatedTypes, containerInstance.phaseTypesForServiceName(serviceName)...)

    /* the override is exposed under its own canonical type only when no service anywhere registered that type */
    canonicalTypeClaimed := 0 < len(containerInstance.serviceNamesForRegisteredType(canonicalType))
    if false == canonicalTypeClaimed {
        if planNames, exists := instance.plan.typeRegistrationNamesByType[canonicalType]; true == exists && 0 < len(planNames) {
            canonicalTypeClaimed = true
        }
    }

    for registeredType, registeredServiceNames := range instance.plan.typeRegistrationNamesByType {
        for _, registeredServiceName := range registeredServiceNames {
            if serviceName == registeredServiceName {
                propagatedTypes = append(propagatedTypes, registeredType)
                break
            }
        }
    }

    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    if nil == instance.container.Load() {
        /* a closed scope answers an error, as in Get; the stage tells this refusal from the entry one */
        return exception.NewError(
            "scope is closed",
            map[string]any{
                "refusedAt":   "lockHandOff",
                "serviceName": serviceName,
            },
            instance.closedCause(),
        )
    }

    if false == canonicalTypeClaimed {
        if ownNames, exists := instance.ownTypeRegistrationNamesByType[canonicalType]; true == exists && 0 < len(ownNames) {
            canonicalTypeClaimed = true
        }
    }

    for registeredType, registeredServiceNames := range instance.ownTypeRegistrationNamesByType {
        for _, registeredServiceName := range registeredServiceNames {
            if serviceName == registeredServiceName {
                propagatedTypes = append(propagatedTypes, registeredType)
                break
            }
        }
    }

    /* the override reaches every type this name is registered under, and a value a registered type cannot hold is refused before anything is written */
    for _, registeredType := range propagatedTypes {
        if false == overrideValueFitsRegisteredType(valueType, registeredType) {
            return exception.NewError(
                "override value is not assignable to the registered service type",
                map[string]any{
                    "serviceName":    serviceName,
                    "registeredType": registeredType.String(),
                    "valueType":      valueType.String(),
                },
                nil,
            )
        }
    }

    instance.instances[serviceName] = value

    /* an override closed with the scope is filed into the created maps, which the teardown walks; a created instance it evicts goes to the graveyard */
    evictedByName, nameEvicted := any(nil), false
    if true == options.ClosedWithScope {
        if evictedValue, evicted := instance.createdInstances[serviceName]; true == evicted {
            instance.evictCreatedLocked(scopedNameNodeKey(serviceName), evictedValue)
            evictedByName, nameEvicted = evictedValue, true
        }

        instance.createdInstances[serviceName] = value
        instance.recordCreationOrderLocked(scopedNameNodeKey(serviceName))

        instance.handedOverInstances = append(instance.handedOverInstances, value)
    }

    /* a name overridden again under another type leaves the type it held before, which it makes ambiguous no more */
    for filedType, filedNames := range instance.overrideNamesByCanonicalType {
        if (false == canonicalTypeClaimed && filedType == canonicalType) || false == slices.Contains(filedNames, serviceName) {
            continue
        }

        remainingNames := slices.DeleteFunc(slices.Clone(filedNames), func(filedName string) bool {
            return serviceName == filedName
        })
        if 0 == len(remainingNames) {
            delete(instance.overrideNamesByCanonicalType, filedType)
            instance.dropTypeFilingOfNameLocked(filedType, serviceName)

            continue
        }

        instance.overrideNamesByCanonicalType[filedType] = remainingNames

        /* the one name left holding the type answers it again, not the value this name held */
        if remainingValue, held := instance.instances[remainingNames[0]]; 1 == len(remainingNames) && true == held {
            instance.typeInstances[filedType] = remainingValue
        }
    }

    /* exposed under the value's own canonical type only when that type is free */
    overriddenTypes := make([]reflect.Type, 0, 1+len(propagatedTypes))
    seenTypes := map[reflect.Type]struct{}{}

    if false == canonicalTypeClaimed {
        overriddenTypes = append(overriddenTypes, canonicalType)
        seenTypes[canonicalType] = struct{}{}

        if nil == instance.overrideNamesByCanonicalType {
            instance.overrideNamesByCanonicalType = make(map[reflect.Type][]string)
        }
        if false == slices.Contains(instance.overrideNamesByCanonicalType[canonicalType], serviceName) {
            instance.overrideNamesByCanonicalType[canonicalType] = append(instance.overrideNamesByCanonicalType[canonicalType], serviceName)
        }
    }

    for _, registeredType := range propagatedTypes {
        if _, seen := seenTypes[registeredType]; true == seen {
            continue
        }

        seenTypes[registeredType] = struct{}{}
        overriddenTypes = append(overriddenTypes, registeredType)
    }

    for _, overriddenType := range overriddenTypes {
        instance.typeInstances[overriddenType] = value

        if true == options.ClosedWithScope {
            /* a type filing aliasing the name's evicted filing is the same instance, sent to the graveyard once */
            aliasedNodeKey := instance.createdAliasNodeKeys[scopedTypeNodeKey(typeIdentityKey(overriddenType))]
            aliasesEvictedName := true == nameEvicted && scopedNameNodeKey(serviceName) == aliasedNodeKey
            if evictedValue, evicted := instance.createdTypeInstances[overriddenType]; true == evicted && (false == aliasesEvictedName || false == sameServiceValue(evictedByName, evictedValue)) {
                instance.evictCreatedLocked(aliasedNodeKey, evictedValue)
            }

            instance.createdTypeInstances[overriddenType] = value
            instance.recordCreationOrderLocked(scopedTypeNodeKey(typeIdentityKey(overriddenType)))
            instance.createdAliasNodeKeys[scopedTypeNodeKey(typeIdentityKey(overriddenType))] = scopedNameNodeKey(serviceName)
        }
    }

    if true == options.ClosedWithScope {
        delete(instance.leftOpenNodeKeys, scopedNameNodeKey(serviceName))
    }

    return nil
}

/* evictCreatedLocked sends a created value an override replaced to the graveyard, unless its registration left it open */
func (instance *scope) evictCreatedLocked(nameNodeKey string, evictedValue any) {
    if _, leftOpen := instance.leftOpenNodeKeys[nameNodeKey]; true == leftOpen {
        return
    }

    instance.evictedCreatedInstances = append(instance.evictedCreatedInstances, evictedValue)
}

/* dropTypeFilingOfNameLocked removes the type filing a name's earlier override left, its created alias included; the value itself is still closed through the name's own filing or the graveyard */
func (instance *scope) dropTypeFilingOfNameLocked(filedType reflect.Type, serviceName string) {
    delete(instance.typeInstances, filedType)

    typeNodeKey := scopedTypeNodeKey(typeIdentityKey(filedType))
    if scopedNameNodeKey(serviceName) == instance.createdAliasNodeKeys[typeNodeKey] {
        delete(instance.createdTypeInstances, filedType)
        delete(instance.createdAliasNodeKeys, typeNodeKey)
    }
}

func (instance *scope) MustOverrideProtectedInstance(serviceName string, value any, options containercontract.OverrideOptions) {
    overrideInstanceErr := instance.OverrideProtectedInstance(serviceName, value, options)
    if nil != overrideInstanceErr {
        exception.Panic(
            exception.NewError(
                "failed to override protected service instance",
                map[string]any{
                    "serviceName": serviceName,
                },
                overrideInstanceErr,
            ),
        )
    }
}

/* Closed reports whether Close has ended the request this scope stood for, so a lazy handle stops serving its memoized value. It is on the concrete scope, asked through a type assertion. */
func (instance *scope) Closed() bool {
    return nil == instance.container.Load()
}

/* CloseWithContext closes only the services the scope built, an override installed ClosedWithScope among them, bounded by the earlier of the caller's context and ScopeTeardownTimeout. */
func (instance *scope) CloseWithContext(closeContext context.Context) error {
    if true == exception.IsNil(closeContext) {
        return exception.NewError("the close context is nil", exceptioncontract.Context{"door": "Scope.CloseWithContext"}, nil)
    }

    if true == instance.teardownTimeout.Unlimited {
        return instance.closeWithin(closeContext)
    }

    boundedContext, cancel := context.WithTimeout(closeContext, instance.teardownTimeout.Value)
    defer cancel()

    closeErr := instance.closeWithin(boundedContext)
    if nil == closeErr || nil == boundedContext.Err() || nil != closeContext.Err() {
        return closeErr
    }

    return exception.NewError(
        "the scope's close ended at its configured bound",
        exceptioncontract.Context{"door": "Scope.CloseWithContext", "bound": ScopeTeardownTimeoutRule().Name},
        closeErr,
    )
}

func (instance *scope) closeWithin(closeContext context.Context) error {
    /* the dependency graph is guarded by the container mutex, so the snapshot takes the container lock first; an edge a racing creation misses degrades to creation order */
    dependencyGraph := map[string]map[string]struct{}(nil)

    /* a scope its container already left behind cuts with the rule's default */
    closeFailureStackBytes := bound.Resolved[int]{Value: CloseFailureStackBytesRule().Default}

    releaseContainer := func() {}

    containerInstance := instance.container.Load()
    if nil != containerInstance {
        closeFailureStackBytes = containerInstance.closeFailureStackBytes
        releaseContainer = containerInstance.lockForHeldValues()
        dependencyGraph = make(map[string]map[string]struct{}, len(instance.dependencyGraph))
        for dependentKey, dependencySet := range instance.dependencyGraph {
            copiedDependencies := make(map[string]struct{}, len(dependencySet))
            for dependencyKey := range dependencySet {
                copiedDependencies[dependencyKey] = struct{}{}
            }

            dependencyGraph[dependentKey] = copiedDependencies
        }
    }

    /* the container stays locked until the scope is marked closed, so no value is filed between its answer and the close */
    instance.mutex.Lock()

    /* a later close waits for the first to finish, bounded by its own context, so a caller never reads the scope closed while its services still are closing */
    if nil != instance.closeFinishedChannel {
        closeFinishedChannel := instance.closeFinishedChannel
        closingGoroutine := instance.closingGoroutine
        instance.mutex.Unlock()
        releaseContainer()

        /* a finished close answers its result before the context is read and before the re-entrance check, so a spent context or the goroutine that ran the first close reads that close's answer */
        select {
        case <-closeFinishedChannel:
            return instance.closeErr

        default:
        }

        /* a close reached from a service this scope's teardown is closing, through its teardown context or on the teardown's goroutine, would wait on itself */
        if true == isScopeTeardownContext(closeContext, instance) || (0 != closingGoroutine && closingGoroutine == currentGoroutineIdentifier()) {
            return nil
        }

        select {
        case <-closeFinishedChannel:
            return instance.closeErr

        case <-closeContext.Done():
            return exception.NewError("the scope's close ended while an earlier close was still running", exceptioncontract.Context{"door": "Scope.CloseWithContext"}, closeContext.Err())
        }
    }

    closeFinishedChannel := make(chan struct{})
    instance.closeFinishedChannel = closeFinishedChannel
    instance.closingGoroutine = currentGoroutineIdentifier()

    /* a teardown that panicked or called runtime.Goexit still releases its waiters, and a later close reports it instead of answering nil */
    teardownReturned := false
    defer func() {
        if false == teardownReturned {
            instance.closeErr = exception.NewError("the scope's teardown ended without returning, through a panic or runtime.Goexit", exceptioncontract.Context{"door": "Scope.CloseWithContext"}, nil)
        }

        close(closeFinishedChannel)
    }()

    createdInstances := instance.createdInstances
    createdTypeInstances := instance.createdTypeInstances
    createdAliasNodeKeys := instance.createdAliasNodeKeys
    evictedCreatedInstances := instance.evictedCreatedInstances
    heldElsewhereInstances := instance.heldElsewhereInstances
    handedOverInstances := instance.handedOverInstances
    leftOpenNodeKeys := instance.leftOpenNodeKeys
    if nil != containerInstance {
        heldElsewhereInstances = append(heldElsewhereInstances, instance.createdHeldByContainerLocked(containerInstance)...)
    }
    creationOrderByNodeKey := instance.creationOrderByNodeKey

    instance.filingAtClose = instance.filingLocked()
    instance.instances = nil
    instance.typeInstances = nil
    instance.createdInstances = nil
    instance.createdTypeInstances = nil
    instance.createdAliasNodeKeys = nil
    instance.evictedCreatedInstances = nil
    instance.heldElsewhereInstances = nil
    instance.handedOverInstances = nil
    instance.leftOpenNodeKeys = nil
    instance.creationOrderByNodeKey = nil
    /* a closed scope is still reachable from a singleton's retained resolver, so the providers it registered, and what they capture, go with the close */
    instance.ownProviders = nil
    instance.ownTypeRegistrationNamesByType = nil
    instance.ownReplacesContainerService = nil
    instance.ownCollectionPriorityByName = nil
    instance.ownLeftOpenByName = nil
    instance.container.Store(nil)
    instance.doneOnce.Do(func() {
        close(instance.doneChannel)
    })

    /* the locks are released before anything is closed, with the scope already marked closed, so a Close reaching back reads a closed scope */
    instance.mutex.Unlock()
    releaseContainer()

    /* written before the deferred close of closeFinishedChannel, so a later close reads the first one's answer */
    instance.closeErr = closeCreatedScopeInstances(context.WithValue(closeContext, scopeTeardownContextKey{scope: instance}, true), createdInstances, createdTypeInstances, createdAliasNodeKeys, dependencyGraph, evictedCreatedInstances, heldElsewhereInstances, handedOverInstances, leftOpenNodeKeys, creationOrderByNodeKey, closeFailureStackBytes)
    teardownReturned = true

    if nil != containerInstance {
        containerInstance.mutex.RLock()
        instance.releaseFilingAtCloseLocked()
        containerInstance.mutex.RUnlock()
    }

    return instance.closeErr
}

/* createdHeldByContainerLocked answers the created values the container holds by now, a type filing's among its name's: a provider that captured a shared value may have answered it before the container filed it. Both mutexes are held, the container's through lockForHeldValues. */
func (instance *scope) createdHeldByContainerLocked(containerInstance *container) []any {
    held := []any(nil)
    collect := func(value any) {
        if true == containerInstance.holdsValueLocked(value) {
            held = append(held, value)
        }
    }

    for _, createdValue := range instance.createdInstances {
        collect(createdValue)
    }
    for _, evictedValue := range instance.evictedCreatedInstances {
        collect(evictedValue)
    }

    return held
}

/* releaseFilingAtCloseLocked lets go of what a closed scope filed once no creation is in flight, asked at the close's end and as each creation settles; a creation that starts later reads nothing of it. The container mutex is held. */
func (instance *scope) releaseFilingAtCloseLocked() {
    if nil != instance.container.Load() || 0 < len(instance.creatingByName) {
        return
    }

    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    instance.filingAtClose = scopeFiling{}
}

/* scopeTeardownContextKey marks the context a scope's teardown hands its services, so a close of that scope reached through it answers at once */
type scopeTeardownContextKey struct {
    scope *scope
}

func isScopeTeardownContext(closeContext context.Context, instance *scope) bool {
    marked, _ := closeContext.Value(scopeTeardownContextKey{scope: instance}).(bool)

    return true == marked
}

/* currentGoroutineIdentifier reads the running goroutine's number from the head of its stack trace, "goroutine N [", 0 when it cannot be read */
func currentGoroutineIdentifier() uint64 {
    buffer := make([]byte, 64)
    buffer = buffer[:runtime.Stack(buffer, false)]

    fields := strings.Fields(string(buffer))
    if 2 > len(fields) || "goroutine" != fields[0] {
        return 0
    }

    identifier, parseErr := strconv.ParseUint(fields[1], 10, 64)
    if nil != parseErr {
        return 0
    }

    return identifier
}

/* a failing or panicking close is recorded and the loop carries on; the evicted instances close after the ordered walk */
func closeCreatedScopeInstances(
    closeContext context.Context,
    createdInstances map[string]any,
    createdTypeInstances map[reflect.Type]any,
    createdAliasNodeKeys map[string]string,
    dependencyGraph map[string]map[string]struct{},
    evictedCreatedInstances []any,
    heldElsewhereInstances []any,
    handedOverInstances []any,
    leftOpenNodeKeys map[string]struct{},
    creationOrderByNodeKey map[string]int,
    closeFailureStackBytes bound.Resolved[int],
) error {
    nodeKeys := make([]string, 0, len(createdInstances)+len(createdTypeInstances))
    valueOfNodeKey := make(map[string]any, len(createdInstances)+len(createdTypeInstances))

    for serviceName, value := range createdInstances {
        nodeKey := scopedNameNodeKey(serviceName)
        nodeKeys = append(nodeKeys, nodeKey)
        valueOfNodeKey[nodeKey] = value
    }

    for targetType, value := range createdTypeInstances {
        nodeKey := scopedTypeNodeKey(typeIdentityKey(targetType))
        nodeKeys = append(nodeKeys, nodeKey)
        valueOfNodeKey[nodeKey] = value
    }

    /* the type alias collapses onto its name node only while both still hold the same filing */
    representativeOf := make(map[string]string, len(nodeKeys))
    for _, nodeKey := range nodeKeys {
        representativeOf[nodeKey] = nodeKey
    }

    for typeNodeKey, nameNodeKey := range createdAliasNodeKeys {
        typeValue, typeExists := valueOfNodeKey[typeNodeKey]
        nameValue, nameExists := valueOfNodeKey[nameNodeKey]
        if false == typeExists || false == nameExists {
            continue
        }

        if false == sameServiceValue(typeValue, nameValue) {
            continue
        }

        representativeOf[typeNodeKey] = nameNodeKey
    }

    canonicalNodeKeys := make([]string, 0, len(nodeKeys))
    for _, nodeKey := range nodeKeys {
        if nodeKey == representativeOf[nodeKey] {
            canonicalNodeKeys = append(canonicalNodeKeys, nodeKey)
        }
    }

    canonicalEdges := make(map[string]map[string]struct{}, len(canonicalNodeKeys))
    for dependentKey, dependencySet := range dependencyGraph {
        canonicalDependent, dependentExists := representativeOf[dependentKey]
        if false == dependentExists {
            continue
        }

        for dependencyKey := range dependencySet {
            canonicalDependency, dependencyExists := representativeOf[dependencyKey]
            if false == dependencyExists {
                continue
            }

            addDependencyEdge(canonicalEdges, canonicalDependent, canonicalDependency)
        }
    }

    /* an alias group is as old as its oldest member */
    canonicalCreationOrder := make(map[string]int, len(canonicalNodeKeys))

    for nodeKey, canonicalKey := range representativeOf {
        nodeOrder, stamped := creationOrderByNodeKey[nodeKey]
        if false == stamped {
            continue
        }

        existingOrder, hasExisting := canonicalCreationOrder[canonicalKey]
        if false == hasExisting || nodeOrder < existingOrder {
            canonicalCreationOrder[canonicalKey] = nodeOrder
        }
    }

    /* a scope closes serially; the waves the shared drain computes are dropped */
    closeOrder, _, cycleNodeKeys := teardownCloseOrder(canonicalNodeKeys, canonicalEdges, canonicalCreationOrder)

    heldElsewhere := newHeldValueIndex(len(heldElsewhereInstances))
    for _, heldElsewhereValue := range heldElsewhereInstances {
        heldElsewhere.add(heldElsewhereValue)
    }

    handedOver := newHeldValueIndex(len(handedOverInstances))
    for _, handedOverValue := range handedOverInstances {
        handedOver.add(handedOverValue)
    }

    closedPointers := make(map[pointerIdentity]struct{})
    closedValues := make(map[any]struct{})
    failures := make(map[string]string)
    failureDetails := make(map[string]exceptioncontract.Context)

    if 0 < len(cycleNodeKeys) {
        failures["scope.dependencyCycle"] = "dependency cycle detected: " + strings.Join(cycleNodeKeys, ", ")
    }

    closeCandidateValue := func(nodeKey string, value any) {
        if _, leftOpen := leftOpenNodeKeys[nodeKey]; true == leftOpen {
            return
        }

        if true == heldElsewhere.holds(value) && false == handedOver.holds(value) {
            return
        }

        pointerKey, hasPointer := pointerKeyOf(value)
        if true == hasPointer && true == isZeroSizePointerIdentity(pointerKey) {
            hasPointer = false
        }

        comparableValue := false == hasPointer && false == isZeroSizeValue(value) && true == isComparableValue(value)

        if true == hasPointer {
            if _, alreadyClosed := closedPointers[pointerKey]; true == alreadyClosed {
                return
            }

            closedPointers[pointerKey] = struct{}{}
        } else if true == comparableValue {
            if _, alreadyClosed := closedValues[value]; true == alreadyClosed {
                return
            }

            closedValues[value] = struct{}{}
        }

        contextCloseable, carriesTheDoor := closeDoorOf(value)
        if false == carriesTheDoor {
            return
        }

        closeErr := closeServiceValueWithin(closeContext, contextCloseable, bound.Resolved[int]{Unlimited: true})
        if nil != closeErr {
            failureLine := errorText(closeErr)
            failures[nodeKey] = failureLine
            recordCloseFailureDetails(failureDetails, nodeKey, closeErr, failureLine, closeFailureStackBytes)
        }
    }

    for _, nodeKey := range closeOrder {
        closeCandidateValue(nodeKey, valueOfNodeKey[nodeKey])
    }

    /* keyed by position, since the evicted instances carry no node key */
    for evictedIndex, evictedValue := range evictedCreatedInstances {
        closeCandidateValue(fmt.Sprintf("scope.evictedInstance[%d]", evictedIndex), evictedValue)
    }

    if 0 == len(failures) {
        return nil
    }

    return exception.NewError(
        "failed to close scope services",
        withCloseFailureDetails(
            exceptioncontract.Context{
                "failures": failures,
            },
            failureDetails,
        ),
        nil,
    )
}

/* sameServiceValue reports whether two filings hold one instance: pointer identity, then equality for comparable values; otherwise the caller relies on the alias link. */
func sameServiceValue(leftValue any, rightValue any) bool {
    leftPointer, leftHasPointer := pointerKeyOf(leftValue)
    rightPointer, rightHasPointer := pointerKeyOf(rightValue)

    if leftHasPointer != rightHasPointer {
        return false
    }

    if true == leftHasPointer {
        return leftPointer == rightPointer
    }

    if true == isComparableValue(leftValue) && true == isComparableValue(rightValue) {
        return leftValue == rightValue
    }

    return true
}

/* TypesImplementing lists the container's type registrations and the scope's own, merged; a closed scope enumerates nothing. */
func (instance *scope) TypesImplementing(interfaceType reflect.Type) []reflect.Type {
    containerInstance := instance.container.Load()
    if nil == containerInstance {
        return []reflect.Type{}
    }

    if nil == interfaceType || reflect.Interface != interfaceType.Kind() {
        return []reflect.Type{}
    }

    matches := containerInstance.TypesImplementing(interfaceType)

    seen := make(map[reflect.Type]struct{}, len(matches))
    for _, matchedType := range matches {
        seen[matchedType] = struct{}{}
    }

    for _, registeredType := range instance.scopedRegisteredTypes() {
        if false == registeredType.Implements(interfaceType) {
            continue
        }

        if _, alreadyMatched := seen[registeredType]; true == alreadyMatched {
            continue
        }

        seen[registeredType] = struct{}{}
        matches = append(matches, registeredType)
    }

    sort.Slice(matches, func(first int, second int) bool {
        return lessByTypeIdentity(matches[first], matches[second])
    })

    return matches
}

/* ReferencesImplementing lists every registration a collection on this scope may reach, sorted as every collection is. */
func (instance *scope) ReferencesImplementing(interfaceType reflect.Type) []containercontract.ServiceReference {
    containerInstance := instance.container.Load()
    if nil == containerInstance {
        return []containercontract.ServiceReference{}
    }

    if nil == interfaceType || reflect.Interface != interfaceType.Kind() {
        return []containercontract.ServiceReference{}
    }

    references := instance.scopedPrioritizedReferences(interfaceType)

    /* every name the scope registers, not only those implementing the interface: the scope answers such a name with its own registration */
    scopedServiceNames := make(map[string]struct{}, len(instance.plan.providers))
    for serviceName := range instance.plan.providers {
        scopedServiceNames[serviceName] = struct{}{}
    }

    instance.mutex.RLock()
    for serviceName := range instance.ownProviders {
        scopedServiceNames[serviceName] = struct{}{}
    }
    instance.mutex.RUnlock()

    containerInstance.mutex.RLock()
    for registeredType, registeredServiceNames := range containerInstance.typeRegistrationNamesByType {
        if false == registeredType.Implements(interfaceType) {
            continue
        }

        for _, serviceName := range registeredServiceNames {
            if _, shadowed := scopedServiceNames[serviceName]; true == shadowed {
                continue
            }

            references = append(references, prioritizedReference{
                reference: containercontract.ServiceReference{
                    ServiceName: serviceName,
                    ServiceType: registeredType,
                },
                priority: containerInstance.collectionPriorityByName[serviceName],
            })
        }
    }
    containerInstance.mutex.RUnlock()

    return sortServiceReferences(references)
}

/* its own before the plan's */
func (instance *scope) scopedRegisteredTypes() []reflect.Type {
    registeredTypes := make([]reflect.Type, 0)

    instance.mutex.RLock()
    for registeredType := range instance.ownTypeRegistrationNamesByType {
        registeredTypes = append(registeredTypes, registeredType)
    }
    instance.mutex.RUnlock()

    for registeredType := range instance.plan.typeRegistrationNamesByType {
        registeredTypes = append(registeredTypes, registeredType)
    }

    return registeredTypes
}

func (instance *scope) scopedPrioritizedReferences(interfaceType reflect.Type) []prioritizedReference {
    references := make([]prioritizedReference, 0)

    appendReferences := func(registeredType reflect.Type, registeredServiceNames []string, priorityOf func(serviceName string) int) {
        if false == registeredType.Implements(interfaceType) {
            return
        }

        for _, serviceName := range registeredServiceNames {
            references = append(references, prioritizedReference{
                reference: containercontract.ServiceReference{
                    ServiceName: serviceName,
                    ServiceType: registeredType,
                },
                priority: priorityOf(serviceName),
            })
        }
    }

    instance.mutex.RLock()
    for registeredType, registeredServiceNames := range instance.ownTypeRegistrationNamesByType {
        appendReferences(registeredType, registeredServiceNames, func(serviceName string) int {
            return instance.ownCollectionPriorityByName[serviceName]
        })
    }

    ownServiceNames := make(map[string]struct{}, len(instance.ownProviders))
    for serviceName := range instance.ownProviders {
        ownServiceNames[serviceName] = struct{}{}
    }
    instance.mutex.RUnlock()

    for registeredType, registeredServiceNames := range instance.plan.typeRegistrationNamesByType {
        plannedServiceNames := make([]string, 0, len(registeredServiceNames))
        for _, serviceName := range registeredServiceNames {
            if _, shadowed := ownServiceNames[serviceName]; true == shadowed {
                continue
            }

            plannedServiceNames = append(plannedServiceNames, serviceName)
        }

        appendReferences(registeredType, plannedServiceNames, func(serviceName string) int {
            return instance.plan.collectionPriorityByName[serviceName]
        })
    }

    return references
}

func (instance *scope) closedScopeCause() error {
    return instance.closedCause()
}

func (instance *scope) isScopeClosed() bool {
    return nil == instance.container.Load()
}

func (instance *scope) holdsClosedWithScopeOverride(serviceName string) bool {
    instance.mutex.RLock()
    defer instance.mutex.RUnlock()

    overrideValue, overridden := instance.instances[serviceName]
    createdValue, created := instance.createdInstances[serviceName]

    return true == overridden && true == created && true == sameServiceValue(overrideValue, createdValue)
}

/* closedWithScopeOverrideNameOfType names the one override answering the type when the scope closes it, so a resolution by type records the edge a resolution by name does */
func (instance *scope) closedWithScopeOverrideNameOfType(canonicalType reflect.Type, answered any) (string, bool) {
    instance.mutex.RLock()
    defer instance.mutex.RUnlock()

    overrideNames := instance.overrideNamesByCanonicalType[canonicalType]
    if 1 != len(overrideNames) {
        return "", false
    }

    overrideValue, overridden := instance.instances[overrideNames[0]]
    createdValue, created := instance.createdInstances[overrideNames[0]]
    if false == overridden || false == created || false == sameServiceValue(overrideValue, createdValue) || false == sameServiceValue(overrideValue, answered) {
        return "", false
    }

    return overrideNames[0], true
}

/* the scope mutex is held */
func (instance *scope) filingLocked() scopeFiling {
    return scopeFiling{
        installed:     instance.instances,
        created:       instance.createdInstances,
        createdByType: instance.createdTypeInstances,
        evicted:       instance.evictedCreatedInstances,
    }
}

/* holdsValue answers whether the scope files the value, or filed it when it closed */
func (instance *scope) holdsValue(value any) bool {
    instance.mutex.RLock()
    defer instance.mutex.RUnlock()

    return true == instance.filingLocked().holds(value) || true == instance.filingAtClose.holds(value)
}

/* ownedElsewhereLocked answers whether the value is the container's or an installer's to close, no filing the scope closes holding it already; the scope mutex is held */
func (instance *scope) ownedElsewhereLocked(value any, heldByContainer bool) bool {
    if false == heldByContainer && (0 == len(instance.instances) || false == scopeFiling{installed: instance.instances}.holds(value)) {
        return false
    }

    return false == scopeFiling{created: instance.createdInstances, createdByType: instance.createdTypeInstances, evicted: instance.evictedCreatedInstances}.holds(value)
}

func (instance *scope) lookupInstanceByName(serviceName string) (any, bool, error) {
    if "" == serviceName {
        return nil, false, exception.NewError(
            "service name is empty in get",
            nil,
            nil,
        )
    }

    instance.mutex.RLock()
    defer instance.mutex.RUnlock()

    if nil == instance.container.Load() {
        return nil, false, exception.NewError(
            "scope is closed",
            nil,
            instance.closedCause(),
        )
    }

    value, exists := instance.instances[serviceName]
    if true == exists {
        return value, true, nil
    }

    value, exists = instance.createdInstances[serviceName]

    return value, exists, nil
}

func (instance *scope) lookupInstanceByType(canonicalType reflect.Type) (any, bool, error) {
    if nil == canonicalType {
        return nil, false, exception.NewError(
            "service type is required in get by type",
            nil,
            nil,
        )
    }

    instance.mutex.RLock()
    defer instance.mutex.RUnlock()

    if nil == instance.container.Load() {
        return nil, false, exception.NewError(
            "scope is closed",
            nil,
            instance.closedCause(),
        )
    }

    if overrideNames := instance.overrideNamesByCanonicalType[canonicalType]; 1 < len(overrideNames) {
        conflicts := slices.Clone(overrideNames)
        sort.Strings(conflicts)

        return nil, false, exception.NewError(
            "scoped service type has multiple overrides",
            exceptioncontract.Context{
                "type":      canonicalType.String(),
                "conflicts": conflicts,
            },
            ErrServiceTypeAmbiguous,
        )
    }

    value, exists := instance.typeInstances[canonicalType]
    if true == exists {
        return value, true, nil
    }

    value, exists = instance.createdTypeInstances[canonicalType]

    return value, exists, nil
}

/* an override installed while the provider ran wins, and the beaten value is handed back to be closed; a value the container or an installer holds is left to its holder */
func (instance *scope) storeCreatedInstance(
    serviceName string,
    canonicalType reflect.Type,
    value any,
    heldByContainer bool,
    leftOpenByScope bool,
) (any, bool, error) {
    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    if nil == instance.container.Load() {
        canonicalTypeName := ""
        if nil != canonicalType {
            canonicalTypeName = canonicalType.String()
        }

        return nil, false, exception.NewError(
            "scope is closed",
            map[string]any{
                "serviceName": serviceName,
                "serviceType": canonicalTypeName,
            },
            instance.closedCause(),
        )
    }

    if "" != serviceName {
        if existingValue, exists := instance.instances[serviceName]; true == exists {
            return existingValue, true, nil
        }

        if true == instance.ownedElsewhereLocked(value, heldByContainer) {
            instance.heldElsewhereInstances = append(instance.heldElsewhereInstances, value)
        }

        if true == leftOpenByScope {
            if nil == instance.leftOpenNodeKeys {
                instance.leftOpenNodeKeys = make(map[string]struct{})
            }
            instance.leftOpenNodeKeys[scopedNameNodeKey(serviceName)] = struct{}{}
        }

        instance.createdInstances[serviceName] = value
        instance.recordCreationOrderLocked(scopedNameNodeKey(serviceName))

        if nil != canonicalType {
            instance.createdTypeInstances[canonicalType] = value
            instance.recordCreationOrderLocked(scopedTypeNodeKey(typeIdentityKey(canonicalType)))
            instance.createdAliasNodeKeys[scopedTypeNodeKey(typeIdentityKey(canonicalType))] = scopedNameNodeKey(serviceName)
        }

        return value, false, nil
    }

    if nil != canonicalType {
        if existingValue, exists := instance.typeInstances[canonicalType]; true == exists {
            return existingValue, true, nil
        }

        if true == instance.ownedElsewhereLocked(value, heldByContainer) {
            instance.heldElsewhereInstances = append(instance.heldElsewhereInstances, value)
        }

        instance.createdTypeInstances[canonicalType] = value
        instance.recordCreationOrderLocked(scopedTypeNodeKey(typeIdentityKey(canonicalType)))
    }

    return value, false, nil
}

var (
    _ containercontract.Scope           = (*scope)(nil)
    _ containercontract.ScopedRegistrar = (*scope)(nil)
    _ containercontract.TypeLister      = (*scope)(nil)
    _ closedScopeChecker                = (*scope)(nil)
)
