package container

import (
    "fmt"
    "reflect"
    "slices"
    "strings"
    "sync"
    "sync/atomic"

    containercontract "github.com/precision-soft/melody/v2/container/contract"
    "github.com/precision-soft/melody/v2/exception"
    exceptioncontract "github.com/precision-soft/melody/v2/exception/contract"
    "github.com/precision-soft/melody/v2/internal"
)

func newScope(containerInstance *container, plan *scopePlan) containercontract.Scope {
    if nil == plan {
        plan = newEmptyScopePlan()
    }

    scopeInstance := &scope{
        plan:                 plan,
        instances:            make(map[string]any),
        typeInstances:        make(map[reflect.Type]any),
        createdInstances:     make(map[string]any),
        createdTypeInstances: make(map[reflect.Type]any),
        createdAliasNodeKeys: make(map[string]string),

        ownProviders:                   make(map[string]providerAny),
        ownTypeProviders:               make(map[reflect.Type]providerAny),
        ownTypeRegistrationNamesByType: make(map[reflect.Type][]string),
        ownReplacesContainerService:    make(map[string]bool),

        creatingByName:      make(map[string]*creationState),
        creatingByType:      make(map[string]*creationState),
        dependencyGraph:     make(map[string]map[string]struct{}),
        weakDependencyEdges: make(map[string]map[string]struct{}),

        creationOrderByNodeKey: make(map[string]int),
    }
    scopeInstance.container.Store(containerInstance)

    return scopeInstance
}

type scope struct {
    mutex     sync.RWMutex
    container atomic.Pointer[container]
    /* the immutable plan this scope was created against, shared by reference with every other scope of the same generation and never written to. Holding a reference rather than a copy is what keeps creating a scope O(1) whatever the size of the plan. */
    plan          *scopePlan
    instances     map[string]any
    typeInstances map[reflect.Type]any
    /* the services built through this scope are kept apart from the overrides installed into it: an override belongs to whoever installed it and outlives the scope, while a service created from one holds that request's substitutes and must not survive it. Keeping them in their own maps is what lets the scope be emptied of the second kind without touching the first. */
    createdInstances     map[string]any
    createdTypeInstances map[reflect.Type]any
    /* one created instance filed under its name and its type is two teardown nodes for one value. The link from the type node to the name node is written at the dual filing, the only place that knows the two are one, and the teardown collapses along it before ordering, so an edge recorded against either constrains both. */
    createdAliasNodeKeys map[string]string
    /* a created instance evicted by a ClosedWithScope override left the maps the teardown reads, but it is still the scope's to close; it waits here and the teardown closes it after the ordered walk, under the same identity marks that keep any still-filed alias of it from being closed twice. */
    evictedCreatedInstances []any
    /* heldElsewhereInstances are the created instances the container or an installer held when they were filed: a provider that answered one hands the scope nothing to close */
    heldElsewhereInstances []any
    /* filingAtClose is what the scope filed when it closed, kept while a creation is in flight, whose provider may answer one of those values */
    filingAtClose scopeFiling
    /* registrations made on this scope itself, layered over the plan. They are the rare case: the declared plan is where a scoped service normally comes from. */
    ownProviders                   map[string]providerAny
    ownTypeProviders               map[reflect.Type]providerAny
    ownTypeRegistrationNamesByType map[reflect.Type][]string
    ownReplacesContainerService    map[string]bool
    /* creatingByName, creatingByType and dependencyGraph are guarded by the CONTAINER mutex, not by this scope's. The creation guard that reads and writes them runs with the container lock held and releases it only around the provider call, so that is the only lock they are ever touched under. Close() must therefore never nil them: it holds the scope lock alone, and emptying a map a guard is writing to would be a data race with no lock in common. They die with the scope instead. */
    creatingByName  map[string]*creationState
    creatingByType  map[string]*creationState
    dependencyGraph map[string]map[string]struct{}
    /* the scoped edges a retained resolver wrote after its provider returned, guarded like dependencyGraph */
    weakDependencyEdges map[string]map[string]struct{}
    /* the order in which this scope's teardown nodes came into being, the tie-break the container's teardown uses for the same reason: the two share one walk, and two rules for it would be two chances to order a teardown differently. Written under the scope mutex on the same lines the created maps are written. */
    creationOrderByNodeKey map[string]int
    creationOrderCounter   int
}

/* recordCreationOrderLocked stamps a teardown node the first time it comes into being; the scope mutex is held by every caller */
func (instance *scope) recordCreationOrderLocked(nodeKey string) {
    if _, stamped := instance.creationOrderByNodeKey[nodeKey]; true == stamped {
        return
    }

    instance.creationOrderCounter = instance.creationOrderCounter + 1
    instance.creationOrderByNodeKey[nodeKey] = instance.creationOrderCounter
}

func (instance *scope) Get(serviceName string) (any, error) {
    if "" == serviceName {
        return nil, exception.NewError(
            "service name is empty in get",
            nil,
            nil,
        )
    }

    containerInstance := instance.container.Load()
    if nil == containerInstance {
        /* a closed scope answers an error rather than a panic: a handler-spawned goroutine that outlives the request has no recover around it. The Must* wrappers keep panicking. */
        return nil, exception.NewError(
            "scope is closed",
            nil,
            nil,
        )
    }

    resolver := newScopeResolverContext(containerInstance, instance)

    return resolver.Get(serviceName)
}

func (instance *scope) MustGet(serviceName string) any {
    value, getErr := instance.Get(serviceName)
    if nil != getErr {
        exception.Panic(
            exception.NewError(
                "failed to get service from scope",
                map[string]any{
                    "serviceName": serviceName,
                },
                getErr,
            ),
        )
    }

    return value
}

func (instance *scope) GetByType(targetType reflect.Type) (any, error) {
    if nil == targetType {
        return nil, exception.NewError(
            "service type is required in get by type",
            nil,
            nil,
        )
    }

    containerInstance := instance.container.Load()
    if nil == containerInstance {
        /* mirror Get: closed scope yields an error, not a panic; MustGetByType keeps the panic */
        return nil, exception.NewError(
            "scope is closed",
            nil,
            nil,
        )
    }

    resolver := newScopeResolverContext(containerInstance, instance)

    return resolver.GetByType(targetType)
}

func (instance *scope) MustGetByType(targetType reflect.Type) any {
    value, getByTypeErr := instance.GetByType(targetType)
    if nil != getByTypeErr {
        /* a nil targetType yields a clean error rather than a panic from reflect.Type.String(), matching resolverContext.MustGetByType. */
        targetTypeString := ""
        if nil != targetType {
            targetTypeString = targetType.String()
        }

        exception.Panic(
            exception.NewError(
                "failed to get service from scope by type",
                map[string]any{
                    "targetType": targetTypeString,
                },
                getByTypeErr,
            ),
        )
    }

    return value
}

func (instance *scope) Has(serviceName string) bool {
    if "" == serviceName {
        return false
    }

    containerInstance := instance.container.Load()
    if nil == containerInstance {
        return false
    }

    /* the scope's own answer is read and the lock released before the container is asked, because the container asks the scope back the other way round: a created service is stored into the scope while the container lock is held, so holding the scope lock across a container call is the one ordering that can deadlock */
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

    /* a scoped registration answers before it is built: Has reports what the scope can produce, not what it happens to hold already. The plan is immutable and shared, so it needs no lock. */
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

    /* every lookup is canonical, the key both overrides and registrations are filed under: an override is stored under canonicalServiceType of its value's type, and GetByType canonicalises before it looks. */
    canonicalType := canonicalServiceType(targetType)
    if nil == canonicalType {
        return false
    }

    /* the same ordering as Has: the scope answers first and lets its lock go before the container is asked, since the container reaches into the scope while holding its own lock */
    instance.mutex.RLock()
    _, exists := instance.typeInstances[canonicalType]
    if false == exists {
        _, exists = instance.createdTypeInstances[canonicalType]
    }
    if false == exists {
        _, exists = instance.ownTypeRegistrationNamesByType[canonicalType]
    }
    if false == exists {
        _, exists = instance.ownTypeProviders[canonicalType]
    }
    instance.mutex.RUnlock()

    if true == exists {
        return true
    }

    if _, planned := instance.plan.typeRegistrationNamesByType[canonicalType]; true == planned {
        return true
    }

    if _, planned := instance.plan.typeProviders[canonicalType]; true == planned {
        return true
    }

    return containerInstance.HasType(canonicalType)
}

func (instance *scope) OverrideInstance(serviceName string, value any) error {
    return instance.OverrideInstanceWithOptions(serviceName, value)
}

func (instance *scope) OverrideInstanceWithOptions(
    serviceName string,
    value any,
    options ...containercontract.OverrideOption,
) error {
    if "" == serviceName {
        return exception.NewError(
            "service name is empty in override instance",
            nil,
            nil,
        )
    }

    if true == strings.HasPrefix(serviceName, "service.") {
        return exception.NewError(
            "service is protected and cannot be overridden",
            map[string]any{
                "serviceName": serviceName,
            },
            nil,
        )
    }

    return instance.OverrideProtectedInstanceWithOptions(serviceName, value, options...)
}

func (instance *scope) MustOverrideInstanceWithOptions(
    serviceName string,
    value any,
    options ...containercontract.OverrideOption,
) {
    overrideInstanceErr := instance.OverrideInstanceWithOptions(serviceName, value, options...)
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

func (instance *scope) MustOverrideProtectedInstanceWithOptions(
    serviceName string,
    value any,
    options ...containercontract.OverrideOption,
) {
    overrideInstanceErr := instance.OverrideProtectedInstanceWithOptions(serviceName, value, options...)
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

func (instance *scope) MustOverrideInstance(serviceName string, value any) {
    overrideInstanceErr := instance.OverrideInstance(serviceName, value)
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

func (instance *scope) OverrideProtectedInstance(serviceName string, value any) error {
    return instance.OverrideProtectedInstanceWithOptions(serviceName, value)
}

func (instance *scope) OverrideProtectedInstanceWithOptions(
    serviceName string,
    value any,
    options ...containercontract.OverrideOption,
) error {
    overrideOption := applyOverrideOptions(options)

    if "" == serviceName {
        return exception.NewError(
            "service name is empty in override instance",
            nil,
            nil,
        )
    }

    if nil == value {
        return exception.NewError(
            "value is nil in override instance",
            map[string]any{
                "serviceName": serviceName,
            },
            nil,
        )
    }

    if true == internal.IsNilInterface(value) {
        return exception.NewError(
            "value is nil in override instance",
            map[string]any{
                "serviceName": serviceName,
            },
            nil,
        )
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

    /* the container's registered types are read before the scope lock is taken, because container-then-scope is the only order the two locks are ever taken in; a registration racing this override may miss the propagation, the same window the teardown's graph snapshot accepts. The plan is immutable and needs no lock. */
    containerInstance := instance.container.Load()
    if nil == containerInstance {
        return exception.NewError(
            "scope is closed",
            nil,
            nil,
        )
    }

    propagatedTypes := containerInstance.registeredTypesForServiceName(serviceName)

    /* whether the override value's own canonical type is FREE — registered by no service anywhere — decides if the override is exposed under it: exposing it under a type another service registered would answer that service's GetByType with this value. The container and the plan are read here, before the scope lock, in the container-then-scope order; the scope's own registrations are read under the lock below. */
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
        /* mirror Get: closed scope yields an error, not a panic; MustOverrideProtectedInstance keeps the panic */
        return exception.NewError(
            "scope is closed",
            nil,
            nil,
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

    /* the override propagates to every type this name is registered under, as the container's sibling does, so the name and the type answer the same value; a value a registered type cannot hold is refused before anything is written. */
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

    /* an override declared as closed with the scope is filed into the created maps as well, which is the whole of the mechanism: the teardown already walks exactly those, so nothing about closing has to learn about overrides. A created instance the filing evicts is moved to the graveyard the teardown also walks — it left the created maps, but it is the scope's to close, not the overrider's. */
    if true == overrideOption.ClosedWithScope {
        if evictedValue, evicted := instance.createdInstances[serviceName]; true == evicted {
            instance.evictedCreatedInstances = append(instance.evictedCreatedInstances, evictedValue)
        }

        instance.createdInstances[serviceName] = value
        instance.recordCreationOrderLocked(scopedNameNodeKey(serviceName))

        /* the installer hands the scope the close an alias had left elsewhere */
        installed := scopeFiling{evicted: []any{value}}
        instance.heldElsewhereInstances = slices.DeleteFunc(instance.heldElsewhereInstances, installed.holds)
    }

    /* the override is exposed under the value's own canonical type only when that type is FREE, so a caller can resolve the override by the concrete type it installed without poisoning a type another service owns — the container-level sibling makes the same choice. A canonical type this name is registered under is already in propagatedTypes and is reached below regardless. */
    overriddenTypes := make([]reflect.Type, 0, 1+len(propagatedTypes))
    seenTypes := map[reflect.Type]struct{}{}

    if false == canonicalTypeClaimed {
        overriddenTypes = append(overriddenTypes, canonicalType)
        seenTypes[canonicalType] = struct{}{}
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

        if true == overrideOption.ClosedWithScope {
            if evictedValue, evicted := instance.createdTypeInstances[overriddenType]; true == evicted {
                instance.evictedCreatedInstances = append(instance.evictedCreatedInstances, evictedValue)
            }

            instance.createdTypeInstances[overriddenType] = value
            instance.recordCreationOrderLocked(scopedTypeNodeKey(typeIdentityKey(overriddenType)))
            instance.createdAliasNodeKeys[scopedTypeNodeKey(typeIdentityKey(overriddenType))] = scopedNameNodeKey(serviceName)
        }
    }

    return nil
}

func (instance *scope) MustOverrideProtectedInstance(serviceName string, value any) {
    overrideInstanceErr := instance.OverrideProtectedInstance(serviceName, value)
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

/* Closed reports whether Close has ended the request this scope stood for. It lives on the concrete scope, not the contract, so a caller asks through an interface assertion and reads a value that cannot answer as open; the lazy handle reads it to stop serving a dead request's state. */
func (instance *scope) Closed() bool {
    return nil == instance.container.Load()
}

/* Container answers the container this scope layers over, nil once the scope is closed. A process-lifetime service replays deferred work through it, reached with the ContainerCarrier assertion. */
func (instance *scope) Container() containercontract.Container {
    containerInstance := instance.container.Load()
    if nil == containerInstance {
        return nil
    }

    return containerInstance
}

/* Close ends the request the scope stands for and closes only the services the scope built. An override belongs to whoever installed it, unless it was installed ClosedWithScope, and a singleton reached through the scope to the root container, so closing either here would tear down what the next request needs. */
func (instance *scope) Close() error {
    /* the dependency graph lives on the scope but is guarded by the CONTAINER mutex, because the resolver writes it with that lock held and never takes the scope's for it. The snapshot is therefore taken container first, scope second — the one order the two locks are ever taken in. A creation racing this Close either has its edge in the snapshot or does not, and a missing edge degrades to the creation order, latest first; that is the same window the created instances themselves already have. */
    dependencyGraph := map[string]map[string]struct{}(nil)
    weakDependencyEdges := map[string]map[string]struct{}(nil)

    containerInstance := instance.container.Load()
    if nil != containerInstance {
        containerInstance.mutex.RLock()
        dependencyGraph = make(map[string]map[string]struct{}, len(instance.dependencyGraph))
        for dependentKey, dependencySet := range instance.dependencyGraph {
            copiedDependencies := make(map[string]struct{}, len(dependencySet))
            for dependencyKey := range dependencySet {
                copiedDependencies[dependencyKey] = struct{}{}
            }

            dependencyGraph[dependentKey] = copiedDependencies
        }

        weakDependencyEdges = make(map[string]map[string]struct{}, len(instance.weakDependencyEdges))
        for dependentKey, dependencySet := range instance.weakDependencyEdges {
            for dependencyKey := range dependencySet {
                addDependencyEdge(weakDependencyEdges, dependentKey, dependencyKey)
            }
        }
        containerInstance.mutex.RUnlock()
    }

    instance.mutex.Lock()

    createdInstances := instance.createdInstances
    createdTypeInstances := instance.createdTypeInstances
    createdAliasNodeKeys := instance.createdAliasNodeKeys
    evictedCreatedInstances := instance.evictedCreatedInstances
    heldElsewhereInstances := instance.heldElsewhereInstances
    creationOrderByNodeKey := instance.creationOrderByNodeKey

    /* a repeated close finds the maps already emptied */
    if nil != instance.container.Load() {
        instance.filingAtClose = instance.filingLocked()
    }
    instance.instances = nil
    instance.typeInstances = nil
    instance.createdInstances = nil
    instance.createdTypeInstances = nil
    instance.createdAliasNodeKeys = nil
    instance.evictedCreatedInstances = nil
    instance.heldElsewhereInstances = nil
    instance.creationOrderByNodeKey = nil
    instance.container.Store(nil)

    /* the lock is released before anything is closed, and the scope is already marked closed above: a Close() that reaches back into the scope then reads a closed scope instead of deadlocking on a mutex its own caller holds, which is the ordering the container's own teardown uses */
    instance.mutex.Unlock()

    closeErr := closeCreatedScopeInstances(createdInstances, createdTypeInstances, createdAliasNodeKeys, dependencyGraph, weakDependencyEdges, evictedCreatedInstances, heldElsewhereInstances, creationOrderByNodeKey)

    if nil != containerInstance {
        containerInstance.mutex.RLock()
        instance.releaseFilingAtCloseLocked()
        containerInstance.mutex.RUnlock()
    }

    return closeErr
}

/* releaseFilingAtCloseLocked lets go of what a closed scope filed once no creation is in flight, asked at the close's end and as each creation settles; the container mutex is held */
func (instance *scope) releaseFilingAtCloseLocked() {
    if nil != instance.container.Load() || 0 < len(instance.creatingByName) || 0 < len(instance.creatingByType) {
        return
    }

    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    instance.filingAtClose = scopeFiling{}
}

/* the scope mutex is held */
func (instance *scope) filingLocked() scopeFiling {
    return scopeFiling{
        installed:       instance.instances,
        installedByType: instance.typeInstances,
        created:         instance.createdInstances,
        createdByType:   instance.createdTypeInstances,
        evicted:         instance.evictedCreatedInstances,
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
    installed := scopeFiling{installed: instance.instances, installedByType: instance.typeInstances}
    if false == heldByContainer && false == installed.holds(value) {
        return false
    }

    closedByScope := scopeFiling{created: instance.createdInstances, createdByType: instance.createdTypeInstances, evicted: instance.evictedCreatedInstances}

    return false == closedByScope.holds(value)
}

/* closeCreatedScopeInstances closes each service the scope built, once: an instance filed under its name and its type collapses onto the name node first, edges merged, and the pointer and value marks catch the rest. The order is the scope's dependency graph, dependents first, then creation order, latest first, the container's own rule; a failing or panicking Close is recorded and the loop carries on, and the evicted instances close after the ordered walk. */
func closeCreatedScopeInstances(
    createdInstances map[string]any,
    createdTypeInstances map[reflect.Type]any,
    createdAliasNodeKeys map[string]string,
    dependencyGraph map[string]map[string]struct{},
    weakDependencyEdges map[string]map[string]struct{},
    evictedCreatedInstances []any,
    heldElsewhereInstances []any,
    creationOrderByNodeKey map[string]int,
) error {
    type closer interface {
        Close() error
    }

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

    /* the type alias collapses onto its name node only while BOTH still hold the same filing: an eviction may have replaced one of the two, and collapsing across it would close the survivor under the wrong node and skip the evicted value's alias mark */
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
    weakCanonicalEdges := make(map[string]map[string]struct{})
    strongCanonicalEdges := make(map[string]map[string]struct{}, len(canonicalNodeKeys))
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

            if true == hasDependencyEdge(weakDependencyEdges, dependentKey, dependencyKey) {
                addDependencyEdge(weakCanonicalEdges, canonicalDependent, canonicalDependency)
            } else {
                addDependencyEdge(strongCanonicalEdges, canonicalDependent, canonicalDependency)
            }
        }
    }

    /* an alias group is as old as its oldest member, the same rule the container's teardown applies to its own */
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

    closeOrder, cycleNodeKeys := teardownCloseOrderYieldingWeakEdges(canonicalNodeKeys, canonicalEdges, weakOnlyEdges(weakCanonicalEdges, strongCanonicalEdges), canonicalCreationOrder)

    heldElsewhere := newHeldValueIndex(len(heldElsewhereInstances))
    for _, heldElsewhereValue := range heldElsewhereInstances {
        heldElsewhere.add(heldElsewhereValue)
    }

    closedPointers := make(map[pointerIdentity]struct{})
    closedValues := make(map[any]struct{})
    failures := make(map[string]string)

    if 0 < len(cycleNodeKeys) {
        failures["scope.dependencyCycle"] = "dependency cycle detected: " + strings.Join(cycleNodeKeys, ", ")
    }

    closeCandidateValue := func(nodeKey string, value any) {
        if true == heldElsewhere.holds(value) {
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

        closeable, isCloseable := value.(closer)
        if false == isCloseable {
            return
        }

        closeErr := closeServiceValue(closeable)
        if nil != closeErr {
            failures[nodeKey] = errorText(closeErr)
        }
    }

    for _, nodeKey := range closeOrder {
        closeCandidateValue(nodeKey, valueOfNodeKey[nodeKey])
    }

    /* the evicted instances carry no node key, so the failure map is keyed by position and each failed close keeps its own record. */
    for evictedIndex, evictedValue := range evictedCreatedInstances {
        closeCandidateValue(fmt.Sprintf("scope.evictedInstance[%d]", evictedIndex), evictedValue)
    }

    if 0 == len(failures) {
        return nil
    }

    return exception.NewError(
        "failed to close scope services",
        exceptioncontract.Context{
            "failures": failures,
        },
        nil,
    )
}

/* sameServiceValue reports whether the two filings hold one instance, deciding it the way the close marks do: pointer identity first, plain equality for comparable non-pointers, and — for the values neither can judge — the fact that the alias link was written by the dual filing itself, which is what the caller falls back on. */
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
            nil,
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
            nil,
        )
    }

    value, exists := instance.typeInstances[canonicalType]
    if true == exists {
        return value, true, nil
    }

    value, exists = instance.createdTypeInstances[canonicalType]

    return value, exists, nil
}

/* storeCreatedInstance keeps a service built out of this scope's entries in the scope: it holds the request's logger, context or overrides, and the root container would hand it to every later request. It is filed as the root container would file it; an override installed while the provider ran wins and the value it beat is handed back for the guard to close, and a dual filing records its type-to-name alias link. */
func (instance *scope) storeCreatedInstance(
    serviceName string,
    canonicalType reflect.Type,
    value any,
    heldByContainer bool,
) (any, bool, error) {
    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    if nil == instance.container.Load() {
        return nil, false, exception.NewError(
            "scope is closed",
            map[string]any{
                "serviceName": serviceName,
            },
            nil,
        )
    }

    if "" != serviceName {
        if existingValue, exists := instance.instances[serviceName]; true == exists {
            return existingValue, true, nil
        }

        if true == instance.ownedElsewhereLocked(value, heldByContainer) {
            instance.heldElsewhereInstances = append(instance.heldElsewhereInstances, value)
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
    _ containercontract.Scope                      = (*scope)(nil)
    _ containercontract.ScopedRegistrar            = (*scope)(nil)
    _ containercontract.OverrideServiceWithOptions = (*scope)(nil)
    _ containercontract.ContainerCarrier           = (*scope)(nil)
)
