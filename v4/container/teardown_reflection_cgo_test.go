//go:build cgo

package container

import (
    "reflect"
    "runtime/cgo"
    "testing"
    "unsafe"
)

type incompleteHandleHolder struct {
    handle *cgo.Incomplete
}

type incompleteWrapper struct {
    handles [2]cgo.Incomplete
}

func TestTypeIsNotInHeap_NamesAnIncompleteCStructAndNoGoOne(t *testing.T) {
    if false == typeIsNotInHeap(reflect.TypeFor[*cgo.Incomplete]().Elem()) || false == typeIsNotInHeap(reflect.TypeFor[*incompleteWrapper]().Elem()) {
        t.Fatalf("expected an incomplete C struct, itself or held by value, to live outside the heap")
    }

    if true == typeIsNotInHeap(reflect.TypeFor[incompleteHandleHolder]()) {
        t.Fatalf("expected a struct holding a pointer to an incomplete C struct to live in the heap")
    }
}

/* the word names a Go heap address, which reflect refuses for such a type and a bare read would hand to the collector */
func TestHeldTargetOf_LeavesTheCheckOfAnIncompleteCStructToReflect(t *testing.T) {
    holder := &incompleteHandleHolder{}
    inHeap := new([64]byte)
    *(*uintptr)(unsafe.Pointer(&holder.handle)) = uintptr(unsafe.Pointer(inHeap))

    defer func() {
        if nil == recover() {
            t.Fatalf("expected reflect to refuse the word")
        }

        *(*uintptr)(unsafe.Pointer(&holder.handle)) = 0
    }()

    heldTargetOf(reflect.ValueOf(holder).Elem().Field(0))
}
