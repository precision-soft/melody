package session

import (
    "errors"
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
