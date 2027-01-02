package openapi

import (
    "encoding"
    "encoding/base64"
    "encoding/json"
    "maps"
    "math"
    "math/big"
    neturl "net/url"
    "os"
    "os/exec"
    "reflect"
    "regexp"
    "slices"
    "sort"
    "strconv"
    "strings"
    "testing"
    "time"
    "unicode/utf8"

    "github.com/precision-soft/melody/v4/validation"
)

type selfEmbedNode struct {
    *selfEmbedNode
    Value string `json:"value"`
}

type mutualEmbedA struct {
    *mutualEmbedB
    A string `json:"a"`
}

type mutualEmbedB struct {
    *mutualEmbedA
    B string `json:"b"`
}

func TestBuildSchema_SelfEmbedDoesNotHang(t *testing.T) {
    done := make(chan struct{})
    go func() {
        buildSchema(reflect.TypeOf(selfEmbedNode{}), map[string]*Schema{}, map[reflect.Type]string{}, map[reflect.Type]bool{})
        close(done)
    }()

    select {
    case <-done:
    case <-time.After(3 * time.Second):
        t.Fatal("buildSchema hung on a self-embedded struct: embed-promotion walk lacks a visited-type guard")
    }
}

func TestBuildSchema_MutualEmbedDoesNotHang(t *testing.T) {
    done := make(chan struct{})
    go func() {
        buildSchema(reflect.TypeOf(mutualEmbedA{}), map[string]*Schema{}, map[reflect.Type]string{}, map[reflect.Type]bool{})
        close(done)
    }()

    select {
    case <-done:
    case <-time.After(3 * time.Second):
        t.Fatal("buildSchema hung on mutually-embedded structs: embed-promotion walk lacks a visited-type guard")
    }
}

func TestBuildSchema_ByteSliceIsBase64String(t *testing.T) {
    components := map[string]*Schema{}
    names := map[reflect.Type]string{}
    visited := map[reflect.Type]bool{}

    byteSlice := buildSchema(reflect.TypeOf([]byte{}), components, names, visited)
    if "string" != byteSlice.Type || "byte" != byteSlice.Format {
        t.Fatalf("expected []byte to be {string, byte}, got {%q, %q}", byteSlice.Type, byteSlice.Format)
    }

    stringSlice := buildSchema(reflect.TypeOf([]string{}), components, names, visited)
    if "array" != stringSlice.Type {
        t.Fatalf("expected []string to stay an array, got %q", stringSlice.Type)
    }

    byteArray := buildSchema(reflect.TypeOf([4]byte{}), components, names, visited)
    if "array" != byteArray.Type {
        t.Fatalf("expected [4]byte to stay an array, got %q", byteArray.Type)
    }
}

func TestBuildSchema_AmbiguousOwnJsonNameDropped(t *testing.T) {
    components := map[string]*Schema{}
    names := map[reflect.Type]string{}
    visited := map[reflect.Type]bool{}

    stringType := reflect.TypeOf("")
    collisionType := reflect.StructOf([]reflect.StructField{
        {Name: "First", Type: stringType, Tag: `json:"dup"`},
        {Name: "Second", Type: stringType, Tag: `json:"dup"`},
        {Name: "Unique", Type: stringType, Tag: `json:"unique"`},
    })

    schema := buildSchema(collisionType, components, names, visited)

    if _, present := schema.Properties["dup"]; true == present {
        t.Fatalf("expected the ambiguous duplicate json name to be dropped to match encoding/json, got %+v", schema.Properties)
    }
    if _, present := schema.Properties["unique"]; false == present {
        t.Fatalf("expected the unique field to remain, got %+v", schema.Properties)
    }
}

func TestBuildSchema_ParenthesizedValidationConstraintsEmitted(t *testing.T) {
    components := map[string]*Schema{}
    names := map[reflect.Type]string{}
    visited := map[reflect.Type]bool{}

    stringType := reflect.TypeOf("")
    requestType := reflect.StructOf([]reflect.StructField{
        {Name: "Name", Type: stringType, Tag: `json:"name" validate:"notBlank,min(value=3),max(value=64)"`},
        {Name: "Code", Type: stringType, Tag: `json:"code" validate:"regex(pattern=^a{1,2}$)"`},
    })

    schema := buildSchema(requestType, components, names, visited)

    name := schema.Properties["name"]
    if nil == name.MinLength || 3 != *name.MinLength {
        t.Fatalf("expected MinLength 3 from min(value=3), got %v", name.MinLength)
    }
    if nil == name.MaxLength || 64 != *name.MaxLength {
        t.Fatalf("expected MaxLength 64 from max(value=64), got %v", name.MaxLength)
    }

    code := schema.Properties["code"]
    if "^a{1,2}$" != code.Pattern {
        t.Fatalf("expected Pattern ^a{1,2}$ from regex(pattern=^a{1,2}$) (comma inside braces preserved), got %q", code.Pattern)
    }
}

func TestBuildSchema_CharacterClassConstraintsEmitPattern(t *testing.T) {
    components := map[string]*Schema{}
    names := map[reflect.Type]string{}
    visited := map[reflect.Type]bool{}

    stringType := reflect.TypeOf("")
    requestType := reflect.StructOf([]reflect.StructField{
        {Name: "Letters", Type: stringType, Tag: `json:"letters" validate:"alpha"`},
        {Name: "Digits", Type: stringType, Tag: `json:"digits" validate:"numeric"`},
        {Name: "Mixed", Type: stringType, Tag: `json:"mixed" validate:"alphanumeric"`},
    })

    schema := buildSchema(requestType, components, names, visited)

    if "^[a-zA-Z]*$" != schema.Properties["letters"].Pattern {
        t.Fatalf("expected alpha to advertise pattern ^[a-zA-Z]*$ (the validator accepts \"\"), got %q", schema.Properties["letters"].Pattern)
    }
    if "^[0-9]*$" != schema.Properties["digits"].Pattern {
        t.Fatalf("expected numeric to advertise pattern ^[0-9]*$, got %q", schema.Properties["digits"].Pattern)
    }
    if "^[a-zA-Z0-9]*$" != schema.Properties["mixed"].Pattern {
        t.Fatalf("expected alphanumeric to advertise pattern ^[a-zA-Z0-9]*$, got %q", schema.Properties["mixed"].Pattern)
    }
}

func TestBuildSchema_MultiplePatternRulesEmittedAsAllOf(t *testing.T) {
    stringType := reflect.TypeOf("")
    requestType := reflect.StructOf([]reflect.StructField{
        {Name: "Code", Type: stringType, Tag: `json:"code" validate:"regex=^[a-z]+$,alpha"`},
    })

    schema := buildSchema(requestType, map[string]*Schema{}, map[reflect.Type]string{}, map[reflect.Type]bool{})

    code := schema.Properties["code"]
    if nil == code {
        t.Fatalf("expected a code property")
    }

    if 2 != len(code.AllOf) {
        t.Fatalf("expected two pattern rules to be advertised as two allOf members, got %d: %+v", len(code.AllOf), code)
    }

    advertised := map[string]bool{}
    for _, member := range code.AllOf {
        advertised[member.Pattern] = true
    }
    if false == advertised["^[a-z]+$"] || false == advertised["^[a-zA-Z]*$"] {
        t.Fatalf("expected both the regex and the alpha pattern to be advertised as allOf members, got %#v", advertised)
    }
    if "" != code.Pattern {
        t.Fatalf("expected the single pattern slot to stay empty when multiple patterns are emitted via allOf, got %q", code.Pattern)
    }
}

func TestBuildSchema_NotBlankAndNotEmptyEmitMinLength(t *testing.T) {
    components := map[string]*Schema{}
    names := map[reflect.Type]string{}
    visited := map[reflect.Type]bool{}

    stringType := reflect.TypeOf("")
    requestType := reflect.StructOf([]reflect.StructField{
        {Name: "Name", Type: stringType, Tag: `json:"name" validate:"notBlank"`},
        {Name: "Title", Type: stringType, Tag: `json:"title" validate:"notEmpty"`},
        {Name: "Code", Type: stringType, Tag: `json:"code" validate:"notBlank,min(value=4)"`},
    })

    schema := buildSchema(requestType, components, names, visited)

    if name := schema.Properties["name"]; nil == name.MinLength || 1 != *name.MinLength {
        t.Fatalf("expected notBlank to advertise minLength 1 so the spec rejects \"\" like the validator does, got %v", name.MinLength)
    }
    if title := schema.Properties["title"]; nil == title.MinLength || 1 != *title.MinLength {
        t.Fatalf("expected notEmpty to advertise minLength 1, got %v", title.MinLength)
    }

    if code := schema.Properties["code"]; nil == code.MinLength || 4 != *code.MinLength {
        t.Fatalf("expected an explicit min(value=4) to override the notBlank minLength floor, got %v", code.MinLength)
    }
}

func TestBuildSchema_NotEmptyEmitsCollectionFloors(t *testing.T) {
    components := map[string]*Schema{}
    names := map[reflect.Type]string{}
    visited := map[reflect.Type]bool{}

    sliceType := reflect.TypeOf([]string{})
    mapType := reflect.TypeOf(map[string]string{})
    requestType := reflect.StructOf([]reflect.StructField{
        {Name: "Tags", Type: sliceType, Tag: `json:"tags" validate:"notEmpty"`},
        {Name: "Labels", Type: mapType, Tag: `json:"labels" validate:"notEmpty"`},
        {Name: "Plain", Type: sliceType, Tag: `json:"plain"`},
    })

    schema := buildSchema(requestType, components, names, visited)

    if tags := schema.Properties["tags"]; nil == tags.MinItems || 1 != *tags.MinItems {
        t.Fatalf("expected notEmpty on an array field to advertise minItems 1, got %v", tags.MinItems)
    }
    if tags := schema.Properties["tags"]; nil != tags.MinLength {
        t.Fatalf("expected notEmpty on an array field not to advertise a string minLength, got %v", tags.MinLength)
    }
    if labels := schema.Properties["labels"]; nil == labels.MinProperties || 1 != *labels.MinProperties {
        t.Fatalf("expected notEmpty on a map field to advertise minProperties 1, got %v", labels.MinProperties)
    }

    if plain := schema.Properties["plain"]; nil != plain.MinItems {
        t.Fatalf("expected an untagged array field to advertise no minItems, got %v", plain.MinItems)
    }
}

func TestBuildSchema_NotEmptyOnFixedArrayIsVacuous(t *testing.T) {
    components := map[string]*Schema{}
    names := map[reflect.Type]string{}
    visited := map[reflect.Type]bool{}

    arrayType := reflect.TypeOf([2]int{})
    pointerArrayType := reflect.TypeOf(&[2]int{})
    requestType := reflect.StructOf([]reflect.StructField{
        {Name: "Pair", Type: arrayType, Tag: `json:"pair" validate:"notEmpty"`},
        {Name: "MaybePair", Type: pointerArrayType, Tag: `json:"maybe_pair" validate:"notEmpty"`},
    })

    schema := buildSchema(requestType, components, names, visited)

    if pair := schema.Properties["pair"]; nil != pair.MinItems {
        t.Fatalf("expected notEmpty on a fixed-length array to advertise no minItems, got %v", pair.MinItems)
    }

    for _, name := range schema.Required {
        if "pair" == name {
            t.Fatalf("expected a non-pointer fixed-length array not to be required under notEmpty")
        }
    }

    maybeRequired := false
    for _, name := range schema.Required {
        if "maybe_pair" == name {
            maybeRequired = true
        }
    }
    if false == maybeRequired {
        t.Fatalf("expected a pointer-to-fixed-array under notEmpty to stay required")
    }

    if maybePair := schema.Properties["maybe_pair"]; nil != maybePair.MinItems {
        t.Fatalf("expected notEmpty behind a pointer to a fixed-length array to advertise no minItems, got %v", maybePair.MinItems)
    }
}

func TestBuildSchema_FixedArrayNotEmptyKeepsUnsatisfiableMarking(t *testing.T) {
    components := map[string]*Schema{}
    names := map[reflect.Type]string{}
    visited := map[reflect.Type]bool{}

    requestType := reflect.StructOf([]reflect.StructField{
        {Name: "Codes", Type: reflect.TypeOf([3]int{}), Tag: `json:"codes" validate:"notEmpty,min=abc"`},
    })

    schema := buildSchema(requestType, components, names, visited)
    codes := schema.Properties["codes"]

    if nil == codes.MinItems || 1 != *codes.MinItems {
        t.Fatalf("expected the unsatisfiable marking to keep minItems 1, got %v", codes.MinItems)
    }

    if nil == codes.MaxItems || 0 != *codes.MaxItems {
        t.Fatalf("expected the unsatisfiable marking to keep maxItems 0, got %v", codes.MaxItems)
    }
}

func TestBuildSchema_NotEmptyOnScalarIsUnsatisfiable(t *testing.T) {
    components := map[string]*Schema{}
    names := map[reflect.Type]string{}
    visited := map[reflect.Type]bool{}

    intType := reflect.TypeOf(0)
    floatType := reflect.TypeOf(float64(0))
    boolType := reflect.TypeOf(false)
    requestType := reflect.StructOf([]reflect.StructField{
        {Name: "Count", Type: intType, Tag: `json:"count" validate:"notEmpty"`},
        {Name: "Ratio", Type: floatType, Tag: `json:"ratio" validate:"notEmpty"`},
        {Name: "Flag", Type: boolType, Tag: `json:"flag" validate:"notEmpty"`},
        {Name: "Plain", Type: intType, Tag: `json:"plain"`},
    })

    schema := buildSchema(requestType, components, names, visited)

    count := schema.Properties["count"]
    if nil == count.Minimum || 0 != *count.Minimum || nil == count.Maximum || 0 != *count.Maximum ||
        nil == count.ExclusiveMinimum || false == *count.ExclusiveMinimum || nil == count.ExclusiveMaximum || false == *count.ExclusiveMaximum {
        t.Fatalf("expected notEmpty on an integer field to advertise an unsatisfiable exclusive range (> 0 and < 0), got %+v", count)
    }
    ratio := schema.Properties["ratio"]
    if nil == ratio.Minimum || nil == ratio.Maximum || nil == ratio.ExclusiveMinimum || nil == ratio.ExclusiveMaximum {
        t.Fatalf("expected notEmpty on a number field to advertise an unsatisfiable exclusive range, got %+v", ratio)
    }

    flag := schema.Properties["flag"]
    if 2 != len(flag.AllOf) {
        t.Fatalf("expected notEmpty on a boolean field to advertise two contradictory allOf enums (unsatisfiable), got %+v", flag)
    }
    if nil == flag.AllOf[0].Enum || 1 != len(*flag.AllOf[0].Enum) || true != (*flag.AllOf[0].Enum)[0] ||
        nil == flag.AllOf[1].Enum || 1 != len(*flag.AllOf[1].Enum) || false != (*flag.AllOf[1].Enum)[0] {
        t.Fatalf("expected the boolean allOf to require both true and false (each a non-empty enum, so spec-valid), got %+v and %+v", flag.AllOf[0], flag.AllOf[1])
    }
    if nil != flag.Enum {
        t.Fatalf("expected no empty top-level enum on the boolean schema (invalid under OAS 3.0), got %+v", flag.Enum)
    }

    if plain := schema.Properties["plain"]; nil != plain.Minimum || nil != plain.Maximum {
        t.Fatalf("expected an untagged integer field to advertise no numeric bound, got %+v", plain)
    }
}

func TestBuildSchema_NotEmptyOnTimeFieldIsUnsatisfiable(t *testing.T) {
    components := map[string]*Schema{}
    names := map[reflect.Type]string{}
    visited := map[reflect.Type]bool{}

    timeFieldType := reflect.TypeOf(time.Time{})
    requestType := reflect.StructOf([]reflect.StructField{
        {Name: "CreatedAt", Type: timeFieldType, Tag: `json:"createdAt" validate:"notEmpty"`},
        {Name: "UpdatedAt", Type: timeFieldType, Tag: `json:"updatedAt" validate:"notBlank"`},
        {Name: "DeletedAt", Type: timeFieldType, Tag: `json:"deletedAt"`},
    })

    schema := buildSchema(requestType, components, names, visited)

    createdAt := schema.Properties["createdAt"]
    if "date-time" != createdAt.Format ||
        nil == createdAt.MinLength || 1 != *createdAt.MinLength ||
        nil == createdAt.MaxLength || 0 != *createdAt.MaxLength {
        t.Fatalf("expected notEmpty on a time.Time field to advertise an unsatisfiable date-time string (minLength 1, maxLength 0), got %+v", createdAt)
    }
    if true == createdAt.Nullable {
        t.Fatalf("expected notEmpty to clear nullable on a time.Time field, got %+v", createdAt)
    }

    updatedAt := schema.Properties["updatedAt"]
    if "date-time" != updatedAt.Format ||
        nil == updatedAt.MinLength || 1 != *updatedAt.MinLength ||
        nil == updatedAt.MaxLength || 0 != *updatedAt.MaxLength {
        t.Fatalf("expected notBlank on a time.Time field to advertise an unsatisfiable date-time string (minLength 1, maxLength 0), got %+v", updatedAt)
    }

    deletedAt := schema.Properties["deletedAt"]
    if "date-time" != deletedAt.Format || nil != deletedAt.MinLength || nil != deletedAt.MaxLength {
        t.Fatalf("expected an untagged time.Time field to advertise an unconstrained date-time string, got %+v", deletedAt)
    }
}

func TestBuildSchema_RegexCharacterClassBracketPreserved(t *testing.T) {
    components := map[string]*Schema{}
    names := map[reflect.Type]string{}
    visited := map[reflect.Type]bool{}

    stringType := reflect.TypeOf("")
    requestType := reflect.StructOf([]reflect.StructField{
        {Name: "Code", Type: stringType, Tag: `json:"code" validate:"regex=^[)]a{2,3}b$"`},
    })

    schema := buildSchema(requestType, components, names, visited)

    code := schema.Properties["code"]
    if "^[)]a{2,3}b$" != code.Pattern {
        t.Fatalf("expected the full pattern ^[)]a{2,3}b$ (a ')' inside a [...] class is a literal, and the comma in {2,3} must not split), matching the runtime validator, got %q", code.Pattern)
    }
}

func TestBuildSchema_MaxBoundWithNonIntegerValueIsUnsatisfiable(t *testing.T) {
    components := map[string]*Schema{}
    names := map[reflect.Type]string{}
    visited := map[reflect.Type]bool{}

    stringType := reflect.TypeOf("")
    requestType := reflect.StructOf([]reflect.StructField{
        {Name: "Name", Type: stringType, Tag: `json:"name" validate:"max=99.5"`},
    })

    schema := buildSchema(requestType, components, names, visited)

    name := schema.Properties["name"]
    if nil == name.MinLength || 1 != *name.MinLength || nil == name.MaxLength || 0 != *name.MaxLength {
        t.Fatalf("expected max=99.5 to advertise an unsatisfiable string (minLength 1, maxLength 0), got %+v", name)
    }
    if 1 != len(schema.Required) || "name" != schema.Required[0] {
        t.Fatalf("expected the reject-all field listed required (the absent zero value goes through the same refused rule), got %v", schema.Required)
    }
}

func TestBuildSchema_NegativeBoundsAreUnsatisfiable(t *testing.T) {
    components := map[string]*Schema{}
    names := map[reflect.Type]string{}
    visited := map[reflect.Type]bool{}

    stringType := reflect.TypeOf("")
    requestType := reflect.StructOf([]reflect.StructField{
        {Name: "Low", Type: stringType, Tag: `json:"low" validate:"min=-5"`},
        {Name: "High", Type: stringType, Tag: `json:"high" validate:"max=-10"`},
    })

    schema := buildSchema(requestType, components, names, visited)

    low := schema.Properties["low"]
    if nil == low.MinLength || 1 != *low.MinLength || nil == low.MaxLength || 0 != *low.MaxLength {
        t.Fatalf("expected min=-5 to advertise an unsatisfiable string (minLength 1, maxLength 0), got: %+v", low)
    }

    high := schema.Properties["high"]
    if nil == high.MinLength || 1 != *high.MinLength || nil == high.MaxLength || 0 != *high.MaxLength {
        t.Fatalf("expected max=-10 to advertise an unsatisfiable string schema (minLength 1, maxLength 0), got: %+v", high)
    }

    if 2 != len(schema.Required) {
        t.Fatalf("expected both reject-all fields listed required (the absent zero value goes through the same refused rule), got %v", schema.Required)
    }
}

func TestApplyValidation_NegativeMaxRejectsNullToo(t *testing.T) {
    nullable := &Schema{Type: "string", Nullable: true}
    applyValidation(nullable, "max(value=-1)", nil)

    if true == nullable.Nullable {
        t.Fatalf("expected a negative max to clear Nullable (the refused rule rejects null with everything else)")
    }
    if nil == nullable.MinLength || 1 != *nullable.MinLength || nil == nullable.MaxLength || 0 != *nullable.MaxLength {
        t.Fatalf("expected the value space contradicted (minLength 1, maxLength 0), got: %+v", nullable)
    }

    nonNullable := &Schema{Type: "string"}
    applyValidation(nonNullable, "max(value=-1)", nil)

    if true == nonNullable.Nullable {
        t.Fatalf("expected a non-nullable string with a negative max to stay non-nullable")
    }
    if nil == nonNullable.MinLength || 1 != *nonNullable.MinLength || nil == nonNullable.MaxLength || 0 != *nonNullable.MaxLength {
        t.Fatalf("expected a non-nullable field advertised fully unsatisfiable (minLength 1, maxLength 0), got: %+v", nonNullable)
    }
}

func TestBuildSchema_UnsignedFieldCarriesZeroFloor(t *testing.T) {
    components := map[string]*Schema{}
    names := map[reflect.Type]string{}
    visited := map[reflect.Type]bool{}

    uintType := reflect.TypeOf(uint(0))
    intType := reflect.TypeOf(0)
    requestType := reflect.StructOf([]reflect.StructField{
        {Name: "Plain", Type: uintType, Tag: `json:"plain"`},
        {Name: "Ceiling", Type: uintType, Tag: `json:"ceiling" validate:"lessThan=0"`},
        {Name: "NegativeCeiling", Type: uintType, Tag: `json:"negative_ceiling" validate:"lessThan=-3"`},
        {Name: "PositiveFloor", Type: uintType, Tag: `json:"positive_floor" validate:"greaterThan=0"`},
        {Name: "RaisedFloor", Type: uintType, Tag: `json:"raised_floor" validate:"greaterThan=5"`},
        {Name: "Signed", Type: intType, Tag: `json:"signed"`},
    })

    schema := buildSchema(requestType, components, names, visited)

    plain := schema.Properties["plain"]
    if nil == plain.Minimum || 0 != *plain.Minimum || nil != plain.ExclusiveMinimum {
        t.Fatalf("expected a bare unsigned field to advertise an inclusive minimum 0, got %+v", plain)
    }

    ceiling := schema.Properties["ceiling"]
    if nil == ceiling.Minimum || 0 != *ceiling.Minimum || nil == ceiling.Maximum || 0 != *ceiling.Maximum ||
        nil == ceiling.ExclusiveMaximum || false == *ceiling.ExclusiveMaximum {
        t.Fatalf("expected lessThan=0 on an unsigned field to advertise an empty window (minimum 0, maximum 0 exclusive), got %+v", ceiling)
    }

    negativeCeiling := schema.Properties["negative_ceiling"]
    if nil == negativeCeiling.Minimum || 0 != *negativeCeiling.Minimum || nil == negativeCeiling.Maximum || -3 != *negativeCeiling.Maximum {
        t.Fatalf("expected lessThan=-3 on an unsigned field to advertise an empty window (minimum 0 above maximum -3), got %+v", negativeCeiling)
    }

    positiveFloor := schema.Properties["positive_floor"]
    if nil == positiveFloor.Minimum || 0 != *positiveFloor.Minimum || nil == positiveFloor.ExclusiveMinimum || false == *positiveFloor.ExclusiveMinimum {
        t.Fatalf("expected greaterThan=0 on an unsigned field to keep its exclusive zero minimum, got %+v", positiveFloor)
    }

    raisedFloor := schema.Properties["raised_floor"]
    if nil == raisedFloor.Minimum || 5 != *raisedFloor.Minimum || nil == raisedFloor.ExclusiveMinimum || false == *raisedFloor.ExclusiveMinimum {
        t.Fatalf("expected greaterThan=5 on an unsigned field to keep its exclusive minimum 5, got %+v", raisedFloor)
    }

    signed := schema.Properties["signed"]
    if nil != signed.Minimum {
        t.Fatalf("expected a bare signed field to advertise no minimum, got %+v", signed)
    }
}

func TestBuildSchema_UnsignedCollectionElementCarriesZeroFloor(t *testing.T) {
    components := map[string]*Schema{}
    names := map[reflect.Type]string{}
    visited := map[reflect.Type]bool{}

    requestType := reflect.StructOf([]reflect.StructField{
        {Name: "List", Type: reflect.TypeOf([]uint{}), Tag: `json:"list"`},
        {Name: "Lookup", Type: reflect.TypeOf(map[string]uint32{}), Tag: `json:"lookup"`},
        {Name: "Fixed", Type: reflect.TypeOf([2]uint16{}), Tag: `json:"fixed"`},
        {Name: "Nested", Type: reflect.TypeOf([][]uint64{}), Tag: `json:"nested"`},
        {Name: "Optional", Type: reflect.TypeOf([]*uint8{}), Tag: `json:"optional"`},
        {Name: "Signed", Type: reflect.TypeOf([]int{}), Tag: `json:"signed"`},
        {Name: "Raw", Type: reflect.TypeOf([]byte{}), Tag: `json:"raw"`},
    })

    schema := buildSchema(requestType, components, names, visited)

    carriesZeroFloor := func(elementSchema *Schema) bool {
        return nil != elementSchema && nil != elementSchema.Minimum && 0 == *elementSchema.Minimum && nil == elementSchema.ExclusiveMinimum
    }

    if false == carriesZeroFloor(schema.Properties["list"].Items) {
        t.Fatalf("expected the items of a []uint to advertise an inclusive minimum 0, got %+v", schema.Properties["list"].Items)
    }

    if false == carriesZeroFloor(schema.Properties["lookup"].AdditionalProperties) {
        t.Fatalf("expected the values of a map[string]uint32 to advertise an inclusive minimum 0, got %+v", schema.Properties["lookup"].AdditionalProperties)
    }

    if false == carriesZeroFloor(schema.Properties["fixed"].Items) {
        t.Fatalf("expected the items of a [2]uint16 to advertise an inclusive minimum 0, got %+v", schema.Properties["fixed"].Items)
    }

    if false == carriesZeroFloor(schema.Properties["nested"].Items.Items) {
        t.Fatalf("expected the innermost items of a [][]uint64 to advertise an inclusive minimum 0, got %+v", schema.Properties["nested"].Items.Items)
    }

    if false == carriesZeroFloor(schema.Properties["optional"].Items) {
        t.Fatalf("expected the items of a []*uint8 to advertise an inclusive minimum 0, got %+v", schema.Properties["optional"].Items)
    }

    if nil != schema.Properties["signed"].Items.Minimum {
        t.Fatalf("expected the items of a []int to advertise no minimum, got %+v", schema.Properties["signed"].Items)
    }

    raw := schema.Properties["raw"]
    if "string" != raw.Type || "byte" != raw.Format || nil != raw.Minimum {
        t.Fatalf("expected a []byte to stay a byte-format string with no minimum, got %+v", raw)
    }
}

func TestBuildSchema_ParenthesizedRegexCommaInGroupPreserved(t *testing.T) {
    components := map[string]*Schema{}
    names := map[reflect.Type]string{}
    visited := map[reflect.Type]bool{}

    stringType := reflect.TypeOf("")
    requestType := reflect.StructOf([]reflect.StructField{
        {Name: "Code", Type: stringType, Tag: `json:"code" validate:"regex(pattern=^(a,b)$)"`},
    })

    schema := buildSchema(requestType, components, names, visited)

    code := schema.Properties["code"]
    if "^(a,b)$" != code.Pattern {
        t.Fatalf("expected Pattern ^(a,b)$ from regex(pattern=^(a,b)$) (comma inside () group preserved, matching the runtime validator), got %q", code.Pattern)
    }
}

func TestBuildSchema_LiteralDashJsonNameNotOmitted(t *testing.T) {
    components := map[string]*Schema{}
    names := map[reflect.Type]string{}
    visited := map[reflect.Type]bool{}

    stringType := reflect.TypeOf("")
    requestType := reflect.StructOf([]reflect.StructField{
        {Name: "Literal", Type: stringType, Tag: `json:"-,"`},
        {Name: "Normal", Type: stringType, Tag: `json:"normal"`},
        {Name: "Omitted", Type: stringType, Tag: `json:"-"`},
    })

    schema := buildSchema(requestType, components, names, visited)

    if _, present := schema.Properties["-"]; false == present {
        t.Fatalf(`expected a property named "-" for the json:"-," field (encoding/json serializes it under the key "-"), got %+v`, schema.Properties)
    }
    if _, present := schema.Properties["normal"]; false == present {
        t.Fatalf("expected the normal field to be present, got %+v", schema.Properties)
    }
    if _, present := schema.Properties["Omitted"]; true == present {
        t.Fatalf(`expected the bare json:"-" field to be omitted, got %+v`, schema.Properties)
    }
}

func TestBuildSchema_EscapedCommaInRegexShorthandPreserved(t *testing.T) {
    components := map[string]*Schema{}
    names := map[reflect.Type]string{}
    visited := map[reflect.Type]bool{}

    stringType := reflect.TypeOf("")
    requestType := reflect.StructOf([]reflect.StructField{
        {Name: "Code", Type: stringType, Tag: `json:"code" validate:"regex=a\\,b,min=5"`},
    })

    schema := buildSchema(requestType, components, names, visited)

    code := schema.Properties["code"]
    if nil == code {
        t.Fatalf("expected a schema for code, got %+v", schema.Properties)
    }
    if `a\,b` != code.Pattern {
        t.Fatalf(`expected pattern a\,b (escaped comma must not split, matching the runtime validator), got %q`, code.Pattern)
    }
    if nil == code.MinLength || 5 != *code.MinLength {
        t.Fatalf("expected MinLength 5 to survive the escaped-comma split, got %v", code.MinLength)
    }
}

func TestBuildSchema_QuotedCommaInRegexParameterIsRefusedAsTheValidatorRefusesIt(t *testing.T) {
    components := map[string]*Schema{}
    names := map[reflect.Type]string{}
    visited := map[reflect.Type]bool{}

    stringType := reflect.TypeOf("")
    requestType := reflect.StructOf([]reflect.StructField{
        {Name: "Code", Type: stringType, Tag: `json:"code" validate:"regex(pattern='a,b')"`},
    })

    schema := buildSchema(requestType, components, names, visited)

    code := schema.Properties["code"]
    if nil == code {
        t.Fatalf("expected a schema for code, got %+v", schema.Properties)
    }
    if "" != code.Pattern {
        t.Fatalf("expected no pattern for a quoted comma the runtime validator refuses, got %q", code.Pattern)
    }
}

func TestBuildSchema_RegexShorthandEndingInParenPreserved(t *testing.T) {
    components := map[string]*Schema{}
    names := map[reflect.Type]string{}
    visited := map[reflect.Type]bool{}

    stringType := reflect.TypeOf("")
    requestType := reflect.StructOf([]reflect.StructField{
        {Name: "Kind", Type: stringType, Tag: `json:"kind" validate:"regex=^(foo|bar)"`},
    })

    schema := buildSchema(requestType, components, names, visited)

    kind := schema.Properties["kind"]
    if nil == kind {
        t.Fatalf("expected a schema for kind, got %+v", schema.Properties)
    }
    if "^(foo|bar)" != kind.Pattern {
        t.Fatalf("expected pattern ^(foo|bar): a shorthand regex value ending in ) must not be mis-parsed as the name(parameters) form, matching the runtime validator, got %q", kind.Pattern)
    }
}

func TestBuildSchema_ExplicitlyTaggedOwnFieldWinsImplicitCollision(t *testing.T) {
    components := map[string]*Schema{}
    names := map[reflect.Type]string{}
    visited := map[reflect.Type]bool{}

    collisionType := reflect.StructOf([]reflect.StructField{
        {Name: "Value", Type: reflect.TypeOf(0)},
        {Name: "Other", Type: reflect.TypeOf(""), Tag: `json:"Value"`},
    })

    schema := buildSchema(collisionType, components, names, visited)

    property, present := schema.Properties["Value"]
    if false == present {
        t.Fatalf("expected the explicitly-tagged field to win the implicit collision, got %+v", schema.Properties)
    }
    if "string" != property.Type {
        t.Fatalf("expected the tagged string field to win, got type %q", property.Type)
    }
}

type EmbedInner struct {
    A string `json:"a"`
    B string `json:"b"`
}

func TestBuildSchema_EmptyNameTagEmbeddedStructPromoted(t *testing.T) {
    components := map[string]*Schema{}
    names := map[reflect.Type]string{}
    visited := map[reflect.Type]bool{}

    stringType := reflect.TypeOf("")
    outerType := reflect.StructOf([]reflect.StructField{
        {Name: "EmbedInner", Anonymous: true, Type: reflect.TypeOf(EmbedInner{}), Tag: `json:",omitempty"`},
        {Name: "C", Type: stringType, Tag: `json:"c"`},
    })

    schema := buildSchema(outerType, components, names, visited)

    for _, name := range []string{"a", "b", "c"} {
        if _, present := schema.Properties[name]; false == present {
            t.Fatalf("expected promoted property %q (encoding/json promotes an embedded struct tagged json:\",omitempty\"), got %+v", name, schema.Properties)
        }
    }

    if _, present := schema.Properties["EmbedInner"]; true == present {
        t.Fatalf("expected the embedded struct to be promoted, not emitted as a nested object property, got %+v", schema.Properties)
    }
}

type SchemaDiamondLeaf struct {
    CreatedBy string `validate:"notBlank"`
}

type SchemaDiamondMiddle struct {
    SchemaDiamondLeaf
}

type SchemaDiamondFirstBranch struct {
    SchemaDiamondMiddle
}

type SchemaDiamondSecondBranch struct {
    SchemaDiamondMiddle
}

type SchemaDiamondPayload struct {
    SchemaDiamondFirstBranch
    SchemaDiamondSecondBranch
    Title string `json:"title" validate:"notBlank"`
}

func TestBuildSchema_AStackedDiamondKeepsThePopulatedProperty(t *testing.T) {
    decoded := SchemaDiamondPayload{}

    if unmarshalErr := json.Unmarshal([]byte(`{"CreatedBy":"filled"}`), &decoded); nil != unmarshalErr {
        t.Fatalf("unexpected error: %v", unmarshalErr)
    }

    if "filled" != decoded.SchemaDiamondFirstBranch.SchemaDiamondMiddle.SchemaDiamondLeaf.CreatedBy {
        t.Fatalf(
            "expected encoding/json to populate the name promoted past the diamond, got %q",
            decoded.SchemaDiamondFirstBranch.SchemaDiamondMiddle.SchemaDiamondLeaf.CreatedBy,
        )
    }

    components := map[string]*Schema{}

    buildSchema(
        reflect.TypeOf(SchemaDiamondPayload{}),
        components,
        map[reflect.Type]string{},
        map[reflect.Type]bool{},
    )

    published, built := components["SchemaDiamondPayload"]
    if false == built {
        t.Fatalf("expected the payload to be registered as a component, got %+v", components)
    }

    if _, present := published.Properties["CreatedBy"]; false == present {
        t.Fatalf("expected the diamond-promoted property to be published, got %+v", published.Properties)
    }
}

type emailReferenceTarget struct {
    Value string `json:"value"`
}

type emailReferenceParent struct {
    Child *emailReferenceTarget `json:"child" validate:"email"`
}

func TestApplyValidation_EmailFormatNotLeakedOntoNullableReferenceWrapper(t *testing.T) {
    components := map[string]*Schema{}
    names := map[reflect.Type]string{}
    visited := map[reflect.Type]bool{}

    buildSchema(reflect.TypeOf(emailReferenceParent{}), components, names, visited)

    parent := components["emailReferenceParent"]
    if nil == parent {
        t.Fatal("expected the parent struct to be registered in components")
    }

    child := parent.Properties["child"]
    if nil == child {
        t.Fatal("expected a 'child' property schema")
    }

    if 0 == len(child.AllOf) {
        t.Fatalf("expected the nullable struct reference to be wrapped in allOf; got %+v", child)
    }

    if "email" == child.Format {
        t.Fatal("the email format leaked onto the allOf-wrapped $ref; a validation keyword must not be a sibling of $ref/allOf")
    }
}

func TestApplyValidation_EmailFormatOnlyOnStringType(t *testing.T) {
    structType := reflect.StructOf([]reflect.StructField{
        {Name: "Mail", Type: reflect.TypeOf(0), Tag: `json:"mail" validate:"email"`},
    })

    schema := buildSchema(structType, map[string]*Schema{}, map[reflect.Type]string{}, map[reflect.Type]bool{})

    mail := schema.Properties["mail"]
    if nil == mail {
        t.Fatalf("expected a mail property")
    }
    if "email" == mail.Format {
        t.Fatalf("email format must not be set on a non-string (integer) field, got format %q", mail.Format)
    }
}

func TestApplyValidation_PointerGreaterLessThanFieldIsRequired(t *testing.T) {
    structType := reflect.StructOf([]reflect.StructField{
        {Name: "Count", Type: reflect.TypeOf((*int)(nil)), Tag: `json:"count" validate:"greaterThan=5"`},
        {Name: "Limit", Type: reflect.TypeOf((*int)(nil)), Tag: `json:"limit" validate:"lessThan=9"`},
    })

    schema := buildSchema(structType, map[string]*Schema{}, map[reflect.Type]string{}, map[reflect.Type]bool{})

    for _, expected := range []string{"count", "limit"} {
        found := false
        for _, required := range schema.Required {
            if expected == required {
                found = true
                break
            }
        }
        if false == found {
            t.Fatalf("a pointer field with greaterThan/lessThan must be required (the validator rejects a nil pointer), missing %q in %#v", expected, schema.Required)
        }
    }
}

func TestApplyValidation_GreaterLessThanMalformedBoundIsUnsatisfiable(t *testing.T) {
    floatType := reflect.TypeOf(float64(0))
    structType := reflect.StructOf([]reflect.StructField{
        {Name: "Low", Type: floatType, Tag: `json:"low" validate:"greaterThan=5x"`},
        {Name: "High", Type: floatType, Tag: `json:"high" validate:"lessThan=9y"`},
    })

    schema := buildSchema(structType, map[string]*Schema{}, map[reflect.Type]string{}, map[reflect.Type]bool{})

    for _, name := range []string{"low", "high"} {
        property := schema.Properties[name]
        if nil == property.Minimum || 0 != *property.Minimum || nil == property.ExclusiveMinimum || false == *property.ExclusiveMinimum ||
            nil == property.Maximum || 0 != *property.Maximum || nil == property.ExclusiveMaximum || false == *property.ExclusiveMaximum {
            t.Fatalf("expected the malformed bound on %q to advertise the empty exclusive window, got %+v", name, property)
        }
    }
    if 2 != len(schema.Required) {
        t.Fatalf("expected both reject-all fields listed required, got %v", schema.Required)
    }
}

func TestApplyValidation_GreaterLessThanNonIntegerBoundIsUnsatisfiable(t *testing.T) {
    floatType := reflect.TypeOf(float64(0))
    structType := reflect.StructOf([]reflect.StructField{
        {Name: "Price", Type: floatType, Tag: `json:"price" validate:"greaterThan=9.99"`},
        {Name: "Count", Type: floatType, Tag: `json:"count" validate:"lessThan=130.9"`},
    })

    schema := buildSchema(structType, map[string]*Schema{}, map[reflect.Type]string{}, map[reflect.Type]bool{})

    for _, name := range []string{"price", "count"} {
        property := schema.Properties[name]
        if nil == property.Minimum || 0 != *property.Minimum || nil == property.ExclusiveMinimum || false == *property.ExclusiveMinimum ||
            nil == property.Maximum || 0 != *property.Maximum || nil == property.ExclusiveMaximum || false == *property.ExclusiveMaximum {
            t.Fatalf("expected the non-integer bound on %q to advertise the empty exclusive window, got %+v", name, property)
        }
    }
}

func TestApplyValidation_BareStringConstraintsAreUnsatisfiable(t *testing.T) {
    for _, tag := range []string{"min", "max"} {
        schema := &Schema{Type: "string"}
        applyValidation(schema, tag, nil)
        if nil == schema.MinLength || 1 != *schema.MinLength || nil == schema.MaxLength || 0 != *schema.MaxLength {
            t.Fatalf("expected bare %q to advertise an unsatisfiable string (minLength 1, maxLength 0), got %+v", tag, schema)
        }
    }
}

func TestApplyValidation_BareNumericConstraintsAreUnsatisfiable(t *testing.T) {
    greaterThanSchema := &Schema{Type: "integer"}
    applyValidation(greaterThanSchema, "greaterThan", nil)
    if nil == greaterThanSchema.Minimum || 0 != *greaterThanSchema.Minimum || nil == greaterThanSchema.ExclusiveMinimum || false == *greaterThanSchema.ExclusiveMinimum ||
        nil == greaterThanSchema.Maximum || 0 != *greaterThanSchema.Maximum || nil == greaterThanSchema.ExclusiveMaximum || false == *greaterThanSchema.ExclusiveMaximum {
        t.Fatalf("expected bare greaterThan to advertise the empty exclusive window, got %+v", greaterThanSchema)
    }

    lessThanSchema := &Schema{Type: "number"}
    applyValidation(lessThanSchema, "lessThan", nil)
    if nil == lessThanSchema.Minimum || 0 != *lessThanSchema.Minimum || nil == lessThanSchema.ExclusiveMinimum || false == *lessThanSchema.ExclusiveMinimum ||
        nil == lessThanSchema.Maximum || 0 != *lessThanSchema.Maximum || nil == lessThanSchema.ExclusiveMaximum || false == *lessThanSchema.ExclusiveMaximum {
        t.Fatalf("expected bare lessThan to advertise the empty exclusive window, got %+v", lessThanSchema)
    }
}

func TestApplyValidation_ValuedConstraintsStillHonourTheirValue(t *testing.T) {
    minSchema := &Schema{Type: "string"}
    applyValidation(minSchema, "min(value=3)", nil)
    if nil == minSchema.MinLength || 3 != *minSchema.MinLength {
        t.Fatalf("expected min(value=3) to advertise minLength 3, got %v", minSchema.MinLength)
    }

    greaterThanSchema := &Schema{Type: "integer"}
    applyValidation(greaterThanSchema, "greaterThan(value=5)", nil)
    if nil == greaterThanSchema.Minimum || 5 != *greaterThanSchema.Minimum {
        t.Fatalf("expected greaterThan(value=5) to advertise minimum 5, got %v", greaterThanSchema.Minimum)
    }
}

func TestApplyValidation_BareMinBesideAValuedMinStillFailsClosed(t *testing.T) {
    for _, tag := range []string{"min(value=5),min", "min,min(value=5)"} {
        schema := &Schema{Type: "string"}
        applyValidation(schema, tag, nil)
        if nil == schema.MinLength || 1 != *schema.MinLength || nil == schema.MaxLength || 0 != *schema.MaxLength {
            t.Fatalf("expected %q to advertise an unsatisfiable string (minLength 1, maxLength 0), got %+v", tag, schema)
        }
    }
}

func TestParseBoundStrict(t *testing.T) {
    cases := []struct {
        input  string
        wantOk bool
        want   int
    }{
        {"5", true, 5},
        {"-5", true, -5},
        {"0", true, 0},
        {"+5", true, 5},
        {"007", true, 7},
        {"5abc", false, 0},
        {"1e3", false, 0},
        {"-0.5", false, 0},
        {" 5", false, 0},
        {"abc", false, 0},
        {"", false, 0},
    }

    for _, testCase := range cases {
        got, ok := parseBoundStrict(testCase.input)
        if ok != testCase.wantOk || (true == ok && got != testCase.want) {
            t.Fatalf(
                "parseBoundStrict(%q) = (%d, %v), want (%d, %v)",
                testCase.input, got, ok, testCase.want, testCase.wantOk,
            )
        }
    }
}

func TestApplyValidation_InvalidTagSyntaxIsUnsatisfiable(t *testing.T) {
    for _, tag := range []string{"notEmpty(foo)", "min(x)", "min(5)", "email(x)"} {
        schema := &Schema{Type: "string"}
        applyValidation(schema, tag, nil)

        if nil == schema.MinLength || 1 != *schema.MinLength || nil == schema.MaxLength || 0 != *schema.MaxLength {
            t.Fatalf("expected %q to advertise an unsatisfiable string (minLength 1, maxLength 0), got minLength=%v maxLength=%v", tag, schema.MinLength, schema.MaxLength)
        }
        if true == schema.Nullable {
            t.Fatalf("expected %q to clear nullable on the unsatisfiable field", tag)
        }
    }

    valid := &Schema{Type: "string"}
    applyValidation(valid, "min(value=3)", nil)
    if nil == valid.MinLength || 3 != *valid.MinLength || nil != valid.MaxLength {
        t.Fatalf("expected min(value=3) to stay satisfiable with minLength 3, got minLength=%v maxLength=%v", valid.MinLength, valid.MaxLength)
    }
}

func TestApplyValidation_EmptyRegexPatternIsUnsatisfiable(t *testing.T) {
    for _, tag := range []string{"regex=", "regex(pattern=)"} {
        schema := &Schema{Type: "string", Nullable: true}
        applyValidation(schema, tag, nil)

        if nil == schema.MinLength || 1 != *schema.MinLength || nil == schema.MaxLength || 0 != *schema.MaxLength {
            t.Fatalf("expected %q to advertise an unsatisfiable string (minLength 1, maxLength 0), got %+v", tag, schema)
        }
        if true == schema.Nullable || "" != schema.Pattern {
            t.Fatalf("expected %q to clear nullable and emit no pattern, got %+v", tag, schema)
        }
    }
}

func TestApplyValidation_TagWithZeroRulesIsUnsatisfiable(t *testing.T) {
    for _, tag := range []string{",", " , ", ",,"} {
        schema := &Schema{Type: "string"}
        applyValidation(schema, tag, nil)

        if nil == schema.MinLength || 1 != *schema.MinLength || nil == schema.MaxLength || 0 != *schema.MaxLength {
            t.Fatalf("expected %q to advertise an unsatisfiable string (minLength 1, maxLength 0), got %+v", tag, schema)
        }
    }

    for _, tag := range []string{"", "-", " - ", " "} {
        schema := &Schema{Type: "string"}
        applyValidation(schema, tag, nil)

        if nil != schema.MinLength || nil != schema.MaxLength {
            t.Fatalf("expected the empty/skip tag %q to leave the schema unconstrained, got %+v", tag, schema)
        }
    }
}

type malformedBoundRequest struct {
    Name string `json:"name" validate:"max=abc"`
    Code string `json:"code" validate:"min=xyz"`
}

func TestBuildSchema_MalformedMinMaxBoundIsUnsatisfiable(t *testing.T) {
    components := map[string]*Schema{}
    buildSchema(reflect.TypeOf(malformedBoundRequest{}), components, map[reflect.Type]string{}, map[reflect.Type]bool{})

    schema := components["malformedBoundRequest"]
    if nil == schema {
        t.Fatalf("expected the request schema to be registered in components")
    }

    for _, fieldName := range []string{"name", "code"} {
        property := schema.Properties[fieldName]
        if nil == property || nil == property.MinLength || 1 != *property.MinLength || nil == property.MaxLength || 0 != *property.MaxLength {
            t.Fatalf("expected a malformed numeric tag to advertise an unsatisfiable string schema (minLength 1, maxLength 0), field %q got: %+v", fieldName, property)
        }
    }
}

type malformedNumericBoundRequest struct {
    Floor   int `json:"floor" validate:"greaterThan=abc"`
    Ceiling int `json:"ceiling" validate:"lessThan=xyz"`
}

func TestBuildSchema_MalformedGreaterLessThanBoundIsUnsatisfiable(t *testing.T) {
    components := map[string]*Schema{}
    buildSchema(reflect.TypeOf(malformedNumericBoundRequest{}), components, map[reflect.Type]string{}, map[reflect.Type]bool{})

    schema := components["malformedNumericBoundRequest"]
    if nil == schema {
        t.Fatalf("expected the request schema to be registered in components")
    }

    for _, fieldName := range []string{"floor", "ceiling"} {
        property := schema.Properties[fieldName]
        if nil == property ||
            nil == property.Minimum || 0 != *property.Minimum || nil == property.ExclusiveMinimum || false == *property.ExclusiveMinimum ||
            nil == property.Maximum || 0 != *property.Maximum || nil == property.ExclusiveMaximum || false == *property.ExclusiveMaximum {
            t.Fatalf("expected a malformed numeric bound to advertise an unsatisfiable number schema (>0 and <0), field %q got: %+v", fieldName, property)
        }
    }
}

type byteEmailRequest struct {
    Blob []byte `json:"blob" validate:"email"`
}

func TestBuildSchema_EmailDoesNotClobberStructuralByteFormat(t *testing.T) {
    components := map[string]*Schema{}
    buildSchema(reflect.TypeOf(byteEmailRequest{}), components, map[reflect.Type]string{}, map[reflect.Type]bool{})

    schema := components["byteEmailRequest"]
    if nil == schema {
        t.Fatalf("expected the request schema to be registered in components")
    }

    blob := schema.Properties["blob"]
    if nil == blob || "string" != blob.Type || "byte" != blob.Format {
        t.Fatalf("expected a []byte field to keep format byte even with validate:email, got: %+v", blob)
    }
}

func TestApplyValidation_NotBlankNotEmptyPointerFieldNotNullable(t *testing.T) {
    structType := reflect.StructOf([]reflect.StructField{
        {Name: "Name", Type: reflect.TypeOf((*string)(nil)), Tag: `json:"name" validate:"notBlank"`},
        {Name: "Title", Type: reflect.TypeOf((*string)(nil)), Tag: `json:"title" validate:"notEmpty"`},
        {Name: "Tags", Type: reflect.TypeOf((*[]string)(nil)), Tag: `json:"tags" validate:"notEmpty"`},
        {Name: "Labels", Type: reflect.TypeOf((*map[string]string)(nil)), Tag: `json:"labels" validate:"notEmpty"`},
    })

    schema := buildSchema(structType, map[string]*Schema{}, map[reflect.Type]string{}, map[reflect.Type]bool{})

    for _, name := range []string{"name", "title", "tags", "labels"} {
        property := schema.Properties[name]
        if nil == property {
            t.Fatalf("expected a %q property schema", name)
        }
        if true == property.Nullable {
            t.Fatalf("expected the pointer field %q with notBlank/notEmpty not to be advertised nullable (the validator rejects null), got nullable=true", name)
        }
    }
}

func TestBuildSchema_DegenerateMinZeroDoesNotSuppressNotEmptyFloor(t *testing.T) {
    stringType := reflect.TypeOf("")
    structType := reflect.StructOf([]reflect.StructField{
        {Name: "A", Type: stringType, Tag: `json:"a" validate:"min=0,notEmpty"`},
        {Name: "B", Type: stringType, Tag: `json:"b" validate:"notEmpty,min=0"`},
        {Name: "C", Type: stringType, Tag: `json:"c" validate:"min=0,notBlank"`},
        {Name: "D", Type: stringType, Tag: `json:"d" validate:"notBlank,min=0"`},
        {Name: "E", Type: stringType, Tag: `json:"e" validate:"min=5,notEmpty"`},
    })

    schema := buildSchema(structType, map[string]*Schema{}, map[reflect.Type]string{}, map[reflect.Type]bool{})

    for _, name := range []string{"a", "b", "c", "d"} {
        property := schema.Properties[name]
        if nil == property || nil == property.MinLength || 1 != *property.MinLength {
            t.Fatalf("expected a degenerate min=0 combined with notEmpty/notBlank to advertise minLength 1, field %q got %+v", name, property)
        }
    }

    if e := schema.Properties["e"]; nil == e || nil == e.MinLength || 5 != *e.MinLength {
        t.Fatalf("expected an explicit min=5 to win over the notEmpty floor, got %+v", e)
    }
}

type nestedNamedStruct struct {
    Value string `json:"value"`
}

type notEmptyOnStructRequest struct {
    Named    nestedNamedStruct  `json:"named" validate:"notEmpty"`
    NamedPtr *nestedNamedStruct `json:"namedPtr" validate:"notEmpty"`
    Inline   struct {
        Field string `json:"field"`
    } `json:"inline" validate:"notEmpty"`
}

func isImpossibleObject(schema *Schema) bool {
    if nil == schema {
        return false
    }

    if nil != schema.Not && true == isEmptySchema(schema.Not) {
        return true
    }

    if "object" == schema.Type &&
        nil != schema.MinProperties && 1 == *schema.MinProperties &&
        nil != schema.MaxProperties && 0 == *schema.MaxProperties {
        return true
    }

    if "array" == schema.Type &&
        nil != schema.MinItems && 1 == *schema.MinItems &&
        nil != schema.MaxItems && 0 == *schema.MaxItems {
        return true
    }

    return false
}

func isEmptySchema(schema *Schema) bool {
    if nil == schema {
        return false
    }

    return "" == schema.Reference && "" == schema.Type && 0 == len(schema.Properties) && 0 == len(schema.AllOf) &&
        nil == schema.Items && nil == schema.Not && nil == schema.Enum &&
        nil == schema.MinProperties && nil == schema.MaxProperties &&
        nil == schema.MinItems && nil == schema.MaxItems &&
        nil == schema.MinLength && nil == schema.MaxLength &&
        nil == schema.Minimum && nil == schema.Maximum && "" == schema.Pattern
}

func TestBuildSchema_NotEmptyOnStructIsUnsatisfiable(t *testing.T) {
    components := map[string]*Schema{}
    buildSchema(reflect.TypeOf(notEmptyOnStructRequest{}), components, map[reflect.Type]string{}, map[reflect.Type]bool{})

    schema := components["notEmptyOnStructRequest"]
    if nil == schema {
        t.Fatalf("expected the request schema to be registered in components")
    }

    named := schema.Properties["named"]
    if nil == named || "" != named.Reference || 2 != len(named.AllOf) {
        t.Fatalf("expected named struct notEmpty to wrap the $ref in a contradictory allOf, got %+v", named)
    }
    if "#/components/schemas/nestedNamedStruct" != named.AllOf[0].Reference || false == isImpossibleObject(named.AllOf[1]) {
        t.Fatalf("expected allOf of [$ref, impossible object], got %+v", named)
    }
    if true == named.Nullable {
        t.Fatalf("expected the unsatisfiable struct field to not be advertised as nullable, got %+v", named)
    }

    namedPtr := schema.Properties["namedPtr"]
    if nil == namedPtr || true == namedPtr.Nullable || 0 == len(namedPtr.AllOf) || false == isImpossibleObject(namedPtr.AllOf[len(namedPtr.AllOf)-1]) {
        t.Fatalf("expected pointer-to-struct notEmpty to be an unsatisfiable, non-nullable allOf, got %+v", namedPtr)
    }

    inline := schema.Properties["inline"]
    if false == isImpossibleObject(inline) {
        t.Fatalf("expected inline struct notEmpty to advertise an impossible object (minProperties 1, maxProperties 0), got %+v", inline)
    }
}

type numericOnNonNumericRequest struct {
    Code  string         `json:"code" validate:"greaterThan=0"`
    Flag  bool           `json:"flag" validate:"lessThan=1"`
    Items []string       `json:"items" validate:"greaterThan=0"`
    Bag   map[string]int `json:"bag" validate:"lessThan=0"`
}

func TestBuildSchema_GreaterLessThanOnNonNumericIsUnsatisfiable(t *testing.T) {
    components := map[string]*Schema{}
    buildSchema(reflect.TypeOf(numericOnNonNumericRequest{}), components, map[reflect.Type]string{}, map[reflect.Type]bool{})

    schema := components["numericOnNonNumericRequest"]
    if nil == schema {
        t.Fatalf("expected the request schema to be registered in components")
    }

    code := schema.Properties["code"]
    if nil == code || nil == code.MinLength || 1 != *code.MinLength || nil == code.MaxLength || 0 != *code.MaxLength {
        t.Fatalf("expected greaterThan on a string to advertise an unsatisfiable string (minLength 1, maxLength 0), got %+v", code)
    }

    flag := schema.Properties["flag"]
    if nil == flag || 2 != len(flag.AllOf) || nil == flag.AllOf[0].Enum || nil == flag.AllOf[1].Enum {
        t.Fatalf("expected lessThan on a boolean to advertise contradictory enums under allOf, got %+v", flag)
    }

    items := schema.Properties["items"]
    if nil == items || nil == items.MinItems || 1 != *items.MinItems || nil == items.MaxItems || 0 != *items.MaxItems {
        t.Fatalf("expected greaterThan on an array to advertise an impossible array (minItems 1, maxItems 0), got %+v", items)
    }

    bag := schema.Properties["bag"]
    if false == isImpossibleObject(bag) {
        t.Fatalf("expected lessThan on a map to advertise an impossible object (minProperties 1, maxProperties 0), got %+v", bag)
    }
}

type notBlankNullableInner struct {
    Value string `json:"value"`
}

func TestBuildSchema_NotBlankOnNonStringShapesIsUnsatisfiable(t *testing.T) {
    components := map[string]*Schema{}
    names := map[reflect.Type]string{}
    visited := map[reflect.Type]bool{}

    intPtr := reflect.TypeOf((*int)(nil))
    boolPtr := reflect.TypeOf((*bool)(nil))
    slicePtr := reflect.TypeOf((*[]int)(nil))
    mapPtr := reflect.TypeOf((*map[string]string)(nil))
    structPtr := reflect.TypeOf((*notBlankNullableInner)(nil))
    requestType := reflect.StructOf([]reflect.StructField{
        {Name: "Count", Type: intPtr, Tag: `json:"count" validate:"notBlank"`},
        {Name: "Flag", Type: boolPtr, Tag: `json:"flag" validate:"notBlank"`},
        {Name: "Tags", Type: slicePtr, Tag: `json:"tags" validate:"notBlank"`},
        {Name: "Labels", Type: mapPtr, Tag: `json:"labels" validate:"notBlank"`},
        {Name: "Obj", Type: structPtr, Tag: `json:"obj" validate:"notBlank"`},
        {Name: "Plain", Type: intPtr, Tag: `json:"plain"`},
    })

    schema := buildSchema(requestType, components, names, visited)

    count := schema.Properties["count"]
    if true == count.Nullable ||
        nil == count.Minimum || 0 != *count.Minimum || nil == count.ExclusiveMinimum ||
        nil == count.Maximum || 0 != *count.Maximum || nil == count.ExclusiveMaximum {
        t.Fatalf("expected notBlank on a *int to advertise the empty exclusive window with nullable cleared, got %+v", count)
    }
    flag := schema.Properties["flag"]
    if true == flag.Nullable || 2 != len(flag.AllOf) {
        t.Fatalf("expected notBlank on a *bool to advertise the two contradictory enums with nullable cleared, got %+v", flag)
    }
    tags := schema.Properties["tags"]
    if true == tags.Nullable || nil == tags.MinItems || 1 != *tags.MinItems || nil == tags.MaxItems || 0 != *tags.MaxItems {
        t.Fatalf("expected notBlank on a *[]int to advertise the impossible items window with nullable cleared, got %+v", tags)
    }
    labels := schema.Properties["labels"]
    if true == labels.Nullable || nil == labels.MinProperties || 1 != *labels.MinProperties || nil == labels.MaxProperties || 0 != *labels.MaxProperties {
        t.Fatalf("expected notBlank on a *map to advertise the impossible properties window with nullable cleared, got %+v", labels)
    }

    obj := schema.Properties["obj"]
    if true == obj.Nullable {
        t.Fatalf("expected notBlank on a *struct to clear nullable, got %+v", obj)
    }
    contradicted := false
    for _, member := range obj.AllOf {
        if true == isImpossibleObject(member) {
            contradicted = true
        }
    }
    if false == contradicted {
        t.Fatalf("expected notBlank on a *struct to carry the not:{} contradiction beside the reference, got %+v", obj)
    }

    if plain := schema.Properties["plain"]; false == plain.Nullable {
        t.Fatalf("expected an untagged *int field to stay nullable, got %+v", plain)
    }
}

func TestBuildSchema_MaxOnNonStringScalar(t *testing.T) {
    components := map[string]*Schema{}
    names := map[reflect.Type]string{}
    visited := map[reflect.Type]bool{}

    intType := reflect.TypeOf(0)
    boolType := reflect.TypeOf(false)
    intPtr := reflect.TypeOf((*int)(nil))
    requestType := reflect.StructOf([]reflect.StructField{
        {Name: "Zero", Type: intType, Tag: `json:"zero" validate:"max(value=0)"`},
        {Name: "Bad", Type: intType, Tag: `json:"bad" validate:"max(value=abc)"`},
        {Name: "Flag", Type: boolType, Tag: `json:"flag" validate:"max(value=3)"`},
        {Name: "Ok", Type: intType, Tag: `json:"ok" validate:"max(value=5)"`},
        {Name: "NullableZero", Type: intPtr, Tag: `json:"nullableZero" validate:"max(value=0)"`},
        {Name: "Plain", Type: intType, Tag: `json:"plain"`},
    })

    schema := buildSchema(requestType, components, names, visited)

    zero := schema.Properties["zero"]
    if nil == zero.Minimum || 0 != *zero.Minimum || nil == zero.Maximum || 0 != *zero.Maximum ||
        nil == zero.ExclusiveMinimum || nil == zero.ExclusiveMaximum || true == zero.Nullable {
        t.Fatalf("expected max=0 on an int to advertise an unsatisfiable exclusive range (> 0 and < 0), got %+v", zero)
    }

    bad := schema.Properties["bad"]
    if nil == bad.Minimum || nil == bad.Maximum {
        t.Fatalf("expected a malformed max on an int to advertise an unsatisfiable range, got %+v", bad)
    }

    flag := schema.Properties["flag"]
    if 2 != len(flag.AllOf) {
        t.Fatalf("expected max=3 on a boolean to advertise two contradictory allOf enums, got %+v", flag)
    }

    ok := schema.Properties["ok"]
    if nil == ok.Minimum || 0 != *ok.Minimum || nil == ok.Maximum || 0 != *ok.Maximum ||
        nil == ok.ExclusiveMinimum || nil == ok.ExclusiveMaximum {
        t.Fatalf("expected max=5 on an int to advertise the empty exclusive window (the validator refuses a non-string value), got %+v", ok)
    }

    nullableZero := schema.Properties["nullableZero"]
    if false == nullableZero.Nullable {
        t.Fatalf("expected max=0 on a *int to keep nullable (the validator accepts null), got %+v", nullableZero)
    }
    if nil == nullableZero.Minimum || nil == nullableZero.Maximum || nil == nullableZero.ExclusiveMinimum || nil == nullableZero.ExclusiveMaximum {
        t.Fatalf("expected max=0 on a *int to advertise an impossible non-null exclusive range, got %+v", nullableZero)
    }

    if plain := schema.Properties["plain"]; nil != plain.Minimum || nil != plain.Maximum {
        t.Fatalf("expected an untagged int field to advertise no numeric bound, got %+v", plain)
    }
}

type parametersOnNonParameterizableRequest struct {
    Email string `json:"email" validate:"email(strict=yes)"`
    Name  string `json:"name" validate:"notBlank(mode=hard)"`
}

func TestBuildSchema_ParametersOnNonParameterizableConstraintIsUnsatisfiable(t *testing.T) {
    components := map[string]*Schema{}
    buildSchema(reflect.TypeOf(parametersOnNonParameterizableRequest{}), components, map[reflect.Type]string{}, map[reflect.Type]bool{})

    schema := components["parametersOnNonParameterizableRequest"]
    if nil == schema {
        t.Fatalf("expected the request schema to be registered in components")
    }

    for _, fieldName := range []string{"email", "name"} {
        property := schema.Properties[fieldName]
        if nil == property || nil == property.MinLength || 1 != *property.MinLength || nil == property.MaxLength || 0 != *property.MaxLength {
            t.Fatalf("expected parameters on a non-parameterizable constraint to advertise an unsatisfiable string schema, field %q got: %+v", fieldName, property)
        }
    }
}

type unconsumedParameterizedParametersRequest struct {
    Name  string `json:"name" validate:"min(len=8)"`
    Code  string `json:"code" validate:"regex(re=^[0-9]{4}$)"`
    Count int    `json:"count" validate:"greaterThan(min=18)"`
}

func TestBuildSchema_UnconsumedParameterizedParametersIsUnsatisfiable(t *testing.T) {
    components := map[string]*Schema{}
    buildSchema(reflect.TypeOf(unconsumedParameterizedParametersRequest{}), components, map[reflect.Type]string{}, map[reflect.Type]bool{})

    schema := components["unconsumedParameterizedParametersRequest"]
    if nil == schema {
        t.Fatalf("expected the request schema to be registered in components")
    }

    for _, fieldName := range []string{"name", "code"} {
        property := schema.Properties[fieldName]
        if nil == property || nil == property.MinLength || 1 != *property.MinLength || nil == property.MaxLength || 0 != *property.MaxLength {
            t.Fatalf("expected unconsumed parameterized parameters to advertise an unsatisfiable string schema, field %q got: %+v", fieldName, property)
        }
    }

    count := schema.Properties["count"]
    if nil == count || true == count.Nullable || nil == count.Minimum || nil == count.Maximum || *count.Minimum != *count.Maximum {
        t.Fatalf("expected unconsumed parameterized parameters on a numeric field to advertise an empty exclusive range, got: %+v", count)
    }
}

type parametersOnNonParameterizableStructRequest struct {
    Inline *parametersOnNonParameterizableRequest `json:"inline" validate:"notBlank(mode=hard)"`
    Plain  parametersOnNonParameterizableRequest  `json:"plain" validate:"email(strict=yes)"`
}

func TestBuildSchema_ParametersOnNonParameterizableConstraintOnStructIsUnsatisfiable(t *testing.T) {
    components := map[string]*Schema{}
    buildSchema(reflect.TypeOf(parametersOnNonParameterizableStructRequest{}), components, map[reflect.Type]string{}, map[reflect.Type]bool{})

    schema := components["parametersOnNonParameterizableStructRequest"]
    if nil == schema {
        t.Fatalf("expected the request schema to be registered in components")
    }

    for _, fieldName := range []string{"inline", "plain"} {
        property := schema.Properties[fieldName]
        if nil == property {
            t.Fatalf("expected the %q property to exist", fieldName)
        }

        if true == property.Nullable || 0 == len(property.AllOf) || false == isImpossibleObject(property.AllOf[len(property.AllOf)-1]) {
            t.Fatalf("expected parameters on a non-parameterizable constraint over a struct field to advertise an unsatisfiable, non-nullable allOf, field %q got: %+v", fieldName, property)
        }
    }
}

type malformedMinNonStringRequest struct {
    Age   int      `json:"age" validate:"min=abc"`
    Score float64  `json:"score" validate:"min="`
    Ok    bool     `json:"ok" validate:"min=xyz"`
    Tags  []string `json:"tags" validate:"min=nan"`
}

func TestBuildSchema_MalformedMinOnNonStringFieldsIsUnsatisfiable(t *testing.T) {
    components := map[string]*Schema{}
    buildSchema(reflect.TypeOf(malformedMinNonStringRequest{}), components, map[reflect.Type]string{}, map[reflect.Type]bool{})

    schema := components["malformedMinNonStringRequest"]
    if nil == schema {
        t.Fatalf("expected the request schema to be registered in components")
    }

    for _, fieldName := range []string{"age", "score", "ok", "tags"} {
        property := schema.Properties[fieldName]
        if nil == property {
            t.Fatalf("expected the %q property to exist", fieldName)
        }
        if false == isUnsatisfiableSchema(property) {
            t.Fatalf("expected a malformed min on %q to advertise an unsatisfiable field, got %+v", fieldName, property)
        }
    }
}

type uncompilableRegexRequest struct {
    Code string `json:"code" validate:"regex(pattern=a{3,1})"`
}

func TestBuildSchema_UncompilableRegexIsUnsatisfiable(t *testing.T) {
    components := map[string]*Schema{}
    buildSchema(reflect.TypeOf(uncompilableRegexRequest{}), components, map[reflect.Type]string{}, map[reflect.Type]bool{})

    schema := components["uncompilableRegexRequest"]
    if nil == schema {
        t.Fatalf("expected the request schema to be registered in components")
    }

    property := schema.Properties["code"]
    if nil == property {
        t.Fatalf("expected the code property to exist")
    }

    if "" != property.Pattern {
        t.Fatalf("expected an uncompilable pattern not to be advertised verbatim, got pattern %q", property.Pattern)
    }
    if nil == property.MaxLength || 0 != *property.MaxLength {
        t.Fatalf("expected an uncompilable regex to advertise maxLength 0, got %+v", property)
    }
    if nil != property.MinLength {
        t.Fatalf("expected no minLength floor (the empty string must stay valid), got %+v", property)
    }
}

type uncompilableRegexNullableRequest struct {
    Code *string `json:"code" validate:"regex(pattern=a{3,1})"`
}

func TestBuildSchema_UncompilableRegexOnPointerKeepsNullable(t *testing.T) {
    components := map[string]*Schema{}
    buildSchema(reflect.TypeOf(uncompilableRegexNullableRequest{}), components, map[reflect.Type]string{}, map[reflect.Type]bool{})

    schema := components["uncompilableRegexNullableRequest"]
    if nil == schema {
        t.Fatalf("expected the request schema to be registered in components")
    }

    property := schema.Properties["code"]
    if nil == property {
        t.Fatalf("expected the code property to exist")
    }

    if false == property.Nullable {
        t.Fatalf("expected a nullable pointer field with an uncompilable regex to stay nullable, got %+v", property)
    }
    if nil == property.MaxLength || 0 != *property.MaxLength {
        t.Fatalf("expected maxLength 0, got %+v", property)
    }
}

type negativeMaxNullableRequest struct {
    Count *int     `json:"count" validate:"max=-1"`
    Ratio *float64 `json:"ratio" validate:"max=-3"`
    Flag  *bool    `json:"flag" validate:"max=-2"`
}

func TestBuildSchema_NegativeMaxOnNullableKeepsNullable(t *testing.T) {
    components := map[string]*Schema{}
    buildSchema(reflect.TypeOf(negativeMaxNullableRequest{}), components, map[reflect.Type]string{}, map[reflect.Type]bool{})

    schema := components["negativeMaxNullableRequest"]
    if nil == schema {
        t.Fatalf("expected the request schema to be registered in components")
    }

    for _, fieldName := range []string{"count", "ratio", "flag"} {
        property := schema.Properties[fieldName]
        if nil == property {
            t.Fatalf("expected the %q property to exist", fieldName)
        }
        if true == property.Nullable {
            t.Fatalf("expected the refused negative max on %q to clear Nullable (the invalid rule rejects null too), got %+v", fieldName, property)
        }
    }
}

func isUnsatisfiableSchema(schema *Schema) bool {
    if "string" == schema.Type {
        return nil != schema.MinLength && nil != schema.MaxLength && 1 == *schema.MinLength && 0 == *schema.MaxLength
    }
    if "integer" == schema.Type || "number" == schema.Type {
        return nil != schema.Minimum && nil != schema.Maximum && 0 == *schema.Minimum && 0 == *schema.Maximum && nil != schema.ExclusiveMinimum && nil != schema.ExclusiveMaximum
    }
    if "array" == schema.Type {
        return nil != schema.MinItems && nil != schema.MaxItems && 1 == *schema.MinItems && 0 == *schema.MaxItems
    }
    if "boolean" == schema.Type {
        return 2 == len(schema.AllOf)
    }
    return false
}

type uncompilableRegexThenMaxRequest struct {
    Code string `json:"code" validate:"regex(pattern=a{3,1}),max=5"`
}

func TestBuildSchema_UncompilableRegexNotLoosenedByLaterMax(t *testing.T) {
    components := map[string]*Schema{}
    buildSchema(reflect.TypeOf(uncompilableRegexThenMaxRequest{}), components, map[reflect.Type]string{}, map[reflect.Type]bool{})

    schema := components["uncompilableRegexThenMaxRequest"]
    if nil == schema {
        t.Fatalf("expected the request schema to be registered in components")
    }

    property := schema.Properties["code"]
    if nil == property {
        t.Fatalf("expected the code property to exist")
    }

    if nil == property.MaxLength || 0 != *property.MaxLength {
        t.Fatalf("expected maxLength 0 to survive a later max=5 (tighter bound wins), got %+v", property)
    }
}

type uncompilableRegexThenValuelessMaxRequest struct {
    Code string `json:"code" validate:"regex(pattern=a{3,1}),max"`
}

func TestBuildSchema_UncompilableRegexBesideABareMaxFailsClosed(t *testing.T) {
    components := map[string]*Schema{}
    buildSchema(reflect.TypeOf(uncompilableRegexThenValuelessMaxRequest{}), components, map[reflect.Type]string{}, map[reflect.Type]bool{})

    schema := components["uncompilableRegexThenValuelessMaxRequest"]
    if nil == schema {
        t.Fatalf("expected the request schema to be registered in components")
    }

    property := schema.Properties["code"]
    if nil == property {
        t.Fatalf("expected the code property to exist")
    }

    if nil == property.MinLength || 1 != *property.MinLength || nil == property.MaxLength || 0 != *property.MaxLength {
        t.Fatalf("expected the bare max to fail the field closed (minLength 1, maxLength 0), got %+v", property)
    }
    if false == containsString(schema.Required, "code") {
        t.Fatalf("expected the reject-all field listed required, got %v", schema.Required)
    }
}

func TestApplyValidation_LiteralClosingBracketMatchesTheValidator(t *testing.T) {
    schema := &Schema{Type: "string"}
    applyValidation(schema, "regex(pattern=^a]b$)", nil)

    if nil != schema.MinLength && nil != schema.MaxLength && 1 == *schema.MinLength && 0 == *schema.MaxLength {
        t.Fatalf("the generator declared unsatisfiable a field the validator accepts")
    }
    if "^a]b$" != schema.Pattern {
        t.Fatalf("expected the regex to reach the schema pattern, got %q", schema.Pattern)
    }
}

func TestApplyValidation_PatternIsNotARegexAlias(t *testing.T) {
    schema := &Schema{Type: "string"}
    applyValidation(schema, "pattern=^[0-9]+$", nil)

    if "^[0-9]+$" == schema.Pattern {
        t.Fatalf("the generator invented a regex constraint the validator does not have")
    }
}

func TestApplyValidation_StringConstraintsOnByteSliceAreUnsatisfiable(t *testing.T) {
    byteType := reflect.TypeOf([]byte(nil))
    structType := reflect.StructOf([]reflect.StructField{
        {Name: "Pattern", Type: byteType, Tag: `json:"pattern" validate:"regex=^[a-z]+$"`},
        {Name: "Broken", Type: byteType, Tag: `json:"broken" validate:"regex=a**"`},
        {Name: "Alpha", Type: byteType, Tag: `json:"alpha" validate:"alpha"`},
        {Name: "Numeric", Type: byteType, Tag: `json:"numeric" validate:"numeric"`},
        {Name: "Alphanumeric", Type: byteType, Tag: `json:"alphanumeric" validate:"alphanumeric"`},
        {Name: "Floor", Type: byteType, Tag: `json:"floor" validate:"min=4"`},
        {Name: "Ceiling", Type: byteType, Tag: `json:"ceiling" validate:"max=8"`},
    })

    schema := buildSchema(structType, map[string]*Schema{}, map[reflect.Type]string{}, map[reflect.Type]bool{})

    for name := range schema.Properties {
        property := schema.Properties[name]
        if "string" != property.Type || "byte" != property.Format {
            t.Fatalf("expected the []byte field %q to stay {string, byte}, got {%q, %q}", name, property.Type, property.Format)
        }
        if "" != property.Pattern || nil != property.AllOf {
            t.Fatalf("expected no pattern facet on the []byte field %q (the refusal is the whole advertisement), got pattern=%q allOf=%v", name, property.Pattern, property.AllOf)
        }
        if nil == property.MinLength || 1 != *property.MinLength || nil == property.MaxLength || 0 != *property.MaxLength {
            t.Fatalf("expected the []byte field %q advertised unsatisfiable (minLength 1, maxLength 0), got minLength=%v maxLength=%v", name, property.MinLength, property.MaxLength)
        }
        if false == containsString(schema.Required, name) {
            t.Fatalf("expected the reject-all field %q listed required, got %v", name, schema.Required)
        }
    }
}

func TestBuildSchema_ZeroValueRejectingConstraintsAreRequired(t *testing.T) {
    stringType := reflect.TypeOf("")
    intType := reflect.TypeOf(0)
    structType := reflect.StructOf([]reflect.StructField{
        {Name: "Name", Type: stringType, Tag: `json:"name" validate:"min=3"`},
        {Name: "Slug", Type: stringType, Tag: `json:"slug" validate:"min"`},
        {Name: "Count", Type: intType, Tag: `json:"count" validate:"greaterThan=5"`},
        {Name: "Balance", Type: intType, Tag: `json:"balance" validate:"greaterThan"`},
        {Name: "Depth", Type: intType, Tag: `json:"depth" validate:"lessThan"`},
        {Name: "Optional", Type: stringType, Tag: `json:"optional" validate:"min=0"`},
        {Name: "Below", Type: intType, Tag: `json:"below" validate:"greaterThan=-5"`},
        {Name: "Above", Type: intType, Tag: `json:"above" validate:"lessThan=5"`},
    })

    schema := buildSchema(structType, map[string]*Schema{}, map[reflect.Type]string{}, map[reflect.Type]bool{})

    for _, name := range []string{"name", "slug", "count", "balance", "depth"} {
        if false == containsString(schema.Required, name) {
            t.Fatalf("expected %q to be required (the validator rejects the omitted zero value), required=%v", name, schema.Required)
        }
    }

    for _, name := range []string{"optional", "below", "above"} {
        if true == containsString(schema.Required, name) {
            t.Fatalf("expected %q to stay optional (the zero value satisfies the bound), required=%v", name, schema.Required)
        }
    }
}

func TestBuildSchema_PointerMinFieldStaysOptional(t *testing.T) {
    pointerStringType := reflect.TypeOf((*string)(nil))
    structType := reflect.StructOf([]reflect.StructField{
        {Name: "Nick", Type: pointerStringType, Tag: `json:"nick" validate:"min=1"`},
        {Name: "Alias", Type: pointerStringType, Tag: `json:"alias" validate:"min"`},
    })

    schema := buildSchema(structType, map[string]*Schema{}, map[reflect.Type]string{}, map[reflect.Type]bool{})

    if true == containsString(schema.Required, "nick") {
        t.Fatalf("expected the pointer field \"nick\" to stay optional (the validator accepts its absence), required=%v", schema.Required)
    }

    if false == containsString(schema.Required, "alias") {
        t.Fatalf("expected the bare-min pointer field \"alias\" required (the refused rule rejects the absent nil too), required=%v", schema.Required)
    }
}

func TestApplyValidation_PosixClassIsNamedAsOneRuleNotEmitted(t *testing.T) {
    schema := &Schema{Type: "string"}
    applyValidation(schema, `regex=[[:alpha:],]`, nil)

    if "" != schema.Pattern || nil != schema.MaxLength || nil != schema.AllOf || false == strings.Contains(schema.Description, "`regex`") {
        t.Fatalf("expected the POSIX-class regex, which ECMA-262 does not read, named as one rule and not emitted, got pattern=%q maxLength=%v allOf=%v description=%q", schema.Pattern, schema.MaxLength, schema.AllOf, schema.Description)
    }
}

func TestBuildSchema_CollatingEquivalenceOpenersStayLiteralInsideClass(t *testing.T) {
    components := map[string]*Schema{}
    names := map[reflect.Type]string{}
    visited := map[reflect.Type]bool{}

    stringType := reflect.TypeOf("")
    requestType := reflect.StructOf([]reflect.StructField{
        {Name: "Plain", Type: stringType, Tag: `json:"plain" validate:"regex=[a,b[.c]"`},
        {Name: "Equiv", Type: stringType, Tag: `json:"equiv" validate:"regex=[a,b[=c]"`},
        {Name: "Posix", Type: stringType, Tag: `json:"posix" validate:"regex=[[:alpha:],b[.c]"`},
    })

    schema := buildSchema(requestType, components, names, visited)

    cases := []struct {
        jsonName string
        pattern  string
    }{
        {"plain", "[a,b[.c]"},
        {"equiv", "[a,b[=c]"},
    }

    if posix := schema.Properties["posix"]; nil == posix || "" != posix.Pattern || nil != posix.AllOf || false == strings.Contains(posix.Description, "`regex`") {
        t.Fatalf("expected the POSIX-class pattern named as one regex rule and not emitted, got %+v", posix)
    }

    for _, testCase := range cases {
        property := schema.Properties[testCase.jsonName]
        if nil == property {
            t.Fatalf("expected the %q property to exist", testCase.jsonName)
        }
        if testCase.pattern != property.Pattern {
            t.Fatalf("expected %q to be mirrored as one regex rule with the full pattern %q (an in-class '[' is an RE2 literal, not a collating/equivalence opener), got pattern=%q allOf=%v maxLength=%v", testCase.jsonName, testCase.pattern, property.Pattern, property.AllOf, property.MaxLength)
        }
        if nil != property.AllOf {
            t.Fatalf("expected %q to stay a single pattern rule, not split into allOf members, got allOf=%v", testCase.jsonName, property.AllOf)
        }
        if nil != property.MaxLength {
            t.Fatalf("expected %q to advertise a satisfiable pattern (no maxLength 0 empty-string-only ceiling), got maxLength=%v", testCase.jsonName, *property.MaxLength)
        }
    }
}

type emailFacetRequest struct {
    Email  string `json:"email" validate:"email,max=64"`
    Domain string `json:"domain" validate:"email,regex=@corp[.]com$"`
    Name   string `json:"name" validate:"min=3,email"`
}

func TestBuildSchema_EmailAnnotationKeepsLaterStringFacets(t *testing.T) {
    components := map[string]*Schema{}
    buildSchema(reflect.TypeOf(emailFacetRequest{}), components, map[reflect.Type]string{}, map[reflect.Type]bool{})

    schema := components["emailFacetRequest"]
    if nil == schema {
        t.Fatalf("expected the request component to be built")
    }

    email := schema.Properties["email"]
    if "email" != email.Format {
        t.Fatalf("expected the email format annotation, got %q", email.Format)
    }
    if nil == email.MaxLength || 64 != *email.MaxLength {
        t.Fatalf("expected the max after email to be mirrored as maxLength 64, got %v", email.MaxLength)
    }

    domain := schema.Properties["domain"]
    if "@corp[.]com$" != domain.Pattern {
        t.Fatalf("expected the regex after email to be mirrored, got %q", domain.Pattern)
    }

    name := schema.Properties["name"]
    if nil == name.MinLength || 3 != *name.MinLength {
        t.Fatalf("expected the min before email to be mirrored as minLength 3, got %v", name.MinLength)
    }

    nameRequired := false
    for _, requiredName := range schema.Required {
        if "name" == requiredName {
            nameRequired = true
        }
    }
    if false == nameRequired {
        t.Fatalf("expected min=3 to keep the field required despite the email annotation (the absent zero value \"\" fails the floor), got required=%v", schema.Required)
    }
}

type notBlankKindsRequest struct {
    Name  string    `json:"name" validate:"notBlank"`
    Score *int      `json:"score" validate:"notBlank"`
    Data  any       `json:"data" validate:"notBlank"`
    Age   int       `json:"age" validate:"notBlank"`
    Tags  []string  `json:"tags" validate:"notBlank"`
    Blob  []byte    `json:"blob" validate:"notBlank"`
    When  time.Time `json:"when" validate:"notBlank"`
}

func TestBuildSchema_NotBlankRequiredOnEveryKind(t *testing.T) {
    components := map[string]*Schema{}
    buildSchema(reflect.TypeOf(notBlankKindsRequest{}), components, map[reflect.Type]string{}, map[reflect.Type]bool{})

    schema := components["notBlankKindsRequest"]
    if nil == schema {
        t.Fatalf("expected the request component to be built")
    }

    for _, requiredName := range []string{"name", "score", "data", "age", "tags", "blob", "when"} {
        if false == containsString(schema.Required, requiredName) {
            t.Fatalf("expected %q required (nothing notBlank accepts survives its absence), got %v", requiredName, schema.Required)
        }
    }

    blob := schema.Properties["blob"]
    if nil == blob.MinLength || 1 != *blob.MinLength || nil == blob.MaxLength || 0 != *blob.MaxLength {
        t.Fatalf("expected notBlank on the []byte field advertised unsatisfiable (minLength 1, maxLength 0), got %+v", blob)
    }

    name := schema.Properties["name"]
    if nil == name.MinLength || 1 != *name.MinLength || nil != name.MaxLength {
        t.Fatalf("expected the genuine string to keep the satisfiable minLength 1 floor, got %+v", name)
    }
}

type interfaceRejectAllRequest struct {
    Data any `json:"data" validate:"min=abc"`
}

func TestBuildSchema_MalformedBoundOnInterfaceFieldAdvertisedUnsatisfiable(t *testing.T) {
    components := map[string]*Schema{}
    buildSchema(reflect.TypeOf(interfaceRejectAllRequest{}), components, map[reflect.Type]string{}, map[reflect.Type]bool{})

    schema := components["interfaceRejectAllRequest"]
    if nil == schema {
        t.Fatalf("expected the request component to be built")
    }

    data := schema.Properties["data"]
    if nil == data.Not {
        t.Fatalf("expected the interface field with a reject-all tag to be contradicted with not, got %+v", data)
    }
}

type EmbedAudit struct {
    By string `json:"by"`
}

type embedRejectAllRequest struct {
    EmbedAudit `validate:"notEmpty"`
    Title      string `json:"title"`
}

type embedNotBlankRequest struct {
    *EmbedAudit `validate:"notBlank"`
    Title       string `json:"title"`
}

func TestBuildSchema_EmbedRejectAllTagContradictsTheParentSchema(t *testing.T) {
    components := map[string]*Schema{}
    buildSchema(reflect.TypeOf(embedRejectAllRequest{}), components, map[reflect.Type]string{}, map[reflect.Type]bool{})

    schema := components["embedRejectAllRequest"]
    if nil == schema {
        t.Fatalf("expected the request component to be built")
    }

    if nil == schema.MinProperties || 1 != *schema.MinProperties || nil == schema.MaxProperties || 0 != *schema.MaxProperties {
        t.Fatalf("expected the parent object contradicted (minProperties 1, maxProperties 0), got %+v", schema)
    }

    if nil == schema.Properties["title"] || nil == schema.Properties["by"] {
        t.Fatalf("expected the documented properties to be preserved alongside the contradiction, got %v", schema.Properties)
    }

    notBlankComponents := map[string]*Schema{}
    buildSchema(reflect.TypeOf(embedNotBlankRequest{}), notBlankComponents, map[reflect.Type]string{}, map[reflect.Type]bool{})

    notBlankParent := notBlankComponents["embedNotBlankRequest"]
    if nil == notBlankParent.MinProperties || 1 != *notBlankParent.MinProperties || nil == notBlankParent.MaxProperties || 0 != *notBlankParent.MaxProperties {
        t.Fatalf("expected notBlank on a pointer embed to contradict the parent (nil and materialised are both refused), got %+v", notBlankParent)
    }

    bareComponents := map[string]*Schema{}
    buildSchema(reflect.TypeOf(embedBareMinRequest{}), bareComponents, map[reflect.Type]string{}, map[reflect.Type]bool{})

    bareParent := bareComponents["embedBareMinRequest"]
    if nil == bareParent.MinProperties || 1 != *bareParent.MinProperties || nil == bareParent.MaxProperties || 0 != *bareParent.MaxProperties {
        t.Fatalf("expected a bare min on an embed to contradict the parent, got %+v", bareParent)
    }
}

type embedBareMinRequest struct {
    EmbedAudit `validate:"min"`
    Title      string `json:"title"`
}

type quotedScalarRequest struct {
    Count   int     `json:"count,string"`
    Ratio   float64 `json:"ratio,string"`
    Active  bool    `json:"active,string"`
    Level   *int    `json:"level,string"`
    Doubled **int   `json:"doubled,string"`
    Name    string  `json:"name,string"`
    Plain   int     `json:"plain"`
    Window  int     `json:"window,string" validate:"greaterThan=5,lessThan=6"`
}

func TestBuildSchema_JsonStringOptionAdvertisedAsQuotedString(t *testing.T) {
    components := map[string]*Schema{}
    buildSchema(reflect.TypeOf(quotedScalarRequest{}), components, map[reflect.Type]string{}, map[reflect.Type]bool{})

    schema := components["quotedScalarRequest"]
    if nil == schema {
        t.Fatalf("expected the request component to be built")
    }

    count := schema.Properties["count"]
    if "string" != count.Type || "^(-?[0-9]+|null)$" != count.Pattern {
        t.Fatalf("expected the quoted integer advertisement (the literal \"null\" included), got %+v", count)
    }

    /* ParseFloat accepts more than the JSON number grammar, so the quoted float advertises no pattern */
    ratio := schema.Properties["ratio"]
    if "string" != ratio.Type || "" != ratio.Pattern {
        t.Fatalf("expected the quoted number advertised without a pattern, got %+v", ratio)
    }

    active := schema.Properties["active"]
    if "string" != active.Type || nil == active.Enum || 3 != len(*active.Enum) || "null" != (*active.Enum)[2] {
        t.Fatalf("expected the quoted boolean advertised as the two literals plus \"null\", got %+v", active)
    }

    level := schema.Properties["level"]
    if "string" != level.Type || false == level.Nullable {
        t.Fatalf("expected the quoted pointer scalar to stay nullable, got %+v", level)
    }

    doubled := schema.Properties["doubled"]
    if "integer" != doubled.Type {
        t.Fatalf("expected the double pointer to keep the option ignored (encoding/json dereferences one unnamed pointer only), got %+v", doubled)
    }

    name := schema.Properties["name"]
    if "string" != name.Type || "" != name.Pattern {
        t.Fatalf("expected the string field left alone, got %+v", name)
    }

    plain := schema.Properties["plain"]
    if "integer" != plain.Type {
        t.Fatalf("expected the option-less integer untouched, got %+v", plain)
    }

    /* the open interval (5, 6) holds no whole number, so the quoted integer must stay unsatisfiable */
    window := schema.Properties["window"]
    if "string" != window.Type || nil == window.MinLength || 1 != *window.MinLength || nil == window.MaxLength || 0 != *window.MaxLength {
        t.Fatalf("expected the unsatisfiable scalar to stay unsatisfiable in its quoted form, got %+v", window)
    }
}

type dynamicValueRequest struct {
    Amount any `json:"amount" validate:"greaterThan=0"`
    Bag    any `json:"bag" validate:"notEmpty"`
}

func TestBuildSchema_DynamicRulesOnInterfaceFieldsStaySatisfiable(t *testing.T) {
    components := map[string]*Schema{}
    buildSchema(reflect.TypeOf(dynamicValueRequest{}), components, map[reflect.Type]string{}, map[reflect.Type]bool{})

    schema := components["dynamicValueRequest"]
    if nil == schema {
        t.Fatalf("expected the request component to be built")
    }

    amount := schema.Properties["amount"]
    if nil != amount.Not || nil != amount.Minimum || nil != amount.MinProperties {
        t.Fatalf("expected greaterThan on an interface field to stay unconstrained, got %+v", amount)
    }

    bag := schema.Properties["bag"]
    if nil != bag.Not || nil != bag.MinProperties {
        t.Fatalf("expected notEmpty on an interface field to stay unconstrained, got %+v", bag)
    }
}

type interfaceMalformedComparisonRequest struct {
    Amount  any `json:"amount" validate:"greaterThan=abc"`
    Ceiling any `json:"ceiling" validate:"lessThan=xyz"`
    Valid   any `json:"valid" validate:"greaterThan=5"`
}

func TestBuildSchema_MalformedComparisonBoundOnInterfaceFieldAdvertisedUnsatisfiable(t *testing.T) {
    components := map[string]*Schema{}
    buildSchema(reflect.TypeOf(interfaceMalformedComparisonRequest{}), components, map[reflect.Type]string{}, map[reflect.Type]bool{})

    schema := components["interfaceMalformedComparisonRequest"]
    if nil == schema {
        t.Fatalf("expected the request component to be built")
    }

    if nil == schema.Properties["amount"].Not {
        t.Fatalf("expected the malformed greaterThan bound to be contradicted with not, got %+v", schema.Properties["amount"])
    }

    if nil == schema.Properties["ceiling"].Not {
        t.Fatalf("expected the malformed lessThan bound to be contradicted with not, got %+v", schema.Properties["ceiling"])
    }

    if nil != schema.Properties["valid"].Not {
        t.Fatalf("expected the valid bound to stay satisfiable, got %+v", schema.Properties["valid"])
    }
}

type embedValueMaxOneRequest struct {
    EmbedAudit `validate:"max=1"`
    Title      string `json:"title"`
}

type embedValueMaxNegativeRequest struct {
    EmbedAudit `validate:"max=-1"`
    Title      string `json:"title"`
}

type embedValueMaxTwoRequest struct {
    EmbedAudit `validate:"max=2"`
    Title      string `json:"title"`
}

type embedPointerMaxOneRequest struct {
    *EmbedAudit `validate:"max=1"`
    Title       string `json:"title"`
}

type EmbedStringable struct {
    By string `json:"by"`
}

func (instance EmbedStringable) String() string {
    return ""
}

type embedStringerMaxOneRequest struct {
    EmbedStringable `validate:"max=1"`
    Title           string `json:"title"`
}

type EmbedPointerStringable struct {
    By string `json:"by"`
}

func (instance *EmbedPointerStringable) String() string {
    return ""
}

type embedPointerReceiverStringerMaxOneRequest struct {
    EmbedPointerStringable `validate:"max=1"`
    Title                  string `json:"title"`
}

func TestBuildSchema_MaxOnAnyEmbedContradictsTheParentSchema(t *testing.T) {
    for _, testCase := range []struct {
        requestType   reflect.Type
        componentName string
    }{
        {reflect.TypeOf(embedValueMaxOneRequest{}), "embedValueMaxOneRequest"},
        {reflect.TypeOf(embedValueMaxNegativeRequest{}), "embedValueMaxNegativeRequest"},
        {reflect.TypeOf(embedPointerReceiverStringerMaxOneRequest{}), "embedPointerReceiverStringerMaxOneRequest"},
        {reflect.TypeOf(embedValueMaxTwoRequest{}), "embedValueMaxTwoRequest"},
        {reflect.TypeOf(embedPointerMaxOneRequest{}), "embedPointerMaxOneRequest"},
        {reflect.TypeOf(embedStringerMaxOneRequest{}), "embedStringerMaxOneRequest"},
    } {
        components := map[string]*Schema{}
        buildSchema(testCase.requestType, components, map[reflect.Type]string{}, map[reflect.Type]bool{})

        schema := components[testCase.componentName]
        if nil == schema.MinProperties || 1 != *schema.MinProperties || nil == schema.MaxProperties || 0 != *schema.MaxProperties {
            t.Fatalf("expected %s contradicted (minProperties 1, maxProperties 0), got %+v", testCase.componentName, schema)
        }
    }
}

type quotedUnsignedRequest struct {
    Slots uint `json:"slots,string"`
}

func TestBuildSchema_JsonStringOptionAdvertisesTheNullLiteral(t *testing.T) {
    components := map[string]*Schema{}
    buildSchema(reflect.TypeOf(quotedUnsignedRequest{}), components, map[reflect.Type]string{}, map[reflect.Type]bool{})

    slots := components["quotedUnsignedRequest"].Properties["slots"]
    if "string" != slots.Type || "^([0-9]+|null)$" != slots.Pattern {
        t.Fatalf("expected the quoted unsigned advertisement (the literal \"null\" included, no minus), got %+v", slots)
    }
}

type duplicateBoundsRequest struct {
    Amount int `json:"amount" validate:"greaterThan=5,greaterThan=3,lessThan=10,lessThan=20"`
}

func TestBuildSchema_DuplicateComparisonBoundsKeepTheTightestWindow(t *testing.T) {
    components := map[string]*Schema{}
    buildSchema(reflect.TypeOf(duplicateBoundsRequest{}), components, map[reflect.Type]string{}, map[reflect.Type]bool{})

    amount := components["duplicateBoundsRequest"].Properties["amount"]
    if nil == amount.Minimum || 5 != *amount.Minimum {
        t.Fatalf("expected the higher greaterThan bound to win, got %+v", amount.Minimum)
    }

    if nil == amount.Maximum || 10 != *amount.Maximum {
        t.Fatalf("expected the lower lessThan bound to win, got %+v", amount.Maximum)
    }
}

type quotedNullRejectingRequest struct {
    Level  *int     `json:"level,string" validate:"greaterThan=0"`
    Flag   *bool    `json:"flag,string" validate:"notBlank"`
    Floor  int      `json:"floor,string" validate:"greaterThan=0"`
    Loose  int      `json:"loose,string" validate:"greaterThan=-5"`
    Silent *int     `json:"silent,string" validate:"max=0"`
    Ratio  *float64 `json:"ratio,string" validate:"notBlank"`
}

func TestBuildSchema_JsonStringOptionWithdrawsTheRejectedNullSpelling(t *testing.T) {
    components := map[string]*Schema{}
    buildSchema(reflect.TypeOf(quotedNullRejectingRequest{}), components, map[reflect.Type]string{}, map[reflect.Type]bool{})

    schema := components["quotedNullRejectingRequest"]

    level := schema.Properties["level"]
    if "^-?[0-9]+$" != level.Pattern || true == level.Nullable {
        t.Fatalf("expected the null-rejecting quoted pointer integer advertised without the null literal, got %+v", level)
    }

    flag := schema.Properties["flag"]
    if "string" != flag.Type || nil == flag.MinLength || 1 != *flag.MinLength || nil == flag.MaxLength || 0 != *flag.MaxLength {
        t.Fatalf("expected notBlank on the quoted pointer boolean advertised unsatisfiable in its string form, got %+v", flag)
    }

    floor := schema.Properties["floor"]
    if "^-?[0-9]+$" != floor.Pattern {
        t.Fatalf("expected the zero-excluding window to withdraw the null spelling on the bare scalar, got %+v", floor)
    }

    loose := schema.Properties["loose"]
    if "^(-?[0-9]+|null)$" != loose.Pattern {
        t.Fatalf("expected the zero-admitting window to keep the null spelling on the bare scalar, got %+v", loose)
    }

    silent := schema.Properties["silent"]
    if nil == silent.Enum || 1 != len(*silent.Enum) || "null" != (*silent.Enum)[0] || false == silent.Nullable {
        t.Fatalf("expected the nullable empty value space to accept exactly the null spellings, got %+v", silent)
    }

    ratio := schema.Properties["ratio"]
    if "string" != ratio.Type || nil == ratio.MinLength || 1 != *ratio.MinLength || nil == ratio.MaxLength || 0 != *ratio.MaxLength {
        t.Fatalf("expected notBlank on the quoted pointer float advertised unsatisfiable in its string form, got %+v", ratio)
    }
}

type quotedUnsignedEmptyWindowRequest struct {
    Slots uint `json:"slots,string" validate:"lessThan=-1"`
    Turns uint `json:"turns,string" validate:"lessThan"`
}

func TestBuildSchema_JsonStringOptionKeepsTheEmptyUnsignedWindowUnsatisfiable(t *testing.T) {
    components := map[string]*Schema{}
    buildSchema(reflect.TypeOf(quotedUnsignedEmptyWindowRequest{}), components, map[reflect.Type]string{}, map[reflect.Type]bool{})

    for _, propertyName := range []string{"slots", "turns"} {
        property := components["quotedUnsignedEmptyWindowRequest"].Properties[propertyName]
        if "" != property.Pattern || nil == property.MinLength || 1 != *property.MinLength || nil == property.MaxLength || 0 != *property.MaxLength {
            t.Fatalf("expected the empty unsigned window of %q to stay unsatisfiable in its quoted form, got %+v", propertyName, property)
        }
    }
}

func TestBuildSchema_NotEmptyOnZeroLengthArrayIsUnsatisfiable(t *testing.T) {
    components := map[string]*Schema{}
    names := map[reflect.Type]string{}
    visited := map[reflect.Type]bool{}

    requestType := reflect.StructOf([]reflect.StructField{
        {Name: "Tags", Type: reflect.TypeOf([0]string{}), Tag: `json:"tags" validate:"notEmpty"`},
    })

    schema := buildSchema(requestType, components, names, visited)

    property, exists := schema.Properties["tags"]
    if false == exists {
        t.Fatalf("expected the property to be emitted")
    }

    if nil == property.MinItems || 1 != *property.MinItems {
        t.Fatalf("expected the floor to be kept, got %v", property.MinItems)
    }

    if nil == property.MaxItems || 0 != *property.MaxItems {
        t.Fatalf("expected the empty value space to be advertised, got %v", property.MaxItems)
    }
}

func TestSchemaFromType_TopLevelUnsignedCarriesZeroFloor(t *testing.T) {
    components := map[string]*Schema{}
    names := map[reflect.Type]string{}

    schema := schemaFromType(reflect.TypeOf(uint64(0)), components, names)

    if "integer" != schema.Type {
        t.Fatalf("unexpected schema type: %s", schema.Type)
    }

    if nil == schema.Minimum || 0 != *schema.Minimum {
        t.Fatalf("expected a zero floor on a bare unsigned type, got %v", schema.Minimum)
    }
}

func TestSchemaFromType_NilTypeYieldsEmptySchema(t *testing.T) {
    components := map[string]*Schema{}
    names := map[reflect.Type]string{}

    schema := schemaFromType(nil, components, names)

    if nil == schema {
        t.Fatalf("expected a schema for a nil type")
    }

    if "" != schema.Type {
        t.Fatalf("unexpected schema type: %s", schema.Type)
    }
}

type marshalerEmbedPrice struct {
    Amount   int64  `json:"amount"`
    Currency string `json:"currency"`
}

func (instance marshalerEmbedPrice) MarshalJSON() ([]byte, error) {
    return []byte(`"USD 1.00"`), nil
}

type marshalerEmbedWeight struct {
    Grams int `json:"grams"`
}

func (instance marshalerEmbedWeight) MarshalJSON() ([]byte, error) {
    return []byte(`"1kg"`), nil
}

type marshalerEmbedLine struct {
    marshalerEmbedPrice
    Label string `json:"label"`
}

type marshalerEmbedAmbiguous struct {
    marshalerEmbedPrice
    marshalerEmbedWeight
}

type marshalerEmbedPointerReceiver struct {
    Grams int `json:"grams"`
}

func (instance *marshalerEmbedPointerReceiver) MarshalJSON() ([]byte, error) {
    return []byte(`"1kg"`), nil
}

type marshalerEmbedPointerHost struct {
    marshalerEmbedPointerReceiver
    Label string `json:"label"`
}

type marshalerEmbedPointerIndirectHost struct {
    *marshalerEmbedPointerReceiver
    Label string `json:"label"`
}

type timeEmbedEvent struct {
    time.Time
    Name string `json:"name"`
}

type timeEmbedHolder struct {
    time.Time
}

type timeEmbedIndirectEvent struct {
    timeEmbedHolder
    Name string `json:"name"`
}

type timeEmbedBesideAMarshaler struct {
    time.Time
    marshalerEmbedPrice
}

type marshalerEmbedInterfaceHost struct {
    json.Marshaler
    X int `json:"x"`
}

func TestBuildSchema_EmbeddedTimeFollowsThePromotedCodec(t *testing.T) {
    encoded, err := json.Marshal(
        timeEmbedEvent{
            Time: time.Date(2026, 7, 25, 12, 0, 0, 0, time.UTC),
            Name: "launch",
        },
    )
    if nil != err {
        t.Fatalf("unexpected error: %v", err)
    }

    if `"2026-07-25T12:00:00Z"` != string(encoded) {
        t.Fatalf("expected the promoted MarshalJSON to own the wire form, got %s", encoded)
    }

    schema := buildSchema(reflect.TypeOf(timeEmbedEvent{}), map[string]*Schema{}, map[reflect.Type]string{}, map[reflect.Type]bool{})

    if "string" != schema.Type || "date-time" != schema.Format {
        t.Fatalf("expected the embedded time codec to be advertised as a date-time string, got %+v", schema)
    }

    if 0 != len(schema.Properties) {
        t.Fatalf("expected no properties for a value encoded as a bare string, got %+v", schema.Properties)
    }
}

func TestBuildSchema_NestedEmbeddedTimeFollowsThePromotedCodec(t *testing.T) {
    encoded, err := json.Marshal(timeEmbedIndirectEvent{Name: "launch"})
    if nil != err {
        t.Fatalf("unexpected error: %v", err)
    }

    if `"0001-01-01T00:00:00Z"` != string(encoded) {
        t.Fatalf("expected the twice-promoted MarshalJSON to own the wire form, got %s", encoded)
    }

    components := map[string]*Schema{}
    schema := buildSchema(reflect.TypeOf(timeEmbedIndirectEvent{}), components, map[reflect.Type]string{}, map[reflect.Type]bool{})

    if "string" != schema.Type || "date-time" != schema.Format {
        t.Fatalf("expected a date-time string, got %+v", schema)
    }

    if 0 != len(components) {
        t.Fatalf("expected no component for a value encoded as a bare string, got %v", componentKeyList(components))
    }
}

func TestBuildSchema_UserMarshalerEmbedKeepsItsObjectSchema(t *testing.T) {
    encoded, err := json.Marshal(marshalerEmbedLine{Label: "seat"})
    if nil != err {
        t.Fatalf("unexpected error: %v", err)
    }

    if `"USD 1.00"` != string(encoded) {
        t.Fatalf("expected the promoted MarshalJSON to own the wire form, got %s", encoded)
    }

    components := map[string]*Schema{}
    schema := buildSchema(reflect.TypeOf(marshalerEmbedLine{}), components, map[reflect.Type]string{}, map[reflect.Type]bool{})

    if "#/components/schemas/marshalerEmbedLine" != schema.Reference {
        t.Fatalf("expected the enclosing type to keep its own component, got %+v", schema)
    }

    component, present := components["marshalerEmbedLine"]
    if false == present {
        t.Fatalf("expected a component for the enclosing type, got %v", componentKeyList(components))
    }

    for _, propertyName := range []string{"amount", "currency", "label"} {
        if _, exists := component.Properties[propertyName]; false == exists {
            t.Fatalf("expected the promoted property %q, got %+v", propertyName, component.Properties)
        }
    }
}

func TestBuildSchema_PointerReceiverMarshalerEmbedMatchesTheValueWireForm(t *testing.T) {
    encoded, err := json.Marshal(marshalerEmbedPointerHost{Label: "seat"})
    if nil != err {
        t.Fatalf("unexpected error: %v", err)
    }

    if `{"grams":0,"label":"seat"}` != string(encoded) {
        t.Fatalf("expected the value form to spread the embed's fields, got %s", encoded)
    }

    components := map[string]*Schema{}
    schema := buildSchema(reflect.TypeOf(marshalerEmbedPointerHost{}), components, map[reflect.Type]string{}, map[reflect.Type]bool{})

    if "#/components/schemas/marshalerEmbedPointerHost" != schema.Reference {
        t.Fatalf("expected the enclosing type to keep its own component, got %+v", schema)
    }

    component := components["marshalerEmbedPointerHost"]
    for _, propertyName := range []string{"grams", "label"} {
        if _, exists := component.Properties[propertyName]; false == exists {
            t.Fatalf("expected the promoted property %q, got %+v", propertyName, component.Properties)
        }
    }
}

func TestPromotedMarshalerOrigin_APointerEmbedWithAPointerReceiverCodecIsUnresolved(t *testing.T) {
    hostType := reflect.TypeOf(marshalerEmbedPointerIndirectHost{})

    if false == hostType.Implements(jsonMarshalerInterfaceType) {
        t.Fatalf("expected the pointer embed to promote its codec onto the enclosing value")
    }

    if true == reflect.TypeOf(marshalerEmbedPointerReceiver{}).Implements(jsonMarshalerInterfaceType) {
        t.Fatalf("expected the dereferenced embed to keep its codec out of the value method set")
    }

    origin, depth, resolved := promotedMarshalerOrigin(hostType, map[reflect.Type]bool{})

    if true == resolved {
        t.Fatalf("expected an unresolvable promotion, got origin %v at depth %d", origin, depth)
    }

    if nil != origin || 0 != depth {
        t.Fatalf("expected no origin and a zero depth for an unresolved promotion, got %v at depth %d", origin, depth)
    }

    encoded, err := json.Marshal(marshalerEmbedPointerIndirectHost{
        marshalerEmbedPointerReceiver: &marshalerEmbedPointerReceiver{Grams: 1000},
        Label:                         "seat",
    })
    if nil != err {
        t.Fatalf("unexpected error: %v", err)
    }

    if `"1kg"` != string(encoded) {
        t.Fatalf("expected the promoted pointer-receiver codec to own the wire form, got %s", encoded)
    }

    components := map[string]*Schema{}
    schema := buildSchema(hostType, components, map[reflect.Type]string{}, map[reflect.Type]bool{})

    if "#/components/schemas/marshalerEmbedPointerIndirectHost" != schema.Reference {
        t.Fatalf("expected the unresolved promotion to keep the object schema, got %+v", schema)
    }

    component := components["marshalerEmbedPointerIndirectHost"]
    for _, propertyName := range []string{"grams", "label"} {
        if _, exists := component.Properties[propertyName]; false == exists {
            t.Fatalf("expected the promoted property %q, got %+v", propertyName, component.Properties)
        }
    }
}

func TestBuildSchema_AmbiguousMarshalerEmbedsKeepPromotedProperties(t *testing.T) {
    encoded, err := json.Marshal(marshalerEmbedAmbiguous{})
    if nil != err {
        t.Fatalf("unexpected error: %v", err)
    }

    if `{"amount":0,"currency":"","grams":0}` != string(encoded) {
        t.Fatalf("expected two equal-depth marshalers to promote nothing, got %s", encoded)
    }

    components := map[string]*Schema{}
    schema := buildSchema(reflect.TypeOf(marshalerEmbedAmbiguous{}), components, map[reflect.Type]string{}, map[reflect.Type]bool{})

    component, present := components["marshalerEmbedAmbiguous"]
    if false == present {
        t.Fatalf("expected an object component, got %+v", schema)
    }

    for _, propertyName := range []string{"amount", "currency", "grams"} {
        if _, exists := component.Properties[propertyName]; false == exists {
            t.Fatalf("expected the promoted property %q, got %+v", propertyName, component.Properties)
        }
    }
}

func TestBuildSchema_TimeEmbedBesideAMarshalerKeepsItsObjectSchema(t *testing.T) {
    encoded, err := json.Marshal(timeEmbedBesideAMarshaler{})
    if nil != err {
        t.Fatalf("unexpected error: %v", err)
    }

    if `"0001-01-01T00:00:00Z"` != string(encoded) {
        t.Fatalf("expected the promoted MarshalText to own the wire form, got %s", encoded)
    }

    if true == reflect.TypeOf(timeEmbedBesideAMarshaler{}).Implements(jsonMarshalerInterfaceType) {
        t.Fatalf("expected two equal-depth marshaler embeds to promote no MarshalJSON")
    }

    components := map[string]*Schema{}
    schema := buildSchema(reflect.TypeOf(timeEmbedBesideAMarshaler{}), components, map[reflect.Type]string{}, map[reflect.Type]bool{})

    if "#/components/schemas/timeEmbedBesideAMarshaler" != schema.Reference {
        t.Fatalf("expected the enclosing type to keep its own component, got %+v", schema)
    }
}

func TestBuildSchema_EmbeddedMarshalerInterfaceKeepsItsObjectSchema(t *testing.T) {
    components := map[string]*Schema{}
    schema := buildSchema(reflect.TypeOf(marshalerEmbedInterfaceHost{}), components, map[reflect.Type]string{}, map[reflect.Type]bool{})

    if "#/components/schemas/marshalerEmbedInterfaceHost" != schema.Reference {
        t.Fatalf("expected the enclosing type to keep its own component, got %+v", schema)
    }

    component := components["marshalerEmbedInterfaceHost"]
    if _, exists := component.Properties["x"]; false == exists {
        t.Fatalf("expected the sibling property, got %+v", component.Properties)
    }
}

type timeEmbedShadowingObjectCodec struct {
    Cents int `json:"cents"`
}

func (instance timeEmbedShadowingObjectCodec) MarshalJSON() ([]byte, error) {
    return []byte(`{"cents":0}`), nil
}

type timeEmbedShadowedByAnObjectCodec struct {
    timeEmbedShadowingObjectCodec
    timeEmbedHolder
}

type timeEmbedShadowingScalarCodec string

func (instance timeEmbedShadowingScalarCodec) MarshalJSON() ([]byte, error) {
    return []byte(`"1kg"`), nil
}

type timeEmbedShadowedByAScalarCodec struct {
    timeEmbedShadowingScalarCodec
    timeEmbedHolder
}

type timeEmbedAboveADeeperCodec struct {
    time.Time
    marshalerEmbedLine
}

func TestBuildSchema_ShallowerMarshalerEmbedShadowsADeeperTimeCodec(t *testing.T) {
    encoded, err := json.Marshal(timeEmbedShadowedByAnObjectCodec{})
    if nil != err {
        t.Fatalf("unexpected error: %v", err)
    }

    if `{"cents":0}` != string(encoded) {
        t.Fatalf("expected the shallower MarshalJSON to own the wire form, got %s", encoded)
    }

    components := map[string]*Schema{}
    schema := buildSchema(reflect.TypeOf(timeEmbedShadowedByAnObjectCodec{}), components, map[reflect.Type]string{}, map[reflect.Type]bool{})

    if "#/components/schemas/timeEmbedShadowedByAnObjectCodec" != schema.Reference {
        t.Fatalf("expected the enclosing type to keep its object schema, got %+v", schema)
    }

    if "date-time" == schema.Format {
        t.Fatalf("expected no date-time advertisement for a body encoded as an object, got %+v", schema)
    }
}

func TestBuildSchema_NonStructMarshalerEmbedShadowsADeeperTimeCodec(t *testing.T) {
    encoded, err := json.Marshal(timeEmbedShadowedByAScalarCodec{})
    if nil != err {
        t.Fatalf("unexpected error: %v", err)
    }

    if `"1kg"` != string(encoded) {
        t.Fatalf("expected the shallower MarshalJSON to own the wire form, got %s", encoded)
    }

    components := map[string]*Schema{}
    schema := buildSchema(reflect.TypeOf(timeEmbedShadowedByAScalarCodec{}), components, map[reflect.Type]string{}, map[reflect.Type]bool{})

    if "date-time" == schema.Format {
        t.Fatalf("expected no date-time advertisement for a body no time codec writes, got %+v", schema)
    }

    if "#/components/schemas/timeEmbedShadowedByAScalarCodec" != schema.Reference {
        t.Fatalf("expected the enclosing type to keep its object schema, got %+v", schema)
    }
}

func TestBuildSchema_TimeEmbedOutranksADeeperMarshalerEmbed(t *testing.T) {
    encoded, err := json.Marshal(timeEmbedAboveADeeperCodec{})
    if nil != err {
        t.Fatalf("unexpected error: %v", err)
    }

    if `"0001-01-01T00:00:00Z"` != string(encoded) {
        t.Fatalf("expected the shallower time codec to own the wire form, got %s", encoded)
    }

    schema := buildSchema(reflect.TypeOf(timeEmbedAboveADeeperCodec{}), map[string]*Schema{}, map[reflect.Type]string{}, map[reflect.Type]bool{})

    if "string" != schema.Type || "date-time" != schema.Format {
        t.Fatalf("expected a date-time string, got %+v", schema)
    }
}

type timeEmbedWithADeclaredCodec struct {
    timeEmbedHolder
}

func (instance timeEmbedWithADeclaredCodec) MarshalJSON() ([]byte, error) {
    return []byte(`{"declared":true}`), nil
}

type timeEmbedPointerCycle struct {
    *timeEmbedPointerCycle
    time.Time
}

type timeEmbedNamedByATag struct {
    time.Time `json:"at"`
    Name      string `json:"name"`
}

func TestBuildSchema_ADeclaredCodecOverATimeEmbedIsNotDistinguishable(t *testing.T) {
    encoded, err := json.Marshal(timeEmbedWithADeclaredCodec{})
    if nil != err {
        t.Fatalf("unexpected error: %v", err)
    }

    if `{"declared":true}` != string(encoded) {
        t.Fatalf("expected the declared codec to own the wire form, got %s", encoded)
    }

    schema := buildSchema(reflect.TypeOf(timeEmbedWithADeclaredCodec{}), map[string]*Schema{}, map[reflect.Type]string{}, map[reflect.Type]bool{})

    if "date-time" != schema.Format {
        t.Fatalf("expected the undetectable declaration to leave the date-time string, got %+v", schema)
    }
}

func TestBuildSchema_TimeCodecBehindAPointerCycleKeepsItsObjectSchema(t *testing.T) {
    encoded, err := json.Marshal(timeEmbedPointerCycle{})
    if nil != err {
        t.Fatalf("unexpected error: %v", err)
    }

    if `"0001-01-01T00:00:00Z"` != string(encoded) {
        t.Fatalf("expected the promoted time codec to own the wire form, got %s", encoded)
    }

    components := map[string]*Schema{}
    schema := buildSchema(reflect.TypeOf(timeEmbedPointerCycle{}), components, map[reflect.Type]string{}, map[reflect.Type]bool{})

    if "#/components/schemas/timeEmbedPointerCycle" != schema.Reference {
        t.Fatalf("expected the unresolved promotion to keep the object schema, got %+v", schema)
    }
}

func TestBuildSchema_JsonNamedTimeEmbedStillPromotesItsCodec(t *testing.T) {
    encoded, err := json.Marshal(timeEmbedNamedByATag{Name: "launch"})
    if nil != err {
        t.Fatalf("unexpected error: %v", err)
    }

    if `"0001-01-01T00:00:00Z"` != string(encoded) {
        t.Fatalf("expected the promoted codec to own the wire form, got %s", encoded)
    }

    schema := buildSchema(reflect.TypeOf(timeEmbedNamedByATag{}), map[string]*Schema{}, map[reflect.Type]string{}, map[reflect.Type]bool{})

    if "string" != schema.Type || "date-time" != schema.Format {
        t.Fatalf("expected a date-time string, got %+v", schema)
    }
}

var componentKeyGrammar = regexp.MustCompile(`^[a-zA-Z0-9.\-_]+$`)

func componentKeyList(components map[string]*Schema) []string {
    keys := make([]string, 0, len(components))
    for key := range components {
        keys = append(keys, key)
    }
    sort.Strings(keys)

    return keys
}

func assertResolvableComponentReference(t *testing.T, schema *Schema, components map[string]*Schema) {
    t.Helper()

    tokens := strings.Split(schema.Reference, "/")
    if 4 != len(tokens) || "#" != tokens[0] || "components" != tokens[1] || "schemas" != tokens[2] {
        t.Fatalf("expected a three-token json pointer into the components, got %q", schema.Reference)
    }

    if false == componentKeyGrammar.MatchString(tokens[3]) {
        t.Fatalf("expected a component key matching the openapi key grammar, got %q", tokens[3])
    }

    if _, present := components[tokens[3]]; false == present {
        t.Fatalf("expected %q to resolve in the components, got %v", tokens[3], componentKeyList(components))
    }
}

func TestSchemaComponentName_GenericInstantiatedWithASamePackageType(t *testing.T) {
    components := map[string]*Schema{}

    schema := buildSchema(reflect.TypeOf(genericPage[genericPageUser]{}), components, map[reflect.Type]string{}, map[reflect.Type]bool{})

    assertResolvableComponentReference(t, schema, components)
}

func TestSchemaComponentName_GenericInstantiatedWithACrossPackageType(t *testing.T) {
    components := map[string]*Schema{}

    schema := buildSchema(reflect.TypeOf(genericPage[neturl.URL]{}), components, map[reflect.Type]string{}, map[reflect.Type]bool{})

    assertResolvableComponentReference(t, schema, components)
}

func TestSchemaComponentName_DistinctGenericsThatSanitizeAlikeStayDisambiguated(t *testing.T) {
    components := map[string]*Schema{}
    names := map[reflect.Type]string{}
    visited := map[reflect.Type]bool{}

    first := buildSchema(reflect.TypeOf(genericPage[genericPageUser]{}), components, names, visited)
    second := buildSchema(reflect.TypeOf(genericPage[*genericPageUser]{}), components, names, visited)

    assertResolvableComponentReference(t, first, components)
    assertResolvableComponentReference(t, second, components)

    if first.Reference+"2" != second.Reference {
        t.Fatalf("expected the colliding instantiation to be disambiguated as %q, got %q", first.Reference+"2", second.Reference)
    }
}

type cyclicMetadata map[string]cyclicMetadata

type cyclicNodes []cyclicNodes

type cyclicNext *cyclicNext

type cyclicLeft []cyclicRight

type cyclicRight []cyclicLeft

type cyclicInterfaceElement interface {
    Children() cyclicInterfaceList
}

type cyclicInterfaceList []cyclicInterfaceElement

type cyclicStructNode struct {
    Value    string              `json:"value"`
    Children []*cyclicStructNode `json:"children"`
}

type cyclicShapeHost struct {
    Metadata cyclicMetadata      `json:"metadata"`
    Nodes    cyclicNodes         `json:"nodes"`
    Next     cyclicNext          `json:"next"`
    Left     cyclicLeft          `json:"left"`
    Dynamic  cyclicInterfaceList `json:"dynamic"`
    Node     *cyclicStructNode   `json:"node"`
}

const cyclicShapeChildMarker = "MELODY_OPENAPI_CYCLIC_SHAPE_CHILD"

func TestBuildSchema_TypeCyclesTerminateWithoutKillingTheProcess(t *testing.T) {
    if "" != os.Getenv(cyclicShapeChildMarker) {
        assertCyclicShapesAreDescribed(t)

        return
    }

    command := exec.Command(
        os.Args[0],
        "-test.run=^TestBuildSchema_TypeCyclesTerminateWithoutKillingTheProcess$",
        "-test.v",
        "-test.timeout=60s",
    )
    command.Env = append(os.Environ(), cyclicShapeChildMarker+"=1")

    output, runErr := command.CombinedOutput()
    if nil != runErr {
        t.Fatalf("schema generation for a cyclic type did not survive: %v\n%s", runErr, output)
    }
}

func assertCyclicShapesAreDescribed(t *testing.T) {
    t.Helper()

    assertNamedMapCycleIsDescribed(t)
    assertNamedSliceCycleIsDescribed(t)
    assertNamedPointerCycleIsDescribed(t)
    assertMutualCollectionCycleIsDescribed(t)
    assertInterfaceCycleIsDescribed(t)
    assertStructCycleIsDescribed(t)
    assertEveryCyclicShapeMarshalsAsOneDocument(t)
}

func assertNamedMapCycleIsDescribed(t *testing.T) {
    t.Helper()

    components := map[string]*Schema{}

    schema := buildSchema(reflect.TypeOf(cyclicMetadata{}), components, map[reflect.Type]string{}, map[reflect.Type]bool{})

    assertResolvableComponentReference(t, schema, components)

    component := components[componentKeyOfReference(schema.Reference)]
    if "object" != component.Type || nil == component.AdditionalProperties {
        t.Fatalf("expected the named map component to describe an object with additional properties, got %+v", component)
    }

    if schema.Reference != component.AdditionalProperties.Reference {
        t.Fatalf("expected the map value to point back at %q, got %+v", schema.Reference, component.AdditionalProperties)
    }
}

func assertNamedSliceCycleIsDescribed(t *testing.T) {
    t.Helper()

    components := map[string]*Schema{}

    schema := buildSchema(reflect.TypeOf(cyclicNodes{}), components, map[reflect.Type]string{}, map[reflect.Type]bool{})

    assertResolvableComponentReference(t, schema, components)

    component := components[componentKeyOfReference(schema.Reference)]
    if "array" != component.Type || nil == component.Items {
        t.Fatalf("expected the named slice component to describe an array with items, got %+v", component)
    }

    if schema.Reference != component.Items.Reference {
        t.Fatalf("expected the slice element to point back at %q, got %+v", schema.Reference, component.Items)
    }
}

func assertNamedPointerCycleIsDescribed(t *testing.T) {
    t.Helper()

    components := map[string]*Schema{}

    schema := buildSchema(reflect.TypeOf(cyclicNext(nil)), components, map[reflect.Type]string{}, map[reflect.Type]bool{})

    if false == strings.Contains(schema.Description, "nesting depth") {
        t.Fatalf("expected a pointer type that dereferences to itself to be described as bounded, got %+v", schema)
    }

    if "" != schema.Type || "" != schema.Reference {
        t.Fatalf("expected the bounded position to carry no type and no reference, got %+v", schema)
    }

    if false == schema.Nullable {
        t.Fatalf("expected a pointer type to stay nullable, got %+v", schema)
    }
}

func assertMutualCollectionCycleIsDescribed(t *testing.T) {
    t.Helper()

    components := map[string]*Schema{}

    schema := buildSchema(reflect.TypeOf(cyclicLeft{}), components, map[reflect.Type]string{}, map[reflect.Type]bool{})

    assertResolvableComponentReference(t, schema, components)

    left := components[componentKeyOfReference(schema.Reference)]
    if "array" != left.Type || nil == left.Items || "" == left.Items.Reference {
        t.Fatalf("expected the first component to reference the second, got %+v", left)
    }

    assertResolvableComponentReference(t, left.Items, components)

    right := components[componentKeyOfReference(left.Items.Reference)]
    if "array" != right.Type || nil == right.Items || schema.Reference != right.Items.Reference {
        t.Fatalf("expected the second component to reference %q, got %+v", schema.Reference, right)
    }
}

func assertInterfaceCycleIsDescribed(t *testing.T) {
    t.Helper()

    components := map[string]*Schema{}

    schema := buildSchema(reflect.TypeOf(cyclicInterfaceList{}), components, map[reflect.Type]string{}, map[reflect.Type]bool{})

    if "array" != schema.Type || nil == schema.Items {
        t.Fatalf("expected a list of interfaces to stay an inline array, got %+v", schema)
    }

    if "" != schema.Items.Type || "" != schema.Items.Reference {
        t.Fatalf("expected the interface element to stay undescribed, got %+v", schema.Items)
    }

    if 0 != len(components) {
        t.Fatalf("expected a cycle broken by an interface to need no component, got %v", componentKeyList(components))
    }
}

func assertStructCycleIsDescribed(t *testing.T) {
    t.Helper()

    components := map[string]*Schema{}

    schema := buildSchema(reflect.TypeOf(cyclicStructNode{}), components, map[reflect.Type]string{}, map[reflect.Type]bool{})

    assertResolvableComponentReference(t, schema, components)

    component := components[componentKeyOfReference(schema.Reference)]
    children := component.Properties["children"]
    if nil == children || "array" != children.Type || nil == children.Items {
        t.Fatalf("expected the recursive struct field to stay an inline array, got %+v", children)
    }

    if 1 != len(children.Items.AllOf) || schema.Reference != children.Items.AllOf[0].Reference {
        t.Fatalf("expected the child element to point back at %q, got %+v", schema.Reference, children.Items)
    }
}

func assertEveryCyclicShapeMarshalsAsOneDocument(t *testing.T) {
    t.Helper()

    components := map[string]*Schema{}

    schema := buildSchema(reflect.TypeOf(cyclicShapeHost{}), components, map[reflect.Type]string{}, map[reflect.Type]bool{})

    assertResolvableComponentReference(t, schema, components)

    document := &Document{
        OpenApi:    "3.0.3",
        Info:       Info{Title: "cyclic", Version: "1"},
        Paths:      map[string]PathItem{},
        Components: &Components{Schemas: components},
    }

    if _, marshalErr := json.Marshal(document); nil != marshalErr {
        t.Fatalf("expected a document carrying every cyclic shape to marshal, got: %v", marshalErr)
    }
}

func componentKeyOfReference(reference string) string {
    return strings.TrimPrefix(reference, "#/components/schemas/")
}

func TestBuildSchema_DepthBoundDescribesThePositionItStopsAt(t *testing.T) {
    deepType := reflect.TypeOf("")
    for level := 0; level < 200; level++ {
        deepType = reflect.SliceOf(deepType)
    }

    schema := buildSchema(deepType, map[string]*Schema{}, map[reflect.Type]string{}, map[reflect.Type]bool{})

    levels := 0
    current := schema
    for nil != current.Items {
        current = current.Items
        levels++
    }

    if 200 <= levels {
        t.Fatalf("expected the walk to stop before the innermost element, followed %d levels", levels)
    }

    if false == strings.Contains(current.Description, "nesting depth") {
        t.Fatalf("expected the stopping position to carry a diagnostic, got %+v", current)
    }

    if "" != current.Type {
        t.Fatalf("expected the stopping position to accept any value, got %+v", current)
    }
}

type cyclicTaggedHost struct {
    Metadata cyclicMetadata    `json:"metadata" validate:"notEmpty"`
    Nodes    cyclicNodes       `json:"nodes" validate:"notEmpty"`
    Optional *cyclicNodes      `json:"optional" validate:"notEmpty"`
    Ranked   cyclicNodes       `json:"ranked" validate:"greaterThan"`
    Labelled cyclicNodes       `json:"labelled" validate:"notBlank"`
    Counted  cyclicNodes       `json:"counted" validate:"notEmpty(mode=hard)"`
    Node     *cyclicStructNode `json:"node" validate:"notEmpty"`
}

func TestBuildSchema_NotEmptyFollowsAReferenceToAPromotedCollection(t *testing.T) {
    components := map[string]*Schema{}

    buildSchema(reflect.TypeOf(cyclicTaggedHost{}), components, map[reflect.Type]string{}, map[reflect.Type]bool{})

    schema := components["cyclicTaggedHost"]
    if nil == schema {
        t.Fatalf("expected the host schema to be registered in components, got %v", componentKeyList(components))
    }

    metadata := schema.Properties["metadata"]
    assertReferenceCarriesFloor(t, metadata, "#/components/schemas/cyclicMetadata", "minProperties", components)

    nodes := schema.Properties["nodes"]
    assertReferenceCarriesFloor(t, nodes, "#/components/schemas/cyclicNodes", "minItems", components)

    optional := schema.Properties["optional"]
    if nil == optional || true == optional.Nullable {
        t.Fatalf("expected notEmpty to withdraw the null a pointer field advertises, got %+v", optional)
    }
    assertReferenceCarriesFloor(t, optional, "#/components/schemas/cyclicNodes", "minItems", components)

    for _, fieldName := range []string{"metadata", "nodes", "optional"} {
        property := schema.Properties[fieldName]
        for _, member := range property.AllOf {
            if true == isImpossibleObject(member) {
                t.Fatalf("expected %q to stay satisfiable behind its reference, got %+v", fieldName, property)
            }
        }
    }

    for _, fieldName := range []string{"metadata", "nodes", "optional"} {
        if false == containsString(schema.Required, fieldName) {
            t.Fatalf("expected notEmpty to keep %q required, got %v", fieldName, schema.Required)
        }
    }
}

func TestBuildSchema_AReferenceStaysUnsatisfiableWhereTheValidatorRejectsIt(t *testing.T) {
    components := map[string]*Schema{}

    buildSchema(reflect.TypeOf(cyclicTaggedHost{}), components, map[reflect.Type]string{}, map[reflect.Type]bool{})

    schema := components["cyclicTaggedHost"]
    if nil == schema {
        t.Fatalf("expected the host schema to be registered in components, got %v", componentKeyList(components))
    }

    for _, fieldName := range []string{"ranked", "counted", "node"} {
        property := schema.Properties[fieldName]
        if nil == property {
            t.Fatalf("expected the %q property to exist", fieldName)
        }

        if true == property.Nullable || 0 == len(property.AllOf) || false == isImpossibleObject(property.AllOf[len(property.AllOf)-1]) {
            t.Fatalf("expected %q to stay unsatisfiable behind its reference, got %+v", fieldName, property)
        }
    }

    labelled := schema.Properties["labelled"]
    if nil == labelled || 0 == len(labelled.AllOf) || false == isImpossibleObject(labelled.AllOf[len(labelled.AllOf)-1]) {
        t.Fatalf("expected notBlank on a non-pointer collection contradicted behind its reference, got %+v", labelled)
    }
}

type referencedStringConstraintInner struct {
    Name string `json:"name"`
}

type referencedStringConstraintRequest struct {
    Fixed    referencedStringConstraintInner  `json:"fixed" validate:"min=5"`
    Optional *referencedStringConstraintInner `json:"optional" validate:"max=5"`
}

func TestBuildSchema_StringConstraintsOnAReferenceAreUnsatisfiable(t *testing.T) {
    components := map[string]*Schema{}
    buildSchema(reflect.TypeOf(referencedStringConstraintRequest{}), components, map[reflect.Type]string{}, map[reflect.Type]bool{})

    schema := components["referencedStringConstraintRequest"]
    if nil == schema {
        t.Fatalf("expected the request component to be built")
    }

    fixed := schema.Properties["fixed"]
    if nil == fixed || true == fixed.Nullable || 0 == len(fixed.AllOf) || false == isImpossibleObject(fixed.AllOf[len(fixed.AllOf)-1]) {
        t.Fatalf("expected min=5 on a struct reference contradicted with nullable cleared, got %+v", fixed)
    }
    if false == containsString(schema.Required, "fixed") {
        t.Fatalf("expected the non-pointer reject-all field required, got %v", schema.Required)
    }

    optional := schema.Properties["optional"]
    if nil == optional || false == optional.Nullable || 0 == len(optional.AllOf) || false == isImpossibleObject(optional.AllOf[len(optional.AllOf)-1]) {
        t.Fatalf("expected max=5 on a *struct reference contradicted while KEEPING nullable (the constraint passes the nil pointer), got %+v", optional)
    }
    if true == containsString(schema.Required, "optional") {
        t.Fatalf("expected the pointer field to stay optional (its absence is the null the validator skips), got %v", schema.Required)
    }
}

type unsatisfiableEmbedComponent struct {
    EmbedAudit `validate:"notEmpty"`
    Label      string `json:"label"`
}

type unsatisfiableComponentHolderRequest struct {
    Fixed    unsatisfiableEmbedComponent  `json:"fixed"`
    Optional *unsatisfiableEmbedComponent `json:"optional"`
}

func TestBuildSchema_FieldOfAnUnsatisfiableComponentIsRequired(t *testing.T) {
    components := map[string]*Schema{}
    buildSchema(reflect.TypeOf(unsatisfiableComponentHolderRequest{}), components, map[reflect.Type]string{}, map[reflect.Type]bool{})

    schema := components["unsatisfiableComponentHolderRequest"]
    if nil == schema {
        t.Fatalf("expected the request component to be built")
    }

    if false == containsString(schema.Required, "fixed") {
        t.Fatalf("expected the non-pointer field of an unsatisfiable component required, got %v", schema.Required)
    }

    if true == containsString(schema.Required, "optional") {
        t.Fatalf("expected the pointer field of an unsatisfiable component to stay optional, got %v", schema.Required)
    }
}

func TestReferencedCollectionKind_ResolutionTerminatesOnACyclicComponentsMap(t *testing.T) {
    components := map[string]*Schema{
        "selfPointing":  {Reference: "#/components/schemas/selfPointing"},
        "leftPointing":  {Reference: "#/components/schemas/rightPointing"},
        "rightPointing": {Reference: "#/components/schemas/leftPointing"},
        "missing":       {Reference: "#/components/schemas/absent"},
        "throughToList": {Reference: "#/components/schemas/list"},
        "list":          {Type: "array", Items: &Schema{Type: "string"}},
        "dictionary":    {Type: "object", AdditionalProperties: &Schema{Type: "string"}},
        "placeholder":   {Type: "object"},
        "record":        {Type: "object", Properties: map[string]*Schema{"name": {Type: "string"}}},
    }

    cases := []struct {
        reference string
        expected  string
    }{
        {"#/components/schemas/selfPointing", ""},
        {"#/components/schemas/leftPointing", ""},
        {"#/components/schemas/missing", ""},
        {"#/components/schemas/absent", ""},
        {"#/components/schemas/throughToList", "array"},
        {"#/components/schemas/list", "array"},
        {"#/components/schemas/dictionary", "object"},
        {"#/components/schemas/placeholder", ""},
        {"#/components/schemas/record", ""},
    }

    for _, testCase := range cases {
        if resolved := referencedCollectionKind(&Schema{Reference: testCase.reference}, components); testCase.expected != resolved {
            t.Fatalf("expected %q to resolve to %q, got %q", testCase.reference, testCase.expected, resolved)
        }

        wrapped := &Schema{AllOf: []*Schema{{Reference: testCase.reference}}, Nullable: true}
        if resolved := referencedCollectionKind(wrapped, components); testCase.expected != resolved {
            t.Fatalf("expected the nullable wrapper of %q to resolve to %q, got %q", testCase.reference, testCase.expected, resolved)
        }
    }

    if resolved := referencedCollectionKind(&Schema{Type: "array"}, components); "" != resolved {
        t.Fatalf("expected a schema without a reference to resolve to nothing, got %q", resolved)
    }
}

type cyclicFixedRing [2]*cyclicFixedRing

type cyclicEmptyRing [0]*cyclicEmptyRing

type cyclicFixedArrayHost struct {
    Ring  cyclicFixedRing `json:"ring" validate:"notEmpty"`
    Empty cyclicEmptyRing `json:"empty" validate:"notEmpty"`
}

func TestBuildSchema_NotEmptyOnAPromotedFixedArrayKeepsTheFixedLengthReading(t *testing.T) {
    components := map[string]*Schema{}

    buildSchema(reflect.TypeOf(cyclicFixedArrayHost{}), components, map[reflect.Type]string{}, map[reflect.Type]bool{})

    schema := components["cyclicFixedArrayHost"]
    if nil == schema {
        t.Fatalf("expected the host schema to be registered in components, got %v", componentKeyList(components))
    }

    ring := schema.Properties["ring"]
    if nil == ring || "" == ring.Reference || 0 != len(ring.AllOf) || nil != ring.MinItems {
        t.Fatalf("expected notEmpty on a promoted fixed-length array to advertise no floor, got %+v", ring)
    }

    if true == containsString(schema.Required, "ring") {
        t.Fatalf("expected a non-pointer fixed-length array not to be required under notEmpty, got %v", schema.Required)
    }

    empty := schema.Properties["empty"]
    if nil == empty || 0 == len(empty.AllOf) || false == isImpossibleObject(empty.AllOf[len(empty.AllOf)-1]) {
        t.Fatalf("expected notEmpty on a promoted zero-length array to advertise an unsatisfiable field, got %+v", empty)
    }
}

func assertReferenceCarriesFloor(t *testing.T, property *Schema, reference string, facet string, components map[string]*Schema) {
    t.Helper()

    if nil == property {
        t.Fatalf("expected a property carrying %q", reference)
    }

    if "" != property.Reference {
        t.Fatalf("expected the reference to move into an allOf so the floor binds with it, got %+v", property)
    }

    if 2 != len(property.AllOf) || reference != property.AllOf[0].Reference {
        t.Fatalf("expected an allOf of [%s, floor], got %+v", reference, property)
    }

    assertResolvableComponentReference(t, property.AllOf[0], components)

    floor := property.AllOf[1]
    if "minItems" == facet {
        if nil == floor.MinItems || 1 != *floor.MinItems {
            t.Fatalf("expected the referenced array to carry minItems 1, got %+v", floor)
        }
        if nil != floor.MinProperties {
            t.Fatalf("expected an array floor to carry no minProperties, got %+v", floor)
        }

        return
    }

    if nil == floor.MinProperties || 1 != *floor.MinProperties {
        t.Fatalf("expected the referenced map to carry minProperties 1, got %+v", floor)
    }
    if nil != floor.MinItems {
        t.Fatalf("expected a map floor to carry no minItems, got %+v", floor)
    }
    if nil != floor.MaxProperties {
        t.Fatalf("expected the map floor to stay satisfiable, got %+v", floor)
    }
}

/* the only place openapi reaches validation, a test-only import keeping the generator dependency-free */

type lockstepPayload struct {
    Name string `json:"name"`
}

type lockstepNodes []lockstepNodes

var lockstepFieldTypes = []reflect.Type{
    reflect.TypeOf(""),
    reflect.TypeOf((*string)(nil)),
    reflect.TypeOf(0),
    reflect.TypeOf((*int)(nil)),
    reflect.TypeOf(uint(0)),
    reflect.TypeOf(float64(0)),
    reflect.TypeOf((*float64)(nil)),
    reflect.TypeOf(false),
    reflect.TypeOf([]byte(nil)),
    reflect.TypeOf((*[]byte)(nil)),
    reflect.TypeOf(time.Time{}),
    reflect.TypeOf((*time.Time)(nil)),
    reflect.TypeOf([]string(nil)),
    reflect.TypeOf(map[string]string(nil)),
    reflect.TypeOf(lockstepPayload{}),
    reflect.TypeOf((*lockstepPayload)(nil)),
    reflect.TypeOf(lockstepNodes(nil)),
}

var lockstepTags = []string{
    "min",
    "max",
    "greaterThan",
    "lessThan",
    "regex",
    "min=5abc",
    "max=1e3",
    "greaterThan=abc",
    "lessThan=-0.5",
    "min=",
    "min=+5",
    "max=007",
    "min=-5",
    "max=-1",
    "greaterThan=-1",
    "lessThan=-5",
    "greaterThan=0",
    "lessThan=0",
    "greaterThan=5",
    "min=0",
    "min=1",
    "min=2",
    "max=0",
    "max=5",
    "min=2,max=5",
    "min=2,max=1",
    "notBlank",
    "notEmpty",
    "email",
    "alpha",
    "numeric",
    "alphanumeric",
    "regex=^a+$",
    "regex=*",
    "regex=",
    "alpha,numeric",
    "notBlank,min=2,max=40",
    ",",
    "min(5)",
    "notEmpty(foo)",
    "alpha(x=1)",
    "numeric(x=1)",
    "alphanumeric(x=1)",
    "notEmpty(x=1)",
    "alpha=x",
    "numeric=1",
    "alphanumeric=x",
    "notEmpty=1",
    "nosuchrule",
}

func lockstepStructType(fieldType reflect.Type, tag string) reflect.Type {
    return reflect.StructOf([]reflect.StructField{{
        Name: "Value",
        Type: fieldType,
        Tag:  reflect.StructTag(`json:"value" validate:"` + tag + `"`),
    }})
}

func candidateValues(fieldType reflect.Type) []reflect.Value {
    if fieldType == reflect.TypeOf(time.Time{}) {
        return []reflect.Value{
            reflect.ValueOf(time.Time{}),
            reflect.ValueOf(time.Date(2024, 5, 1, 12, 0, 0, 0, time.UTC)),
        }
    }

    switch fieldType.Kind() {
    case reflect.Ptr:
        candidates := []reflect.Value{reflect.Zero(fieldType)}
        for _, element := range candidateValues(fieldType.Elem()) {
            pointer := reflect.New(fieldType.Elem())
            pointer.Elem().Set(element)
            candidates = append(candidates, pointer)
        }

        return candidates
    case reflect.String:
        var candidates []reflect.Value
        for _, text := range []string{"", "  ", "a", "abc", "abc123", "12345", "ABCdef", "user@example.com", "not-an-email", "aaa", "ăăă", strings.Repeat("a", 120)} {
            candidates = append(candidates, reflect.ValueOf(text).Convert(fieldType))
        }

        return candidates
    case reflect.Int, reflect.Int64:
        var candidates []reflect.Value
        for _, number := range []int{0, 1, 5, -1, -5, 100} {
            candidates = append(candidates, reflect.ValueOf(number).Convert(fieldType))
        }

        return candidates
    case reflect.Uint, reflect.Uint64:
        var candidates []reflect.Value
        for _, number := range []uint{0, 1, 5, 100} {
            candidates = append(candidates, reflect.ValueOf(number).Convert(fieldType))
        }

        return candidates
    case reflect.Float32, reflect.Float64:
        var candidates []reflect.Value
        for _, number := range []float64{0, 0.5, -0.5, 5, -5} {
            candidates = append(candidates, reflect.ValueOf(number).Convert(fieldType))
        }

        return candidates
    case reflect.Bool:
        return []reflect.Value{reflect.ValueOf(true), reflect.ValueOf(false)}
    case reflect.Slice:
        if reflect.Uint8 == fieldType.Elem().Kind() {
            return []reflect.Value{
                reflect.Zero(fieldType),
                reflect.MakeSlice(fieldType, 0, 0),
                reflect.ValueOf([]byte("ab")).Convert(fieldType),
            }
        }

        empty := reflect.MakeSlice(fieldType, 0, 0)
        one := reflect.MakeSlice(fieldType, 1, 1)
        two := reflect.MakeSlice(fieldType, 2, 2)
        if reflect.String == fieldType.Elem().Kind() {
            one.Index(0).SetString("a")
            two.Index(0).SetString("a")
            two.Index(1).SetString("b")
        }

        return []reflect.Value{reflect.Zero(fieldType), empty, one, two}
    case reflect.Map:
        empty := reflect.MakeMap(fieldType)
        one := reflect.MakeMap(fieldType)
        one.SetMapIndex(reflect.ValueOf("a").Convert(fieldType.Key()), reflect.Zero(fieldType.Elem()))

        return []reflect.Value{reflect.Zero(fieldType), empty, one}
    case reflect.Struct:
        zero := reflect.Zero(fieldType)
        populated := reflect.New(fieldType).Elem()
        if 0 < fieldType.NumField() && reflect.String == fieldType.Field(0).Type.Kind() {
            populated.Field(0).SetString("x")
        }

        return []reflect.Value{zero, populated}
    default:
        return []reflect.Value{reflect.Zero(fieldType)}
    }
}

/* the validator's own email pattern (validation/constraint_email.go) */
var lockstepEmailPattern = regexp.MustCompile(`^[a-zA-Z0-9._%+\-]+@[a-zA-Z0-9.\-]+\.[a-zA-Z]{2,}$`)

func isNullCandidate(value reflect.Value) bool {
    return reflect.Ptr == value.Kind() && true == value.IsNil()
}

func jsonTextForm(value reflect.Value) (string, bool) {
    if value.Type() == reflect.TypeOf(time.Time{}) {
        return value.Interface().(time.Time).Format(time.RFC3339Nano), true
    }

    if reflect.String == value.Kind() {
        return value.String(), true
    }

    if reflect.Slice == value.Kind() && reflect.Uint8 == value.Type().Elem().Kind() {
        return base64.StdEncoding.EncodeToString(value.Bytes()), true
    }

    return "", false
}

func jsonNumberForm(value reflect.Value) (float64, bool) {
    switch value.Kind() {
    case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
        return float64(value.Int()), true
    case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
        return float64(value.Uint()), true
    case reflect.Float32, reflect.Float64:
        return value.Float(), true
    }

    return 0, false
}

func schemaAccepts(schema *Schema, components map[string]*Schema, value reflect.Value) bool {
    if nil == schema {
        return true
    }

    if "" != schema.Reference {
        key := strings.TrimPrefix(schema.Reference, "#/components/schemas/")
        component, exists := components[key]
        if false == exists || nil == component {
            return true
        }

        return schemaAccepts(component, components, value)
    }

    if true == isNullCandidate(value) {
        return schema.Nullable
    }

    resolved := value
    for reflect.Ptr == resolved.Kind() {
        resolved = resolved.Elem()
    }

    if nil != schema.Not && true == schemaAccepts(schema.Not, components, resolved) {
        return false
    }

    for _, member := range schema.AllOf {
        if false == schemaAccepts(member, components, resolved) {
            return false
        }
    }

    if nil != schema.Enum {
        found := false
        for _, allowed := range *schema.Enum {
            if true == reflect.DeepEqual(allowed, resolved.Interface()) {
                found = true
            }
        }
        if false == found {
            return false
        }
    }

    if text, isText := jsonTextForm(resolved); true == isText {
        length := utf8.RuneCountInString(text)
        if nil != schema.MinLength && length < *schema.MinLength {
            return false
        }
        if nil != schema.MaxLength && length > *schema.MaxLength {
            return false
        }
        if "" != schema.Pattern {
            compiled, compileErr := regexp.Compile(schema.Pattern)
            if nil == compileErr && false == compiled.MatchString(text) {
                return false
            }
        }
        if "email" == schema.Format && false == lockstepEmailPattern.MatchString(text) {
            return false
        }
    }

    if number, isNumber := jsonNumberForm(resolved); true == isNumber {
        if nil != schema.Minimum {
            if number < *schema.Minimum {
                return false
            }
            if number == *schema.Minimum && nil != schema.ExclusiveMinimum && true == *schema.ExclusiveMinimum {
                return false
            }
        }
        if nil != schema.Maximum {
            if number > *schema.Maximum {
                return false
            }
            if number == *schema.Maximum && nil != schema.ExclusiveMaximum && true == *schema.ExclusiveMaximum {
                return false
            }
        }
    }

    if (reflect.Slice == resolved.Kind() && reflect.Uint8 != resolved.Type().Elem().Kind()) || reflect.Array == resolved.Kind() {
        length := resolved.Len()
        if nil != schema.MinItems && length < *schema.MinItems {
            return false
        }
        if nil != schema.MaxItems && length > *schema.MaxItems {
            return false
        }
    }

    if reflect.Map == resolved.Kind() {
        length := resolved.Len()
        if nil != schema.MinProperties && length < *schema.MinProperties {
            return false
        }
        if nil != schema.MaxProperties && length > *schema.MaxProperties {
            return false
        }
    }

    if reflect.Struct == resolved.Kind() && resolved.Type() != reflect.TypeOf(time.Time{}) {
        properties := resolved.NumField()
        if nil != schema.MinProperties && properties < *schema.MinProperties {
            return false
        }
        if nil != schema.MaxProperties && properties > *schema.MaxProperties {
            return false
        }
    }

    return true
}

func declaredDivergence(tag string, fieldType reflect.Type, value reflect.Value) bool {
    if true == lockstepTagNamesAnUnmodeledRule(tag) {
        return true
    }

    hasNotBlank := false
    for _, rule := range splitRules(tag) {
        name, _ := splitRule(rule)
        if "notBlank" == name {
            hasNotBlank = true
        }
    }
    if false == hasNotBlank {
        return false
    }

    resolved := value
    for reflect.Ptr == resolved.Kind() && false == resolved.IsNil() {
        resolved = resolved.Elem()
    }
    if reflect.String != resolved.Kind() {
        return false
    }

    text := resolved.String()

    return "" != text && "" == strings.TrimSpace(text)
}

func lockstepTagNamesAnUnmodeledRule(tag string) bool {
    for _, rule := range splitRules(tag) {
        name, _ := splitRule(rule)
        if "nosuchrule" == name {
            return true
        }
    }

    return false
}

func lockstepRequired(schema *Schema) bool {
    for _, name := range schema.Required {
        if "value" == name {
            return true
        }
    }

    return false
}

func TestLockstepMirrorNeverAdvertisesWhatTheValidatorRefuses(t *testing.T) {
    validatorInstance := validation.NewValidator(validation.ValidatorConfig{})

    for _, tag := range lockstepTags {
        for _, fieldType := range lockstepFieldTypes {
            structType := lockstepStructType(fieldType, tag)
            components := map[string]*Schema{}
            names := map[reflect.Type]string{}
            schema := schemaFromType(structType, components, names)

            property, exists := schema.Properties["value"]
            if false == exists || nil == property {
                t.Fatalf("tag %q on %v: the generated schema carries no property for the field", tag, fieldType)
            }

            if false == lockstepRequired(schema) && false == lockstepTagNamesAnUnmodeledRule(tag) {
                zeroStruct := reflect.New(structType).Elem()
                if validateErr := validatorInstance.Validate(testValidationRuntime(), zeroStruct.Interface(), validation.ValidateOptions{}); nil != validateErr {
                    t.Errorf(
                        "tag %q on %v: the spec leaves the field optional, the validator refuses the absent zero value: %v",
                        tag, fieldType, validateErr,
                    )
                }
            }

            for _, candidate := range candidateValues(fieldType) {
                if true == declaredDivergence(tag, fieldType, candidate) {
                    continue
                }

                if false == schemaAccepts(property, components, candidate) {
                    continue
                }

                structValue := reflect.New(structType).Elem()
                structValue.Field(0).Set(candidate)
                if validateErr := validatorInstance.Validate(testValidationRuntime(), structValue.Interface(), validation.ValidateOptions{}); nil != validateErr {
                    t.Errorf(
                        "tag %q on %v: the spec advertises %#v, the validator refuses it: %v",
                        tag, fieldType, candidate.Interface(), validateErr,
                    )
                }
            }
        }
    }
}

type textCodecRecord struct {
    Name string
}

func (instance textCodecRecord) MarshalText() ([]byte, error) {
    return []byte(instance.Name), nil
}

type textCodecLevel uint8

func (instance textCodecLevel) MarshalText() ([]byte, error) {
    return []byte("low"), nil
}

type textCodecName string

func (instance textCodecName) MarshalText() ([]byte, error) {
    return []byte(instance), nil
}

func TestBuildSchema_ATextCodecKeepsTheRulesItsKindCanPass(t *testing.T) {
    for label, row := range map[string]struct {
        fieldType reflect.Type
        tag       string
    }{
        "a string kind under a string rule":     {reflect.TypeFor[textCodecName](), "notBlank,min=2"},
        "an array under notEmpty":               {reflect.TypeFor[textCodecIdentifier](), "notEmpty"},
        "an interface under a string rule":      {reflect.TypeFor[encoding.TextMarshaler](), "max=5"},
        "a kind that is not a string, untagged": {reflect.TypeFor[textCodecRecord](), "-"},
    } {
        property := schemaFromType(lockstepStructType(row.fieldType, row.tag), map[string]*Schema{}, map[reflect.Type]string{}).Properties["value"]

        if false == schemaAccepts(property, map[string]*Schema{}, reflect.ValueOf("abc")) {
            t.Errorf("%s: expected the text advertised, got %+v", label, property)
        }
    }
}

type textCodecRatio float64

func (instance textCodecRatio) MarshalText() ([]byte, error) {
    return []byte("half"), nil
}

func TestBuildSchema_ANumericTextCodecAgreesWithTheValidator(t *testing.T) {
    validatorInstance := validation.NewValidator(validation.ValidatorConfig{})

    rows := []struct {
        fieldType   reflect.Type
        tag         string
        advertised  bool
        nullable    bool
        required    bool
        description string
    }{
        {reflect.TypeFor[textCodecLevel](), "greaterThan=0", true, false, true, "`greaterThan`"},
        {reflect.TypeFor[textCodecLevel](), "greaterThan=-1", true, false, false, "`greaterThan`"},
        {reflect.TypeFor[textCodecLevel](), "lessThan=5", true, false, false, "`lessThan`"},
        {reflect.TypeFor[textCodecLevel](), "greaterThan=0,lessThan=5,nosuchrule", true, false, true, "`greaterThan`, `lessThan`, `nosuchrule`"},
        {reflect.TypeFor[textCodecRatio](), "greaterThan=0", true, false, true, "`greaterThan`"},
        {reflect.TypeFor[*textCodecLevel](), "greaterThan=0", true, false, true, "`greaterThan`"},
        {reflect.TypeFor[textCodecLevel](), "", true, false, false, ""},
        {reflect.TypeFor[*textCodecLevel](), "", true, true, false, ""},
        {reflect.TypeFor[textCodecLevel](), "greaterThan", false, false, true, ""},
        {reflect.TypeFor[textCodecLevel](), "notBlank", false, false, true, ""},
        {reflect.TypeFor[textCodecLevel](), "notEmpty", false, false, true, ""},
        {reflect.TypeFor[textCodecLevel](), "max=5", false, false, true, ""},
        {reflect.TypeFor[*textCodecLevel](), "max=5", false, true, false, ""},
        {reflect.TypeFor[*textCodecLevel](), "max=5,greaterThan=0", false, false, true, ""},
    }

    for _, row := range rows {
        structType := lockstepStructType(row.fieldType, row.tag)
        schema := schemaFromType(structType, map[string]*Schema{}, map[reflect.Type]string{})
        property := schema.Properties["value"]

        if "string" != property.Type || row.advertised != schemaAccepts(property, nil, reflect.ValueOf("low")) || row.nullable != property.Nullable || row.required != lockstepRequired(schema) {
            t.Errorf("%q on %v: expected advertised=%v nullable=%v required=%v, got required=%v %+v", row.tag, row.fieldType, row.advertised, row.nullable, row.required, schema.Required, property)
        }

        if ("" == row.description) != ("" == property.Description) || false == strings.Contains(property.Description, row.description) {
            t.Errorf("%q on %v: expected the description to name %s, got %q", row.tag, row.fieldType, row.description, property.Description)
        }

        if true == strings.Contains(row.tag, "nosuchrule") {
            continue
        }

        absentPasses := nil == validatorInstance.Validate(testValidationRuntime(), reflect.New(structType).Elem().Interface(), validation.ValidateOptions{})
        if row.required == absentPasses {
            t.Errorf("%q on %v: the field is required=%v while the validator passes its absence=%v", row.tag, row.fieldType, row.required, absentPasses)
        }

        passes := false
        for _, number := range []int{1, 3} {
            holder := reflect.New(structType).Elem()
            target := holder.Field(0)
            if reflect.Pointer == target.Kind() {
                target.Set(reflect.New(target.Type().Elem()))
                target = target.Elem()
            }
            target.Set(reflect.ValueOf(number).Convert(target.Type()))
            passes = true == passes || nil == validatorInstance.Validate(testValidationRuntime(), holder.Interface(), validation.ValidateOptions{})
        }
        if row.advertised != passes {
            t.Errorf("%q on %v: advertised=%v while the validator passes a value=%v", row.tag, row.fieldType, row.advertised, passes)
        }
    }
}

type jsonCodecLevel uint8

func (instance jsonCodecLevel) MarshalJSON() ([]byte, error) {
    return []byte(`{"level":"low"}`), nil
}

func TestBuildSchema_TheStringOptionLeavesATypeWithItsOwnCodecAlone(t *testing.T) {
    var quotedCodecs struct {
        Text     textCodecLevel  `json:"text,string" validate:"greaterThan=0"`
        Pointer  *textCodecLevel `json:"pointer,string"`
        Refused  textCodecLevel  `json:"refused,string" validate:"max=5"`
        Document jsonCodecLevel  `json:"document,string"`
    }

    level := textCodecLevel(5)
    quotedCodecs.Pointer = &level

    encoded, encodeErr := json.Marshal(quotedCodecs)
    if nil != encodeErr || `{"text":"low","pointer":"low","refused":"low","document":{"level":"low"}}` != string(encoded) {
        t.Fatalf("expected the codecs to write the values, got %s, %v", encoded, encodeErr)
    }

    properties := schemaFromType(reflect.TypeOf(quotedCodecs), map[string]*Schema{}, map[reflect.Type]string{}).Properties

    for name, advertised := range map[string]bool{"text": true, "pointer": true, "refused": false} {
        if property := properties[name]; "string" != property.Type || "" != property.Pattern || advertised != schemaAccepts(property, nil, reflect.ValueOf("low")) {
            t.Errorf("%s: expected the text advertised=%v without a pattern, got %+v", name, advertised, property)
        }
    }

    if false == strings.Contains(properties["text"].Description, "`greaterThan`") {
        t.Errorf("expected the rule named, got %q", properties["text"].Description)
    }

    if document := properties["document"]; "" != document.Type || "" != document.Pattern {
        t.Errorf("expected a document of any shape, got %+v", document)
    }
}

func TestBuildSchema_ANullableTextCodecUnderAStringRuleKeepsItsNull(t *testing.T) {
    schema := schemaFromType(lockstepStructType(reflect.TypeFor[*textCodecRecord](), "max=5"), map[string]*Schema{}, map[reflect.Type]string{})
    if false == schema.Properties["value"].Nullable || true == lockstepRequired(schema) {
        t.Fatalf("expected the null kept and the field optional, got %+v", schema.Properties["value"])
    }

    refused := schemaFromType(lockstepStructType(reflect.TypeFor[textCodecRecord](), "max=5"), map[string]*Schema{}, map[reflect.Type]string{})
    if false == lockstepRequired(refused) {
        t.Fatalf("expected a field whose zero value is refused listed as required, got %+v", refused)
    }
}

func TestLockstepMirrorMarksWhatVerifyTypeRefuses(t *testing.T) {
    validatorInstance := validation.NewValidator(validation.ValidatorConfig{})

    fieldTypes := append(
        []reflect.Type{
            reflect.TypeFor[textCodecIdentifier](),
            reflect.TypeFor[*textCodecIdentifier](),
            reflect.TypeFor[textCodecRecord](),
            reflect.TypeFor[*textCodecRecord](),
            reflect.TypeFor[textCodecLevel](),
        },
        lockstepFieldTypes...,
    )

    refusedCount := 0
    for _, tag := range lockstepTags {
        if true == lockstepTagNamesAnUnmodeledRule(tag) {
            continue
        }

        for _, fieldType := range fieldTypes {
            structType := lockstepStructType(fieldType, tag)
            if nil == validatorInstance.VerifyType(structType) || "regex=*" == tag {
                continue
            }
            refusedCount++

            components := map[string]*Schema{}
            property := schemaFromType(structType, components, map[reflect.Type]string{}).Properties["value"]

            /* a bound no value of the integer type passes is named, not modelled, when the type writes text */
            if fieldType == reflect.TypeFor[textCodecLevel]() && true == strings.Contains(property.Description, "`lessThan`") {
                continue
            }

            candidates := candidateValues(fieldType)
            if true == declaresOwnCodec(dereferencedType(fieldType), textMarshalerInterfaceType) {
                /* the wire form is text, so the schema is asked about the text */
                candidates = candidateValues(reflect.TypeFor[string]())
            }

            for _, candidate := range candidates {
                if false == isNullCandidate(candidate) && true == schemaAccepts(property, components, candidate) {
                    t.Errorf("tag %q on %v: VerifyType refuses the type, the spec advertises %#v", tag, fieldType, candidate.Interface())
                }
            }
        }
    }

    if 0 == refusedCount {
        t.Fatalf("expected the rows to hold refused types")
    }
}

func TestLockstepMirrorStillAdvertisesSatisfiableValues(t *testing.T) {
    validatorInstance := validation.NewValidator(validation.ValidatorConfig{})

    rows := []struct {
        tag       string
        fieldType reflect.Type
        value     any
    }{
        {"min=2,max=5", reflect.TypeOf(""), "abc"},
        {"min=0", reflect.TypeOf(""), ""},
        {"notBlank", reflect.TypeOf(""), "abc"},
        {"notBlank,min=2,max=40", reflect.TypeOf(""), "melody"},
        {"email", reflect.TypeOf(""), "user@example.com"},
        {"alpha", reflect.TypeOf(""), "abc"},
        {"alpha", reflect.TypeOf(""), ""},
        {"numeric", reflect.TypeOf(""), "12345"},
        {"alphanumeric", reflect.TypeOf(""), "abc123"},
        {"regex=^a+$", reflect.TypeOf(""), "aaa"},
        {"greaterThan=0", reflect.TypeOf(0), 5},
        {"lessThan=0", reflect.TypeOf(0), -5},
        {"greaterThan=-1", reflect.TypeOf(0), 0},
        {"greaterThan=-1", reflect.TypeOf(uint(0)), uint(0)},
        {"notEmpty", reflect.TypeOf([]string(nil)), []string{"a"}},
        {"notEmpty", reflect.TypeOf(map[string]string(nil)), map[string]string{"a": "b"}},
        {"notEmpty", reflect.TypeOf(""), "a"},
    }

    for _, row := range rows {
        structType := lockstepStructType(row.fieldType, row.tag)
        components := map[string]*Schema{}
        names := map[reflect.Type]string{}
        schema := schemaFromType(structType, components, names)

        property := schema.Properties["value"]
        candidate := reflect.ValueOf(row.value).Convert(row.fieldType)

        if false == schemaAccepts(property, components, candidate) {
            t.Errorf("tag %q on %v: the document must advertise %#v as valid and does not", row.tag, row.fieldType, row.value)
        }

        structValue := reflect.New(structType).Elem()
        structValue.Field(0).Set(candidate)
        if validateErr := validatorInstance.Validate(testValidationRuntime(), structValue.Interface(), validation.ValidateOptions{}); nil != validateErr {
            t.Errorf("tag %q on %v: the row is meant to be satisfiable on both sides, the validator refuses %#v: %v", row.tag, row.fieldType, row.value, validateErr)
        }
    }

    nullRows := []struct {
        tag       string
        fieldType reflect.Type
    }{
        {"max=5", reflect.TypeOf((*string)(nil))},
        {"min=1", reflect.TypeOf((*[]byte)(nil))},
        {"email", reflect.TypeOf((*int)(nil))},
    }

    for _, row := range nullRows {
        structType := lockstepStructType(row.fieldType, row.tag)
        components := map[string]*Schema{}
        names := map[reflect.Type]string{}
        schema := schemaFromType(structType, components, names)

        property := schema.Properties["value"]
        nullCandidate := reflect.Zero(row.fieldType)

        if false == schemaAccepts(property, components, nullCandidate) {
            t.Errorf("tag %q on %v: the nil-skipping constraint leaves null valid and the document must keep advertising it", row.tag, row.fieldType)
        }

        structValue := reflect.New(structType).Elem()
        if validateErr := validatorInstance.Validate(testValidationRuntime(), structValue.Interface(), validation.ValidateOptions{}); nil != validateErr {
            t.Errorf("tag %q on %v: the validator is meant to skip the nil pointer and does not: %v", row.tag, row.fieldType, validateErr)
        }
    }
}

func TestLockstepNumericBoundAgreesWithValidator(t *testing.T) {
    validatorInstance := validation.NewValidator(validation.ValidatorConfig{})

    bounds := []string{"5", "0", "007", "+5", "120", "9223372036854775807", "5abc", "1e3", "-0.5", "abc", "", "-5", "-1", "99999999999999999999"}
    stringType := reflect.TypeOf("")

    for _, bound := range bounds {
        for _, constraint := range []string{"min", "max"} {
            tag := constraint + "=" + bound
            structType := lockstepStructType(stringType, tag)
            components := map[string]*Schema{}
            names := map[reflect.Type]string{}
            schema := schemaFromType(structType, components, names)
            property := schema.Properties["value"]

            for _, candidate := range candidateValues(stringType) {
                mirrorAccepts := schemaAccepts(property, components, candidate)

                structValue := reflect.New(structType).Elem()
                structValue.Field(0).Set(candidate)
                validatorAccepts := nil == validatorInstance.Validate(testValidationRuntime(), structValue.Interface(), validation.ValidateOptions{})

                if mirrorAccepts != validatorAccepts {
                    t.Errorf(
                        "tag %q: the document and the validator disagree on %q — document %v, validator %v",
                        tag, candidate.String(), mirrorAccepts, validatorAccepts,
                    )
                }
            }
        }
    }
}

func TestParsedTagRules_AnswersOneParsePerTag(t *testing.T) {
    tag := "notBlank,min=2,regex=^[a-z]+$"

    first := parsedTagRules(tag)
    second := parsedTagRules(tag)

    if 3 != len(first) || "notBlank" != first[0].name || "2" != first[1].parameters["value"] || "^[a-z]+$" != first[2].parameters["value"] {
        t.Fatalf("expected the three rules as splitRule reads them, got %+v", first)
    }

    if reflect.ValueOf(first[1].parameters).Pointer() != reflect.ValueOf(second[1].parameters).Pointer() {
        t.Fatalf("expected the second reading to answer the memoized parse, got a fresh one")
    }

    allocations := testing.AllocsPerRun(20, func() {
        if 3 != len(parsedTagRules(tag)) {
            t.Fatalf("expected the memoized rules")
        }
    })

    if 0 != allocations {
        t.Fatalf("expected a memoized reading to allocate nothing, got %v allocations", allocations)
    }
}

func TestApplyValidation_AnswersTheSameFacetsOnTheMemoizedParse(t *testing.T) {
    for _, tag := range []string{"notBlank,min=2", "email", "min=1", "greaterThan=0", "min=1,max=5", "min=2,max=8", "regex=^x$", "min", "min(5)", "notEmpty(foo)", "regex=", "min=-1", "-", ""} {
        firstSchema := &Schema{Type: "string"}
        firstRejects := applyValidation(firstSchema, tag, nil)

        secondSchema := &Schema{Type: "string"}
        secondRejects := applyValidation(secondSchema, tag, nil)

        if firstRejects != secondRejects || false == reflect.DeepEqual(firstSchema, secondSchema) {
            t.Fatalf("expected the same facets for %q on both readings, got %+v / %+v", tag, firstSchema, secondSchema)
        }
    }
}

func TestBuildSchema_AnUnknownRuleNameIsNamedInTheDescription(t *testing.T) {
    schema := schemaFromType(lockstepStructType(reflect.TypeOf(""), "notBlank,nosuchrule"), map[string]*Schema{}, map[reflect.Type]string{})

    property := schema.Properties["value"]
    if nil == property || false == strings.Contains(property.Description, "`nosuchrule`") {
        t.Fatalf("expected the unknown rule named in the description, got %+v", property)
    }
}

func TestBuildSchema_AKnownRuleLeavesTheDescriptionUntouched(t *testing.T) {
    schema := schemaFromType(lockstepStructType(reflect.TypeOf(""), "notBlank,min=2,max=40"), map[string]*Schema{}, map[reflect.Type]string{})

    property := schema.Properties["value"]
    if nil == property || "" != property.Description {
        t.Fatalf("expected no description for known rules, got %+v", property)
    }
}

type textCodecIdentifier [16]byte

func (instance textCodecIdentifier) MarshalText() ([]byte, error) {
    return []byte("00000000-0000-0000-0000-000000000000"), nil
}

type jsonCodecPayload []byte

func (instance jsonCodecPayload) MarshalJSON() ([]byte, error) {
    return []byte("{}"), nil
}

type jsonCodecAmount struct {
    cents int64
}

func (instance jsonCodecAmount) MarshalJSON() ([]byte, error) {
    return []byte(`"0.00"`), nil
}

type codecFieldHolder struct {
    Identifier textCodecIdentifier `json:"identifier"`
    Payload    jsonCodecPayload    `json:"payload"`
    Amount     jsonCodecAmount     `json:"amount"`
}

func TestBuildSchema_ATypeWithItsOwnCodecIsDescribedByTheCodecNotItsKind(t *testing.T) {
    components := map[string]*Schema{}
    names := map[reflect.Type]string{}

    identifierSchema := schemaFromType(reflect.TypeOf(textCodecIdentifier{}), components, names)
    if "string" != identifierSchema.Type || nil != identifierSchema.Items {
        t.Fatalf("expected a text codec published as a string, got %+v", identifierSchema)
    }

    for label, targetType := range map[string]reflect.Type{
        "payload": reflect.TypeOf(jsonCodecPayload{}),
        "amount":  reflect.TypeOf(jsonCodecAmount{}),
    } {
        schema := schemaFromType(targetType, components, names)
        if "" != schema.Type || "" != schema.Format || "" != schema.Reference || nil != schema.Properties {
            t.Fatalf("%s: expected a json codec published as an unconstrained schema, got %+v", label, schema)
        }
    }

    holderSchema := schemaFromType(reflect.TypeOf(codecFieldHolder{}), components, names)
    holder := components[strings.TrimPrefix(holderSchema.Reference, "#/components/schemas/")]
    if nil == holder {
        t.Fatalf("expected the holder in components, got %+v", holderSchema)
    }

    if identifier := holder.Properties["identifier"]; nil == identifier || "string" != identifier.Type {
        t.Fatalf("expected the identifier field published as a string, got %+v", identifier)
    }

    if payload := holder.Properties["payload"]; nil == payload || "" != payload.Type {
        t.Fatalf("expected the payload field published unconstrained, got %+v", payload)
    }
}

func TestApplyValidation_ARegexOnlyRe2ReadsIsNamedNotEmitted(t *testing.T) {
    for _, pattern := range []string{`(?i)^a$`, `^a\z`, `^[[:alpha:]]+$`, `^(?P<name>a)$`, `^\pL+$`, `^\x{41}$`, `\Aa`, `^a\sb$`, `^\S+$`, `^[^]a]$`, `^[]a]$`, `^[\s,]$`} {
        schema := &Schema{Type: "string"}
        applyValidation(schema, "regex(pattern="+pattern+")", nil)

        if "" != schema.Pattern || false == strings.Contains(schema.Description, "`regex`") {
            t.Fatalf("%s: expected no pattern and the rule named, got %q %q", pattern, schema.Pattern, schema.Description)
        }
    }

    for _, pattern := range []string{`^[a-z]+$`, `^(?:ab)+\d{2}\.\x41$`, `^\w\b$`, `^[a[]$`, `^[a\]]$`, `^[^a\]]$`, `^[(?]a$`} {
        schema := &Schema{Type: "string"}
        applyValidation(schema, "regex(pattern="+pattern+")", nil)

        if pattern != schema.Pattern || "" != schema.Description {
            t.Fatalf("%s: expected the pattern emitted, got %q %q", pattern, schema.Pattern, schema.Description)
        }
    }
}

func TestApplyValidation_ARuleTheMirrorDoesNotModelIsNamedOnAReference(t *testing.T) {
    components := map[string]*Schema{"Address": {Type: "object"}}
    schema := &Schema{Reference: "#/components/schemas/Address"}

    applyValidation(schema, "customConstraint", components)

    if false == strings.Contains(schema.Description, "`customConstraint`") || 1 != len(schema.AllOf) || "#/components/schemas/Address" != schema.AllOf[0].Reference || "" != schema.Reference {
        t.Fatalf("expected the rule named beside the reference wrapped in allOf, got %+v", schema)
    }
}

var quotedLockstepFieldTypes = []reflect.Type{
    reflect.TypeOf(false),
    reflect.TypeOf((*bool)(nil)),
    reflect.TypeOf(0),
    reflect.TypeOf((*int)(nil)),
    reflect.TypeOf(uint(0)),
    reflect.TypeOf((*uint)(nil)),
    reflect.TypeOf(float64(0)),
    reflect.TypeOf((*float64)(nil)),
}

var quotedLockstepTags = []string{"", "greaterThan=0", "greaterThan=-1", "greaterThan=5", "lessThan=0", "lessThan=1", "lessThan=-5", "greaterThan=0,lessThan=1", "min=1"}

var quotedLockstepTexts = []string{"null", "true", "false", "0", "1", "-1", "0.5", "5", "abc"}

func quotedTextAccepted(validatorInstance *validation.Validator, structType reflect.Type, text string) bool {
    encoded, _ := json.Marshal(map[string]string{"value": text})
    decoded := reflect.New(structType)
    if decodeErr := json.Unmarshal(encoded, decoded.Interface()); nil != decodeErr {
        return false
    }

    return nil == validatorInstance.Validate(testValidationRuntime(), decoded.Elem().Interface(), validation.ValidateOptions{})
}

func TestLockstepQuotedScalarAdvertisesTheNullTokenAndTheEmptyValueSpaceAsTheValidatorReadsThem(t *testing.T) {
    validatorInstance := validation.NewValidator(validation.ValidatorConfig{})

    for _, tag := range quotedLockstepTags {
        for _, fieldType := range quotedLockstepFieldTypes {
            structTag := `json:"value,string"`
            if "" != tag {
                structTag = structTag + ` validate:"` + tag + `"`
            }
            structType := reflect.StructOf([]reflect.StructField{{Name: "Value", Type: fieldType, Tag: reflect.StructTag(structTag)}})

            components := map[string]*Schema{}
            schema := schemaFromType(structType, components, map[reflect.Type]string{})
            property := schema.Properties["value"]
            if nil == property {
                t.Fatalf("tag %q on %v: no property for the field", tag, fieldType)
            }

            advertisesNull := schemaAccepts(property, components, reflect.ValueOf("null"))
            if acceptsNull := quotedTextAccepted(validatorInstance, structType, "null"); advertisesNull != acceptsNull {
                t.Errorf("tag %q on %v: the spec advertises the null token %v, the validator accepts it %v", tag, fieldType, advertisesNull, acceptsNull)
            }

            anyAccepted := false
            anyAdvertised := false
            for _, text := range quotedLockstepTexts {
                accepted := quotedTextAccepted(validatorInstance, structType, text)
                advertised := schemaAccepts(property, components, reflect.ValueOf(text))
                anyAccepted = anyAccepted || accepted
                anyAdvertised = anyAdvertised || advertised

                floatKind := reflect.Float64 == fieldType.Kind() || (reflect.Ptr == fieldType.Kind() && reflect.Float64 == fieldType.Elem().Kind())
                if true == accepted && false == advertised {
                    t.Errorf("tag %q on %v: the validator accepts %q, the spec does not advertise it", tag, fieldType, text)
                }

                /* ParseFloat reads more than a pattern could carry, so a float's text is left to the decoder */
                encoded, _ := json.Marshal(map[string]string{"value": text})
                if true == advertised && false == floatKind && nil != json.Unmarshal(encoded, reflect.New(structType).Interface()) {
                    t.Errorf("tag %q on %v: the spec advertises %q, the decoder refuses it", tag, fieldType, text)
                }
            }

            if true == quotedWindowIsEmpty(tag, fieldType) && true == anyAdvertised && false == (advertisesNull && "null" == onlyAdvertised(property, components)) {
                t.Errorf("tag %q on %v: the window holds no value, the spec advertises some (anyAccepted %v)", tag, fieldType, anyAccepted)
            }
        }
    }
}

/* quotedWindowIsEmpty names the windows no integer of the kind falls in: none between 0 and 1 exclusive, no unsigned below a ceiling at or under zero */
func quotedWindowIsEmpty(tag string, fieldType reflect.Type) bool {
    kind := fieldType.Kind()
    if reflect.Ptr == kind {
        kind = fieldType.Elem().Kind()
    }

    switch kind {
    case reflect.Int:
        return "greaterThan=0,lessThan=1" == tag
    case reflect.Uint:
        return "greaterThan=0,lessThan=1" == tag || "lessThan=0" == tag || "lessThan=-5" == tag
    }

    return false
}

func onlyAdvertised(property *Schema, components map[string]*Schema) string {
    advertised := ""
    for _, text := range quotedLockstepTexts {
        if true == schemaAccepts(property, components, reflect.ValueOf(text)) {
            if "" != advertised {
                return ""
            }
            advertised = text
        }
    }

    return advertised
}

func TestBuildSchema_AJsonNumberIsANumberWhereverItStands(t *testing.T) {
    type payload struct {
        Plain   json.Number   `json:"plain"`
        Ruled   json.Number   `json:"ruled" validate:"notBlank,min(value=2),numeric"`
        Pointer *json.Number  `json:"pointer"`
        List    []json.Number `json:"list"`
        Quoted  json.Number   `json:"quoted,string"`
        Nothing json.Number   `json:"nothing" validate:"min(value=5),max(value=2)"`
    }

    components := map[string]*Schema{}
    schema := schemaFromType(reflect.TypeOf(payload{}), components, map[reflect.Type]string{})
    if "" != schema.Reference {
        for _, component := range components {
            schema = component
        }
    }

    for _, name := range []string{"plain", "ruled", "pointer"} {
        property := schema.Properties[name]
        if "number" != property.Type || "" != property.Pattern || nil != property.MinLength || ("pointer" == name) != property.Nullable {
            t.Errorf("%s: expected a number with no text facet, got %+v", name, property)
        }
    }

    if quoted := schema.Properties["quoted"]; "string" != quoted.Type {
        t.Errorf("expected the string option to keep the number quoted, got %+v", quoted)
    }

    if nothing := schema.Properties["nothing"]; "number" != nothing.Type || false == scalarSchemaRejectsAll(nothing) {
        t.Errorf("expected rules no value passes to stay contradictory, got %+v", nothing)
    }

    if "number" != schema.Properties["list"].Items.Type {
        t.Errorf("expected number items, got %+v", schema.Properties["list"].Items)
    }

    if false == slices.Contains(schema.Required, "ruled") || true == slices.Contains(schema.Required, "plain") {
        t.Errorf("expected only the ruled field required, got %v", schema.Required)
    }
}

type absentStructAddress struct {
    City string `json:"city" validate:"notBlank"`
}

type absentStructNote struct {
    Text string `json:"text"`
}

type absentStructOrder struct {
    Billing  absentStructAddress    `json:"billing"`
    Pair     [2]absentStructAddress `json:"pair"`
    Pointer  *absentStructAddress   `json:"pointer"`
    Slice    []absentStructAddress  `json:"slice"`
    Note     absentStructNote       `json:"note"`
    Wrapping struct {
        Inner absentStructAddress `json:"inner"`
    } `json:"wrapping"`
}

func TestSchema_AStructTheValidatorRefusesWhenAbsentIsRequired(t *testing.T) {
    components := map[string]*Schema{}
    schemaFromType(reflect.TypeOf(absentStructOrder{}), components, map[reflect.Type]string{})

    validatorInstance := validation.NewValidator(validation.ValidatorConfig{})
    required := map[string]bool{}
    for name, component := range components {
        if true == strings.Contains(name, "Order") {
            for _, property := range component.Required {
                required[property] = true
            }
        }
    }

    refused := map[string]bool{}
    for _, entry := range validatorInstance.Validate(testValidationRuntime(), absentStructOrder{}, validation.ValidateOptions{}).(validation.ValidationErrors) {
        refused[strings.FieldsFunc(entry.Field(), func(character rune) bool { return '.' == character || '[' == character })[0]] = true
    }

    if false == reflect.DeepEqual(refused, required) || 3 != len(required) {
        t.Fatalf("expected the required properties to be the refused absences %v, got %v", refused, required)
    }
}

type recursiveRequiredOuter struct {
    Inner recursiveRequiredInner       `json:"inner"`
    Pair  [2][1]recursiveRequiredInner `json:"pair"`
    Many  []recursiveRequiredInner     `json:"many"`
}

type recursiveRequiredInner struct {
    Back []recursiveRequiredOuter `json:"back"`
    City string                   `json:"city" validate:"notBlank"`
}

func TestSchema_ARequiredStructOfARecursiveTypeDoesNotDependOnTheTypeBuiltFirst(t *testing.T) {
    for _, root := range []reflect.Type{reflect.TypeOf(recursiveRequiredOuter{}), reflect.TypeOf(recursiveRequiredInner{})} {
        components := map[string]*Schema{}
        names := map[reflect.Type]string{}
        schemaFromType(root, components, names)

        outer := components[names[reflect.TypeOf(recursiveRequiredOuter{})]]
        inner := components[names[reflect.TypeOf(recursiveRequiredInner{})]]
        if false == slices.Equal([]string{"inner", "pair"}, slices.Sorted(slices.Values(outer.Required))) || false == slices.Equal([]string{"city"}, inner.Required) {
            t.Fatalf("from %s: expected inner, pair and city required, got %v and %v", root, outer.Required, inner.Required)
        }
    }
}

type wireFormTextLevel uint8

func (instance wireFormTextLevel) MarshalText() ([]byte, error) { return []byte("level"), nil }

type wireFormJsonLevel uint8

func (instance *wireFormJsonLevel) MarshalJSON() ([]byte, error) { return []byte("true"), nil }

type wireFormPlainLevel uint8

type WireFormRefusedNameEmbed struct {
    Promoted string `json:"promoted"`
}

type wireFormPayload struct {
    WireFormRefusedNameEmbed `json:"it's"`
    Texts                    []wireFormTextLevel  `json:"texts"`
    Jsons                    []wireFormJsonLevel  `json:"jsons"`
    Plains                   []wireFormPlainLevel `json:"plains"`
    Bytes                    []byte               `json:"bytes"`
    Quoted                   string               `json:"it\\s"`
    Dash                     string               `json:"-,"`
}

func TestSchemaFromType_NamesAndShapesAFieldAsEncodingJsonWritesIt(t *testing.T) {
    encoded, encodeErr := json.Marshal(wireFormPayload{
        Texts: []wireFormTextLevel{1}, Jsons: []wireFormJsonLevel{1}, Plains: []wireFormPlainLevel{1}, Bytes: []byte{1},
    })
    if nil != encodeErr {
        t.Fatalf("unexpected error: %v", encodeErr)
    }

    written := map[string]any{}
    if decodeErr := json.Unmarshal(encoded, &written); nil != decodeErr {
        t.Fatalf("unexpected error: %v", decodeErr)
    }

    components := map[string]*Schema{}
    schemaFromType(TypeOf[wireFormPayload](), components, map[reflect.Type]string{})

    var properties map[string]*Schema
    for _, component := range components {
        if _, exists := component.Properties["texts"]; true == exists {
            properties = component.Properties
        }
    }

    if len(written) != len(properties) {
        t.Fatalf("expected the properties of %s, got %v", encoded, slices.Sorted(maps.Keys(properties)))
    }

    for name, value := range written {
        property, exists := properties[name]
        if false == exists {
            t.Fatalf("expected the property %q encoding/json writes, got %v", name, slices.Sorted(maps.Keys(properties)))
        }

        expectedType := "string"
        if _, isList := value.([]any); true == isList {
            expectedType = "array"
        }

        if expectedType != property.Type {
            t.Fatalf("expected %q described as %s, got %q", name, expectedType, property.Type)
        }
    }
}

type refusedTagNamePayload struct {
    Quote string `json:"it's" validate:"notBlank"`
}

/* where encoding/json refuses the first tag, as it does before go 1.27, the tagged twin wins the name and the first field is neither written nor read */
type refusedTagNameTwinPayload struct {
    Text  string `json:"it's" validate:"notBlank"`
    Other string `json:"Text"`
}

func TestValidator_NamesAFieldAsTheDocumentDoes(t *testing.T) {
    validatorInstance := validation.NewValidator(validation.ValidatorConfig{})

    for _, payload := range []any{refusedTagNamePayload{}, refusedTagNameTwinPayload{}} {
        encoded, encodeErr := json.Marshal(payload)
        if nil != encodeErr {
            t.Fatalf("unexpected error: %v", encodeErr)
        }

        written := map[string]any{}
        if decodeErr := json.Unmarshal(encoded, &written); nil != decodeErr {
            t.Fatalf("unexpected error: %v", decodeErr)
        }

        validationErr := validatorInstance.Validate(testValidationRuntime(), payload, validation.ValidateOptions{})
        isRefusedByTheDocument := false

        for name := range written {
            property, exists := describedProperties(t, reflect.TypeOf(payload))[name]
            if false == exists {
                t.Fatalf("expected the property %q encoding/json writes for %T", name, payload)
            }

            if nil == property.MinLength && "" == property.Pattern {
                continue
            }

            isRefusedByTheDocument = true
            if nil == validationErr || false == strings.HasPrefix(validationErr.Error(), name+":") {
                t.Fatalf("expected %T refused under %q, got %v", payload, name, validationErr)
            }
        }

        if false == isRefusedByTheDocument && nil != validationErr {
            t.Fatalf("expected %T accepted as the document says, got %v", payload, validationErr)
        }
    }
}

func describedProperties(t *testing.T, targetType reflect.Type) map[string]*Schema {
    t.Helper()

    components := map[string]*Schema{}
    schemaFromType(targetType, components, map[reflect.Type]string{})
    if 1 != len(components) {
        t.Fatalf("expected one component, got %d", len(components))
    }

    for _, component := range components {
        return component.Properties
    }

    return nil
}

func TestBoundsPastTheExactFloatRange_ArePublishedOnTheSideTheValidatorAccepts(t *testing.T) {
    if 64 != strconv.IntSize {
        t.Skip("an int holds no such bound on this platform")
    }

    published := func(number *float64) *big.Int {
        encoded, encodeErr := json.Marshal(number)
        if nil != encodeErr {
            t.Fatal(encodeErr)
        }
        exact, isInteger := new(big.Int).SetString(string(encoded), 10)
        if false == isInteger {
            t.Fatalf("expected an integer bound, got %s", encoded)
        }

        return exact
    }

    bounds := []int64{0, 5, -5, math.MaxInt64, math.MinInt64}
    for shift := 53; 63 > shift; shift++ {
        for offset := int64(-70); 70 > offset; offset++ {
            bounds = append(bounds, int64(1)<<shift+offset, -(int64(1) << shift)-offset)
        }
    }

    for _, bound := range bounds {
        text := strconv.FormatInt(bound, 10)

        floored := &Schema{Type: "integer"}
        applyValidation(floored, "greaterThan="+text, nil)
        if side := published(floored.Minimum).Cmp(big.NewInt(bound)); 0 > side || (0 == side) != *floored.ExclusiveMinimum {
            t.Fatalf("greaterThan=%d: got %s, exclusive %v", bound, published(floored.Minimum), *floored.ExclusiveMinimum)
        }

        capped := &Schema{Type: "integer"}
        applyValidation(capped, "lessThan="+text, nil)
        if side := published(capped.Maximum).Cmp(big.NewInt(bound)); 0 < side || (0 == side) != *capped.ExclusiveMaximum {
            t.Fatalf("lessThan=%d: got %s, exclusive %v", bound, published(capped.Maximum), *capped.ExclusiveMaximum)
        }
    }

    window := &Schema{Type: "integer"}
    applyValidation(window, "greaterThan=9007199254740993,lessThan=9007199254740995", nil)
    if true == scalarSchemaRejectsAll(window) || 9007199254740994 != *window.Minimum || 9007199254740994 != *window.Maximum || true == *window.ExclusiveMinimum || true == *window.ExclusiveMaximum {
        t.Fatalf("expected the one value between the bounds admitted, got %+v", window)
    }

    for _, tag := range []string{"greaterThan=9007199254740993,greaterThan=9007199254740994", "greaterThan=9007199254740994,greaterThan=9007199254740993"} {
        raised := &Schema{Type: "integer"}
        applyValidation(raised, tag, nil)
        if 9007199254740994 != *raised.Minimum || false == *raised.ExclusiveMinimum {
            t.Fatalf("%s: expected the exclusive bound kept, got %+v", tag, raised)
        }
    }

    for _, tag := range []string{"greaterThan=9007199254740993,lessThan=9007199254740993", "greaterThan=9007199254740993,lessThan=9007199254740994", "greaterThan=9007199254740992,lessThan=9007199254740993"} {
        empty := &Schema{Type: "integer"}
        applyValidation(empty, tag, nil)
        if false == scalarSchemaRejectsAll(empty) {
            t.Fatalf("%s: expected an empty window read as one, got %+v", tag, empty)
        }
    }
}
