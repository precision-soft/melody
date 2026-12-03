package security

import (
    "encoding/base64"
    "encoding/json"
    "strings"
    "testing"

    "github.com/precision-soft/melody/v4/exception"
    "github.com/precision-soft/melody/v4/internal/exactjson"
    serializercontract "github.com/precision-soft/melody/v4/serializer/contract"
)

func hmacEnvelopeProbeSecrets() *StaticHmacSecretProvider {
    return NewStaticHmacSecretProvider(HmacKeyRing{
        CurrentKeyId: "key-current",
        Keys: map[string]HmacKey{
            "key-current": {Application: "billing", Secret: []byte("current-shared-secret-value-0001")},
        },
    })
}

func hmacEnvelopeProbe() hmacEnvelope {
    return hmacEnvelope{
        Application: "billing",
        Method:      "GET",
        Path:        "/orders",
        IssuedAt:    1000,
        ExpiresAt:   1030,
        Nonce:       "nonce-1",
        BodyHash:    hashBody(nil),
    }
}

func TestHashBody_HashesTheEmptyBodyToo(t *testing.T) {
    if "" == hashBody(nil) {
        t.Fatal("expected an empty body to hash to something")
    }

    if hashBody(nil) != hashBody([]byte{}) {
        t.Fatal("expected nil and an empty slice to hash alike")
    }

    if hashBody(nil) == hashBody([]byte("payload")) {
        t.Fatal("expected a body to change the hash")
    }

    if true == strings.ContainsAny(hashBody([]byte("payload")), "+/=") {
        t.Fatalf("expected an unpadded base64url digest, got %q", hashBody([]byte("payload")))
    }
}

func TestEncodeHmacHeaderValue_RoundTripsThroughTheDecoder(t *testing.T) {
    secret, _, _ := hmacEnvelopeProbeSecrets().Secret(hmacTestRuntime(), "key-current")

    headerValue, encodeErr := encodeHmacHeaderValue("key-current", hmacEnvelopeProbe(), secret)
    if nil != encodeErr {
        t.Fatalf("unexpected encode error: %v", encodeErr)
    }

    if 3 != len(strings.Split(headerValue, ".")) {
        t.Fatalf("expected three dot-separated parts, got %q", headerValue)
    }

    envelope, keyId, decodeErr := decodeHmacHeaderValue(newTestRuntime(), headerValue, hmacEnvelopeProbeSecrets(), minimumHmacSha256SecretLength)
    if nil != decodeErr {
        t.Fatalf("unexpected decode error: %v", decodeErr)
    }

    if "key-current" != keyId {
        t.Fatalf("expected the signing key id to be reported, got %q", keyId)
    }

    if hmacEnvelopeProbe() != envelope {
        t.Fatalf("expected the envelope to survive the round trip, got %#v", envelope)
    }
}

func TestDecodeHmacHeaderValue_RefusesEveryStructuralDamage(t *testing.T) {
    secret, _, _ := hmacEnvelopeProbeSecrets().Secret(hmacTestRuntime(), "key-current")
    valid, _ := encodeHmacHeaderValue("key-current", hmacEnvelopeProbe(), secret)
    parts := strings.Split(valid, ".")

    for _, probe := range []struct {
        name        string
        headerValue string
        expected    string
    }{
        {name: "two parts", headerValue: parts[0] + "." + parts[1], expected: "internal-auth header has an invalid structure"},
        {name: "four parts", headerValue: valid + ".extra", expected: "internal-auth header has an invalid structure"},
        {name: "header not base64url", headerValue: "not base64!." + parts[1] + "." + parts[2], expected: "internal-auth header is not valid base64url"},
        {name: "header not json", headerValue: base64.RawURLEncoding.EncodeToString([]byte("{")) + "." + parts[1] + "." + parts[2], expected: "internal-auth header is not valid json"},
        {name: "signature not base64url", headerValue: parts[0] + "." + parts[1] + ".not base64!", expected: "internal-auth signature is not valid base64url"},
    } {
        _, _, decodeErr := decodeHmacHeaderValue(newTestRuntime(), probe.headerValue, hmacEnvelopeProbeSecrets(), minimumHmacSha256SecretLength)
        if nil == decodeErr || false == strings.Contains(decodeErr.Error(), probe.expected) {
            t.Fatalf("%s: expected %q, got %v", probe.name, probe.expected, decodeErr)
        }
    }
}

func TestDecodeHmacHeaderValue_RefusesAnyOtherAlgorithmOrType(t *testing.T) {
    secret, _, _ := hmacEnvelopeProbeSecrets().Secret(hmacTestRuntime(), "key-current")

    for _, probe := range []struct {
        header   hmacEnvelopeHeader
        expected string
    }{
        {header: hmacEnvelopeHeader{Algorithm: "none", Type: hmacEnvelopeType, KeyId: "key-current"}, expected: "internal-auth algorithm is not supported"},
        {header: hmacEnvelopeHeader{Algorithm: "", Type: hmacEnvelopeType, KeyId: "key-current"}, expected: "internal-auth algorithm is not supported"},
        {header: hmacEnvelopeHeader{Algorithm: hmacEnvelopeAlgorithm, Type: "JWT", KeyId: "key-current"}, expected: "internal-auth type is not accepted"},
        {header: hmacEnvelopeHeader{Algorithm: hmacEnvelopeAlgorithm, Type: "", KeyId: "key-current"}, expected: "internal-auth type is not accepted"},
        {header: hmacEnvelopeHeader{Algorithm: hmacEnvelopeAlgorithm, Type: hmacEnvelopeType, KeyId: "key-absent"}, expected: "internal-auth key id is not known"},
    } {
        headerBytes, _ := markedHmacTestJson(probe.header)
        payloadBytes, _ := markedHmacTestJson(hmacEnvelopeProbe())

        part0 := base64.RawURLEncoding.EncodeToString(headerBytes)
        part1 := base64.RawURLEncoding.EncodeToString(payloadBytes)
        part2 := base64.RawURLEncoding.EncodeToString(signHmacSha256(part0+"."+part1, secret))

        _, _, decodeErr := decodeHmacHeaderValue(newTestRuntime(), part0+"."+part1+"."+part2, hmacEnvelopeProbeSecrets(), minimumHmacSha256SecretLength)
        if nil == decodeErr || false == strings.Contains(decodeErr.Error(), probe.expected) {
            t.Fatalf("%#v: expected %q, got %v", probe.header, probe.expected, decodeErr)
        }
    }
}

func TestDecodeHmacHeaderValue_RefusalsBoundTheCallerChosenHeaderFields(t *testing.T) {
    long := strings.Repeat("A", 200*1024)

    for _, probe := range []struct {
        header hmacEnvelopeHeader
        field  string
    }{
        {header: hmacEnvelopeHeader{Algorithm: long, Type: hmacEnvelopeType, KeyId: "key-current"}, field: "algorithm"},
        {header: hmacEnvelopeHeader{Algorithm: hmacEnvelopeAlgorithm, Type: long, KeyId: "key-current"}, field: "type"},
        {header: hmacEnvelopeHeader{Algorithm: hmacEnvelopeAlgorithm, Type: hmacEnvelopeType, KeyId: long}, field: "keyId"},
    } {
        headerBytes, _ := markedHmacTestJson(probe.header)
        payloadBytes, _ := markedHmacTestJson(hmacEnvelopeProbe())

        part0 := base64.RawURLEncoding.EncodeToString(headerBytes)
        part1 := base64.RawURLEncoding.EncodeToString(payloadBytes)

        _, _, decodeErr := decodeHmacHeaderValue(newTestRuntime(), part0+"."+part1+".c2lnbmF0dXJl", hmacEnvelopeProbeSecrets(), minimumHmacSha256SecretLength)
        if nil == decodeErr {
            t.Fatalf("%s: expected the header refused", probe.field)
        }

        value, _ := exception.LogContext(decodeErr, exception.LogContextOptions{})[probe.field].(string)
        if 1024 < len(value) || false == strings.Contains(value, "truncated") {
            t.Fatalf("%s: expected the field bounded in the refusal, got %d bytes", probe.field, len(value))
        }
    }
}

func TestDecodeHmacHeaderValue_RefusesAnAbsentTypeAndAWrongOne(t *testing.T) {
    secret, _, _ := hmacEnvelopeProbeSecrets().Secret(hmacTestRuntime(), "key-current")

    encode := func(headerType string) string {
        headerBytes, _ := markedHmacTestJson(hmacEnvelopeHeader{Algorithm: hmacEnvelopeAlgorithm, Type: headerType, KeyId: "key-current"})
        payloadBytes, _ := markedHmacTestJson(hmacEnvelopeProbe())

        part0 := base64.RawURLEncoding.EncodeToString(headerBytes)
        part1 := base64.RawURLEncoding.EncodeToString(payloadBytes)

        return part0 + "." + part1 + "." + base64.RawURLEncoding.EncodeToString(signHmacSha256(part0+"."+part1, secret))
    }

    for _, headerType := range []string{"", "JWT"} {
        _, _, decodeErr := decodeHmacHeaderValue(newTestRuntime(), encode(headerType), hmacEnvelopeProbeSecrets(), minimumHmacSha256SecretLength)
        if nil == decodeErr || false == strings.Contains(decodeErr.Error(), "internal-auth type is not accepted") {
            t.Fatalf("expected the typ %q to be refused, got %v", headerType, decodeErr)
        }
    }
}

func TestDecodeHmacHeaderValue_RefusesASignatureOverOtherContent(t *testing.T) {
    secret, _, _ := hmacEnvelopeProbeSecrets().Secret(hmacTestRuntime(), "key-current")
    valid, _ := encodeHmacHeaderValue("key-current", hmacEnvelopeProbe(), secret)
    parts := strings.Split(valid, ".")

    tampered := hmacEnvelopeProbe()
    tampered.Path = "/admin"
    tamperedBytes, _ := markedHmacTestJson(tampered)

    _, _, decodeErr := decodeHmacHeaderValue(newTestRuntime(), parts[0]+"."+base64.RawURLEncoding.EncodeToString(tamperedBytes)+"."+parts[2], hmacEnvelopeProbeSecrets(), minimumHmacSha256SecretLength)
    if nil == decodeErr || false == strings.Contains(decodeErr.Error(), "internal-auth signature mismatch") {
        t.Fatalf("expected a signature mismatch on a swapped payload, got %v", decodeErr)
    }

    otherSecrets := NewStaticHmacSecretProvider(HmacKeyRing{
        CurrentKeyId: "key-current",
        Keys: map[string]HmacKey{
            "key-current": {Application: "billing", Secret: []byte("another-shared-secret-value-002-padded-to-the-hs256-minimum")},
        },
    })

    _, _, otherKeyErr := decodeHmacHeaderValue(newTestRuntime(), valid, otherSecrets, minimumHmacSha256SecretLength)
    if nil == otherKeyErr || false == strings.Contains(otherKeyErr.Error(), "internal-auth signature mismatch") {
        t.Fatalf("expected a signature mismatch under another secret, got %v", otherKeyErr)
    }
}

func TestHmacEnvelope_TheWireFieldOfTheApplicationIsApp(t *testing.T) {
    signer := NewHmacEnvelopeSigner(hmacTestRuntime(), hmacTestSecrets(), "wms-service", HmacEnvelopeSignerConfig{})
    headerValue, signErr := signer.Sign(newTestRuntime(), "GET", "/internal/ping", nil, SignOptions{})
    if nil != signErr {
        t.Fatalf("expected the envelope to sign, got %v", signErr)
    }

    parts := strings.Split(headerValue, ".")
    if 3 != len(parts) {
        t.Fatalf("expected three parts, got %d", len(parts))
    }

    payloadBytes, decodeErr := base64.RawURLEncoding.DecodeString(parts[1])
    if nil != decodeErr {
        t.Fatalf("expected a base64url payload, got %v", decodeErr)
    }

    payload := map[string]any{}
    if unmarshalErr := json.Unmarshal(payloadBytes, &payload); nil != unmarshalErr {
        t.Fatalf("expected a json payload, got %v", unmarshalErr)
    }

    if "wms-service" != payload["app"] {
        t.Fatalf("expected the application on the wire under app, so a third-major peer reads it, got %v", payload)
    }
}

/* every part a sender of this major writes carries the format marker */
func markedHmacTestJson(value any) ([]byte, error) {
    return exactjson.EncodeMarked(value, serializercontract.FormatMarkerKey, int(serializercontract.FormatVersionCurrent))
}
