package internal

import "reflect"

/* maxCopyDepth bounds the recursion for genuinely deep data: past it a value is returned as-is rather than overflowing the goroutine stack. Cycles and shared substructure never reach it, because the visited map resolves them. */
const maxCopyDepth = 10000

/* visitedKey identifies a container node: a map by its pointer, a slice by its backing array and length, and both by static type, since a defined type over map[string]any shares its header with the plain value yet is copied on another path. */
type visitedKey struct {
    pointer   uintptr
    length    int
    valueType reflect.Type
}

const mapLength = -1

var plainMapType = reflect.TypeOf(map[string]any(nil))
var plainSliceType = reflect.TypeOf([]any(nil))

func CopyStringMap[T any](input map[string]T) map[string]T {
    if nil == input {
        return make(map[string]T)
    }

    copied := make(map[string]T, len(input))

    for key, value := range input {
        copied[key] = value
    }

    return copied
}

func CopyAnyMap(source map[string]any) map[string]any {
    return copyAnyMapAtDepth(source, 0, map[visitedKey]any{})
}

func CopyAnySlice(source []any) []any {
    return copyAnySliceAtDepth(source, 0, map[visitedKey]any{})
}

/* CopyAnyValue copies one value the way CopyAnyMap copies a map: maps and slices are descended into, everything else is returned as-is. */
func CopyAnyValue(value any) any {
    return copyAnyValueAtDepth(value, 0, map[visitedKey]any{})
}

func copyAnyMapAtDepth(source map[string]any, depth int, visited map[visitedKey]any) map[string]any {
    if nil == source {
        return map[string]any{}
    }

    key := visitedKey{pointer: reflect.ValueOf(source).Pointer(), length: mapLength, valueType: plainMapType}
    if existing, seen := visited[key]; true == seen {
        return existing.(map[string]any)
    }

    copied := make(map[string]any, len(source))
    /* registered before the descent, so a cycle closes onto the copy */
    visited[key] = copied

    for sourceKey, value := range source {
        copied[sourceKey] = copyAnyValueAtDepth(value, depth, visited)
    }

    return copied
}

func copyAnySliceAtDepth(source []any, depth int, visited map[visitedKey]any) []any {
    if nil == source {
        return nil
    }

    if 0 < len(source) {
        key := visitedKey{pointer: reflect.ValueOf(source).Pointer(), length: len(source), valueType: plainSliceType}
        if existing, seen := visited[key]; true == seen {
            return existing.([]any)
        }

        copied := make([]any, len(source))
        visited[key] = copied

        for index, value := range source {
            copied[index] = copyAnyValueAtDepth(value, depth, visited)
        }

        return copied
    }

    return make([]any, 0)
}

func copyAnyValueAtDepth(value any, depth int, visited map[visitedKey]any) any {
    if depth >= maxCopyDepth {
        return value
    }

    switch typedValue := value.(type) {
    case map[string]any:
        return copyAnyMapAtDepth(typedValue, depth+1, visited)
    case []any:
        return copyAnySliceAtDepth(typedValue, depth+1, visited)
    }

    reflectedValue := reflect.ValueOf(value)

    switch reflectedValue.Kind() {
    case reflect.Slice:
        if true == reflectedValue.IsNil() {
            return value
        }

        key := visitedKey{pointer: reflectedValue.Pointer(), length: reflectedValue.Len(), valueType: reflectedValue.Type()}
        if 0 < reflectedValue.Len() {
            if existing, seen := visited[key]; true == seen {
                return existing
            }
        }

        copiedSlice := reflect.MakeSlice(reflectedValue.Type(), reflectedValue.Len(), reflectedValue.Len())
        if 0 < reflectedValue.Len() {
            visited[key] = copiedSlice.Interface()
        }

        /* a slice whose elements hold no reference, a []byte among them, is copied in one move */
        if false == typeHoldsReference(reflectedValue.Type().Elem()) {
            reflect.Copy(copiedSlice, reflectedValue)

            return copiedSlice.Interface()
        }

        for index := 0; index < reflectedValue.Len(); index++ {
            copiedElement := copyAnyValueAtDepth(reflectedValue.Index(index).Interface(), depth+1, visited)
            if nil == copiedElement {
                copiedSlice.Index(index).Set(reflect.Zero(reflectedValue.Type().Elem()))

                continue
            }

            copiedSlice.Index(index).Set(reflect.ValueOf(copiedElement))
        }

        return copiedSlice.Interface()
    case reflect.Map:
        if true == reflectedValue.IsNil() {
            return value
        }

        key := visitedKey{pointer: reflectedValue.Pointer(), length: mapLength, valueType: reflectedValue.Type()}
        if existing, seen := visited[key]; true == seen {
            return existing
        }

        copiedMap := reflect.MakeMapWithSize(reflectedValue.Type(), reflectedValue.Len())
        visited[key] = copiedMap.Interface()

        iterator := reflectedValue.MapRange()
        for true == iterator.Next() {
            copiedElement := copyAnyValueAtDepth(iterator.Value().Interface(), depth+1, visited)
            if nil == copiedElement {
                copiedMap.SetMapIndex(iterator.Key(), reflect.Zero(reflectedValue.Type().Elem()))

                continue
            }

            copiedMap.SetMapIndex(iterator.Key(), reflect.ValueOf(copiedElement))
        }

        return copiedMap.Interface()
    }

    /* every other kind is returned as-is: the copy descends into maps and slices only */
    return value
}

/* typeHoldsReference answers whether a value of the type can reach memory a copy would share: a scalar, a string and an array or a struct of them cannot */
func typeHoldsReference(valueType reflect.Type) bool {
    switch valueType.Kind() {
    case reflect.Bool, reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64, reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr, reflect.Float32, reflect.Float64, reflect.Complex64, reflect.Complex128, reflect.String:
        return false
    case reflect.Array:
        return typeHoldsReference(valueType.Elem())
    case reflect.Struct:
        for fieldIndex := 0; fieldIndex < valueType.NumField(); fieldIndex = fieldIndex + 1 {
            if true == typeHoldsReference(valueType.Field(fieldIndex).Type) {
                return true
            }
        }

        return false
    }

    return true
}
