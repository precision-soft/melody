package container

import (
    "reflect"

    "github.com/precision-soft/melody/v4/exception"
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

/* lockForHeldValues locks the container so that holdsValueLocked may be asked, and answers the unlock: shared while the index stands, exclusively for the one that builds it */
func (instance *container) lockForHeldValues() func() {
    instance.mutex.RLock()
    if nil != instance.heldValues {
        return instance.mutex.RUnlock
    }
    instance.mutex.RUnlock()

    instance.mutex.Lock()
    instance.indexHeldValuesLocked()

    return instance.mutex.Unlock
}

/* holdsValueLocked answers whether the container holds the value, built, installed or replaced, so a provider that answered one of its services hands over nothing to close; the container mutex is held, exclusively while the index is not built */
func (instance *container) holdsValueLocked(value any) bool {
    if true == exception.IsNil(value) {
        return false
    }

    instance.indexHeldValuesLocked()

    return instance.heldValues.holds(value)
}

func (instance *container) indexHeldValuesLocked() {
    if nil != instance.heldValues {
        return
    }

    index := newHeldValueIndex(len(instance.instances))

    for _, heldValue := range instance.instances {
        index.add(heldValue)
    }

    for _, replacedValue := range instance.replacedBuiltInstances {
        index.add(replacedValue)
    }

    instance.heldValues = index
}
