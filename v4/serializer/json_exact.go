package serializer

import (
    "github.com/precision-soft/melody/v4/internal/exactjson"
    serializercontract "github.com/precision-soft/melody/v4/serializer/contract"
)

/* DecodeExactJson decodes payload into target the way json.Unmarshal does, except that an object key decoded into a struct must equal the field's json name exactly: a key spelled with another case is ignored like an unknown key, so a reader that matches keys exactly, a Lua script say, and the Go reader always see the same fields. A map keeps every key; a type that decodes itself receives its value untouched. Objects and arrays nest at most 512 deep. */
func DecodeExactJson(payload []byte, target any) error {
    return exactjson.Decode(payload, target)
}

/* EncodeMarkedJson encodes value, which must encode as a json object, with serializercontract.FormatMarkerKey set to serializercontract.FormatVersionCurrent before its own keys, the shape every payload the framework writes and reads back carries. A value that already carries the marker key is refused. */
func EncodeMarkedJson(value any) ([]byte, error) {
    return exactjson.EncodeMarked(value, serializercontract.FormatMarkerKey, int(serializercontract.FormatVersionCurrent))
}
