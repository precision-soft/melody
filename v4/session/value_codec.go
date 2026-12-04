package session

import (
    "encoding/json"
    "errors"

    "github.com/precision-soft/melody/v4/exception"
    "github.com/precision-soft/melody/v4/internal/exactjson"
    "github.com/precision-soft/melody/v4/internal/legacyv3"
    loggingcontract "github.com/precision-soft/melody/v4/logging/contract"
    serializercontract "github.com/precision-soft/melody/v4/serializer/contract"
)

/* storedValues is the one encoding of a session's values, shared by the file storage and EncodeValues */
type storedValues map[string]any

func (instance storedValues) MarshalJSON() ([]byte, error) {
    return json.Marshal(map[string]any(instance))
}

func (instance *storedValues) UnmarshalJSON(encoded []byte) error {
    decoded := map[string]any(nil)
    if decodeErr := json.Unmarshal(encoded, &decoded); nil != decodeErr {
        return decodeErr
    }

    *instance = decoded

    return nil
}

/* sessionValuesDocument holds the values under one key beside the format marker, so no value key can meet the marker */
type sessionValuesDocument struct {
    Values storedValues `json:"values"`
}

/* EncodeValues writes the values under the key "values" beside the current format marker; a nil map is encoded as an empty one. */
func EncodeValues(values map[string]any) ([]byte, error) {
    if nil == values {
        values = map[string]any{}
    }

    encoded, encodeErr := exactjson.EncodeMarked(sessionValuesDocument{Values: values}, serializercontract.FormatMarkerKey, int(serializercontract.FormatVersionCurrent))
    if nil != encodeErr {
        return nil, exception.NewError("failed to encode the session values", nil, encodeErr)
    }

    return encoded, nil
}

/* ErrValuesOfALaterFormatVersion joins serializercontract.ErrFormatVersionRefused on a document marked with a format version above the current one: a value a later build wrote and reads, which a storage keeps. */
var ErrValuesOfALaterFormatVersion = errors.New("the session values carry a later format version")

/* DecodeValues refuses an unmarked document with serializercontract.ErrFormatVersionRefused, since no earlier major wrote session values on their own, and a document marked with a later version with ErrValuesOfALaterFormatVersion beside it. */
func DecodeValues(encoded []byte, supportedFormatVersions []serializercontract.FormatVersion, logger loggingcontract.Logger) (map[string]any, error) {
    supported, supportedErr := legacyv3.ResolveSupportedFormatVersions(supportedFormatVersions)
    if nil != supportedErr {
        return nil, exception.NewError("the supported format versions are refused", nil, supportedErr)
    }

    document := sessionValuesDocument{}
    if decodeErr := legacyv3.Decode(legacyv3.PayloadKindSessionValues, encoded, &document, supported, logger); nil != decodeErr {
        if version, marked, markerErr := exactjson.ReadMarker(encoded, serializercontract.FormatMarkerKey); nil == markerErr && true == marked && version > int(serializercontract.FormatVersionCurrent) {
            decodeErr = errors.Join(ErrValuesOfALaterFormatVersion, decodeErr)
        }

        return nil, exception.NewError("failed to decode the session values", nil, decodeErr)
    }

    if nil == document.Values {
        return nil, exception.NewError("the session values document must hold its values as a JSON object", nil, nil)
    }

    return document.Values, nil
}
