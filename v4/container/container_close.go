package container

import (
    "container/heap"
    "context"
    "fmt"
    "maps"
    "reflect"
    "runtime/debug"
    "slices"
    "sort"
    "strings"
    "sync"
    "time"
    "unicode/utf8"

    "github.com/precision-soft/melody/v4/bound"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
    "github.com/precision-soft/melody/v4/internal"
)

/* recordCreationOrderLocked stamps a teardown node with its creation, the first time only: a re-filed node keeps its position. The container mutex is held. */
func (instance *container) recordCreationOrderLocked(nodeKey string) {
    if _, stamped := instance.creationOrderByNodeKey[nodeKey]; true == stamped {
        return
    }

    instance.creationOrderCounter = instance.creationOrderCounter + 1
    instance.creationOrderByNodeKey[nodeKey] = instance.creationOrderCounter
}

/* IsClosed reports whether a Close already began tearing the container down; a repeated Close returns the first teardown's memoized error. */
func (instance *container) IsClosed() bool {
    instance.mutex.RLock()
    defer instance.mutex.RUnlock()

    return instance.isClosed
}

/* VerifyDeclaredTeardownDependencies refuses the first declared teardown dependency that names no container service. */
func (instance *container) VerifyDeclaredTeardownDependencies() error {
    instance.mutex.RLock()
    defer instance.mutex.RUnlock()

    if true == instance.isClosed {
        return exception.NewError("container is closed", exceptioncontract.Context{"door": "VerifyDeclaredTeardownDependencies"}, ErrContainerClosed)
    }

    if false == instance.teardownInWaves {
        return nil
    }

    return instance.refuseUnregisteredDeclaredTeardownEdgesLocked()
}

/* recordDeclaredTeardownEdgeLocked keeps a note of a declared ordering and writes the name form into the graph a resolution writes into. The type form is expanded per plan instead, since what a type stands for can still change. */
func (instance *container) recordDeclaredTeardownEdgeLocked(declaredEdge declaredTeardownEdge) {
    if true == strings.HasPrefix(declaredEdge.dependencyNodeKey, containerNameNodeKeyPrefix) {
        instance.registerDependencyLocked(containerNameNodeKey(declaredEdge.dependentServiceName), declaredEdge.dependencyNodeKey)
    }

    instance.declaredTeardownEdges = append(instance.declaredTeardownEdges, declaredEdge)
}

func (instance *container) expandedDeclaredTypeEdgesLocked() [][2]string {
    expanded := make([][2]string, 0)

    for _, declaredEdge := range instance.declaredTeardownEdges {
        if false == strings.HasPrefix(declaredEdge.dependencyNodeKey, containerTypeNodeKeyPrefix) {
            continue
        }

        registeredType, known := instance.registeredTypeOfDeclaredEdgeLocked(declaredEdge)
        if false == known {
            continue
        }

        /* a declaration names one service, so it expands only where the type names one */
        registeredServiceNames := instance.typeRegistrationNamesByType[registeredType]
        if 1 != len(registeredServiceNames) {
            continue
        }

        expanded = append(
            expanded,
            [2]string{
                containerNameNodeKey(declaredEdge.dependentServiceName),
                containerNameNodeKey(registeredServiceNames[0]),
            },
        )
    }

    return expanded
}

/* teardownNodeWasRegisteredLocked answers whether anything was ever registered under this node key, which differs from whether it was built. A scoped registration does not count. */
func (instance *container) teardownNodeWasRegisteredLocked(nodeKey string) bool {
    if true == strings.HasPrefix(nodeKey, containerNameNodeKeyPrefix) {
        serviceName := strings.TrimPrefix(nodeKey, containerNameNodeKeyPrefix)

        if _, registered := instance.providers[serviceName]; true == registered {
            return true
        }

        if _, built := instance.instances[serviceName]; true == built {
            return true
        }

        return false
    }

    /* a type is answered through the identity index, where every registered type is filed */
    registeredType, known := instance.typeIdentityKeyToType[strings.TrimPrefix(nodeKey, containerTypeNodeKeyPrefix)]
    if false == known {
        return false
    }

    return instance.typeWasRegisteredLocked(registeredType)
}

func (instance *container) typeWasRegisteredLocked(registeredType reflect.Type) bool {
    if _, provided := instance.typeProviders[registeredType]; true == provided {
        return true
    }

    if _, built := instance.typeInstances[registeredType]; true == built {
        return true
    }

    _, named := instance.typeRegistrationNamesByType[registeredType]

    return named
}

/* the key is one per type; this is the belt under it */
func (instance *container) registeredTypeOfDeclaredEdgeLocked(declaredEdge declaredTeardownEdge) (reflect.Type, bool) {
    registeredType, known := instance.typeIdentityKeyToType[strings.TrimPrefix(declaredEdge.dependencyNodeKey, containerTypeNodeKeyPrefix)]
    if false == known || registeredType != declaredEdge.dependencyType {
        return nil, false
    }

    return registeredType, true
}

/* declaredEdgeWasRegisteredLocked is teardownNodeWasRegisteredLocked for a declaration: a type edge counts only the type it declares. */
func (instance *container) declaredEdgeWasRegisteredLocked(declaredEdge declaredTeardownEdge) bool {
    if false == strings.HasPrefix(declaredEdge.dependencyNodeKey, containerTypeNodeKeyPrefix) {
        return instance.teardownNodeWasRegisteredLocked(declaredEdge.dependencyNodeKey)
    }

    registeredType, known := instance.registeredTypeOfDeclaredEdgeLocked(declaredEdge)

    return true == known && true == instance.typeWasRegisteredLocked(registeredType)
}

/* declaredEdgeIsScopedLocked is teardownNodeIsScopedLocked for a declaration: a type edge counts only the type it declares. */
func (instance *container) declaredEdgeIsScopedLocked(declaredEdge declaredTeardownEdge) bool {
    if false == strings.HasPrefix(declaredEdge.dependencyNodeKey, containerTypeNodeKeyPrefix) {
        return instance.teardownNodeIsScopedLocked(declaredEdge.dependencyNodeKey)
    }

    registeredType, known := instance.registeredTypeOfDeclaredEdgeLocked(declaredEdge)

    return true == known && 0 < len(instance.scopedTypeRegistrationNamesByType[registeredType])
}

/* teardownNodeIsScopedLocked answers whether a node key names a scoped registration, under either its name or its type. */
func (instance *container) teardownNodeIsScopedLocked(nodeKey string) bool {
    if true == strings.HasPrefix(nodeKey, containerNameNodeKeyPrefix) {
        _, scoped := instance.scopedProviders[strings.TrimPrefix(nodeKey, containerNameNodeKeyPrefix)]

        return scoped
    }

    registeredType, known := instance.typeIdentityKeyToType[strings.TrimPrefix(nodeKey, containerTypeNodeKeyPrefix)]
    if false == known {
        return false
    }

    return 0 < len(instance.scopedTypeRegistrationNamesByType[registeredType])
}

/* a dropped edge would put two services in one wave */
func (instance *container) refuseUnregisteredDeclaredTeardownEdgesLocked() error {
    for _, declaredEdge := range instance.declaredTeardownEdges {
        /* an optional edge may name nothing, and still never a scoped service nor a type several services stand for */
        if true == declaredEdge.optional {
            if refusalErr := instance.refuseDeclaredTeardownEdgeAtDoorLocked(declaredEdge); nil != refusalErr {
                return refusalErr
            }

            continue
        }

        if refusalErr := instance.refuseDeclaredTeardownEdgeLocked(declaredEdge); nil != refusalErr {
            return refusalErr
        }
    }

    return nil
}

/* refuseDeclaredTeardownEdgeLocked is the rule every strict declared edge satisfies under the waves once the wiring is done: it names one node registered in this container. A scoped name is refused on its own cause. */
func (instance *container) refuseDeclaredTeardownEdgeLocked(declaredEdge declaredTeardownEdge) error {
    if ambiguityErr := instance.refuseAmbiguousDeclaredTypeEdgeLocked(declaredEdge); nil != ambiguityErr {
        return ambiguityErr
    }

    if true == instance.declaredEdgeWasRegisteredLocked(declaredEdge) {
        return nil
    }

    if true == instance.declaredEdgeIsScopedLocked(declaredEdge) {
        return exception.NewError(
            "a declared teardown dependency names a scoped service, which is built and closed by each scope and has no node in the container's teardown graph, and the teardown's waves admit no ordering that cannot be written",
            exceptioncontract.Context{
                "serviceName": declaredEdge.dependentServiceName,
                "dependency":  declaredEdge.dependencySpelling,
            },
            ErrTeardownDependencyIsScoped,
        )
    }

    return exception.NewError(
        "a declared teardown dependency names a service that was never registered, and the teardown's waves admit no ordering that is not there",
        exceptioncontract.Context{
            "serviceName":       declaredEdge.dependentServiceName,
            "dependency":        declaredEdge.dependencySpelling,
            "dependencyNodeKey": declaredEdge.dependencyNodeKey,
        },
        ErrTeardownDependencyWasNeverRegistered,
    )
}

/* a name nothing registered yet may still be registered, so it waits for the teardown */
func (instance *container) refuseDeclaredTeardownEdgeAtDoorLocked(declaredEdge declaredTeardownEdge) error {
    if ambiguityErr := instance.refuseAmbiguousDeclaredTypeEdgeLocked(declaredEdge); nil != ambiguityErr {
        return ambiguityErr
    }

    if true == instance.declaredEdgeWasRegisteredLocked(declaredEdge) || false == instance.declaredEdgeIsScopedLocked(declaredEdge) {
        return nil
    }

    return instance.refuseDeclaredTeardownEdgeLocked(declaredEdge)
}

/* refuseAmbiguousDeclaredTypeEdgeLocked refuses under the waves a declaration keyed by a type several services are registered under, since it names no one service. */
func (instance *container) refuseAmbiguousDeclaredTypeEdgeLocked(declaredEdge declaredTeardownEdge) error {
    if false == strings.HasPrefix(declaredEdge.dependencyNodeKey, containerTypeNodeKeyPrefix) {
        return nil
    }

    registeredType, known := instance.registeredTypeOfDeclaredEdgeLocked(declaredEdge)
    if false == known {
        return nil
    }

    registeredServiceNames := instance.typeRegistrationNamesByType[registeredType]
    if 2 > len(registeredServiceNames) {
        return nil
    }

    return exception.NewError(
        "a declared teardown dependency names a type more than one service is registered under, so it does not name one service to be ordered against, and the teardown's waves admit no ordering that is not one ordering",
        exceptioncontract.Context{
            "serviceName": declaredEdge.dependentServiceName,
            "dependency":  declaredEdge.dependencySpelling,
            "registered":  slices.Clone(registeredServiceNames),
        },
        ErrTeardownDependencyTypeIsAmbiguous,
    )
}

/* readsContainer tells a terminal LazyService built over the container that it answers ErrContainerClosed. */
func (instance *container) readsContainer() bool {
    return true
}

/* resolutionsRefused answers whether the container has stopped answering resolutions, which is later than IsClosed turning true. */
func (instance *container) resolutionsRefused() bool {
    instance.mutex.RLock()
    defer instance.mutex.RUnlock()

    return instance.teardownFinished
}

/* TeardownFinished reports whether the teardown ended, one that panicked included, which is later than IsClosed turning true: a service closing meanwhile still works */
func (instance *container) TeardownFinished() bool {
    instance.closeStateMutex.Lock()
    defer instance.closeStateMutex.Unlock()

    if nil == instance.closeFinishedChannel {
        return false
    }

    select {
    case <-instance.closeFinishedChannel:
        return true

    default:
        return false
    }
}

/* CloseWithContext tears the container down exactly once, under the caller's deadline; see .documentation/package/CONTAINER.md. */
func (instance *container) CloseWithContext(closeContext context.Context) error {
    /* refused before the close is claimed, so a nil context never consumes the teardown */
    if true == exception.IsNil(closeContext) {
        return exception.NewError("the close context is nil", exceptioncontract.Context{"door": "container.CloseWithContext"}, nil)
    }

    instance.closeStateMutex.Lock()

    /* a later close waits for the first to finish, bounded by its own context, as the scope's does */
    if nil != instance.closeFinishedChannel {
        closeFinishedChannel := instance.closeFinishedChannel
        _, onClosingGoroutine := instance.closingGoroutines[currentGoroutineIdentifier()]
        instance.closeStateMutex.Unlock()

        /* a finished close answers its result before the context is read and before the re-entrance check, so a spent context or the goroutine that ran the first close reads that close's answer */
        select {
        case <-closeFinishedChannel:
            return instance.closeErr

        default:
        }

        /* a close reached from a service the teardown is closing, through its teardown context or on a goroutine of the teardown, would wait on itself */
        if true == isContainerTeardownContext(closeContext, instance) || true == onClosingGoroutine {
            return nil
        }

        select {
        case <-closeFinishedChannel:
            return instance.closeErr

        case <-closeContext.Done():
            return exception.NewError("the container's close ended while an earlier close was still running", exceptioncontract.Context{"door": "container.CloseWithContext"}, closeContext.Err())
        }
    }

    closeFinishedChannel := make(chan struct{})
    instance.closeFinishedChannel = closeFinishedChannel
    instance.closingGoroutines = make(map[uint64]struct{})
    instance.closeStateMutex.Unlock()

    defer instance.markClosingGoroutine()()

    /* a teardown that panicked or called runtime.Goexit still releases its waiters, and a later close reports it instead of answering nil */
    teardownReturned := false
    defer func() {
        if false == teardownReturned {
            instance.closeErr = exception.NewError("the container's teardown ended without returning, through a panic or runtime.Goexit", exceptioncontract.Context{"door": "container.CloseWithContext"}, nil)

            /* the teardown may have died holding the lock, so the records are released only when it is free */
            if true == instance.mutex.TryLock() {
                instance.releaseHeldRecordsLocked()
                instance.mutex.Unlock()
            }
        }

        close(closeFinishedChannel)
    }()

    /* a warning about a collaborator filed late is written before any service, its logger included, closes */
    instance.awaitLateCollaboratorDeliveries(closeContext)

    instance.closeErr = instance.closeInternal(context.WithValue(closeContext, containerTeardownContextKey{container: instance}, true))
    teardownReturned = true

    return instance.closeErr
}

/* markClosingGoroutine records the calling goroutine as one running the teardown and answers what forgets it; an identifier the runtime did not answer is not recorded */
func (instance *container) markClosingGoroutine() func() {
    goroutineIdentifier := currentGoroutineIdentifier()
    if 0 == goroutineIdentifier {
        return func() {}
    }

    instance.closeStateMutex.Lock()
    defer instance.closeStateMutex.Unlock()

    instance.closingGoroutines[goroutineIdentifier] = struct{}{}

    return func() {
        instance.closeStateMutex.Lock()
        defer instance.closeStateMutex.Unlock()

        delete(instance.closingGoroutines, goroutineIdentifier)
    }
}

/* containerTeardownContextKey marks the context the container's teardown hands its services, so a close of the container reached through it answers at once */
type containerTeardownContextKey struct {
    container *container
}

func isContainerTeardownContext(closeContext context.Context, instance *container) bool {
    marked, _ := closeContext.Value(containerTeardownContextKey{container: instance}).(bool)

    return true == marked
}

/* teardownPlan is what the teardown will do, computed without doing it: the order, the wave of each service, the rings, the value behind every node and the groups a wave closes one after the other. */
type teardownPlan struct {
    closeOrder       []string
    closeWaveIndexOf map[string]int
    cycleNodeKeys    []string
    cycleWaveIndexes map[int]struct{}
    valueOfNodeKey   map[string]any
    canonicalEdges   map[string]map[string]struct{}
    unorderedGroupOf map[string]int
    aliasesOf        map[string][]string
}

/* the first name that takes the value, so a declared closer does not hang on how the names sort */
func (instance *container) closerOfNodeGroupLocked(nodeKey string, aliases []string, value any) *declaredCloser {
    if closer := instance.closerByNodeKey[nodeKey]; nil != closer && true == closer.takes(value) {
        return closer
    }

    /* a type node's closer is the last registration of that type to declare one, possibly another name's, so only the names are asked */
    for _, alias := range aliases {
        if true == strings.HasPrefix(alias, containerTypeNodeKeyPrefix) {
            continue
        }

        if closer := instance.closerByNodeKey[alias]; nil != closer && true == closer.takes(value) {
            return closer
        }
    }

    return nil
}

/* teardownPlanLocked computes the plan from what the container holds, for the teardown and for the read-only view alike. It writes nothing, so it can run under the read lock. */
func (instance *container) teardownPlanLocked() teardownPlan {
    typeStringToType := make(map[string]reflect.Type, len(instance.typeInstances))

    createdNodeKeys := make(
        []string,
        0,
        len(instance.instances)+len(instance.typeInstances),
    )

    for serviceName := range instance.instances {
        createdNodeKeys = append(createdNodeKeys, containerNameNodeKey(serviceName))
    }

    for targetType := range instance.typeInstances {
        typeKey := typeIdentityKey(targetType)
        typeStringToType[typeKey] = targetType
        createdNodeKeys = append(createdNodeKeys, containerTypeNodeKeyPrefix+typeKey)
    }

    slices.SortFunc(createdNodeKeys, func(left string, right string) int {
        return strings.Compare(right, left)
    })

    resolveNodeValue := func(nodeKey string) (any, bool) {
        if true == strings.HasPrefix(nodeKey, containerNameNodeKeyPrefix) {
            serviceName := strings.TrimPrefix(nodeKey, containerNameNodeKeyPrefix)
            instanceValue, exists := instance.instances[serviceName]
            return instanceValue, exists
        }

        if true == strings.HasPrefix(nodeKey, containerTypeNodeKeyPrefix) {
            typeKey := strings.TrimPrefix(nodeKey, containerTypeNodeKeyPrefix)
            targetType, typeExists := typeStringToType[typeKey]
            if false == typeExists {
                return nil, false
            }

            instanceValue, exists := instance.typeInstances[targetType]
            return instanceValue, exists
        }

        return nil, false
    }

    /* one instance filed under several keys closes once */
    valueOfNodeKey := make(map[string]any, len(createdNodeKeys))
    representativeOf := make(map[string]string, len(createdNodeKeys))
    pointerRepresentative := make(map[pointerIdentity]string, len(createdNodeKeys))
    pointerGroupMembers := make(map[pointerIdentity][]string, len(createdNodeKeys))
    valueRepresentative := make(map[any]string, len(createdNodeKeys))
    canonicalNodeKeys := make([]string, 0, len(createdNodeKeys))

    nodesAreRelated := func(leftNodeKey string, rightNodeKey string) bool {
        if dependencies, exists := instance.dependencyGraph[leftNodeKey]; true == exists {
            if _, related := dependencies[rightNodeKey]; true == related {
                return true
            }
        }

        if dependencies, exists := instance.dependencyGraph[rightNodeKey]; true == exists {
            if _, related := dependencies[leftNodeKey]; true == related {
                return true
            }
        }

        return false
    }

    /* zero-size allocations share one address, so only an alias the dependency graph records collapses */
    zeroSizeAliasRepresentative := func(nodeKey string, pointerKey pointerIdentity) (string, bool) {
        for _, memberNodeKey := range pointerGroupMembers[pointerKey] {
            if true == nodesAreRelated(nodeKey, memberNodeKey) {
                return representativeOf[memberNodeKey], true
            }
        }

        return "", false
    }

    /* equal values are one shared instance only where one of their names closes them: two names holding one string would otherwise make a ring of the services between them */
    closedValues := make(map[any]struct{})

    collectClosedValue := func(value any, closer *declaredCloser) {
        if _, hasPointer := pointerKeyOf(value); true == hasPointer || false == isComparableValue(value) {
            return
        }

        if _, hasCloseDoor := closeDoorWithCloser(value, closer); true == hasCloseDoor {
            closedValues[value] = struct{}{}
        }
    }

    for _, nodeKey := range createdNodeKeys {
        if value, exists := resolveNodeValue(nodeKey); true == exists {
            collectClosedValue(value, instance.closerOfNodeGroupLocked(nodeKey, nil, value))
        }
    }

    for replacedIndex, replacedValue := range instance.replacedBuiltInstances {
        collectClosedValue(replacedValue, instance.replacedBuiltClosers[replacedIndex])
    }

    isClosedValue := func(value any) bool {
        if false == isComparableValue(value) {
            return false
        }

        _, closed := closedValues[value]

        return closed
    }

    assignRepresentative := func(nodeKey string, value any) {
        if pointerKey, hasPointer := pointerKeyOf(value); true == hasPointer {
            if existingRepresentative, alreadyGrouped := pointerRepresentative[pointerKey]; true == alreadyGrouped {
                if false == isZeroSizePointerIdentity(pointerKey) {
                    representativeOf[nodeKey] = existingRepresentative
                    pointerGroupMembers[pointerKey] = append(pointerGroupMembers[pointerKey], nodeKey)

                    return
                }

                if aliasRepresentative, aliased := zeroSizeAliasRepresentative(nodeKey, pointerKey); true == aliased {
                    representativeOf[nodeKey] = aliasRepresentative
                    pointerGroupMembers[pointerKey] = append(pointerGroupMembers[pointerKey], nodeKey)

                    return
                }

                representativeOf[nodeKey] = nodeKey
                pointerGroupMembers[pointerKey] = append(pointerGroupMembers[pointerKey], nodeKey)
                canonicalNodeKeys = append(canonicalNodeKeys, nodeKey)

                return
            }

            pointerRepresentative[pointerKey] = nodeKey
            pointerGroupMembers[pointerKey] = append(pointerGroupMembers[pointerKey], nodeKey)
            representativeOf[nodeKey] = nodeKey
            canonicalNodeKeys = append(canonicalNodeKeys, nodeKey)

            return
        }

        if true == isClosedValue(value) {
            if existingRepresentative, alreadyGrouped := valueRepresentative[value]; true == alreadyGrouped {
                representativeOf[nodeKey] = existingRepresentative

                return
            }

            valueRepresentative[value] = nodeKey
            representativeOf[nodeKey] = nodeKey
            canonicalNodeKeys = append(canonicalNodeKeys, nodeKey)

            return
        }

        representativeOf[nodeKey] = nodeKey
        canonicalNodeKeys = append(canonicalNodeKeys, nodeKey)
    }

    /* the type collapses only onto a name holding its instance: under several names it holds the last override, not the first name's value */
    typeAliasRepresentative := func(typeNodeKey string, typeValue any) (string, bool) {
        typeKey := strings.TrimPrefix(typeNodeKey, containerTypeNodeKeyPrefix)
        targetType, typeExists := typeStringToType[typeKey]
        if false == typeExists {
            return "", false
        }

        for _, serviceName := range instance.typeRegistrationNamesByType[targetType] {
            nameNodeKey := containerNameNodeKey(serviceName)
            if existingRepresentative, hasRepresentative := representativeOf[nameNodeKey]; true == hasRepresentative && true == sameServiceValue(valueOfNodeKey[nameNodeKey], typeValue) {
                return existingRepresentative, true
            }
        }

        return "", false
    }

    for _, nodeKey := range createdNodeKeys {
        if false == strings.HasPrefix(nodeKey, containerNameNodeKeyPrefix) {
            continue
        }

        value, exists := resolveNodeValue(nodeKey)
        if false == exists {
            continue
        }

        valueOfNodeKey[nodeKey] = value
        assignRepresentative(nodeKey, value)
    }

    for _, nodeKey := range createdNodeKeys {
        if false == strings.HasPrefix(nodeKey, containerTypeNodeKeyPrefix) {
            continue
        }

        value, exists := resolveNodeValue(nodeKey)
        if false == exists {
            continue
        }

        valueOfNodeKey[nodeKey] = value

        if aliasRepresentative, aliased := typeAliasRepresentative(nodeKey, value); true == aliased {
            representativeOf[nodeKey] = aliasRepresentative

            continue
        }

        assignRepresentative(nodeKey, value)
    }

    /* the graph is translated once into canonical keys, type declarations expanded for this plan; an edge that collapses onto itself is dropped */
    canonicalEdges := make(map[string]map[string]struct{}, len(canonicalNodeKeys))

    addCanonicalEdge := func(dependentKey string, dependencyKey string) {
        canonicalDependent, dependentCreated := representativeOf[dependentKey]
        canonicalDependency, dependencyCreated := representativeOf[dependencyKey]

        if false == dependentCreated || false == dependencyCreated || canonicalDependent == canonicalDependency {
            return
        }

        addDependencyEdge(canonicalEdges, canonicalDependent, canonicalDependency)
    }

    for dependentKey, dependencySet := range instance.dependencyGraph {
        for dependencyKey := range dependencySet {
            addCanonicalEdge(dependentKey, dependencyKey)
        }
    }

    for _, expandedEdge := range instance.expandedDeclaredTypeEdgesLocked() {
        addCanonicalEdge(expandedEdge[0], expandedEdge[1])
    }

    /* the edges inferred from what providers held join the canonical graph after the walk, and the pairs it could not order are grouped so a wave closes each group one service at a time */
    inferredEdges, unorderedPairs := instance.teardownEdgesFromHeldIdentitiesLocked(valueOfNodeKey, representativeOf, canonicalEdges)

    for _, inferredEdge := range inferredEdges {
        addDependencyEdge(canonicalEdges, inferredEdge[0], inferredEdge[1])
    }

    /* an alias group is as old as its oldest member */
    canonicalCreationOrder := make(map[string]int, len(canonicalNodeKeys))

    for nodeKey, canonicalKey := range representativeOf {
        nodeOrder, stamped := instance.creationOrderByNodeKey[nodeKey]
        if false == stamped {
            continue
        }

        existingOrder, hasExisting := canonicalCreationOrder[canonicalKey]
        if false == hasExisting || nodeOrder < existingOrder {
            canonicalCreationOrder[canonicalKey] = nodeOrder
        }
    }

    closeOrder, closeWaveIndexOf, cycleNodeKeys := teardownCloseOrder(canonicalNodeKeys, canonicalEdges, canonicalCreationOrder)

    /* the groups are formed from the pairs whose members landed in one wave only */
    sameWavePairs := make([][2]string, 0, len(unorderedPairs))

    for _, pair := range unorderedPairs {
        if closeWaveIndexOf[pair[0]] == closeWaveIndexOf[pair[1]] {
            sameWavePairs = append(sameWavePairs, pair)
        }
    }

    unorderedGroupOf := unorderedGroupsOf(sameWavePairs)

    /* a ring's wave is closed one service at a time, in the ring's own order */
    cycleWaveIndexes := make(map[int]struct{})
    for _, cycleNodeKey := range cycleNodeKeys {
        cycleWaveIndexes[closeWaveIndexOf[cycleNodeKey]] = struct{}{}
    }

    /* the aliases travel with the plan, so a reader asking by any spelling finds the collapsed node */
    aliasesOf := make(map[string][]string)

    for nodeKey, canonicalNodeKey := range representativeOf {
        if nodeKey != canonicalNodeKey {
            aliasesOf[canonicalNodeKey] = append(aliasesOf[canonicalNodeKey], nodeKey)
        }
    }

    for _, aliases := range aliasesOf {
        sort.Strings(aliases)
    }

    return teardownPlan{
        closeOrder:       closeOrder,
        closeWaveIndexOf: closeWaveIndexOf,
        cycleNodeKeys:    cycleNodeKeys,
        cycleWaveIndexes: cycleWaveIndexes,
        valueOfNodeKey:   valueOfNodeKey,
        canonicalEdges:   canonicalEdges,
        unorderedGroupOf: unorderedGroupOf,
        aliasesOf:        aliasesOf,
    }
}

/* unorderedGroupsOf joins the pairs the walk saw holding each other into connected groups, indexed in the order the pairs arrive. */
func unorderedGroupsOf(unorderedPairs [][2]string) map[string]int {
    if 0 == len(unorderedPairs) {
        return nil
    }

    groupParent := make(map[string]string, 2*len(unorderedPairs))

    var rootOf func(key string) string
    rootOf = func(key string) string {
        parent, known := groupParent[key]
        if false == known || parent == key {
            return key
        }

        root := rootOf(parent)
        groupParent[key] = root

        return root
    }

    for _, pair := range unorderedPairs {
        leftRoot := rootOf(pair[0])
        rightRoot := rootOf(pair[1])

        if leftRoot == rightRoot {
            continue
        }

        if leftRoot < rightRoot {
            groupParent[rightRoot] = leftRoot
        } else {
            groupParent[leftRoot] = rightRoot
        }
    }

    unorderedGroupOf := make(map[string]int, 2*len(unorderedPairs))
    groupIndexOfRoot := make(map[string]int)

    for _, pair := range unorderedPairs {
        for _, key := range pair {
            root := rootOf(key)

            groupIndex, known := groupIndexOfRoot[root]
            if false == known {
                groupIndex = len(groupIndexOfRoot) + 1
                groupIndexOfRoot[root] = groupIndex
            }

            unorderedGroupOf[key] = groupIndex
        }
    }

    return unorderedGroupOf
}

func (instance *container) closeInternal(closeContext context.Context) error {
    type closeCandidate struct {
        nodeKey   string
        value     any
        waveIndex int
        /* closer is the one the registration declared in RegisterOptions.Closer, nil where none */
        closer *declaredCloser
    }

    /* the clock starts before the lock: the plan computed under it spends the same budget */
    teardownStartedAt := time.Now()
    deadline, hasDeadline := closeContext.Deadline()

    instance.mutex.Lock()

    /* released here too if computing the plan panics, so the other doors never wait on the lock */
    locked := true
    defer func() {
        if true == locked {
            instance.mutex.Unlock()
        }
    }()

    /* marked closed under the lock, so the creation guard refuses new creations for the whole teardown */
    instance.isClosed = true
    close(instance.closedChannel)

    /* a declaration naming nothing would put the services it meant to order in one wave, so such a teardown closes one service after the other and reports the declaration */
    declarationErr := error(nil)
    if true == instance.teardownInWaves {
        declarationErr = instance.refuseUnregisteredDeclaredTeardownEdgesLocked()
    }

    plan := instance.teardownPlanLocked()

    closeOrder := plan.closeOrder
    closeWaveIndexOf := plan.closeWaveIndexOf
    remaining := plan.cycleNodeKeys
    valueOfNodeKey := plan.valueOfNodeKey

    dependencyCycleDetected := 0 < len(remaining)

    candidates := make([]closeCandidate, 0, len(closeOrder)+len(instance.replacedBuiltInstances))

    /* an evicted instance a live name still holds closes at that name's place, before what it depends on, through its evicted name's closer */
    replacedCloserOfPointer := make(map[pointerIdentity]*declaredCloser)
    replacedCloserOfValue := make(map[any]*declaredCloser)
    for replacedIndex, replacedValue := range instance.replacedBuiltInstances {
        replacedCloser := instance.replacedBuiltClosers[replacedIndex]
        if nil == replacedCloser || false == replacedCloser.takes(replacedValue) {
            continue
        }

        if pointerKey, hasPointer := pointerKeyOf(replacedValue); true == hasPointer && false == isZeroSizePointerIdentity(pointerKey) {
            replacedCloserOfPointer[pointerKey] = replacedCloser
        } else if false == isZeroSizeValue(replacedValue) && true == isComparableValue(replacedValue) {
            replacedCloserOfValue[replacedValue] = replacedCloser
        }
    }

    for _, nodeKey := range closeOrder {
        value, exists := valueOfNodeKey[nodeKey]
        if false == exists {
            continue
        }

        nodeCloser := instance.closerOfNodeGroupLocked(nodeKey, plan.aliasesOf[nodeKey], value)
        if nil == nodeCloser {
            if pointerKey, hasPointer := pointerKeyOf(value); true == hasPointer && false == isZeroSizePointerIdentity(pointerKey) {
                nodeCloser = replacedCloserOfPointer[pointerKey]
            } else if false == isZeroSizeValue(value) && true == isComparableValue(value) {
                nodeCloser = replacedCloserOfValue[value]
            }
        }

        candidates = append(
            candidates,
            closeCandidate{
                nodeKey:   nodeKey,
                value:     value,
                waveIndex: closeWaveIndexOf[nodeKey],
                closer:    nodeCloser,
            },
        )
    }

    /* the replaced instances carry no edges, so each is a wave of its own past the graph, in eviction order */
    replacedWaveIndex := 0

    for _, waveIndex := range closeWaveIndexOf {
        if waveIndex >= replacedWaveIndex {
            replacedWaveIndex = waveIndex + 1
        }
    }

    /* the instances an override evicted close after the ordered walk; the identity marks keep a shared instance from closing twice */
    for replacedIndex, replacedValue := range instance.replacedBuiltInstances {
        candidates = append(
            candidates,
            closeCandidate{
                /* keyed by position, since the replaced instances carry no node key */
                nodeKey:   fmt.Sprintf("container.replacedInstance[%d]", replacedIndex),
                value:     replacedValue,
                waveIndex: replacedWaveIndex + replacedIndex,
                closer:    instance.replacedBuiltClosers[replacedIndex],
            },
        )
    }

    /* a declared closer replaces the value's own doors, so only that candidate closes it */
    declaredPointers := make(map[pointerIdentity]struct{})
    declaredValues := make(map[any]struct{})
    for _, candidate := range candidates {
        if nil == candidate.closer || false == candidate.closer.takes(candidate.value) {
            continue
        }

        if pointerKey, hasPointer := pointerKeyOf(candidate.value); true == hasPointer && false == isZeroSizePointerIdentity(pointerKey) {
            declaredPointers[pointerKey] = struct{}{}
        } else if false == isZeroSizeValue(candidate.value) && true == isComparableValue(candidate.value) {
            declaredValues[candidate.value] = struct{}{}
        }
    }

    teardownInWaves := true == instance.teardownInWaves && nil == declarationErr

    locked = false
    instance.mutex.Unlock()

    closedPointers := make(map[pointerIdentity]struct{})
    closedValues := make(map[any]struct{})
    failures := make(map[string]string)
    failureDetails := make(map[string]exceptioncontract.Context)

    /* the deadline books: what every close cost, the closes running when the deadline passed and those reached after it */
    closeDurations := make(map[string]time.Duration)
    spentBy := make(map[string]struct{})
    starved := make([]string, 0)

    /* the books are written by every closer, concurrently under the waves; the claim is taken before the close, so a value two candidates carry in one wave closes once */
    var teardownBookMutex sync.Mutex

    claimCandidate := func(candidate closeCandidate) (containercontract.ContextCloser, bool) {
        pointerKey, hasPointer := pointerKeyOf(candidate.value)
        if true == hasPointer && true == isZeroSizePointerIdentity(pointerKey) {
            hasPointer = false
        }

        comparableValue := false == hasPointer && false == isZeroSizeValue(candidate.value) && true == isComparableValue(candidate.value)

        teardownBookMutex.Lock()
        defer teardownBookMutex.Unlock()

        if true == hasPointer {
            if _, alreadyClosed := closedPointers[pointerKey]; true == alreadyClosed {
                return nil, false
            }
        } else if true == comparableValue {
            if _, alreadyClosed := closedValues[candidate.value]; true == alreadyClosed {
                return nil, false
            }
        }

        carriesDeclaredCloser := nil != candidate.closer && true == candidate.closer.takes(candidate.value)
        if false == carriesDeclaredCloser {
            if true == hasPointer {
                if _, declared := declaredPointers[pointerKey]; true == declared {
                    return nil, false
                }
            } else if true == comparableValue {
                if _, declared := declaredValues[candidate.value]; true == declared {
                    return nil, false
                }
            }
        }

        /* the door is asked before the claim is written: a candidate with no door must not spend a claim another candidate could close by */
        door, hasDoor := closeDoorWithCloser(candidate.value, candidate.closer)
        if false == hasDoor {
            return nil, false
        }

        if true == hasPointer {
            closedPointers[pointerKey] = struct{}{}
        } else if true == comparableValue {
            closedValues[candidate.value] = struct{}{}
        }

        return door, true
    }

    closeOneCandidate := func(candidate closeCandidate) {
        contextCloseable, shouldClose := claimCandidate(candidate)
        if false == shouldClose {
            return
        }

        /* a closer that ends its goroutine through runtime.Goexit returns to nobody, so its service is reported here */
        closeReturned := false
        defer func() {
            if true == closeReturned {
                return
            }

            teardownBookMutex.Lock()
            defer teardownBookMutex.Unlock()

            failures[candidate.nodeKey] = "the close ended its goroutine without returning"
        }()

        startedAt := time.Now()
        closeErr := closeServiceValueWithin(closeContext, contextCloseable, bound.Resolved[int]{Unlimited: true})
        finishedAt := time.Now()
        closeReturned = true

        teardownBookMutex.Lock()
        defer teardownBookMutex.Unlock()

        closeDurations[candidate.nodeKey] = finishedAt.Sub(startedAt)

        if true == hasDeadline {
            if false == startedAt.Before(deadline) {
                starved = append(starved, candidate.nodeKey)
            } else if true == finishedAt.After(deadline) {
                spentBy[candidate.nodeKey] = struct{}{}
            }
        }

        if nil != closeErr {
            failureLine := errorText(closeErr)
            failures[candidate.nodeKey] = failureLine
            recordCloseFailureDetails(failureDetails, candidate.nodeKey, closeErr, failureLine, instance.closeFailureStackBytes)
        }
    }

    if false == teardownInWaves {
        for _, candidate := range candidates {
            closeOneCandidate(candidate)
        }
    } else {
        /* a wave's services are closed at once; the waves themselves stay serial. The candidates are grouped by wave, since the drain's pop order interleaves waves */
        candidatesByWave := make(map[int][]closeCandidate, len(candidates))
        highestWaveIndex := 0

        for _, candidate := range candidates {
            candidatesByWave[candidate.waveIndex] = append(candidatesByWave[candidate.waveIndex], candidate)

            if candidate.waveIndex > highestWaveIndex {
                highestWaveIndex = candidate.waveIndex
            }
        }

        for waveIndex := 0; waveIndex <= highestWaveIndex; waveIndex = waveIndex + 1 {
            wave, populated := candidatesByWave[waveIndex]
            if false == populated {
                continue
            }

            /* a ring's members wait on one another, so they close one after the other in the ring's own order */
            if _, ringWave := plan.cycleWaveIndexes[waveIndex]; true == ringWave {
                for _, candidate := range wave {
                    closeOneCandidate(candidate)
                }

                continue
            }

            /* closeOneCandidate contains every panic on its path, so these goroutines need no recover */
            serialGroups := make(map[int][]closeCandidate)
            serialGroupOrder := make([]int, 0)
            runnables := make([]func(), 0, len(wave))

            for _, candidate := range wave {
                groupIndex, linked := plan.unorderedGroupOf[candidate.nodeKey]
                if true == linked {
                    if _, seen := serialGroups[groupIndex]; false == seen {
                        serialGroupOrder = append(serialGroupOrder, groupIndex)
                    }

                    serialGroups[groupIndex] = append(serialGroups[groupIndex], candidate)

                    continue
                }

                waveCandidate := candidate

                runnables = append(runnables, func() {
                    closeOneCandidate(waveCandidate)
                })
            }

            for _, groupIndex := range serialGroupOrder {
                group := serialGroups[groupIndex]

                runnables = append(runnables, func() {
                    for _, waveCandidate := range group {
                        closeOneCandidate(waveCandidate)
                    }
                })
            }

            if 1 == len(runnables) {
                runnables[0]()

                continue
            }

            var waveGroup sync.WaitGroup

            for _, runnable := range runnables {
                waveGroup.Add(1)

                go func(run func()) {
                    defer waveGroup.Done()
                    defer instance.markClosingGoroutine()()

                    run()
                }(runnable)
            }

            waveGroup.Wait()
        }
    }

    deadlineRecord := teardownDeadlineContext(hasDeadline, deadline, teardownStartedAt, time.Now(), closeDurations, spentBy, starved)

    /* the deadline record rides beside the error on both of its shapes */
    withDeadline := func(errorContext exceptioncontract.Context) exceptioncontract.Context {
        if nil != deadlineRecord {
            errorContext["deadline"] = deadlineRecord
        }

        return errorContext
    }

    var resultErr error

    if true == dependencyCycleDetected {
        if 0 == len(failures) {
            resultErr = exception.NewError(
                "container close dependency cycle detected",
                withDeadline(exceptioncontract.Context{
                    "nodes": remaining,
                }),
                nil,
            )
        } else {
            /* the node list stays beside the failures, so a failed teardown still names its cycle */
            failures["container.dependencyCycle"] = "dependency cycle detected: " + strings.Join(remaining, ", ")
        }
    }

    if nil == resultErr && 0 < len(failures) {
        resultErr = exception.NewError(
            "failed to close container services",
            withDeadline(withCloseFailureDetails(exceptioncontract.Context{
                "failures": failures,
            }, failureDetails)),
            nil,
        )
    }

    resultErr = withDeclarationRefusal(resultErr, declarationErr, withDeadline)

    /* from here a resolution is refused, and the records of what each service held are released; the deadline record stays */
    instance.mutex.Lock()
    instance.teardownFinished = true
    instance.releaseHeldRecordsLocked()
    instance.teardownDeadline = cloneDeadlineRecord(deadlineRecord)
    instance.mutex.Unlock()

    return resultErr
}

func withDeclarationRefusal(resultErr error, declarationErr error, withDeadline func(exceptioncontract.Context) exceptioncontract.Context) error {
    if nil == declarationErr {
        return resultErr
    }

    if nil == resultErr {
        declarationRefusal, isMelodyErr := declarationErr.(*exception.Error)
        if false == isMelodyErr {
            return exception.NewError(declarationErr.Error(), withDeadline(exceptioncontract.Context{}), declarationErr)
        }

        return exception.NewError(declarationRefusal.Message(), withDeadline(maps.Clone(declarationRefusal.Context())), declarationRefusal.CauseErr())
    }

    return refusalWithCloseFailure(resultErr, declarationErr)
}

/* teardownDeadlineContext is the record of a teardown that ran past its deadline, nil otherwise. The budget is what was left when the teardown began, floored at zero; every close's duration is kept, rendered as text. */
func teardownDeadlineContext(
    hasDeadline bool,
    deadline time.Time,
    startedAt time.Time,
    finishedAt time.Time,
    closeDurations map[string]time.Duration,
    spentBy map[string]struct{},
    starved []string,
) exceptioncontract.Context {
    if false == hasDeadline || false == finishedAt.After(deadline) || 0 == len(closeDurations) {
        /* a teardown with nothing to close spent nothing, so there is no overrun to record */
        return nil
    }

    budget := deadline.Sub(startedAt)
    if 0 > budget {
        budget = 0
    }

    renderDurations := func(durations map[string]time.Duration) map[string]string {
        rendered := make(map[string]string, len(durations))

        for nodeKey, duration := range durations {
            rendered[nodeKey] = duration.String()
        }

        return rendered
    }

    spentByDurations := make(map[string]time.Duration, len(spentBy))

    for nodeKey := range spentBy {
        spentByDurations[nodeKey] = closeDurations[nodeKey]
    }

    sort.Strings(starved)

    return exceptioncontract.Context{
        "budget":    budget.String(),
        "spent":     finishedAt.Sub(startedAt).String(),
        "spentBy":   renderDurations(spentByDurations),
        "starved":   starved,
        "durations": renderDurations(closeDurations),
    }
}

/* cloneDeadlineRecord copies the record for each of its two readers, the error and TeardownDeadlineOverrun, so one cannot edit the other's. nil stays nil. */
func cloneDeadlineRecord(record exceptioncontract.Context) exceptioncontract.Context {
    if nil == record {
        return nil
    }

    copied := make(exceptioncontract.Context, len(record))
    for key, value := range record {
        switch typed := value.(type) {
        case map[string]string:
            copiedMap := make(map[string]string, len(typed))
            for innerKey, innerValue := range typed {
                copiedMap[innerKey] = innerValue
            }
            copied[key] = copiedMap
        case []string:
            copiedList := make([]string, len(typed))
            copy(copiedList, typed)
            copied[key] = copiedList
        default:
            copied[key] = value
        }
    }

    return copied
}

/* closeDoorOf answers the context-taking door a value carries, the one door the teardown closes a service through, so the container and the scope claim the same values. */
func closeDoorOf(value any) (containercontract.ContextCloser, bool) {
    contextCloseable, carriesTheDoor := value.(containercontract.ContextCloser)

    return contextCloseable, carriesTheDoor
}

/* an override of another type installed under the name closes through its own door */
func closeDoorWithCloser(value any, closer *declaredCloser) (containercontract.ContextCloser, bool) {
    if nil != closer && true == closer.takes(value) {
        return registeredCloser{value: value, closer: closer.close}, true
    }

    return closeDoorOf(value)
}

/* plainCloser is the Close door the teardown does not take: a service carrying it without CloseWithContext is refused, since nothing could bound its close. */
type plainCloser interface {
    Close() error
}

var plainCloserType = reflect.TypeFor[plainCloser]()

var contextCloserType = reflect.TypeFor[containercontract.ContextCloser]()

/* typeCarriesOnlyPlainClose answers whether a concrete type carries Close and not CloseWithContext; an interface type answers false, its value checked where it is built. */
func typeCarriesOnlyPlainClose(serviceType reflect.Type) bool {
    if nil == serviceType || reflect.Interface == serviceType.Kind() {
        return false
    }

    return true == serviceType.Implements(plainCloserType) && false == serviceType.Implements(contextCloserType)
}

/* the container holds such a value unaddressable, so its pointer methods are never reached */
func typeHidesItsCloseDoorBehindThePointer(serviceType reflect.Type) bool {
    if nil == serviceType || reflect.Interface == serviceType.Kind() || reflect.Pointer == serviceType.Kind() {
        return false
    }

    if true == serviceType.Implements(plainCloserType) || true == serviceType.Implements(contextCloserType) {
        return false
    }

    pointerType := reflect.PointerTo(serviceType)

    return true == pointerType.Implements(plainCloserType) || true == pointerType.Implements(contextCloserType)
}

func typeCloseDoorRefused(serviceType reflect.Type) bool {
    return true == typeCarriesOnlyPlainClose(serviceType) || true == typeHidesItsCloseDoorBehindThePointer(serviceType)
}

func valueCarriesOnlyPlainClose(value any) bool {
    if nil == value {
        return false
    }

    _, carriesPlainClose := value.(plainCloser)
    _, carriesContextClose := value.(containercontract.ContextCloser)

    if true == carriesPlainClose && false == carriesContextClose {
        return true
    }

    return false == carriesPlainClose && false == carriesContextClose && true == typeHidesItsCloseDoorBehindThePointer(reflect.TypeOf(value))
}

func newCloseDoorRequiredError(subject string, serviceName string, serviceType reflect.Type) error {
    errorContext := map[string]any{
        "serviceName": serviceName,
        "serviceType": "",
    }
    if nil != serviceType {
        errorContext["serviceType"] = serviceType.String()
    }

    message := subject + " carries Close without CloseWithContext"
    if true == typeHidesItsCloseDoorBehindThePointer(serviceType) {
        message = subject + " carries its close door on the pointer receiver only, so register the pointer type"
        errorContext["pointerType"] = reflect.PointerTo(serviceType).String()
    }

    return exception.NewError(
        message,
        errorContext,
        ErrCloseDoorRequired,
    )
}

/* closeOnlyValueRefused answers whether a value about to be filed or installed carries Close alone with no registration closer taking it. */
func closeOnlyValueRefused(value any, closer *declaredCloser) bool {
    if nil != closer && true == closer.takes(value) {
        return false
    }

    return valueCarriesOnlyPlainClose(value)
}

/* refuseCloseOnlyValue is the refusal of a built value closeOnlyValueRefused answers: its Close is called once, contained, so it does not leak, and the failure of that close travels with the refusal. */
func refuseCloseOnlyValue(serviceName string, value any, stackLimit bound.Resolved[int]) error {
    refusal := newCloseDoorRequiredError("the service's value", serviceName, reflect.TypeOf(value))

    return refusalWithCloseFailure(refusal, containedClose(plainCloseOfRefusedValue(value), stackLimit))
}

/* an addressable copy reaches a pointer-only door, so the refused value does not leak */
func plainCloseOfRefusedValue(value any) func() error {
    if closer, carriesPlainClose := value.(plainCloser); true == carriesPlainClose {
        return closer.Close
    }

    addressableCopy := reflect.New(reflect.TypeOf(value))
    addressableCopy.Elem().Set(reflect.ValueOf(value))

    switch typed := addressableCopy.Interface().(type) {
    case containercontract.ContextCloser:
        return func() error {
            return typed.CloseWithContext(context.Background())
        }
    case plainCloser:
        return typed.Close
    default:
        return func() error {
            return nil
        }
    }
}

/* declaredCloser is a registration's declared Closer with the type it takes, nil where the registration named none */
type declaredCloser struct {
    valueType reflect.Type
    close     func(closeContext context.Context, value any) error
}

func (instance *declaredCloser) takes(value any) bool {
    if nil == instance.valueType {
        return true
    }

    if nil == value {
        return false
    }

    return reflect.TypeOf(value).AssignableTo(instance.valueType)
}

/* registeredCloser carries a value to the closer its registration declared, through the context door the teardown already takes. */
type registeredCloser struct {
    value  any
    closer func(closeContext context.Context, value any) error
}

func (instance registeredCloser) CloseWithContext(closeContext context.Context) error {
    return instance.closer(closeContext, instance.value)
}

/* closeServiceValueWithin closes a service through its context door under the teardown's deadline; the door is called even past the deadline, so the service can still report what it did not release. */
func closeServiceValueWithin(closeContext context.Context, closeable containercontract.ContextCloser, stackLimit bound.Resolved[int]) error {
    return containedClose(
        func() error {
            return closeable.CloseWithContext(closeContext)
        },
        stackLimit,
    )
}

/* containedClose is the one containment for every close: a panicking close is a recorded failure. */
func containedClose(closeFunction func() error, stackLimit bound.Resolved[int]) (closeErr error) {
    defer func() {
        recoveredValue := recover()
        if nil == recoveredValue {
            return
        }

        closeErr = exception.NewError(
            "service close panicked",
            exceptioncontract.Context{
                "recoveredType":  fmt.Sprintf("%T", recoveredValue),
                "recoveredValue": boundedCloseFailureDetail(internal.DescribeRecoveredValue(recoveredValue), stackLimit),
                "panicStack":     boundedCloseFailureDetail(string(debug.Stack()), stackLimit),
            },
            exception.PanicCause(recoveredValue),
        )
    }()

    /* a typed nil is a successful close */
    closeErr = closeFunction()
    if true == exception.IsNil(closeErr) {
        return nil
    }

    return closeErr
}

func boundedCloseFailureDetail(value any, limit bound.Resolved[int]) any {
    text, isText := value.(string)
    if false == isText || true == limit.Unlimited || limit.Value >= len(text) {
        return value
    }

    kept := limit.Value
    for limit.Value-(utf8.UTFMax-1) < kept && false == utf8.RuneStart(text[kept]) {
        kept = kept - 1
    }

    return text[:kept] + fmt.Sprintf("\n\t… cut, %d of %d bytes kept", kept, len(text))
}

func recordCloseFailureDetails(
    failureDetails map[string]exceptioncontract.Context,
    nodeKey string,
    closeErr error,
    failureLine string,
    stackLimit bound.Resolved[int],
) {
    details := containedCloseFailureDetails(closeErr)

    if seededMessage, isText := details["error"].(string); true == isText && failureLine == seededMessage {
        delete(details, "error")
    }

    /* LogContext answers a nil map for a nil or typed-nil error, so a key is bounded only where it is */
    for _, boundedKey := range []string{"panicStack", "recoveredValue"} {
        existing, exists := details[boundedKey]
        if false == exists {
            continue
        }

        details[boundedKey] = boundedCloseFailureDetail(existing, stackLimit)
    }

    if 0 == len(details) {
        return
    }

    failureDetails[nodeKey] = details
}

/* containedCloseFailureDetails reads the close error's context under a recover, since LogContext calls the error's Unwrap, and under the waves this runs on a goroutine with no recover above it. */
func containedCloseFailureDetails(closeErr error) (details exceptioncontract.Context) {
    defer func() {
        recoveredValue := recover()
        if nil == recoveredValue {
            return
        }

        details = exceptioncontract.Context{
            "detailsPanicked": fmt.Sprintf("reading the close error's context panicked: %v", recoveredValue),
        }
    }()

    return exception.LogContext(closeErr, exception.LogContextOptions{})
}

/* withCloseFailureDetails adds the details under "failureDetails" only when there is something beyond the failure line. */
func withCloseFailureDetails(failureContext exceptioncontract.Context, failureDetails map[string]exceptioncontract.Context) exceptioncontract.Context {
    if 0 < len(failureDetails) {
        failureContext["failureDetails"] = failureDetails
    }

    return failureContext
}

/* errorText produces a failure's text under a recover, so an Error that panics cannot abort the teardown. */
func errorText(err error) (text string) {
    defer func() {
        recoveredValue := recover()
        if nil == recoveredValue {
            return
        }

        text = fmt.Sprintf("close error message panicked: %v", recoveredValue)
    }()

    return err.Error()
}

type nodeKeyHeap struct {
    items           []string
    creationOrderOf map[string]int
}

func (instance *nodeKeyHeap) Len() int {
    return len(instance.items)
}

func (instance *nodeKeyHeap) Less(leftIndex int, rightIndex int) bool {
    return closesBefore(instance.creationOrderOf, instance.items[leftIndex], instance.items[rightIndex])
}

/* closesBefore answers which of two unrelated services closes first: the one created later, since creation order is the only order that carries a causal claim. A node with no recorded creation closes last, the key deciding among such nodes. */
func closesBefore(creationOrderOf map[string]int, leftNodeKey string, rightNodeKey string) bool {
    leftOrder := creationOrderOf[leftNodeKey]
    rightOrder := creationOrderOf[rightNodeKey]

    if leftOrder != rightOrder {
        return leftOrder > rightOrder
    }

    return leftNodeKey > rightNodeKey
}

func (instance *nodeKeyHeap) Swap(leftIndex int, rightIndex int) {
    instance.items[leftIndex], instance.items[rightIndex] = instance.items[rightIndex], instance.items[leftIndex]
}

func (instance *nodeKeyHeap) Push(value any) {
    instance.items = append(instance.items, value.(string))
}

func (instance *nodeKeyHeap) Pop() any {
    lastIndex := len(instance.items) - 1
    value := instance.items[lastIndex]
    instance.items = instance.items[:lastIndex]
    return value
}

func isComparableValue(value any) bool {
    if nil == value {
        return false
    }

    return reflect.ValueOf(value).Comparable()
}

type pointerIdentity struct {
    pointer   uintptr
    valueType reflect.Type
}

func isZeroSizePointerIdentity(identity pointerIdentity) bool {
    if nil == identity.valueType || reflect.Pointer != identity.valueType.Kind() {
        return false
    }

    return 0 == identity.valueType.Elem().Size()
}

func isZeroSizeValue(value any) bool {
    if true == exception.IsNil(value) {
        return false
    }

    reflected := reflect.ValueOf(value)

    for reflect.Interface == reflected.Kind() {
        reflected = reflected.Elem()
    }

    if reflect.Pointer != reflected.Kind() || true == reflected.IsNil() {
        return false
    }

    return 0 == reflected.Type().Elem().Size()
}

func pointerKeyOf(value any) (pointerIdentity, bool) {
    if true == exception.IsNil(value) {
        return pointerIdentity{}, false
    }

    reflected := reflect.ValueOf(value)

    for reflect.Interface == reflected.Kind() {
        reflected = reflected.Elem()
    }

    if reflect.Pointer == reflected.Kind() && false == reflected.IsNil() {
        return pointerIdentity{pointer: reflected.Pointer(), valueType: reflected.Type()}, true
    }

    return pointerIdentity{}, false
}

/* dependencyReaches answers whether target is reachable from start along the edges */
func dependencyReaches(edges map[string]map[string]struct{}, start string, target string) bool {
    visited := map[string]struct{}{start: {}}
    pending := []string{start}

    for 0 < len(pending) {
        current := pending[len(pending)-1]
        pending = pending[:len(pending)-1]

        if current == target {
            return true
        }

        for next := range edges[current] {
            if _, seen := visited[next]; true == seen {
                continue
            }

            visited[next] = struct{}{}
            pending = append(pending, next)
        }
    }

    return false
}

/* teardownCloseOrder orders each dependent before its dependencies, ties broken by creation order latest first. */
func teardownCloseOrder(
    nodeKeys []string,
    edges map[string]map[string]struct{},
    creationOrderOf map[string]int,
) ([]string, map[string]int, []string) {
    if nil == creationOrderOf {
        creationOrderOf = map[string]int{}
    }

    adjacency := make(map[string]map[string]struct{}, len(nodeKeys))
    inDegree := make(map[string]int, len(nodeKeys))

    for _, nodeKey := range nodeKeys {
        inDegree[nodeKey] = 0
    }

    for dependentKey, dependencySet := range edges {
        if _, created := inDegree[dependentKey]; false == created {
            continue
        }

        for dependencyKey := range dependencySet {
            if _, created := inDegree[dependencyKey]; false == created {
                continue
            }

            if dependentKey == dependencyKey {
                continue
            }

            dependencies, exists := adjacency[dependentKey]
            if false == exists {
                dependencies = make(map[string]struct{})
                adjacency[dependentKey] = dependencies
            }

            if _, alreadyAdded := dependencies[dependencyKey]; true == alreadyAdded {
                continue
            }

            dependencies[dependencyKey] = struct{}{}
            inDegree[dependencyKey] = inDegree[dependencyKey] + 1
        }
    }

    available := make([]string, 0, len(nodeKeys))
    for nodeKey, degree := range inDegree {
        if 0 == degree {
            available = append(available, nodeKey)
        }
    }

    availableHeap := &nodeKeyHeap{
        items:           available,
        creationOrderOf: creationOrderOf,
    }
    heap.Init(availableHeap)

    closeOrder := make([]string, 0, len(nodeKeys))

    /* a node nobody depends on is in wave zero; every other is one wave past the last dependent that frees it, so two nodes of one wave are unrelated */
    closeWaveIndexOf := make(map[string]int, len(nodeKeys))

    for _, nodeKey := range available {
        closeWaveIndexOf[nodeKey] = 0
    }

    /* the rings of the stalled nodes are found once, at the first stall, each with the count of stalled nodes outside it that depend on it; the counts are kept as nodes close */
    var rings [][]string
    ringIndexOf := make(map[string]int)
    var outsideDependentsOf []int
    var ringClosed []bool

    /* releasing a node lets go of its edges; a ring's members do not release one another, but a member's edge into another ring is let go of */
    releaseDependenciesOf := func(current string, ringMembers map[string]struct{}) {
        dependencies, exists := adjacency[current]
        if false == exists {
            return
        }

        currentRingIndex, currentOnRing := ringIndexOf[current]

        for dependencyKey := range dependencies {
            if dependencyRingIndex, onRing := ringIndexOf[dependencyKey]; true == onRing && (false == currentOnRing || currentRingIndex != dependencyRingIndex) {
                outsideDependentsOf[dependencyRingIndex] = outsideDependentsOf[dependencyRingIndex] - 1
            }

            if _, inRing := ringMembers[dependencyKey]; true == inRing {
                continue
            }

            if closeWaveIndexOf[current]+1 > closeWaveIndexOf[dependencyKey] {
                closeWaveIndexOf[dependencyKey] = closeWaveIndexOf[current] + 1
            }

            inDegree[dependencyKey] = inDegree[dependencyKey] - 1
            if 0 == inDegree[dependencyKey] {
                heap.Push(
                    availableHeap,
                    dependencyKey,
                )
            }
        }
    }

    cycleNodeKeys := make([]string, 0)

    /* the last wave a node closed in, so ring wave indexes have no holes */
    lastClosedWaveIndex := -1

    for {
        for 0 < availableHeap.Len() {
            current := heap.Pop(availableHeap).(string)

            closeOrder = append(closeOrder, current)
            if closeWaveIndexOf[current] > lastClosedWaveIndex {
                lastClosedWaveIndex = closeWaveIndexOf[current]
            }

            releaseDependenciesOf(current, nil)
        }

        if len(closeOrder) == len(inDegree) {
            break
        }

        /* the drain stalled, so what is left holds a ring: the ring nothing outside it depends on is closed as one unit, and the drain continues past it */
        if nil == rings {
            remaining := make(map[string]struct{})
            for nodeKey, degree := range inDegree {
                if 0 < degree {
                    remaining[nodeKey] = struct{}{}
                }
            }

            rings = stronglyConnectedRings(remaining, adjacency)
            outsideDependentsOf = make([]int, len(rings))
            ringClosed = make([]bool, len(rings))

            for ringIndex, ring := range rings {
                slices.SortFunc(ring, func(left string, right string) int {
                    if true == closesBefore(creationOrderOf, left, right) {
                        return -1
                    }

                    return 1
                })

                for _, nodeKey := range ring {
                    ringIndexOf[nodeKey] = ringIndex
                }
            }

            for dependentKey := range remaining {
                dependentRingIndex, dependentOnRing := ringIndexOf[dependentKey]

                for dependencyKey := range adjacency[dependentKey] {
                    if dependencyRingIndex, onRing := ringIndexOf[dependencyKey]; true == onRing && (false == dependentOnRing || dependentRingIndex != dependencyRingIndex) {
                        outsideDependentsOf[dependencyRingIndex] = outsideDependentsOf[dependencyRingIndex] + 1
                    }
                }
            }
        }

        ringIndex := sourceRingAmong(rings, ringClosed, outsideDependentsOf, creationOrderOf)
        ring := rings[ringIndex]
        ringClosed[ringIndex] = true

        /* the ring's wave is one past the last closed wave; what it releases lands one past it */
        ringWaveIndex := lastClosedWaveIndex + 1

        ringMembers := make(map[string]struct{}, len(ring))
        for _, nodeKey := range ring {
            ringMembers[nodeKey] = struct{}{}
            closeWaveIndexOf[nodeKey] = ringWaveIndex
            inDegree[nodeKey] = 0
        }

        lastClosedWaveIndex = ringWaveIndex

        for _, nodeKey := range ring {
            closeOrder = append(closeOrder, nodeKey)
            cycleNodeKeys = append(cycleNodeKeys, nodeKey)

            releaseDependenciesOf(nodeKey, ringMembers)
        }
    }

    return closeOrder, closeWaveIndexOf, cycleNodeKeys
}

/* sourceRingAmong answers the ring the drain can close next: one still open that no stalled node outside it depends on, the earliest-closing first. A stall always has one. */
func sourceRingAmong(rings [][]string, ringClosed []bool, outsideDependentsOf []int, creationOrderOf map[string]int) int {
    chosen := -1

    for ringIndex, ring := range rings {
        if true == ringClosed[ringIndex] || 0 < outsideDependentsOf[ringIndex] {
            continue
        }

        if -1 == chosen || true == closesBefore(creationOrderOf, ring[0], rings[chosen][0]) {
            chosen = ringIndex
        }
    }

    return chosen
}

/* stronglyConnectedRings answers the strongly connected components of two or more nodes, by an iterative Tarjan walk. A single node is not a ring. */
func stronglyConnectedRings(nodes map[string]struct{}, adjacency map[string]map[string]struct{}) [][]string {
    orderedNodes := make([]string, 0, len(nodes))
    for nodeKey := range nodes {
        orderedNodes = append(orderedNodes, nodeKey)
    }

    sort.Strings(orderedNodes)

    neighboursOf := func(nodeKey string) []string {
        neighbours := make([]string, 0, len(adjacency[nodeKey]))
        for dependencyKey := range adjacency[nodeKey] {
            if _, inNodes := nodes[dependencyKey]; true == inNodes && dependencyKey != nodeKey {
                neighbours = append(neighbours, dependencyKey)
            }
        }

        sort.Strings(neighbours)

        return neighbours
    }

    type frame struct {
        nodeKey    string
        neighbours []string
        next       int
    }

    index := 0
    indexOf := make(map[string]int, len(nodes))
    lowLinkOf := make(map[string]int, len(nodes))
    onStack := make(map[string]struct{}, len(nodes))
    stack := make([]string, 0, len(nodes))
    rings := make([][]string, 0)

    for _, root := range orderedNodes {
        if _, visited := indexOf[root]; true == visited {
            continue
        }

        frames := []frame{{nodeKey: root, neighbours: neighboursOf(root)}}
        indexOf[root] = index
        lowLinkOf[root] = index
        index = index + 1
        stack = append(stack, root)
        onStack[root] = struct{}{}

        for 0 < len(frames) {
            current := &frames[len(frames)-1]

            if current.next < len(current.neighbours) {
                neighbour := current.neighbours[current.next]
                current.next = current.next + 1

                if _, visited := indexOf[neighbour]; false == visited {
                    indexOf[neighbour] = index
                    lowLinkOf[neighbour] = index
                    index = index + 1
                    stack = append(stack, neighbour)
                    onStack[neighbour] = struct{}{}
                    frames = append(frames, frame{nodeKey: neighbour, neighbours: neighboursOf(neighbour)})

                    continue
                }

                if _, waiting := onStack[neighbour]; true == waiting && indexOf[neighbour] < lowLinkOf[current.nodeKey] {
                    lowLinkOf[current.nodeKey] = indexOf[neighbour]
                }

                continue
            }

            finished := *current
            frames = frames[:len(frames)-1]

            if 0 < len(frames) {
                parent := &frames[len(frames)-1]
                if lowLinkOf[finished.nodeKey] < lowLinkOf[parent.nodeKey] {
                    lowLinkOf[parent.nodeKey] = lowLinkOf[finished.nodeKey]
                }
            }

            if lowLinkOf[finished.nodeKey] != indexOf[finished.nodeKey] {
                continue
            }

            component := make([]string, 0)
            for {
                member := stack[len(stack)-1]
                stack = stack[:len(stack)-1]
                delete(onStack, member)
                component = append(component, member)

                if member == finished.nodeKey {
                    break
                }
            }

            if 1 < len(component) {
                rings = append(rings, component)
            }
        }
    }

    return rings
}

/* SealBootDeclarations refuses, from now on, the declarations the boot would never build or verify, with ErrBootDeclarationsSealed. */
func (instance *container) SealBootDeclarations() {
    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    instance.bootDeclarationsSealed = true
}

func registrationDeclaresForTheBoot(options containercontract.RegisterOptions) bool {
    return true == options.BuiltAtBoot ||
        0 < len(options.TeardownDependencyNames) ||
        0 < len(options.TeardownDependencyTypes) ||
        0 < len(options.OptionalTeardownDependencyNames) ||
        0 < len(options.OptionalTeardownDependencyTypes)
}

/* DeclareTeardownDependency declares, after the registration, that a registered service closes before the named container services. */
func (instance *container) DeclareTeardownDependency(serviceName string, dependencyNames []string) error {
    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    if true == instance.isClosed {
        return exception.NewError("container is closed", exceptioncontract.Context{"door": "DeclareTeardownDependency"}, ErrContainerClosed)
    }

    if true == instance.bootDeclarationsSealed {
        return exception.NewError("a teardown dependency is declared after the boot verified the declarations", exceptioncontract.Context{"serviceName": serviceName, "door": "DeclareTeardownDependency"}, ErrBootDeclarationsSealed)
    }

    if _, registered := instance.providers[serviceName]; false == registered {
        return exception.NewError(
            "the service declaring a teardown dependency is not registered in the container",
            exceptioncontract.Context{
                "serviceName": serviceName,
            },
            ErrTeardownDependencyWasNeverRegistered,
        )
    }

    for _, dependencyName := range dependencyNames {
        if "" == dependencyName {
            return exception.NewError("a teardown dependency name is required", exceptioncontract.Context{"serviceName": serviceName}, ErrTeardownDependencyNameIsRequired)
        }

        if serviceName == dependencyName {
            return exception.NewError("a service cannot declare a teardown dependency on itself", exceptioncontract.Context{"serviceName": serviceName}, ErrTeardownDependencyIsSelf)
        }

        if true == instance.teardownInWaves {
            if refusalErr := instance.refuseDeclaredTeardownEdgeAtDoorLocked(declaredNameEdge(serviceName, dependencyName)); nil != refusalErr {
                return refusalErr
            }
        }

        if ringErr := instance.refuseDependencyRingLocked(containerNameNodeKey(serviceName), declaredNameEdge(serviceName, dependencyName).dependencyNodeKey); nil != ringErr {
            return ringErr
        }
    }

    for _, dependencyName := range dependencyNames {
        instance.recordDeclaredTeardownEdgeLocked(declaredNameEdge(serviceName, dependencyName))
    }

    return nil
}

/* releaseHeldRecordsLocked lets go of what the walks recorded and kept alive */
func (instance *container) releaseHeldRecordsLocked() {
    instance.heldIdentitiesByNodeKey = nil
    instance.heldIdentitiesByValue = nil
    instance.filedIdentities = nil
    instance.pendingHeldTargets = nil
    instance.pendingHeldByValue = nil
    instance.pendingHeldByNodeKey = nil
}
