package serializer

import (
    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
    "github.com/precision-soft/melody/v4/internal/exactjson"
    "github.com/precision-soft/melody/v4/internal/legacyv3"
    serializercontract "github.com/precision-soft/melody/v4/serializer/contract"
)

/* DecodeExactJson decodes like json.Unmarshal, matching a struct field's json name exactly; see .documentation/package/SERIALIZER.md. */
func DecodeExactJson(payload []byte, target any) error {
    return exactjson.Decode(payload, target)
}

/* EncodeMarkedJson encodes value as a json object carrying the current format marker first. */
func EncodeMarkedJson(value any) ([]byte, error) {
    return exactjson.EncodeMarked(value, serializercontract.FormatMarkerKey, int(serializercontract.FormatVersionCurrent))
}

/* ResolveSupportedFormatVersions resolves a declared list of supported format versions as the application does. */
func ResolveSupportedFormatVersions(declared []serializercontract.FormatVersion, field string) ([]serializercontract.FormatVersion, error) {
    resolved, resolveErr := legacyv3.ResolveSupportedFormatVersions(declared)
    if nil != resolveErr {
        return nil, exception.NewError("the supported format versions are refused", exceptioncontract.Context{"field": field}, resolveErr)
    }

    return resolved, nil
}
