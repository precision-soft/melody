package contract

import (
    "github.com/precision-soft/melody/v4/internal/exactjson"
    "github.com/precision-soft/melody/v4/internal/legacyv3"
    serializercontract "github.com/precision-soft/melody/v4/serializer/contract"
)

/* EncodeClaims encodes claims the way a token store keeps them: the claims' json keys with serializercontract.FormatMarkerKey set to the current format version before them, the entry DecodeClaims reads back. */
func EncodeClaims(claims Claims) ([]byte, error) {
    return exactjson.EncodeMarked(claims, serializercontract.FormatMarkerKey, int(serializercontract.FormatVersionCurrent))
}

/* DecodeClaims decodes an entry EncodeClaims wrote, by its exact keys; see .documentation/package/SECURITY.md. */
func DecodeClaims(payload []byte) (Claims, error) {
    var claims Claims
    if decodeErr := legacyv3.Decode(legacyv3.PayloadKindTokenClaims, payload, &claims, nil, nil); nil != decodeErr {
        return Claims{}, decodeErr
    }

    return claims, nil
}
