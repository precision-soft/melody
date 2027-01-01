package serializer

import (
    "testing"

    serializercontract "github.com/precision-soft/melody/v4/serializer/contract"
)

func TestEncodeMarkedJson_MarksTheCurrentVersionAndDecodeExactJsonIgnoresTheOtherCase(t *testing.T) {
    type entry struct {
        UserIdentifier string `json:"userIdentifier"`
    }

    encoded, encodeErr := EncodeMarkedJson(entry{UserIdentifier: "u"})
    if nil != encodeErr || `{"_melody":4,"userIdentifier":"u"}` != string(encoded) {
        t.Fatalf("unexpected encoding %s %v", encoded, encodeErr)
    }

    if "_melody" != serializercontract.FormatMarkerKey || 4 != int(serializercontract.FormatVersionCurrent) {
        t.Fatalf("expected the marker spelled _melody and the current version 4")
    }

    var decoded entry
    if decodeErr := DecodeExactJson([]byte(`{"UserIdentifier":"x"}`), &decoded); nil != decodeErr || "" != decoded.UserIdentifier {
        t.Fatalf("expected the key in another case ignored, got %+v %v", decoded, decodeErr)
    }
}
