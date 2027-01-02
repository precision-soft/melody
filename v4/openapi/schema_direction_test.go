package openapi

import (
    "encoding/json"
    "maps"
    "reflect"
    "regexp"
    "slices"
    "strings"
    "testing"

    "github.com/precision-soft/melody/v4/exception"
    httpcontract "github.com/precision-soft/melody/v4/http/contract"
    "github.com/precision-soft/melody/v4/internal/openapiseam"
    "github.com/precision-soft/melody/v4/validation"
)

type writesJsonLevel int

func (instance writesJsonLevel) MarshalJSON() ([]byte, error) { return []byte(`{"j":1}`), nil }

type writesTextLevel int

func (instance writesTextLevel) MarshalText() ([]byte, error) { return []byte("txt"), nil }

type addressWritesTextLevel int

func (instance *addressWritesTextLevel) MarshalText() ([]byte, error) { return []byte("txt"), nil }

func (instance *addressWritesTextLevel) UnmarshalText(text []byte) error { return nil }

type readsJsonLevel int

func (instance *readsJsonLevel) UnmarshalJSON(text []byte) error { return nil }

type readsTextLevel int

func (instance *readsTextLevel) UnmarshalText(text []byte) error { return nil }

type readsBothLevel int

func (instance *readsBothLevel) UnmarshalJSON(text []byte) error { return nil }

func (instance *readsBothLevel) UnmarshalText(text []byte) error { return nil }

type jsonLevel int

func (instance jsonLevel) MarshalJSON() ([]byte, error) { return []byte(`{"j":1}`), nil }

func (instance *jsonLevel) UnmarshalJSON(text []byte) error { return nil }

type textLevel int

func (instance textLevel) MarshalText() ([]byte, error) { return []byte("txt"), nil }

func (instance *textLevel) UnmarshalText(text []byte) error { return nil }

type writesTextSlots uint8

func (instance writesTextSlots) MarshalText() ([]byte, error) { return []byte("txt"), nil }

type readsTextSlots uint8

func (instance *readsTextSlots) UnmarshalText(text []byte) error { return nil }

type readsTextFlag bool

func (instance *readsTextFlag) UnmarshalText(text []byte) error { return nil }

type writesJsonName string

func (instance writesJsonName) MarshalJSON() ([]byte, error) { return []byte(`{"j":1}`), nil }

type writesTextName string

func (instance writesTextName) MarshalText() ([]byte, error) { return []byte("txt"), nil }

type readsTextName string

func (instance *readsTextName) UnmarshalText(text []byte) error {
    *instance = readsTextName(text)

    return nil
}

type readsJsonName string

func (instance *readsJsonName) UnmarshalJSON(text []byte) error { return nil }

type plainRecord struct {
    Name string `json:"name"`
}

func stringOptionFieldType(fieldType reflect.Type, validateTag string) reflect.Type {
    tag := `json:"v,string"`
    if "" != validateTag {
        tag = tag + ` validate:"` + validateTag + `"`
    }

    return reflect.StructOf([]reflect.StructField{{Name: "V", Type: fieldType, Tag: reflect.StructTag(tag)}})
}

func fieldFormOf(fieldType reflect.Type, validateTag string, direction schemaDirection) (*Schema, *Schema) {
    holder := newSchemaBuilder(map[schemaKey]string{}, nil).inDirection(direction).rootSchema(stringOptionFieldType(fieldType, validateTag))

    return holder.Properties["v"], holder
}

/* admits reads the facets the option's schemas carry against a json value */
func admits(t *testing.T, schema *Schema, body string) bool {
    t.Helper()

    var value any
    if decodeErr := json.Unmarshal([]byte(body), &value); nil != decodeErr {
        t.Fatalf("decode %s: %v", body, decodeErr)
    }

    if nil == value {
        return true == schema.Nullable || "" == schema.Type
    }

    if "" == schema.Type {
        return "" == schema.Reference && nil == schema.Not
    }

    text, isText := value.(string)
    if "string" != schema.Type || false == isText {
        return "string" != schema.Type && false == isText
    }

    if nil != schema.MaxLength && len(text) > *schema.MaxLength {
        return false
    }

    if nil != schema.Enum && false == slices.Contains(*schema.Enum, any(text)) {
        return false
    }

    return "" == schema.Pattern || true == regexp.MustCompile(schema.Pattern).MatchString(text)
}

/* underStringOptionReading describes the types as a build whose encoding/json reads the option beside a reader, or leaves it unread, would */
func underStringOptionReading(t *testing.T, unread bool) {
    t.Helper()

    built := stringOptionUnreadBesideReader
    stringOptionUnreadBesideReader = unread
    t.Cleanup(func() { stringOptionUnreadBesideReader = built })
}

func TestSchemaDirection_ATypeWithItsOwnReaderIsDescribedAsTheBuildReadsIt(t *testing.T) {
    if false == stringOptionUnreadBesideReader {
        t.Skip("the encoding/json of this build reads the option beside a reader, which the per-codec tables cover")
    }

    for name, row := range map[string]struct {
        fieldType reflect.Type
        expected  *Schema
        accepted  []string
        refused   []string
    }{
        "text reader":            {reflect.TypeFor[readsTextLevel](), &Schema{Type: "string"}, []string{`"5"`, `"x"`}, []string{`5`, `{}`}},
        "pointer to text reader": {reflect.TypeFor[*readsTextLevel](), &Schema{Type: "string", Nullable: true}, []string{`"5"`, `null`}, []string{`5`}},
        "text reader of a string": {reflect.TypeFor[readsTextName](), &Schema{Type: "string"}, []string{`"x"`}, []string{`5`}},
        "json reader":            {reflect.TypeFor[readsJsonLevel](), &Schema{}, []string{`5`, `"x"`, `{}`}, nil},
    } {
        request, _ := fieldFormOf(row.fieldType, "", directionRequest)
        if false == reflect.DeepEqual(row.expected, request) {
            t.Errorf("%s: expected %+v, got %+v", name, row.expected, request)
        }

        for body, expected := range decodedBodies(row.accepted, row.refused) {
            decoded := nil == json.Unmarshal([]byte(`{"v":`+body+`}`), reflect.New(stringOptionFieldType(row.fieldType, "")).Interface())
            if expected != decoded || expected != admits(t, request, body) {
                t.Errorf("%s: %s: expected %v, decoded=%v admitted=%v", name, body, expected, decoded, admits(t, request, body))
            }
        }
    }
}

func decodedBodies(accepted []string, refused []string) map[string]bool {
    bodies := make(map[string]bool, len(accepted)+len(refused))
    for _, body := range accepted {
        bodies[body] = true
    }
    for _, body := range refused {
        bodies[body] = false
    }

    return bodies
}

func TestSchemaDirection_EachFormDescribesWhatTheCodecsWriteAndRead(t *testing.T) {
    builtUnread := stringOptionUnreadBesideReader
    underStringOptionReading(t, false)

    integerText := &Schema{Type: "string", Pattern: "^(-?[0-9]+|null)$"}
    anyText := &Schema{Type: "string"}
    textInsideText := &Schema{Type: "string", Pattern: `^".*"$`, Description: "a JSON string inside a string"}
    anyValue := &Schema{}

    for name, row := range map[string]struct {
        fieldType reflect.Type
        response  *Schema
        request   *Schema
        accepted  []string
        refused   []string
        /* wider lists the bodies the server refuses and the schema admits, the double-encoded string having no faithful schema */
        wider []string
        /* narrower lists the bodies the server reads as an absent field and the schema leaves out */
        narrower []string
    }{
        "int":                      {reflect.TypeFor[int](), integerText, integerText, []string{`"5"`, `"-5"`, `"null"`}, []string{`5`, `"x"`, `{}`}, nil, nil},
        "int writing json":         {reflect.TypeFor[writesJsonLevel](), anyValue, integerText, []string{`"5"`}, []string{`{"j":1}`, `5`, `"x"`}, nil, nil},
        "int writing text":         {reflect.TypeFor[writesTextLevel](), anyText, integerText, []string{`"5"`}, []string{`"txt"`, `5`}, nil, nil},
        "int reading json":         {reflect.TypeFor[readsJsonLevel](), integerText, anyText, []string{`"5"`, `"x"`}, []string{`5`, `{}`}, nil, nil},
        "int reading text":         {reflect.TypeFor[readsTextLevel](), integerText, textInsideText, []string{`"\"x\""`}, []string{`"5"`, `5`}, nil, []string{`"null"`}},
        "int reading json first":   {reflect.TypeFor[readsBothLevel](), integerText, anyText, []string{`"5"`, `"x"`}, []string{`5`}, nil, nil},
        "int with both json":       {reflect.TypeFor[jsonLevel](), anyValue, anyText, []string{`"5"`, `"x"`}, []string{`5`, `{"j":1}`}, nil, nil},
        "int with both text":       {reflect.TypeFor[textLevel](), anyText, textInsideText, []string{`"\"x\""`}, []string{`"txt"`, `"5"`}, nil, nil},
        "bool reading text":        {reflect.TypeFor[readsTextFlag](), &Schema{Type: "string", Enum: &[]any{"true", "false", "null"}}, textInsideText, []string{`"\"x\""`}, []string{`"true"`, `true`}, nil, nil},
        "pointer writing text":     {reflect.TypeFor[*writesTextLevel](), &Schema{Type: "string", Nullable: true}, &Schema{Type: "string", Nullable: true, Pattern: "^(-?[0-9]+|null)$"}, []string{`"5"`, `null`, `"null"`}, []string{`"txt"`}, nil, nil},
        "pointer reading text":     {reflect.TypeFor[*readsTextLevel](), &Schema{Type: "string", Nullable: true, Pattern: "^(-?[0-9]+|null)$"}, &Schema{Type: "string", Nullable: true, Pattern: `^".*"$`, Description: "a JSON string inside a string"}, []string{`"\"x\""`, `null`}, []string{`"5"`}, nil, []string{`"null"`}},
        "string":                   {reflect.TypeFor[string](), anyText, anyText, []string{`"\"x\""`}, []string{`5`}, []string{`"x"`}, nil},
        "string writing text":      {reflect.TypeFor[writesTextName](), anyText, anyText, []string{`"\"x\""`}, []string{`5`}, []string{`"txt"`}, nil},
        "string writing json":      {reflect.TypeFor[writesJsonName](), anyValue, anyText, []string{`"\"x\""`}, []string{`5`, `{"j":1}`}, []string{`"x"`}, nil},
        "string reading text":      {reflect.TypeFor[readsTextName](), anyText, textInsideText, []string{`"\"x\""`}, []string{`"x"`, `5`}, nil, nil},
        "string reading json":      {reflect.TypeFor[readsJsonName](), anyText, anyText, []string{`"x"`}, []string{`5`}, nil, nil},
        "slice, the option unread": {reflect.TypeFor[[]string](), &Schema{Type: "array", Items: anyText}, &Schema{Type: "array", Items: anyText}, []string{`["x"]`}, nil, nil, nil},
    } {
        t.Run(name, func(t *testing.T) {
            response, _ := fieldFormOf(row.fieldType, "", directionResponse)
            if false == reflect.DeepEqual(row.response, response) {
                t.Errorf("expected the response %+v, got %+v", row.response, response)
            }

            request, _ := fieldFormOf(row.fieldType, "", directionRequest)
            if false == reflect.DeepEqual(row.request, request) {
                t.Errorf("expected the request %+v, got %+v", row.request, request)
            }

            structType := stringOptionFieldType(row.fieldType, "")

            encoded, encodeErr := json.Marshal(reflect.New(structType).Elem().Interface())
            if nil != encodeErr {
                t.Fatalf("encode: %v", encodeErr)
            }
            var written struct {
                V json.RawMessage `json:"v"`
            }
            _ = json.Unmarshal(encoded, &written)
            if "null" != string(written.V) && false == admits(t, response, string(written.V)) {
                t.Errorf("expected the response form to admit what is written, %s, got %+v", encoded, response)
            }

            /* the bodies below are what a build that reads the option beside a reader decodes */
            if option, _ := jsonStringOptionOf(structType.Field(0)); true == builtUnread && codecNone != option.reads {
                return
            }

            decodes := func(body string) bool {
                return nil == json.Unmarshal([]byte(`{"v":`+body+`}`), reflect.New(structType).Interface())
            }
            for _, body := range row.accepted {
                if false == decodes(body) || false == admits(t, request, body) {
                    t.Errorf("%s: decoded=%v admitted=%v, expected both", body, decodes(body), admits(t, request, body))
                }
            }
            for _, body := range row.refused {
                if true == decodes(body) || true == admits(t, request, body) {
                    t.Errorf("%s: decoded=%v admitted=%v, expected neither", body, decodes(body), admits(t, request, body))
                }
            }
            for _, body := range row.narrower {
                if false == decodes(body) || true == admits(t, request, body) {
                    t.Errorf("%s: decoded=%v admitted=%v, expected the schema narrower", body, decodes(body), admits(t, request, body))
                }
            }
            for _, body := range row.wider {
                if true == decodes(body) || false == admits(t, request, body) {
                    t.Errorf("%s: decoded=%v admitted=%v, expected the schema wider", body, decodes(body), admits(t, request, body))
                }
            }
        })
    }
}

func TestSchemaDirection_ValidateJudgesTheDecodedValueInBothForms(t *testing.T) {
    underStringOptionReading(t, false)

    empty := func(schema *Schema) bool {
        return nil != schema.MinLength && nil != schema.MaxLength && *schema.MinLength > *schema.MaxLength
    }

    for name, row := range map[string]struct {
        fieldType        reflect.Type
        tag              string
        requestPattern   string
        requestEmpty     bool
        requestNamesRule string
        required         bool
        nullable         bool
    }{
        "a bound quoted without a reader":                {reflect.TypeFor[writesTextLevel](), "greaterThan=0", "^-?[0-9]+$", false, "", true, false},
        "a bound under a text reader":                    {reflect.TypeFor[readsTextLevel](), "greaterThan=0", `^".*"$`, false, "greaterThan", true, false},
        "a bound under a json reader":                    {reflect.TypeFor[jsonLevel](), "lessThan=9", "", false, "lessThan", false, false},
        "a string rule on a number":                      {reflect.TypeFor[readsTextLevel](), "min=2", `^".*"$`, true, "", true, false},
        "a string rule on a pointer to a number":         {reflect.TypeFor[*readsTextLevel](), "min=2", `^".*"$`, true, "", false, true},
        "an unsigned number under zero, read as text":    {reflect.TypeFor[readsTextSlots](), "lessThan=0", `^".*"$`, true, "", true, false},
        "an unsigned number under zero, written as text": {reflect.TypeFor[writesTextSlots](), "lessThan=0", "", true, "", true, false},
        "a length on a string read as text":              {reflect.TypeFor[readsTextName](), "min=3", `^".*"$`, false, "min", true, false},
        "an impossible length on a string read as text":  {reflect.TypeFor[readsTextName](), "max=-1", `^".*"$`, true, "", true, false},
        "a required pointer":                             {reflect.TypeFor[*readsTextLevel](), "greaterThan=0", `^".*"$`, false, "greaterThan", true, false},
        "an optional pointer":                            {reflect.TypeFor[*readsJsonLevel](), "", "", false, "", false, true},
    } {
        t.Run(name, func(t *testing.T) {
            request, holder := fieldFormOf(row.fieldType, row.tag, directionRequest)

            if "string" != request.Type || row.requestPattern != request.Pattern || row.nullable != request.Nullable {
                t.Errorf("expected a string of pattern %q and nullable=%v, got %+v", row.requestPattern, row.nullable, request)
            }
            if row.requestEmpty != empty(request) {
                t.Errorf("expected empty=%v, got %+v", row.requestEmpty, request)
            }
            if ("" != row.requestNamesRule) != strings.Contains(request.Description, "`"+row.requestNamesRule+"`") {
                t.Errorf("expected the rule %q named, got %q", row.requestNamesRule, request.Description)
            }
            if false == row.requestEmpty && "min" == row.requestNamesRule && nil != request.MinLength {
                t.Errorf("expected no length on the text, got %+v", request)
            }
            if row.required != slices.Contains(holder.Required, "v") {
                t.Errorf("expected required=%v, got %v", row.required, holder.Required)
            }
            if _, responseHolder := fieldFormOf(row.fieldType, row.tag, directionResponse); false == slices.Equal(responseHolder.Required, holder.Required) {
                t.Errorf("expected both forms to require the same fields, got %v and %v", responseHolder.Required, holder.Required)
            }
        })
    }
}

func TestSchemaDirection_ARuleOnAStringWrittenByJsonIsNotReadOnTheQuotedText(t *testing.T) {
    validatorInstance := validation.NewValidator(validation.ValidatorConfig{})

    for tag, refused := range map[string]string{"max=3": `"\"abcd\""`, "alpha": `"\"a1\""`} {
        t.Run(tag, func(t *testing.T) {
            request, _ := fieldFormOf(reflect.TypeFor[writesJsonName](), tag, directionRequest)
            structType := stringOptionFieldType(reflect.TypeFor[writesJsonName](), tag)

            passes := func(body string) bool {
                holder := reflect.New(structType)
                if decodeErr := json.Unmarshal([]byte(`{"v":`+body+`}`), holder.Interface()); nil != decodeErr {
                    t.Fatalf("expected %s decoded, got %v", body, decodeErr)
                }

                return nil == validatorInstance.Validate(testValidationRuntime(), holder.Elem().Interface(), validation.ValidateOptions{})
            }

            if false == passes(`"\"abc\""`) || false == admits(t, request, `"\"abc\""`) {
                t.Errorf("expected the accepted body admitted, got %+v", request)
            }

            ruleName, _, _ := strings.Cut(tag, "=")
            if true == passes(refused) || false == strings.Contains(request.Description, "`"+ruleName+"`") {
                t.Errorf("expected the rule named in the description, got %q", request.Description)
            }

            for _, plainType := range []reflect.Type{reflect.TypeFor[string](), reflect.TypeFor[writesTextName]()} {
                if plain, _ := fieldFormOf(plainType, tag, directionRequest); nil == plain.MaxLength && "" == plain.Pattern {
                    t.Errorf("expected %s to keep its facets, got %+v", plainType, plain)
                }
            }
        })
    }
}

type dividedLeaf struct {
    Level textLevel `json:"level,string"`
}

type dividedNode struct {
    Level    textLevel     `json:"level,string"`
    Children []dividedNode `json:"children"`
}

type dividedByPointer struct {
    Leaf *dividedLeaf `json:"leaf"`
}

type dividedBySlice struct {
    Leaves []dividedLeaf `json:"leaves"`
}

type dividedByMap struct {
    Leaves map[string]dividedLeaf `json:"leaves"`
}

type dividedByEmbed struct {
    dividedLeaf
    Name string `json:"name"`
}

type dividedByNullableFloor struct {
    Leaves *dividedLeaves `json:"leaves" validate:"notEmpty"`
}

type dividedLeaves map[string]dividedLeaf

type shadowedByOwnField struct {
    dividedLeaf
    Level string `json:"level"`
}

type plainNode struct {
    Name     string      `json:"name"`
    Children []plainNode `json:"children"`
}

func describedDocument(t *testing.T, descriptors map[string]Descriptor) *Document {
    t.Helper()

    registry, routes := describedRoutes(descriptors, false)

    return mustGenerate(t, Info{Title: "Example", Version: "1.0.0"}, routes, registry)
}

/* describedRoutes answers a POST route per descriptor, in the order of the names or against it */
func describedRoutes(descriptors map[string]Descriptor, reversed bool) (*Registry, []httpcontract.RouteDefinition) {
    registry := NewRegistry()
    var routeNames []string
    for routeName, descriptor := range descriptors {
        registry.Describe(routeName, descriptor)
        routeNames = append(routeNames, routeName)
    }

    slices.Sort(routeNames)
    if true == reversed {
        slices.Reverse(routeNames)
    }

    var routes []httpcontract.RouteDefinition
    for _, routeName := range routeNames {
        routes = append(routes, fakeRoute{name: routeName, pattern: "/" + routeName, methods: []string{"POST"}})
    }

    return registry, routes
}

func requestReferenceOf(document *Document, routeName string) string {
    return referenceOf(document.Paths["/"+routeName].Post.RequestBody.Content["application/json"].Schema)
}

func responseReferenceOf(document *Document, routeName string) string {
    return referenceOf(document.Paths["/"+routeName].Post.Responses["200"].Content["application/json"].Schema)
}

func referenceOf(schema *Schema) string {
    references := make(map[string]bool)
    collectReferences(schema, references)
    return strings.Join(slices.Sorted(maps.Keys(references)), ",")
}

func assertComponents(t *testing.T, document *Document, expected ...string) {
    t.Helper()

    names := slices.Sorted(maps.Keys(document.Components.Schemas))
    slices.Sort(expected)
    if false == slices.Equal(expected, names) {
        t.Fatalf("expected the components %v, got %v", expected, names)
    }
}

func exchanged(schemaType reflect.Type) Descriptor {
    return Descriptor{RequestType: schemaType, Responses: []ResponseDescription{{Status: 200, Type: schemaType}}}
}

func TestGenerate_ADividedTypeHasAComponentPerDirection(t *testing.T) {
    underStringOptionReading(t, false)

    document := describedDocument(t, map[string]Descriptor{"save": exchanged(TypeOf[dividedLeaf]())})

    assertComponents(t, document, "dividedLeaf", "dividedLeafRequest")

    if "dividedLeafRequest" != requestReferenceOf(document, "save") || "dividedLeaf" != responseReferenceOf(document, "save") {
        t.Fatalf("expected each direction under its own component, got %q and %q", requestReferenceOf(document, "save"), responseReferenceOf(document, "save"))
    }

    schemas := document.Components.Schemas
    if `^".*"$` != schemas["dividedLeafRequest"].Properties["level"].Pattern || "" != schemas["dividedLeaf"].Properties["level"].Pattern {
        t.Fatalf("expected the request to ask for a string inside the string, got %+v and %+v", schemas["dividedLeafRequest"].Properties["level"], schemas["dividedLeaf"].Properties["level"])
    }
}

func TestGenerate_TheDifferenceClimbsToEveryTypeThatHoldsIt(t *testing.T) {
    underStringOptionReading(t, false)

    for name, row := range map[string]struct {
        schemaType reflect.Type
        components []string
    }{
        "pointer":  {TypeOf[dividedByPointer](), []string{"dividedByPointer", "dividedByPointerRequest", "dividedLeaf", "dividedLeafRequest"}},
        "slice":    {TypeOf[dividedBySlice](), []string{"dividedBySlice", "dividedBySliceRequest", "dividedLeaf", "dividedLeafRequest"}},
        "map":      {TypeOf[dividedByMap](), []string{"dividedByMap", "dividedByMapRequest", "dividedLeaf", "dividedLeafRequest"}},
        "embed":    {TypeOf[dividedByEmbed](), []string{"dividedByEmbed", "dividedByEmbedRequest"}},
        "generic":  {TypeOf[genericPage[dividedLeaf]](), []string{"genericPage_openapi.dividedLeaf", "genericPage_openapi.dividedLeafRequest", "dividedLeaf", "dividedLeafRequest"}},
        "nullable": {TypeOf[dividedByNullableFloor](), []string{"dividedByNullableFloor", "dividedByNullableFloorRequest", "dividedLeaf", "dividedLeafRequest"}},
        "shadowed": {TypeOf[shadowedByOwnField](), []string{"shadowedByOwnField"}},
        "none":     {TypeOf[genericPage[plainRecord]](), []string{"genericPage_openapi.plainRecord", "plainRecord"}},
    } {
        t.Run(name, func(t *testing.T) {
            document := describedDocument(t, map[string]Descriptor{"save": exchanged(row.schemaType)})
            assertComponents(t, document, row.components...)

            /* no form leads to a component of the other direction */
            for componentName, component := range document.Components.Schemas {
                for _, reference := range strings.Split(referenceOf(component), ",") {
                    if "" == reference || false == slices.Contains(row.components, reference+"Request") && false == strings.HasSuffix(reference, "Request") {
                        continue
                    }
                    if strings.HasSuffix(componentName, "Request") != strings.HasSuffix(reference, "Request") {
                        t.Errorf("%s leads to %s", componentName, reference)
                    }
                }
            }
        })
    }
}

func TestGenerate_ARecursiveTypeLeadsToItselfInEachDirection(t *testing.T) {
    underStringOptionReading(t, false)

    document := describedDocument(t, map[string]Descriptor{"save": exchanged(TypeOf[dividedNode]()), "store": exchanged(TypeOf[plainNode]())})
    assertComponents(t, document, "dividedNode", "dividedNodeRequest", "plainNode")

    for _, name := range []string{"dividedNode", "dividedNodeRequest", "plainNode"} {
        if name != referenceOf(document.Components.Schemas[name]) {
            t.Errorf("expected %s to lead to itself, got %q", name, referenceOf(document.Components.Schemas[name]))
        }
    }
}

type mutualHolder struct {
    Item mutualItem `json:"item"`
}

type mutualItem struct {
    Holder *mutualHolder `json:"holder"`
    Level  textLevel     `json:"level,string"`
}

type mutualEmbedHolder struct {
    mutualEmbedItem
}

type mutualEmbedItem struct {
    *mutualEmbedHolder
    Level textLevel `json:"level,string"`
}

func TestGenerate_MutuallyRecursiveTypesAreDividedTogether(t *testing.T) {
    underStringOptionReading(t, false)

    for _, schemaType := range []reflect.Type{TypeOf[mutualHolder](), TypeOf[mutualItem]()} {
        document := describedDocument(t, map[string]Descriptor{"save": exchanged(schemaType)})
        assertComponents(t, document, "mutualHolder", "mutualHolderRequest", "mutualItem", "mutualItemRequest")

        for name, expected := range map[string]string{
            "mutualHolder":        "mutualItem",
            "mutualHolderRequest": "mutualItemRequest",
            "mutualItem":          "mutualHolder",
            "mutualItemRequest":   "mutualHolderRequest",
        } {
            if reference := referenceOf(document.Components.Schemas[name]); expected != reference {
                t.Errorf("%s: expected %s to lead to %s, got %q", schemaType, name, expected, reference)
            }
        }
    }

    document := describedDocument(t, map[string]Descriptor{"a": exchanged(TypeOf[mutualEmbedHolder]()), "b": exchanged(TypeOf[mutualEmbedItem]())})
    assertComponents(t, document, "mutualEmbedHolder", "mutualEmbedHolderRequest", "mutualEmbedItem", "mutualEmbedItemRequest")
}

func collidingOrderTypes() (reflect.Type, reflect.Type) {
    type order struct {
        Level textLevel `json:"level,string"`
    }

    divided := reflect.TypeFor[order]()

    {
        type order struct {
            Name string `json:"name"`
        }

        return divided, reflect.TypeFor[order]()
    }
}

func TestGenerate_TwoTypesOfOneNameKeepTheirNames(t *testing.T) {
    underStringOptionReading(t, false)

    divided, plain := collidingOrderTypes()

    for round := 0; round < 20; round++ {
        document := describedDocument(t, map[string]Descriptor{"a": exchanged(plain), "b": exchanged(divided)})
        assertComponents(t, document, "order", "order2", "order2Request")

        if "order" != requestReferenceOf(document, "a") || "order2" != responseReferenceOf(document, "b") || "order2Request" != requestReferenceOf(document, "b") {
            t.Fatalf("round %d: got %q, %q and %q", round, requestReferenceOf(document, "a"), responseReferenceOf(document, "b"), requestReferenceOf(document, "b"))
        }
    }
}

func TestVerifyDescriptors_AChosenNameOfASharedBareNameIsAnsweredAlikeInEveryOrder(t *testing.T) {
    underStringOptionReading(t, false)

    divided, plain := collidingOrderTypes()

    type order2 struct {
        Name string `json:"name"`
    }

    for name, row := range map[string]struct {
        chosen   string
        more     map[string]Descriptor
        admitted bool
    }{
        "the bare name":     {"order", nil, false},
        "the numbered name": {"order2", nil, false},
        "the next number":   {"order3", nil, true},
        "another name":      {"Save", nil, true},
        "a number a type spelled with a digit moves on": {"order3", map[string]Descriptor{"p": {Responses: []ResponseDescription{Response[order2](200)}}}, false},
        "the number that type is moved to":              {"order22", map[string]Descriptor{"p": {Responses: []ResponseDescription{Response[order2](200)}}}, false},
    } {
        t.Run(name, func(t *testing.T) {
            descriptors := map[string]Descriptor{
                "create": {RequestType: divided, RequestSchemaName: row.chosen},
                "show":   {Responses: []ResponseDescription{{Status: 200, Type: plain}}},
            }
            maps.Copy(descriptors, row.more)

            for _, reversed := range []bool{false, true} {
                registry, routes := describedRoutes(descriptors, reversed)
                verifyErr := VerifyDescriptors(routes, registry)

                if false == row.admitted {
                    if nil == verifyErr || false == strings.Contains(verifyErr.Error(), "already names another component") {
                        t.Errorf("reversed=%v: expected the name refused, got %v", reversed, verifyErr)
                    }

                    continue
                }

                if nil != verifyErr {
                    t.Errorf("reversed=%v: expected the name admitted, got %v", reversed, verifyErr)

                    continue
                }

                document := mustGenerate(t, Info{}, routes, registry)
                if row.chosen != requestReferenceOf(document, "create") {
                    t.Errorf("reversed=%v: expected the request under %s, got %q", reversed, row.chosen, requestReferenceOf(document, "create"))
                }
                if 2 != len(document.Components.Schemas) {
                    t.Errorf("reversed=%v: expected two components, got %v", reversed, slices.Sorted(maps.Keys(document.Components.Schemas)))
                }
            }
        })
    }
}

type orderNumbered2 struct {
    Level textLevel `json:"level,string"`
}

type orderNumbered3 struct {
    Name string `json:"name"`
}

func TestVerifyDescriptors_TypesApartByADigitKeepTheirOwnNames(t *testing.T) {
    underStringOptionReading(t, false)

    for _, reversed := range []bool{false, true} {
        registry, routes := describedRoutes(map[string]Descriptor{
            "a": {RequestType: TypeOf[orderNumbered2](), RequestSchemaName: "orderNumbered2"},
            "b": {Responses: []ResponseDescription{Response[orderNumbered3](200)}},
        }, reversed)

        assertComponents(t, mustGenerate(t, Info{}, routes, registry), "orderNumbered2", "orderNumbered3")
    }
}

type dividedLeafRequest struct {
    Name string `json:"name"`
}

func TestGenerate_TheSuffixedNameGivesWayToATypeOfThatName(t *testing.T) {
    underStringOptionReading(t, false)

    document := describedDocument(t, map[string]Descriptor{"a": exchanged(TypeOf[dividedLeaf]()), "b": exchanged(TypeOf[dividedLeafRequest]())})
    assertComponents(t, document, "dividedLeaf", "dividedLeafRequest", "dividedLeafRequest2")

    if "dividedLeafRequest2" != requestReferenceOf(document, "a") || "dividedLeafRequest" != requestReferenceOf(document, "b") {
        t.Fatalf("got %q and %q", requestReferenceOf(document, "a"), requestReferenceOf(document, "b"))
    }
}

func TestGenerate_ADividedTypeOfRequestsAloneKeepsItsName(t *testing.T) {
    underStringOptionReading(t, false)

    document := describedDocument(t, map[string]Descriptor{"save": {RequestType: TypeOf[dividedBySlice](), Responses: []ResponseDescription{Response[plainRecord](200)}}})
    assertComponents(t, document, "dividedBySlice", "dividedLeaf", "plainRecord")

    if `^".*"$` != document.Components.Schemas["dividedLeaf"].Properties["level"].Pattern {
        t.Fatalf("expected the request form, got %+v", document.Components.Schemas["dividedLeaf"].Properties["level"])
    }
}

func TestGenerate_TheChosenNameIsTheTypesOnEveryRoute(t *testing.T) {
    underStringOptionReading(t, false)

    descriptors := map[string]Descriptor{
        "a": exchanged(TypeOf[dividedBySlice]()),
        "b": {RequestType: reflect.PointerTo(TypeOf[dividedBySlice]()), RequestSchemaName: "SaveLeaves", Responses: []ResponseDescription{Response[dividedBySlice](200)}},
        "c": {RequestType: TypeOf[dividedNode](), RequestSchemaName: "dividedLeafRequest"},
    }

    var documents []string
    for _, reversed := range []bool{false, true} {
        registry, routes := describedRoutes(descriptors, reversed)
        document := mustGenerate(t, Info{Title: "Example", Version: "1.0.0"}, routes, registry)

        /* the chosen name is taken first, so the suffixed one counts past it */
        assertComponents(t, document, "SaveLeaves", "dividedBySlice", "dividedLeaf", "dividedLeafRequest", "dividedLeafRequest2")
        if "SaveLeaves" != requestReferenceOf(document, "a") || "SaveLeaves" != requestReferenceOf(document, "b") || "dividedLeafRequest" != requestReferenceOf(document, "c") {
            t.Fatalf("got %q, %q and %q", requestReferenceOf(document, "a"), requestReferenceOf(document, "b"), requestReferenceOf(document, "c"))
        }
        if "dividedLeafRequest2" != referenceOf(document.Components.Schemas["SaveLeaves"]) {
            t.Fatalf("expected the inner request form suffixed, got %q", referenceOf(document.Components.Schemas["SaveLeaves"]))
        }

        encoded, _ := json.Marshal(document)
        documents = append(documents, string(encoded))
    }

    if documents[0] != documents[1] {
        t.Fatalf("expected one document whatever the order of the routes")
    }
}

func TestGenerate_AChosenNameMayBeTheNameTheTypeHasOrLeft(t *testing.T) {
    underStringOptionReading(t, false)

    document := describedDocument(t, map[string]Descriptor{
        "a": {RequestType: TypeOf[dividedLeaf](), RequestSchemaName: "dividedLeaf"},
        "b": {RequestType: TypeOf[dividedNode](), RequestSchemaName: "Tree"},
        "c": {RequestType: TypeOf[dividedBySlice](), RequestSchemaName: "dividedNode"},
    })
    assertComponents(t, document, "Tree", "dividedLeaf", "dividedNode")
}

func TestVerifyDescriptors_RefusesARequestSchemaNameWithNoEffectOrTwoMeanings(t *testing.T) {
    underStringOptionReading(t, false)

    leaf := TypeOf[dividedLeaf]()

    for name, row := range map[string]struct {
        descriptors map[string]Descriptor
        message     string
        context     map[string]any
    }{
        "a character no key admits": {
            map[string]Descriptor{"a": {RequestType: leaf, RequestSchemaName: "Save/Leaf"}},
            "the request schema name of an openapi descriptor holds a character no component key admits",
            map[string]any{"routeName": "a", "requestSchemaName": "Save/Leaf", "requestType": "openapi.dividedLeaf"},
        },
        "a trailing newline": {
            map[string]Descriptor{"a": {RequestType: leaf, RequestSchemaName: "SaveLeaf\n"}},
            "the request schema name of an openapi descriptor holds a character no component key admits",
            nil,
        },
        "the type's own response component": {
            map[string]Descriptor{"a": {RequestType: leaf, RequestSchemaName: "dividedLeaf", Responses: []ResponseDescription{Response[dividedLeaf](200)}}},
            "the request schema name of an openapi descriptor already names another component",
            map[string]any{"routeName": "a", "requestSchemaName": "dividedLeaf", "requestType": "openapi.dividedLeaf", "componentType": "openapi.dividedLeaf"},
        },
        "another type's component": {
            map[string]Descriptor{"a": {RequestType: leaf, RequestSchemaName: "plainRecord", Responses: []ResponseDescription{Response[plainRecord](200)}}},
            "the request schema name of an openapi descriptor already names another component",
            map[string]any{"componentType": "openapi.plainRecord"},
        },
        "another request's own component": {
            map[string]Descriptor{"a": {RequestType: leaf, RequestSchemaName: "dividedNode"}, "b": {RequestType: TypeOf[dividedNode]()}},
            "the request schema name of an openapi descriptor already names another component",
            map[string]any{"componentType": "openapi.dividedNode"},
        },
        "two names of one type": {
            map[string]Descriptor{"a": {RequestType: leaf, RequestSchemaName: "SaveLeaf"}, "b": {RequestType: reflect.PointerTo(leaf), RequestSchemaName: "StoreLeaf"}},
            "two openapi descriptors give one request type different schema names",
            map[string]any{"routeName": "b", "requestSchemaName": "StoreLeaf", "requestType": "openapi.dividedLeaf", "otherRouteName": "a", "otherRequestSchemaName": "SaveLeaf"},
        },
        "one name of two types": {
            map[string]Descriptor{"a": {RequestType: leaf, RequestSchemaName: "Save"}, "b": {RequestType: TypeOf[dividedNode](), RequestSchemaName: "Save"}},
            "two openapi descriptors give one schema name to different request types",
            map[string]any{"routeName": "b", "requestSchemaName": "Save", "requestType": "openapi.dividedNode", "otherRouteName": "a", "otherRequestType": "openapi.dividedLeaf"},
        },
        "no request type": {
            map[string]Descriptor{"a": {RequestSchemaName: "Save"}},
            "an openapi descriptor names the request schema of a request with no component of its own",
            map[string]any{"routeName": "a", "requestSchemaName": "Save", "requestType": ""},
        },
        "a scalar": {
            map[string]Descriptor{"a": {RequestType: TypeOf[int](), RequestSchemaName: "Save"}},
            "an openapi descriptor names the request schema of a request with no component of its own",
            map[string]any{"requestType": "int"},
        },
        "a slice of a divided type": {
            map[string]Descriptor{"a": {RequestType: TypeOf[[]dividedLeaf](), RequestSchemaName: "Save"}},
            "an openapi descriptor names the request schema of a request with no component of its own",
            map[string]any{"requestType": "[]openapi.dividedLeaf"},
        },
        "a body written by hand": {
            map[string]Descriptor{"a": {RequestBody: &RequestBody{}, RequestSchemaName: "Save"}},
            "an openapi descriptor names the request schema of a request with no component of its own",
            nil,
        },
        "a type whose forms are the same": {
            map[string]Descriptor{"a": {RequestType: TypeOf[plainRecord](), RequestSchemaName: "Save"}},
            "an openapi descriptor names the request schema of a type whose request and response forms are the same",
            map[string]any{"routeName": "a", "requestSchemaName": "Save", "requestType": "openapi.plainRecord"},
        },
    } {
        t.Run(name, func(t *testing.T) {
            for _, reversed := range []bool{false, true} {
                registry, routes := describedRoutes(row.descriptors, reversed)

                verifyErr := VerifyDescriptors(routes, registry)
                refusal, isRefusal := verifyErr.(*exception.Error)
                if false == isRefusal || row.message != refusal.Message() {
                    t.Fatalf("expected %q, got %v", row.message, verifyErr)
                }
                for key, value := range row.context {
                    if value != refusal.Context()[key] {
                        t.Errorf("expected %s %q, got %q", key, value, refusal.Context()[key])
                    }
                }

                if generateErr := generateRefusal(routes, registry); nil == generateErr || verifyErr.Error() != generateErr.Error() {
                    t.Errorf("expected Generate to answer the same refusal, got %v", generateErr)
                }
            }
        })
    }
}

func TestVerifyDescriptors_RefusesARequestSchemaNameOnARouteThatPublishesNoBody(t *testing.T) {
    registry := NewRegistry().Describe("read", Descriptor{RequestType: TypeOf[dividedLeaf](), RequestSchemaName: "Save", Responses: []ResponseDescription{Response[dividedLeaf](200)}})
    routes := []httpcontract.RouteDefinition{fakeRoute{name: "read", pattern: "/read", methods: []string{"GET"}}}

    if verifyErr := VerifyDescriptors(routes, registry); nil == verifyErr || false == strings.Contains(verifyErr.Error(), "with no component of its own") {
        t.Fatalf("expected the name with no effect refused, got %v", verifyErr)
    }
}

func TestVerifyDescriptors_NamesTheTypeTheRouteDeclares(t *testing.T) {
    underStringOptionReading(t, false)

    registry := NewRegistry().Describe("save", Descriptor{RequestSchemaName: "SaveLeaf"})
    routes := []httpcontract.RouteDefinition{fakeRoute{name: "save", pattern: "/save", methods: []string{"POST"}, requestType: TypeOf[dividedLeaf]()}}

    if verifyErr := VerifyDescriptors(routes, registry); nil != verifyErr {
        t.Fatalf("expected the name of the declared type admitted, got %v", verifyErr)
    }

    assertComponents(t, mustGenerate(t, Info{}, routes, registry), "SaveLeaf")
}

type unreadableBase struct {
    Level readsTextLevel `json:"level,string"`
}

type unreadableHolder struct {
    unreadableBase
    Slots *readsTextSlots `json:"slots,string"`
    Flag  readsTextFlag   `json:"flag,string"`
}

type unreadableOwner struct {
    unreadableBase
    Holder unreadableHolder `json:"holder"`
    Flag   readsTextFlag    `json:"flag,string"`
}

type readableHolder struct {
    Plain         int                    `json:"plain,string"`
    WritesJson    writesJsonLevel        `json:"writesJson,string"`
    WritesText    writesTextLevel        `json:"writesText,string"`
    AddressWrites addressWritesTextLevel `json:"addressWrites,string"`
    ReadsJson     readsJsonLevel         `json:"readsJson,string"`
    ReadsBoth     readsBothLevel         `json:"readsBoth,string"`
    BothJson      jsonLevel              `json:"bothJson,string"`
    BothText      textLevel              `json:"bothText,string"`
    Name          readsTextName          `json:"name,string"`
    WithoutOption readsTextLevel         `json:"withoutOption"`
    DoublePointer **readsTextLevel       `json:"doublePointer,string"`
    Omitted       readsTextLevel         `json:"-"`
    Slice         []readsTextLevel       `json:"slice,string"`
}

func TestUnreadableStringOptions_AreTheFieldsWrittenAsANumberTheyRefuse(t *testing.T) {
    underStringOptionReading(t, false)

    registry := NewRegistry().
        Describe("b.save", exchanged(TypeOf[unreadableOwner]())).
        Describe("c.save", Descriptor{Responses: []ResponseDescription{Response[unreadableHolder](200)}}).
        Describe("d.save", exchanged(TypeOf[readableHolder]()))
    routes := []httpcontract.RouteDefinition{
        fakeRoute{pattern: "/a", methods: []string{"POST"}, requestType: TypeOf[unreadableBase]()},
        fakeRoute{name: "b.save", pattern: "/b", methods: []string{"POST"}},
        fakeRoute{name: "c.save", pattern: "/c", methods: []string{"POST"}},
        fakeRoute{name: "d.save", pattern: "/d", methods: []string{"POST"}},
    }

    options := openapiseam.UnreadableStringOptions(routes, registry)
    expected := []openapiseam.UnreadableStringOption{
        {Route: "/a", TypeName: "openapi.unreadableBase", FieldName: "Level"},
        {Route: "b.save", TypeName: "openapi.unreadableHolder", FieldName: "Slots"},
        {Route: "b.save", TypeName: "openapi.unreadableHolder", FieldName: "Flag"},
        {Route: "b.save", TypeName: "openapi.unreadableOwner", FieldName: "Flag"},
    }
    if false == slices.Equal(expected, options) {
        t.Fatalf("expected each field once under its first route, got %+v", options)
    }

    if options := openapiseam.UnreadableStringOptions(routes, nil); nil != options {
        t.Fatalf("expected nothing found without a registry, got %+v", options)
    }

    registry.Describe("d.save", Descriptor{RequestSchemaName: "Save"})
    if options := openapiseam.UnreadableStringOptions(routes, registry); nil != options {
        t.Fatalf("expected nothing found for refused descriptors, got %+v", options)
    }
}
