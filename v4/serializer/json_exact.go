package serializer

import (
    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
    "github.com/precision-soft/melody/v4/internal/exactjson"
    "github.com/precision-soft/melody/v4/internal/legacyv3"
    serializercontract "github.com/precision-soft/melody/v4/serializer/contract"
)

/* DecodeExactJson decodes payload into target the way json.Unmarshal does, except that an object key decoded into a struct must equal the field's json name exactly: a key spelled with another case is ignored like an unknown key, so a reader that matches keys exactly, a Lua script say, and the Go reader always see the same fields. One pass over the payload beside the target's types and the values it already holds: an interface holding a pointer is followed as json.Unmarshal follows it, a map keeps every key, and a value that decodes itself receives its original bytes. */
func DecodeExactJson(payload []byte, target any) error {
    return exactjson.Decode(payload, target)
}

/* EncodeMarkedJson encodes value, which must encode as a json object, with serializercontract.FormatMarkerKey set to serializercontract.FormatVersionCurrent before its own keys, the shape every payload the framework writes and reads back carries. A value that already carries the marker key is refused. */
func EncodeMarkedJson(value any) ([]byte, error) {
    return exactjson.EncodeMarked(value, serializercontract.FormatMarkerKey, int(serializercontract.FormatVersionCurrent))
}

/* ResolveSupportedFormatVersions resolves a declared list of supported format versions, as ApplicationConfig.SupportedFormatVersions is resolved, for a component that reads a framework payload outside a request: nil is the current version and FormatVersion3, an empty list the current version alone, and a version without a translator or listed twice is refused naming field. */
func ResolveSupportedFormatVersions(declared []serializercontract.FormatVersion, field string) ([]serializercontract.FormatVersion, error) {
    resolved, resolveErr := legacyv3.ResolveSupportedFormatVersions(declared)
    if nil != resolveErr {
        return nil, exception.NewError("the supported format versions are refused", exceptioncontract.Context{"field": field}, resolveErr)
    }

    return resolved, nil
}
