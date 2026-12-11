package security

import (
    "fmt"
    "strings"
    "testing"
    "time"

    "github.com/precision-soft/melody/v4/bound"
    "github.com/precision-soft/melody/v4/exception"
)

const thirtyTwoByteSecret = "a-secret-of-exactly-32-bytes-ok!"

func TestNewStaticHmacSecretProvider_RefusesAShortSecretOfAnyKey(t *testing.T) {
    expectShortSecretRefusal(t, "field", "HmacKeyRing.Keys", 9, 32, "key-previous", func() {
        NewStaticHmacSecretProvider(HmacKeyRing{
            CurrentKeyId: "key-current",
            Keys: map[string]HmacKey{
                "key-current":  {Application: "wms-service", Secret: []byte("current-shared-secret-value-0001")},
                "key-previous": {Application: "wms-service", Secret: []byte("short-key")},
            },
        })
    })

    expectShortSecretRefusal(t, "field", "HmacKeyRing.Keys", 32, 48, "key-current", func() {
        NewStaticHmacSecretProvider(HmacKeyRing{
            CurrentKeyId:        "key-current",
            Keys:                map[string]HmacKey{"key-current": {Application: "wms-service", Secret: []byte(thirtyTwoByteSecret)}},
            MinimumSecretLength: bound.Of(48),
        })
    })

    expectPanicNamingField(t, "HmacKeyRing.MinimumSecretLength", func() {
        NewStaticHmacSecretProvider(HmacKeyRing{
            CurrentKeyId:        "key-current",
            Keys:                map[string]HmacKey{"key-current": {Application: "wms-service", Secret: []byte(thirtyTwoByteSecret)}},
            MinimumSecretLength: bound.Of(16),
        })
    })
}

func TestHmacTokenSource_AShortSecretOfACustomProviderVerifiesNothing(t *testing.T) {
    now := time.Now()
    envelope := hmacEnvelope{Application: "wms-service", Method: "GET", Path: "/internal", IssuedAt: now.Unix(), ExpiresAt: now.Add(30 * time.Second).Unix(), Nonce: "nonce-short", BodyHash: hashBody(nil)}

    shortSecret := []byte("short-custom-secret")
    headerValue, encodeErr := encodeHmacHeaderValue("key-custom", envelope, shortSecret)
    if nil != encodeErr {
        t.Fatalf("encode: %v", encodeErr)
    }

    source := NewHmacTokenSource(&customHmacSecretProvider{secret: shortSecret}, hmacTestApplications(), HmacTokenSourceConfig{})

    token, resolveErr := source.Resolve(testRuntime(), hmacRequest("GET", "/internal", nil, DefaultHmacHeaderName, headerValue))
    if nil != resolveErr {
        t.Fatalf("resolve: %v", resolveErr)
    }

    cause := expectUnavailableToken(t, token)

    context := exception.LogContext(cause, exception.LogContextOptions{})
    rendered := fmt.Sprintf("%v", context)
    for _, expected := range []string{"argument:secrets", "key-custom", "secretLength:19", "minimumLength:32"} {
        if false == strings.Contains(rendered, expected) {
            t.Fatalf("expected the short secret named by field, key id and length in the cause, missing %q in %s", expected, rendered)
        }
    }

    if true == strings.Contains(rendered, string(shortSecret)) {
        t.Fatalf("expected the secret never written, got %s", rendered)
    }

    longSecret := []byte(thirtyTwoByteSecret)
    envelope.Nonce = "nonce-long"
    longHeaderValue, _ := encodeHmacHeaderValue("key-custom", envelope, longSecret)
    longSource := NewHmacTokenSource(&customHmacSecretProvider{secret: longSecret}, hmacTestApplications(), HmacTokenSourceConfig{})

    longToken, _ := longSource.Resolve(testRuntime(), hmacRequest("GET", "/internal", nil, DefaultHmacHeaderName, longHeaderValue))
    if false == longToken.IsAuthenticated() {
        t.Fatalf("expected a 32-byte custom secret to verify")
    }

    raisedSource := NewHmacTokenSource(&customHmacSecretProvider{secret: longSecret}, hmacTestApplications(), HmacTokenSourceConfig{MinimumSecretLength: bound.Of(33)})
    envelope.Nonce = "nonce-raised"
    raisedHeaderValue, _ := encodeHmacHeaderValue("key-custom", envelope, longSecret)
    if raisedToken, _ := raisedSource.Resolve(testRuntime(), hmacRequest("GET", "/internal", nil, DefaultHmacHeaderName, raisedHeaderValue)); true == raisedToken.IsAuthenticated() {
        t.Fatalf("expected a raised minimum to refuse the 32-byte secret")
    }

    expectPanicNamingField(t, "HmacTokenSourceConfig.MinimumSecretLength", func() {
        NewHmacTokenSource(hmacTestSecrets(), hmacTestApplications(), HmacTokenSourceConfig{MinimumSecretLength: bound.Of(31)})
    })
}

func TestHmacEnvelopeSigner_RefusesToSignWithAShortSecret(t *testing.T) {
    expectShortSecretRefusal(t, "argument", "secrets", 19, 32, "key-custom", func() {
        NewHmacEnvelopeSigner(hmacTestRuntime(), &customHmacSecretProvider{secret: []byte("short-custom-secret")}, "wms-service", HmacEnvelopeSignerConfig{})
    })

    rotatingProvider := &customHmacSecretProvider{secret: []byte(thirtyTwoByteSecret)}
    signer := NewHmacEnvelopeSigner(hmacTestRuntime(), rotatingProvider, "wms-service", HmacEnvelopeSignerConfig{})
    rotatingProvider.secret = []byte("short-custom-secret")

    headerValue, signErr := signer.Sign(newTestRuntime(), "GET", "/internal", nil, SignOptions{})
    if "" != headerValue {
        t.Fatalf("expected nothing signed, got %q", headerValue)
    }

    refusal, isRefusal := signErr.(*exception.Error)
    if false == isRefusal || "secrets" != refusal.Context()["argument"] || "key-custom" != refusal.Context()["keyId"] || 19 != refusal.Context()["secretLength"] {
        t.Fatalf("expected the short secret refused naming the field and the key id, got %v", signErr)
    }

    longSigner := NewHmacEnvelopeSigner(hmacTestRuntime(), &customHmacSecretProvider{secret: []byte(thirtyTwoByteSecret)}, "wms-service", HmacEnvelopeSignerConfig{})
    if _, longErr := longSigner.Sign(newTestRuntime(), "GET", "/internal", nil, SignOptions{}); nil != longErr {
        t.Fatalf("expected a 32-byte secret to sign, got %v", longErr)
    }

    expectPanicNamingField(t, "HmacEnvelopeSignerConfig.MinimumSecretLength", func() {
        NewHmacEnvelopeSigner(hmacTestRuntime(), hmacTestSecrets(), "wms-service", HmacEnvelopeSignerConfig{MinimumSecretLength: bound.UnlimitedCount()})
    })
}

