package security

import (
    "bytes"
    "context"
    "encoding/base64"
    "encoding/json"
    "errors"
    "fmt"
    "io"
    nethttp "net/http"
    "net/http/httptest"
    "strings"
    "testing"
    "time"

    "github.com/precision-soft/melody/v4/bound"
    "github.com/precision-soft/melody/v4/clock"
    "github.com/precision-soft/melody/v4/config"
    configcontract "github.com/precision-soft/melody/v4/config/contract"
    "github.com/precision-soft/melody/v4/container"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/container/runtime"
    "github.com/precision-soft/melody/v4/exception"
    melodyhttp "github.com/precision-soft/melody/v4/http"
    httpcontract "github.com/precision-soft/melody/v4/http/contract"
    "github.com/precision-soft/melody/v4/internal"
    "github.com/precision-soft/melody/v4/internal/legacyv3"
    "github.com/precision-soft/melody/v4/logging"
    loggingcontract "github.com/precision-soft/melody/v4/logging/contract"
    securitycontract "github.com/precision-soft/melody/v4/security/contract"
    serializercontract "github.com/precision-soft/melody/v4/serializer/contract"
)

func hmacStrictTestSource(guard securitycontract.NonceGuard) *HmacTokenSource {
    return NewHmacTokenSource(hmacTestSecrets(), hmacTestApplications(), HmacTokenSourceConfig{
        NonceGuard: guard,
        Leeway:     strictLeeway,
    })
}

func TestHmacTokenSource_ValidEnvelopeAuthenticatesAsServiceWithActor(t *testing.T) {
    signer := NewHmacEnvelopeSigner(hmacTestRuntime(), hmacTestSecrets(), "wms-service", HmacEnvelopeSignerConfig{})
    actor := NewActor("user-7", securitycontract.ActorTypeUser, ActorConfig{Roles: []string{"ROLE_BUYER"}, Attributes: map[string]string{"tenant": "acme"}})
    body := []byte(`{"sku":"X-1"}`)

    headerValue, signErr := signer.Sign(newTestRuntime(), "POST", "/internal/orders", body, SignOptions{Actor: actor})
    if nil != signErr {
        t.Fatalf("sign: %v", signErr)
    }

    source := hmacTestSource(NewInMemoryNonceGuard(InMemoryNonceGuardConfig{}))
    token, resolveErr := source.Resolve(testRuntime(), hmacRequest("POST", "/internal/orders", body, signer.HeaderName(), headerValue))
    if nil != resolveErr {
        t.Fatalf("resolve: %v", resolveErr)
    }

    if false == token.IsAuthenticated() {
        t.Fatal("expected the service to authenticate")
    }

    if "wms-service" != token.UserIdentifier() {
        t.Fatalf("expected principal wms-service, got %q", token.UserIdentifier())
    }

    if 2 != len(token.Roles()) {
        t.Fatalf("expected service roles from the registry, got %v", token.Roles())
    }

    resolvedActor, present := ActorFromToken(token)
    if false == present || "user-7" != resolvedActor.Identifier() {
        t.Fatalf("expected the originating actor to be propagated, got present=%v", present)
    }
}

func TestHmacTokenSource_MatchingAudienceAuthenticates(t *testing.T) {
    signer := NewHmacEnvelopeSigner(hmacTestRuntime(), hmacTestSecrets(), "wms-service", HmacEnvelopeSignerConfig{Audience: "orders-service"})

    headerValue, signErr := signer.Sign(newTestRuntime(), "GET", "/internal/ping", nil, SignOptions{})
    if nil != signErr {
        t.Fatalf("sign: %v", signErr)
    }

    source := NewHmacTokenSource(hmacTestSecrets(), hmacTestApplications(), HmacTokenSourceConfig{
        NonceGuard:      NewInMemoryNonceGuard(InMemoryNonceGuardConfig{}),
        ServiceIdentity: "orders-service",
    })

    token, _ := source.Resolve(testRuntime(), hmacRequest("GET", "/internal/ping", nil, signer.HeaderName(), headerValue))
    if false == token.IsAuthenticated() {
        t.Fatal("expected an envelope addressed to this service to authenticate")
    }
}

func TestHmacTokenSource_MismatchedAudienceIsAnonymous(t *testing.T) {
    signer := NewHmacEnvelopeSigner(hmacTestRuntime(), hmacTestSecrets(), "wms-service", HmacEnvelopeSignerConfig{Audience: "billing-service"})

    headerValue, _ := signer.Sign(newTestRuntime(), "GET", "/internal/ping", nil, SignOptions{})

    source := NewHmacTokenSource(hmacTestSecrets(), hmacTestApplications(), HmacTokenSourceConfig{
        NonceGuard:      NewInMemoryNonceGuard(InMemoryNonceGuardConfig{}),
        ServiceIdentity: "orders-service",
    })

    token, _ := source.Resolve(testRuntime(), hmacRequest("GET", "/internal/ping", nil, signer.HeaderName(), headerValue))
    if true == token.IsAuthenticated() {
        t.Fatal("expected an envelope minted for another service to be rejected")
    }
}

func TestHmacTokenSource_AudienceUnenforcedWhenNoServiceIdentity(t *testing.T) {
    signer := NewHmacEnvelopeSigner(hmacTestRuntime(), hmacTestSecrets(), "wms-service", HmacEnvelopeSignerConfig{})

    headerValue, _ := signer.Sign(newTestRuntime(), "GET", "/internal/ping", nil, SignOptions{})

    source := hmacTestSource(NewInMemoryNonceGuard(InMemoryNonceGuardConfig{}))

    token, _ := source.Resolve(testRuntime(), hmacRequest("GET", "/internal/ping", nil, signer.HeaderName(), headerValue))
    if false == token.IsAuthenticated() {
        t.Fatal("expected audience enforcement to be off when no ServiceIdentity is configured")
    }
}

func TestHmacTokenSource_TamperedSignatureIsAnonymous(t *testing.T) {
    signer := NewHmacEnvelopeSigner(hmacTestRuntime(), hmacTestSecrets(), "wms-service", HmacEnvelopeSignerConfig{})

    headerValue, _ := signer.Sign(newTestRuntime(), "GET", "/internal/ping", nil, SignOptions{})
    tampered := tamperHmacPayload(headerValue)

    source := hmacTestSource(NewInMemoryNonceGuard(InMemoryNonceGuardConfig{}))
    token, _ := source.Resolve(testRuntime(), hmacRequest("GET", "/internal/ping", nil, signer.HeaderName(), tampered))

    if true == token.IsAuthenticated() {
        t.Fatal("expected a tampered envelope to be rejected")
    }
}

func TestHmacTokenSource_ExpiredEnvelopeIsAnonymous(t *testing.T) {
    signer := NewHmacEnvelopeSigner(hmacTestRuntime(), hmacTestSecrets(), "wms-service", HmacEnvelopeSignerConfig{Clock: clock.NewFrozenClock(time.Now().Add(-time.Hour))})

    headerValue, _ := signer.Sign(newTestRuntime(), "GET", "/internal/ping", nil, SignOptions{})

    source := hmacTestSource(NewInMemoryNonceGuard(InMemoryNonceGuardConfig{}))
    token, _ := source.Resolve(testRuntime(), hmacRequest("GET", "/internal/ping", nil, signer.HeaderName(), headerValue))

    if true == token.IsAuthenticated() {
        t.Fatal("expected an expired envelope to be rejected")
    }
}

func TestHmacTokenSource_ReplayedNonceIsRejected(t *testing.T) {
    signer := NewHmacEnvelopeSigner(hmacTestRuntime(), hmacTestSecrets(), "wms-service", HmacEnvelopeSignerConfig{})
    headerValue, _ := signer.Sign(newTestRuntime(), "GET", "/internal/ping", nil, SignOptions{})

    source := hmacTestSource(NewInMemoryNonceGuard(InMemoryNonceGuardConfig{}))

    first, _ := source.Resolve(testRuntime(), hmacRequest("GET", "/internal/ping", nil, signer.HeaderName(), headerValue))
    if false == first.IsAuthenticated() {
        t.Fatal("expected the first use of the envelope to authenticate")
    }

    second, _ := source.Resolve(testRuntime(), hmacRequest("GET", "/internal/ping", nil, signer.HeaderName(), headerValue))
    if true == second.IsAuthenticated() {
        t.Fatal("expected the replayed envelope to be rejected")
    }
}

func TestHmacTokenSource_UnknownApplicationIsAnonymous(t *testing.T) {
    ghostKeys := map[string]HmacKey{"key-ghost": {Application: "ghost-service", Secret: []byte("ghost-shared-secret-value-00001-padded-to-the-hs256-minimum")}}

    signer := NewHmacEnvelopeSigner(hmacTestRuntime(), NewStaticHmacSecretProvider(HmacKeyRing{CurrentKeyId: "key-ghost", Keys: ghostKeys}), "ghost-service", HmacEnvelopeSignerConfig{})
    headerValue, _ := signer.Sign(newTestRuntime(), "GET", "/internal/ping", nil, SignOptions{})

    source := NewHmacTokenSource(NewStaticHmacSecretProvider(HmacKeyRing{CurrentKeyId: "key-ghost", Keys: ghostKeys}), hmacTestApplications(), HmacTokenSourceConfig{
        NonceGuard: NewInMemoryNonceGuard(InMemoryNonceGuardConfig{}),
    })
    token, _ := source.Resolve(testRuntime(), hmacRequest("GET", "/internal/ping", nil, signer.HeaderName(), headerValue))

    if true == token.IsAuthenticated() {
        t.Fatal("expected an unregistered application to be rejected")
    }
}

func TestHmacTokenSource_CrossApplicationClaimWithValidKeyIsAnonymous(t *testing.T) {
    applications := NewStaticHmacApplicationRegistry(map[string][]string{
        "wms-service":   {"ROLE_SERVICE"},
        "admin-service": {"ROLE_ADMIN"},
    })
    source := NewHmacTokenSource(hmacTestSecrets(), applications, HmacTokenSourceConfig{NonceGuard: NewInMemoryNonceGuard(InMemoryNonceGuardConfig{})})

    forged := craftHmacHeaderValue(t, "key-current", []byte("current-shared-secret-value-0001"), "admin-service", "GET", "/internal/ping", nil)

    token, _ := source.Resolve(testRuntime(), hmacRequest("GET", "/internal/ping", nil, DefaultHmacHeaderName, forged))

    if true == token.IsAuthenticated() {
        t.Fatal("expected an envelope claiming an application its key id is not bound to be rejected")
    }
}

func craftHmacHeaderValue(t *testing.T, keyId string, secret []byte, application string, method string, path string, body []byte) string {
    t.Helper()

    nonce, nonceErr := newNonce()
    if nil != nonceErr {
        t.Fatalf("nonce: %v", nonceErr)
    }

    return craftHmacHeaderValueWithNonce(t, keyId, secret, application, method, path, body, nonce)
}

func craftHmacHeaderValueWithNonce(t *testing.T, keyId string, secret []byte, application string, method string, path string, body []byte, nonce string) string {
    t.Helper()

    now := time.Now()
    signedPath, signedQuery, _ := strings.Cut(path, "?")

    envelope := hmacEnvelope{
        Application: application,
        Method:      method,
        Path:        signedPath,
        Query:       signedQuery,
        IssuedAt:    now.Unix(),
        ExpiresAt:   now.Add(30 * time.Second).Unix(),
        Nonce:       nonce,
        BodyHash:    hashBody(body),
    }

    headerValue, encodeErr := encodeHmacHeaderValue(keyId, envelope, secret)
    if nil != encodeErr {
        t.Fatalf("encode: %v", encodeErr)
    }

    return headerValue
}

func TestHmacTokenSource_EndpointMismatchIsAnonymous(t *testing.T) {
    signer := NewHmacEnvelopeSigner(hmacTestRuntime(), hmacTestSecrets(), "wms-service", HmacEnvelopeSignerConfig{})
    headerValue, _ := signer.Sign(newTestRuntime(), "POST", "/internal/orders", nil, SignOptions{})

    source := hmacTestSource(NewInMemoryNonceGuard(InMemoryNonceGuardConfig{}))

    wrongPath, _ := source.Resolve(testRuntime(), hmacRequest("POST", "/internal/refunds", nil, signer.HeaderName(), headerValue))
    if true == wrongPath.IsAuthenticated() {
        t.Fatal("expected a path mismatch to be rejected")
    }

    wrongMethod, _ := source.Resolve(testRuntime(), hmacRequest("GET", "/internal/orders", nil, signer.HeaderName(), headerValue))
    if true == wrongMethod.IsAuthenticated() {
        t.Fatal("expected a method mismatch to be rejected")
    }
}

func TestHmacTokenSource_EndpointIsBoundToTheSpellingTheRouterRoutes(t *testing.T) {
    signer := NewHmacEnvelopeSigner(hmacTestRuntime(), hmacTestSecrets(), "wms-service", HmacEnvelopeSignerConfig{})
    source := hmacTestSource(NewInMemoryNonceGuard(InMemoryNonceGuardConfig{}))

    decodedHeader, _ := signer.Sign(newTestRuntime(), "GET", "/internal/files/a/b", nil, SignOptions{})
    crossed, _ := source.Resolve(testRuntime(), hmacRequest("GET", "/internal/files/a%2Fb", nil, signer.HeaderName(), decodedHeader))
    if true == crossed.IsAuthenticated() {
        t.Fatal("expected an envelope signed for /internal/files/a/b to be refused for the one-segment resource /internal/files/a%2Fb")
    }

    decodedBraceHeader, _ := signer.Sign(newTestRuntime(), "GET", "/internal/files/a/b{", nil, SignOptions{})
    crossedBrace, _ := source.Resolve(testRuntime(), hmacRequest("GET", "/internal/files/a%2Fb{", nil, signer.HeaderName(), decodedBraceHeader))
    if true == crossedBrace.IsAuthenticated() {
        t.Fatal("expected an envelope signed for /internal/files/a/b{ to be refused for the one-segment resource /internal/files/a%2Fb{")
    }

    routedHeader, _ := signer.Sign(newTestRuntime(), "GET", "/internal/files/a%2Fb", nil, SignOptions{})
    routed, _ := source.Resolve(testRuntime(), hmacRequest("GET", "/internal/files/a%2Fb", nil, signer.HeaderName(), routedHeader))
    if false == routed.IsAuthenticated() {
        t.Fatal("expected an envelope signed for the routed spelling /internal/files/a%2Fb to authenticate")
    }

    decodedSegmentHeader, _ := signer.Sign(newTestRuntime(), "GET", "/internal/files/café", nil, SignOptions{})
    decodedSegment, _ := source.Resolve(testRuntime(), hmacRequest("GET", "/internal/files/caf%C3%A9", nil, signer.HeaderName(), decodedSegmentHeader))
    if false == decodedSegment.IsAuthenticated() {
        t.Fatal("expected a segment that decodes to no separator to be bound by its decoded spelling, as before")
    }
}

func TestHmacTokenSource_RefusesASegmentThatDecodesToALiteralEncodedSeparator(t *testing.T) {
    signer := NewHmacEnvelopeSigner(hmacTestRuntime(), hmacTestSecrets(), "wms-service", HmacEnvelopeSignerConfig{})
    source := hmacTestSource(NewInMemoryNonceGuard(InMemoryNonceGuardConfig{}))

    routedHeader, _ := signer.Sign(newTestRuntime(), "GET", "/internal/files/a%2Fb", nil, SignOptions{})
    crossed, _ := source.Resolve(testRuntime(), hmacRequest("GET", "/internal/files/a%252Fb", nil, signer.HeaderName(), routedHeader))
    if true == crossed.IsAuthenticated() {
        t.Fatal("expected an envelope signed for the encoded separator /internal/files/a%2Fb to be refused for /internal/files/a%252Fb")
    }

    lowercaseLiteralHeader, _ := signer.Sign(newTestRuntime(), "GET", "/internal/files/a%2fb", nil, SignOptions{})
    lowercaseLiteral, _ := source.Resolve(testRuntime(), hmacRequest("GET", "/internal/files/a%252fb", nil, signer.HeaderName(), lowercaseLiteralHeader))
    if false == lowercaseLiteral.IsAuthenticated() {
        t.Fatal("expected a lowercase literal, which no encoded separator is routed as, to authenticate under its routed spelling")
    }

    literalPercentHeader, _ := signer.Sign(newTestRuntime(), "GET", "/internal/files/a%25b", nil, SignOptions{})
    literalPercent, _ := source.Resolve(testRuntime(), hmacRequest("GET", "/internal/files/a%2525b", nil, signer.HeaderName(), literalPercentHeader))
    if false == literalPercent.IsAuthenticated() {
        t.Fatal("expected a literal percent that does not spell an encoded separator to authenticate")
    }
}

func TestHmacTokenSource_BodyTamperingIsAnonymous(t *testing.T) {
    signer := NewHmacEnvelopeSigner(hmacTestRuntime(), hmacTestSecrets(), "wms-service", HmacEnvelopeSignerConfig{})
    headerValue, _ := signer.Sign(newTestRuntime(), "POST", "/internal/orders", []byte(`{"sku":"X-1"}`), SignOptions{})

    source := hmacTestSource(NewInMemoryNonceGuard(InMemoryNonceGuardConfig{}))
    token, _ := source.Resolve(
        testRuntime(),
        hmacRequest("POST", "/internal/orders", []byte(`{"sku":"X-999"}`), signer.HeaderName(), headerValue),
    )

    if true == token.IsAuthenticated() {
        t.Fatal("expected a tampered body to be rejected")
    }
}

func TestHmacTokenSource_QueryIsSignedAndMatched(t *testing.T) {
    signer := NewHmacEnvelopeSigner(hmacTestRuntime(), hmacTestSecrets(), "wms-service", HmacEnvelopeSignerConfig{})
    headerValue, _ := signer.Sign(newTestRuntime(), "GET", "/internal/orders?status=open&limit=50", nil, SignOptions{})

    source := hmacTestSource(NewInMemoryNonceGuard(InMemoryNonceGuardConfig{}))
    token, _ := source.Resolve(testRuntime(), hmacRequest("GET", "/internal/orders?status=open&limit=50", nil, signer.HeaderName(), headerValue))

    if false == token.IsAuthenticated() {
        t.Fatal("expected a request whose query matches the signed envelope to authenticate")
    }
}

func TestHmacTokenSource_QueryTamperingIsAnonymous(t *testing.T) {
    signer := NewHmacEnvelopeSigner(hmacTestRuntime(), hmacTestSecrets(), "wms-service", HmacEnvelopeSignerConfig{})
    headerValue, _ := signer.Sign(newTestRuntime(), "GET", "/internal/orders?status=open", nil, SignOptions{})

    source := hmacTestSource(NewInMemoryNonceGuard(InMemoryNonceGuardConfig{}))
    token, _ := source.Resolve(testRuntime(), hmacRequest("GET", "/internal/orders?status=all", nil, signer.HeaderName(), headerValue))

    if true == token.IsAuthenticated() {
        t.Fatal("expected a tampered query string to be rejected")
    }
}

func TestHmacTokenSource_RejectsEnvelopeTooCloseToExpiryForReplayGuard(t *testing.T) {
    source := hmacStrictTestSource(NewInMemoryNonceGuard(InMemoryNonceGuardConfig{}))

    envelope := hmacEnvelope{Nonce: "n-1", ExpiresAt: time.Now().Add(-time.Second).Unix()}

    if guardErr := source.guardNonce(testRuntime(), "key-current", envelope); nil == guardErr {
        t.Fatal("expected an envelope past its guardable window to be rejected")
    }
}

func TestHmacTokenSource_AValidlySignedEnvelopeWithoutANonceOrAnExpiryIsRefused(t *testing.T) {
    source := hmacTestSource(NewInMemoryNonceGuard(InMemoryNonceGuardConfig{}))

    withoutNonce := craftHmacHeaderValueWithNonce(t, "key-current", []byte("current-shared-secret-value-0001"), "wms-service", "GET", "/internal/ping", nil, "")

    if token, _ := source.Resolve(testRuntime(), hmacRequest("GET", "/internal/ping", nil, DefaultHmacHeaderName, withoutNonce)); true == token.IsAuthenticated() {
        t.Fatal("expected an envelope without a nonce refused, since every such envelope would share one replay key")
    }

    nonceErr := source.guardNonce(testRuntime(), "key-current", hmacEnvelope{ExpiresAt: time.Now().Add(time.Minute).Unix()})
    if nil == nonceErr || "internal-auth envelope is missing a nonce" != exception.FromError(nonceErr).Message() {
        t.Fatalf("expected the missing nonce named, got %v", nonceErr)
    }

    windowErr := source.verifyTimeWindow(hmacEnvelope{Nonce: "n-1", IssuedAt: time.Now().Unix()}, time.Now())
    if nil == windowErr || "internal-auth envelope is missing an expiry" != exception.FromError(windowErr).Message() {
        t.Fatalf("expected the missing expiry named, got %v", windowErr)
    }
}

func TestHmacTokenSource_NonceIsNamespacedAwayFromTotpGuard(t *testing.T) {
    guard := NewInMemoryNonceGuard(InMemoryNonceGuardConfig{})
    source := NewHmacTokenSource(hmacTestSecrets(), hmacTestApplications(), HmacTokenSourceConfig{NonceGuard: guard})

    totpGuardKey := "2fa:alice:000000"

    forged := craftHmacHeaderValueWithNonce(t, "key-current", []byte("current-shared-secret-value-0001"), "wms-service", "GET", "/internal/ping", nil, totpGuardKey)

    token, _ := source.Resolve(testRuntime(), hmacRequest("GET", "/internal/ping", nil, DefaultHmacHeaderName, forged))
    if false == token.IsAuthenticated() {
        t.Fatal("expected the crafted envelope to authenticate: it carries a valid key bound to the claimed application")
    }

    seen, rememberErr := guard.Remember(testRuntime(), totpGuardKey, bound.Of(time.Minute))
    if nil != rememberErr {
        t.Fatalf("remember: %v", rememberErr)
    }

    if true == seen {
        t.Fatal("expected the TOTP guard key to be unseen: the HMAC nonce must be namespaced away from the 2fa key space")
    }
}

func TestHmacTokenSource_AcceptsPreviousActiveKey(t *testing.T) {
    previousSigner := NewHmacEnvelopeSigner(hmacTestRuntime(), NewStaticHmacSecretProvider(HmacKeyRing{CurrentKeyId: "key-previous", Keys: map[string]HmacKey{"key-previous": {Application: "wms-service", Secret: []byte("previous-shared-secret-value-002")}}}), "wms-service", HmacEnvelopeSignerConfig{})
    headerValue, _ := previousSigner.Sign(newTestRuntime(), "GET", "/internal/ping", nil, SignOptions{})

    source := hmacTestSource(NewInMemoryNonceGuard(InMemoryNonceGuardConfig{}))
    token, _ := source.Resolve(testRuntime(), hmacRequest("GET", "/internal/ping", nil, previousSigner.HeaderName(), headerValue))

    if false == token.IsAuthenticated() {
        t.Fatal("expected a previous-but-active key to verify")
    }
}

func TestHmacTokenSource_RejectsUnknownKeyId(t *testing.T) {
    unknownSigner := NewHmacEnvelopeSigner(hmacTestRuntime(), NewStaticHmacSecretProvider(HmacKeyRing{CurrentKeyId: "key-retired", Keys: map[string]HmacKey{"key-retired": {Application: "wms-service", Secret: []byte("retired-shared-secret-value-0003")}}}), "wms-service", HmacEnvelopeSignerConfig{})
    headerValue, _ := unknownSigner.Sign(newTestRuntime(), "GET", "/internal/ping", nil, SignOptions{})

    source := hmacTestSource(NewInMemoryNonceGuard(InMemoryNonceGuardConfig{}))
    token, _ := source.Resolve(testRuntime(), hmacRequest("GET", "/internal/ping", nil, unknownSigner.HeaderName(), headerValue))

    if true == token.IsAuthenticated() {
        t.Fatal("expected an envelope signed with an unknown key id to be rejected")
    }
}

func TestHmacTokenSource_MissingHeaderIsAnonymousWithoutError(t *testing.T) {
    source := hmacTestSource(NewInMemoryNonceGuard(InMemoryNonceGuardConfig{}))
    token, resolveErr := source.Resolve(testRuntime(), hmacRequest("GET", "/internal/ping", nil, DefaultHmacHeaderName, ""))

    if nil != resolveErr {
        t.Fatalf("expected no error for a missing header, got %v", resolveErr)
    }

    if true == token.IsAuthenticated() {
        t.Fatal("expected a missing header to resolve to anonymous")
    }
}

func TestHmacTokenSource_RestoresBodyForDownstreamHandler(t *testing.T) {
    signer := NewHmacEnvelopeSigner(hmacTestRuntime(), hmacTestSecrets(), "wms-service", HmacEnvelopeSignerConfig{})
    body := []byte(`{"sku":"X-1"}`)
    headerValue, _ := signer.Sign(newTestRuntime(), "POST", "/internal/orders", body, SignOptions{})

    request := hmacRequest("POST", "/internal/orders", body, signer.HeaderName(), headerValue)

    source := hmacTestSource(NewInMemoryNonceGuard(InMemoryNonceGuardConfig{}))
    if _, resolveErr := source.Resolve(testRuntime(), request); nil != resolveErr {
        t.Fatalf("resolve: %v", resolveErr)
    }

    restored, readErr := io.ReadAll(request.HttpRequest().Body)
    if nil != readErr {
        t.Fatalf("read restored body: %v", readErr)
    }

    if false == bytes.Equal(body, restored) {
        t.Fatalf("expected the body to be restored for the handler, got %q", restored)
    }
}

func TestHmacTokenSource_RejectsExpiryBeyondMaxFutureExpiry(t *testing.T) {
    signer := NewHmacEnvelopeSigner(hmacTestRuntime(), hmacTestSecrets(), "wms-service", HmacEnvelopeSignerConfig{Ttl: bound.Of(time.Hour)})
    headerValue, _ := signer.Sign(newTestRuntime(), "GET", "/internal/ping", nil, SignOptions{})

    source := NewHmacTokenSource(hmacTestSecrets(), hmacTestApplications(), HmacTokenSourceConfig{
        NonceGuard:      NewInMemoryNonceGuard(InMemoryNonceGuardConfig{}),
        MaxFutureExpiry: bound.Of(time.Minute),
    })
    token, _ := source.Resolve(testRuntime(), hmacRequest("GET", "/internal/ping", nil, signer.HeaderName(), headerValue))

    if true == token.IsAuthenticated() {
        t.Fatal("expected an envelope expiring beyond the max future horizon to be rejected")
    }
}

func TestHmacTokenSource_TheDefaultHorizonIsAnHour(t *testing.T) {
    for _, probe := range []struct {
        ttl      time.Duration
        admitted bool
    }{
        {ttl: 59 * time.Minute, admitted: true},
        {ttl: 61 * time.Minute, admitted: false},
    } {
        signer := NewHmacEnvelopeSigner(hmacTestRuntime(), hmacTestSecrets(), "wms-service", HmacEnvelopeSignerConfig{Ttl: bound.Of(probe.ttl)})
        headerValue, _ := signer.Sign(newTestRuntime(), "GET", "/internal/ping", nil, SignOptions{})

        source := hmacTestSource(NewInMemoryNonceGuard(InMemoryNonceGuardConfig{}))
        token, _ := source.Resolve(testRuntime(), hmacRequest("GET", "/internal/ping", nil, signer.HeaderName(), headerValue))

        if probe.admitted != token.IsAuthenticated() {
            t.Fatalf("expected an envelope expiring %v ahead to be admitted=%t at the default horizon", probe.ttl, probe.admitted)
        }
    }
}

func TestHmacTokenSource_BodyBeforeNonceSurvivesNonceBurn(t *testing.T) {
    signer := NewHmacEnvelopeSigner(hmacTestRuntime(), hmacTestSecrets(), "wms-service", HmacEnvelopeSignerConfig{})
    body := []byte(`{"sku":"X-1"}`)
    headerValue, _ := signer.Sign(newTestRuntime(), "POST", "/internal/orders", body, SignOptions{})

    source := NewHmacTokenSource(hmacTestSecrets(), hmacTestApplications(), HmacTokenSourceConfig{
        NonceGuard:            NewInMemoryNonceGuard(InMemoryNonceGuardConfig{}),
        VerifyBodyBeforeNonce: true,
    })

    burn, _ := source.Resolve(testRuntime(), hmacRequest("POST", "/internal/orders", []byte(`{"sku":"X-999"}`), signer.HeaderName(), headerValue))
    if true == burn.IsAuthenticated() {
        t.Fatal("expected the mutated-body replay to be rejected")
    }

    genuine, _ := source.Resolve(testRuntime(), hmacRequest("POST", "/internal/orders", body, signer.HeaderName(), headerValue))
    if false == genuine.IsAuthenticated() {
        t.Fatal("expected the genuine request to authenticate after a mutated-body replay attempt")
    }
}

func TestHmacTokenSource_NonceFirstBurnDeniesGenuineRequest(t *testing.T) {
    signer := NewHmacEnvelopeSigner(hmacTestRuntime(), hmacTestSecrets(), "wms-service", HmacEnvelopeSignerConfig{})
    body := []byte(`{"sku":"X-1"}`)
    headerValue, _ := signer.Sign(newTestRuntime(), "POST", "/internal/orders", body, SignOptions{})

    source := hmacTestSource(NewInMemoryNonceGuard(InMemoryNonceGuardConfig{}))

    source.Resolve(testRuntime(), hmacRequest("POST", "/internal/orders", []byte(`{"sku":"X-999"}`), signer.HeaderName(), headerValue))

    genuine, _ := source.Resolve(testRuntime(), hmacRequest("POST", "/internal/orders", body, signer.HeaderName(), headerValue))
    if true == genuine.IsAuthenticated() {
        t.Fatal("expected the genuine request to be denied after the nonce was burned by a mutated-body replay")
    }
}

func hmacRequestUnderRoute(method string, path string, body []byte, headerName string, headerValue string, hmacCheckOrder httpcontract.HmacCheckOrder) httpcontract.Request {
    request := hmacRequest(method, path, body, headerName, headerValue)
    if httpcontract.HmacCheckOrderInherited != hmacCheckOrder {
        request.Attributes().Set(melodyhttp.RouteAttributeProtection, httpcontract.RouteProtectionConfig{HmacCheckOrder: hmacCheckOrder})
    }

    return request
}

func hmacGenuineSurvivesAMutatedReplay(t *testing.T, sourceBodyFirst bool, hmacCheckOrder httpcontract.HmacCheckOrder) bool {
    t.Helper()

    signer := NewHmacEnvelopeSigner(hmacTestRuntime(), hmacTestSecrets(), "wms-service", HmacEnvelopeSignerConfig{})
    body := []byte(`{"sku":"X-1"}`)
    headerValue, _ := signer.Sign(newTestRuntime(), "POST", "/internal/orders", body, SignOptions{})

    source := NewHmacTokenSource(hmacTestSecrets(), hmacTestApplications(), HmacTokenSourceConfig{
        NonceGuard:            NewInMemoryNonceGuard(InMemoryNonceGuardConfig{}),
        VerifyBodyBeforeNonce: sourceBodyFirst,
    })

    burn, _ := source.Resolve(testRuntime(), hmacRequestUnderRoute("POST", "/internal/orders", []byte(`{"sku":"X-999"}`), signer.HeaderName(), headerValue, hmacCheckOrder))
    if true == burn.IsAuthenticated() {
        t.Fatal("expected the mutated-body replay to be rejected")
    }

    genuine, _ := source.Resolve(testRuntime(), hmacRequestUnderRoute("POST", "/internal/orders", body, signer.HeaderName(), headerValue, hmacCheckOrder))

    return genuine.IsAuthenticated()
}

func TestHmacTokenSource_TheRoutesCheckOrderWinsInBothDirections(t *testing.T) {
    for _, testCase := range []struct {
        sourceBodyFirst bool
        hmacCheckOrder  httpcontract.HmacCheckOrder
        survives        bool
    }{
        {sourceBodyFirst: false, hmacCheckOrder: httpcontract.HmacCheckOrderBodyFirst, survives: true},
        {sourceBodyFirst: false, hmacCheckOrder: httpcontract.HmacCheckOrderNonceFirst, survives: false},
        {sourceBodyFirst: true, hmacCheckOrder: httpcontract.HmacCheckOrderBodyFirst, survives: true},
        {sourceBodyFirst: true, hmacCheckOrder: httpcontract.HmacCheckOrderNonceFirst, survives: false},
    } {
        if survives := hmacGenuineSurvivesAMutatedReplay(t, testCase.sourceBodyFirst, testCase.hmacCheckOrder); testCase.survives != survives {
            t.Fatalf("source body first %v, route %q: expected the genuine request to survive %v, got %v", testCase.sourceBodyFirst, testCase.hmacCheckOrder, testCase.survives, survives)
        }
    }
}

func TestHmacTokenSource_AnInheritedOrderIsTheSources(t *testing.T) {
    if true == hmacGenuineSurvivesAMutatedReplay(t, false, httpcontract.HmacCheckOrderInherited) {
        t.Fatal("expected a nonce-first source to keep its order on a route that inherits it")
    }

    if false == hmacGenuineSurvivesAMutatedReplay(t, true, httpcontract.HmacCheckOrderInherited) {
        t.Fatal("expected a body-first source to keep its order on a route that inherits it")
    }
}

func tamperHmacPayload(headerValue string) string {
    parts := strings.SplitN(headerValue, ".", 3)

    replacement := byte('A')
    if 'A' == parts[1][0] {
        replacement = 'B'
    }

    parts[1] = string(replacement) + parts[1][1:]

    return parts[0] + "." + parts[1] + "." + parts[2]
}

func hmacE2EFirewall(source securitycontract.TokenSource) *CompiledConfiguration {
    firewall := NewCompiledFirewall(CompiledFirewallConfig{
        Name:               "internal",
        Matcher:            &resolutionListenerTestMatcher{matches: true},
        MatcherDescription: "matcher:internal",
        TokenSource:        source,
        AccessControl:      NewAccessControl(nil),
        AccessDecisionManager: NewAccessDecisionManager(
            securitycontract.DecisionStrategyAffirmative,
            []securitycontract.Voter{NewRoleHierarchyVoter(NewRoleHierarchy(map[string][]string{}), NewRoleVoter(RoleVoterConfig{}))}, AccessDecisionManagerConfig{}),
        RoleHierarchy:               NewRoleHierarchy(map[string][]string{}),
        LoginPath:                   "/login",
        LoginHandler:                &doorLoginHandler{},
        LogoutPath:                  "/logout",
        LogoutHandler:               &doorLogoutHandler{},
        RoleHierarchySource:         SourceFirewall,
        AccessDecisionManagerSource: SourceFirewall,
        AccessControlSource:         SourceFirewall,
    })

    return NewCompiledConfiguration([]*CompiledFirewall{firewall}, nil)
}

func TestHmacTokenSource_EndToEndResolvesServiceWithActorThroughFirewall(t *testing.T) {
    secrets := NewStaticHmacSecretProvider(HmacKeyRing{CurrentKeyId: "k1", Keys: map[string]HmacKey{"k1": {Application: "wms-service", Secret: []byte("hmac-e2e-shared-secret-value-padded-to-the-hs256-minimum")}}})
    applications := NewStaticHmacApplicationRegistry(map[string][]string{"wms-service": {"ROLE_SERVICE"}})
    source := NewHmacTokenSource(secrets, applications, HmacTokenSourceConfig{NonceGuard: NewInMemoryNonceGuard(InMemoryNonceGuardConfig{})})

    signer := NewHmacEnvelopeSigner(hmacTestRuntime(), secrets, "wms-service", HmacEnvelopeSignerConfig{})
    actor := NewActor("user-7", securitycontract.ActorTypeUser, ActorConfig{Roles: []string{"ROLE_BUYER"}, Attributes: map[string]string{"tenant": "acme"}})

    headerValue, signErr := signer.Sign(newTestRuntime(), "GET", "/internal/ping", nil, SignOptions{Actor: actor})
    if nil != signErr {
        t.Fatalf("sign: %v", signErr)
    }

    kernel := newTestKernel()
    RegisterKernelSecurityResolutionListener(kernel, hmacE2EFirewall(source))

    runtimeInstance := newTestRuntime()
    request := newSecurityTestRequest("GET", "/internal/ping", map[string]string{signer.HeaderName(): headerValue}, runtimeInstance)

    if _, dispatchErr := kernel.EventDispatcher().DispatchName(runtimeInstance, "kernel.request", melodyhttp.NewKernelRequestEvent(runtimeInstance, request)); nil != dispatchErr {
        t.Fatalf("dispatch: %v", dispatchErr)
    }

    securityContext, exists := SecurityContextFromRuntime(runtimeInstance)
    if false == exists {
        t.Fatal("expected a security context on the runtime")
    }

    token := securityContext.Token()
    if false == token.IsAuthenticated() || "wms-service" != token.UserIdentifier() {
        t.Fatalf("expected the service to authenticate, got auth=%v id=%q", token.IsAuthenticated(), token.UserIdentifier())
    }

    resolvedActor, present := ActorFromToken(token)
    if false == present || "user-7" != resolvedActor.Identifier() || "acme" != resolvedActor.Attributes()["tenant"] {
        t.Fatalf("expected the originating actor to reach the security context, present=%v", present)
    }

    replayRuntime := newTestRuntime()
    replayRequest := newSecurityTestRequest("GET", "/internal/ping", map[string]string{signer.HeaderName(): headerValue}, replayRuntime)

    if _, dispatchErr := kernel.EventDispatcher().DispatchName(replayRuntime, "kernel.request", melodyhttp.NewKernelRequestEvent(replayRuntime, replayRequest)); nil != dispatchErr {
        t.Fatalf("replay dispatch: %v", dispatchErr)
    }

    replayContext, replayExists := SecurityContextFromRuntime(replayRuntime)
    if false == replayExists {
        t.Fatal("expected a security context for the replay")
    }

    if true == replayContext.Token().IsAuthenticated() {
        t.Fatal("expected the replayed envelope to resolve to an anonymous token")
    }
}

func TestHmacNonceGuardKey_ColonExtensionKeyIdsCannotCollide(t *testing.T) {
    if hmacNonceGuardKey("a", "b:nonce") == hmacNonceGuardKey("a:b", "nonce") {
        t.Fatalf("expected the guard keys of colon-extension key ids to differ")
    }

    guard := NewInMemoryNonceGuard(InMemoryNonceGuardConfig{})

    firstSeen, firstErr := guard.Remember(testRuntime(), hmacNonceGuardKey("a", "b:nonce"), bound.Of(time.Minute))
    if nil != firstErr || true == firstSeen {
        t.Fatalf("expected the first nonce to store, got seen=%t err=%v", firstSeen, firstErr)
    }

    secondSeen, secondErr := guard.Remember(testRuntime(), hmacNonceGuardKey("a:b", "nonce"), bound.Of(time.Minute))
    if nil != secondErr || true == secondSeen {
        t.Fatalf("expected key a:b's nonce to stay unburned, got seen=%t err=%v", secondSeen, secondErr)
    }
}

func TestHmacTokenSource_RejectsAnEnvelopeWithoutTheInternalAuthType(t *testing.T) {
    secret := []byte("current-shared-secret-value-0001")
    now := time.Now()

    payloadBytes, _ := json.Marshal(hmacEnvelope{
        Application: "wms-service",
        Method:      "GET",
        Path:        "/internal/ping",
        IssuedAt:    now.Unix(),
        ExpiresAt:   now.Add(30 * time.Second).Unix(),
        Nonce:       "nonce-1",
        BodyHash:    hashBody(nil),
    })

    headerBytes, _ := json.Marshal(map[string]string{"alg": "HS256", "kid": "key-current"})

    part0 := base64.RawURLEncoding.EncodeToString(headerBytes)
    part1 := base64.RawURLEncoding.EncodeToString(payloadBytes)
    signature := signHmacSha256(part0+"."+part1, secret)
    headerValue := part0 + "." + part1 + "." + base64.RawURLEncoding.EncodeToString(signature)

    source := hmacTestSource(NewInMemoryNonceGuard(InMemoryNonceGuardConfig{}))
    token, resolveErr := source.Resolve(testRuntime(), hmacRequest("GET", "/internal/ping", nil, DefaultHmacHeaderName, headerValue))
    if nil != resolveErr {
        t.Fatalf("resolve: %v", resolveErr)
    }

    if true == token.IsAuthenticated() {
        t.Fatal("a correctly signed envelope without the internal-auth typ authenticated: nothing separates the envelope from any other HS256 credential")
    }
}

func TestHmacTokenSource_ANonceGuardThatCannotAnswerIsUnavailable(t *testing.T) {
    signer := NewHmacEnvelopeSigner(hmacTestRuntime(), hmacTestSecrets(), "wms-service", HmacEnvelopeSignerConfig{})
    headerValue, signErr := signer.Sign(newTestRuntime(), "GET", "/internal/ping", nil, SignOptions{})
    if nil != signErr {
        t.Fatalf("sign: %v", signErr)
    }

    guardErr := errors.New("redis is down")
    source := hmacTestSource(&failingNonceGuard{failure: guardErr})
    runtimeInstance, logger := runtimeWithRecordingLogger()

    token, resolveErr := source.Resolve(runtimeInstance, hmacRequest("GET", "/internal/ping", nil, signer.HeaderName(), headerValue))
    if nil != resolveErr {
        t.Fatalf("resolve: %v", resolveErr)
    }

    cause := expectUnavailableToken(t, token)
    if false == errors.Is(cause, guardErr) {
        t.Fatalf("expected the guard's error in the cause chain, got %v", cause)
    }

    if 0 != len(logger.records) {
        t.Fatalf("expected no record from the source, the resolution listener files the one record, got %v", logger.records)
    }

    tampered, _ := source.Resolve(testRuntime(), hmacRequest("GET", "/internal/ping", nil, signer.HeaderName(), tamperHmacPayload(headerValue)))
    expectAnonymousToken(t, tampered)

    missing, _ := source.Resolve(testRuntime(), hmacRequest("GET", "/internal/ping", nil, signer.HeaderName(), ""))
    expectAnonymousToken(t, missing)

    replaySource := hmacTestSource(NewInMemoryNonceGuard(InMemoryNonceGuardConfig{}))
    _, _ = replaySource.Resolve(testRuntime(), hmacRequest("GET", "/internal/ping", nil, signer.HeaderName(), headerValue))
    replayed, _ := replaySource.Resolve(testRuntime(), hmacRequest("GET", "/internal/ping", nil, signer.HeaderName(), headerValue))
    expectAnonymousToken(t, replayed)
}

func TestHmacTokenSource_AFullNonceGuardIsUnavailable(t *testing.T) {
    signer := NewHmacEnvelopeSigner(hmacTestRuntime(), hmacTestSecrets(), "wms-service", HmacEnvelopeSignerConfig{})
    first, _ := signer.Sign(newTestRuntime(), "GET", "/internal/ping", nil, SignOptions{})
    second, _ := signer.Sign(newTestRuntime(), "GET", "/internal/ping", nil, SignOptions{})

    source := hmacTestSource(NewInMemoryNonceGuard(InMemoryNonceGuardConfig{MaxEntries: bound.Of(1)}))

    if token, _ := source.Resolve(testRuntime(), hmacRequest("GET", "/internal/ping", nil, signer.HeaderName(), first)); false == token.IsAuthenticated() {
        t.Fatal("expected the first envelope to authenticate while the guard has room")
    }

    token, resolveErr := source.Resolve(testRuntime(), hmacRequest("GET", "/internal/ping", nil, signer.HeaderName(), second))
    if nil != resolveErr {
        t.Fatalf("resolve: %v", resolveErr)
    }

    expectUnavailableToken(t, token)
}

func TestHmacTokenSource_ForgedEnvelopeStaysAtInfo(t *testing.T) {
    signer := NewHmacEnvelopeSigner(hmacTestRuntime(), hmacTestSecrets(), "wms-service", HmacEnvelopeSignerConfig{})
    headerValue, _ := signer.Sign(newTestRuntime(), "GET", "/internal/ping", nil, SignOptions{})

    source := hmacTestSource(NewInMemoryNonceGuard(InMemoryNonceGuardConfig{}))
    runtimeInstance, logger := runtimeWithRecordingLogger()

    token, resolveErr := source.Resolve(runtimeInstance, hmacRequest("GET", "/internal/ping", nil, signer.HeaderName(), tamperHmacPayload(headerValue)))
    if nil != resolveErr || true == token.IsAuthenticated() {
        t.Fatalf("a tampered envelope must resolve anonymous without error: authenticated=%v err=%v", token.IsAuthenticated(), resolveErr)
    }

    if 0 != len(logger.recordsAtLevel(loggingcontract.LevelError)) {
        t.Fatal("a forged envelope is routine noise and must not be filed at Error")
    }

    if 1 != len(logger.recordsAtLevel(loggingcontract.LevelInfo)) {
        t.Fatal("a forged envelope must be filed at Info")
    }
}

func TestHmacTokenSource_QueryMismatchContextCarriesNamesButNoValues(t *testing.T) {
    signer := NewHmacEnvelopeSigner(hmacTestRuntime(), hmacTestSecrets(), "wms-service", HmacEnvelopeSignerConfig{})
    headerValue, signErr := signer.Sign(newTestRuntime(), "GET", "/internal/ping?api_key=SIGNEDSECRETVALUE", nil, SignOptions{})
    if nil != signErr {
        t.Fatalf("sign: %v", signErr)
    }

    source := hmacTestSource(NewInMemoryNonceGuard(InMemoryNonceGuardConfig{}))
    runtimeInstance, logger := runtimeWithRecordingLogger()

    token, resolveErr := source.Resolve(
        runtimeInstance,
        hmacRequest("GET", "/internal/ping?api_key=PRESENTEDSECRETVALUE", nil, signer.HeaderName(), headerValue),
    )
    if nil != resolveErr || true == token.IsAuthenticated() {
        t.Fatalf("a query mismatch must resolve anonymous without error: authenticated=%v err=%v", token.IsAuthenticated(), resolveErr)
    }

    infoRecords := logger.recordsAtLevel(loggingcontract.LevelInfo)
    if 1 != len(infoRecords) {
        t.Fatalf("expected the rejection to be filed once at Info, got %d records", len(infoRecords))
    }

    rendered := fmt.Sprintf("%v", infoRecords[0].context)
    if true == strings.Contains(rendered, "SIGNEDSECRETVALUE") || true == strings.Contains(rendered, "PRESENTEDSECRETVALUE") {
        t.Fatalf("a query VALUE reached the journal: %s", rendered)
    }

    if false == strings.Contains(rendered, "api_key") {
        t.Fatalf("the parameter name is what makes the mismatch diagnosable and must survive the redaction: %s", rendered)
    }
}

func TestHmacTokenSource_TimeWindowRunsOnTheInjectedClock(t *testing.T) {
    frozen := clock.NewFrozenClock(time.Unix(1000, 0))

    signer := NewHmacEnvelopeSigner(hmacTestRuntime(), hmacTestSecrets(), "wms-service", HmacEnvelopeSignerConfig{Clock: frozen})
    headerValue, signErr := signer.Sign(newTestRuntime(), "GET", "/internal/ping", nil, SignOptions{})
    if nil != signErr {
        t.Fatalf("sign: %v", signErr)
    }

    source := NewHmacTokenSource(hmacTestSecrets(), hmacTestApplications(), HmacTokenSourceConfig{
        Clock: frozen,
    })

    token, resolveErr := source.Resolve(testRuntime(), hmacRequest("GET", "/internal/ping", nil, signer.HeaderName(), headerValue))
    if nil != resolveErr {
        t.Fatalf("resolve: %v", resolveErr)
    }

    if false == token.IsAuthenticated() {
        t.Fatal("an envelope inside its window on the injected clock was refused, so signer or source read some other clock")
    }

    frozen.Advance(time.Hour)

    lateToken, lateErr := source.Resolve(testRuntime(), hmacRequest("GET", "/internal/ping", nil, signer.HeaderName(), headerValue))
    if nil != lateErr {
        t.Fatalf("resolve: %v", lateErr)
    }

    if true == lateToken.IsAuthenticated() {
        t.Fatal("the injected clock passed the expiry and the envelope still verified, so the source read some other clock")
    }
}

func TestNewHmacTokenSource_RefusesAMaxFutureExpiryUnderASecondOrUnlimited(t *testing.T) {
    for _, maxFutureExpiry := range []bound.Duration{bound.Of(-time.Minute), bound.Of(500 * time.Millisecond), bound.UnlimitedDuration()} {
        expectPanicNamingField(t, "HmacTokenSourceConfig.MaxFutureExpiry", func() {
            NewHmacTokenSource(hmacTestSecrets(), hmacTestApplications(), HmacTokenSourceConfig{MaxFutureExpiry: maxFutureExpiry})
        })
    }
}

func TestNewHmacTokenSource_RefusesANegativeLeeway(t *testing.T) {
    expectPanicNamingField(t, "HmacTokenSourceConfig.Leeway", func() {
        NewHmacTokenSource(hmacTestSecrets(), hmacTestApplications(), HmacTokenSourceConfig{Leeway: bound.Of(-time.Second)})
    })
}

func TestNewHmacTokenSource_RefusesAnUnlimitedOrTooWideLeeway(t *testing.T) {
    expectPanicNamingField(t, "HmacTokenSourceConfig.Leeway", func() {
        NewHmacTokenSource(hmacTestSecrets(), hmacTestApplications(), HmacTokenSourceConfig{Leeway: bound.UnlimitedDuration()})
    })

    expectPanicNamingField(t, "HmacTokenSourceConfig.Leeway", func() {
        NewHmacTokenSource(hmacTestSecrets(), hmacTestApplications(), HmacTokenSourceConfig{Leeway: bound.Of(5*time.Minute + time.Nanosecond)})
    })

    NewHmacTokenSource(hmacTestSecrets(), hmacTestApplications(), HmacTokenSourceConfig{Leeway: bound.Of(5 * time.Minute)})
}

func TestHmacTokenSource_TheDefaultLeewayIsFiveSeconds(t *testing.T) {
    source := hmacTestSource(NewInMemoryNonceGuard(InMemoryNonceGuardConfig{}))

    expiry := time.Unix(1_700_000_000, 0)
    envelope := hmacEnvelope{ExpiresAt: expiry.Unix(), Nonce: "n1"}

    if timeErr := source.verifyTimeWindow(envelope, expiry.Add(5*time.Second)); nil != timeErr {
        t.Fatalf("expected an envelope 5s past its expiry accepted, got %v", timeErr)
    }

    timeErr := source.verifyTimeWindow(envelope, expiry.Add(5*time.Second+time.Nanosecond))
    if nil == timeErr || "internal-auth envelope is expired" != timeErr.Error() {
        t.Fatalf("expected an envelope just over 5s past its expiry refused, got %v", timeErr)
    }
}

func TestHmacTokenSource_TheNonceTtlCarriesTheLeeway(t *testing.T) {
    expiry := time.Unix(1_700_000_000, 0)
    frozen := clock.NewFrozenClock(expiry.Add(4 * time.Second))

    source := NewHmacTokenSource(hmacTestSecrets(), hmacTestApplications(), HmacTokenSourceConfig{
        NonceGuard: NewInMemoryNonceGuard(InMemoryNonceGuardConfig{Clock: frozen}),
        Clock:      frozen,
    })

    envelope := hmacEnvelope{ExpiresAt: expiry.Unix(), Nonce: "n1"}

    if guardErr := source.guardNonce(testRuntime(), "k1", envelope); nil != guardErr {
        t.Fatalf("expected the envelope 4s past its expiry guarded, got %v", guardErr)
    }

    replayErr := source.guardNonce(testRuntime(), "k1", envelope)
    if nil == replayErr || "internal-auth nonce has already been used" != replayErr.Error() {
        t.Fatalf("expected the replay 4s past the expiry refused as a replay, got %v", replayErr)
    }
}

func TestHmacTokenSource_TheGuardRefusesTheEnvelopeAtTheEndOfTheLeeway(t *testing.T) {
    expiry := time.Unix(1_700_000_000, 0)
    frozen := clock.NewFrozenClock(expiry.Add(5 * time.Second))

    source := NewHmacTokenSource(hmacTestSecrets(), hmacTestApplications(), HmacTokenSourceConfig{
        NonceGuard: NewInMemoryNonceGuard(InMemoryNonceGuardConfig{Clock: frozen}),
        Clock:      frozen,
    })

    guardErr := source.guardNonce(testRuntime(), "k1", hmacEnvelope{ExpiresAt: expiry.Unix(), Nonce: "n1"})
    if nil == guardErr || "internal-auth envelope is too close to expiry to guard against replay" != guardErr.Error() {
        t.Fatalf("expected the envelope at the end of the leeway refused by the guard, got %v", guardErr)
    }
}

func TestHmacTokenSource_TheTimeWindowAdmitsTheDeadlineTheNonceGuardRefuses(t *testing.T) {
    now := time.Unix(1_700_000_000, 0)
    frozen := clock.NewFrozenClock(now)

    source := NewHmacTokenSource(hmacTestSecrets(), hmacTestApplications(), HmacTokenSourceConfig{
        NonceGuard: NewInMemoryNonceGuard(InMemoryNonceGuardConfig{Clock: frozen}),
        Clock:      frozen,
        Leeway:     strictLeeway,
    })

    envelope := hmacEnvelope{ExpiresAt: now.Unix(), Nonce: "n1"}

    if timeErr := source.verifyTimeWindow(envelope, now); nil != timeErr {
        t.Fatalf("expected the deadline instant itself to stay inside the accepted window, got %v", timeErr)
    }

    guardErr := source.guardNonce(testRuntime(), "k1", envelope)
    if nil == guardErr {
        t.Fatalf("expected the nonce guard to refuse an envelope it cannot record")
    }

    if "internal-auth envelope is too close to expiry to guard against replay" != guardErr.Error() {
        t.Fatalf("unexpected refusal message: %q", guardErr.Error())
    }
}

func TestHmacTokenSource_GuardsAnEnvelopeInItsLastSecondAndRefusesItsLastMillisecond(t *testing.T) {
    expiry := time.Unix(1_700_000_000, 0)
    frozen := clock.NewFrozenClock(expiry.Add(-500 * time.Millisecond))

    source := NewHmacTokenSource(hmacTestSecrets(), hmacTestApplications(), HmacTokenSourceConfig{
        NonceGuard: NewInMemoryNonceGuard(InMemoryNonceGuardConfig{Clock: frozen}),
        Clock:      frozen,
        Leeway:     strictLeeway,
    })

    envelope := hmacEnvelope{ExpiresAt: expiry.Unix(), Nonce: "n1"}

    if guardErr := source.guardNonce(testRuntime(), "k1", envelope); nil != guardErr {
        t.Fatalf("expected an envelope 500ms before its expiry to be guarded, got %v", guardErr)
    }

    if replayErr := source.guardNonce(testRuntime(), "k1", envelope); nil == replayErr || "internal-auth nonce has already been used" != replayErr.Error() {
        t.Fatalf("expected the replay inside the last second to be refused, got %v", replayErr)
    }

    frozen.Advance(500*time.Millisecond - 500*time.Microsecond)

    edgeErr := source.guardNonce(testRuntime(), "k1", hmacEnvelope{ExpiresAt: expiry.Unix(), Nonce: "n2"})
    if nil == edgeErr || "internal-auth envelope is too close to expiry to guard against replay" != edgeErr.Error() {
        t.Fatalf("expected a residual under a millisecond refused as the envelope's own failure, got %v", edgeErr)
    }
}

func TestHmacTokenSource_AnEnvelopePastTheDeadlineIsRefusedByTheTimeWindow(t *testing.T) {
    source := hmacStrictTestSource(NewInMemoryNonceGuard(InMemoryNonceGuardConfig{}))

    now := time.Unix(1_700_000_000, 0)
    envelope := hmacEnvelope{ExpiresAt: now.Add(-time.Second).Unix(), Nonce: "n1"}

    timeErr := source.verifyTimeWindow(envelope, now)
    if nil == timeErr {
        t.Fatalf("expected an envelope a second past its deadline to be refused")
    }

    if "internal-auth envelope is expired" != timeErr.Error() {
        t.Fatalf("unexpected refusal message: %q", timeErr.Error())
    }
}

func TestHmacTokenSource_AnEnvelopeIssuedInTheFutureIsRefused(t *testing.T) {
    source := hmacTestSource(NewInMemoryNonceGuard(InMemoryNonceGuardConfig{}))

    now := time.Unix(1_700_000_000, 0)
    envelope := hmacEnvelope{
        IssuedAt:  now.Add(10 * time.Minute).Unix(),
        ExpiresAt: now.Add(20 * time.Minute).Unix(),
        Nonce:     "n1",
    }

    timeErr := source.verifyTimeWindow(envelope, now)
    if nil == timeErr {
        t.Fatalf("expected an envelope issued ten minutes in the future to be refused")
    }

    if "internal-auth envelope is not yet valid" != timeErr.Error() {
        t.Fatalf("unexpected refusal message: %q", timeErr.Error())
    }
}

func TestHmacTokenSource_AMillisecondSkewAcrossASecondBoundaryIsAccepted(t *testing.T) {
    source := hmacStrictTestSource(NewInMemoryNonceGuard(InMemoryNonceGuardConfig{}))

    boundary := time.Unix(1_700_000_000, 0)
    senderNow := boundary.Add(time.Millisecond)
    receiverNow := boundary.Add(-time.Millisecond)

    envelope := hmacEnvelope{
        IssuedAt:  senderNow.Unix(),
        ExpiresAt: senderNow.Add(30 * time.Second).Unix(),
        Nonce:     "n1",
    }

    if timeErr := source.verifyTimeWindow(envelope, receiverNow); nil != timeErr {
        t.Fatalf("expected a 2ms skew across a second boundary to be accepted, got %v", timeErr)
    }
}

func TestHmacTokenSource_AnEnvelopeIssuedMoreThanTheResolutionAheadIsRefused(t *testing.T) {
    source := hmacStrictTestSource(NewInMemoryNonceGuard(InMemoryNonceGuardConfig{}))

    now := time.Unix(1_700_000_000, 0)
    envelope := hmacEnvelope{
        IssuedAt:  now.Add(2 * time.Second).Unix(),
        ExpiresAt: now.Add(time.Minute).Unix(),
        Nonce:     "n1",
    }

    timeErr := source.verifyTimeWindow(envelope, now)
    if nil == timeErr || "internal-auth envelope is not yet valid" != timeErr.Error() {
        t.Fatalf("expected an envelope issued two seconds ahead to be refused as not yet valid, got %v", timeErr)
    }
}

func TestHmacTokenSource_TheIssuedAtToleranceIsExactlyOneSecond(t *testing.T) {
    source := hmacStrictTestSource(NewInMemoryNonceGuard(InMemoryNonceGuardConfig{}))

    now := time.Unix(1_700_000_000, 0)
    envelope := hmacEnvelope{
        IssuedAt:  now.Add(time.Second).Unix(),
        ExpiresAt: now.Add(time.Minute).Unix(),
        Nonce:     "n1",
    }

    if timeErr := source.verifyTimeWindow(envelope, now); nil != timeErr {
        t.Fatalf("expected an envelope one second ahead accepted at the start of the receiver's second, got %v", timeErr)
    }

    timeErr := source.verifyTimeWindow(envelope, now.Add(-time.Millisecond))
    if nil == timeErr || "internal-auth envelope is not yet valid" != timeErr.Error() {
        t.Fatalf("expected an envelope one second and a millisecond ahead refused, got %v", timeErr)
    }
}

func TestHmacTokenSource_TheIssuedAtToleranceDoesNotWidenTheExpiry(t *testing.T) {
    source := hmacStrictTestSource(NewInMemoryNonceGuard(InMemoryNonceGuardConfig{}))

    now := time.Unix(1_700_000_000, 0)
    envelope := hmacEnvelope{
        IssuedAt:  now.Add(-time.Minute).Unix(),
        ExpiresAt: now.Add(-time.Second).Unix(),
        Nonce:     "n1",
    }

    timeErr := source.verifyTimeWindow(envelope, now)
    if nil == timeErr || "internal-auth envelope is expired" != timeErr.Error() {
        t.Fatalf("expected an envelope a second past its expiry to be refused, got %v", timeErr)
    }
}

func TestHmacTokenSource_QueryMismatchByReorderingRendersTwoDifferentQueries(t *testing.T) {
    signer := NewHmacEnvelopeSigner(hmacTestRuntime(), hmacTestSecrets(), "wms-service", HmacEnvelopeSignerConfig{})
    headerValue, signErr := signer.Sign(newTestRuntime(), "GET", "/internal/ping?b=2&a=1", nil, SignOptions{})
    if nil != signErr {
        t.Fatalf("sign: %v", signErr)
    }

    source := hmacTestSource(NewInMemoryNonceGuard(InMemoryNonceGuardConfig{}))
    runtimeInstance, logger := runtimeWithRecordingLogger()

    token, resolveErr := source.Resolve(
        runtimeInstance,
        hmacRequest("GET", "/internal/ping?a=1&b=2", nil, signer.HeaderName(), headerValue),
    )
    if nil != resolveErr || true == token.IsAuthenticated() {
        t.Fatalf("a reordered query must resolve anonymous without error: authenticated=%v err=%v", token.IsAuthenticated(), resolveErr)
    }

    infoRecords := logger.recordsAtLevel(loggingcontract.LevelInfo)
    if 1 != len(infoRecords) {
        t.Fatalf("expected the rejection to be filed once at Info, got %d records", len(infoRecords))
    }

    signed, request := infoRecords[0].context["signed"], infoRecords[0].context["request"]
    if signed == request {
        t.Fatalf("expected the signed and the request query to render differently, both rendered %v", signed)
    }
}

func TestHmacTokenSource_AnUnknownApplicationIsJournaledByItsName(t *testing.T) {
    ghostKeys := map[string]HmacKey{"key-ghost": {Application: "ghost-service", Secret: []byte("ghost-shared-secret-value-00001-padded-to-the-hs256-minimum")}}
    signer := NewHmacEnvelopeSigner(hmacTestRuntime(), NewStaticHmacSecretProvider(HmacKeyRing{CurrentKeyId: "key-ghost", Keys: ghostKeys}), "ghost-service", HmacEnvelopeSignerConfig{})
    headerValue, _ := signer.Sign(newTestRuntime(), "GET", "/internal/ping", nil, SignOptions{})

    source := NewHmacTokenSource(NewStaticHmacSecretProvider(HmacKeyRing{CurrentKeyId: "key-ghost", Keys: ghostKeys}), hmacTestApplications(), HmacTokenSourceConfig{
        NonceGuard: NewInMemoryNonceGuard(InMemoryNonceGuardConfig{}),
    })
    runtimeInstance, logger := runtimeWithRecordingLogger()
    _, _ = source.Resolve(runtimeInstance, hmacRequest("GET", "/internal/ping", nil, signer.HeaderName(), headerValue))

    rejection := hmacRejectionContext(t, logger)
    if "internal-auth application is not known" != rejection["error"] || "ghost-service" != rejection["application"] {
        t.Fatalf("expected the rejection journaled with the application named, got %v", rejection)
    }
}

func TestHmacTokenSource_ACrossApplicationClaimIsJournaledWithBothApplications(t *testing.T) {
    secrets := hmacTestSecrets()
    source := NewHmacTokenSource(secrets, hmacTestApplications(), HmacTokenSourceConfig{NonceGuard: NewInMemoryNonceGuard(InMemoryNonceGuardConfig{})})
    secret, _, _ := secrets.Secret(hmacTestRuntime(), "key-current")
    headerValue := craftHmacHeaderValue(t, "key-current", secret, "admin-service", "GET", "/internal/ping", nil)

    runtimeInstance, logger := runtimeWithRecordingLogger()
    _, _ = source.Resolve(runtimeInstance, hmacRequest("GET", "/internal/ping", nil, DefaultHmacHeaderName, headerValue))

    rejection := hmacRejectionContext(t, logger)
    if "admin-service" != rejection["claimedApplication"] || "" == rejection["boundApplication"] {
        t.Fatalf("expected the claimed and the bound application named, got %v", rejection)
    }
}

func hmacRejectionContext(t *testing.T, logger *recordingLogger) map[string]any {
    t.Helper()

    for _, record := range logger.records {
        if "internal-auth envelope rejected" == record.message {
            return record.context
        }
    }

    t.Fatalf("expected the rejection journaled, got %v", logger.records)

    return nil
}

type recordingHmacApplicationRegistry struct {
    failure      error
    seenRuntimes []containercontract.Runtime
}

func (instance *recordingHmacApplicationRegistry) RolesForApplication(runtimeInstance containercontract.Runtime, application string) ([]string, bool, error) {
    instance.seenRuntimes = append(instance.seenRuntimes, runtimeInstance)

    if nil != instance.failure {
        return nil, false, instance.failure
    }

    return []string{"ROLE_SERVICE"}, "wms-service" == application, nil
}

func signedWithCustomProvider(t *testing.T, provider *customHmacSecretProvider) (string, string) {
    t.Helper()

    signer := NewHmacEnvelopeSigner(hmacTestRuntime(), provider, "wms-service", HmacEnvelopeSignerConfig{})
    headerValue, signErr := signer.Sign(newTestRuntime(), "GET", "/internal/ping", nil, SignOptions{})
    if nil != signErr {
        t.Fatalf("sign: %v", signErr)
    }

    return signer.HeaderName(), headerValue
}

func expectUnavailableFromFailingHmacDoor(t *testing.T, source *HmacTokenSource, headerName string, headerValue string, failure error) {
    t.Helper()

    runtimeInstance, logger := runtimeWithRecordingLogger()

    token, resolveErr := source.Resolve(runtimeInstance, hmacRequest("GET", "/internal/ping", nil, headerName, headerValue))
    if nil != resolveErr {
        t.Fatalf("resolve: %v", resolveErr)
    }

    cause := expectUnavailableToken(t, token)
    if false == errors.Is(cause, failure) || false == exception.AnswersUnavailable(cause) {
        t.Fatalf("expected the door's failure in a cause answered unavailable, got %v", cause)
    }

    if 0 != len(logger.recordsAtLevel(loggingcontract.LevelInfo)) {
        t.Fatalf("expected no rejected-envelope record, got %v", logger.records)
    }
}

func TestHmacTokenSource_AProviderThatCannotAnswerTheSecretIsTheUnavailableToken(t *testing.T) {
    provider := &customHmacSecretProvider{secret: []byte(thirtyTwoByteSecret)}
    headerName, headerValue := signedWithCustomProvider(t, provider)

    failure := errors.New("the secret manager is down")
    provider.secretErr = failure

    source := NewHmacTokenSource(provider, hmacTestApplications(), HmacTokenSourceConfig{})
    expectUnavailableFromFailingHmacDoor(t, source, headerName, headerValue, failure)
}

func TestHmacTokenSource_AProviderThatCannotAnswerApplicationForKeyIdIsTheUnavailableToken(t *testing.T) {
    provider := &customHmacSecretProvider{secret: []byte(thirtyTwoByteSecret)}
    headerName, headerValue := signedWithCustomProvider(t, provider)

    failure := errors.New("the secret manager is down")
    provider.applicationErr = failure

    source := NewHmacTokenSource(provider, hmacTestApplications(), HmacTokenSourceConfig{})
    expectUnavailableFromFailingHmacDoor(t, source, headerName, headerValue, failure)
}

func TestHmacTokenSource_AnApplicationRegistryThatCannotAnswerIsTheUnavailableToken(t *testing.T) {
    provider := &customHmacSecretProvider{secret: []byte(thirtyTwoByteSecret)}
    headerName, headerValue := signedWithCustomProvider(t, provider)

    failure := errors.New("the registry is down")
    source := NewHmacTokenSource(provider, &recordingHmacApplicationRegistry{failure: failure}, HmacTokenSourceConfig{})
    expectUnavailableFromFailingHmacDoor(t, source, headerName, headerValue, failure)
}

func TestHmacTokenSource_AnUnknownKeyIdStaysAnonymous(t *testing.T) {
    signingProvider := &customHmacSecretProvider{secret: []byte(thirtyTwoByteSecret), keyId: "key-elsewhere"}
    headerName, headerValue := signedWithCustomProvider(t, signingProvider)

    source := NewHmacTokenSource(&customHmacSecretProvider{secret: []byte(thirtyTwoByteSecret)}, hmacTestApplications(), HmacTokenSourceConfig{})

    token, resolveErr := source.Resolve(testRuntime(), hmacRequest("GET", "/internal/ping", nil, headerName, headerValue))
    if nil != resolveErr {
        t.Fatalf("resolve: %v", resolveErr)
    }

    expectAnonymousToken(t, token)
}

func TestHmacTokenSource_HandsTheProviderAndTheRegistryTheSameRequestRuntime(t *testing.T) {
    signingProvider := &customHmacSecretProvider{secret: []byte(thirtyTwoByteSecret)}
    headerName, headerValue := signedWithCustomProvider(t, signingProvider)

    provider := &customHmacSecretProvider{secret: []byte(thirtyTwoByteSecret)}
    registry := &recordingHmacApplicationRegistry{}
    source := NewHmacTokenSource(provider, registry, HmacTokenSourceConfig{})
    requestRuntime := testRuntime()

    token, resolveErr := source.Resolve(requestRuntime, hmacRequest("GET", "/internal/ping", nil, headerName, headerValue))
    if nil != resolveErr || false == token.IsAuthenticated() {
        t.Fatalf("expected the envelope to authenticate, got %v", resolveErr)
    }

    providerRuntimes := provider.runtimesSeen()
    if 2 != len(providerRuntimes) || 1 != len(registry.seenRuntimes) {
        t.Fatalf("expected the secret, the binding and the roles read once each, got %d %d", len(providerRuntimes), len(registry.seenRuntimes))
    }

    for _, seen := range providerRuntimes {
        if requestRuntime != seen {
            t.Fatalf("expected the provider handed the request runtime")
        }
    }

    if requestRuntime != registry.seenRuntimes[0] {
        t.Fatalf("expected the registry handed the request runtime")
    }
}

/* signHmacTestEnvelope signs a header and a payload spelled by hand, the way a sender of another major writes them */
func signHmacTestEnvelope(t *testing.T, header string, payload string) string {
    t.Helper()

    secret, _, _ := hmacTestSecrets().Secret(hmacTestRuntime(), "key-current")
    part0 := base64.RawURLEncoding.EncodeToString([]byte(header))
    part1 := base64.RawURLEncoding.EncodeToString([]byte(payload))

    return part0 + "." + part1 + "." + base64.RawURLEncoding.EncodeToString(signHmacSha256(part0+"."+part1, secret))
}

func hmacTestEnvelopePayload(marker string, actor string) string {
    now := time.Now()

    return fmt.Sprintf(
        `{%s"app":"wms-service","method":"GET","path":"/internal/ping","iat":%d,"exp":%d,"nonce":"envelope-nonce-%d","bodyHash":%q,"actor":%s}`,
        marker,
        now.Unix(),
        now.Add(30*time.Second).Unix(),
        now.UnixNano(),
        hashBody(nil),
        actor,
    )
}

const hmacTestThirdMajorActor = `{"Identifier":"user-7","Type":"user","Roles":["ROLE_BUYER"],"Attributes":{"tenant":"acme"},"Impersonator":{"Identifier":"admin-1","Type":"user"}}`

/* the runtime of an application whose configuration lists the format versions given */
func hmacFormatVersionRuntime(supported []serializercontract.FormatVersion) containercontract.Runtime {
    serviceContainer := container.NewContainer(container.ContainerConfig{})
    serviceContainer.MustRegister(
        config.ServiceConfig,
        func(resolver containercontract.Resolver) (configcontract.Configuration, error) {
            return formatVersionConfiguration{kernel: formatVersionKernel{supported: supported}}, nil
        },
        container.RegisterOptions{},
    )

    return runtime.NewRequest(context.Background(), serviceContainer.NewScope())
}

type formatVersionConfiguration struct {
    configcontract.Configuration
    kernel configcontract.KernelConfiguration
}

func (instance formatVersionConfiguration) Kernel() configcontract.KernelConfiguration {
    return instance.kernel
}

type formatVersionKernel struct {
    configcontract.KernelConfiguration
    supported []serializercontract.FormatVersion
}

func (instance formatVersionKernel) SupportedFormatVersions() []serializercontract.FormatVersion {
    return instance.supported
}

func TestHmacTokenSource_TranslatesTheActorOfAThirdMajorEnvelope(t *testing.T) {
    headerValue := signHmacTestEnvelope(t, `{"alg":"HS256","typ":"melody-internal","kid":"key-current"}`, hmacTestEnvelopePayload("", hmacTestThirdMajorActor))

    source := NewHmacTokenSource(hmacTestSecrets(), hmacTestApplications(), HmacTokenSourceConfig{})
    token, resolveErr := source.Resolve(hmacFormatVersionRuntime(legacyv3.DefaultSupportedFormatVersions()), hmacRequest("GET", "/internal/ping", nil, DefaultHmacHeaderName, headerValue))
    if nil != resolveErr || false == token.IsAuthenticated() {
        t.Fatalf("expected the third major's envelope to authenticate, got %v", resolveErr)
    }

    actor, hasActor := ActorFromToken(token)
    if false == hasActor || "user-7" != actor.Identifier() || "acme" != actor.Attributes()["tenant"] || 1 != len(actor.Roles()) {
        t.Fatalf("expected the third major's actor translated, got %v", actor)
    }

    impersonating, isImpersonating := actor.(securitycontract.ActorImpersonating)
    if false == isImpersonating {
        t.Fatalf("expected the translated actor to carry its impersonator, got %T", actor)
    }
    if impersonator, impersonated := impersonating.Impersonator(); false == impersonated || "admin-1" != impersonator.Identifier() {
        t.Fatalf("expected the impersonator translated, got %v %v", impersonator, impersonated)
    }
}

func TestHmacTokenSource_RefusesAThirdMajorEnvelopeWhenOnlyTheCurrentFormatIsSupported(t *testing.T) {
    source := NewHmacTokenSource(hmacTestSecrets(), hmacTestApplications(), HmacTokenSourceConfig{})
    currentOnly := hmacFormatVersionRuntime([]serializercontract.FormatVersion{serializercontract.FormatVersion4})

    for name, headerValue := range map[string]string{
        "the payload unmarked": signHmacTestEnvelope(t, `{"_melody":4,"alg":"HS256","typ":"melody-internal","kid":"key-current"}`, hmacTestEnvelopePayload("", `{"identifier":"user-7","type":"user"}`)),
        "the header unmarked":  signHmacTestEnvelope(t, `{"alg":"HS256","typ":"melody-internal","kid":"key-current"}`, hmacTestEnvelopePayload(`"_melody":4,`, `{"identifier":"user-7","type":"user"}`)),
    } {
        if _, _, decodeErr := decodeHmacHeaderValue(currentOnly, headerValue, hmacTestSecrets(), 1); false == errors.Is(decodeErr, serializercontract.ErrFormatVersionRefused) {
            t.Fatalf("%s: expected the envelope refused for its format version, got %v", name, decodeErr)
        }

        if token, resolveErr := source.Resolve(currentOnly, hmacRequest("GET", "/internal/ping", nil, DefaultHmacHeaderName, headerValue)); nil != resolveErr || true == token.IsAuthenticated() {
            t.Fatalf("%s: expected the refused envelope answered as the anonymous token, got %v", name, resolveErr)
        }
    }

    marked := signHmacTestEnvelope(t, `{"_melody":4,"alg":"HS256","typ":"melody-internal","kid":"key-current"}`, hmacTestEnvelopePayload(`"_melody":4,`, `{"identifier":"user-7","type":"user"}`))
    if token, resolveErr := source.Resolve(currentOnly, hmacRequest("GET", "/internal/ping", nil, DefaultHmacHeaderName, marked)); nil != resolveErr || false == token.IsAuthenticated() {
        t.Fatalf("expected a marked envelope admitted under the current version alone, got %v", resolveErr)
    }
}

func TestHmacTokenSource_AMarkedEnvelopeReadsNoKeySpelledInAnotherCase(t *testing.T) {
    headerValue := signHmacTestEnvelope(t, `{"_melody":4,"alg":"HS256","typ":"melody-internal","kid":"key-current"}`, hmacTestEnvelopePayload(`"_melody":4,`, hmacTestThirdMajorActor))

    source := NewHmacTokenSource(hmacTestSecrets(), hmacTestApplications(), HmacTokenSourceConfig{})
    token, resolveErr := source.Resolve(testRuntime(), hmacRequest("GET", "/internal/ping", nil, DefaultHmacHeaderName, headerValue))
    if nil == resolveErr && nil != token && true == token.IsAuthenticated() {
        if actor, hasActor := ActorFromToken(token); true == hasActor && "" != actor.Identifier() {
            t.Fatalf("expected an actor spelled in another case unread on a marked envelope, got %v", actor)
        }
    }

    otherCaseHeader := signHmacTestEnvelope(t, `{"_melody":4,"ALG":"HS256","typ":"melody-internal","kid":"key-current"}`, hmacTestEnvelopePayload(`"_melody":4,`, `{"identifier":"user-7","type":"user"}`))
    if _, _, otherCaseErr := decodeHmacHeaderValue(testRuntime(), otherCaseHeader, hmacTestSecrets(), 1); nil == otherCaseErr || false == strings.Contains(otherCaseErr.Error(), "algorithm is not supported") {
        t.Fatalf("expected an algorithm spelled under another case unread, got %v", otherCaseErr)
    }
}

func TestEncodeHmacHeaderValue_MarksTheHeaderAndTheEnvelope(t *testing.T) {
    secret, _, _ := hmacTestSecrets().Secret(hmacTestRuntime(), "key-current")
    headerValue, encodeErr := encodeHmacHeaderValue("key-current", hmacEnvelope{Application: "wms-service", Nonce: "n"}, secret)
    if nil != encodeErr {
        t.Fatalf("unexpected encode error: %v", encodeErr)
    }

    parts := strings.Split(headerValue, ".")
    for index, part := range parts[:2] {
        decoded, decodeErr := base64.RawURLEncoding.DecodeString(part)
        if nil != decodeErr || false == strings.HasPrefix(string(decoded), `{"_melody":4,`) {
            t.Fatalf("expected part %d marked with the format version, got %s %v", index, decoded, decodeErr)
        }
    }
}

func TestHmacTokenSource_IsStateless(t *testing.T) {
    if false == hmacTestSource(nil).Stateless() {
        t.Fatalf("expected the hmac source to answer stateless")
    }
}

func TestNewHmacTokenSource_RefusesANilRequiredArgumentByName(t *testing.T) {
    cases := []struct {
        name         string
        secrets      HmacSecretProvider
        applications HmacApplicationRegistry
        argument     string
    }{
        {"a nil secrets provider", nil, hmacTestApplications(), "secrets"},
        {"a nil application registry", hmacTestSecrets(), nil, "applications"},
    }

    for _, testCase := range cases {
        t.Run(testCase.name, func(t *testing.T) {
            expectPanicNamingTheArgument(t, testCase.argument, func() {
                NewHmacTokenSource(testCase.secrets, testCase.applications, HmacTokenSourceConfig{})
            })
        })
    }
}

func TestHmacTokenSource_UrlEncodedBody_HashedFromTheRawBytes_ThenStillParsable(t *testing.T) {
    signer := NewHmacEnvelopeSigner(hmacTestRuntime(), hmacTestSecrets(), "wms-service", HmacEnvelopeSignerConfig{})
    body := []byte("sku=X-1&quantity=2")

    for _, formFirst := range []bool{false, true} {
        headerValue, _ := signer.Sign(newTestRuntime(), "POST", "/internal/orders", body, SignOptions{})
        netRequest := httptest.NewRequest("POST", "/internal/orders", bytes.NewReader(body))
        netRequest.Header.Set("Content-Type", "application/x-www-form-urlencoded")
        netRequest.Header.Set(signer.HeaderName(), headerValue)
        request := melodyhttp.NewRequest(netRequest, testRuntime(), melodyhttp.RequestConfig{MaxBodyBytes: bound.Of(1024)})

        if true == formFirst {
            if _, formErr := request.Post(); nil != formErr {
                t.Fatalf("form read: %v", formErr)
            }
        }

        source := hmacTestSource(NewInMemoryNonceGuard(InMemoryNonceGuardConfig{}))
        token, _ := source.Resolve(testRuntime(), request)
        if false == token.IsAuthenticated() {
            t.Fatalf("expected the envelope verified over the raw bytes (form read first: %t)", formFirst)
        }

        postBag, formErr := request.Post()
        if nil != formErr || false == postBag.Has("sku") {
            t.Fatalf("expected the form parsable after the check (form read first: %t), got %v", formFirst, formErr)
        }
    }
}

func TestHmacTokenSource_ASignedBodyOverTheCapAnswers413(t *testing.T) {
    signer := NewHmacEnvelopeSigner(hmacTestRuntime(), hmacTestSecrets(), "wms-service", HmacEnvelopeSignerConfig{})
    body := []byte(`{"sku":"X-1","note":"over the cap"}`)
    headerValue, _ := signer.Sign(newTestRuntime(), "POST", "/internal/orders", body, SignOptions{})

    request := hmacRequest("POST", "/internal/orders", body, signer.HeaderName(), headerValue)
    request.HttpRequest().Body = nethttp.MaxBytesReader(httptest.NewRecorder(), request.HttpRequest().Body, 8)

    source := hmacTestSource(NewInMemoryNonceGuard(InMemoryNonceGuardConfig{}))
    token, resolveErr := source.Resolve(testRuntime(), request)

    if nil != token || nil == resolveErr || nethttp.StatusRequestEntityTooLarge != exception.AsHttpException(resolveErr).StatusCode() {
        t.Fatalf("expected a body over the cap refused 413, got token %v, error %v", token, resolveErr)
    }

    if false == exception.ChainIs(resolveErr, melodyhttp.ErrRequestBodyTooLarge) {
        t.Fatalf("expected the refusal to carry melodyhttp.ErrRequestBodyTooLarge, got %v", resolveErr)
    }
}

func TestNewHmacTokenSource_TypedNilNonceGuard_PanicsNamingField(t *testing.T) {
    var typedNil *InMemoryNonceGuard

    expectPanicNamingField(t, "HmacTokenSourceConfig.NonceGuard", func() {
        NewHmacTokenSource(hmacTestSecrets(), hmacTestApplications(), HmacTokenSourceConfig{NonceGuard: typedNil})
    })
}

func TestHmacTokenSource_APathMismatchFilesBothPathsBounded(t *testing.T) {
    signer := NewHmacEnvelopeSigner(hmacTestRuntime(), hmacTestSecrets(), "wms-service", HmacEnvelopeSignerConfig{})
    headerValue, signErr := signer.Sign(newTestRuntime(), "GET", "/internal/"+strings.Repeat("s", 4096), nil, SignOptions{})
    if nil != signErr {
        t.Fatalf("sign: %v", signErr)
    }

    source := hmacTestSource(NewInMemoryNonceGuard(InMemoryNonceGuardConfig{}))
    runtimeInstance, logger := runtimeWithRecordingLogger()

    _, _ = source.Resolve(runtimeInstance, hmacRequest("GET", "/internal/"+strings.Repeat("r", 4096), nil, signer.HeaderName(), headerValue))

    infoRecords := logger.recordsAtLevel(loggingcontract.LevelInfo)
    if 1 != len(infoRecords) {
        t.Fatalf("expected the rejection filed once, got %d records", len(infoRecords))
    }

    for _, key := range []string{"signed", "request"} {
        value, _ := infoRecords[0].context[key].(string)
        if false == strings.Contains(value, "...(truncated ") || internal.DiagnosticTextMaxLength+64 < len(value) {
            t.Fatalf("expected the %s path bounded, got %d bytes", key, len(value))
        }
    }
}

func TestHmacTokenSource_EveryMismatchFilesItsValuesBounded(t *testing.T) {
    long := strings.Repeat("s", 4096)

    for name, testCase := range map[string]struct {
        signerConfig  HmacEnvelopeSignerConfig
        signedMethod  string
        signedPath    string
        requestMethod string
        requestPath   string
        keys          []string
    }{
        "audience":          {signerConfig: HmacEnvelopeSignerConfig{Audience: long}, signedMethod: "GET", signedPath: "/internal/a", requestMethod: "GET", requestPath: "/internal/a", keys: []string{"signed"}},
        "method":            {signerConfig: HmacEnvelopeSignerConfig{Audience: "orders-service"}, signedMethod: "G" + long, signedPath: "/internal/a", requestMethod: "P" + long, requestPath: "/internal/a", keys: []string{"signed", "request"}},
        "encoded separator": {signerConfig: HmacEnvelopeSignerConfig{Audience: "orders-service"}, signedMethod: "GET", signedPath: "/internal/a", requestMethod: "GET", requestPath: "/internal/%252F" + long, keys: []string{"request"}},
        "path":              {signerConfig: HmacEnvelopeSignerConfig{Audience: "orders-service"}, signedMethod: "GET", signedPath: "/internal/a" + long, requestMethod: "GET", requestPath: "/internal/b" + long, keys: []string{"signed", "request"}},
        "query":             {signerConfig: HmacEnvelopeSignerConfig{Audience: "orders-service"}, signedMethod: "GET", signedPath: "/internal/a?" + strings.Repeat("q=1&", 1024), requestMethod: "GET", requestPath: "/internal/a?" + strings.Repeat("r=1&", 1024), keys: []string{"signed", "request"}},
    } {
        signer := NewHmacEnvelopeSigner(hmacTestRuntime(), hmacTestSecrets(), "wms-service", testCase.signerConfig)
        headerValue, signErr := signer.Sign(newTestRuntime(), testCase.signedMethod, testCase.signedPath, nil, SignOptions{})
        if nil != signErr {
            t.Fatalf("%s: sign: %v", name, signErr)
        }

        source := NewHmacTokenSource(hmacTestSecrets(), hmacTestApplications(), HmacTokenSourceConfig{
            NonceGuard:      NewInMemoryNonceGuard(InMemoryNonceGuardConfig{}),
            ServiceIdentity: "orders-service",
        })
        runtimeInstance, logger := runtimeWithRecordingLogger()

        _, _ = source.Resolve(runtimeInstance, hmacRequest(testCase.requestMethod, testCase.requestPath, nil, signer.HeaderName(), headerValue))

        infoRecords := logger.recordsAtLevel(loggingcontract.LevelInfo)
        if 1 != len(infoRecords) {
            t.Fatalf("%s: expected the rejection filed once, got %d records", name, len(infoRecords))
        }

        for _, key := range testCase.keys {
            value, _ := infoRecords[0].context[key].(string)
            if false == strings.Contains(value, "...(truncated ") || internal.DiagnosticTextMaxLength+64 < len(value) {
                t.Fatalf("%s: expected the %s value bounded, got %d bytes", name, key, len(value))
            }
        }
    }
}

func TestHmacTokenSource_OnlyTheDefaultNonceGuardIsCountedForTheBootWarning(t *testing.T) {
    before := internal.InMemoryHmacNonceGuardsBuilt()
    hmacTestSource(NewInMemoryNonceGuard(InMemoryNonceGuardConfig{}))
    if before != internal.InMemoryHmacNonceGuardsBuilt() {
        t.Fatalf("expected a guard of the application's own not counted")
    }

    hmacTestSource(nil)
    t.Cleanup(internal.ForgetInMemoryHmacNonceGuardBuilt)
    if before+1 != internal.InMemoryHmacNonceGuardsBuilt() {
        t.Fatalf("expected the default in-process guard counted once")
    }
}

func hmacFormatVersionRuntimeWithLogger(supported []serializercontract.FormatVersion) (containercontract.Runtime, *recordingLogger) {
    logger := &recordingLogger{}
    serviceContainer := container.NewContainer(container.ContainerConfig{})
    serviceContainer.MustRegister(
        config.ServiceConfig,
        func(resolver containercontract.Resolver) (configcontract.Configuration, error) {
            return formatVersionConfiguration{kernel: formatVersionKernel{supported: supported}}, nil
        },
        container.RegisterOptions{},
    )
    scope := serviceContainer.NewScope()
    scope.MustOverrideProtectedInstance(logging.ServiceLogger, logger, container.OverrideOptions{})

    return runtime.NewRequest(context.Background(), scope), logger
}

func hmacLegacyWarnings(logger *recordingLogger) int {
    count := 0
    for _, record := range logger.recordsAtLevel(loggingcontract.LevelWarning) {
        if serializercontract.LegacyFormatReadWarningMessage == record.message || serializercontract.LegacyFormatRefusedWarningMessage == record.message {
            count++
        }
    }

    return count
}

func TestHmacTokenSource_AnUnsignedThirdMajorHeaderWritesNoLegacyWarning(t *testing.T) {
    source := NewHmacTokenSource(hmacTestSecrets(), hmacTestApplications(), HmacTokenSourceConfig{})

    for name, header := range map[string]string{
        "unmarked":       `{}`,
        "foreign marker": `{"_melody":9}`,
    } {
        legacyv3.ForgetLegacyReadWarnings()
        runtimeInstance, logger := hmacFormatVersionRuntimeWithLogger(legacyv3.DefaultSupportedFormatVersions())
        headerValue := base64.RawURLEncoding.EncodeToString([]byte(header)) + ".x.y"

        if token, _ := source.Resolve(runtimeInstance, hmacRequest("GET", "/internal/ping", nil, DefaultHmacHeaderName, headerValue)); nil != token && true == token.IsAuthenticated() {
            t.Fatalf("%s: expected the unsigned header refused", name)
        }

        if 0 != hmacLegacyWarnings(logger) {
            t.Fatalf("%s: expected no legacy format warning for a header no key signed, got %d", name, hmacLegacyWarnings(logger))
        }
    }

    legacyv3.ForgetLegacyReadWarnings()
    runtimeInstance, logger := hmacFormatVersionRuntimeWithLogger(legacyv3.DefaultSupportedFormatVersions())
    signed := signHmacTestEnvelope(t, `{"alg":"HS256","typ":"melody-internal","kid":"key-current"}`, hmacTestEnvelopePayload(`"_melody":4,`, `{"identifier":"user-7","type":"user"}`))
    if token, resolveErr := source.Resolve(runtimeInstance, hmacRequest("GET", "/internal/ping", nil, DefaultHmacHeaderName, signed)); nil != resolveErr || false == token.IsAuthenticated() {
        t.Fatalf("expected the signed third major header admitted, got %v", resolveErr)
    }

    if 1 != hmacLegacyWarnings(logger) {
        t.Fatalf("expected the signed third major header to write the legacy read warning, got %d", hmacLegacyWarnings(logger))
    }
}

func TestHmacTokenSource_AUsedEnvelopeIsRefusedByAnInstanceWhoseClockIsBehind(t *testing.T) {
    for _, behind := range []time.Duration{0, 2 * time.Second, 20 * time.Second} {
        start := time.Date(2026, time.December, 27, 12, 0, 0, 0, time.UTC)
        guardClock := clock.NewFrozenClock(start)
        behindClock := clock.NewFrozenClock(start.Add(-behind))
        guard := NewInMemoryNonceGuard(InMemoryNonceGuardConfig{Clock: guardClock})
        first := NewHmacTokenSource(hmacTestSecrets(), hmacTestApplications(), HmacTokenSourceConfig{NonceGuard: guard, Clock: guardClock})
        second := NewHmacTokenSource(hmacTestSecrets(), hmacTestApplications(), HmacTokenSourceConfig{NonceGuard: guard, Clock: behindClock})
        signer := NewHmacEnvelopeSigner(hmacTestRuntime(), hmacTestSecrets(), "wms-service", HmacEnvelopeSignerConfig{Clock: guardClock})

        header, signErr := signer.Sign(newTestRuntime(), "GET", "/internal/ping", nil, SignOptions{})
        if nil != signErr {
            t.Fatal(signErr)
        }

        if token, _ := first.Resolve(testRuntime(), hmacRequest("GET", "/internal/ping", nil, signer.HeaderName(), header)); false == token.IsAuthenticated() {
            t.Fatal("expected the first use accepted")
        }

        for elapsed := 1; elapsed <= 90; elapsed++ {
            guardClock.Advance(time.Second)
            behindClock.Advance(time.Second)

            if token, _ := second.Resolve(testRuntime(), hmacRequest("GET", "/internal/ping", nil, signer.HeaderName(), header)); true == token.IsAuthenticated() {
                t.Fatalf("a used envelope was accepted again after %ds by a clock %s behind", elapsed, behind)
            }
        }
    }
}
