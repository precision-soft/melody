package container

import (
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

/* heldPointerIdentities answers which pointer identities a freshly built service value holds, transitively, so the teardown can order a provider that captured its collaborator. It is walked where the value is filed, not at teardown. Every word is read as memory another goroutine may be writing, so only pointer words and the struct and array layouts around them are read: interfaces, strings, slices, maps, funcs, chans and unsafe pointers are never entered, an atomic.Pointer excepted, which is read through its own atomic load, and a collaborator reached only through one of them keeps the order it had. The walk is breadth-first, so every pointer is entered once, at its shallowest depth; the second result reports that the node budget refused an item, so edges past it were not gained. */
func heldPointerIdentities(root any, opaqueIdentities map[pointerIdentity]any, opaqueTypes map[reflect.Type]struct{}, limits teardownWalkLimits) ([]pointerIdentity, bool) {
    found := make([]pointerIdentity, 0)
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
        /* the pointer word is read once, since a concurrent writer may replace it between two reads */
        target := value.Elem()
        if false == target.IsValid() {
            return
        }

        identity := pointerIdentity{pointer: target.UnsafeAddr(), valueType: value.Type()}

        /* a pointer already seen was seen at this depth or a shallower one, the queue being ordered by depth */
        if _, already := seen[identity]; true == already {
            return
        }

        seen[identity] = struct{}{}

        found = append(found, identity)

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

/* recordHeldIdentitiesLocked keeps what a service holds against its node, only under the waves. One pointer value is walked once however many nodes it is filed under and the record is shared; a re-filed node replaces its record. A node registered with TeardownReflectionDisabled is not walked: its value is kept as an identity other walks record and never enter. Only the held identities that name a value filed by then are kept, as plain identities the container's own references keep from being reused; any other pointer the walk reached is dropped, so nothing the service later lets go of is kept alive. */
func (instance *container) recordHeldIdentitiesLocked(nodeKey string, value any) {
    if false == instance.teardownInWaves {
        return
    }

    if nil == instance.heldIdentitiesByNodeKey {
        instance.heldIdentitiesByNodeKey = make(map[string][]pointerIdentity)
        instance.heldIdentitiesByValue = make(map[pointerIdentity][]pointerIdentity)
        instance.filedIdentities = make(map[pointerIdentity]struct{})
    }

    valueKey, hasPointer := pointerKeyOf(value)
    if true == hasPointer {
        instance.filedIdentities[valueKey] = struct{}{}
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

            return
        }
    }

    reached, budgetEnded := heldPointerIdentities(value, instance.opaqueIdentities, instance.opaqueTypes, instance.teardownWalk)

    walked := make([]pointerIdentity, 0)

    for _, identity := range reached {
        if _, filed := instance.filedIdentities[identity]; true == filed {
            walked = append(walked, identity)
        }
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
    }
}

/* forgetEvictedIdentityLocked drops the identity of a value an override evicted once the container keeps it under no name and not for its teardown, from the filed set and from every record, since its address is free to be reused under another value; a type node only ever files a value a name or the teardown keeps */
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
