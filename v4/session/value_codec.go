package session

import (
    "encoding/json"
    "errors"
    "reflect"
    "strings"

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

/* EncodeValues writes the values under the key "values" beside the current format marker; a nil map is encoded as an empty one, and values DecodeValues could not read back are refused. */
func EncodeValues(values map[string]any) ([]byte, error) {
    if nil == values {
        values = map[string]any{}
    }

    encoded, encodeErr := exactjson.EncodeMarked(sessionValuesDocument{Values: values}, serializercontract.FormatMarkerKey, int(serializercontract.FormatVersionCurrent))
    if nil != encodeErr {
        return nil, exception.NewError("failed to encode the session values", nil, withoutSessionData(encodeErr))
    }

    if unreadableErr := refuseUnreadableValues(encoded); nil != unreadableErr {
        return nil, unreadableErr
    }

    return encoded, nil
}

/* withoutSessionData keeps the cause of an encode refusal only where json itself names a type or a value it has no form for: a malformed json.Number is quoted whole, and what a marshaler answers may say anything, a json error of its own included. The encoder of Go 1.27 names the values by their pointer. */
func withoutSessionData(encodeErr error) error {
    var marshalerErr *json.MarshalerError
    if true == exception.ChainAs(encodeErr, &marshalerErr) && (reflect.TypeFor[storedValues]() == marshalerErr.Type || reflect.TypeFor[*storedValues]() == marshalerErr.Type) {
        encodeErr = marshalerErr.Err
    }

    if true == exception.ChainAs(encodeErr, &marshalerErr) {
        return nil
    }

    var unsupportedTypeErr *json.UnsupportedTypeError
    if true == exception.ChainAs(encodeErr, &unsupportedTypeErr) {
        return unsupportedTypeErr
    }

    var unsupportedValueErr *json.UnsupportedValueError
    if true == exception.ChainAs(encodeErr, &unsupportedValueErr) && true == namesNoSessionData(unsupportedValueErr.Str) {
        return unsupportedValueErr
    }

    return nil
}

/* the encoder of Go 1.27 also answers, for a map key it cannot write, the path to it, whose keys are session data */
func namesNoSessionData(reason string) bool {
    return "+Inf" == reason || "-Inf" == reason || "NaN" == reason || true == strings.HasPrefix(reason, "encountered a cycle")
}

/* encoding/json writes a json.Number or a raw message no float64 holds and refuses to read it back, a depth past its own being refused as it is encoded; the decode error quotes the number, which is session data, so it is not kept as the cause */
func refuseUnreadableValues(encoded []byte) error {
    if decodeErr := json.Unmarshal(encoded, &sessionValuesDocument{}); nil != decodeErr {
        return exception.NewError("the session values hold a number too large to be read back", nil, nil)
    }

    return nil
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
