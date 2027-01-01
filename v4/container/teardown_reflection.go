package container

import (
    "context"
    "maps"
    "reflect"
    "slices"
    "strings"
    "sync"
    "sync/atomic"
    "unsafe"
)

/* teardownWalkLimits are the resolved ContainerConfig.TeardownWalk fields; they bound the cost of the walk, never its correctness: an edge not reached is an edge not gained. The node budget is charged when an item is queued, so the queue itself stays bounded. */
type teardownWalkLimits struct {
    depth    int
    elements int
    nodes    int
}

/* heldPointer is one pointer a service was seen to hold: its identity and a reflect.Value of its target, which the caller keeps only while the target may still be filed. */
type heldPointer struct {
    identity  pointerIdentity
    keepAlive reflect.Value
}

/* heldPointerIdentities answers which pointer identities a freshly built service value holds, transitively, so the teardown can order a provider that captured its collaborator. It is walked where the value is filed, not at teardown. Every word is read as memory another goroutine may be writing, so only pointer words and the struct and array layouts around them are read: interfaces, strings, slices, maps, funcs, chans and unsafe pointers are never entered, an atomic.Pointer excepted, which is read through its own atomic load, and a collaborator reached only through one of them keeps the order it had. The walk is breadth-first, so every pointer is entered once, at its shallowest depth; the second result reports that the node budget refused an item, so edges past it were not gained. */
func heldPointerIdentities(root any, opaqueIdentities map[pointerIdentity]any, opaqueTypes map[reflect.Type]struct{}, limits teardownWalkLimits) ([]heldPointer, bool) {
    found := make([]heldPointer, 0)
    seen := make(map[pointerIdentity]struct{})

    type walkItem struct {
        value reflect.Value
        depth int
    }

    queue := []walkItem{{value: reflect.ValueOf(root), depth: 0}}
    queued := 1
    budgetEnded := false

    /* the budget is charged as an item is queued, so the queue never holds more than the budget */
    enqueue := func(value reflect.Value, depth int) {
        if queued >= limits.nodes {
            budgetEnded = true

            return
        }

        queued = queued + 1
        queue = append(queue, walkItem{value: value, depth: depth})
    }

    /* visitPointer records one pointer read at the given depth and queues its target: a pointer field, or the word an atomic.Pointer holds, which stands for one */
    visitPointer := func(value reflect.Value, depth int) {
        target := heldTargetOf(value)
        if false == target.IsValid() {
            return
        }

        identity := pointerIdentity{pointer: target.UnsafeAddr(), valueType: value.Type()}

        /* a pointer already seen was seen at this depth or a shallower one, the queue being ordered by depth */
        if _, already := seen[identity]; true == already {
            return
        }

        seen[identity] = struct{}{}

        found = append(found, heldPointer{identity: identity, keepAlive: target})

        /* a service registered with TeardownReflectionDisabled is recorded as held and never entered */
        if _, opaque := opaqueIdentities[identity]; true == opaque {
            return
        }

        if _, opaque := opaqueTypes[value.Type()]; true == opaque {
            return
        }

        if depth < limits.depth {
            enqueue(target, depth+1)
        }
    }

    for 0 < len(queue) {
        item := queue[0]
        queue = queue[1:]

        value := item.value
        if false == value.IsValid() {
            continue
        }

        /* the children of a node at the depth limit are neither computed nor queued */
        childrenInReach := item.depth < limits.depth

        switch value.Kind() {
        case reflect.Pointer:
            visitPointer(value, item.depth)
        case reflect.Struct:
            /* an atomic.Pointer is read through its own atomic load, at the depth of the pointer field it stands for */
            if heldTarget, isAtomicPointer := atomicPointerTarget(value); true == isAtomicPointer {
                if true == heldTarget.IsValid() {
                    visitPointer(heldTarget, item.depth)
                }

                continue
            }

            if false == childrenInReach {
                continue
            }

            fieldCount := value.NumField()
            if fieldCount > limits.elements {
                fieldCount = limits.elements
            }

            for fieldIndex := 0; fieldIndex < fieldCount; fieldIndex = fieldIndex + 1 {
                field := value.Field(fieldIndex)

                /* a field whose type can hold no identity is not queued */
                if false == typeCanHoldIdentity(field.Type()) {
                    continue
                }

                enqueue(field, item.depth+1)
            }
        case reflect.Array:
            if false == childrenInReach {
                continue
            }

            /* an array of elements that can hold no identity is one node */
            if false == typeCanHoldIdentity(value.Type().Elem()) {
                continue
            }

            elementCount := value.Len()
            if elementCount > limits.elements {
                elementCount = limits.elements
            }

            for elementIndex := 0; elementIndex < elementCount; elementIndex = elementIndex + 1 {
                enqueue(value.Index(elementIndex), item.depth+1)
            }
        }
    }

    return found, budgetEnded
}

/* heldTargetOf answers what a pointer value points at, its word read once, since a concurrent writer may replace it between two reads */
func heldTargetOf(value reflect.Value) reflect.Value {
    if false == value.CanAddr() || true == typeIsNotInHeap(value.Type().Elem()) {
        return value.Elem()
    }

    word := loadPointerWord(unsafe.Pointer(value.UnsafeAddr()))
    if nil == word {
        return reflect.Value{}
    }

    return reflect.NewAt(value.Type().Elem(), word).Elem()
}

/* typeIsNotInHeap answers, once per type, whether a value of it lives outside the Go heap, an incomplete C struct for one: a word naming it may hold any bits, and reflect alone checks them before the collector sees them. */
func typeIsNotInHeap(valueType reflect.Type) bool {
    if reflect.Struct != valueType.Kind() && reflect.Array != valueType.Kind() {
        return false
    }

    if answer, known := typeOutsideHeap.Load(valueType); true == known {
        return answer.(bool)
    }

    answer := false
    if reflect.Array == valueType.Kind() {
        answer = typeIsNotInHeap(valueType.Elem())
    } else if "internal/runtime/sys" == valueType.PkgPath() && ("NotInHeap" == valueType.Name() || "nih" == valueType.Name()) {
        answer = true
    } else {
        for fieldIndex := 0; fieldIndex < valueType.NumField() && false == answer; fieldIndex = fieldIndex + 1 {
            answer = typeIsNotInHeap(valueType.Field(fieldIndex).Type)
        }
    }

    typeOutsideHeap.Store(valueType, answer)

    return answer
}

/* loadPointerWord reads a word its owner may be rewriting under a lock the walk cannot take. The Go memory model answers a value some writer stored, never a torn one, which is all an identity needs, so the read is kept from the race detector. */
//go:norace
//go:noinline
func loadPointerWord(address unsafe.Pointer) unsafe.Pointer {
    return *(*unsafe.Pointer)(address)
}

/* atomicPointerTarget recognises a sync/atomic.Pointer by its layout — a zero-length array of its element pointer and the word v — and answers the pointer it holds, read with an atomic load so the walk races no writer; a nil pointer, or a value not addressable, answers an invalid value. Any other struct answers false. */
func atomicPointerTarget(value reflect.Value) (reflect.Value, bool) {
    valueType := value.Type()
    if "sync/atomic" != valueType.PkgPath() || false == strings.HasPrefix(valueType.Name(), "Pointer[") || 3 != valueType.NumField() {
        return reflect.Value{}, false
    }

    elementField := valueType.Field(0)
    wordField := valueType.Field(2)
    if reflect.Array != elementField.Type.Kind() || 0 != elementField.Type.Len() || reflect.Pointer != elementField.Type.Elem().Kind() {
        return reflect.Value{}, false
    }

    if "v" != wordField.Name || reflect.UnsafePointer != wordField.Type.Kind() {
        return reflect.Value{}, false
    }

    if false == value.CanAddr() {
        return reflect.Value{}, true
    }

    word := atomic.LoadPointer((*unsafe.Pointer)(unsafe.Pointer(value.Field(2).UnsafeAddr())))
    if nil == word {
        return reflect.Value{}, true
    }

    return reflect.NewAt(elementField.Type.Elem().Elem(), word), true
}

/* typeCanHoldIdentity answers, once per type, whether the walk could find a pointer identity below a value of it: through a pointer, any struct field or an array element, never through what the walk does not enter. */
func typeCanHoldIdentity(valueType reflect.Type) bool {
    if answer, known := typeIdentityCapability.Load(valueType); true == known {
        return answer.(bool)
    }

    answer := typeCanHoldIdentityUncached(valueType)

    typeIdentityCapability.Store(valueType, answer)

    return answer
}

var typeIdentityCapability sync.Map

var typeOutsideHeap sync.Map

/* typeCanHoldIdentityUncached descends through arrays and struct fields only; Go refuses a struct holding itself by value, and a pointer answers true before any recursion. */
func typeCanHoldIdentityUncached(valueType reflect.Type) bool {
    switch valueType.Kind() {
    case reflect.Pointer:
        return true
    case reflect.Array:
        return typeCanHoldIdentityUncached(valueType.Elem())
    case reflect.Struct:
        for fieldIndex := 0; fieldIndex < valueType.NumField(); fieldIndex = fieldIndex + 1 {
            if true == typeCanHoldIdentityUncached(valueType.Field(fieldIndex).Type) {
                return true
            }
        }

        return false
    }

    return false
}

/* releaseOpaqueIdentityLocked stops keeping a value its skipped node dropped, unless another skipped node still files it */
func (instance *container) releaseOpaqueIdentityLocked(identity pointerIdentity) {
    for _, filedIdentity := range instance.opaqueIdentityByNodeKey {
        if identity == filedIdentity {
            return
        }
    }

    delete(instance.opaqueIdentities, identity)
}

/* recordHeldIdentitiesLocked keeps what a service holds against its node, only under the waves. One pointer value is walked once however many nodes it is filed under and the record is shared; a re-filed node replaces its record. A node registered with TeardownReflectionDisabled is not walked: its value is kept as an identity other walks record and never enter. The held identities that name a value filed by then are kept as plain identities; until the boot seals the teardown identities, every other pointer the walk reached is kept alive and waits to be filed, which writes it into its holders' records, so a holder built before a collaborator it captured still gains the edge. */
func (instance *container) recordHeldIdentitiesLocked(nodeKey string, value any) {
    if false == instance.teardownInWaves {
        return
    }

    if nil == instance.heldIdentitiesByNodeKey {
        instance.heldIdentitiesByNodeKey = make(map[string][]pointerIdentity)
        instance.heldIdentitiesByValue = make(map[pointerIdentity][]pointerIdentity)
        instance.filedIdentities = make(map[pointerIdentity]struct{})
        instance.pendingHeldTargets = make(map[pointerIdentity]*pendingHeldTarget)
        instance.pendingHeldByValue = make(map[pointerIdentity][]pointerIdentity)
        instance.pendingHeldByNodeKey = make(map[string][]pointerIdentity)
    }

    /* a re-filed node stops waiting for what its previous value held, before its value settles anything */
    instance.releasePendingHoldsOfNodeLocked(nodeKey)
    instance.forgetLateHeldNodeLocked(nodeKey)

    valueKey, hasPointer := pointerKeyOf(value)
    if true == hasPointer {
        instance.filedIdentities[valueKey] = struct{}{}
        instance.settlePendingHeldTargetLocked(valueKey, nodeKey)
    }

    /* a name filed after the seal may be the last unbuilt service of a type a kept target waits as */
    if true == instance.teardownIdentitiesSealed && 0 < len(instance.pendingHeldTargets) && true == strings.HasPrefix(nodeKey, containerNameNodeKeyPrefix) {
        instance.keepPendingTargetsOfUnbuiltTypesLocked()
    }

    /* a closing service built after a late collaborator may reach its holder through a resolution, once its own record is written */
    if true == instance.teardownIdentitiesSealed && 0 < len(instance.lateHeldPairs) && true == strings.HasPrefix(nodeKey, containerNameNodeKeyPrefix) {
        defer instance.nameLateReachesOfEveryPairLocked()
    }

    if _, skipped := instance.reflectionSkippedNodeKeys[nodeKey]; true == skipped {
        delete(instance.heldIdentitiesByNodeKey, nodeKey)

        if previousKey, hadPrevious := instance.opaqueIdentityByNodeKey[nodeKey]; true == hadPrevious {
            delete(instance.opaqueIdentityByNodeKey, nodeKey)
            instance.releaseOpaqueIdentityLocked(previousKey)
        }

        if true == hasPointer {
            if nil == instance.opaqueIdentities {
                instance.opaqueIdentities = make(map[pointerIdentity]any)
                instance.opaqueIdentityByNodeKey = make(map[string]pointerIdentity)
            }

            instance.opaqueIdentities[valueKey] = value
            instance.opaqueIdentityByNodeKey[nodeKey] = valueKey
        }

        return
    }

    if true == hasPointer {
        if walked, already := instance.heldIdentitiesByValue[valueKey]; true == already {
            instance.heldIdentitiesByNodeKey[nodeKey] = walked

            for _, pendingIdentity := range instance.pendingHeldByValue[valueKey] {
                instance.addPendingHolderLocked(pendingIdentity, nodeKey, valueKey, hasPointer)
            }

            return
        }
    }

    reached, budgetEnded := heldPointerIdentities(value, instance.opaqueIdentities, instance.opaqueTypes, instance.teardownWalk)

    walked := make([]pointerIdentity, 0)
    pendingOfValue := make([]pointerIdentity, 0)

    for _, held := range reached {
        if _, filed := instance.filedIdentities[held.identity]; true == filed {
            walked = append(walked, held.identity)

            continue
        }

        /* after the seal nothing new is kept alive; a zero-size identity is shared by every zero-size allocation, so it names no collaborator */
        if true == instance.teardownIdentitiesSealed || true == isZeroSizePointerIdentity(held.identity) {
            continue
        }

        if _, pending := instance.pendingHeldTargets[held.identity]; false == pending {
            instance.pendingHeldTargets[held.identity] = &pendingHeldTarget{
                keepAlive:       held.keepAlive,
                holderNodeKeys:  make(map[string]struct{}),
                holderValueKeys: make(map[pointerIdentity]struct{}),
            }
        }

        instance.addPendingHolderLocked(held.identity, nodeKey, valueKey, hasPointer)
        pendingOfValue = append(pendingOfValue, held.identity)
    }

    if true == budgetEnded {
        if nil == instance.teardownWalkBudgetEndedNodeKeys {
            instance.teardownWalkBudgetEndedNodeKeys = make(map[string]struct{})
        }

        instance.teardownWalkBudgetEndedNodeKeys[nodeKey] = struct{}{}
    }

    instance.heldIdentitiesByNodeKey[nodeKey] = walked

    if true == hasPointer {
        instance.heldIdentitiesByValue[valueKey] = walked

        if 0 < len(pendingOfValue) {
            instance.pendingHeldByValue[valueKey] = pendingOfValue
        }
    }
}

/* pendingHeldTarget is a pointer a service held that named no filed value when it was walked: its target is kept alive so its address names nothing else while its holders wait for it to be filed */
type pendingHeldTarget struct {
    keepAlive       reflect.Value
    holderNodeKeys  map[string]struct{}
    holderValueKeys map[pointerIdentity]struct{}
}

func (instance *container) addPendingHolderLocked(pendingIdentity pointerIdentity, holderNodeKey string, holderValueKey pointerIdentity, holderHasPointer bool) {
    target, pending := instance.pendingHeldTargets[pendingIdentity]
    if false == pending {
        return
    }

    target.holderNodeKeys[holderNodeKey] = struct{}{}

    if true == holderHasPointer {
        target.holderValueKeys[holderValueKey] = struct{}{}
    }

    instance.pendingHeldByNodeKey[holderNodeKey] = append(instance.pendingHeldByNodeKey[holderNodeKey], pendingIdentity)
}

func (instance *container) releasePendingHoldsOfNodeLocked(nodeKey string) {
    for _, pendingIdentity := range instance.pendingHeldByNodeKey[nodeKey] {
        target, pending := instance.pendingHeldTargets[pendingIdentity]
        if false == pending {
            continue
        }

        delete(target.holderNodeKeys, nodeKey)

        if 0 == len(target.holderNodeKeys) {
            delete(instance.pendingHeldTargets, pendingIdentity)
        }
    }

    delete(instance.pendingHeldByNodeKey, nodeKey)
}

/* after the seal no edge is written, since the boot verified its declarations without it */
func (instance *container) settlePendingHeldTargetLocked(valueKey pointerIdentity, nodeKey string) {
    target, pending := instance.pendingHeldTargets[valueKey]
    if false == pending {
        return
    }

    delete(instance.pendingHeldTargets, valueKey)

    if true == instance.teardownIdentitiesSealed {
        if nil == instance.lateHeldCollaborator {
            return
        }

        pair := lateHeldPair{holderNodeKeys: target.holderNodeKeys, collaboratorNodeKey: nodeKey}
        instance.lateHeldPairs = append(instance.lateHeldPairs, pair)
        instance.nameLateHeldReachesLocked(pair)

        return
    }

    for holderNodeKey := range target.holderNodeKeys {
        instance.heldIdentitiesByNodeKey[holderNodeKey] = append(slices.Clone(instance.heldIdentitiesByNodeKey[holderNodeKey]), valueKey)
    }

    for holderValueKey := range target.holderValueKeys {
        if held, walked := instance.heldIdentitiesByValue[holderValueKey]; true == walked {
            instance.heldIdentitiesByValue[holderValueKey] = append(slices.Clone(held), valueKey)
        }
    }
}

/* lateHeldPair is a holder set and the collaborator filed after the seal it held, by node key alone, so it keeps no value alive */
type lateHeldPair struct {
    holderNodeKeys      map[string]struct{}
    collaboratorNodeKey string
}

/* nameLateHeldReachesLocked hands the hook every closing service the plan leaves unordered against the pair's collaborator that it did not name before */
func (instance *container) nameLateHeldReachesLocked(pair lateHeldPair) {
    collaboratorLabel := instance.teardownNodeLabelLocked(pair.collaboratorNodeKey)
    lateHeldCollaborator := instance.lateHeldCollaborator

    for _, late := range instance.unorderedLateCollaboratorsLocked(pair.holderNodeKeys, pair.collaboratorNodeKey) {
        named := [3]string{late.closingLabel, late.holderLabel, collaboratorLabel}
        if _, already := instance.lateHeldReachesNamed[named]; true == already {
            continue
        }

        if nil == instance.lateHeldReachesNamed {
            instance.lateHeldReachesNamed = make(map[[3]string]struct{})
        }
        instance.lateHeldReachesNamed[named] = struct{}{}

        delivered := make(chan struct{})
        instance.lateHeldCollaboratorDeliveries = append(slices.DeleteFunc(instance.lateHeldCollaboratorDeliveries, isClosedChannel), delivered)

        /* the hook runs on its own goroutine, never under the container's lock, and a panic in it ends no resolution; the close waits for it */
        go func() {
            defer close(delivered)
            defer func() { _ = recover() }()

            lateHeldCollaborator(named[0], named[1], named[2])
        }()
    }
}

/* a re-filed holder or collaborator names another value than the pair judged; a holder whose new value holds the collaborator is ordered by its own walk */
func (instance *container) forgetLateHeldNodeLocked(nodeKey string) {
    instance.lateHeldPairs = slices.DeleteFunc(instance.lateHeldPairs, func(pair lateHeldPair) bool {
        return pair.collaboratorNodeKey == nodeKey
    })

    for index, pair := range instance.lateHeldPairs {
        if _, holds := pair.holderNodeKeys[nodeKey]; false == holds {
            continue
        }

        holderNodeKeys := maps.Clone(pair.holderNodeKeys)
        delete(holderNodeKeys, nodeKey)
        instance.lateHeldPairs[index].holderNodeKeys = holderNodeKeys
    }

    instance.lateHeldPairs = slices.DeleteFunc(instance.lateHeldPairs, func(pair lateHeldPair) bool {
        return 0 == len(pair.holderNodeKeys)
    })
}

func (instance *container) nameLateReachesOfEveryPairLocked() {
    for _, pair := range instance.lateHeldPairs {
        instance.nameLateHeldReachesLocked(pair)
    }
}

/* lateCollaboratorReach names a service the teardown closes, the holder it is or reaches, and so the collaborator it may close after */
type lateCollaboratorReach struct {
    closingLabel string
    holderLabel  string
}

/* a closing service that is the holder or reaches it in the plan's graph, and that no edge of the plan (held ones included) already orders before the collaborator, can close after what the holder holds */
func (instance *container) unorderedLateCollaboratorsLocked(holderNodeKeys map[string]struct{}, collaboratorNodeKey string) []lateCollaboratorReach {
    holderNameNodeKeys := make([]string, 0, len(holderNodeKeys))

    for holderNodeKey := range holderNodeKeys {
        if false == strings.HasPrefix(holderNodeKey, containerNameNodeKeyPrefix) {
            continue
        }

        if _, built := instance.instances[strings.TrimPrefix(holderNodeKey, containerNameNodeKeyPrefix)]; true == built {
            holderNameNodeKeys = append(holderNameNodeKeys, holderNodeKey)
        }
    }

    if 0 == len(holderNameNodeKeys) {
        return nil
    }

    plan := instance.teardownPlanLocked()

    canonicalOf := func(nodeKey string) (string, bool) {
        if _, canonical := plan.valueOfNodeKey[nodeKey]; false == canonical {
            return "", false
        }

        for canonicalNodeKey, aliases := range plan.aliasesOf {
            if true == slices.Contains(aliases, nodeKey) {
                return canonicalNodeKey, true
            }
        }

        return nodeKey, true
    }

    canonicalCollaborator, collaboratorFiled := canonicalOf(collaboratorNodeKey)
    if false == collaboratorFiled {
        return nil
    }

    dependentsOf := make(map[string]map[string]struct{}, len(plan.canonicalEdges))
    for dependentKey, dependencySet := range plan.canonicalEdges {
        for dependencyKey := range dependencySet {
            addDependencyEdge(dependentsOf, dependencyKey, dependentKey)
        }
    }

    orderedBeforeCollaborator := reachingNodeKeys(dependentsOf, canonicalCollaborator)

    seen := make(map[lateCollaboratorReach]struct{})
    reaches := make([]lateCollaboratorReach, 0)

    for _, holderNodeKey := range holderNameNodeKeys {
        canonicalHolder, holderFiled := canonicalOf(holderNodeKey)
        if false == holderFiled || canonicalHolder == canonicalCollaborator {
            continue
        }

        holderLabel := strings.TrimPrefix(holderNodeKey, containerNameNodeKeyPrefix)

        for closingNodeKey := range reachingNodeKeys(dependentsOf, canonicalHolder) {
            if closingNodeKey == canonicalCollaborator {
                continue
            }

            if _, ordered := orderedBeforeCollaborator[closingNodeKey]; true == ordered {
                continue
            }

            closingValue := plan.valueOfNodeKey[closingNodeKey]
            if _, closes := closeDoorWithCloser(closingValue, instance.closerOfNodeGroupLocked(closingNodeKey, plan.aliasesOf[closingNodeKey], closingValue)); false == closes {
                continue
            }

            reach := lateCollaboratorReach{closingLabel: instance.teardownNodeLabelLocked(closingNodeKey), holderLabel: holderLabel}
            if _, named := seen[reach]; true == named {
                continue
            }

            seen[reach] = struct{}{}
            reaches = append(reaches, reach)
        }
    }

    slices.SortFunc(reaches, func(left lateCollaboratorReach, right lateCollaboratorReach) int {
        if order := strings.Compare(left.holderLabel, right.holderLabel); 0 != order {
            return order
        }

        return strings.Compare(left.closingLabel, right.closingLabel)
    })

    return reaches
}

/* reachingNodeKeys answers the start and every node reaching it, walked along the reversed edges handed in */
func reachingNodeKeys(dependentsOf map[string]map[string]struct{}, start string) map[string]struct{} {
    reached := map[string]struct{}{start: {}}
    pending := []string{start}

    for 0 < len(pending) {
        current := pending[len(pending)-1]
        pending = pending[:len(pending)-1]

        for dependentKey := range dependentsOf[current] {
            if _, seen := reached[dependentKey]; true == seen {
                continue
            }

            reached[dependentKey] = struct{}{}
            pending = append(pending, dependentKey)
        }
    }

    return reached
}

func isClosedChannel(channel chan struct{}) bool {
    select {
    case <-channel:
        return true

    default:
        return false
    }
}

/* awaitLateCollaboratorDeliveries waits, bounded by the context, for every hook call handed out before it was asked */
func (instance *container) awaitLateCollaboratorDeliveries(waitContext context.Context) {
    instance.mutex.Lock()
    deliveries := slices.Clone(instance.lateHeldCollaboratorDeliveries)
    instance.mutex.Unlock()

    for _, delivered := range deliveries {
        select {
        case <-delivered:
        case <-waitContext.Done():
            return
        }
    }
}

func (instance *container) teardownNodeLabelLocked(nodeKey string) string {
    if true == strings.HasPrefix(nodeKey, containerNameNodeKeyPrefix) {
        return strings.TrimPrefix(nodeKey, containerNameNodeKeyPrefix)
    }

    if registeredType, known := instance.typeIdentityKeyToType[strings.TrimPrefix(nodeKey, containerTypeNodeKeyPrefix)]; true == known {
        return registeredType.String()
    }

    return nodeKey
}

/* SealBootTeardownIdentities keeps alive, of what the boot's walks wait for, only a target a service not built yet may be filed as; see .documentation/package/CONTAINER.md. */
func (instance *container) SealBootTeardownIdentities(onLateCollaborator func(closingServiceName string, holderServiceName string, collaboratorServiceName string)) {
    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    instance.teardownIdentitiesSealed = true
    instance.lateHeldCollaborator = onLateCollaborator

    instance.keepPendingTargetsOfUnbuiltTypesLocked()
}

func (instance *container) keepPendingTargetsOfUnbuiltTypesLocked() {
    defer instance.prunePendingHoldsLocked()

    if 0 == len(instance.pendingHeldTargets) {
        return
    }

    unbuiltTypes := make([]reflect.Type, 0)

    for serviceName, serviceType := range instance.providerServiceTypeByName {
        if _, built := instance.instances[serviceName]; false == built && nil != serviceType {
            unbuiltTypes = append(unbuiltTypes, canonicalServiceType(serviceType))
        }
    }

    for pendingIdentity := range instance.pendingHeldTargets {
        if false == pendingTypeMayBeFiled(pendingIdentity.valueType, unbuiltTypes) {
            delete(instance.pendingHeldTargets, pendingIdentity)
        }
    }
}

/* the holders' wait lists keep only the targets still kept, so what the seal let go leaves no identity behind */
func (instance *container) prunePendingHoldsLocked() {
    letGo := func(pendingIdentity pointerIdentity) bool {
        _, pending := instance.pendingHeldTargets[pendingIdentity]

        return false == pending
    }

    for valueKey, pendingIdentities := range instance.pendingHeldByValue {
        if kept := slices.DeleteFunc(slices.Clone(pendingIdentities), letGo); 0 < len(kept) {
            instance.pendingHeldByValue[valueKey] = kept
        } else {
            delete(instance.pendingHeldByValue, valueKey)
        }
    }

    for nodeKey, pendingIdentities := range instance.pendingHeldByNodeKey {
        if kept := slices.DeleteFunc(slices.Clone(pendingIdentities), letGo); 0 < len(kept) {
            instance.pendingHeldByNodeKey[nodeKey] = kept
        } else {
            delete(instance.pendingHeldByNodeKey, nodeKey)
        }
    }
}

/* a service declaring an interface may be filed as any type implementing it */
func pendingTypeMayBeFiled(heldType reflect.Type, unbuiltTypes []reflect.Type) bool {
    canonicalHeldType := canonicalServiceType(heldType)

    for _, unbuiltType := range unbuiltTypes {
        if canonicalHeldType == unbuiltType {
            return true
        }

        if reflect.Interface == unbuiltType.Kind() && true == heldType.Implements(unbuiltType) {
            return true
        }
    }

    return false
}

/* forgetEvictedIdentityLocked drops the identity of a value an override evicted once the container keeps it under no name and not for its teardown, from the filed set, from every record and from the targets waiting for it as a holder, since its address is free to be reused under another value; a type node only ever files a value a name or the teardown keeps */
func (instance *container) forgetEvictedIdentityLocked(evicted any) {
    evictedKey, hasPointer := pointerKeyOf(evicted)
    if false == hasPointer || nil == instance.filedIdentities {
        return
    }

    for _, filedValue := range instance.instances {
        if filedKey, filedHasPointer := pointerKeyOf(filedValue); true == filedHasPointer && evictedKey == filedKey {
            return
        }
    }

    for _, replacedValue := range instance.replacedBuiltInstances {
        if replacedKey, replacedHasPointer := pointerKeyOf(replacedValue); true == replacedHasPointer && evictedKey == replacedKey {
            return
        }
    }

    delete(instance.filedIdentities, evictedKey)

    isEvicted := func(identity pointerIdentity) bool { return evictedKey == identity }

    for nodeKey, held := range instance.heldIdentitiesByNodeKey {
        instance.heldIdentitiesByNodeKey[nodeKey] = slices.DeleteFunc(slices.Clone(held), isEvicted)
    }

    for valueKey, held := range instance.heldIdentitiesByValue {
        instance.heldIdentitiesByValue[valueKey] = slices.DeleteFunc(slices.Clone(held), isEvicted)
    }

    for _, pendingIdentity := range instance.pendingHeldByValue[evictedKey] {
        if target, pending := instance.pendingHeldTargets[pendingIdentity]; true == pending {
            delete(target.holderValueKeys, evictedKey)
        }
    }

    delete(instance.pendingHeldByValue, evictedKey)
}

/* skipTeardownReflectionOfTypeLocked marks the concrete pointer type a registration with TeardownReflectionDisabled declares; an interface or a non-pointer type names no value a walk could enter through a pointer word, so it is not marked. */
func (instance *container) skipTeardownReflectionOfTypeLocked(serviceType reflect.Type) {
    if nil == serviceType || reflect.Pointer != serviceType.Kind() {
        return
    }

    if nil == instance.opaqueTypes {
        instance.opaqueTypes = make(map[reflect.Type]struct{})
    }

    instance.opaqueTypes[serviceType] = struct{}{}
}

/* skipTeardownReflectionLocked marks a node registered with TeardownReflectionDisabled. */
func (instance *container) skipTeardownReflectionLocked(nodeKey string) {
    if nil == instance.reflectionSkippedNodeKeys {
        instance.reflectionSkippedNodeKeys = make(map[string]struct{})
    }

    instance.reflectionSkippedNodeKeys[nodeKey] = struct{}{}
}

/* teardownEdgesFromHeldIdentitiesLocked turns the recorded identities into teardown edges: a service holding another service's pointer depends on it. A node holding itself is skipped. An inferred edge on a ring of the combined graph, in canonical keys and among created nodes, is not written, since it contradicts an ordering or is none; the pairs held both ways are handed back so a wave keeps them apart. Nothing is written into the container's graph: the edges belong to the plan being computed. */
func (instance *container) teardownEdgesFromHeldIdentitiesLocked(valueOfNodeKey map[string]any, representativeOf map[string]string, canonicalEdges map[string]map[string]struct{}) (inferred [][2]string, unordered [][2]string) {
    if 0 == len(instance.heldIdentitiesByNodeKey) {
        return nil, nil
    }

    nodeKeyOfIdentity := make(map[pointerIdentity]string, len(valueOfNodeKey))

    /* a zero-size pointer names no identity, since every zero-size allocation shares one address */
    for nodeKey, value := range valueOfNodeKey {
        identity, hasPointer := pointerKeyOf(value)
        if false == hasPointer || true == isZeroSizePointerIdentity(identity) {
            continue
        }

        nodeKeyOfIdentity[identity] = nodeKey
    }

    heldCanonical := make(map[[2]string]struct{}, len(valueOfNodeKey))

    for nodeKey := range valueOfNodeKey {
        for _, heldIdentity := range instance.heldIdentitiesByNodeKey[nodeKey] {
            heldNodeKey, isNode := nodeKeyOfIdentity[heldIdentity]
            if false == isNode {
                continue
            }

            canonicalDependent, dependentCreated := representativeOf[nodeKey]
            canonicalDependency, dependencyCreated := representativeOf[heldNodeKey]

            if false == dependentCreated || false == dependencyCreated || canonicalDependent == canonicalDependency {
                continue
            }

            heldCanonical[[2]string{canonicalDependent, canonicalDependency}] = struct{}{}
        }
    }

    isMutual := func(edge [2]string) bool {
        _, mutual := heldCanonical[[2]string{edge[1], edge[0]}]

        return mutual
    }

    /* the way back is looked for in the plan's own canonical graph, handed in, plus the held edges that are no pair */
    combined := make(map[string]map[string]struct{}, len(canonicalEdges)+len(heldCanonical))

    addCombined := func(dependentKey string, dependencyKey string) {
        if nil == combined[dependentKey] {
            combined[dependentKey] = make(map[string]struct{})
        }

        combined[dependentKey][dependencyKey] = struct{}{}
    }

    for dependentKey, dependencySet := range canonicalEdges {
        for dependencyKey := range dependencySet {
            addCombined(dependentKey, dependencyKey)
        }
    }

    /* a pair held both ways is no ordering, so neither edge enters the graph */
    for edge := range heldCanonical {
        if false == isMutual(edge) {
            addCombined(edge[0], edge[1])
        }
    }

    /* a way back exists exactly when the two stand in one ring of the combined graph; the rings are computed once */
    combinedNodes := make(map[string]struct{}, len(combined))

    for dependentKey, dependencySet := range combined {
        combinedNodes[dependentKey] = struct{}{}

        for dependencyKey := range dependencySet {
            combinedNodes[dependencyKey] = struct{}{}
        }
    }

    ringOf := make(map[string]int)

    for ringIndex, ring := range stronglyConnectedRings(combinedNodes, combined) {
        for _, member := range ring {
            ringOf[member] = ringIndex
        }
    }

    liesOnARing := func(edge [2]string) bool {
        dependentRing, dependentOnRing := ringOf[edge[0]]
        dependencyRing, dependencyOnRing := ringOf[edge[1]]

        return true == dependentOnRing && true == dependencyOnRing && dependentRing == dependencyRing
    }

    inferred = make([][2]string, 0)
    unordered = make([][2]string, 0)

    for edge := range heldCanonical {
        if true == isMutual(edge) || true == liesOnARing(edge) {
            unordered = append(unordered, edge)

            continue
        }

        inferred = append(inferred, edge)
    }

    sortNodeKeyPairs(inferred)
    sortNodeKeyPairs(unordered)

    return inferred, unordered
}

func sortNodeKeyPairs(pairs [][2]string) {
    slices.SortFunc(pairs, func(left [2]string, right [2]string) int {
        if left[0] != right[0] {
            return strings.Compare(left[0], right[0])
        }

        return strings.Compare(left[1], right[1])
    })
}
