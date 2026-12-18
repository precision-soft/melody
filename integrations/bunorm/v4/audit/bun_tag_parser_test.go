package audit

import (
    "reflect"
    "testing"
)

func TestParseBunTag_ReadsNamesOptionsAndQuotedValues(t *testing.T) {
    for _, row := range []struct {
        text    string
        name    string
        options map[string][]string
    }{
        {text: "", name: "", options: nil},
        {text: "id,pk", name: "id", options: map[string][]string{"pk": {""}}},
        {text: `"quoted name",notnull`, name: "quoted name", options: map[string][]string{"notnull": {""}}},
        {text: `column:"comma,inside"`, name: "", options: map[string][]string{"column": {"comma,inside"}}},
        {text: `"escaped\"quote"`, name: `escaped"quote`, options: nil},
        {text: "default:coalesce(a,b),nullzero", name: "", options: map[string][]string{"default": {"coalesce(a,b)"}, "nullzero": {""}}},
        {text: "type:numeric(10,2),default:now()", name: "", options: map[string][]string{"type": {"numeric(10,2)"}, "default": {"now()"}}},
        {text: "default:coalesce(a,(b,c)),nullzero", name: "", options: map[string][]string{"default": {"coalesce(a,(b,c))"}, "nullzero": {""}}},
        {text: `default:concat(")",b),notnull`, name: "", options: map[string][]string{"default": {`concat(")",b)`}, "notnull": {""}}},
        {text: "named,column:first,column:second", name: "named", options: map[string][]string{"column": {"first", "second"}}},
        {text: `back\slash`, name: `back\slash`, options: nil},
    } {
        tag := parseBunTag(row.text)
        if row.name != tag.name || false == reflect.DeepEqual(row.options, tag.options) {
            t.Fatalf("%q: expected name %q options %v, got %q %v", row.text, row.name, row.options, tag.name, tag.options)
        }
    }
}
