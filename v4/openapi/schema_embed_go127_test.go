//go:build go1.27 && goexperiment.jsonv2

package openapi

import (
    "encoding/json"
    "reflect"
    "slices"
    "testing"
)

type embedOptionAddress struct {
    City   string `json:"city" validate:"notBlank"`
    Street string `json:"street"`
}

func embedOptionSchema(targetType reflect.Type) *Schema {
    return newSchemaBuilder(make(map[schemaKey]string), nil).buildStructSchema(targetType, 0)
}

func TestSchema_AStructUnderTheEmbedOptionSpreadsItsProperties(t *testing.T) {
    type request struct {
        Name    string             `json:"name"`
        Address embedOptionAddress `json:",embed"`
        Named   embedOptionAddress `json:"named,embed"`
    }

    schema := embedOptionSchema(reflect.TypeFor[request]())

    encoded, _ := json.Marshal(request{})
    var written map[string]any
    _ = json.Unmarshal(encoded, &written)
    for name := range written {
        if nil == schema.Properties[name] {
            t.Fatalf("expected the written member %s described, got %v", name, schema.Properties)
        }
    }

    if len(written) != len(schema.Properties) || nil != schema.AdditionalProperties {
        t.Fatalf("expected the properties of %s alone, got %v", encoded, schema.Properties)
    }

    if false == reflect.DeepEqual([]string{"named", "city"}, schema.Required) {
        t.Fatalf("expected the embedded rule on the parent, got %v", schema.Required)
    }
}

func TestSchema_AnEmbeddedMapIsTheAdditionalPropertiesOfItsParent(t *testing.T) {
    type nested struct {
        Extra map[string]int `json:",embed"`
    }

    type direct struct {
        Name  string         `json:"name"`
        Extra map[string]int `json:",embed" validate:"notEmpty"`
    }

    type through struct {
        Nested nested `json:",embed"`
    }

    type cancelled struct {
        First  map[string]int `json:",embed"`
        Second map[string]int `json:",embed"`
        Nested nested         `json:",embed"`
    }

    type raw struct {
        Name  string          `json:"name"`
        Extra json.RawMessage `json:",embed"`
    }

    schema := embedOptionSchema(reflect.TypeFor[direct]())
    if nil == schema.AdditionalProperties || "integer" != schema.AdditionalProperties.Type || 1 != len(schema.Properties) || "" == schema.Description {
        t.Fatalf("expected the map as additional properties, its rule noted, got %+v", schema)
    }

    schema = embedOptionSchema(reflect.TypeFor[through]())
    if nil == schema.AdditionalProperties || 0 != len(schema.Properties) {
        t.Fatalf("expected the map of an embedded struct, got %+v", schema)
    }

    schema = embedOptionSchema(reflect.TypeFor[cancelled]())
    if nil != schema.AdditionalProperties || 0 != len(schema.Properties) {
        t.Fatalf("expected two maps of one depth to cancel, got %+v", schema)
    }

    schema = embedOptionSchema(reflect.TypeFor[raw]())
    if nil != schema.AdditionalProperties || 1 != len(schema.Properties) {
        t.Fatalf("expected an embedded raw value to leave the object open, got %+v", schema)
    }
}

func TestSchema_AStructThatEmbedsAMapIsNoMapToARule(t *testing.T) {
    type holder struct {
        Extra map[string]int `json:",embed"`
    }

    type request struct {
        Referenced holder `json:"referenced" validate:"notEmpty"`
        Inline     struct {
            Extra map[string]int `json:",embed"`
        } `json:"inline" validate:"notEmpty"`
    }

    builder := newSchemaBuilder(make(map[schemaKey]string), nil)
    schema := builder.buildStructSchema(reflect.TypeFor[request](), 0)

    isContradiction := func(member *Schema) bool { return nil != member.Not }
    if false == slices.ContainsFunc(schema.Properties["referenced"].AllOf, isContradiction) {
        t.Fatalf("expected notEmpty to refuse a struct, got %+v", schema.Properties["referenced"])
    }

    inline := schema.Properties["inline"]
    if nil == inline.MaxProperties || 0 != *inline.MaxProperties {
        t.Fatalf("expected notEmpty to refuse an inline struct, got %+v", inline)
    }
}

func TestSchema_AnEmbeddedMapWhoseRuleRefusesEveryValueContradictsItsParent(t *testing.T) {
    type refused struct {
        Extra map[string]int `json:",embed" validate:"notBlank"`
    }

    schema := embedOptionSchema(reflect.TypeFor[refused]())
    if nil == schema.MaxProperties || 0 != *schema.MaxProperties {
        t.Fatalf("expected the parent contradicted, got %+v", schema)
    }
}
