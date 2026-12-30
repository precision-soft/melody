package exactjson

import (
    "bytes"
    "encoding"
    "encoding/json"
    "fmt"
    "reflect"
    "slices"
    "sort"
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

    structMembersCache sync.Map
)

/* Decode decodes payload into target the way json.Unmarshal does, except that an object key decoded into a struct field must equal the field's json name exactly: a key spelled with another case, which json.Unmarshal would match, is left out like an unknown key. The payload is walked once beside the target's types and the values it already holds, an interface holding a pointer followed as json.Unmarshal follows it, and json.Unmarshal reads the kept members as they were written: a map keeps every key, a repeated key keeps every occurrence in its order, and a value a type decodes itself (json.Unmarshaler, encoding.TextUnmarshaler, json.RawMessage) receives its original bytes. A repeated key is judged against the value the target held before the decoding, not the one an earlier occurrence left. A malformed payload answers json.Unmarshal's own error; a type error's offset counts in the kept members, not in the payload. */
func Decode(payload []byte, target any) error {
    targetValue := reflect.ValueOf(target)
    if nil == target || reflect.Pointer != targetValue.Kind() || true == targetValue.IsNil() {
        return exception.NewError("the exact json target must be a non-nil pointer", nil, nil)
    }

    if false == json.Valid(payload) {
        return json.Unmarshal(payload, target)
    }

    walker := &exactWalker{input: payload, output: make([]byte, 0, len(payload))}
    walker.value(targetValue.Type(), targetValue)
    if "" != walker.refusal {
        return exception.NewError(walker.refusal, exceptioncontract.Context{"type": targetValue.Type().String()}, nil)
    }

    if true == walker.fillsFallback {
        return unmarshalByExactNames(walker.output, target)
    }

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

/* maximumFollowedIndirections bounds the pointers and interfaces one value is followed through, a target followed past them holding itself */
const maximumFollowedIndirections = 64

/* exactWalker copies a valid json document member by member, leaving out the struct members whose key is no field's exact name; it never reparses what it copied, so its cost is the document's length */
type exactWalker struct {
    input    []byte
    position int
    output   []byte

    /* why the target cannot be decoded into */
    refusal string

    /* a kept member belongs to an embedded map or raw value, though a field's name may equal its key in another case */
    fillsFallback bool
}

func (instance *exactWalker) value(targetType reflect.Type, targetValue reflect.Value) {
    instance.skipSpace()

    if 'n' == instance.input[instance.position] {
        instance.copyValue()

        return
    }

    /* a target can hold an interface that points back at itself */
    for followed := 0; ; followed++ {
        if maximumFollowedIndirections < followed {
            /* encoding/json of Go 1.27 follows such a target until the stack is gone, which no recover reaches */
            instance.refusal = "the exact json target must not hold itself"
            instance.copyValue()

            return
        }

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
    members := structMembersOf(structType)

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

        key := unquoteKey(instance.input[keyStart:keyEnd])
        memberType, memberValue, known := members.member(key, structValue)
        if true == known {
            if _, named := members.fields[key]; false == named {
                instance.fillsFallback = true
            }

            if false == first {
                instance.output = append(instance.output, ',')
            }
            first = false

            instance.output = append(instance.output, instance.input[keyStart:keyEnd]...)
            instance.output = append(instance.output, ':')

            instance.value(memberType, memberValue)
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

        /* json.Unmarshal grows a slice within its capacity over the elements already there, without zeroing them */
        elementValue := reflect.Value{}
        if true == arrayValue.IsValid() {
            if reflect.Slice == arrayValue.Kind() && index < arrayValue.Cap() {
                elementValue = arrayValue.Slice(0, arrayValue.Cap()).Index(index)
            } else if reflect.Array == arrayValue.Kind() && index < arrayValue.Len() {
                elementValue = arrayValue.Index(index)
            }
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

type promotedDecoderProbe struct {
    reached bool
}

func (instance *promotedDecoderProbe) UnmarshalJSON([]byte) error {
    instance.reached = true

    return nil
}

/* unnamedStructDecodesItself answers whether the encoding/json of the build hands an unnamed struct to the unmarshaler it promotes, as Go 1.27 does and Go 1.26 does not */
var unnamedStructDecodesItself = sync.OnceValue(func() bool {
    var holder struct {
        Field struct {
            promotedDecoderProbe
        }
    }

    return nil == json.Unmarshal([]byte(`{"Field":{}}`), &holder) && true == holder.Field.reached
})

func decodesItself(targetType reflect.Type) bool {
    if reflect.Pointer == targetType.Kind() || reflect.Interface == targetType.Kind() {
        return true == targetType.Implements(jsonUnmarshalerType) || true == targetType.Implements(textUnmarshalerType)
    }

    if "" == targetType.Name() && false == unnamedStructDecodesItself() {
        return false
    }

    pointerType := reflect.PointerTo(targetType)

    return true == pointerType.Implements(jsonUnmarshalerType) || true == pointerType.Implements(textUnmarshalerType) || true == decodesItselfFromDecoder(pointerType)
}

/* decodesItselfFromDecoder answers whether the type is an UnmarshalerFrom of the encoding/json/v2 of Go 1.27, which the module names by its method since Go 1.26 has no such package */
func decodesItselfFromDecoder(pointerType reflect.Type) bool {
    method, found := pointerType.MethodByName("UnmarshalJSONFrom")
    if false == found {
        return false
    }

    /* the first parameter of a method read off a concrete type is its receiver */
    return 2 == method.Type.NumIn() && "*jsontext.Decoder" == method.Type.In(1).String() && 1 == method.Type.NumOut() && reflect.TypeFor[error]() == method.Type.Out(0)
}

type structField struct {
    name      string
    fieldType reflect.Type
    index     []int
    tagged    bool

    /* the case:ignore option, under which encoding/json matches the name in any case whatever it is asked */
    ignoringCase bool
}

/* structMembers holds what encoding/json decodes the members of an object into: the fields by their json names, and the embedded map or raw value that takes every other member */
type structMembers struct {
    fields   map[string]structField
    fallback *structField
}

/* member answers the type a key is decoded into and the value held there, invalid where nothing is; false for a key left out */
func (instance *structMembers) member(key string, structValue reflect.Value) (reflect.Type, reflect.Value, bool) {
    if field, named := instance.fields[key]; true == named {
        return field.fieldType, heldField(structValue, field.index), true
    }

    if nil == instance.fallback {
        return nil, reflect.Value{}, false
    }

    for name, field := range instance.fields {
        if true == field.ignoringCase && true == strings.EqualFold(name, key) {
            return nil, reflect.Value{}, false
        }
    }

    fallbackType := embeddedType(instance.fallback.fieldType)
    if reflect.Map != fallbackType.Kind() {
        return reflect.TypeFor[json.RawMessage](), reflect.Value{}, true
    }

    held := heldField(structValue, instance.fallback.index)
    if true == held.IsValid() && reflect.Pointer == held.Kind() {
        held = held.Elem()
    }

    /* unlike the elements of a map field, the element an embedded map holds under the key is decoded into */
    if true == held.IsValid() && false == held.IsNil() {
        held = held.MapIndex(reflect.ValueOf(key).Convert(fallbackType.Key()))
    } else {
        held = reflect.Value{}
    }

    return fallbackType.Elem(), held, true
}

func heldField(structValue reflect.Value, index []int) reflect.Value {
    if false == structValue.IsValid() {
        return reflect.Value{}
    }

    reached, reachErr := structValue.FieldByIndexErr(index)
    if nil != reachErr {
        return reflect.Value{}
    }

    return reached
}

/* structMembersOf answers the json names encoding/json decodes into a struct, by encoding/json's own typeFields: a breadth-first walk over the embedded structs, each type explored once per level, the direct fields of a type embedded twice at one level doubled so they cancel; then per name the shallowest field, a tagged one winning at the same depth, and a name two fields share otherwise dropped. An embedded map or raw value takes no name: the one alone at the shallowest depth is the fallback. */
func structMembersOf(structType reflect.Type) *structMembers {
    if cached, found := structMembersCache.Load(structType); true == found {
        return cached.(*structMembers)
    }

    type pending struct {
        structType reflect.Type
        index      []int
    }

    var collected []structField
    var fallbacks []structField
    current := []pending{}
    next := []pending{{structType: structType}}
    count := map[reflect.Type]int{}
    nextCount := map[reflect.Type]int{}
    visited := map[reflect.Type]bool{}

    for 0 < len(next) {
        current, next = next, current[:0]
        count, nextCount = nextCount, map[reflect.Type]int{}

        for _, explored := range current {
            if true == visited[explored.structType] {
                continue
            }
            visited[explored.structType] = true

            for position := 0; position < explored.structType.NumField(); position++ {
                field := explored.structType.Field(position)

                if true == field.Anonymous {
                    embeddedType := field.Type
                    if reflect.Pointer == embeddedType.Kind() {
                        embeddedType = embeddedType.Elem()
                    }

                    if false == field.IsExported() && reflect.Struct != embeddedType.Kind() {
                        continue
                    }
                } else if false == field.IsExported() {
                    continue
                }

                tag := field.Tag.Get("json")
                if "-" == tag {
                    continue
                }

                name := TagName(field)
                embed := EmbedOptionOf(field)

                index := make([]int, len(explored.index)+1)
                copy(index, explored.index)
                index[len(explored.index)] = position

                if EmbedFallback == embed {
                    fallback := structField{fieldType: field.Type, index: index}
                    fallbacks = append(fallbacks, fallback)
                    if 1 < count[explored.structType] {
                        fallbacks = append(fallbacks, fallback)
                    }

                    continue
                }

                exploredType := embeddedType(field.Type)
                if "" != name || (false == field.Anonymous && EmbedStruct != embed) || reflect.Struct != exploredType.Kind() {
                    tagged := "" != name
                    if false == tagged {
                        name = field.Name
                    }

                    found := structField{
                        name:         name,
                        fieldType:    field.Type,
                        index:        index,
                        tagged:       tagged,
                        ignoringCase: true == slices.Contains(strings.Split(tag, ",")[1:], "case:ignore"),
                    }
                    collected = append(collected, found)
                    if 1 < count[explored.structType] {
                        collected = append(collected, found)
                    }

                    continue
                }

                nextCount[exploredType]++
                if 1 == nextCount[exploredType] {
                    next = append(next, pending{structType: exploredType, index: index})
                }
            }
        }
    }

    sort.SliceStable(collected, func(left int, right int) bool {
        if collected[left].name != collected[right].name {
            return collected[left].name < collected[right].name
        }
        if len(collected[left].index) != len(collected[right].index) {
            return len(collected[left].index) < len(collected[right].index)
        }
        if collected[left].tagged != collected[right].tagged {
            return collected[left].tagged
        }

        return slices.Compare(collected[left].index, collected[right].index) < 0
    })

    fields := map[string]structField{}
    for start := 0; start < len(collected); {
        end := start + 1
        for end < len(collected) && collected[start].name == collected[end].name {
            end++
        }

        candidates := collected[start:end]
        if 1 == len(candidates) || len(candidates[0].index) != len(candidates[1].index) || candidates[0].tagged != candidates[1].tagged {
            fields[candidates[0].name] = candidates[0]
        }

        start = end
    }

    members := &structMembers{fields: fields}
    if 1 == len(fallbacks) || (1 < len(fallbacks) && len(fallbacks[0].index) != len(fallbacks[1].index)) {
        members.fallback = &fallbacks[0]
    }
    structMembersCache.Store(structType, members)

    return members
}

/* embeddedType strips the one unnamed pointer encoding/json embeds through */
func embeddedType(fieldType reflect.Type) reflect.Type {
    if "" == fieldType.Name() && reflect.Pointer == fieldType.Kind() {
        return fieldType.Elem()
    }

    return fieldType
}

/* EmbedOption is what the embed option of a json tag makes of a field */
type EmbedOption int

const (
    /* EmbedNone: the field has no such option, or the encoding/json of the build does not honour it there */
    EmbedNone EmbedOption = iota
    /* EmbedStruct: the fields of the struct are read as the parent's own */
    EmbedStruct
    /* EmbedFallback: the map or the raw value holds every member no field is named after */
    EmbedFallback
)

/* EmbedOptionOf asks the encoding/json of the build what the embed option of the field's tag does: Go 1.27 honours it, and drops it beside a name, on a type it cannot embed and on a map whose key has a codec, while Go 1.26 does not know it. A field of the same tag is decoded, holding no type whose own code would run. */
func EmbedOptionOf(field reflect.StructField) EmbedOption {
    if false == strings.Contains(field.Tag.Get("json"), "embed") || (false == field.IsExported() && false == field.Anonymous) {
        return EmbedNone
    }

    fieldType := embeddedType(field.Type)
    switch {
    case reflect.Struct == fieldType.Kind():
        type probed struct {
            Member bool `json:"member"`
        }

        if decoded := decodedEmbedProbe(field.Tag, reflect.TypeFor[probed]()); true == decoded.Field(0).Bool() {
            return EmbedStruct
        }
    case false == field.IsExported():
        return EmbedNone
    case reflect.Map == fieldType.Kind() && reflect.String == fieldType.Key().Kind():
        if decoded := decodedEmbedProbe(field.Tag, reflect.MapOf(fieldType.Key(), reflect.TypeFor[bool]())); 0 < decoded.Len() {
            return EmbedFallback
        }
    case reflect.TypeFor[json.RawMessage]() == fieldType:
        if decoded := decodedEmbedProbe(field.Tag, fieldType); 0 < decoded.Len() {
            return EmbedFallback
        }
    }

    return EmbedNone
}

func decodedEmbedProbe(tag reflect.StructTag, fieldType reflect.Type) reflect.Value {
    probe := reflect.New(reflect.StructOf([]reflect.StructField{{Name: tagNameProbe, Type: fieldType, Tag: tag}}))
    _ = json.Unmarshal([]byte(`{"member":true}`), probe.Interface())

    return probe.Elem().Field(0)
}

/* TagName answers the name a field's json tag gives it, empty where the field keeps its Go name. The versions of encoding/json differ on a name that holds a quote, a backslash or a symbol, so such a tag is asked of the one the build runs. */
func TagName(field reflect.StructField) string {
    tag := field.Tag.Get("json")
    name, _, _ := strings.Cut(tag, ",")
    if "" == name || true == isPlainTagName(name) {
        return name
    }

    probeType := reflect.StructOf([]reflect.StructField{{Name: tagNameProbe, Type: reflect.TypeFor[string](), Tag: field.Tag}})
    probe := reflect.New(probeType).Elem()
    probe.Field(0).SetString("set")

    encoded, encodeErr := json.Marshal(probe.Interface())
    if nil != encodeErr {
        return ""
    }

    keys, keysErr := TopLevelKeys(encoded)
    if nil != keysErr || 1 != len(keys) || tagNameProbe == keys[0] {
        return ""
    }

    return keys[0]
}

const tagNameProbe = "ExactJsonTagNameProbe"

/* isPlainTagName answers whether every version of encoding/json takes the name as it is written */
func isPlainTagName(name string) bool {
    for _, character := range name {
        switch {
        case true == strings.ContainsRune("!#$%&()*+-./:;<=>?@[]^_{|}~ ", character):
        case false == unicode.IsLetter(character) && false == unicode.IsDigit(character):
            return false
        }
    }

    return true
}
