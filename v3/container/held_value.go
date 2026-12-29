package container

import (
    "reflect"

    "github.com/precision-soft/melody/v3/internal"
)

/* heldValueIndex is the identity of every value the container holds, as closeCreatedScopeInstances reads identity; built at the first question, grown by every build and dropped by an override, which takes a value away */
type heldValueIndex struct {
    pointers    map[pointerIdentity]struct{}
    comparables map[any]struct{}
}

func newHeldValueIndex(capacity int) *heldValueIndex {
    return &heldValueIndex{
        pointers:    make(map[pointerIdentity]struct{}, capacity),
        comparables: make(map[any]struct{}),
    }
}

func (instance *heldValueIndex) add(value any) {
    if pointerKey, hasPointer := pointerKeyOf(value); true == hasPointer {
        if false == isZeroSizePointerIdentity(pointerKey) {
            instance.pointers[pointerKey] = struct{}{}
        }

        return
    }

    /* zero-size values all compare equal, so equality names no service */
    if true == isComparableValue(value) && 0 != reflect.TypeOf(value).Size() {
        instance.comparables[value] = struct{}{}
    }
}

func (instance *heldValueIndex) holds(value any) bool {
    if pointerKey, hasPointer := pointerKeyOf(value); true == hasPointer {
        _, held := instance.pointers[pointerKey]

        return held
    }

    if false == isComparableValue(value) {
        return false
    }

    _, held := instance.comparables[value]

    return held
}

/* holdsValueLocked answers whether the container holds the value, built, installed or replaced, so a provider that answered one of its services hands over nothing to close; the container mutex is held for writing */
func (instance *container) holdsValueLocked(value any) bool {
    if true == internal.IsNilInterface(value) {
        return false
    }

    if nil == instance.heldValues {
        index := newHeldValueIndex(len(instance.instances) + len(instance.typeInstances))

        for _, heldValue := range instance.instances {
            index.add(heldValue)
        }

        for _, heldValue := range instance.typeInstances {
            index.add(heldValue)
        }

        for _, replacedValue := range instance.replacedBuiltInstances {
            index.add(replacedValue)
        }

        instance.heldValues = index
    }

    return instance.heldValues.holds(value)
}

/* scopeFiling is every value a scope files, installed, created or evicted, under its name and its type */
type scopeFiling struct {
    installed       map[string]any
    installedByType map[reflect.Type]any
    created         map[string]any
    createdByType   map[reflect.Type]any
    evicted         []any
}

func (instance scopeFiling) holds(value any) bool {
    index := newHeldValueIndex(len(instance.created))
    for _, installedValue := range instance.installed {
        index.add(installedValue)
    }
    for _, installedValue := range instance.installedByType {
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
