package exactjson

import (
    "bytes"
    "encoding"
    "encoding/json"
    "fmt"
    "reflect"
    "strconv"
    "strings"
    "sync"

    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
)

/* MaximumDepth bounds the objects and arrays nested in one payload the exact decoding walks, so a hostile payload cannot make the walk reparse it once per level */
const MaximumDepth = 512

var (
    jsonUnmarshalerType = reflect.TypeOf((*json.Unmarshaler)(nil)).Elem()
    textUnmarshalerType = reflect.TypeOf((*encoding.TextUnmarshaler)(nil)).Elem()

    structFieldsCache sync.Map
)

/* Decode decodes payload into target the way json.Unmarshal does, except that an object key decoded into a struct must equal the field's json name exactly: a key spelled with another case, which json.Unmarshal would match, is ignored like an unknown key. A map keeps every key, and a type that decodes itself (json.Unmarshaler, encoding.TextUnmarshaler) receives its value untouched. */
func Decode(payload []byte, target any) error {
    targetValue := reflect.ValueOf(target)
    if nil == target || reflect.Pointer != targetValue.Kind() || true == targetValue.IsNil() {
        return exception.NewError("the exact json target must be a non-nil pointer", nil, nil)
    }

    cleaned, cleanErr := clean(payload, targetValue.Type().Elem(), 0)
    if nil != cleanErr {
        return cleanErr
    }

    return json.Unmarshal(cleaned, target)
}

/* DecodeObject decodes an object already split into its top-level keys into target, under the rule of Decode; the caller that read a key of its own, a marker say, does not split the payload twice */
func DecodeObject(object map[string]json.RawMessage, target any) error {
    targetValue := reflect.ValueOf(target)
    if nil == target || reflect.Pointer != targetValue.Kind() || true == targetValue.IsNil() {
        return exception.NewError("the exact json target must be a non-nil pointer", nil, nil)
    }

    cleaned, cleanErr := cleanObject(object, targetValue.Type().Elem(), 0)
    if nil != cleanErr {
        return cleanErr
    }

    return json.Unmarshal(cleaned, target)
}

/* SplitObject answers the top-level keys of a json object; a payload that is not one is refused */
func SplitObject(payload []byte) (map[string]json.RawMessage, error) {
    if '{' != firstByte(payload) {
        return nil, exception.NewError("the payload is not a json object", nil, nil)
    }

    object := map[string]json.RawMessage{}
    if unmarshalErr := json.Unmarshal(payload, &object); nil != unmarshalErr {
        return nil, unmarshalErr
    }

    return object, nil
}

/* EncodeMarked encodes value, which must encode as a json object, with markerKey set to version before its own keys; a value that already carries markerKey is refused, so the marker is never written twice */
func EncodeMarked(value any, markerKey string, version int) ([]byte, error) {
    encoded, marshalErr := json.Marshal(value)
    if nil != marshalErr {
        return nil, marshalErr
    }

    object, splitErr := SplitObject(encoded)
    if nil != splitErr {
        return nil, exception.NewError(
            "a marked payload must encode as a json object",
            exceptioncontract.Context{"type": fmt.Sprintf("%T", value)},
            splitErr,
        )
    }

    if _, carried := object[markerKey]; true == carried {
        return nil, exception.NewError(
            "a marked payload must not carry the marker key itself",
            exceptioncontract.Context{"type": fmt.Sprintf("%T", value), "key": markerKey},
            nil,
        )
    }

    marker, _ := json.Marshal(markerKey)

    var buffer bytes.Buffer
    buffer.Grow(len(encoded) + len(marker) + 24)
    buffer.WriteByte('{')
    buffer.Write(marker)
    buffer.WriteByte(':')
    buffer.WriteString(strconv.Itoa(version))
    if 0 < len(object) {
        buffer.WriteByte(',')
        buffer.Write(bytes.TrimSpace(encoded)[1:])
    } else {
        buffer.WriteByte('}')
    }

    return buffer.Bytes(), nil
}

/* ReadMarker answers the version markerKey carries in an object, false when the key is absent; a marker that is not a json integer is refused */
func ReadMarker(object map[string]json.RawMessage, markerKey string) (int, bool, error) {
    raw, carried := object[markerKey]
    if false == carried {
        return 0, false, nil
    }

    version, parseErr := strconv.Atoi(string(bytes.TrimSpace(raw)))
    if nil != parseErr {
        return 0, true, exception.NewError(
            "the format marker is not an integer",
            exceptioncontract.Context{"key": markerKey},
            parseErr,
        )
    }

    return version, true, nil
}

func clean(raw []byte, targetType reflect.Type, depth int) ([]byte, error) {
    for reflect.Pointer == targetType.Kind() {
        if true == decodesItself(targetType) {
            return raw, nil
        }
        targetType = targetType.Elem()
    }

    if true == decodesItself(targetType) {
        return raw, nil
    }

    switch targetType.Kind() {
    case reflect.Struct:
        if '{' != firstByte(raw) {
            return raw, nil
        }

        object := map[string]json.RawMessage{}
        if unmarshalErr := json.Unmarshal(raw, &object); nil != unmarshalErr {
            return nil, unmarshalErr
        }

        return cleanObject(object, targetType, depth)
    case reflect.Map:
        if '{' != firstByte(raw) {
            return raw, nil
        }

        if MaximumDepth <= depth {
            return nil, tooDeep()
        }

        object := map[string]json.RawMessage{}
        if unmarshalErr := json.Unmarshal(raw, &object); nil != unmarshalErr {
            return nil, unmarshalErr
        }

        for key, value := range object {
            cleanedValue, cleanErr := clean(value, targetType.Elem(), depth+1)
            if nil != cleanErr {
                return nil, cleanErr
            }
            object[key] = cleanedValue
        }

        return json.Marshal(object)
    case reflect.Slice, reflect.Array:
        if '[' != firstByte(raw) {
            return raw, nil
        }

        if MaximumDepth <= depth {
            return nil, tooDeep()
        }

        var elements []json.RawMessage
        if unmarshalErr := json.Unmarshal(raw, &elements); nil != unmarshalErr {
            return nil, unmarshalErr
        }

        for index, element := range elements {
            cleanedElement, cleanErr := clean(element, targetType.Elem(), depth+1)
            if nil != cleanErr {
                return nil, cleanErr
            }
            elements[index] = cleanedElement
        }

        return json.Marshal(elements)
    default:
        return raw, nil
    }
}

func cleanObject(object map[string]json.RawMessage, structType reflect.Type, depth int) ([]byte, error) {
    for reflect.Pointer == structType.Kind() {
        structType = structType.Elem()
    }

    if reflect.Struct != structType.Kind() || true == decodesItself(structType) {
        return json.Marshal(object)
    }

    if MaximumDepth <= depth {
        return nil, tooDeep()
    }

    fields := structFields(structType)
    kept := make(map[string]json.RawMessage, len(object))
    for key, value := range object {
        fieldType, known := fields[key]
        if false == known {
            continue
        }

        cleanedValue, cleanErr := clean(value, fieldType, depth+1)
        if nil != cleanErr {
            return nil, cleanErr
        }
        kept[key] = cleanedValue
    }

    return json.Marshal(kept)
}

func decodesItself(targetType reflect.Type) bool {
    if true == targetType.Implements(jsonUnmarshalerType) || true == targetType.Implements(textUnmarshalerType) {
        return true
    }

    if reflect.Pointer != targetType.Kind() {
        pointerType := reflect.PointerTo(targetType)

        return true == pointerType.Implements(jsonUnmarshalerType) || true == pointerType.Implements(textUnmarshalerType)
    }

    return false
}

type structField struct {
    name      string
    fieldType reflect.Type
    depth     int
    tagged    bool
}

/* structFields answers the json names encoding/json decodes into a struct, with the type each decodes as: the exported fields under their tag name or their Go name, the fields of an embedded struct promoted unless a shallower field or a tagged one at the same depth takes the name, and a name two untagged fields share at the same depth dropped, as encoding/json drops it */
func structFields(structType reflect.Type) map[string]reflect.Type {
    if cached, found := structFieldsCache.Load(structType); true == found {
        return cached.(map[string]reflect.Type)
    }

    collected := map[string][]structField{}
    collectStructFields(structType, 0, map[reflect.Type]bool{}, collected)

    fields := make(map[string]reflect.Type, len(collected))
    for name, candidates := range collected {
        dominant, found := dominantField(candidates)
        if true == found {
            fields[name] = dominant.fieldType
        }
    }

    structFieldsCache.Store(structType, fields)

    return fields
}

func collectStructFields(structType reflect.Type, depth int, visiting map[reflect.Type]bool, collected map[string][]structField) {
    if true == visiting[structType] {
        return
    }
    visiting[structType] = true
    defer delete(visiting, structType)

    for index := 0; index < structType.NumField(); index++ {
        field := structType.Field(index)
        tag := field.Tag.Get("json")
        if "-" == tag {
            continue
        }

        name, _, _ := strings.Cut(tag, ",")
        tagged := "" != name

        if true == field.Anonymous {
            embeddedType := field.Type
            if reflect.Pointer == embeddedType.Kind() {
                embeddedType = embeddedType.Elem()
            }

            if false == tagged && reflect.Struct == embeddedType.Kind() {
                collectStructFields(embeddedType, depth+1, visiting, collected)
                continue
            }

            if false == field.IsExported() {
                continue
            }
        } else if false == field.IsExported() {
            continue
        }

        if false == tagged {
            name = field.Name
        }

        collected[name] = append(collected[name], structField{
            name:      name,
            fieldType: field.Type,
            depth:     depth,
            tagged:    tagged,
        })
    }
}

func dominantField(candidates []structField) (structField, bool) {
    shallowest := candidates[0].depth
    for _, candidate := range candidates[1:] {
        if candidate.depth < shallowest {
            shallowest = candidate.depth
        }
    }

    var atDepth []structField
    for _, candidate := range candidates {
        if shallowest == candidate.depth {
            atDepth = append(atDepth, candidate)
        }
    }

    if 1 == len(atDepth) {
        return atDepth[0], true
    }

    var tagged []structField
    for _, candidate := range atDepth {
        if true == candidate.tagged {
            tagged = append(tagged, candidate)
        }
    }

    if 1 == len(tagged) {
        return tagged[0], true
    }

    return structField{}, false
}

func firstByte(raw []byte) byte {
    trimmed := bytes.TrimLeft(raw, " \t\r\n")
    if 0 == len(trimmed) {
        return 0
    }

    return trimmed[0]
}

func tooDeep() error {
    return exception.NewError(
        "the payload nests deeper than the exact json decoding admits",
        exceptioncontract.Context{"maximumDepth": MaximumDepth},
        nil,
    )
}
