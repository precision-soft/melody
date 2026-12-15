package security

import (
    "crypto/hmac"
    "crypto/sha256"
    "encoding/base64"
    "strings"

    "github.com/precision-soft/melody/v4/config"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/exception"
    "github.com/precision-soft/melody/v4/internal"
    "github.com/precision-soft/melody/v4/internal/exactjson"
    "github.com/precision-soft/melody/v4/internal/legacyv3"
    "github.com/precision-soft/melody/v4/logging"
    securitycontract "github.com/precision-soft/melody/v4/security/contract"
    serializercontract "github.com/precision-soft/melody/v4/serializer/contract"
)

const (
    hmacEnvelopeAlgorithm = "HS256"

    /* it separates the envelope from a JSON web token of the same shape */
    hmacEnvelopeType = "melody-internal"

    /* DefaultHmacHeaderName is the request header the internal-auth envelope is carried on unless a source/signer overrides it. */
    DefaultHmacHeaderName = "X-Melody-Internal-Auth"
)

type hmacEnvelope struct {
    Application string                      `json:"app"`
    Audience    string                      `json:"audience,omitempty"`
    Method      string                      `json:"method"`
    Path        string                      `json:"path"`
    Query       string                      `json:"query,omitempty"`
    IssuedAt    int64                       `json:"iat"`
    ExpiresAt   int64                       `json:"exp"`
    Nonce       string                      `json:"nonce"`
    BodyHash    string                      `json:"bodyHash"`
    Actor       *securitycontract.ActorData `json:"actor,omitempty"`
}

type hmacEnvelopeHeader struct {
    Algorithm string `json:"alg"`
    Type      string `json:"typ"`
    KeyId     string `json:"kid"`
}

func hashBody(body []byte) string {
    sum := sha256.Sum256(body)

    return base64.RawURLEncoding.EncodeToString(sum[:])
}

func encodeHmacHeaderValue(keyId string, envelope hmacEnvelope, secret []byte) (string, error) {
    headerBytes, headerErr := exactjson.EncodeMarked(hmacEnvelopeHeader{Algorithm: hmacEnvelopeAlgorithm, Type: hmacEnvelopeType, KeyId: keyId}, serializercontract.FormatMarkerKey, int(serializercontract.FormatVersionCurrent))
    if nil != headerErr {
        return "", exception.NewError("could not encode internal-auth header", nil, headerErr)
    }

    payloadBytes, payloadErr := exactjson.EncodeMarked(envelope, serializercontract.FormatMarkerKey, int(serializercontract.FormatVersionCurrent))
    if nil != payloadErr {
        return "", exception.NewError("could not encode internal-auth envelope", nil, payloadErr)
    }

    encodedHeader := base64.RawURLEncoding.EncodeToString(headerBytes)
    encodedPayload := base64.RawURLEncoding.EncodeToString(payloadBytes)
    signature := signHmacSha256(encodedHeader+"."+encodedPayload, secret)
    encodedSignature := base64.RawURLEncoding.EncodeToString(signature)

    return encodedHeader + "." + encodedPayload + "." + encodedSignature, nil
}

/* a short resolved secret is the provider's misconfiguration, answered as an infrastructure failure */
func decodeHmacHeaderValue(
    runtimeInstance containercontract.Runtime,
    headerValue string,
    secrets HmacSecretProvider,
    minimumSecretLength int,
) (hmacEnvelope, string, error) {
    parts := strings.Split(headerValue, ".")
    if 3 != len(parts) {
        return hmacEnvelope{}, "", exception.NewError("internal-auth header has an invalid structure", nil, nil)
    }

    headerBytes, headerErr := base64.RawURLEncoding.DecodeString(parts[0])
    if nil != headerErr {
        return hmacEnvelope{}, "", exception.NewError("internal-auth header is not valid base64url", nil, headerErr)
    }

    /* a sender of the third major marks neither part and spells the actor in another case; the supported format versions decide whether it is translated */
    supportedFormatVersions := config.SupportedFormatVersionsFromRuntime(runtimeInstance)
    logger := logging.LoggerFromRuntime(runtimeInstance)

    /* the header is read before any key vouches for it, so its legacy warning waits for the signature: a caller holding no key cannot keep the signal firing */
    var header hmacEnvelopeHeader
    warnHeaderRead, unmarshalErr := legacyv3.DecodeDeferringWarning(legacyv3.PayloadKindHmacEnvelopeHeader, headerBytes, &header, supportedFormatVersions)
    if nil != unmarshalErr {
        return hmacEnvelope{}, "", exception.NewError("internal-auth header is not valid json", nil, unmarshalErr)
    }

    if hmacEnvelopeAlgorithm != header.Algorithm {
        return hmacEnvelope{}, "", exception.NewError(
            "internal-auth algorithm is not supported",
            map[string]any{"algorithm": internal.BoundDiagnosticText(header.Algorithm)},
            nil,
        )
    }

    /* a JSON web token carries no typ, so it is refused even under a provider resolving the empty key id */
    if hmacEnvelopeType != header.Type {
        return hmacEnvelope{}, "", exception.NewError(
            "internal-auth type is not accepted",
            map[string]any{"type": internal.BoundDiagnosticText(header.Type)},
            nil,
        )
    }

    secret, secretExists, secretErr := secrets.Secret(runtimeInstance, header.KeyId)
    if nil != secretErr {
        return hmacEnvelope{}, "", exception.NewError(
            "internal-auth secret provider failed",
            map[string]any{"keyId": internal.BoundDiagnosticText(header.KeyId)},
            exception.MarkInfrastructureFailure(secretErr),
        )
    }

    if false == secretExists {
        return hmacEnvelope{}, "", exception.NewError(
            "internal-auth key id is not known",
            map[string]any{"keyId": internal.BoundDiagnosticText(header.KeyId)},
            nil,
        )
    }

    if minimumSecretLength > len(secret) {
        shortSecret := shortSecretContext("argument", "secrets", len(secret), minimumSecretLength)
        shortSecret["keyId"] = internal.BoundDiagnosticText(header.KeyId)

        return hmacEnvelope{}, "", exception.MarkInfrastructureFailure(
            exception.NewError("internal-auth secret is shorter than its minimum, so it verifies nothing", shortSecret, nil),
        )
    }

    signature, signatureErr := base64.RawURLEncoding.DecodeString(parts[2])
    if nil != signatureErr {
        return hmacEnvelope{}, "", exception.NewError("internal-auth signature is not valid base64url", nil, signatureErr)
    }

    expectedSignature := signHmacSha256(parts[0]+"."+parts[1], secret)
    if false == hmac.Equal(signature, expectedSignature) {
        return hmacEnvelope{}, "", exception.NewError("internal-auth signature mismatch", nil, nil)
    }

    warnHeaderRead(logger)

    payloadBytes, payloadErr := base64.RawURLEncoding.DecodeString(parts[1])
    if nil != payloadErr {
        return hmacEnvelope{}, "", exception.NewError("internal-auth envelope is not valid base64url", nil, payloadErr)
    }

    var envelope hmacEnvelope
    if unmarshalErr := legacyv3.Decode(legacyv3.PayloadKindHmacEnvelope, payloadBytes, &envelope, supportedFormatVersions, logger); nil != unmarshalErr {
        return hmacEnvelope{}, "", exception.NewError("internal-auth envelope is not valid json", nil, unmarshalErr)
    }

    return envelope, header.KeyId, nil
}
