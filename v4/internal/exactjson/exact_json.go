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
    "unicode"

    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
)

var (
    jsonUnmarshalerType = reflect.TypeOf((*json.Unmarshaler)(nil)).Elem()
    textUnmarshalerType = reflect.TypeOf((*encoding.TextUnmarshaler)(nil)).Elem()

    structFieldsCache sync.Map
)

/* Decode decodes payload into target the way json.Unmarshal does, except that an object key decoded into a struct field must equal the field's json name exactly: a key spelled with another case, which json.Unmarshal would match, is left out like an unknown key. The payload is walked once beside the target's types and the values it already holds, an interface holding a pointer followed as json.Unmarshal follows it, and json.Unmarshal reads the kept members as they were written: a map keeps every key, a repeated key keeps every occurrence in its order, and a value a type decodes itself (json.Unmarshaler, encoding.TextUnmarshaler, json.RawMessage) receives its original bytes. A malformed payload answers json.Unmarshal's own error. */
func Decode(payload []byte, target any) error {
    targetValue := reflect.ValueOf(target)
    if nil == target || reflect.Pointer != targetValue.Kind() || true == targetValue.IsNil() {
        return exception.NewError("the exact json target must be a non-nil pointer", nil, nil)
    }

    if false == json.Valid(payload) {
        return json.Unmarshal(payload, target)
    }

    walker := &exactWalker{input: payload, output: make([]byte, 0, len(payload))}
    walker.value(targetValue.Type().Elem(), targetValue.Elem())

    return json.Unmarshal(walker.output, target)
}

/* EncodeMarked encodes value, which must encode as a json object, with markerKey set to version before its own keys; a value that already carries markerKey is refused, so the marker is never written twice */
func EncodeMarked(value any, markerKey string, version int) ([]byte, error) {
    encoded, marshalErr := json.Marshal(value)
    if nil != marshalErr {
        return nil, marshalErr
    }

    keys, keysErr := TopLevelKeys(encoded)
    if nil != keysErr {
        return nil, exception.NewError(
            "a marked payload must encode as a json object",
            exceptioncontract.Context{"type": fmt.Sprintf("%T", value)},
            keysErr,
        )
    }

    for _, key := range keys {
        if markerKey == key {
            return nil, exception.NewError(
                "a marked payload must not carry the marker key itself",
                exceptioncontract.Context{"type": fmt.Sprintf("%T", value), "key": markerKey},
                nil,
            )
        }
    }

    marker, _ := json.Marshal(markerKey)

    var buffer bytes.Buffer
    buffer.Grow(len(encoded) + len(marker) + 24)
    buffer.WriteByte('{')
    buffer.Write(marker)
    buffer.WriteByte(':')
    buffer.WriteString(strconv.Itoa(version))
    if 0 < len(keys) {
        buffer.WriteByte(',')
    }
    buffer.Write(bytes.TrimSpace(encoded)[1:])

    return buffer.Bytes(), nil
}

/* ReadMarker answers the version markerKey carries at the top level of a json object, false when the key is absent; a payload that is not an object, a marker that is not a json integer and a marker written twice are refused */
func ReadMarker(payload []byte, markerKey string) (int, bool, error) {
    members, membersErr := topLevelMembers(payload)
    if nil != membersErr {
        return 0, false, membersErr
    }

    version := 0
    marked := false
    for _, member := range members {
        if markerKey != member.key {
            continue
        }

        if true == marked {
            return 0, true, exception.NewError("the format marker is written twice", exceptioncontract.Context{"key": markerKey}, nil)
        }
        marked = true

        parsed, parseErr := strconv.Atoi(string(member.value))
        if nil != parseErr {
            return 0, true, exception.NewError("the format marker is not an integer", exceptioncontract.Context{"key": markerKey}, parseErr)
        }
        version = parsed
    }

    return version, marked, nil
}

/* TopLevelKeys answers the keys of a json object in their order, a repeated key as often as it is written; a payload that is not an object is refused */
func TopLevelKeys(payload []byte) ([]string, error) {
    members, membersErr := topLevelMembers(payload)
    if nil != membersErr {
        return nil, membersErr
    }

    keys := make([]string, 0, len(members))
    for _, member := range members {
        keys = append(keys, member.key)
    }

    return keys, nil
}

type objectMember struct {
    key   string
    value []byte
}

func topLevelMembers(payload []byte) ([]objectMember, error) {
    if false == json.Valid(payload) {
        var discarded any

        return nil, exception.NewError("the payload is not valid json", nil, json.Unmarshal(payload, &discarded))
    }

    walker := &exactWalker{input: payload}
    walker.skipSpace()
    if '{' != walker.input[walker.position] {
        return nil, exception.NewError("the payload is not a json object", nil, nil)
    }

    members := []objectMember{}
    walker.position++
    for {
        walker.skipSpace()
        if '}' == walker.input[walker.position] {
            return members, nil
        }

        keyStart := walker.position
        walker.skipString()
        key := unquoteKey(walker.input[keyStart:walker.position])
        walker.skipSpace()
        walker.position++
        walker.skipSpace()

        valueStart := walker.position
        walker.skipValue()
        members = append(members, objectMember{key: key, value: walker.input[valueStart:walker.position]})

        walker.skipSpace()
        if ',' == walker.input[walker.position] {
            walker.position++
        }
    }
}

/* exactWalker copies a valid json document member by member, leaving out the struct members whose key is no field's exact name; it never reparses what it copied, so its cost is the document's length */
type exactWalker struct {
    input    []byte
    position int
    output   []byte
}

func (instance *exactWalker) value(targetType reflect.Type, targetValue reflect.Value) {
    instance.skipSpace()

    if 'n' == instance.input[instance.position] {
        instance.copyValue()

        return
    }

    for {
        if true == decodesItself(targetType) {
            instance.copyValue()

            return
        }

        if reflect.Pointer == targetType.Kind() {
            if true == targetValue.IsValid() && false == targetValue.IsNil() {
                targetValue = targetValue.Elem()
            } else {
                targetValue = reflect.Value{}
            }
            targetType = targetType.Elem()

            continue
        }

        /* json.Unmarshal decodes into the pointer a non-nil interface already holds */
        if reflect.Interface == targetType.Kind() {
            if true == targetValue.IsValid() && false == targetValue.IsNil() {
                held := targetValue.Elem()
                if reflect.Pointer == held.Kind() && false == held.IsNil() {
                    targetType = held.Type()
                    targetValue = held

                    continue
                }
            }

            instance.copyValue()

            return
        }

        break
    }

    switch targetType.Kind() {
    case reflect.Struct:
        if '{' != instance.input[instance.position] {
            instance.copyValue()

            return
        }

        instance.structObject(targetType, targetValue)
    case reflect.Map:
        if '{' != instance.input[instance.position] {
            instance.copyValue()

            return
        }

        instance.mapObject(targetType)
    case reflect.Slice, reflect.Array:
        if '[' != instance.input[instance.position] {
            instance.copyValue()

            return
        }

        instance.array(targetType, targetValue)
    default:
        instance.copyValue()
    }
}

func (instance *exactWalker) structObject(structType reflect.Type, structValue reflect.Value) {
    fields := structFields(structType)

    instance.output = append(instance.output, '{')
    instance.position++
    first := true

    for {
        instance.skipSpace()
        if '}' == instance.input[instance.position] {
            instance.position++
            instance.output = append(instance.output, '}')

            return
        }

        keyStart := instance.position
        instance.skipString()
        keyEnd := instance.position
        instance.skipSpace()
        instance.position++

        field, known := fields[unquoteKey(instance.input[keyStart:keyEnd])]
        if true == known {
            if false == first {
                instance.output = append(instance.output, ',')
            }
            first = false

            instance.output = append(instance.output, instance.input[keyStart:keyEnd]...)
            instance.output = append(instance.output, ':')

            fieldValue := reflect.Value{}
            if true == structValue.IsValid() {
                if reached, reachErr := structValue.FieldByIndexErr(field.index); nil == reachErr {
                    fieldValue = reached
                }
            }

            instance.value(field.fieldType, fieldValue)
        } else {
            instance.skipSpace()
            instance.skipValue()
        }

        instance.skipSpace()
        if ',' == instance.input[instance.position] {
            instance.position++
        }
    }
}

/* json.Unmarshal decodes every map element into a fresh value, so no held value guides the walk below a map */
func (instance *exactWalker) mapObject(mapType reflect.Type) {
    instance.output = append(instance.output, '{')
    instance.position++
    first := true

    for {
        instance.skipSpace()
        if '}' == instance.input[instance.position] {
            instance.position++
            instance.output = append(instance.output, '}')

            return
        }

        if false == first {
            instance.output = append(instance.output, ',')
        }
        first = false

        keyStart := instance.position
        instance.skipString()
        instance.output = append(instance.output, instance.input[keyStart:instance.position]...)
        instance.output = append(instance.output, ':')
        instance.skipSpace()
        instance.position++

        instance.value(mapType.Elem(), reflect.Value{})

        instance.skipSpace()
        if ',' == instance.input[instance.position] {
            instance.position++
        }
    }
}

/* json.Unmarshal decodes an element of a slice or an array into the element already there */
func (instance *exactWalker) array(arrayType reflect.Type, arrayValue reflect.Value) {
    instance.output = append(instance.output, '[')
    instance.position++
    index := 0

    for {
        instance.skipSpace()
        if ']' == instance.input[instance.position] {
            instance.position++
            instance.output = append(instance.output, ']')

            return
        }

        if 0 < index {
            instance.output = append(instance.output, ',')
        }

        elementValue := reflect.Value{}
        if true == arrayValue.IsValid() && index < arrayValue.Len() {
            elementValue = arrayValue.Index(index)
        }

        instance.value(arrayType.Elem(), elementValue)
        index++

        instance.skipSpace()
        if ',' == instance.input[instance.position] {
            instance.position++
        }
    }
}

func (instance *exactWalker) copyValue() {
    start := instance.position
    instance.skipValue()
    instance.output = append(instance.output, instance.input[start:instance.position]...)
}

func (instance *exactWalker) skipSpace() {
    for instance.position < len(instance.input) {
        switch instance.input[instance.position] {
        case ' ', '\t', '\r', '\n':
            instance.position++
        default:
            return
        }
    }
}

/* the document is valid json, checked before any walk, so a value ends where its brackets balance */
func (instance *exactWalker) skipValue() {
    switch instance.input[instance.position] {
    case '"':
        instance.skipString()
    case '{', '[':
        depth := 0
        for {
            switch instance.input[instance.position] {
            case '"':
                instance.skipString()

                continue
            case '{', '[':
                depth++
            case '}', ']':
                depth--
            }
            instance.position++

            if 0 == depth {
                return
            }
        }
    default:
        for instance.position < len(instance.input) {
            switch instance.input[instance.position] {
            case ',', '}', ']', ' ', '\t', '\r', '\n':
                return
            }
            instance.position++
        }
    }
}

func (instance *exactWalker) skipString() {
    instance.position++
    for {
        switch instance.input[instance.position] {
        case '\\':
            instance.position += 2
        case '"':
            instance.position++

            return
        default:
            instance.position++
        }
    }
}

/* the key as json.Unmarshal compares it, its escapes resolved */
func unquoteKey(quoted []byte) string {
    if -1 == bytes.IndexByte(quoted, '\\') {
        return string(quoted[1 : len(quoted)-1])
    }

    var key string
    _ = json.Unmarshal(quoted, &key)

    return key
}

func decodesItself(targetType reflect.Type) bool {
    if true == targetType.Implements(jsonUnmarshalerType) || true == targetType.Implements(textUnmarshalerType) {
        return true
    }

    if reflect.Pointer != targetType.Kind() && reflect.Interface != targetType.Kind() {
        pointerType := reflect.PointerTo(targetType)

        return true == pointerType.Implements(jsonUnmarshalerType) || true == pointerType.Implements(textUnmarshalerType)
    }

    return false
}

type structField struct {
    name      string
    fieldType reflect.Type
    index     []int
    tagged    bool
}

/* structFields answers the json names encoding/json decodes into a struct, by encoding/json's own rules: an exported field, or an unexported embedded struct, under its valid tag name or its Go name; the fields of an untagged embedded struct promoted; the shallowest field taking a name, a tagged one winning at the same depth, and a name two fields share otherwise dropped */
func structFields(structType reflect.Type) map[string]structField {
    if cached, found := structFieldsCache.Load(structType); true == found {
        return cached.(map[string]structField)
    }

    collected := map[string][]structField{}
    collectStructFields(structType, nil, map[reflect.Type]bool{}, collected)

    fields := make(map[string]structField, len(collected))
    for name, candidates := range collected {
        if dominant, found := dominantField(candidates); true == found {
            fields[name] = dominant
        }
    }

    structFieldsCache.Store(structType, fields)

    return fields
}

func collectStructFields(structType reflect.Type, parentIndex []int, visiting map[reflect.Type]bool, collected map[string][]structField) {
    if true == visiting[structType] {
        return
    }
    visiting[structType] = true
    defer delete(visiting, structType)

    for position := 0; position < structType.NumField(); position++ {
        field := structType.Field(position)

        fieldType := field.Type
        if true == field.Anonymous && reflect.Pointer == fieldType.Kind() {
            fieldType = fieldType.Elem()
        }

        if true == field.Anonymous {
            if false == field.IsExported() && reflect.Struct != fieldType.Kind() {
                continue
            }
        } else if false == field.IsExported() {
            continue
        }

        tag := field.Tag.Get("json")
        if "-" == tag {
            continue
        }

        name, _, _ := strings.Cut(tag, ",")
        if false == isValidTagName(name) {
            name = ""
        }

        index := make([]int, len(parentIndex)+1)
        copy(index, parentIndex)
        index[len(parentIndex)] = position

        if "" == name && true == field.Anonymous && reflect.Struct == fieldType.Kind() {
            collectStructFields(fieldType, index, visiting, collected)

            continue
        }

        tagged := "" != name
        if false == tagged {
            name = field.Name
        }

        collected[name] = append(collected[name], structField{
            name:      name,
            fieldType: field.Type,
            index:     index,
            tagged:    tagged,
        })
    }
}

func dominantField(candidates []structField) (structField, bool) {
    shallowest := len(candidates[0].index)
    for _, candidate := range candidates[1:] {
        if len(candidate.index) < shallowest {
            shallowest = len(candidate.index)
        }
    }

    var atDepth []structField
    for _, candidate := range candidates {
        if shallowest == len(candidate.index) {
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

/* isValidTagName is encoding/json's rule for a tag name; a name it refuses leaves the field under its Go name */
func isValidTagName(name string) bool {
    if "" == name {
        return false
    }

    for _, character := range name {
        switch {
        case true == strings.ContainsRune("!#$%&()*+-./:;<=>?@[]^_{|}~ ", character):
        case false == unicode.IsLetter(character) && false == unicode.IsDigit(character):
            return false
        }
    }

    return true
}
