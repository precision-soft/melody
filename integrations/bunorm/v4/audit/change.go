package audit

import (
    "encoding"
    "encoding/json"
    "reflect"
    "slices"
    "sync"
    "time"

    "github.com/uptrace/bun"

    "github.com/precision-soft/melody/integrations/bunorm/v4/encrypt"
)

const redactedValue = "<redacted>"

/* the encrypted column types are recognised through the marker interface, since each compartment-bound generic instantiation is a distinct reflect.Type an identity list cannot enumerate */
var encryptedColumnType = reflect.TypeOf((*encrypt.EncryptedColumn)(nil)).Elem()
var baseModelType = reflect.TypeOf(bun.BaseModel{})

var jsonMarshalerType = reflect.TypeOf((*json.Marshaler)(nil)).Elem()
var textMarshalerType = reflect.TypeOf((*encoding.TextMarshaler)(nil)).Elem()

func isEncryptedColumnType(fieldType reflect.Type) bool {
    return fieldType.Implements(encryptedColumnType)
}

type Change struct {
    Field string `json:"field"`
    Old   any    `json:"old,omitempty"`
    New   any    `json:"new,omitempty"`

    oldPresent bool
    newPresent bool
}

type changeEnvelope struct {
    Field string `json:"field"`
    Old   *any   `json:"old,omitempty"`
    New   *any   `json:"new,omitempty"`
}

/* MarshalJSON emits each side by presence rather than emptiness, so a transition to a zero value renders the zero and is told apart from the one-sided shape of an insert or a delete. A Change built by hand records no presence, and a side is then emitted when it is non-nil. */
func (instance Change) MarshalJSON() ([]byte, error) {
    envelope := changeEnvelope{Field: instance.Field}

    if true == instance.oldPresent || nil != instance.Old {
        oldValue := instance.Old
        envelope.Old = &oldValue
    }

    if true == instance.newPresent || nil != instance.New {
        newValue := instance.New
        envelope.New = &newValue
    }

    return json.Marshal(envelope)
}

/* ChangeSet reads the fields of the before's struct type; an after of another type is read as absent, so a caller with two shapes compares them itself. */
func ChangeSet(before any, after any) []Change {
    return changeSetWithIgnore(before, after, nil, false, nil)
}

func changeSetWithIgnore(before any, after any, ignore map[string]struct{}, encryptedColumnsUnmasked bool, unwrittenPaths map[string][]int) []Change {
    var changes []Change

    /* the visit record starts with the two root pointers, since Go permits `type Node struct { *Node }` and such an embed can lead back to the model itself */
    seen := map[embedVisitKey]struct{}{}

    collectChanges(&changes, structValue(before, seen, false), structValue(after, seen, true), ignore, false, encryptedColumnsUnmasked, seen, nil, nil, unwrittenPaths)

    /* never nil: a nil slice marshals to null in the changes column, which an array reader cannot tell from an absent change-set */
    if 0 == len(changes) {
        return []Change{}
    }

    return changes
}

/* changeSidesDisagree answers the two struct types when both sides are present and differ, a pair the change-set would read as the before's fields with no after */
func changeSidesDisagree(before any, after any) (reflect.Type, reflect.Type, bool) {
    beforeValue := structValue(before, map[embedVisitKey]struct{}{}, false)
    afterValue := structValue(after, map[embedVisitKey]struct{}{}, true)
    if false == beforeValue.IsValid() || false == afterValue.IsValid() || beforeValue.Type() == afterValue.Type() {
        return nil, nil, false
    }

    return beforeValue.Type(), afterValue.Type(), true
}

/* the before and after graphs are keyed apart so a pointer the two sides share — the ordinary shape for an embed the statement did not touch — is not mistaken for a cycle and dropped from the change-set */
type embedVisitKey struct {
    pointer uintptr
    after   bool
}

func collectChanges(changes *[]Change, beforeValue reflect.Value, afterValue reflect.Value, ignore map[string]struct{}, forceRedact bool, encryptedColumnsUnmasked bool, seen map[embedVisitKey]struct{}, rowPaths map[string]struct{}, path []int, unwrittenPaths map[string][]int) {
    var structType reflect.Type
    if true == beforeValue.IsValid() {
        structType = beforeValue.Type()
    } else if true == afterValue.IsValid() {
        structType = afterValue.Type()
    } else {
        return
    }

    oldUsable := true == beforeValue.IsValid() && beforeValue.Type() == structType
    newUsable := true == afterValue.IsValid() && afterValue.Type() == structType

    if nil == rowPaths {
        rowPaths = embeddedRowFieldPaths(structType)
    }

    for index := 0; index < structType.NumField(); index++ {
        field := structType.Field(index)
        if false == field.IsExported() && false == field.Anonymous {
            continue
        }

        if true == field.Anonymous {
            if false == isAuditableEmbed(field) {
                continue
            }

            var embeddedBefore reflect.Value
            var embeddedAfter reflect.Value
            beforeCycle := false
            afterCycle := false
            if true == oldUsable {
                embeddedBefore, beforeCycle = structValueOf(beforeValue.Field(index), seen, false)
            }
            if true == newUsable {
                embeddedAfter, afterCycle = structValueOf(afterValue.Field(index), seen, true)
            }

            /* an embed leading back into a struct the walk is inside would repeat its fields until the stack is gone, so it is dropped on both sides */
            if true == beforeCycle || true == afterCycle {
                continue
            }

            embedRedact := true == forceRedact || "redact" == field.Tag.Get("audit")
            collectChanges(changes, embeddedBefore, embeddedAfter, ignore, embedRedact, encryptedColumnsUnmasked, seen, rowPaths, appendIndex(path, index), unwrittenPaths)
            continue
        }

        name, skip := auditFieldName(field)
        if true == skip {
            continue
        }

        if _, unwritten := unwrittenPaths[indexPathKey(appendIndex(path, index))]; true == unwritten {
            continue
        }

        /* bun leaves an embedded field out of the row when another field holds its column */
        if 0 < len(path) && false == parseBunTag(field.Tag.Get("bun")).hasOption("embed") {
            if _, inRow := rowPaths[indexPathKey(appendIndex(path, index))]; false == inRow {
                continue
            }
        }

        _, ignored := ignore[name]
        /* a field recorded under its Go name is also ignored by the column bun reads it into */
        if column, named := bunColumnOf(field); false == ignored && true == named {
            _, ignored = ignore[column]
        }

        if true == ignored {
            continue
        }

        unmasked := true == encryptedColumnsUnmasked && false == forceRedact && "redact" != field.Tag.Get("audit") && true == isEncryptedColumnType(dereferencePointerType(field.Type))
        redact := false == unmasked && (true == forceRedact || true == isRedactedField(field))

        var oldValue any
        var newValue any
        if true == oldUsable {
            oldValue = beforeValue.Field(index).Interface()
        }
        if true == newUsable {
            newValue = afterValue.Field(index).Interface()
        }
        if true == oldUsable && true == newUsable {
            newValue = embedAsWritten(beforeValue.Field(index), afterValue.Field(index), appendIndex(path, index), unwrittenPaths).Interface()
        }

        if false == redact && false == unmasked {
            redact = true == valueContainsRedactTag(oldValue) || true == valueContainsRedactTag(newValue)
        }

        if true == oldUsable && true == newUsable {
            if true == valuesEqual(oldValue, newValue) {
                continue
            }
        }

        if true == unmasked {
            oldValue = encryptedColumnPlaintext(oldValue)
            newValue = encryptedColumnPlaintext(newValue)
        }

        if true == oldUsable && true == newUsable {
            if true == redact {
                *changes = append(*changes, Change{Field: name, Old: redactedValue, New: redactedValue, oldPresent: true, newPresent: true})
                continue
            }
            *changes = append(*changes, Change{Field: name, Old: oldValue, New: newValue, oldPresent: true, newPresent: true})
            continue
        }

        if true == newUsable {
            if true == redact {
                *changes = append(*changes, Change{Field: name, New: redactedValue, newPresent: true})
                continue
            }
            *changes = append(*changes, Change{Field: name, New: newValue, newPresent: true})
            continue
        }

        if true == redact {
            *changes = append(*changes, Change{Field: name, Old: redactedValue, oldPresent: true})
            continue
        }

        *changes = append(*changes, Change{Field: name, Old: oldValue, oldPresent: true})
    }
}

/* embedAsWritten answers an embed recorded whole with the row's own value in each column the UPDATE leaves out, on a copy, never the caller's model */
func embedAsWritten(before reflect.Value, after reflect.Value, path []int, unwrittenPaths map[string][]int) reflect.Value {
    written := after
    copied := false

    for _, unwrittenPath := range unwrittenPaths {
        if len(unwrittenPath) <= len(path) || false == slices.Equal(path, unwrittenPath[:len(path)]) {
            continue
        }

        if false == copied {
            written = reflect.New(after.Type()).Elem()
            written.Set(after)
            copied = true
        }

        keepRowValue(before, written, unwrittenPath[len(path):])
    }

    return written
}

func keepRowValue(before reflect.Value, written reflect.Value, path []int) {
    for _, index := range path {
        for reflect.Pointer == written.Kind() {
            if false == written.CanSet() {
                return
            }

            owned := reflect.New(written.Type().Elem())
            if false == written.IsNil() {
                owned.Elem().Set(written.Elem())
            } else if false == before.IsValid() || (reflect.Pointer == before.Kind() && true == before.IsNil()) {
                return
            }
            written.Set(owned)
            written = owned.Elem()
        }

        for true == before.IsValid() && reflect.Pointer == before.Kind() {
            before = before.Elem()
        }

        written = written.Field(index)
        if true == before.IsValid() {
            before = before.Field(index)
        }
    }

    if false == written.CanSet() {
        return
    }

    if false == before.IsValid() {
        written.SetZero()

        return
    }

    written.Set(before)
}

/* encryptedColumnPlaintext answers an encrypted column's plaintext as a plain string, since the column type's own MarshalJSON writes the placeholder; a nil pointer answers nil */
func encryptedColumnPlaintext(value any) any {
    resolved := reflect.ValueOf(value)
    for reflect.Pointer == resolved.Kind() {
        if true == resolved.IsNil() {
            return nil
        }
        resolved = resolved.Elem()
    }

    if reflect.String != resolved.Kind() {
        return value
    }

    return resolved.String()
}

func isAuditableEmbed(field reflect.StructField) bool {
    if "-" == field.Tag.Get("bun") {
        return false
    }

    embedded := dereferencePointerType(field.Type)

    if reflect.Struct != embedded.Kind() {
        return false
    }

    return baseModelType != embedded && false == isEncryptedColumnType(embedded) && reflect.TypeOf(time.Time{}) != embedded
}

/* an embedded pointer can lead back to a struct the walk is inside, and the recursion would be a fatal stack overflow */
func structValueOf(value reflect.Value, seen map[embedVisitKey]struct{}, after bool) (reflect.Value, bool) {
    for reflect.Pointer == value.Kind() {
        if true == value.IsNil() {
            return reflect.Value{}, false
        }

        key := embedVisitKey{pointer: value.Pointer(), after: after}
        if _, visited := seen[key]; true == visited {
            return reflect.Value{}, true
        }
        seen[key] = struct{}{}

        value = value.Elem()
    }

    if reflect.Struct != value.Kind() {
        return reflect.Value{}, false
    }

    return value, false
}

func valuesEqual(left any, right any) bool {
    leftTime, leftIsTime := asTime(left)
    rightTime, rightIsTime := asTime(right)
    if true == leftIsTime && true == rightIsTime {
        return leftTime.Equal(rightTime)
    }

    return reflect.DeepEqual(left, right)
}

func asTime(value any) (time.Time, bool) {
    switch typed := value.(type) {
    case time.Time:
        return typed, true
    case *time.Time:
        if nil == typed {
            return time.Time{}, false
        }
        return *typed, true
    default:
        return time.Time{}, false
    }
}

func structValue(value any, seen map[embedVisitKey]struct{}, after bool) reflect.Value {
    if nil == value {
        return reflect.Value{}
    }

    resolved, _ := structValueOf(reflect.ValueOf(value), seen, after)

    return resolved
}

/* `type Pointer *Pointer` is legal Go and would otherwise spin forever */
func dereferencePointerType(pointerType reflect.Type) reflect.Type {
    visited := map[reflect.Type]struct{}{}

    for reflect.Pointer == pointerType.Kind() {
        if _, seen := visited[pointerType]; true == seen {
            return pointerType
        }
        visited[pointerType] = struct{}{}

        pointerType = pointerType.Elem()
    }

    return pointerType
}

func isRedactedField(field reflect.StructField) bool {
    if "redact" == field.Tag.Get("audit") {
        return true
    }

    fieldType := dereferencePointerType(field.Type)

    if true == isEncryptedColumnType(fieldType) {
        return true
    }

    return typeContainsRedactTag(field.Type, false, map[redactTypeKey]struct{}{})
}

func valueContainsRedactTag(value any) bool {
    if nil == value {
        return false
    }

    return valueContainsRedactTagReflect(reflect.ValueOf(value), false, map[redactVisitKey]struct{}{})
}

/* the visit key pairs the pointer with the slice length plus one, so two re-slices sharing a backing-array start are both walked and a redact-tagged element past the shorter one is not skipped, while a self-referential slice is still a cycle; a pointer or a map keeps length 0; the type tells a struct from its own first field, which share an address */
type redactVisitKey struct {
    pointer       uintptr
    length        uintptr
    valueType     reflect.Type
    withinOwnForm bool
}

func valueContainsRedactTagReflect(value reflect.Value, withinOwnForm bool, seen map[redactVisitKey]struct{}) bool {
    for reflect.Pointer == value.Kind() || reflect.Interface == value.Kind() {
        if true == value.IsNil() {
            return false
        }
        if reflect.Pointer == value.Kind() {
            key := redactVisitKey{pointer: value.Pointer(), valueType: value.Type(), withinOwnForm: withinOwnForm}
            if _, visited := seen[key]; true == visited {
                return false
            }
            seen[key] = struct{}{}
        }
        value = value.Elem()
    }

    if false == value.IsValid() {
        return false
    }

    valueType := value.Type()
    if true == isEncryptedColumnType(valueType) {
        return true
    }

    /* an own form may write what the walk over exported fields does not reach; it is judged by type alone, since the owner of an unexported value may be writing it under a lock */
    withinOwnForm = withinOwnForm || ownFormByType.answer(valueType)
    if true == withinOwnForm && true == redactTagWithinOwnFormByType.answer(valueType) {
        return true
    }

    switch value.Kind() {
    case reflect.Slice:
        /* guard self-referential slices reached through an interface element (slice -> any -> same slice), which carry no pointer node for the deref loop to catch and would otherwise recurse until the stack overflows. */
        pointer := value.Pointer()
        if 0 != pointer {
            key := redactVisitKey{pointer: pointer, length: uintptr(value.Len()) + 1, valueType: value.Type(), withinOwnForm: withinOwnForm}
            if _, visited := seen[key]; true == visited {
                return false
            }
            seen[key] = struct{}{}
        }
        for index := 0; index < value.Len(); index++ {
            if true == valueContainsRedactTagReflect(value.Index(index), withinOwnForm, seen) {
                return true
            }
        }
        return false

    case reflect.Array:
        for index := 0; index < value.Len(); index++ {
            if true == valueContainsRedactTagReflect(value.Index(index), withinOwnForm, seen) {
                return true
            }
        }
        return false

    case reflect.Map:
        mapKey := redactVisitKey{pointer: value.Pointer(), valueType: value.Type(), withinOwnForm: withinOwnForm}
        if _, visited := seen[mapKey]; true == visited {
            return false
        }
        seen[mapKey] = struct{}{}
        for _, key := range value.MapKeys() {
            if true == valueContainsRedactTagReflect(key, withinOwnForm, seen) {
                return true
            }
            if true == valueContainsRedactTagReflect(value.MapIndex(key), withinOwnForm, seen) {
                return true
            }
        }
        return false

    case reflect.Struct:
        for index := 0; index < valueType.NumField(); index++ {
            subField := valueType.Field(index)
            if false == subField.IsExported() && false == isStructEmbed(subField) {
                continue
            }

            if "redact" == subField.Tag.Get("audit") {
                return true
            }

            if true == isEncryptedColumnType(dereferencePointerType(subField.Type)) {
                return true
            }

            if true == valueContainsRedactTagReflect(value.Field(index), withinOwnForm, seen) {
                return true
            }
        }
        return false

    default:
        return false
    }
}

/* typeAnswerCache keeps what a walk answered for a type, since every audited value asks again; only a walk's whole answer is kept, as an inner one may be cut by the visited set */
type typeAnswerCache struct {
    answers sync.Map
    resolve func(reflect.Type) bool
}

func (instance *typeAnswerCache) answer(valueType reflect.Type) bool {
    if cached, isCached := instance.answers.Load(valueType); true == isCached {
        return cached.(bool)
    }

    resolved := instance.resolve(valueType)
    instance.answers.Store(valueType, resolved)

    return resolved
}

var ownFormByType = &typeAnswerCache{resolve: typeWritesOwnForm}

var redactTagWithinOwnFormByType = &typeAnswerCache{resolve: func(valueType reflect.Type) bool {
    return typeContainsRedactTag(valueType, true, map[redactTypeKey]struct{}{})
}}

/* a type is walked apart inside an own form, where its unexported fields count */
type redactTypeKey struct {
    valueType     reflect.Type
    withinOwnForm bool
}

/* a type met a second time answers false, which is exact: the frame still exploring it reports any tag it finds */
func typeContainsRedactTag(fieldType reflect.Type, withinOwnForm bool, seen map[redactTypeKey]struct{}) bool {
    withinOwnForm = withinOwnForm || typeWritesOwnForm(fieldType)
    for reflect.Pointer == fieldType.Kind() || reflect.Slice == fieldType.Kind() || reflect.Array == fieldType.Kind() {
        if _, visited := seen[redactTypeKey{valueType: fieldType, withinOwnForm: withinOwnForm}]; true == visited {
            return false
        }
        seen[redactTypeKey{valueType: fieldType, withinOwnForm: withinOwnForm}] = struct{}{}

        fieldType = fieldType.Elem()
        withinOwnForm = withinOwnForm || typeWritesOwnForm(fieldType)
    }

    if _, visited := seen[redactTypeKey{valueType: fieldType, withinOwnForm: withinOwnForm}]; true == visited {
        return false
    }
    seen[redactTypeKey{valueType: fieldType, withinOwnForm: withinOwnForm}] = struct{}{}

    if reflect.Map == fieldType.Kind() {
        if true == typeContainsRedactTag(fieldType.Key(), withinOwnForm, seen) {
            return true
        }
        return typeContainsRedactTag(fieldType.Elem(), withinOwnForm, seen)
    }

    if reflect.Struct != fieldType.Kind() {
        return false
    }

    for index := 0; index < fieldType.NumField(); index++ {
        subField := fieldType.Field(index)
        if false == subField.IsExported() && false == isStructEmbed(subField) && false == withinOwnForm {
            continue
        }

        if "redact" == subField.Tag.Get("audit") {
            return true
        }

        /* an encrypted column type is redactable here as on the value walk, so a struct whose only sensitive member is an EncryptedString field is not read as tag-free */
        if true == isEncryptedColumnType(dereferencePointerType(subField.Type)) {
            return true
        }

        if true == typeContainsRedactTag(subField.Type, withinOwnForm, seen) {
            return true
        }
    }

    return false
}

/* typeWritesOwnForm reports a type that may write its unexported fields, which encoding/json leaves out of every other type; a pointer receiver counts, since the trail may hold the pointer */
func typeWritesOwnForm(writtenType reflect.Type) bool {
    if reflect.Pointer != writtenType.Kind() && reflect.Interface != writtenType.Kind() {
        writtenType = reflect.PointerTo(writtenType)
    }

    return true == writtenType.Implements(jsonMarshalerType) || true == writtenType.Implements(textMarshalerType) || true == writesItselfToEncoder(writtenType)
}

/* writesItselfToEncoder answers whether the type is a MarshalerTo of the encoding/json/v2 of Go 1.27, read by its method since Go 1.26 has no such package */
func writesItselfToEncoder(writtenType reflect.Type) bool {
    method, found := writtenType.MethodByName("MarshalJSONTo")
    if false == found || reflect.Interface == writtenType.Kind() {
        return false
    }

    /* the first parameter of a method read off a concrete type is its receiver */
    return 2 == method.Type.NumIn() && "*jsontext.Encoder" == method.Type.In(1).String() && 1 == method.Type.NumOut() && reflect.TypeFor[error]() == method.Type.Out(0)
}

/* encoding/json writes the exported fields an unexported embedded struct promotes, and nothing of an unexported embed of another kind */
func isStructEmbed(field reflect.StructField) bool {
    return true == field.Anonymous && reflect.Struct == dereferencePointerType(field.Type).Kind()
}

func auditFieldName(field reflect.StructField) (string, bool) {
    if true == field.Anonymous {
        return "", true
    }

    text := field.Tag.Get("bun")
    if "-" == text {
        return "", true
    }

    tag := parseBunTag(text)

    /* a scan-only field is not in bun's Fields, so the before image never loads it and an update never writes it, and a relation is not a column: neither is part of the row's change set, wherever the option stands */
    for _, option := range []string{"scanonly", "rel", "m2m"} {
        if true == tag.hasOption(option) {
            return "", true
        }
    }

    if "" == tag.name {
        return field.Name, false
    }

    return tag.name, false
}

/* bunColumnOf answers the column bun reads a field into, as bun's newField decides it: a column: option, else the tag's name, else the name derived from the Go name; an embed has none of its own */
func bunColumnOf(field reflect.StructField) (string, bool) {
    tag := parseBunTag(field.Tag.Get("bun"))
    if true == tag.hasOption("embed") {
        return "", false
    }

    if column, has := tag.option("column"); true == has && "" != column {
        return column, true
    }

    if "" != tag.name {
        return tag.name, true
    }

    return bunColumnName(field.Name), true
}

/* bunColumnName answers the column bun derives from a Go field name, an upper-case letter starting a word after a lower-case one or before one */
func bunColumnName(goName string) string {
    column := make([]byte, 0, len(goName)+5)

    for position := 0; position < len(goName); position++ {
        character := goName[position]
        if 'A' > character || 'Z' < character {
            column = append(column, character)

            continue
        }

        lower := character + 32
        if 0 < position && position+1 < len(goName) && (true == isLowerAscii(goName[position-1]) || true == isLowerAscii(goName[position+1])) {
            column = append(column, '_', lower)

            continue
        }

        column = append(column, lower)
    }

    return string(column)
}

func isLowerAscii(character byte) bool {
    return 'a' <= character && 'z' >= character
}
