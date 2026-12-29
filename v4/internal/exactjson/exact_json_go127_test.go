//go:build go1.27 && goexperiment.jsonv2

package exactjson

import (
    "encoding/json/jsontext"
    "testing"
)

type decodesFromDecoder struct {
    Name     string `json:"name"`
    received string
}

func (instance *decodesFromDecoder) UnmarshalJSONFrom(decoder *jsontext.Decoder) error {
    value, readErr := decoder.ReadValue()
    instance.received = string(value)

    return readErr
}

func TestDecode_ATypeThatReadsFromADecoderReceivesItsOriginalBytes(t *testing.T) {
    payload := `{"name":"x","extra":1,"NAME":"y"}`

    var target decodesFromDecoder
    if decodeErr := Decode([]byte(payload), &target); nil != decodeErr || payload != target.received {
        t.Fatalf("expected the original bytes, got %q %v", target.received, decodeErr)
    }

    var holder struct {
        Value   decodesFromDecoder  `json:"value"`
        Pointer *decodesFromDecoder `json:"pointer"`
    }
    if decodeErr := Decode([]byte(`{"value":`+payload+`,"pointer":`+payload+`}`), &holder); nil != decodeErr || payload != holder.Value.received || nil == holder.Pointer || payload != holder.Pointer.received {
        t.Fatalf("expected the original bytes of a field, got %+v %v", holder, decodeErr)
    }
}
