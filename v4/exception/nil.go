package exception

import (
    "reflect"
)

/* IsNil answers true for a bare nil and for an interface holding a nil pointer, map, slice, channel or function: a typed nil passes a plain nil comparison and then panics at its first use, far from the wiring mistake that produced it. */
func IsNil(value any) bool {
    if nil == value {
        return true
    }

    reflectedValue := reflect.ValueOf(value)

    switch reflectedValue.Kind() {
    case reflect.Chan, reflect.Func, reflect.Map, reflect.Pointer, reflect.Slice:
        return reflectedValue.IsNil()
    default:
        return false
    }
}
