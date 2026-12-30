//go:build go1.27 && goexperiment.jsonv2

package exactjson

import (
    "encoding/json"
    "encoding/json/jsontext"
    "errors"
    "reflect"
    "strings"
    "testing"
    "time"
)

type embeddedAddress struct {
    City   string `json:"city"`
    Street string `json:"street"`
}

type embeddedTextKey string

func (instance embeddedTextKey) MarshalText() ([]byte, error) {
    return []byte(instance), nil
}

type embeddedDecodesItself struct {
    Code     string `json:"code"`
    received string
}

func (instance *embeddedDecodesItself) UnmarshalJSON(payload []byte) error {
    instance.received = string(payload)

    return nil
}

type embeddedNode struct {
    Name string        `json:"name"`
    Next *embeddedNode `json:",embed"`
}

type embeddedMapHolder struct {
    Members map[string]int `json:",embed"`
}

/* every payload spells its keys exactly, so encoding/json and the exact decoding must answer the same */
func TestDecode_AnEmbeddedFieldIsResolvedAsEncodingJsonResolvesIt(t *testing.T) {
    type deeper struct {
        City  string          `json:"city"`
        Zip   string          `json:"zip"`
        Inner embeddedAddress `json:",embed"`
    }

    testCases := map[string]struct {
        target  func() any
        payload string
    }{
        "a struct": {func() any {
            return &struct {
                Address embeddedAddress `json:",embed"`
            }{}
        }, `{"city":"a","street":"b","Address":{"city":"c"}}`},
        "a nil pointer": {func() any {
            return &struct {
                Address *embeddedAddress `json:",embed"`
            }{}
        }, `{"city":"a"}`},
        "a pointer no member needs": {func() any {
            return &struct {
                Address *embeddedAddress `json:",embed"`
            }{}
        }, `{"other":"a"}`},
        "two pointers are not embedded": {func() any {
            return &struct {
                Address **embeddedAddress `json:",embed"`
            }{}
        }, `{"city":"a","Address":{"city":"b"}}`},
        "a name beside the option": {func() any {
            return &struct {
                Address embeddedAddress `json:"address,embed"`
            }{}
        }, `{"city":"a","address":{"city":"b"}}`},
        "another option beside it": {func() any {
            return &struct {
                Address embeddedAddress `json:",omitempty,embed"`
            }{}
        }, `{"city":"a","Address":{"city":"b"}}`},
        "a scalar is not embedded": {func() any {
            return &struct {
                Count int `json:",embed"`
            }{}
        }, `{"Count":4}`},
        "the shallower name wins": {func() any {
            return &struct {
                City    string          `json:"city"`
                Address embeddedAddress `json:",embed"`
            }{}
        }, `{"city":"a","street":"b"}`},
        "two of one depth cancel": {func() any {
            return &struct {
                First  embeddedAddress `json:",embed"`
                Second embeddedAddress `json:",embed"`
            }{}
        }, `{"city":"a","street":"b"}`},
        "a nested embed": {func() any {
            return &struct {
                Outer *deeper `json:",embed"`
            }{}
        }, `{"city":"a","zip":"b","street":"c"}`},
        "a type that embeds itself": {func() any { return &embeddedNode{} }, `{"name":"a","Next":{"name":"b"}}`},
        "a type that decodes itself": {func() any {
            return &struct {
                Inner embeddedDecodesItself `json:",embed"`
            }{}
        }, `{"code":"a"}`},
        "a time": {func() any {
            return &struct {
                At   time.Time `json:",embed"`
                Name string    `json:"name"`
            }{}
        }, `{"name":"a","At":"2026-12-30T10:00:00Z"}`},
        "a map": {func() any {
            return &struct {
                Name  string         `json:"name"`
                Extra map[string]any `json:",embed"`
            }{}
        }, `{"name":"a","one":1,"Extra":{"two":[2]},"one":3}`},
        "a map behind a pointer": {func() any {
            return &struct {
                Extra *map[string]int `json:",embed"`
            }{}
        }, `{"one":1}`},
        "a map whose key has a codec is a field": {func() any {
            return &struct {
                Extra map[embeddedTextKey]int `json:",embed"`
            }{}
        }, `{"one":1,"Extra":{"two":2}}`},
        "a map of numbered keys is a field": {func() any {
            return &struct {
                Extra map[int]int `json:",embed"`
            }{}
        }, `{"1":1,"Extra":{"2":2}}`},
        "a raw value": {func() any {
            return &struct {
                Name  string         `json:"name"`
                Extra jsontext.Value `json:",embed"`
            }{}
        }, `{"name":"a","one": 1 ,"\u0074wo":{"A":1,"a":2},"one":3}`},
        "a raw value behind a pointer": {func() any {
            return &struct {
                Extra *json.RawMessage `json:",embed"`
            }{}
        }, `{"one":[1, 2]}`},
        "bytes are a field": {func() any {
            return &struct {
                Extra []byte `json:",embed"`
            }{}
        }, `{"one":1,"Extra":"YQ=="}`},
        "two maps cancel": {func() any {
            return &struct {
                First  map[string]int `json:",embed"`
                Second map[string]int `json:",embed"`
            }{}
        }, `{"one":1,"First":{"two":2}}`},
        "the shallower map wins": {func() any {
            return &struct {
                Inner embeddedMapHolder `json:",embed"`
                Extra map[string]int    `json:",embed"`
            }{}
        }, `{"one":1}`},
        "a map of an embedded struct": {func() any {
            return &struct {
                Inner *embeddedMapHolder `json:",embed"`
            }{}
        }, `{"one":1}`},
        "a map of a struct embedded twice cancels": {func() any {
            type left struct {
                Shared embeddedMapHolder `json:",embed"`
            }
            type right struct {
                Shared embeddedMapHolder `json:",embed"`
            }

            return &struct {
                Left  left  `json:",embed"`
                Right right `json:",embed"`
            }{}
        }, `{"one":1}`},
        "a value of another type": {func() any {
            return &struct {
                Extra map[string]int `json:",embed"`
            }{}
        }, `{"one":"text","two":2}`},
    }

    for name, testCase := range testCases {
        exact, plain := testCase.target(), testCase.target()
        exactErr := Decode([]byte(testCase.payload), exact)
        plainErr := json.Unmarshal([]byte(testCase.payload), plain)
        if (nil == exactErr) != (nil == plainErr) || false == reflect.DeepEqual(plain, exact) {
            exactText, _ := json.Marshal(exact)
            plainText, _ := json.Marshal(plain)
            t.Errorf("%s: expected %s %v as encoding/json answers, got %s %v", name, plainText, plainErr, exactText, exactErr)
        }
    }
}

func TestDecode_AnEmbeddedStructIsReadByItsExactKeys(t *testing.T) {
    var target struct {
        Address *embeddedAddress `json:",embed"`
    }

    if decodeErr := Decode([]byte(`{"CITY":"smuggled"}`), &target); nil != decodeErr || nil != target.Address {
        t.Fatalf("expected a key in another case left out, got %+v %v", target.Address, decodeErr)
    }

    if decodeErr := Decode([]byte(`{"city":"kept","CITY":"smuggled"}`), &target); nil != decodeErr || nil == target.Address || "kept" != target.Address.City {
        t.Fatalf("expected the exact key alone, got %+v %v", target.Address, decodeErr)
    }
}

func TestDecode_AKeyInAnotherCaseIsAMemberOfTheEmbeddedMapOrRawValue(t *testing.T) {
    var mapped struct {
        Name  string         `json:"name"`
        Extra map[string]any `json:",embed"`
    }
    payload := []byte(`{"name":"kept","NAME":"other"}`)
    if decodeErr := Decode(payload, &mapped); nil != decodeErr || "kept" != mapped.Name || "other" != mapped.Extra["NAME"] || 1 != len(mapped.Extra) {
        t.Fatalf("expected the key taken by the map, got %+v %v", mapped, decodeErr)
    }

    var raw struct {
        Name  string         `json:"name"`
        Extra jsontext.Value `json:",embed"`
    }
    if decodeErr := Decode(payload, &raw); nil != decodeErr || "kept" != raw.Name || `{"NAME":"other"}` != string(raw.Extra) {
        t.Fatalf("expected the key taken by the raw value, got %+v %v", raw, decodeErr)
    }
}

func TestDecode_AKeyInAnotherCaseOfAFieldThatIgnoresCaseIsLeftOutBesideAnEmbeddedMap(t *testing.T) {
    var target struct {
        Name  string         `json:"name,case:ignore"`
        Extra map[string]int `json:",embed"`
    }

    if decodeErr := Decode([]byte(`{"NAME":"smuggled","one":1}`), &target); nil != decodeErr || "" != target.Name || 1 != len(target.Extra) {
        t.Fatalf("expected the key left out, got %+v %v", target, decodeErr)
    }
}

func TestDecode_TheElementsOfAnEmbeddedMapAreReadByTheirExactKeys(t *testing.T) {
    held := &embeddedAddress{Street: "held"}
    target := struct {
        Extra map[string]any `json:",embed"`
    }{Extra: map[string]any{"home": held}}

    if decodeErr := Decode([]byte(`{"home":{"city":"kept","STREET":"smuggled"}}`), &target); nil != decodeErr || "kept" != held.City || "held" != held.Street {
        t.Fatalf("expected the held element decoded by its exact keys, got %+v %v", held, decodeErr)
    }

    var typed struct {
        Extra map[string]embeddedAddress `json:",embed"`
    }
    if decodeErr := Decode([]byte(`{"home":{"CITY":"smuggled"}}`), &typed); nil != decodeErr || "" != typed.Extra["home"].City || 1 != len(typed.Extra) {
        t.Fatalf("expected a typed element decoded by its exact keys, got %+v %v", typed, decodeErr)
    }
}

func TestDecode_AMemberOfAnEmbeddedMapKeepsTheTypeErrorOfEncodingJson(t *testing.T) {
    var target struct {
        Extra map[string]int `json:",embed"`
    }

    var typeError *json.UnmarshalTypeError
    decodeErr := Decode([]byte(`{"one":"text"}`), &target)
    if false == errors.As(decodeErr, &typeError) || false == strings.HasSuffix(typeError.Field, "one") {
        t.Fatalf("expected the type error naming the member, got %T %v", decodeErr, decodeErr)
    }
}
