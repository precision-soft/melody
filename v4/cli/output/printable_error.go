package output

import (
    "bytes"
    "encoding"
    "encoding/json"
    "fmt"
    "reflect"
    "sort"
    "strconv"

    "github.com/precision-soft/melody/v4/exception"
    "github.com/precision-soft/melody/v4/internal"
)

/* printableError answers a copy whose texts hold no url or dsn password and, for the json formats, whose details the encoder takes: one refused detail would lose the whole document */
func printableError(reported *Error, isJson bool) *Error {
    if nil == reported {
        return nil
    }

    printable := *reported
    printable.Message = internal.RedactUrlUserInfoInText(reported.Message)
    printable.Details = printableDetails(reported.Details, isJson)

    if nil != reported.Cause {
        printable.Cause = &ErrorCause{
            Message: internal.RedactUrlUserInfoInText(reported.Cause.Message),
            Details: printableDetails(reported.Cause.Details, isJson),
        }
    }

    return &printable
}

func printableDetails(details map[string]any, isJson bool) map[string]any {
    if nil == details {
        return nil
    }

    walk := &detailWalk{isJson: isJson, onPath: map[detailAddress]struct{}{}, seen: map[detailAddress]struct{}{}, budget: maximumDetailValues}

    return walk.printableMap(reflect.ValueOf(details), 0)
}

/* maximumDetailDepth ends a walk no reader follows, well before the stack does */
const maximumDetailDepth = 100

/* maximumDetailValues ends a walk over values that share one another, whose paths multiply; a container met for the first time adds its own length, so a long list is printed whole and its rows may share a value */
const maximumDetailValues = 10000

/* an array has no address to be known by, and one of interfaces can hold the same arrays again at every level */
func holdsInterfaces(arrayType reflect.Type) bool {
    element := arrayType.Elem()
    for reflect.Array == element.Kind() {
        element = element.Elem()
    }

    return reflect.Interface == element.Kind()
}

type detailAddress struct {
    pointer uintptr
    length  int
}

type detailWalk struct {
    isJson bool
    onPath map[detailAddress]struct{}
    seen   map[detailAddress]struct{}
    budget int
}

func (instance *detailWalk) printable(value any, depth int) (printable any) {
    defer func() {
        if nil != recover() {
            printable = fmt.Sprintf("<%T cannot be printed>", value)
        }
    }()

    if nil == value {
        return nil
    }

    if maximumDetailDepth <= depth {
        return "<depth limit>"
    }

    if text, isText := value.(string); true == isText {
        return internal.RedactUrlUserInfoInText(text)
    }

    _, isMarshaler := value.(json.Marshaler)

    if errorValue, isError := value.(error); true == isError {
        if true == exception.IsNil(errorValue) {
            return nil
        }

        if false == isMarshaler {
            return internal.RedactUrlUserInfoInText(errorValue.Error())
        }
    }

    if _, isStringer := value.(fmt.Stringer); true == isStringer && false == instance.isJson {
        return instance.printableLeaf(value)
    }

    if _, isTextMarshaler := value.(encoding.TextMarshaler); true == isMarshaler || true == isTextMarshaler {
        return instance.printableLeaf(value)
    }

    reflected := reflect.ValueOf(value)
    switch reflected.Kind() {
    case reflect.Map, reflect.Slice:
        if true == reflected.IsNil() || (reflect.Slice == reflected.Kind() && reflect.Uint8 == reflected.Type().Elem().Kind()) {
            return value
        }

        if 0 < reflected.Len() {
            address := detailAddress{pointer: reflected.Pointer(), length: reflected.Len()}
            if _, isOnPath := instance.onPath[address]; true == isOnPath {
                return "<cycle>"
            }

            if _, isSeen := instance.seen[address]; true == isSeen {
                instance.budget -= 1 + reflected.Len()
                if 0 > instance.budget {
                    return "<size limit>"
                }
            } else {
                instance.budget += 1 + reflected.Len()
            }
            instance.seen[address] = struct{}{}

            instance.onPath[address] = struct{}{}
            defer delete(instance.onPath, address)
        }

        if reflect.Slice == reflected.Kind() {
            return instance.printableList(reflected, depth)
        }

        return instance.printableMap(reflected, depth)
    case reflect.Array:
        if true == holdsInterfaces(reflected.Type()) {
            instance.budget -= 1 + reflected.Len()
            if 0 > instance.budget {
                return "<size limit>"
            }
        }

        return instance.printableList(reflected, depth)
    default:
        return instance.printableLeaf(value)
    }
}

/* two keys that differ only in what is withheld stay two entries, in the order of what they were */
func (instance *detailWalk) printableMap(reflected reflect.Value, depth int) map[string]any {
    keys := reflected.MapKeys()
    textByKey := make(map[int]string, len(keys))
    order := make([]int, 0, len(keys))
    for index, key := range keys {
        textByKey[index] = instance.keyText(key)
        order = append(order, index)
    }

    sort.Slice(order, func(left int, right int) bool { return textByKey[order[left]] < textByKey[order[right]] })

    printable := make(map[string]any, len(keys))
    for _, index := range order {
        redacted := internal.RedactUrlUserInfoInText(textByKey[index])
        name := redacted
        for suffix := 2; ; suffix++ {
            if _, isTaken := printable[name]; false == isTaken {
                break
            }

            name = fmt.Sprintf("%s (%d)", redacted, suffix)
        }

        printable[name] = instance.printable(reflected.MapIndex(keys[index]).Interface(), depth+1)
    }

    return printable
}

/* keyText names a key as the encoder does under the json formats, and as it prints otherwise */
func (instance *detailWalk) keyText(key reflect.Value) string {
    if reflect.String == key.Kind() {
        return key.String()
    }

    if true == instance.isJson {
        if textMarshaler, isTextMarshaler := key.Interface().(encoding.TextMarshaler); true == isTextMarshaler {
            if encoded, marshalErr := textMarshaler.MarshalText(); nil == marshalErr {
                return string(encoded)
            }
        }

        if true == key.CanInt() {
            return strconv.FormatInt(key.Int(), 10)
        }

        if true == key.CanUint() {
            return strconv.FormatUint(key.Uint(), 10)
        }
    }

    return fmt.Sprint(key.Interface())
}

func (instance *detailWalk) printableList(reflected reflect.Value, depth int) []any {
    list := make([]any, 0, reflected.Len())
    for index := 0; index < reflected.Len(); index++ {
        list = append(list, instance.printable(reflected.Index(index).Interface(), depth+1))
    }

    return list
}

/* encoded before it is printed: the encoder refuses a value that holds itself, which the text form would follow until the stack ends */
func (instance *detailWalk) printableLeaf(value any) any {
    encoded, marshalErr := json.Marshal(value)
    if nil != marshalErr {
        switch reflect.ValueOf(value).Kind() {
        case reflect.Float32, reflect.Float64, reflect.Complex64, reflect.Complex128:
            return fmt.Sprint(value)
        }

        return fmt.Sprintf("<%T cannot be encoded>", value)
    }

    if false == instance.isJson {
        text := fmt.Sprint(value)
        if redacted := internal.RedactUrlUserInfoInText(text); redacted != text {
            return redacted
        }

        return value
    }

    var decoded any
    decoder := json.NewDecoder(bytes.NewReader(encoded))
    decoder.UseNumber()
    if decodeErr := decoder.Decode(&decoded); nil != decodeErr {
        return value
    }

    redacted, changed := redactedLeaves(decoded)
    if false == changed {
        return value
    }

    return redacted
}

func redactedLeaves(value any) (any, bool) {
    switch typed := value.(type) {
    case string:
        redacted := internal.RedactUrlUserInfoInText(typed)

        return redacted, redacted != typed
    case map[string]any:
        changed := false
        redactedMap := make(map[string]any, len(typed))
        for key, item := range typed {
            redactedKey := internal.RedactUrlUserInfoInText(key)
            redacted, itemChanged := redactedLeaves(item)
            redactedMap[redactedKey] = redacted
            changed = changed || itemChanged || redactedKey != key
        }

        return redactedMap, changed
    case []any:
        changed := false
        for index, item := range typed {
            redacted, itemChanged := redactedLeaves(item)
            typed[index] = redacted
            changed = changed || itemChanged
        }

        return typed, changed
    default:
        return value, false
    }
}
