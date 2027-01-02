package openapi

import (
    "encoding"
    "encoding/json"
    "maps"
    "math"
    "math/big"
    "reflect"
    "regexp"
    "slices"
    "strconv"
    "strings"
    "sync"
    "time"

    "github.com/precision-soft/melody/v4/internal/exactjson"
)

var timeType = reflect.TypeOf(time.Time{})
var jsonNumberType = reflect.TypeOf(json.Number(""))
var jsonMarshalerInterfaceType = reflect.TypeOf((*json.Marshaler)(nil)).Elem()
var textMarshalerInterfaceType = reflect.TypeOf((*encoding.TextMarshaler)(nil)).Elem()
var jsonUnmarshalerInterfaceType = reflect.TypeOf((*json.Unmarshaler)(nil)).Elem()
var textUnmarshalerInterfaceType = reflect.TypeOf((*encoding.TextUnmarshaler)(nil)).Elem()

/* a stack overflow is fatal, so reaching the bound degrades to an undescribed position */
const maximumSchemaDepth = 64

/* schemaDepthLimitDescription marks a position where the bound stopped the generator; the schema there accepts any value, so the document stays well-formed and permissive. */
var schemaDepthLimitDescription = "schema generation stopped at the maximum nesting depth of " +
    strconv.Itoa(maximumSchemaDepth) +
    " levels; this position is left undescribed"

func depthLimitSchema() *Schema {
    return &Schema{Description: schemaDepthLimitDescription}
}

/* a bare top-level unsigned type gets the zero floor here, as fields and collection elements do */
func (instance *schemaBuilder) rootSchema(targetType reflect.Type) *Schema {
    schema := instance.buildSchemaAtDepth(targetType, 0)

    requireStructsOfRecursiveTypes(instance.components, instance.names)

    applyUnsignedLowerBound(schema, targetType)

    return schema
}

/* requireStructsOfRecursiveTypes settles what absentStructFailsItsOwnRules could not see, a struct held by value under a type still being built, until no component changes. A held struct is a reference that is not nullable. */
func requireStructsOfRecursiveTypes(components map[string]*Schema, names map[schemaKey]string) {
    componentNames := slices.Sorted(maps.Values(names))

    for changed := true; true == changed; {
        changed = false

        for _, componentName := range componentNames {
            component := components[componentName]
            if nil == component {
                continue
            }

            for _, propertyName := range slices.Sorted(maps.Keys(component.Properties)) {
                property := component.Properties[propertyName]
                if true == property.Nullable || true == slices.Contains(component.Required, propertyName) {
                    continue
                }

                /* the schema of a fixed array reads as a slice's, whose absence holds no struct */
                if true == property.holdsStructs {
                    for nil != property.Items {
                        property = property.Items
                    }
                }

                if held := referencedComponent(property, components); nil != held && 0 < len(held.Required) {
                    component.Required = append(component.Required, propertyName)
                    changed = true
                }
            }
        }
    }
}

func holdsStructsInAnArray(fieldType reflect.Type) bool {
    if reflect.Array != fieldType.Kind() {
        return false
    }

    for reflect.Array == fieldType.Kind() && 0 < fieldType.Len() {
        fieldType = fieldType.Elem()
    }

    return reflect.Struct == fieldType.Kind()
}

/* referencedComponent answers the component a schema refers to, directly or through allOf, nil for an inline one */
func referencedComponent(schema *Schema, components map[string]*Schema) *Schema {
    reference := schema.Reference
    for _, member := range schema.AllOf {
        if "" == reference {
            reference = member.Reference
        }
    }

    if "" == reference {
        return nil
    }

    return components[strings.TrimPrefix(reference, "#/components/schemas/")]
}

func (instance *schemaBuilder) buildSchemaAtDepth(targetType reflect.Type, depth int) *Schema {
    if nil == targetType {
        return &Schema{}
    }

    if maximumSchemaDepth <= depth {
        return depthLimitSchema()
    }

    nullable := false
    pointerHops := 0
    for reflect.Ptr == targetType.Kind() {
        nullable = true
        targetType = targetType.Elem()

        /* a named pointer type can dereference to itself, so the hops are counted against the same bound */
        pointerHops++
        if maximumSchemaDepth <= pointerHops {
            return withNullable(depthLimitSchema(), true)
        }
    }

    if targetType == timeType {
        return withNullable(&Schema{Type: "string", Format: "date-time"}, nullable)
    }

    /* encoding/json writes such a type through its codec, so the Go kind says nothing of the wire form: MarshalJSON may write anything, MarshalText writes a string */
    if true == declaresOwnCodec(targetType, jsonMarshalerInterfaceType) {
        return withNullable(&Schema{}, nullable)
    }
    if true == declaresOwnCodec(targetType, textMarshalerInterfaceType) && false == targetType.Implements(jsonMarshalerInterfaceType) {
        return withNullable(&Schema{Type: "string"}, nullable)
    }

    /* a string by its Go kind, written and read by encoding/json as a number */
    if targetType == jsonNumberType {
        return withNullable(&Schema{Type: "number"}, nullable)
    }

    if scalar := scalarSchema(targetType.Kind()); nil != scalar {
        return withNullable(scalar, nullable)
    }

    switch targetType.Kind() {
    case reflect.Slice, reflect.Array:
        if reflect.Slice == targetType.Kind() && true == isWrittenAsBase64(targetType.Elem()) {
            return withNullable(&Schema{Type: "string", Format: "byte"}, nullable)
        }

        return withNullable(instance.collectionSchemaReference(targetType, depth), nullable)
    case reflect.Map:
        return withNullable(instance.collectionSchemaReference(targetType, depth), nullable)
    case reflect.Struct:
        if true == promotesEmbeddedTimeCodec(targetType) {
            return withNullable(&Schema{Type: "string", Format: "date-time"}, nullable)
        }

        return instance.structSchemaReference(targetType, nullable, depth)
    default:
        return withNullable(&Schema{}, nullable)
    }
}

/* elementSchema stamps the unsigned floor on a collection element, which carries no validate tag of its own and so no validator bound to weaken. */
func (instance *schemaBuilder) elementSchema(elementType reflect.Type, depth int) *Schema {
    schema := instance.buildSchemaAtDepth(elementType, depth)

    applyUnsignedLowerBound(schema, elementType)

    return schema
}

/* collectionSchemaReference sends a named collection whose elements lead back to itself through components and a $ref, which ends the walk; every other collection stays inline. */
func (instance *schemaBuilder) collectionSchemaReference(targetType reflect.Type, depth int) *Schema {
    if false == collectionReachesItself(targetType) {
        return instance.collectionSchemaBody(targetType, depth)
    }

    name := instance.componentName(targetType)
    if _, built := instance.components[name]; false == built {
        /* the key is claimed before descending, so an element arriving back here answers with the $ref */
        instance.components[name] = &Schema{Type: "object"}
        instance.components[name] = instance.collectionSchemaBody(targetType, depth)
    }

    return &Schema{Reference: componentReferencePrefix + name}
}

func (instance *schemaBuilder) collectionSchemaBody(targetType reflect.Type, depth int) *Schema {
    if reflect.Map == targetType.Kind() {
        return &Schema{Type: "object", AdditionalProperties: instance.elementSchema(targetType.Elem(), depth+1)}
    }

    return &Schema{Type: "array", Items: instance.elementSchema(targetType.Elem(), depth+1)}
}

/* collectionReachesItself follows the single element chain of a named collection and reports whether it returns to it. The walk is bounded, since a chain can fall into a cycle that never returns to its start. */
func collectionReachesItself(targetType reflect.Type) bool {
    if "" == targetType.Name() {
        return false
    }

    current := targetType
    for hop := 0; hop < maximumSchemaDepth; hop++ {
        switch current.Kind() {
        case reflect.Ptr, reflect.Slice, reflect.Array, reflect.Map:
            current = current.Elem()
        default:
            return false
        }

        if current == targetType {
            return true
        }
    }

    return false
}

func (instance *schemaBuilder) structSchemaReference(structType reflect.Type, nullable bool, depth int) *Schema {
    if "" == structType.Name() {
        return withNullable(instance.buildStructSchema(structType, depth), nullable)
    }

    name := instance.componentName(structType)
    if _, built := instance.components[name]; false == built {
        instance.components[name] = &Schema{Type: "object"}
        instance.components[name] = instance.buildStructSchema(structType, depth)
    }

    return withNullable(&Schema{Reference: componentReferencePrefix + name}, nullable)
}

/* componentName keys a type by the direction only where its two forms differ, so every other type keeps one component */
func (instance *schemaBuilder) componentName(schemaType reflect.Type) string {
    key := schemaKey{schemaType: schemaType, direction: directionResponse}
    if true == instance.differing[schemaType] {
        key.direction = instance.direction
    }

    if existing, assigned := instance.names[key]; true == assigned {
        return existing
    }

    candidate := numberedComponentName(sanitizeComponentName(schemaType.Name()), func(name string) bool {
        return componentNameInUse(name, instance.names)
    })

    instance.names[key] = candidate

    return candidate
}

func numberedComponentName(base string, inUse func(name string) bool) string {
    candidate := base
    for suffix := 2; true == inUse(candidate); suffix++ {
        candidate = base + strconv.Itoa(suffix)
    }

    return candidate
}

var componentNamePackagePathPattern = regexp.MustCompile(`[A-Za-z0-9_.\-]*/`)
var componentNameIllegalPattern = regexp.MustCompile(`[^A-Za-z0-9._\-]+`)

/* sanitizeComponentName drops the import paths from a generic's type name and folds the remaining punctuation to one underscore: the component key grammar and the $ref pointer admit neither, and the key stays stable across runs. */
func sanitizeComponentName(name string) string {
    sanitized := componentNamePackagePathPattern.ReplaceAllString(name, "")
    sanitized = componentNameIllegalPattern.ReplaceAllString(sanitized, "_")
    sanitized = strings.Trim(sanitized, "_")

    if "" == sanitized {
        return "Schema"
    }

    return sanitized
}

func componentNameInUse(candidate string, names map[schemaKey]string) bool {
    for _, assigned := range names {
        if assigned == candidate {
            return true
        }
    }

    return false
}

func (instance *schemaBuilder) buildStructSchema(structType reflect.Type, depth int) *Schema {
    if true == instance.visited[structType] {
        return &Schema{Type: "object"}
    }

    instance.visited[structType] = true
    defer delete(instance.visited, structType)

    schema := &Schema{
        Type:       "object",
        Properties: make(map[string]*Schema),
    }

    var required []string
    rejectsAll := false
    fallback := instance.collectStructFields(structType, schema.Properties, &required, &rejectsAll, depth)

    if 0 == len(schema.Properties) {
        schema.Properties = nil
    }

    if 0 < len(required) {
        schema.Required = required
    }

    if nil != fallback {
        rejectsAll = true == instance.describeEmbeddedFallback(schema, *fallback, depth) || true == rejectsAll
    }

    if true == rejectsAll {
        markFieldUnsatisfiable(schema)
    }

    return schema
}

/* describeEmbeddedFallback describes the members no property names, which an embedded map holds, and reports whether the map's validate tag rejects every payload. An embedded raw value holds any member, as an object schema already says. */
func (instance *schemaBuilder) describeEmbeddedFallback(schema *Schema, field reflect.StructField, depth int) bool {
    fallbackType := dereferencedType(field.Type)
    if reflect.Map == fallbackType.Kind() {
        schema.AdditionalProperties = instance.elementSchema(fallbackType.Elem(), depth+1)
        schema.embedsMap = true
    }

    validateTag := field.Tag.Get("validate")

    /* a payload that names every member leaves a pointer nil, which the string-only rules pass */
    if true == tagRejectsAnyValueOf(validateTag, "object") || (reflect.Ptr != field.Type.Kind() && true == tagRefusesNonStringValue(validateTag)) {
        return true
    }

    /* the rules judge the unnamed members alone, which no facet of the whole object says */
    unmodeledRules := []string{}
    for _, rule := range parsedTagRules(validateTag) {
        if "" != rule.name {
            unmodeledRules = append(unmodeledRules, rule.name)
        }
    }

    noteUnmodeledRules(schema, unmodeledRules)

    return false
}

/* embedTagRejectsAll reports whether a promoted embed's validate tag rejects every payload. */
func embedTagRejectsAll(field reflect.StructField) bool {
    validateTag := field.Tag.Get("validate")

    return true == tagRejectsAnyValueOf(validateTag, "") || true == tagRefusesNonStringValue(validateTag)
}

/* tagRejectsAnyValueOf reports whether a tag rejects every value, null included, of a struct, the empty kind, or of an object of unnamed members */
func tagRejectsAnyValueOf(validateTag string, referencedKind string) bool {
    return true == tagHasInvalidSyntax(validateTag) ||
        true == tagHasBareParameterizedConstraint(validateTag) ||
        true == tagHasUnconsumedParameterizedParameters(validateTag) ||
        true == tagHasParametersOnNonParameterizable(validateTag) ||
        true == tagHasEmptyRegexPattern(validateTag) ||
        true == tagRejectsReferencedValue(validateTag, referencedKind) ||
        true == tagRejectsAllViaNumericBound(validateTag)
}

type embeddedCandidate struct {
    field reflect.StructField
    /* owner is the struct declaring the field, another than the one described for a promoted field */
    owner reflect.Type
}

/* collectStructFields adds the properties encoding/json names and answers the embedded map or raw value that takes the other members, nil for none */
func (instance *schemaBuilder) collectStructFields(
    structType reflect.Type,
    properties map[string]*Schema,
    required *[]string,
    rejectsAll *bool,
    depth int,
) *reflect.StructField {
    resolved := make(map[string]bool)
    var fallbacks []reflect.StructField

    embeddedSeen := make(map[reflect.Type]bool)
    embeddedSeen[structType] = true

    /* embedCount tracks how many equal-depth paths reach an embedded type, mirroring encoding/json: a type reached via N paths has its fields duplicated N times so a diamond annihilates in dominantEmbeddedField. */
    embedCount := make(map[reflect.Type]int)

    ownCandidatesByName := make(map[string][]embeddedCandidate)
    var ownOrder []string
    var embedQueue []reflect.Type
    for index := 0; index < structType.NumField(); index++ {
        field := structType.Field(index)

        if true == isPromotedEmbed(field) {
            /* the validator cannot read an unexported embed through Interface and leaves its tag unenforced, so the mirror does too */
            if true == field.IsExported() && true == embedTagRejectsAll(field) {
                *rejectsAll = true
            }

            embeddedType := dereferencedType(field.Type)
            if true == embeddedSeen[embeddedType] {
                continue
            }
            if 0 == embedCount[embeddedType] {
                embedQueue = append(embedQueue, embeddedType)
            }
            if 2 > embedCount[embeddedType] {
                embedCount[embeddedType]++
            }
            continue
        }

        if false == field.IsExported() {
            continue
        }

        if exactjson.EmbedFallback == exactjson.EmbedOptionOf(field) {
            fallbacks = append(fallbacks, field)

            continue
        }

        jsonName, omit := jsonFieldName(field)
        if true == omit {
            continue
        }

        if _, seen := ownCandidatesByName[jsonName]; false == seen {
            ownOrder = append(ownOrder, jsonName)
        }
        ownCandidatesByName[jsonName] = append(ownCandidatesByName[jsonName], embeddedCandidate{field: field, owner: structType})
    }

    for _, jsonName := range ownOrder {
        resolved[jsonName] = true

        winner, ok := dominantEmbeddedField(ownCandidatesByName[jsonName])
        if false == ok {
            continue
        }

        instance.addFieldProperty(winner, jsonName, properties, required, depth)
    }

    fallback := dominantFallback(fallbacks)
    fallbackSettled := 0 < len(fallbacks)

    for 0 < len(embedQueue) {
        fallbacks = nil
        candidatesByName := make(map[string][]embeddedCandidate)
        var order []string
        var nextLevel []reflect.Type
        nextCount := make(map[reflect.Type]int)

        for _, embeddedType := range embedQueue {
            if true == embeddedSeen[embeddedType] {
                continue
            }
            embeddedSeen[embeddedType] = true

            multiplicity := embedCount[embeddedType]
            if multiplicity < 1 {
                multiplicity = 1
            }

            for index := 0; index < embeddedType.NumField(); index++ {
                field := embeddedType.Field(index)

                if true == isPromotedEmbed(field) {
                    if true == field.IsExported() && true == embedTagRejectsAll(field) {
                        *rejectsAll = true
                    }

                    childType := dereferencedType(field.Type)
                    if true == embeddedSeen[childType] {
                        continue
                    }
                    if 0 == nextCount[childType] {
                        nextLevel = append(nextLevel, childType)
                    }
                    /* two copies decide every dominance tie, so the count is capped there; it counts this level's occurrences, as encoding/json's typeFields does */
                    nextCount[childType] += 1
                    if 2 < nextCount[childType] {
                        nextCount[childType] = 2
                    }
                    continue
                }

                if false == field.IsExported() {
                    continue
                }

                if exactjson.EmbedFallback == exactjson.EmbedOptionOf(field) {
                    for copyIndex := 0; copyIndex < multiplicity; copyIndex++ {
                        fallbacks = append(fallbacks, field)
                    }

                    continue
                }

                jsonName, omit := jsonFieldName(field)
                if true == omit {
                    continue
                }

                if true == resolved[jsonName] {
                    continue
                }

                if _, seen := candidatesByName[jsonName]; false == seen {
                    order = append(order, jsonName)
                }
                for copyIndex := 0; copyIndex < multiplicity; copyIndex++ {
                    candidatesByName[jsonName] = append(candidatesByName[jsonName], embeddedCandidate{field: field, owner: embeddedType})
                }
            }
        }

        for _, jsonName := range order {
            resolved[jsonName] = true

            winner, ok := dominantEmbeddedField(candidatesByName[jsonName])
            if false == ok {
                continue
            }

            instance.addFieldProperty(winner, jsonName, properties, required, depth)
        }

        if false == fallbackSettled {
            fallback = dominantFallback(fallbacks)
            fallbackSettled = 0 < len(fallbacks)
        }

        embedQueue = nextLevel
        embedCount = nextCount
    }

    return fallback
}

/* dominantFallback answers the one fallback of the shallowest level that holds any; two there cancel, and encoding/json then drops the members no field names */
func dominantFallback(level []reflect.StructField) *reflect.StructField {
    if 1 != len(level) {
        return nil
    }

    return &level[0]
}

func (instance *schemaBuilder) addFieldProperty(
    candidate embeddedCandidate,
    jsonName string,
    properties map[string]*Schema,
    required *[]string,
    depth int,
) {
    field := candidate.field
    option, hasStringOption := jsonStringOptionOf(field)

    propertySchema := instance.buildSchemaAtDepth(field.Type, depth+1)
    if true == hasStringOption && directionRequest == instance.direction && true == option.writesOwnCodec {
        /* the option binds a decoded body whatever codec writes the value */
        propertySchema = withNullable(scalarSchema(option.kind), option.isPointer)
    }

    /* the validator reads a json.Number as the text it is in Go, so the rules are judged on a string and the wire type is put back after them */
    isJsonNumber := dereferencedType(field.Type) == jsonNumberType && "number" == propertySchema.Type
    if true == isJsonNumber {
        propertySchema.Type = "string"
    }

    tagRejectsAllValues, judgedSchema := applyFieldValidation(propertySchema, field, instance.components)

    /* a fixed-length array never falls below notEmpty's floor, so the floor is dropped, unless another rule's contradiction still needs it */
    if true == fixedArrayNotEmptyIsVacuous(field) && nil == propertySchema.MaxItems {
        propertySchema.MinItems = nil
    }

    /* a referenced component's floor is stamped beside the schema and moved onto the reference after the fixed-array corrections and before the contradiction, which stays last */
    liftValidationFacetsOntoReference(propertySchema)

    /* a zero-length fixed array under notEmpty rejects every payload */
    if true == fixedArrayNotEmptyIsUnsatisfiable(field) {
        markFieldUnsatisfiable(propertySchema)
    }

    /* decided on the bare scalar schema, before quoting, since the validator sees the decoded value; a rule set rejecting every value rejects the absent field too, its zero value */
    fieldRequired := true == isRequired(field, propertySchema) ||
        true == pointerBoundRequiresPresence(field) ||
        true == zeroValueRejectsAbsentProperty(field, judgedSchema) ||
        true == tagRejectsAllValues ||
        true == absentStructFailsItsOwnRules(field.Type, propertySchema, instance.components) ||
        (reflect.Ptr != field.Type.Kind() && true == referencedComponentRejectsAll(propertySchema, instance.components))

    if true == hasStringOption && true == option.contradictsItself() {
        instance.noteUnreadableStringOption(candidate)
    }

    if true == hasStringOption && directionRequest == instance.direction && true == option.isDescribedAsText() {
        propertySchema = decodedTextSchema(propertySchema, field, option)
    } else if true == hasStringOption && true == option.isQuotedIn(instance.direction) {
        propertySchema = quotedScalarSchema(propertySchema, option.kind, option.isPointer)
    } else {
        applyUnsignedLowerBound(propertySchema, field.Type)
    }

    if true == isJsonNumber && false == hasStringOption {
        acceptsNothing := nil != propertySchema.MinLength && nil != propertySchema.MaxLength && *propertySchema.MinLength > *propertySchema.MaxLength

        propertySchema.Type = "number"
        propertySchema.Format = ""
        propertySchema.Pattern = ""
        propertySchema.MinLength = nil
        propertySchema.MaxLength = nil

        if true == acceptsNothing {
            applyEmptyValueSpace(propertySchema)
        }
    }

    propertySchema.holdsStructs = holdsStructsInAnArray(field.Type)

    properties[jsonName] = propertySchema

    if true == fieldRequired {
        *required = append(*required, jsonName)
    }
}

/* applyUnsignedLowerBound stamps a zero floor on an unsigned field, raise-only, so it never weakens a bound the validator placed at or above zero. */
func applyUnsignedLowerBound(schema *Schema, fieldType reflect.Type) {
    if nil == fieldType {
        return
    }

    fieldType = dereferencedType(fieldType)

    switch fieldType.Kind() {
    case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
        if "integer" != schema.Type {
            return
        }

        if nil != schema.Minimum && 0 <= *schema.Minimum {
            return
        }

        floor := float64(0)
        schema.Minimum = &floor
        schema.ExclusiveMinimum = nil
    }
}

/* codecInterface names the interface encoding/json decodes a value through, UnmarshalJSON before UnmarshalText */
type codecInterface int

const (
    codecNone codecInterface = iota
    codecJson
    codecText
)

/* jsonStringOption is a ",string" option encoding/json honours: the scalar kind it binds and the codecs of the field's type */
type jsonStringOption struct {
    kind           reflect.Kind
    isPointer      bool
    writesOwnCodec bool
    writesJson     bool
    /* addressWrites counts a codec declared on the pointer too, which writes an addressable value */
    addressWrites bool
    reads         codecInterface
}

/* isQuotedIn reports whether the scalar is advertised quoted: a type with its own codec is written through it, the option unread, while the option always binds a decoded body. A string's double-encoded form has no faithful schema and is left alone. */
func (instance jsonStringOption) isQuotedIn(direction schemaDirection) bool {
    if reflect.String == instance.kind {
        return false
    }

    return directionRequest == direction || false == instance.writesOwnCodec
}

/* isDescribedAsText reports a request form whose rules say nothing of the text sent: a value its own reader decodes, or a double-encoded string beside a response that says nothing of its shape */
func (instance jsonStringOption) isDescribedAsText() bool {
    return codecNone != instance.reads || (reflect.String == instance.kind && true == instance.writesJson)
}

/* stringOptionUnreadBesideReader asks the encoding/json of the build whether it hands a type's own reader the value as sent: Go 1.27 does, the ",string" option unread, while Go 1.26 hands it the content of the string the option asks for */
var stringOptionUnreadBesideReader = func() bool {
    var probe struct {
        Value textReadingProbe `json:"value,string"`
    }

    return nil == json.Unmarshal([]byte(`{"value":"5"}`), &probe)
}()

type textReadingProbe int

func (instance *textReadingProbe) UnmarshalText(text []byte) error { return nil }

/* contradictsItself reports a type written as "5" that refuses "5": no codec writes it, and its UnmarshalText asks for a string inside the string */
func (instance jsonStringOption) contradictsItself() bool {
    return false == stringOptionUnreadBesideReader && reflect.String != instance.kind && codecText == instance.reads && false == instance.addressWrites
}

/* jsonStringOptionOf answers the ",string" option of a field; encoding/json honours it only on string, integer, float and boolean fields. */
func jsonStringOptionOf(field reflect.StructField) (jsonStringOption, bool) {
    tag := field.Tag.Get("json")
    if "" == tag || "-" == tag {
        return jsonStringOption{}, false
    }

    hasStringOption := false
    for _, option := range strings.Split(tag, ",")[1:] {
        if "string" == option {
            hasStringOption = true
        }
    }

    if false == hasStringOption {
        return jsonStringOption{}, false
    }

    /* encoding/json dereferences exactly one unnamed pointer before applying the option */
    fieldType := field.Type
    isPointer := "" == fieldType.Name() && reflect.Ptr == fieldType.Kind()
    if true == isPointer {
        fieldType = fieldType.Elem()
    }

    if nil == scalarSchema(fieldType.Kind()) {
        return jsonStringOption{}, false
    }

    /* a decoded value is addressable, so a codec declared on the pointer reads it too */
    addressType := reflect.PointerTo(fieldType)

    reads := codecNone
    if true == addressType.Implements(jsonUnmarshalerInterfaceType) {
        reads = codecJson
    } else if true == addressType.Implements(textUnmarshalerInterfaceType) {
        reads = codecText
    }

    writesJson := declaresOwnCodec(fieldType, jsonMarshalerInterfaceType)

    return jsonStringOption{
        kind:           fieldType.Kind(),
        isPointer:      isPointer,
        writesJson:     writesJson,
        writesOwnCodec: true == writesJson || true == declaresOwnCodec(fieldType, textMarshalerInterfaceType),
        addressWrites:  true == addressType.Implements(jsonMarshalerInterfaceType) || true == addressType.Implements(textMarshalerInterfaceType),
        reads:          reads,
    }, true
}

/* scalarSchema answers the schema of a scalar kind, nil for any other */
func scalarSchema(kind reflect.Kind) *Schema {
    switch kind {
    case reflect.String:
        return &Schema{Type: "string"}
    case reflect.Bool:
        return &Schema{Type: "boolean"}
    case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
        reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
        return &Schema{Type: "integer"}
    case reflect.Float32, reflect.Float64:
        return &Schema{Type: "number"}
    }

    return nil
}

/* decodedTextSchema describes the text of a ",string" field: the judged schema is the decoded value's, so its bounds say nothing of the text and are named instead */
func decodedTextSchema(judged *Schema, field reflect.StructField, option jsonStringOption) *Schema {
    schema := &Schema{Type: "string", Nullable: judged.Nullable}

    if codecJson == option.reads && true == stringOptionUnreadBesideReader {
        schema.Type = ""
    } else if codecText == option.reads && false == stringOptionUnreadBesideReader {
        schema.Description = "a JSON string inside a string"
        schema.Pattern = `^".*"$`
    }

    if true == scalarSchemaRejectsAll(judged) || true == stringSchemaRejectsAll(judged) || true == unsignedWindowIsEmpty(judged, option.kind) {
        applyEmptyValueSpace(schema)

        return schema
    }

    unmodeledRules := []string{}
    for _, rule := range parsedTagRules(field.Tag.Get("validate")) {
        if "" != rule.name && (reflect.String == option.kind || true == namesTheDecodedNumber(rule.name)) {
            unmodeledRules = append(unmodeledRules, rule.name)
        }
    }

    noteUnmodeledRules(schema, unmodeledRules)

    return schema
}

func stringSchemaRejectsAll(schema *Schema) bool {
    return "string" == schema.Type && nil != schema.MinLength && nil != schema.MaxLength && *schema.MinLength > *schema.MaxLength
}

/* namesTheDecodedNumber reports a rule on a number that no schema of its text models */
func namesTheDecodedNumber(ruleName string) bool {
    return "greaterThan" == ruleName || "lessThan" == ruleName || false == mirrorModelsRule(ruleName)
}

/* ParseFloat accepts more than JSON's number grammar, so a quoted float takes no pattern */
func quotedScalarSchema(original *Schema, valueKind reflect.Kind, isPointer bool) *Schema {
    quoted := &Schema{Type: "string", Nullable: original.Nullable}

    if true == scalarSchemaRejectsAll(original) {
        /* a nullable empty value space accepts exactly the null literal */
        if true == original.Nullable {
            quoted.Enum = &[]any{"null"}

            return quoted
        }

        applyEmptyValueSpace(quoted)

        return quoted
    }

    if true == unsignedWindowIsEmpty(original, valueKind) {
        applyEmptyValueSpace(quoted)

        return quoted
    }

    nullAccepted := quotedNullAccepted(original, isPointer)

    switch valueKind {
    case reflect.Bool:
        if true == nullAccepted {
            quoted.Enum = &[]any{"true", "false", "null"}
        } else {
            quoted.Enum = &[]any{"true", "false"}
        }
    case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
        if true == nullAccepted {
            quoted.Pattern = "^(-?[0-9]+|null)$"
        } else {
            quoted.Pattern = "^-?[0-9]+$"
        }
    case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
        if true == nullAccepted {
            quoted.Pattern = "^([0-9]+|null)$"
        } else {
            quoted.Pattern = "^[0-9]+$"
        }
    case reflect.Float32, reflect.Float64:
        if false == nullAccepted {
            quoted.Not = &Schema{Enum: &[]any{"null"}}
        }
    }

    return quoted
}

/* unsignedWindowIsEmpty reports an unsigned target under a negative ceiling, or an exclusive one at zero, an empty value space the kind-blind window check cannot see */
func unsignedWindowIsEmpty(schema *Schema, valueKind reflect.Kind) bool {
    switch valueKind {
    case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
        if nil == schema.Maximum {
            return false
        }

        return 0 > *schema.Maximum || (0 == *schema.Maximum && nil != schema.ExclusiveMaximum && true == *schema.ExclusiveMaximum)
    }

    return false
}

/* quotedNullAccepted follows what the validator accepts after a quoted "null": on a pointer target the Nullable flag, on a bare scalar whether the window still admits zero. */
func quotedNullAccepted(original *Schema, isPointer bool) bool {
    if true == isPointer {
        return original.Nullable
    }

    if nil != original.Minimum {
        if 0 < *original.Minimum {
            return false
        }

        if 0 == *original.Minimum && nil != original.ExclusiveMinimum && true == *original.ExclusiveMinimum {
            return false
        }
    }

    if nil != original.Maximum {
        if 0 > *original.Maximum {
            return false
        }

        if 0 == *original.Maximum && nil != original.ExclusiveMaximum && true == *original.ExclusiveMaximum {
            return false
        }
    }

    return true
}

func scalarSchemaRejectsAll(schema *Schema) bool {
    if "integer" == schema.Type || "number" == schema.Type {
        if nil == schema.Minimum || nil == schema.Maximum {
            return false
        }

        exclusiveMinimum := nil != schema.ExclusiveMinimum && true == *schema.ExclusiveMinimum
        exclusiveMaximum := nil != schema.ExclusiveMaximum && true == *schema.ExclusiveMaximum

        if *schema.Minimum == *schema.Maximum {
            return true == exclusiveMinimum || true == exclusiveMaximum
        }

        if "integer" == schema.Type && true == exclusiveMinimum && true == exclusiveMaximum {
            return *schema.Maximum-*schema.Minimum <= 1
        }

        return *schema.Minimum > *schema.Maximum
    }

    if "boolean" == schema.Type && 2 == len(schema.AllOf) {
        return nil != schema.AllOf[0].Enum && nil != schema.AllOf[1].Enum
    }

    return false
}

/* zeroValueRejectsAbsentProperty reports whether the zero value an omitted property decodes to fails the field's constraints, which the validator checks on every tagged field; such a field is listed required. */
func zeroValueRejectsAbsentProperty(field reflect.StructField, schema *Schema) bool {
    isPointer := reflect.Ptr == field.Type.Kind()

    for _, rule := range parsedTagRules(field.Tag.Get("validate")) {
        name, parameters := rule.name, rule.parameters

        switch name {
        case "min":
            /* an omitted pointer stays nil, which the length constraint accepts, so the field stays optional */
            if true == isPointer || "string" != schema.Type || true == isStructuralStringFormat(schema.Format) {
                continue
            }
            valueString, exists := parameters["value"]
            if false == exists {
                continue
            }
            bound, parsedOk := parseBoundStrict(valueString)
            if false == parsedOk {
                continue
            }
            if bound >= 1 {
                return true
            }
        case "greaterThan":
            if true == isPointer || ("integer" != schema.Type && "number" != schema.Type) {
                continue
            }
            valueString, exists := parameters["value"]
            if false == exists {
                continue
            }
            bound, parsedOk := parseBoundStrict(valueString)
            if false == parsedOk {
                continue
            }
            if bound >= 0 {
                return true
            }
        case "lessThan":
            if true == isPointer || ("integer" != schema.Type && "number" != schema.Type) {
                continue
            }
            valueString, exists := parameters["value"]
            if false == exists {
                continue
            }
            bound, parsedOk := parseBoundStrict(valueString)
            if false == parsedOk {
                continue
            }
            if bound <= 0 {
                return true
            }
        }
    }

    return false
}

func pointerBoundRequiresPresence(field reflect.StructField) bool {
    if reflect.Ptr != field.Type.Kind() {
        return false
    }

    for _, rule := range parsedTagRules(field.Tag.Get("validate")) {
        name := rule.name
        if "greaterThan" == name || "lessThan" == name {
            return true
        }
    }

    return false
}

func dominantEmbeddedField(group []embeddedCandidate) (embeddedCandidate, bool) {
    if 1 == len(group) {
        return group[0], true
    }

    taggedIndex := -1
    taggedCount := 0
    for index, candidate := range group {
        if true == hasExplicitJsonName(candidate.field) {
            taggedCount++
            taggedIndex = index
        }
    }

    if 1 == taggedCount {
        return group[taggedIndex], true
    }

    return embeddedCandidate{}, false
}

/* dereferencedType strips pointers under a bound, since a named pointer type can dereference to itself; a chain that outlasts the bound reads as not the kind asked about. */
func dereferencedType(targetType reflect.Type) reflect.Type {
    for hop := 0; hop < maximumSchemaDepth; hop++ {
        if reflect.Ptr != targetType.Kind() {
            return targetType
        }

        targetType = targetType.Elem()
    }

    return targetType
}

func hasExplicitJsonName(field reflect.StructField) bool {
    return "-" != field.Tag.Get("json") && "" != exactjson.TagName(field)
}

func isPromotedEmbed(field reflect.StructField) bool {
    if false == field.Anonymous {
        return exactjson.EmbedStruct == exactjson.EmbedOptionOf(field)
    }

    tag := field.Tag.Get("json")
    if "-" == tag {
        return false
    }

    if "" != exactjson.TagName(field) {
        return false
    }

    embedded := dereferencedType(field.Type)

    return reflect.Struct == embedded.Kind()
}

/* differs from promotesValidationTimeCodec on purpose: the validator also asks the decode side */
func promotesEmbeddedTimeCodec(structType reflect.Type) bool {
    if false == structType.Implements(jsonMarshalerInterfaceType) {
        return false
    }

    origin, depth, resolved := promotedMarshalerOrigin(structType, make(map[reflect.Type]bool))
    if false == resolved {
        return false
    }

    return 0 < depth && timeType == origin
}

/* encoding/json writes a slice of bytes as base64 only where the element has no codec of its own, asked of its pointer since a slice's elements are addressable */
func isWrittenAsBase64(elementType reflect.Type) bool {
    pointerType := reflect.PointerTo(elementType)

    return reflect.Uint8 == elementType.Kind() &&
        false == pointerType.Implements(jsonMarshalerInterfaceType) &&
        false == pointerType.Implements(textMarshalerInterfaceType)
}

/* declaresOwnCodec reports whether targetType's value method set carries the codec and declares it itself; a codec promoted from an embed keeps the rules of promotesEmbeddedTimeCodec and the object schema. */
func declaresOwnCodec(targetType reflect.Type, codecInterfaceType reflect.Type) bool {
    if false == targetType.Implements(codecInterfaceType) {
        return false
    }

    if reflect.Struct != targetType.Kind() {
        return true
    }

    origin, depth, resolved := promotedCodecOrigin(targetType, codecInterfaceType, make(map[reflect.Type]bool))

    return true == resolved && 0 == depth && targetType == origin
}

/* the shallowest wins and a tie promotes nothing */
func promotedMarshalerOrigin(targetType reflect.Type, path map[reflect.Type]bool) (reflect.Type, int, bool) {
    return promotedCodecOrigin(targetType, jsonMarshalerInterfaceType, path)
}

func promotedCodecOrigin(targetType reflect.Type, codecInterfaceType reflect.Type, path map[reflect.Type]bool) (reflect.Type, int, bool) {
    if timeType == targetType {
        return timeType, 0, true
    }

    if reflect.Struct != targetType.Kind() {
        return targetType, 0, true
    }

    if true == path[targetType] {
        return nil, 0, false
    }
    path[targetType] = true
    defer delete(path, targetType)

    var winner reflect.Type
    winnerDepth := 0
    winnerCount := 0

    for index := 0; index < targetType.NumField(); index++ {
        field := targetType.Field(index)
        if false == field.Anonymous {
            continue
        }

        if false == field.Type.Implements(codecInterfaceType) {
            continue
        }

        embedded := field.Type
        if reflect.Ptr == embedded.Kind() {
            embedded = dereferencedType(embedded)

            /* a pointer-receiver codec cannot be followed through the embed, so the origin is unresolved */
            if false == embedded.Implements(codecInterfaceType) {
                return nil, 0, false
            }
        }

        origin, originDepth, resolved := promotedCodecOrigin(embedded, codecInterfaceType, path)
        if false == resolved {
            return nil, 0, false
        }

        originDepth++

        if 0 == winnerCount || originDepth < winnerDepth {
            winner = origin
            winnerDepth = originDepth
            winnerCount = 1

            continue
        }

        if originDepth == winnerDepth {
            winnerCount++
        }
    }

    /* no embed carries a codec, or the shallowest ones tie and promote none: the method the caller found in the method set is declared on targetType */
    if 1 != winnerCount {
        return targetType, 0, true
    }

    return winner, winnerDepth, true
}

func withNullable(schema *Schema, nullable bool) *Schema {
    if false == nullable {
        return schema
    }

    if "" != schema.Reference {
        return &Schema{
            AllOf:    []*Schema{{Reference: schema.Reference}},
            Nullable: true,
        }
    }

    schema.Nullable = true

    return schema
}

func jsonFieldName(field reflect.StructField) (string, bool) {
    tag := field.Tag.Get("json")
    if "-" == tag {
        return "", true
    }

    if name := exactjson.TagName(field); "" != name {
        return name, false
    }

    return field.Name, false
}

/* required only when the validator turns its absence into a 400 */
func isRequired(field reflect.StructField, schema *Schema) bool {
    /* an omitted pointer or interface field dereferences to nothing, which notBlank rejects as "this field is required" */
    absenceIsNil := reflect.Ptr == field.Type.Kind() || reflect.Interface == field.Type.Kind()

    for _, rule := range parsedTagRules(field.Tag.Get("validate")) {
        name := rule.name

        if "notEmpty" == name {
            /* notEmpty on a non-pointer fixed-length array never rejects, so the field is not required; a pointer to one is, since the validator rejects nil */
            if reflect.Array == field.Type.Kind() && 1 <= field.Type.Len() {
                return false
            }

            return true
        }

        if "notBlank" == name {
            if true == absenceIsNil || ("string" == schema.Type && false == isStructuralStringFormat(schema.Format)) {
                return true
            }
        }
    }

    return false
}

/* an absent struct held by value decodes to its zero value, which the validator walks into, so a required property inside it requires the struct. A struct met again under its own schema is still being built and answers false; requireStructsOfRecursiveTypes settles it. */
func absentStructFailsItsOwnRules(fieldType reflect.Type, schema *Schema, components map[string]*Schema) bool {
    for reflect.Array == fieldType.Kind() && 0 < fieldType.Len() && nil != schema.Items {
        fieldType = fieldType.Elem()
        schema = schema.Items
    }

    if reflect.Struct != fieldType.Kind() {
        return false
    }

    if component := referencedComponent(schema, components); nil != component {
        return 0 < len(component.Required)
    }

    return 0 < len(schema.Required)
}

/* fixedArrayNotEmptyIsUnsatisfiable reports whether a field is a zero-length fixed array carrying notEmpty, for which the validator's length check can never pass, so no payload the spec advertises is ever accepted. */
func fixedArrayNotEmptyIsUnsatisfiable(field reflect.StructField) bool {
    fieldType := dereferencedType(field.Type)

    if reflect.Array != fieldType.Kind() || 0 != fieldType.Len() {
        return false
    }

    for _, rule := range parsedTagRules(field.Tag.Get("validate")) {
        name := rule.name
        if "notEmpty" == name {
            return true
        }
    }

    return false
}

/* fixedArrayNotEmptyIsVacuous reports whether a field is a fixed-length array carrying notEmpty, whose length check can never fail; the type is dereferenced as the unsatisfiable sibling dereferences it. */
func fixedArrayNotEmptyIsVacuous(field reflect.StructField) bool {
    fieldType := dereferencedType(field.Type)

    if reflect.Array != fieldType.Kind() || 1 > fieldType.Len() {
        return false
    }

    for _, rule := range parsedTagRules(field.Tag.Get("validate")) {
        name := rule.name
        if "notEmpty" == name {
            return true
        }
    }

    return false
}

/* byte and date-time mark a non-string value rendered as a string, which the validator's string constraints refuse; email annotates a genuine string and the later string facets still apply to it. */
func isStructuralStringFormat(format string) bool {
    return "" != format && "email" != format
}

/* applyFieldValidation reads the field's tag onto its schema and answers whether every value is refused, with the schema of what the validator judges: the number, for a numeric kind whose MarshalText writes a string, the field's own otherwise. */
func applyFieldValidation(schema *Schema, field reflect.StructField, components map[string]*Schema) (bool, *Schema) {
    validateTag := field.Tag.Get("validate")

    numericType := numericSchemaType(dereferencedType(field.Type).Kind())
    if "" == numericType || "string" != schema.Type {
        rejectsAll := applyValidation(schema, validateTag, components)

        return true == applyTextCodecContradiction(schema, field) || true == rejectsAll, schema
    }

    judgedSchema := &Schema{Type: numericType, Nullable: schema.Nullable}
    if true == applyValidation(judgedSchema, validateTag, components) {
        markFieldUnsatisfiable(schema)

        return true, judgedSchema
    }

    schema.Nullable = judgedSchema.Nullable
    if true == tagRefusesNonStringValue(validateTag) {
        applyEmptyValueSpace(schema)

        return false, judgedSchema
    }

    /* a bound on the number says nothing of the text written for it, so the rule is named instead */
    unmodeledRules := []string{}
    for _, rule := range parsedTagRules(validateTag) {
        if "" != rule.name && true == namesTheDecodedNumber(rule.name) {
            unmodeledRules = append(unmodeledRules, rule.name)
        }
    }

    noteUnmodeledRules(schema, unmodeledRules)

    return false, judgedSchema
}

func numericSchemaType(kind reflect.Kind) string {
    switch kind {
    case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
        reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
        return "integer"
    case reflect.Float32, reflect.Float64:
        return "number"
    default:
        return ""
    }
}

/* applyTextCodecContradiction corrects a type whose MarshalText writes a string over another Go kind: the validator reads the kind, so a rule that kind cannot pass leaves no value but null. It reports whether every value is refused. */
func applyTextCodecContradiction(schema *Schema, field reflect.StructField) bool {
    kind := dereferencedType(field.Type).Kind()
    if "string" != schema.Type || true == isStructuralStringFormat(schema.Format) || reflect.String == kind || reflect.Interface == kind {
        return false
    }

    validateTag := field.Tag.Get("validate")
    holdsElements := reflect.Array == kind || reflect.Slice == kind || reflect.Map == kind

    if true == tagNamesRule(validateTag, "notBlank") || (false == holdsElements && true == tagRequiresNonEmptyValue(validateTag)) {
        markFieldUnsatisfiable(schema)

        return true
    }

    if false == tagRefusesNonStringValue(validateTag) {
        return false
    }

    if true == schema.Nullable {
        applyEmptyValueSpace(schema)

        return false
    }

    markFieldUnsatisfiable(schema)

    return true
}

func tagNamesRule(validateTag string, name string) bool {
    for _, rule := range parsedTagRules(validateTag) {
        if name == rule.name {
            return true
        }
    }

    return false
}

/* parseBoundStrict must accept exactly the bounds the validator's parseIntStrict accepts, both being strconv.Atoi. Change one only with the other and TestLockstepNumericBoundAgreesWithValidator. */
func parseBoundStrict(valueString string) (int, bool) {
    parsed, err := strconv.Atoi(valueString)
    if nil != err {
        return 0, false
    }

    return parsed, true
}

/* publishedBound answers the json number a floor or a ceiling is published as, and whether it excludes itself: past 2^53 the number nearest to the bound may stand on its loose side, and the document would admit a value the validator refuses. It is then moved past the bound, toward direction, and admits itself */
func publishedBound(parsed int, direction int) (float64, bool) {
    exact := big.NewInt(int64(parsed))

    for value := float64(parsed); ; value = math.Nextafter(value, math.Inf(direction)) {
        /* a reader takes either the text, which encoding/json writes with the fewest digits that read back, or the double it reads as */
        text, _ := new(big.Int).SetString(strconv.FormatFloat(value, 'f', -1, 64), 10)
        double, _ := big.NewFloat(value).Int(nil)

        textSide := direction * text.Cmp(exact)
        doubleSide := direction * double.Cmp(exact)

        if 0 == textSide && 0 == doubleSide {
            return value, true
        }

        if 0 < textSide && 0 < doubleSide {
            return value, false
        }
    }
}

/* applyValidation reads a field's validate tag onto its schema and reports whether the rule set rejects every value — the caller's cue to list the field required, since the absent zero value goes through the same rules. */
func applyValidation(schema *Schema, validateTag string, components map[string]*Schema) bool {
    if true == tagHasInvalidSyntax(validateTag) {
        /* the validator refuses a malformed tag before examining any value, while splitRule here is lenient, so the syntax is checked first and the field advertised unsatisfiable */
        markFieldUnsatisfiable(schema)
        return true
    }

    if true == tagHasBareParameterizedConstraint(validateTag) {
        /* a parameterized rule named without parameters fails closed in the validator, so the field accepts no value */
        markFieldUnsatisfiable(schema)
        return true
    }

    if true == tagHasUnconsumedParameterizedParameters(validateTag) {
        /* a parameterizable constraint given parameters without its recognized key fails closed in the validator, so the field accepts no value */
        markFieldUnsatisfiable(schema)
        return true
    }

    if true == tagHasEmptyRegexPattern(validateTag) {
        /* the validator refuses an empty regex pattern at construction, so the field accepts no value */
        markFieldUnsatisfiable(schema)
        return true
    }

    if "" != schema.Reference || nil != schema.AllOf {
        /* the reference is resolved to the component it names, since notEmpty rejects a struct but measures a named collection's length */
        referencedKind := referencedCollectionKind(schema, components)

        if true == tagRejectsReferencedValue(validateTag, referencedKind) || true == tagHasParametersOnNonParameterizable(validateTag) || true == tagRejectsAllViaNumericBound(validateTag) {
            markFieldUnsatisfiable(schema)

            return true
        }

        if true == tagRefusesNonStringValue(validateTag) {
            /* min/max and the format constraints refuse the referenced value but pass a nil pointer, so a nullable field keeps only its null */
            if true == schema.Nullable {
                applyEmptyValueSpace(schema)

                return false
            }

            markFieldUnsatisfiable(schema)

            return true
        }

        if "" != referencedKind && true == tagRequiresNonEmptyValue(validateTag) {
            /* a referenced named collection under notEmpty gets the inline floor, stamped beside the schema and moved onto the reference by addFieldProperty */
            schema.Nullable = false
            applyReferencedCollectionFloor(schema, referencedKind)
        }

        unmodeledRules := []string{}
        for _, rule := range parsedTagRules(validateTag) {
            if "" != rule.name && false == mirrorModelsRule(rule.name) {
                unmodeledRules = append(unmodeledRules, rule.name)
            }
        }

        noteUnmodeledRules(schema, unmodeledRules)

        return false
    }

    patterns := []string{}
    rejectsAll := false
    emptyValueSpace := false

    /* a malformed or negative bound fails the rule closed before any value is examined, so this reject-all is decided before the per-kind cases */
    if true == tagRejectsAllViaNumericBound(validateTag) {
        rejectsAll = true
    }

    unmodeledRules := []string{}

    for _, rule := range parsedTagRules(validateTag) {
        name, parameters := rule.name, rule.parameters

        switch name {
        default:
            /* a rule the mirror does not know, a typo or a constraint the application registered, can refuse values no facet expresses, so the document names it instead of advertising its absence */
            if "" != name {
                unmodeledRules = append(unmodeledRules, name)
            }
        case "email":
            if 0 != len(parameters) {
                /* parameters a non-parameterizable constraint cannot consume fail the rule closed in the validator */
                rejectsAll = true

                continue
            }
            /* only a genuine string is annotated; every other shape is refused by the constraint while a nil pointer passes */
            if "string" == schema.Type && false == isStructuralStringFormat(schema.Format) {
                schema.Format = "email"
            } else if "" != schema.Type {
                if true == schema.Nullable {
                    emptyValueSpace = true
                } else {
                    rejectsAll = true
                }
            }
        case "min":
            /* the length constraints refuse every non-string value and pass a nil pointer; a malformed bound and a bare min are decided before the switch */
            if "string" == schema.Type && false == isStructuralStringFormat(schema.Format) {
                if parsed, parsedOk := parseBoundStrict(parameters["value"]); true == parsedOk && 0 <= parsed {
                    value := parsed
                    /* raise-only, so min=0 cannot lower an earlier notEmpty or notBlank floor of 1 */
                    if nil == schema.MinLength || value > *schema.MinLength {
                        schema.MinLength = &value
                    }
                }
            } else if "" != schema.Type {
                if true == schema.Nullable {
                    emptyValueSpace = true
                } else {
                    rejectsAll = true
                }
            }
        case "max":
            /* max measures a genuine string only, so on any other shape every non-null value is refused */
            if "string" == schema.Type && false == isStructuralStringFormat(schema.Format) {
                if parsed, parsedOk := parseBoundStrict(parameters["value"]); true == parsedOk && 0 <= parsed {
                    value := parsed
                    /* tighten-only: a lower ceiling another rule set must not be raised by a looser max */
                    if nil == schema.MaxLength || value < *schema.MaxLength {
                        schema.MaxLength = &value
                    }
                }
            } else if "" != schema.Type {
                if true == schema.Nullable {
                    emptyValueSpace = true
                } else {
                    rejectsAll = true
                }
            }
        /* only "regex" is modelled: the validator registers no "pattern" constraint, and a name the mirror does not model is left out of the schema, which under-constrains rather than contradicts */
        case "regex":
            /* the empty pattern is decided before the switch, so only a non-empty one reaches here */
            if "string" == schema.Type && false == isStructuralStringFormat(schema.Format) {
                pattern := patternParameter(parameters)
                if _, compileErr := regexp.Compile(pattern); nil != compileErr {
                    /* an uncompilable pattern is not emitted; the validator accepts the empty string and nil before its invalid-pattern branch, so the field is advertised as maxLength 0 */
                    zeroLength := 0
                    if nil == schema.MaxLength || 0 < *schema.MaxLength {
                        schema.MaxLength = &zeroLength
                    }
                } else if false == patternReadsAlikeInEcmaScript(pattern) {
                    /* OpenAPI patterns are ECMA-262, so a construct only RE2 reads is left out and named, under-constraining rather than contradicting */
                    unmodeledRules = append(unmodeledRules, name)
                } else {
                    patterns = append(patterns, pattern)
                }
            } else if "" != schema.Type {
                /* the non-string refusal precedes the invalid-pattern branch, so every non-null non-string value is refused */
                if true == schema.Nullable {
                    emptyValueSpace = true
                } else {
                    rejectsAll = true
                }
            }
        case "alpha":
            if 0 != len(parameters) {
                /* parameters a non-parameterizable constraint cannot consume fail the rule closed in the validator */
                rejectsAll = true

                continue
            }
            /* the validator accepts the empty string before its anchored class, so the class is advertised with * rather than +; a non-string shape is refused while nil passes */
            if "string" == schema.Type && false == isStructuralStringFormat(schema.Format) {
                patterns = append(patterns, "^[a-zA-Z]*$")
            } else if "" != schema.Type {
                if true == schema.Nullable {
                    emptyValueSpace = true
                } else {
                    rejectsAll = true
                }
            }
        case "numeric":
            if 0 != len(parameters) {
                rejectsAll = true

                continue
            }
            if "string" == schema.Type && false == isStructuralStringFormat(schema.Format) {
                patterns = append(patterns, "^[0-9]*$")
            } else if "" != schema.Type {
                if true == schema.Nullable {
                    emptyValueSpace = true
                } else {
                    rejectsAll = true
                }
            }
        case "alphanumeric":
            if 0 != len(parameters) {
                rejectsAll = true

                continue
            }
            if "string" == schema.Type && false == isStructuralStringFormat(schema.Format) {
                patterns = append(patterns, "^[a-zA-Z0-9]*$")
            } else if "" != schema.Type {
                if true == schema.Nullable {
                    emptyValueSpace = true
                } else {
                    rejectsAll = true
                }
            }
        case "notBlank":
            if 0 != len(parameters) {
                rejectsAll = true

                continue
            }
            /* notBlank refuses null and every non-string value, so on a non-string shape the field accepts nothing; on a string it rejects the empty value, advertised as minLength 1 over any min=0. Nullable is cleared either way. */
            schema.Nullable = false
            if "string" == schema.Type && false == isStructuralStringFormat(schema.Format) {
                if nil == schema.MinLength || 1 > *schema.MinLength {
                    minLength := 1
                    schema.MinLength = &minLength
                }
            } else if "" != schema.Type {
                rejectsAll = true
            }
        case "notEmpty":
            if 0 != len(parameters) {
                /* parameters a non-parameterizable constraint cannot consume fail the rule closed in the validator */
                rejectsAll = true

                continue
            }
            /* notEmpty rejects null and a zero length, so nullable is cleared and the floor stamped per shape; a struct or any other kind is rejected outright and advertised unsatisfiable */
            schema.Nullable = false
            switch schema.Type {
            case "string":
                if "date-time" == schema.Format {
                    /* a time.Time is a struct to notEmpty and rejected outright, although it is rendered as a date-time string */
                    rejectsAll = true
                } else if nil == schema.MinLength || 1 > *schema.MinLength {
                    minLength := 1
                    schema.MinLength = &minLength
                }
            case "array":
                if nil == schema.MinItems {
                    minItems := 1
                    schema.MinItems = &minItems
                }
            case "object":
                if nil != schema.AdditionalProperties && false == schema.embedsMap {
                    /* a map is an object with additionalProperties, floored by minProperties 1 */
                    if nil == schema.MinProperties {
                        minProperties := 1
                        schema.MinProperties = &minProperties
                    }
                } else {
                    /* an inline struct is rejected outright by notEmpty */
                    rejectsAll = true
                }
            case "":
                /* an interface field carries no type and the validator judges the DECODED dynamic value — a non-empty string or map passes notEmpty — so the field stays satisfiable and unconstrained */
            default:
                /* notEmpty rejects a number or a boolean outright, so the scalar is advertised with an empty value space */
                rejectsAll = true
            }
        case "greaterThan":
            if "integer" == schema.Type || "number" == schema.Type {
                /* greaterThan rejects a null pointer, so nullable is cleared; only a parseable bound reaches the facet, a negative one being legitimate here */
                schema.Nullable = false
                if parsed, parsedOk := parseBoundStrict(parameters["value"]); true == parsedOk {
                    /* the validator enforces every duplicate rule, so the effective floor is the highest bound: raise-only, mirroring the min/max length branches */
                    value, exclusive := publishedBound(parsed, 1)
                    if nil == schema.Minimum || value > *schema.Minimum || (value == *schema.Minimum && true == exclusive) {
                        schema.Minimum = &value
                        schema.ExclusiveMinimum = &exclusive
                    }
                }
            } else if "" != schema.Type {
                /* greaterThan rejects a non-numeric value outright; an interface field stays satisfiable, since the validator judges the decoded value */
                rejectsAll = true
            }
        case "lessThan":
            if "integer" == schema.Type || "number" == schema.Type {
                /* lessThan rejects a null pointer, so nullable is cleared; only a parseable bound reaches the facet, a negative one being legitimate here */
                schema.Nullable = false
                if parsed, parsedOk := parseBoundStrict(parameters["value"]); true == parsedOk {
                    /* the validator enforces every duplicate rule, so the effective ceiling is the lowest bound: tighten-only, mirroring the min/max length branches */
                    value, exclusive := publishedBound(parsed, -1)
                    if nil == schema.Maximum || value < *schema.Maximum || (value == *schema.Maximum && true == exclusive) {
                        schema.Maximum = &value
                        schema.ExclusiveMaximum = &exclusive
                    }
                }
            } else if "" != schema.Type {
                /* lessThan rejects a non-numeric value outright; an interface field stays satisfiable, since the validator judges the decoded value */
                rejectsAll = true
            }
        }
    }

    noteUnmodeledRules(schema, unmodeledRules)

    if 1 == len(patterns) {
        schema.Pattern = patterns[0]
    } else if 1 < len(patterns) {
        /* one OpenAPI pattern holds one expression, so every regex rule becomes an allOf member the client satisfies together */
        for _, pattern := range patterns {
            schema.AllOf = append(schema.AllOf, &Schema{Pattern: pattern})
        }
    }

    if true == rejectsAll {
        markFieldUnsatisfiable(schema)

        return true
    }

    if true == emptyValueSpace {
        /* the field's non-null value space is empty (a nullable non-string shape under a string-only constraint) but the validator still accepts null, so contradict only the value while preserving the nullable advertisement */
        applyEmptyValueSpace(schema)
    }

    return false
}

func referencedCollectionKind(schema *Schema, components map[string]*Schema) string {
    reference := schema.Reference
    if "" == reference {
        /* a nullable field carries its reference as the single member of an allOf wrapper (withNullable), the reference itself having no room for the nullable flag beside it */
        for _, member := range schema.AllOf {
            if "" != member.Reference {
                reference = member.Reference

                break
            }
        }
    }

    followed := map[string]bool{}
    for hop := 0; hop < maximumSchemaDepth; hop++ {
        if "" == reference {
            return ""
        }

        key := strings.TrimPrefix(reference, componentReferencePrefix)
        if true == followed[key] {
            return ""
        }
        followed[key] = true

        resolved, exists := components[key]
        if false == exists || nil == resolved {
            return ""
        }

        if "" != resolved.Reference {
            reference = resolved.Reference

            continue
        }

        if "array" == resolved.Type {
            return "array"
        }

        /* a map renders as an object carrying additionalProperties; a struct renders as an object carrying a fixed property set, beside additionalProperties where it embeds a map, and the placeholder a builder claims a key with carries neither */
        if "object" == resolved.Type && nil != resolved.AdditionalProperties && false == resolved.embedsMap {
            return "object"
        }

        return ""
    }

    return ""
}

/* referencedComponentRejectsAll reports whether a field's schema stands for a component markFieldUnsatisfiable stamped (minProperties above maxProperties). A component unsatisfiable only through a property of its own is not recognized. */
func referencedComponentRejectsAll(schema *Schema, components map[string]*Schema) bool {
    resolved := schema

    reference := schema.Reference
    if "" == reference {
        for _, member := range schema.AllOf {
            if "" != member.Reference {
                reference = member.Reference

                break
            }
        }
    }

    if "" != reference {
        key := strings.TrimPrefix(reference, componentReferencePrefix)
        component, exists := components[key]
        if false == exists || nil == component {
            return false
        }
        resolved = component
    }

    if nil == resolved.MinProperties || nil == resolved.MaxProperties {
        return false
    }

    return *resolved.MinProperties > *resolved.MaxProperties
}

/* applyReferencedCollectionFloor stamps the notEmpty floor for a referenced collection, raise-only and per shape exactly as the inline branches do: minItems 1 for an array, minProperties 1 for a map. */
func applyReferencedCollectionFloor(schema *Schema, referencedKind string) {
    floor := 1

    if "array" == referencedKind {
        if nil == schema.MinItems {
            schema.MinItems = &floor
        }

        return
    }

    if nil == schema.MinProperties {
        schema.MinProperties = &floor
    }
}

/* liftValidationFacetsOntoReference moves a floor stamped beside a $ref into an allOf, since a facet beside a $ref binds nothing; a nullable reference already in an allOf takes the floor as one more member. */
func liftValidationFacetsOntoReference(schema *Schema) {
    if nil == schema.MinItems && nil == schema.MinProperties {
        return
    }

    if "" == schema.Reference && nil == schema.AllOf {
        return
    }

    facets := &Schema{MinItems: schema.MinItems, MinProperties: schema.MinProperties}
    schema.MinItems = nil
    schema.MinProperties = nil

    if "" != schema.Reference {
        schema.AllOf = []*Schema{{Reference: schema.Reference}, facets}
        schema.Reference = ""

        return
    }

    schema.AllOf = append(schema.AllOf, facets)
}

/* patternReadsAlikeInEcmaScript admits a pattern only of constructs RE2 and ECMA-262 both read the same way */
func patternReadsAlikeInEcmaScript(pattern string) bool {
    if true == strings.Contains(pattern, "[[:") || true == strings.Contains(pattern, "[^[:") {
        return false
    }

    inClass := false

    for index := 0; index < len(pattern); index++ {
        switch pattern[index] {
        case '\\':
            if index+1 >= len(pattern) {
                return false
            }

            escaped := pattern[index+1]
            index++

            if ('a' <= escaped && 'z' >= escaped) || ('A' <= escaped && 'Z' >= escaped) {
                switch escaped {
                case 'd', 'D', 'w', 'W', 'b', 'B', 'n', 'r', 't', 'f', 'v':
                case 'x':
                    if index+1 < len(pattern) && '{' == pattern[index+1] {
                        return false
                    }
                default:
                    return false
                }
            }
        case '[':
            if true == inClass {
                continue
            }

            inClass = true

            first := index + 1
            if first < len(pattern) && '^' == pattern[first] {
                first++
            }

            if first < len(pattern) && ']' == pattern[first] {
                return false
            }
        case ']':
            inClass = false
        case '(':
            if false == inClass && index+1 < len(pattern) && '?' == pattern[index+1] && (index+2 >= len(pattern) || ':' != pattern[index+2]) {
                return false
            }
        }
    }

    return true
}

/* mirrorModelsRule names the rules applyValidation models, the ones its rule switch carries */
func mirrorModelsRule(name string) bool {
    switch name {
    case "email", "min", "max", "regex", "alpha", "numeric", "alphanumeric", "notBlank", "notEmpty", "greaterThan", "lessThan":
        return true
    }

    return false
}

/* noteUnmodeledRules names in the description the rules the document does not model; a $ref is wrapped in allOf first, since OpenAPI 3.0 ignores a sibling of $ref */
func noteUnmodeledRules(schema *Schema, unmodeledRules []string) {
    if 0 == len(unmodeledRules) {
        return
    }

    note := "the validator also applies `" + strings.Join(unmodeledRules, "`, `") + "`, which this document does not model; the server may refuse values the schema admits"
    if "" != schema.Description {
        note = schema.Description + "; " + note
    }

    if "" != schema.Reference {
        schema.AllOf = []*Schema{{Reference: schema.Reference}}
        schema.Reference = ""
    }

    schema.Description = note
}

/* markFieldUnsatisfiable advertises a schema no value, null included, satisfies, for a validator that rejects the field outright: it clears Nullable and contradicts the value space. */
func markFieldUnsatisfiable(schema *Schema) {
    schema.Nullable = false
    applyEmptyValueSpace(schema)
}

func applyEmptyValueSpace(schema *Schema) {
    switch schema.Type {
    case "string":
        minLength := 1
        maxLength := 0
        schema.MinLength = &minLength
        schema.MaxLength = &maxLength
    case "integer", "number":
        zero := float64(0)
        exclusive := true
        schema.Minimum = &zero
        schema.Maximum = &zero
        schema.ExclusiveMinimum = &exclusive
        schema.ExclusiveMaximum = &exclusive
    case "boolean":
        /* an empty enum is invalid under OpenAPI 3.0, so a boolean gets two contradictory single-value enums under allOf */
        schema.AllOf = []*Schema{
            {Enum: &[]any{true}},
            {Enum: &[]any{false}},
        }
    case "array":
        minItems := 1
        maxItems := 0
        schema.MinItems = &minItems
        schema.MaxItems = &maxItems
    case "object":
        /* a map (object with additionalProperties) or an inline struct (object with a fixed property set) is contradicted at the object level: a value cannot have both at least one and at most zero properties */
        minProperties := 1
        maxProperties := 0
        schema.MinProperties = &minProperties
        schema.MaxProperties = &maxProperties
    case "":
        /* a $ref may name a collection component, on which draft-04's minProperties and maxProperties bind nothing, so the type-agnostic not: {} is written instead */
        contradiction := &Schema{Not: &Schema{}}
        if "" != schema.Reference {
            schema.AllOf = []*Schema{{Reference: schema.Reference}, contradiction}
            schema.Reference = ""
        } else if nil != schema.AllOf {
            schema.AllOf = append(schema.AllOf, contradiction)
        } else {
            /* an interface field carries neither a type nor a $ref, so there is nothing to conjoin with: the refusal is written directly */
            schema.Not = &Schema{}
        }
    }
}

/* tagHasInvalidSyntax mirrors the validator's own split of a tag into rules, kept in step by hand, so a valid tag never trips it */
func tagHasInvalidSyntax(validateTag string) bool {
    parts := splitRules(validateTag)

    ruleCount := 0
    for _, rule := range parts {
        part := strings.TrimSpace(rule)
        if "" == part {
            continue
        }
        ruleCount++

        openIndex := strings.IndexByte(part, '(')
        equalIndex := strings.IndexByte(part, '=')

        isParenthesized := -1 != openIndex && (-1 == equalIndex || openIndex < equalIndex)

        if true == isParenthesized {
            if false == strings.HasSuffix(part, ")") {
                return true
            }

            name := strings.TrimSpace(part[:openIndex])
            if "" == name {
                return true
            }

            parametersString := strings.TrimSpace(part[openIndex+1 : len(part)-1])
            if false == hasBalancedRuleBrackets(parametersString) {
                return true
            }

            if "" != parametersString {
                for _, pair := range splitRuleParameters(parametersString) {
                    pair = strings.TrimSpace(pair)
                    if "" == pair {
                        continue
                    }

                    separator := strings.IndexByte(pair, '=')
                    if -1 == separator {
                        return true
                    }

                    if "" == strings.TrimSpace(pair[:separator]) {
                        return true
                    }
                }
            }

            continue
        }

        if true == strings.Contains(part, "=") {
            if "" == strings.TrimSpace(part[:equalIndex]) {
                return true
            }
        }
    }

    /* splitRules answers nil for the empty tag and the skip marker, which the validator's own tag door skips before parsing — so a non-nil part list with no rule in it is exactly the shape parseValidationTag refuses with 0 == len(rules) */
    if nil != parts && 0 == ruleCount {
        return true
    }

    return false
}

/* tagHasParametersOnNonParameterizable reports whether a constraint that takes no parameters carries some, which the validator fails closed; it is read before applyValidation returns early for a $ref or allOf schema. */
func tagHasParametersOnNonParameterizable(validateTag string) bool {
    for _, rule := range parsedTagRules(validateTag) {
        name, parameters := rule.name, rule.parameters
        if 0 == len(parameters) {
            continue
        }

        switch name {
        case "email", "alpha", "numeric", "alphanumeric", "notBlank", "notEmpty":
            return true
        }
    }

    return false
}

/* tagHasUnconsumedParameterizedParameters reports whether a parameterizable constraint carries parameters without its recognized key ("value", or "pattern"/"value" for regex), which the validator fails closed. */
func tagHasUnconsumedParameterizedParameters(validateTag string) bool {
    for _, rule := range parsedTagRules(validateTag) {
        name, parameters := rule.name, rule.parameters
        if 0 == len(parameters) {
            continue
        }

        switch name {
        case "min", "max", "greaterThan", "lessThan":
            if _, exists := parameters["value"]; false == exists {
                return true
            }
        case "regex":
            _, hasPattern := parameters["pattern"]
            _, hasValue := parameters["value"]
            if false == hasPattern && false == hasValue {
                return true
            }
        }
    }

    return false
}

/* tagHasBareParameterizedConstraint reports whether min, max, greaterThan, lessThan or regex is named with no parameters, which the validator fails closed. */
func tagHasBareParameterizedConstraint(validateTag string) bool {
    for _, rule := range parsedTagRules(validateTag) {
        name, parameters := rule.name, rule.parameters
        if 0 != len(parameters) {
            continue
        }

        switch name {
        case "min", "max", "greaterThan", "lessThan", "regex":
            return true
        }
    }

    return false
}

/* tagHasEmptyRegexPattern reports whether a regex rule names an explicitly empty pattern, which the validator refuses at construction; the bare and unconsumed-key cases are answered before it. */
func tagHasEmptyRegexPattern(validateTag string) bool {
    for _, rule := range parsedTagRules(validateTag) {
        name, parameters := rule.name, rule.parameters
        if "regex" != name || 0 == len(parameters) {
            continue
        }

        if "" == patternParameter(parameters) {
            return true
        }
    }

    return false
}

func tagRejectsReferencedValue(validateTag string, referencedKind string) bool {
    for _, rule := range parsedTagRules(validateTag) {
        name := rule.name
        switch name {
        case "greaterThan", "lessThan", "notBlank":
            return true
        case "notEmpty":
            if "" == referencedKind {
                return true
            }
        }
    }

    return false
}

/* tagRefusesNonStringValue reports whether a string-only constraint (min, max, email, alpha, numeric, alphanumeric, regex) refuses every non-string value while passing a nil pointer. */
func tagRefusesNonStringValue(validateTag string) bool {
    for _, rule := range parsedTagRules(validateTag) {
        name := rule.name
        switch name {
        case "min", "max", "email", "alpha", "numeric", "alphanumeric", "regex":
            return true
        }
    }

    return false
}

func tagRequiresNonEmptyValue(validateTag string) bool {
    return tagNamesRule(validateTag, "notEmpty")
}

/* a negative greaterThan/lessThan bound is legitimate */
func tagRejectsAllViaNumericBound(validateTag string) bool {
    for _, rule := range parsedTagRules(validateTag) {
        name, parameters := rule.name, rule.parameters
        if "min" != name && "max" != name && "greaterThan" != name && "lessThan" != name {
            continue
        }

        valueString, exists := parameters["value"]
        if false == exists {
            continue
        }

        parsed, parsedOk := parseBoundStrict(valueString)
        if false == parsedOk {
            return true
        }

        if 0 > parsed && ("min" == name || "max" == name) {
            return true
        }
    }

    return false
}

func patternParameter(parameters map[string]string) string {
    if pattern, exists := parameters["pattern"]; true == exists {
        return pattern
    }

    return parameters["value"]
}

/* parsedTagRule is one rule of a validate tag as splitRule reads it; the parameters map is shared by every reader of the memo and is never written after the parse. */
type parsedTagRule struct {
    name       string
    parameters map[string]string
}

/* nothing evicts: a type built with reflect.StructOf per request must not build its tags per request */
var parsedTagRulesCache sync.Map

func parsedTagRules(validateTag string) []parsedTagRule {
    if cached, exists := parsedTagRulesCache.Load(validateTag); true == exists {
        return cached.([]parsedTagRule)
    }

    var rules []parsedTagRule
    for _, rule := range splitRules(validateTag) {
        name, parameters := splitRule(rule)
        rules = append(rules, parsedTagRule{name: name, parameters: parameters})
    }

    /* LoadOrStore rather than Store so a concurrent first touch settles on ONE parse, the rules and their maps being shared by identity */
    stored, _ := parsedTagRulesCache.LoadOrStore(validateTag, rules)

    return stored.([]parsedTagRule)
}

func splitRules(validateTag string) []string {
    trimmed := strings.TrimSpace(validateTag)
    if "" == trimmed || "-" == trimmed {
        return nil
    }

    return splitTopLevelRules(trimmed)
}

/* charClassScanner tracks a regex character class so its members read as literals: a ']' first in the class is a literal, and a nested [:name:] class is tracked apart from the enclosing one. */
type charClassScanner struct {
    inClass            bool
    contentSeen        bool
    caretAllowed       bool
    posixOpenPending   bool
    inPosixElement     bool
    posixDelimiter     rune
    posixDelimiterSeen bool
}

func (instance *charClassScanner) step(character rune) bool {
    if true == instance.inClass {
        if true == instance.inPosixElement {
            if (']' == character) && (true == instance.posixDelimiterSeen) {
                instance.inPosixElement = false
                instance.posixDelimiter = 0
                instance.posixDelimiterSeen = false

                return true
            }

            instance.posixDelimiterSeen = instance.posixDelimiter == character

            return true
        }

        if true == instance.posixOpenPending {
            instance.posixOpenPending = false
            /* RE2 recognizes only [: :] inside a class; [. .] and [= =] are literals, as in the validator's scanner */
            if ':' == character {
                instance.inPosixElement = true
                instance.posixDelimiter = character
                instance.posixDelimiterSeen = false

                return true
            }
        }

        if ('^' == character) && (false == instance.contentSeen) && (true == instance.caretAllowed) {
            instance.caretAllowed = false

            return true
        }

        instance.caretAllowed = false

        if '[' == character {
            instance.contentSeen = true
            instance.posixOpenPending = true

            return true
        }

        if (']' == character) && (true == instance.contentSeen) {
            instance.inClass = false

            return true
        }

        instance.contentSeen = true

        return true
    }

    if '[' == character {
        instance.inClass = true
        instance.contentSeen = false
        instance.caretAllowed = true
        instance.posixOpenPending = false
        instance.inPosixElement = false
        instance.posixDelimiter = 0
        instance.posixDelimiterSeen = false

        return true
    }

    return false
}

func (instance *charClassScanner) noteEscaped() {
    if true == instance.inClass {
        instance.caretAllowed = false
        instance.contentSeen = true
        instance.posixOpenPending = false
        instance.posixDelimiterSeen = false
    }
}

func splitTopLevelRules(input string) []string {
    var parts []string

    bracketsBalanced := hasBalancedRuleBrackets(input)

    current := strings.Builder{}
    parenDepth := 0
    curlyDepth := 0
    wasEscaped := false
    classScanner := charClassScanner{}

    for _, character := range input {
        if true == wasEscaped {
            current.WriteRune(character)
            wasEscaped = false
            classScanner.noteEscaped()
            continue
        }

        if '\\' == character {
            current.WriteRune(character)
            wasEscaped = true
            continue
        }

        if true == bracketsBalanced {
            if true == classScanner.step(character) {
                current.WriteRune(character)
                continue
            }

            if '(' == character {
                parenDepth++
                current.WriteRune(character)
                continue
            }

            if ')' == character {
                if 0 < parenDepth {
                    parenDepth--
                }
                current.WriteRune(character)
                continue
            }

            if '{' == character {
                curlyDepth++
                current.WriteRune(character)
                continue
            }

            if '}' == character {
                if 0 < curlyDepth {
                    curlyDepth--
                }
                current.WriteRune(character)
                continue
            }
        }

        if ',' == character {
            if 0 == parenDepth && 0 == curlyDepth {
                parts = append(parts, current.String())
                current.Reset()
                continue
            }
        }

        current.WriteRune(character)
    }

    parts = append(parts, current.String())

    return parts
}

/* a quote is a literal character, as the validator's splitByCommaOutsideRegexMeta reads it */
func splitRuleParameters(input string) []string {
    var parts []string

    current := strings.Builder{}
    parenDepth := 0
    curlyDepth := 0
    wasEscaped := false
    classScanner := charClassScanner{}

    for _, character := range input {
        if true == wasEscaped {
            current.WriteRune(character)
            wasEscaped = false
            classScanner.noteEscaped()
            continue
        }

        if '\\' == character {
            current.WriteRune(character)
            wasEscaped = true
            continue
        }

        if true == classScanner.step(character) {
            current.WriteRune(character)
            continue
        }

        if '(' == character {
            parenDepth++
            current.WriteRune(character)
            continue
        }

        if ')' == character {
            if 0 < parenDepth {
                parenDepth--
            }
            current.WriteRune(character)
            continue
        }

        if '{' == character {
            curlyDepth++
            current.WriteRune(character)
            continue
        }

        if '}' == character {
            if 0 < curlyDepth {
                curlyDepth--
            }
            current.WriteRune(character)
            continue
        }

        if ',' == character {
            if 0 == parenDepth && 0 == curlyDepth {
                parts = append(parts, current.String())
                current.Reset()
                continue
            }
        }

        current.WriteRune(character)
    }

    parts = append(parts, current.String())

    return parts
}

func hasBalancedRuleBrackets(input string) bool {
    parenDepth := 0
    curlyDepth := 0
    wasEscaped := false
    classScanner := charClassScanner{}

    for _, character := range input {
        if true == wasEscaped {
            wasEscaped = false
            classScanner.noteEscaped()
            continue
        }

        if '\\' == character {
            wasEscaped = true
            continue
        }

        if true == classScanner.step(character) {
            continue
        }

        /* a ']' closing no class is a literal to RE2, as the validator's hasBalancedBrackets reads it */
        switch character {
        case '(':
            parenDepth++
        case ')':
            if 0 == parenDepth {
                return false
            }
            parenDepth--
        case '{':
            curlyDepth++
        case '}':
            if 0 == curlyDepth {
                return false
            }
            curlyDepth--
        }
    }

    return 0 == parenDepth && 0 == curlyDepth && false == classScanner.inClass
}

func splitRule(rule string) (string, map[string]string) {
    trimmed := strings.TrimSpace(rule)
    parameters := make(map[string]string)

    openIndex := strings.IndexByte(trimmed, '(')
    equalIndex := strings.IndexByte(trimmed, '=')
    if -1 != openIndex && true == strings.HasSuffix(trimmed, ")") && (-1 == equalIndex || openIndex < equalIndex) {
        name := strings.TrimSpace(trimmed[:openIndex])
        inner := trimmed[openIndex+1 : len(trimmed)-1]
        for _, pair := range splitRuleParameters(inner) {
            pair = strings.TrimSpace(pair)
            if "" == pair {
                continue
            }

            separator := strings.IndexByte(pair, '=')
            if -1 == separator {
                continue
            }

            key := strings.TrimSpace(pair[:separator])
            if "" == key {
                continue
            }

            parameters[key] = strings.TrimSpace(pair[separator+1:])
        }

        return name, parameters
    }

    if -1 == equalIndex {
        return trimmed, parameters
    }

    parameters["value"] = strings.TrimSpace(trimmed[equalIndex+1:])

    return strings.TrimSpace(trimmed[:equalIndex]), parameters
}
