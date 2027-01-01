package session

import (
    "encoding/json"
    "errors"
    "math"
    "strings"
    "testing"

    serializercontract "github.com/precision-soft/melody/v4/serializer/contract"
)

func TestEncodeValues_MarksTheDocumentAndDecodeValuesReadsItBack(t *testing.T) {
    encoded, encodeErr := EncodeValues(map[string]any{"user": "u1", "count": 3, SessionKeyAccount: "main"})
    if nil != encodeErr {
        t.Fatalf("unexpected encode error: %v", encodeErr)
    }

    if false == strings.HasPrefix(string(encoded), `{"_melody":4,"values":{`) {
        t.Fatalf("expected the values under the marker, got %s", encoded)
    }

    values, decodeErr := DecodeValues(encoded, nil, nil)
    if nil != decodeErr || "u1" != values["user"] || float64(3) != values["count"] || "main" != values[SessionKeyAccount] {
        t.Fatalf("expected the values back, got %v %v", values, decodeErr)
    }
}

func TestEncodeValues_ANilMapIsAnEmptyOne(t *testing.T) {
    encoded, encodeErr := EncodeValues(nil)
    if nil != encodeErr {
        t.Fatalf("unexpected encode error: %v", encodeErr)
    }

    values, decodeErr := DecodeValues(encoded, nil, nil)
    if nil != decodeErr || nil == values || 0 != len(values) {
        t.Fatalf("expected an empty map, got %v %v", values, decodeErr)
    }
}

func TestEncodeValues_RefusesAValueEncodingJsonCannotEncode(t *testing.T) {
    if _, encodeErr := EncodeValues(map[string]any{"channel": make(chan int)}); nil == encodeErr {
        t.Fatal("expected a channel refused")
    }
}

func TestDecodeValues_RefusesAnUnmarkedDocumentWhateverTheSupportedVersions(t *testing.T) {
    for _, supported := range [][]serializercontract.FormatVersion{nil, {serializercontract.FormatVersion3}} {
        if _, decodeErr := DecodeValues([]byte(`{"values":{"user":"u1"}}`), supported, nil); false == errors.Is(decodeErr, serializercontract.ErrFormatVersionRefused) {
            t.Fatalf("expected an unmarked document refused, got %v", decodeErr)
        }
    }
}

func TestDecodeValues_MarksOnlyALaterVersionAsALaterBuildsValue(t *testing.T) {
    if _, decodeErr := DecodeValues([]byte(`{"_melody":5,"values":{}}`), nil, nil); false == errors.Is(decodeErr, ErrValuesOfALaterFormatVersion) || false == errors.Is(decodeErr, serializercontract.ErrFormatVersionRefused) {
        t.Fatalf("expected a later version refused as a later build's value, got %v", decodeErr)
    }

    for _, document := range []string{`{"values":{}}`, `not json`, `{"_melody":4}`, `{"_melody":3,"values":{}}`, `{"_melody":0,"values":{}}`, `{"_melody":"5","values":{}}`, `{"_melody":5,"_melody":5,"values":{}}`} {
        if _, decodeErr := DecodeValues([]byte(document), nil, nil); nil == decodeErr || true == errors.Is(decodeErr, ErrValuesOfALaterFormatVersion) {
            t.Fatalf("expected %s refused as no later build's value, got %v", document, decodeErr)
        }
    }
}

func TestDecodeValues_RefusesAnotherVersionADocumentWithoutValuesAndABadSupportedList(t *testing.T) {
    if _, decodeErr := DecodeValues([]byte(`{"_melody":5,"values":{}}`), nil, nil); false == errors.Is(decodeErr, serializercontract.ErrFormatVersionRefused) {
        t.Fatalf("expected another version refused, got %v", decodeErr)
    }

    if _, decodeErr := DecodeValues([]byte(`{"_melody":4}`), nil, nil); nil == decodeErr {
        t.Fatal("expected a document without values refused")
    }

    if _, decodeErr := DecodeValues([]byte(`{"_melody":4,"Values":{"a":1}}`), nil, nil); nil == decodeErr {
        t.Fatal("expected a key of another case read as absent")
    }

    if _, decodeErr := DecodeValues([]byte(`{"_melody":4,"values":{}}`), []serializercontract.FormatVersion{7}, nil); nil == decodeErr {
        t.Fatal("expected a version without a translator refused")
    }
}

func TestStoredValues_TheFileStorageEntryEncodesItsValuesAsEncodeValuesDoes(t *testing.T) {
    values := map[string]any{"b": "two", "a": 1}

    entry, entryErr := encodeSessionSnapshot(map[string]fileSessionEntry{"id": {Data: values, ExpiresAt: 0}})
    if nil != entryErr {
        t.Fatalf("unexpected snapshot error: %v", entryErr)
    }

    document, documentErr := EncodeValues(values)
    if nil != documentErr {
        t.Fatalf("unexpected encode error: %v", documentErr)
    }

    encodedValues := strings.TrimSuffix(strings.TrimPrefix(string(document), `{"_melody":4,"values":`), "}")
    if false == strings.Contains(string(entry), `"data":`+encodedValues+`,`) {
        t.Fatalf("expected the snapshot entry to carry %s, got %s", encodedValues, entry)
    }
}

func TestEncodeValues_RefusesWhatDecodeValuesCannotReadBack(t *testing.T) {
    nested := any("leaf")
    for depth := 0; depth < 10_000; depth++ {
        nested = []any{nested}
    }

    for name, testCase := range map[string]struct {
        value    any
        expected string
    }{
        "a number no float64 holds":            {value: []any{json.Number("1e999")}, expected: "number too large to be read back"},
        "a negative number no float64 holds":   {value: json.Number("-1e999"), expected: "number too large to be read back"},
        "a raw number no float64 holds":        {value: json.RawMessage(`{"amount":1e999}`), expected: "number too large to be read back"},
        "a value nested past the readable depth": {value: nested, expected: "failed to encode the session values"},
        "a number at the bound":                {value: json.Number("1e308")},
        "a number rounded to zero":             {value: json.Number("1e-999")},
        "a text that reads as such a number":   {value: "1e999"},
    } {
        t.Run(name, func(t *testing.T) {
            encoded, encodeErr := EncodeValues(map[string]any{"value": testCase.value})
            if "" == testCase.expected {
                if nil != encodeErr {
                    t.Fatalf("unexpected encode error: %v", encodeErr)
                }

                if _, decodeErr := DecodeValues(encoded, nil, nil); nil != decodeErr {
                    t.Fatalf("expected the values read back, got %v", decodeErr)
                }

                return
            }

            if nil == encodeErr || false == strings.Contains(encodeErr.Error(), testCase.expected) {
                t.Fatalf("expected the refusal %q, got %v", testCase.expected, encodeErr)
            }

            for cause := encodeErr; nil != cause; cause = errors.Unwrap(cause) {
                if true == strings.Contains(cause.Error(), "1e999") {
                    t.Fatalf("expected the refusal to leave the value out, got %v", cause)
                }
            }
        })
    }
}

type quotingMarshaler struct {
    err error
}

func (instance quotingMarshaler) MarshalJSON() ([]byte, error) {
    return nil, instance.err
}

func TestEncodeValues_ItsRefusalLeavesTheValueOutAndKeepsACauseThatCannotQuoteIt(t *testing.T) {
    for name, testCase := range map[string]struct {
        value any
        cause string
    }{
        "a malformed number":     {value: json.Number("secret-token-123")},
        "a malformed raw message": {value: json.RawMessage("secret-token-123")},
        "a marshaler that fails": {value: quotingMarshaler{err: errors.New("could not encode secret-token-123")}},
        "a marshaler that answers an error of json": {value: quotingMarshaler{err: &json.UnsupportedValueError{Str: "secret-token-123"}}},
        "a type without a form":  {value: map[string]any{"secret-token-123": func() {}}, cause: "json: unsupported type: func()"},
        "a map key without a form": {value: map[string]any{"secret-token-123": map[struct{ A string }]int{{A: "a"}: 1}}},
        "a value without a form": {value: math.Inf(1), cause: "json: unsupported value: +Inf"},
    } {
        t.Run(name, func(t *testing.T) {
            _, encodeErr := EncodeValues(map[string]any{"value": testCase.value})
            if nil == encodeErr || false == strings.Contains(encodeErr.Error(), "failed to encode the session values") {
                t.Fatalf("expected the refusal, got %v", encodeErr)
            }

            deepest := ""
            for cause := errors.Unwrap(encodeErr); nil != cause; cause = errors.Unwrap(cause) {
                deepest = cause.Error()
                if true == strings.Contains(deepest, "secret-token-123") {
                    t.Fatalf("expected the refusal to leave the value out, got %q", deepest)
                }
            }

            if "" == testCase.cause && "" != deepest && false == strings.HasPrefix(deepest, "json: unsupported type: ") {
                t.Fatalf("expected no cause but a type, got %q", deepest)
            }

            if "" != testCase.cause && testCase.cause != deepest {
                t.Fatalf("expected the cause %q, got %q", testCase.cause, deepest)
            }
        })
    }
}

func BenchmarkEncodeValues(b *testing.B) {
    values := map[string]any{"userId": "42", "roles": []any{"ROLE_USER", "ROLE_EDITOR"}, "csrf": strings.Repeat("a", 64), "cart": map[string]any{"items": []any{map[string]any{"id": 1, "quantity": 2}, map[string]any{"id": 7, "quantity": 1}}, "total": 129.5}}

    b.ReportAllocs()
    for b.Loop() {
        if _, encodeErr := EncodeValues(values); nil != encodeErr {
            b.Fatal(encodeErr)
        }
    }
}
