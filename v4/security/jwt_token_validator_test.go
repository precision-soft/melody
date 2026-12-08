package security

import (
    "crypto/hmac"
    "crypto/sha256"
    "crypto/x509"
    "encoding/base64"
    "encoding/json"
    "encoding/pem"
    "errors"
    "strings"
    "sync"
    "testing"
    "time"

    "github.com/precision-soft/melody/v4/bound"
    "github.com/precision-soft/melody/v4/clock"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/exception"
    securitycontract "github.com/precision-soft/melody/v4/security/contract"
)

func signJwtHs256(secret []byte, claims map[string]any) string {
    headerJson, _ := json.Marshal(map[string]any{"alg": "HS256", "typ": "JWT"})
    payloadJson, _ := json.Marshal(claims)

    signingInput := base64.RawURLEncoding.EncodeToString(headerJson) + "." + base64.RawURLEncoding.EncodeToString(payloadJson)

    mac := hmac.New(sha256.New, secret)
    mac.Write([]byte(signingInput))

    return signingInput + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func signJwtWithAlg(secret []byte, algorithm string, claims map[string]any) string {
    headerJson, _ := json.Marshal(map[string]any{"alg": algorithm, "typ": "JWT"})
    payloadJson, _ := json.Marshal(claims)

    signingInput := base64.RawURLEncoding.EncodeToString(headerJson) + "." + base64.RawURLEncoding.EncodeToString(payloadJson)

    mac := hmac.New(sha256.New, secret)
    mac.Write([]byte(signingInput))

    return signingInput + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func TestNumericClaim_ReadsEveryTimeClaimDown(t *testing.T) {
    claims := map[string]any{
        "nbf": 1700000000.4,
        "iat": 1700000000.6,
        "exp": 1700000000.9,
    }

    for _, name := range []string{"nbf", "iat", "exp"} {
        value, _, valid := numericClaim(claims, name)
        if false == valid || 1700000000 != value {
            t.Fatalf("%s must be read rounded down, got %d (valid=%v)", name, value, valid)
        }
    }
}

func TestJwtTokenValidator_FutureChecksTolerateTheClaimsOneSecondResolution(t *testing.T) {
    secret := []byte("super-secret-value-padded-to-the-hs256-minimum")

    for _, testCase := range []struct {
        name  string
        claim string
        value float64
        now   time.Time
    }{
        {name: "iat 2ms ahead across a boundary", claim: "iat", value: 1000, now: time.Unix(999, 998_000_000)},
        {name: "nbf 2ms ahead across a boundary", claim: "nbf", value: 1000, now: time.Unix(999, 998_000_000)},
        {name: "iat 800ms ahead, inside the second", claim: "iat", value: 1000, now: time.Unix(999, 200_000_000)},
        {name: "nbf 800ms ahead, inside the second", claim: "nbf", value: 1000, now: time.Unix(999, 200_000_000)},
        {name: "fractional iat 500ms in the past", claim: "iat", value: 1000.001, now: time.Unix(1000, 501_000_000)},
        {name: "fractional nbf 500ms in the past", claim: "nbf", value: 1000.001, now: time.Unix(1000, 501_000_000)},
    } {
        validator := newTestJwtValidator(secret, JwtConfig{Leeway: strictLeeway, Clock: clock.NewFrozenClock(testCase.now)})

        token := signJwtHs256(secret, map[string]any{"sub": "user-1", "exp": 5000, testCase.claim: testCase.value})
        if _, validateErr := validator.Validate(testRuntime(), token); nil != validateErr {
            t.Fatalf("%s: expected the token accepted, got %v", testCase.name, validateErr)
        }
    }
}

func TestJwtTokenValidator_TheResolutionToleranceIsOneSecondAndSparesTheExpiry(t *testing.T) {
    secret := []byte("super-secret-value-padded-to-the-hs256-minimum")
    frozen := clock.NewFrozenClock(time.Unix(998, 500_000_000))
    validator := newTestJwtValidator(secret, JwtConfig{Leeway: strictLeeway, Clock: frozen})

    for claim, expected := range map[string]string{"iat": "jwt is issued in the future", "nbf": "jwt is not yet valid"} {
        token := signJwtHs256(secret, map[string]any{"sub": "user-1", "exp": 5000, claim: 1000})

        _, validateErr := validator.Validate(testRuntime(), token)
        if nil == validateErr || expected != validateErr.Error() {
            t.Fatalf("%s 1.5s ahead: expected %q, got %v", claim, expected, validateErr)
        }
    }

    expiredValidator := newTestJwtValidator(secret, JwtConfig{Leeway: strictLeeway, Clock: clock.NewFrozenClock(time.Unix(1000, 1_000_000))})
    expiredToken := signJwtHs256(secret, map[string]any{"sub": "user-1", "exp": 1000})

    _, expiredErr := expiredValidator.Validate(testRuntime(), expiredToken)
    if nil == expiredErr || "jwt is expired" != expiredErr.Error() {
        t.Fatalf("expected a token 1ms past its exp refused, got %v", expiredErr)
    }
}

func TestJwtTokenValidator_RejectsOutOfRangeExp(t *testing.T) {
    secret := []byte("super-secret-padded-to-the-hs256-minimum")
    validator := newTestJwtValidator(secret, JwtConfig{})

    tokenString := signJwtHs256(secret, map[string]any{"sub": "user-1", "exp": 1e19})

    if _, validateErr := validator.Validate(testRuntime(), tokenString); nil == validateErr {
        t.Fatalf("expected an out-of-range exp to be rejected")
    }
}

func TestJwtTokenValidator_AcceptsValidToken(t *testing.T) {
    secret := []byte("super-secret-padded-to-the-hs256-minimum")
    validator := newTestJwtValidator(secret, JwtConfig{})

    tokenString := signJwtHs256(secret, map[string]any{
        "sub":   "user-1",
        "roles": []string{"ROLE_USER", "ROLE_PICKER"},
        "exp":   time.Now().Add(time.Hour).Unix(),
    })

    claims, validateErr := validator.Validate(testRuntime(), tokenString)
    if nil != validateErr {
        t.Fatalf("unexpected validate error: %v", validateErr)
    }

    if "user-1" != claims.UserIdentifier {
        t.Fatalf("unexpected subject: %s", claims.UserIdentifier)
    }

    if 2 != len(claims.Roles) {
        t.Fatalf("unexpected roles: %v", claims.Roles)
    }
}

func TestJwtTokenValidator_RejectsBadSignature(t *testing.T) {
    validator := newTestJwtValidator([]byte("correct-secret-padded-to-the-hs256-minimum"), JwtConfig{})

    tokenString := signJwtHs256([]byte("wrong-secret-padded-to-the-hs256-minimum"), map[string]any{
        "sub": "user-1",
        "exp": time.Now().Add(time.Hour).Unix(),
    })

    _, validateErr := validator.Validate(testRuntime(), tokenString)
    if nil == validateErr {
        t.Fatalf("expected signature mismatch error")
    }
}

func signJwtSegments(secret []byte, headerSegment string, payloadSegment string) string {
    signingInput := headerSegment + "." + payloadSegment

    mac := hmac.New(sha256.New, secret)
    mac.Write([]byte(signingInput))

    return signingInput + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func TestJwtTokenValidator_RefusesEveryMalformedStructure(t *testing.T) {
    secret := []byte("super-secret-padded-to-the-hs256-minimum")
    validator := newTestJwtValidator(secret, JwtConfig{})

    validHeader := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"HS256","typ":"JWT"}`))
    validPayload := base64.RawURLEncoding.EncodeToString([]byte(`{"sub":"user-1","exp":4102444800}`))
    notJson := base64.RawURLEncoding.EncodeToString([]byte("not json"))

    for _, probe := range []struct {
        name     string
        token    string
        expected string
    }{
        {name: "two segments", token: validHeader + "." + validPayload, expected: "jwt has an invalid structure"},
        {name: "four segments", token: signJwtSegments(secret, validHeader, validPayload) + ".extra", expected: "jwt has an invalid structure"},
        {name: "header not base64url", token: signJwtSegments(secret, "!!!", validPayload), expected: "jwt header is not valid base64url"},
        {name: "header not json", token: signJwtSegments(secret, notJson, validPayload), expected: "jwt header is not valid json"},
        {name: "signature not base64url", token: validHeader + "." + validPayload + ".!!!", expected: "jwt signature is not valid base64url"},
        {name: "payload not base64url", token: signJwtSegments(secret, validHeader, "!!!"), expected: "jwt payload is not valid base64url"},
        {name: "payload not json", token: signJwtSegments(secret, validHeader, notJson), expected: "jwt payload is not valid json"},
    } {
        _, validateErr := validator.Validate(testRuntime(), probe.token)
        if nil == validateErr || probe.expected != exception.FromError(validateErr).Message() {
            t.Fatalf("%s: expected %q, got %v", probe.name, probe.expected, validateErr)
        }
    }
}

func TestJwtTokenValidator_RejectsTokenWithoutExpByDefault(t *testing.T) {
    secret := []byte("super-secret-padded-to-the-hs256-minimum")
    validator := newTestJwtValidator(secret, JwtConfig{})

    tokenString := signJwtHs256(secret, map[string]any{"sub": "user-1"})

    _, validateErr := validator.Validate(testRuntime(), tokenString)
    if nil == validateErr {
        t.Fatalf("expected an exp claim to be required by default")
    }
}

func TestJwtTokenValidator_AllowWithoutExpiryAcceptsTokenWithoutExp(t *testing.T) {
    secret := []byte("super-secret-padded-to-the-hs256-minimum")
    validator := newTestJwtValidator(secret, JwtConfig{AllowWithoutExpiry: true})

    tokenString := signJwtHs256(secret, map[string]any{"sub": "user-1"})

    if _, validateErr := validator.Validate(testRuntime(), tokenString); nil != validateErr {
        t.Fatalf("expected a token without exp to be accepted when explicitly allowed: %v", validateErr)
    }
}

func TestJwtTokenValidator_RejectsMalformedExp(t *testing.T) {
    secret := []byte("super-secret-padded-to-the-hs256-minimum")
    validator := newTestJwtValidator(secret, JwtConfig{})

    tokenString := signJwtHs256(secret, map[string]any{"sub": "user-1", "exp": "not-a-number"})

    _, validateErr := validator.Validate(testRuntime(), tokenString)
    if nil == validateErr {
        t.Fatalf("expected rejection for a malformed exp claim")
    }
}

func TestJwtTokenValidator_AcceptsMatchingAudienceAndIssuer(t *testing.T) {
    secret := []byte("super-secret-padded-to-the-hs256-minimum")
    validator := newTestJwtValidator(secret, JwtConfig{
        Issuer:   "wms",
        Audience: "picking",
    })

    tokenString := signJwtHs256(secret, map[string]any{
        "sub": "user-1",
        "exp": time.Now().Add(time.Hour).Unix(),
        "iss": "wms",
        "aud": []string{"reporting", "picking"},
    })

    if _, validateErr := validator.Validate(testRuntime(), tokenString); nil != validateErr {
        t.Fatalf("expected token with matching aud/iss to be accepted: %v", validateErr)
    }
}

func TestJwtTokenValidator_RejectsWrongIssuer(t *testing.T) {
    secret := []byte("super-secret-padded-to-the-hs256-minimum")
    validator := newTestJwtValidator(secret, JwtConfig{Issuer: "wms"})

    tokenString := signJwtHs256(secret, map[string]any{
        "sub": "user-1",
        "exp": time.Now().Add(time.Hour).Unix(),
        "iss": "other-service",
    })

    if _, validateErr := validator.Validate(testRuntime(), tokenString); nil == validateErr {
        t.Fatalf("expected rejection for a mismatched issuer")
    }
}

func TestJwtTokenValidator_RejectsMissingAudience(t *testing.T) {
    secret := []byte("super-secret-padded-to-the-hs256-minimum")
    validator := newTestJwtValidator(secret, JwtConfig{Audience: "picking"})

    tokenString := signJwtHs256(secret, map[string]any{
        "sub": "user-1",
        "exp": time.Now().Add(time.Hour).Unix(),
        "aud": "reporting",
    })

    if _, validateErr := validator.Validate(testRuntime(), tokenString); nil == validateErr {
        t.Fatalf("expected rejection when the required audience is absent")
    }
}

func TestJwtTokenValidator_RejectsTokenIssuedInTheFuture(t *testing.T) {
    secret := []byte("super-secret-padded-to-the-hs256-minimum")
    validator := newTestJwtValidator(secret, JwtConfig{})

    tokenString := signJwtHs256(secret, map[string]any{
        "sub": "user-1",
        "exp": time.Now().Add(time.Hour).Unix(),
        "iat": time.Now().Add(time.Hour).Unix(),
    })

    if _, validateErr := validator.Validate(testRuntime(), tokenString); nil == validateErr {
        t.Fatalf("expected rejection for a token issued in the future")
    }
}

func TestJwtTokenValidator_AcceptsPastIssuedAt(t *testing.T) {
    secret := []byte("super-secret-padded-to-the-hs256-minimum")
    validator := newTestJwtValidator(secret, JwtConfig{})

    tokenString := signJwtHs256(secret, map[string]any{
        "sub": "user-1",
        "exp": time.Now().Add(time.Hour).Unix(),
        "iat": time.Now().Add(-time.Hour).Unix(),
    })

    if _, validateErr := validator.Validate(testRuntime(), tokenString); nil != validateErr {
        t.Fatalf("expected a past iat to be accepted: %v", validateErr)
    }
}

func TestJwtTokenValidator_RejectsMalformedIssuedAt(t *testing.T) {
    secret := []byte("super-secret-padded-to-the-hs256-minimum")
    validator := newTestJwtValidator(secret, JwtConfig{})

    tokenString := signJwtHs256(secret, map[string]any{
        "sub": "user-1",
        "exp": time.Now().Add(time.Hour).Unix(),
        "iat": "not-a-number",
    })

    if _, validateErr := validator.Validate(testRuntime(), tokenString); nil == validateErr {
        t.Fatalf("expected rejection for a malformed iat claim")
    }
}

func TestJwtTokenValidator_RejectsExpiredToken(t *testing.T) {
    secret := []byte("super-secret-padded-to-the-hs256-minimum")
    validator := newTestJwtValidator(secret, JwtConfig{})

    tokenString := signJwtHs256(secret, map[string]any{
        "sub": "user-1",
        "exp": time.Now().Add(-time.Hour).Unix(),
    })

    _, validateErr := validator.Validate(testRuntime(), tokenString)
    if nil == validateErr {
        t.Fatalf("expected expired token error")
    }
}

func TestJwtTokenValidator_RejectsEmptySubject(t *testing.T) {
    secret := []byte("super-secret-padded-to-the-hs256-minimum")
    validator := newTestJwtValidator(secret, JwtConfig{AllowWithoutExpiry: true})

    cases := map[string]map[string]any{
        "absent subject":     {"roles": []any{"ROLE_USER"}},
        "empty subject":      {"sub": "", "roles": []any{"ROLE_USER"}},
        "non-string subject": {"sub": 12345},
    }

    for name, claims := range cases {
        t.Run(name, func(t *testing.T) {
            tokenString := signJwtHs256(secret, claims)

            if _, validateErr := validator.Validate(testRuntime(), tokenString); nil == validateErr {
                t.Fatalf("expected rejection for a token with no usable subject")
            }
        })
    }
}

func TestJwtTokenValidator_AllowFutureIssuedAtAcceptsAFutureIssuedAt(t *testing.T) {
    secret := []byte("super-secret-padded-to-the-hs256-minimum")
    validator := newTestJwtValidator(secret, JwtConfig{AllowFutureIssuedAt: true})

    future := time.Now().Add(1 * time.Hour).Unix()
    tokenString := signJwtHs256(secret, map[string]any{"sub": "user-1", "exp": float64(future + 3600), "iat": float64(future)})

    if _, validateErr := validator.Validate(testRuntime(), tokenString); nil != validateErr {
        t.Fatalf("expected a future iat to be accepted through the door: %v", validateErr)
    }
}

func TestJwtTokenValidator_ZeroConfigRefusesAFutureIssuedAt(t *testing.T) {
    secret := []byte("super-secret-padded-to-the-hs256-minimum")
    validator := newTestJwtValidator(secret, JwtConfig{})

    future := time.Now().Add(1 * time.Hour).Unix()
    tokenString := signJwtHs256(secret, map[string]any{"sub": "user-1", "exp": float64(future + 3600), "iat": float64(future)})

    if _, validateErr := validator.Validate(testRuntime(), tokenString); nil == validateErr || false == strings.Contains(validateErr.Error(), "jwt is issued in the future") {
        t.Fatalf("expected a future iat refused by default, got %v", validateErr)
    }
}

func TestJwtTokenValidator_RejectsNoneAlgorithm(t *testing.T) {
    secret := []byte("super-secret-value-padded-to-the-hs256-minimum")
    validator := newTestJwtValidator(secret, JwtConfig{})

    tokenString := signJwtWithAlg(secret, "none", map[string]any{"sub": "user-1", "exp": time.Now().Add(time.Hour).Unix()})

    if _, validateErr := validator.Validate(testRuntime(), tokenString); nil == validateErr {
        t.Fatalf("expected alg=none to be rejected")
    }
}

func TestJwtTokenValidator_ARefusedAlgorithmIsBoundedInTheRefusal(t *testing.T) {
    secret := []byte("super-secret-value-padded-to-the-hs256-minimum")
    validator := newTestJwtValidator(secret, JwtConfig{})

    tokenString := signJwtWithAlg(secret, strings.Repeat("A", 200*1024), map[string]any{"sub": "user-1", "exp": time.Now().Add(time.Hour).Unix()})

    _, validateErr := validator.Validate(testRuntime(), tokenString)
    if nil == validateErr {
        t.Fatal("expected the algorithm refused")
    }

    algorithm, _ := exception.LogContext(validateErr, exception.LogContextOptions{})["algorithm"].(string)
    if 1024 < len(algorithm) || false == strings.Contains(algorithm, "truncated") {
        t.Fatalf("expected the algorithm bounded in the refusal, got %d bytes", len(algorithm))
    }
}

func TestJwtTokenValidator_ARefusedTypeIsBoundedInTheRefusal(t *testing.T) {
    secret := []byte("super-secret-value-padded-to-the-hs256-minimum")
    validator := newTestJwtValidator(secret, JwtConfig{})

    headerJson, _ := json.Marshal(map[string]any{"alg": "HS256", "typ": strings.Repeat("T", 200*1024)})
    claimsJson, _ := json.Marshal(map[string]any{"sub": "user-1", "exp": time.Now().Add(time.Hour).Unix()})
    tokenString := base64.RawURLEncoding.EncodeToString(headerJson) + "." + base64.RawURLEncoding.EncodeToString(claimsJson) + ".c2lnbmF0dXJl"

    _, validateErr := validator.Validate(testRuntime(), tokenString)
    if nil == validateErr {
        t.Fatal("expected the type refused")
    }

    typeValue, _ := exception.LogContext(validateErr, exception.LogContextOptions{})["type"].(string)
    if 1024 < len(typeValue) || false == strings.Contains(typeValue, "truncated") {
        t.Fatalf("expected the type bounded in the refusal, got %d bytes", len(typeValue))
    }
}

func TestJwtTokenValidator_RejectsRsaAlgorithm(t *testing.T) {
    secret := []byte("super-secret-value-padded-to-the-hs256-minimum")
    validator := newTestJwtValidator(secret, JwtConfig{})

    tokenString := signJwtWithAlg(secret, "RS256", map[string]any{"sub": "user-1", "exp": time.Now().Add(time.Hour).Unix()})

    if _, validateErr := validator.Validate(testRuntime(), tokenString); nil == validateErr {
        t.Fatalf("expected alg=RS256 to be rejected")
    }
}

func TestJwtTokenValidator_ADeclaredLeewayAcceptsWhatTheDefaultRefuses(t *testing.T) {
    secret := []byte("super-secret-value-padded-to-the-hs256-minimum")
    frozen := clock.NewFrozenClock(time.Unix(1000, 0))

    for name, claims := range map[string]map[string]any{
        "exp": {"sub": "user-1", "exp": 993},
        "nbf": {"sub": "user-1", "exp": 5000, "nbf": 1007},
    } {
        tokenString := signJwtHs256(secret, claims)

        declared := newTestJwtValidator(secret, JwtConfig{Leeway: bound.Of(10 * time.Second), Clock: frozen})
        if _, validateErr := declared.Validate(testRuntime(), tokenString); nil != validateErr {
            t.Fatalf("%s: expected a token 7s off accepted under a 10s leeway: %v", name, validateErr)
        }

        byDefault := newTestJwtValidator(secret, JwtConfig{Clock: frozen})
        if _, validateErr := byDefault.Validate(testRuntime(), tokenString); nil == validateErr {
            t.Fatalf("%s: expected a token 7s off refused under the default leeway", name)
        }
    }
}

func TestJwtTokenValidator_WithoutAStoreTheFutureIssuedAtToleratesTheLeeway(t *testing.T) {
    secret := []byte("secret-padded-to-the-hs256-minimum")
    validator := newTestJwtValidator(secret, JwtConfig{Clock: clock.NewFrozenClock(time.Unix(1000, 0))})

    admitted := signJwtHs256(secret, map[string]any{"sub": "alice", "iat": 1006, "exp": 5000})
    if _, validateErr := validator.Validate(testRuntime(), admitted); nil != validateErr {
        t.Fatalf("expected an iat inside the leeway and the claim's second accepted, got %v", validateErr)
    }

    refused := signJwtHs256(secret, map[string]any{"sub": "alice", "iat": 1007, "exp": 5000})
    if _, validateErr := validator.Validate(testRuntime(), refused); nil == validateErr || "jwt is issued in the future" != validateErr.Error() {
        t.Fatalf("expected an iat past the leeway and the claim's second refused, got %v", validateErr)
    }
}

func TestJwtTokenValidator_PopulatesScopeClaim(t *testing.T) {
    secret := []byte("super-secret-value-padded-to-the-hs256-minimum")
    validator := newTestJwtValidator(secret, JwtConfig{ScopeClaim: "scope"})

    tokenString := signJwtHs256(secret, map[string]any{
        "sub":   "user-1",
        "exp":   time.Now().Add(time.Hour).Unix(),
        "scope": map[string]any{"tenant": "acme"},
    })

    claims, validateErr := validator.Validate(testRuntime(), tokenString)
    if nil != validateErr {
        t.Fatalf("validate: %v", validateErr)
    }

    if "acme" != claims.Scope["tenant"] {
        t.Fatalf("expected scope claim to be populated, got %v", claims.Scope)
    }
}

type revocationGenerationStoreStub struct {
    mutex       sync.Mutex
    generations map[string]uint64
    failure     error
    askedUser   string
    askedDevice string
}

func (instance *revocationGenerationStoreStub) RevokeAll(
    _ containercontract.Runtime,
    userIdentifier string,
    options securitycontract.RevocationOptions,
) (securitycontract.RevocationGeneration, error) {
    instance.mutex.Lock()
    if nil == instance.generations {
        instance.generations = map[string]uint64{}
    }

    instance.generations[userIdentifier+"|"+options.DeviceIdentifier] += 1
    instance.mutex.Unlock()

    return instance.RevocationGeneration(nil, userIdentifier, options)
}

func (instance *revocationGenerationStoreStub) RevocationGeneration(
    _ containercontract.Runtime,
    userIdentifier string,
    options securitycontract.RevocationOptions,
) (securitycontract.RevocationGeneration, error) {
    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    instance.askedUser = userIdentifier
    instance.askedDevice = options.DeviceIdentifier

    if nil != instance.failure {
        return securitycontract.RevocationGeneration{}, instance.failure
    }

    generation := securitycontract.RevocationGeneration{User: instance.generations[userIdentifier+"|"], Incarnation: "stub-incarnation"}
    if "" != options.DeviceIdentifier {
        generation.Device = instance.generations[userIdentifier+"|"+options.DeviceIdentifier]
    }

    return generation, nil
}

/* the claim JwtIssuer writes from a generation */
func generationClaim(generation securitycontract.RevocationGeneration) map[string]any {
    return map[string]any{"user": generation.User, "device": generation.Device, "incarnation": generation.Incarnation}
}

/* signs what JwtIssuer would issue for the subject and device after reading the store's generation */
func signGenerationJwt(t *testing.T, secret []byte, store *revocationGenerationStoreStub, subject string, device string, issuedAt int64) string {
    t.Helper()

    generation, readErr := store.RevocationGeneration(nil, subject, securitycontract.RevocationOptions{DeviceIdentifier: device})
    if nil != readErr {
        t.Fatalf("read the generation: %v", readErr)
    }

    claims := map[string]any{"sub": subject, "iat": issuedAt, "exp": issuedAt + 3600, JwtClaimRevocationGeneration: generationClaim(generation)}
    if "" != device {
        claims["device_id"] = device
    }

    return signJwtHs256(secret, claims)
}

func TestJwtTokenValidator_ATokenIssuedInTheSecondOfARevokeAllAfterItIsHonouredAndOneBeforeItIsNot(t *testing.T) {
    secret := []byte("secret-padded-to-the-hs256-minimum")
    store := &revocationGenerationStoreStub{}
    validator := newTestJwtValidator(secret, JwtConfig{DeviceClaim: "device_id", RevocationGenerationStore: store, Clock: clock.NewFrozenClock(time.Unix(1000, 0))})

    before := signGenerationJwt(t, secret, store, "alice", "", 1000)
    if _, validateErr := validator.Validate(testRuntime(), before); nil != validateErr {
        t.Fatalf("expected the token accepted before the revoke-all, got %v", validateErr)
    }

    store.RevokeAll(nil, "alice", securitycontract.RevocationOptions{})

    if _, validateErr := validator.Validate(testRuntime(), before); nil == validateErr || "jwt was issued under a revoked generation" != validateErr.Error() || true == exception.IsInfrastructureFailure(validateErr) {
        t.Fatalf("expected the token issued before the revoke-all refused unmarked, got %v", validateErr)
    }

    after := signGenerationJwt(t, secret, store, "alice", "", 1000)
    if _, validateErr := validator.Validate(testRuntime(), after); nil != validateErr {
        t.Fatalf("expected a token issued right after the revoke-all accepted, got %v", validateErr)
    }

    ahead := signGenerationJwt(t, secret, store, "alice", "", 1001)
    store.RevokeAll(nil, "alice", securitycontract.RevocationOptions{})
    if _, validateErr := validator.Validate(testRuntime(), ahead); nil == validateErr {
        t.Fatalf("expected a token an ahead issuer stamped before the revoke-all refused")
    }
}

func TestJwtTokenValidator_ADeviceRevokeAllSparesAnotherDeviceAndReadsTheTokensOwn(t *testing.T) {
    secret := []byte("secret-padded-to-the-hs256-minimum")
    store := &revocationGenerationStoreStub{}
    validator := newTestJwtValidator(secret, JwtConfig{DeviceClaim: "device_id", RevocationGenerationStore: store, Clock: clock.NewFrozenClock(time.Unix(1000, 0))})

    phone := signGenerationJwt(t, secret, store, "alice", "phone", 1000)
    laptop := signGenerationJwt(t, secret, store, "alice", "laptop", 1000)

    store.RevokeAll(nil, "alice", securitycontract.RevocationOptions{DeviceIdentifier: "phone"})

    if _, validateErr := validator.Validate(testRuntime(), phone); nil == validateErr {
        t.Fatalf("expected the revoked device's token refused")
    }

    if "alice" != store.askedUser || "phone" != store.askedDevice {
        t.Fatalf("expected the store asked for the token's user and device, got %q %q", store.askedUser, store.askedDevice)
    }

    if _, validateErr := validator.Validate(testRuntime(), laptop); nil != validateErr {
        t.Fatalf("expected another device's token accepted, got %v", validateErr)
    }
}

func TestJwtTokenValidator_ATokenCarryingADeviceGenerationUnderNoDeviceClaimIsRefusedNamingIt(t *testing.T) {
    secret := []byte("secret-padded-to-the-hs256-minimum")
    store := &revocationGenerationStoreStub{}
    validator := newTestJwtValidator(secret, JwtConfig{RevocationGenerationStore: store, Clock: clock.NewFrozenClock(time.Unix(1000, 0))})

    store.RevokeAll(nil, "alice", securitycontract.RevocationOptions{DeviceIdentifier: "phone"})
    phone := signGenerationJwt(t, secret, store, "alice", "phone", 1000)

    _, validateErr := validator.Validate(testRuntime(), phone)
    if nil == validateErr || false == strings.Contains(validateErr.Error(), "reads no device") {
        t.Fatalf("expected the device generation refused naming the missing device read, got %v", validateErr)
    }
}

func TestJwtTokenValidator_ADeviceFoldPastTheStoreBoundRevokesTheUsersTokens(t *testing.T) {
    secret := []byte("secret-padded-to-the-hs256-minimum")
    store := NewInMemoryTokenStore(InMemoryTokenStoreConfig{MaxDeviceGenerations: bound.Of(1)})
    validator := newTestJwtValidator(secret, JwtConfig{DeviceClaim: "device_id", RevocationGenerationStore: store, Clock: clock.NewFrozenClock(time.Unix(1000, 0))})

    sign := func(device string) string {
        generation, readErr := store.RevocationGeneration(testRuntime(), "alice", securitycontract.RevocationOptions{DeviceIdentifier: device})
        if nil != readErr {
            t.Fatalf("read the generation: %v", readErr)
        }

        return signJwtHs256(secret, map[string]any{"sub": "alice", "device_id": device, "iat": 1000, "exp": 4600, JwtClaimRevocationGeneration: generationClaim(generation)})
    }

    if _, revokeErr := store.RevokeAll(testRuntime(), "alice", securitycontract.RevocationOptions{DeviceIdentifier: "phone"}); nil != revokeErr {
        t.Fatalf("RevokeAll: %v", revokeErr)
    }

    phone := sign("phone")
    laptop := sign("laptop")
    if _, validateErr := validator.Validate(testRuntime(), phone); nil != validateErr {
        t.Fatalf("expected the phone token accepted before the fold, got %v", validateErr)
    }

    if _, revokeErr := store.RevokeAll(testRuntime(), "alice", securitycontract.RevocationOptions{DeviceIdentifier: "tablet"}); nil != revokeErr {
        t.Fatalf("RevokeAll: %v", revokeErr)
    }

    for name, token := range map[string]string{"phone": phone, "laptop": laptop} {
        if _, validateErr := validator.Validate(testRuntime(), token); nil == validateErr {
            t.Fatalf("expected the %s token refused after the fold", name)
        }
    }

    if _, validateErr := validator.Validate(testRuntime(), sign("phone")); nil != validateErr {
        t.Fatalf("expected a phone token issued after the fold accepted, got %v", validateErr)
    }
}

func TestJwtTokenValidator_ATokenStampedUnderAnotherIncarnationIsRefusedThoughItsCountersMatch(t *testing.T) {
    secret := []byte("secret-padded-to-the-hs256-minimum")
    previousProcess := NewInMemoryTokenStore(InMemoryTokenStoreConfig{})

    stamped, readErr := previousProcess.RevocationGeneration(testRuntime(), "alice", securitycontract.RevocationOptions{})
    if nil != readErr {
        t.Fatalf("read the generation: %v", readErr)
    }

    token := signJwtHs256(secret, map[string]any{"sub": "alice", "iat": 1000, "exp": 4600, JwtClaimRevocationGeneration: generationClaim(stamped)})

    if _, validateErr := newTestJwtValidator(secret, JwtConfig{RevocationGenerationStore: previousProcess, Clock: clock.NewFrozenClock(time.Unix(1000, 0))}).Validate(testRuntime(), token); nil != validateErr {
        t.Fatalf("expected the token accepted by the store that stamped it, got %v", validateErr)
    }

    if _, revokeErr := previousProcess.RevokeAll(testRuntime(), "alice", securitycontract.RevocationOptions{}); nil != revokeErr {
        t.Fatalf("RevokeAll: %v", revokeErr)
    }

    restarted := NewInMemoryTokenStore(InMemoryTokenStoreConfig{})
    current, _ := restarted.RevocationGeneration(testRuntime(), "alice", securitycontract.RevocationOptions{})
    if current.User != stamped.User || current.Device != stamped.Device || "" == current.Incarnation || current.Incarnation == stamped.Incarnation {
        t.Fatalf("expected the restarted store at the same counters under another incarnation, got %+v against %+v", current, stamped)
    }

    _, validateErr := newTestJwtValidator(secret, JwtConfig{RevocationGenerationStore: restarted, Clock: clock.NewFrozenClock(time.Unix(1000, 0))}).Validate(testRuntime(), token)
    if nil == validateErr || "jwt was issued under a revoked generation" != validateErr.Error() {
        t.Fatalf("expected the token stamped by the previous process refused, got %v", validateErr)
    }
}

func TestJwtTokenValidator_UnderAStoreAnAbsentOrMalformedGenerationClaimIsRefused(t *testing.T) {
    secret := []byte("secret-padded-to-the-hs256-minimum")
    store := &revocationGenerationStoreStub{}
    validator := newTestJwtValidator(secret, JwtConfig{RevocationGenerationStore: store, Clock: clock.NewFrozenClock(time.Unix(1000, 0))})

    for name, generation := range map[string]any{
        "absent":           nil,
        "a string":         "0",
        "no device":              map[string]any{"user": 0, "incarnation": "stub-incarnation"},
        "no incarnation":         map[string]any{"user": 0, "device": 0},
        "an extra member":        map[string]any{"user": 0, "device": 0, "incarnation": "stub-incarnation", "other": 0},
        "a negative user":        map[string]any{"user": -1, "device": 0, "incarnation": "stub-incarnation"},
        "a fraction":             map[string]any{"user": 0.5, "device": 0, "incarnation": "stub-incarnation"},
        "a string counter":       map[string]any{"user": "0", "device": 0, "incarnation": "stub-incarnation"},
        "a numeric incarnation":  map[string]any{"user": 0, "device": 0, "incarnation": 7},
        "the extra member alone": map[string]any{"user": 0, "device": 0, "other": "stub-incarnation"},
    } {
        claims := map[string]any{"sub": "alice", "iat": 1000, "exp": 5000}
        if nil != generation {
            claims[JwtClaimRevocationGeneration] = generation
        }

        if _, validateErr := validator.Validate(testRuntime(), signJwtHs256(secret, claims)); nil == validateErr || false == strings.Contains(validateErr.Error(), "revocation generation claim") {
            t.Fatalf("%s: expected the generation claim refused, got %v", name, validateErr)
        }
    }

    unchecked := signJwtHs256(secret, map[string]any{"sub": "alice", "iat": 1000, "exp": 5000})
    if _, validateErr := newTestJwtValidator(secret, JwtConfig{Clock: clock.NewFrozenClock(time.Unix(1000, 0))}).Validate(testRuntime(), unchecked); nil != validateErr {
        t.Fatalf("expected a token without the claim accepted when no store is wired, got %v", validateErr)
    }
}

func TestJwtTokenValidator_MarksAGenerationStoreFailureAsInfrastructure(t *testing.T) {
    secret := []byte("secret-padded-to-the-hs256-minimum")
    store := &revocationGenerationStoreStub{}
    token := signGenerationJwt(t, secret, store, "alice", "", 1000)
    store.failure = errors.New("redis is down")

    validator := newTestJwtValidator(secret, JwtConfig{RevocationGenerationStore: store, Clock: clock.NewFrozenClock(time.Unix(1000, 0))})
    _, validateErr := validator.Validate(testRuntime(), token)
    if nil == validateErr || "jwt revocation generation is unavailable" != validateErr.Error() || false == exception.IsInfrastructureFailure(validateErr) {
        t.Fatalf("expected the unanswered store refused and marked, got %v", validateErr)
    }
}

func TestNewJwtTokenValidator_AdmitsAllowFutureIssuedAtBesideAGenerationStore(t *testing.T) {
    secret := []byte("secret-padded-to-the-hs256-minimum")
    store := &revocationGenerationStoreStub{}
    validator := newTestJwtValidator(secret, JwtConfig{AllowFutureIssuedAt: true, RevocationGenerationStore: store, Clock: clock.NewFrozenClock(time.Unix(1000, 0))})

    future := signGenerationJwt(t, secret, store, "alice", "", 2000)
    if _, validateErr := validator.Validate(testRuntime(), future); nil != validateErr {
        t.Fatalf("expected a future iat admitted, got %v", validateErr)
    }

    store.RevokeAll(nil, "alice", securitycontract.RevocationOptions{})
    if _, validateErr := validator.Validate(testRuntime(), future); nil == validateErr {
        t.Fatalf("expected the future-stamped token revoked by the revoke-all all the same")
    }
}

func TestJwtTokenValidator_CarriesTheIssuedAtClaim(t *testing.T) {
    secret := []byte("secret-padded-to-the-hs256-minimum")
    issued := time.Now().Add(-time.Minute).Truncate(time.Second)

    token := signJwtHs256(secret, map[string]any{
        "sub": "alice",
        "iat": issued.Unix(),
        "exp": time.Now().Add(time.Hour).Unix(),
    })

    claims, err := newTestJwtValidator(secret, JwtConfig{}).Validate(testRuntime(), token)
    if nil != err {
        t.Fatalf("validate: %v", err)
    }

    if false == claims.IssuedAt.Equal(issued) {
        t.Fatalf("expected the issue instant %v to be carried, got %v", issued, claims.IssuedAt)
    }
}

func TestJwtTokenValidator_ReadsTheDeviceClaimOnlyWhenOneIsConfigured(t *testing.T) {
    secret := []byte("secret-padded-to-the-hs256-minimum")
    payload := map[string]any{
        "sub":       "alice",
        "device_id": "phone",
        "iat":       time.Now().Add(-time.Minute).Unix(),
        "exp":       time.Now().Add(time.Hour).Unix(),
    }

    unconfigured, err := newTestJwtValidator(secret, JwtConfig{}).Validate(testRuntime(), signJwtHs256(secret, payload))
    if nil != err {
        t.Fatalf("validate without a device claim: %v", err)
    }

    if "" != unconfigured.DeviceIdentifier {
        t.Fatalf("a device was read although no claim was configured, got %q", unconfigured.DeviceIdentifier)
    }

    configured, err := newTestJwtValidator(secret, JwtConfig{DeviceClaim: "device_id"}).Validate(testRuntime(), signJwtHs256(secret, payload))
    if nil != err {
        t.Fatalf("validate with a device claim: %v", err)
    }

    if "phone" != configured.DeviceIdentifier {
        t.Fatalf("expected the configured claim to name the device, got %q", configured.DeviceIdentifier)
    }
}

func TestNewJwtTokenValidator_RefusesATypedNilStoreAndANegativeLeeway(t *testing.T) {
    var unassignedStore *revocationGenerationStoreStub

    expectPanicNamingField(t, "JwtConfig.RevocationGenerationStore", func() {
        newTestJwtValidator([]byte("secret-padded-to-the-hs256-minimum"), JwtConfig{RevocationGenerationStore: unassignedStore})
    })

    expectPanicNamingField(t, "JwtConfig.Leeway", func() {
        newTestJwtValidator([]byte("secret-padded-to-the-hs256-minimum"), JwtConfig{Leeway: bound.Of(-time.Second)})
    })
}

func signJwtWithHeader(secret []byte, header map[string]any, claims map[string]any) string {
    headerJson, _ := json.Marshal(header)
    payloadJson, _ := json.Marshal(claims)

    signingInput := base64.RawURLEncoding.EncodeToString(headerJson) + "." + base64.RawURLEncoding.EncodeToString(payloadJson)

    mac := hmac.New(sha256.New, secret)
    mac.Write([]byte(signingInput))

    return signingInput + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func TestNewJwtTokenValidator_RefusesAnUnlimitedOrTooWideLeeway(t *testing.T) {
    secret := []byte("secret-padded-to-the-hs256-minimum")

    expectPanicNamingField(t, "JwtConfig.Leeway", func() {
        newTestJwtValidator(secret, JwtConfig{Leeway: bound.UnlimitedDuration()})
    })

    expectPanicNamingField(t, "JwtConfig.Leeway", func() {
        newTestJwtValidator(secret, JwtConfig{Leeway: bound.Of(5*time.Minute + time.Nanosecond)})
    })

    newTestJwtValidator(secret, JwtConfig{Leeway: bound.Of(5 * time.Minute)})
}

func TestJwtTokenValidator_TheDefaultLeewayIsFiveSeconds(t *testing.T) {
    secret := []byte("secret-padded-to-the-hs256-minimum")
    token := signJwtHs256(secret, map[string]any{"sub": "user-1", "exp": 1000})

    inside := newTestJwtValidator(secret, JwtConfig{Clock: clock.NewFrozenClock(time.Unix(1005, 0))})
    if _, validateErr := inside.Validate(testRuntime(), token); nil != validateErr {
        t.Fatalf("expected a token 5s past its exp accepted, got %v", validateErr)
    }

    past := newTestJwtValidator(secret, JwtConfig{Clock: clock.NewFrozenClock(time.Unix(1005, 1))})
    if _, validateErr := past.Validate(testRuntime(), token); nil == validateErr || "jwt is expired" != validateErr.Error() {
        t.Fatalf("expected a token just over 5s past its exp refused, got %v", validateErr)
    }

    strict := newTestJwtValidator(secret, JwtConfig{Leeway: strictLeeway, Clock: clock.NewFrozenClock(time.Unix(1000, 1))})
    if _, validateErr := strict.Validate(testRuntime(), token); nil == validateErr || "jwt is expired" != validateErr.Error() {
        t.Fatalf("expected the strict leeway to refuse a token just past its exp, got %v", validateErr)
    }
}

func TestJwtTokenValidator_RefusesTheInternalAuthEnvelopeType(t *testing.T) {
    secret := []byte("shared-secret-padded-to-the-hs256-minimum")
    validator := newTestJwtValidator(secret, JwtConfig{SubjectClaim: "app", AllowWithoutExpiry: true})

    envelopeShaped := signJwtWithHeader(
        secret,
        map[string]any{"alg": "HS256", "typ": "melody-internal", "kid": "key-1"},
        map[string]any{"app": "wms-service", "exp": time.Now().Add(time.Hour).Unix()},
    )

    _, validateErr := validator.Validate(testRuntime(), envelopeShaped)
    if nil == validateErr {
        t.Fatal("an internal-auth envelope verified as a jwt: the typ must refuse it whatever the claims spell")
    }
}

func TestJwtTokenValidator_AcceptsAbsentAndLowerCaseJwtType(t *testing.T) {
    secret := []byte("secret-padded-to-the-hs256-minimum")

    withoutType := signJwtWithHeader(
        secret,
        map[string]any{"alg": "HS256"},
        map[string]any{"sub": "user-1", "exp": time.Now().Add(time.Hour).Unix()},
    )

    validator := newTestJwtValidator(secret, JwtConfig{})
    if _, validateErr := validator.Validate(testRuntime(), withoutType); nil != validateErr {
        t.Fatalf("RFC 7519 makes typ optional, so an absent typ must verify: %v", validateErr)
    }

    lowerCase := signJwtWithHeader(
        secret,
        map[string]any{"alg": "HS256", "typ": "jwt"},
        map[string]any{"sub": "user-1", "exp": time.Now().Add(time.Hour).Unix()},
    )

    if _, validateErr := validator.Validate(testRuntime(), lowerCase); nil != validateErr {
        t.Fatalf("typ compares case-insensitively per RFC 7519 §5.1, so \"jwt\" must verify: %v", validateErr)
    }
}

func TestJwtTokenValidator_VerifiesTimeClaimsAgainstTheInjectedClock(t *testing.T) {
    secret := []byte("secret-padded-to-the-hs256-minimum")
    frozen := clock.NewFrozenClock(time.Unix(1000, 0))
    validator := newTestJwtValidator(secret, JwtConfig{Clock: frozen})

    tokenString := signJwtHs256(secret, map[string]any{"sub": "user-1", "exp": int64(2000)})

    if _, validateErr := validator.Validate(testRuntime(), tokenString); nil != validateErr {
        t.Fatalf("a token unexpired on the injected clock was refused, so the validator read some other clock: %v", validateErr)
    }

    frozen.Advance(30 * time.Minute)

    if _, validateErr := validator.Validate(testRuntime(), tokenString); nil == validateErr {
        t.Fatal("the injected clock passed the expiry and the token still verified, so the validator read some other clock")
    }
}

func TestJwtTokenValidator_RefusesANotBeforeBeyondTheLeeway(t *testing.T) {
    secret := []byte("super-secret-value-padded-to-the-hs256-minimum")
    validator := newTestJwtValidator(secret, JwtConfig{Leeway: strictLeeway})

    tokenString := signJwtHs256(secret, map[string]any{
        "sub": "user-1",
        "exp": time.Now().Add(2 * time.Hour).Unix(),
        "nbf": time.Now().Add(time.Hour).Unix(),
    })

    _, validateErr := validator.Validate(testRuntime(), tokenString)
    if nil == validateErr {
        t.Fatalf("expected a token whose activation is an hour away to be refused")
    }

    if "jwt is not yet valid" != validateErr.Error() {
        t.Fatalf("expected the not-yet-valid refusal, got %q", validateErr.Error())
    }
}

func TestJwtTokenValidator_SubjectRefusalNamesTheClaimAndItsThreeShapes(t *testing.T) {
    secret := []byte("super-secret-padded-to-the-hs256-minimum")
    validator := newTestJwtValidator(secret, JwtConfig{AllowWithoutExpiry: true, SubjectClaim: "user"})

    cases := map[string]map[string]any{
        "absent subject":     {"roles": []any{"ROLE_USER"}},
        "empty subject":      {"user": "", "roles": []any{"ROLE_USER"}},
        "non-string subject": {"user": 12345},
    }

    for name, claims := range cases {
        t.Run(name, func(t *testing.T) {
            _, validateErr := validator.Validate(testRuntime(), signJwtHs256(secret, claims))
            refusal, isRefusal := validateErr.(*exception.Error)
            if false == isRefusal {
                t.Fatalf("expected an exception error, got %v", validateErr)
            }

            if "jwt subject claim is absent, not a string or empty" != refusal.Message() {
                t.Fatalf("expected the refusal to name the three shapes, got %q", refusal.Message())
            }

            if "user" != refusal.Context()["claim"] {
                t.Fatalf("expected the refusal to name the subject claim, got %v", refusal.Context())
            }
        })
    }
}

func keySetTestClaims() map[string]any {
    return map[string]any{"sub": "user-1", "exp": time.Now().Add(time.Hour).Unix()}
}

func hs256Key(secret string) securitycontract.JwtKey {
    return securitycontract.JwtKey{Algorithm: JwtAlgorithmHs256, Secret: []byte(secret)}
}

func TestNewJwtTokenValidator_NilKeySet_Refused(t *testing.T) {
    expectPanicNamingTheArgument(t, "keySet", func() {
        NewJwtTokenValidator(nil, JwtConfig{})
    })
}

func TestNewJwtTokenValidator_TypedNilKeySet_Refused(t *testing.T) {
    var unassigned *JwtSecretKeySet

    expectPanicNamingTheArgument(t, "keySet", func() {
        NewJwtTokenValidator(unassigned, JwtConfig{})
    })
}

func TestJwtTokenValidator_HandsTheHeaderKeyIdAndAlgorithmToTheKeySet(t *testing.T) {
    secret := []byte(thirtyTwoByteSecret)
    keySet := &stubJwtKeySet{keys: []securitycontract.JwtKey{hs256Key(thirtyTwoByteSecret)}}
    validator := NewJwtTokenValidator(keySet, JwtConfig{})

    withKeyId := signJwtWithHeader(secret, map[string]any{"alg": "HS256", "typ": "JWT", "kid": "key-2026"}, keySetTestClaims())
    if _, validateErr := validator.Validate(testRuntime(), withKeyId); nil != validateErr {
        t.Fatalf("expected the token verified, got %v", validateErr)
    }

    if _, validateErr := validator.Validate(testRuntime(), signJwtHs256(secret, keySetTestClaims())); nil != validateErr {
        t.Fatalf("expected the token without kid verified, got %v", validateErr)
    }

    queries := keySet.queriesSeen()
    expected := []securitycontract.JwtKeyQuery{{KeyId: "key-2026", Algorithm: "HS256"}, {KeyId: "", Algorithm: "HS256"}}
    if 2 != len(queries) || expected[0] != queries[0] || expected[1] != queries[1] {
        t.Fatalf("expected the queries %v, got %v", expected, queries)
    }
}

func TestJwtTokenValidator_HandsTheRequestRuntimeToTheKeySet(t *testing.T) {
    keySet := &stubJwtKeySet{keys: []securitycontract.JwtKey{hs256Key(thirtyTwoByteSecret)}}
    runtimeInstance := testRuntime()

    if _, validateErr := NewJwtTokenValidator(keySet, JwtConfig{}).Validate(runtimeInstance, signJwtHs256([]byte(thirtyTwoByteSecret), keySetTestClaims())); nil != validateErr {
        t.Fatalf("expected the token verified, got %v", validateErr)
    }

    if 1 != len(keySet.runtimes) || runtimeInstance != keySet.runtimes[0] {
        t.Fatalf("expected the request's runtime handed to the key set, got %v", keySet.runtimes)
    }
}

func TestJwtTokenValidator_VerifiesAgainstTheSecondAnsweredKey(t *testing.T) {
    keySet := &stubJwtKeySet{keys: []securitycontract.JwtKey{hs256Key("the-retired-key-padded-to-the-hs256-minimum"), hs256Key(thirtyTwoByteSecret)}}

    claims, validateErr := NewJwtTokenValidator(keySet, JwtConfig{}).Validate(testRuntime(), signJwtHs256([]byte(thirtyTwoByteSecret), keySetTestClaims()))
    if nil != validateErr || "user-1" != claims.UserIdentifier {
        t.Fatalf("expected the token verified by the second key, got %v %v", claims, validateErr)
    }
}

func TestJwtTokenValidator_SkipsAKeyOfAnotherAlgorithm(t *testing.T) {
    keySet := &stubJwtKeySet{keys: []securitycontract.JwtKey{{Algorithm: "HS512", Secret: []byte(thirtyTwoByteSecret)}}}

    _, validateErr := NewJwtTokenValidator(keySet, JwtConfig{}).Validate(testRuntime(), signJwtHs256([]byte(thirtyTwoByteSecret), keySetTestClaims()))
    if nil == validateErr || "jwt key is not known" != validateErr.Error() {
        t.Fatalf("expected a key of another algorithm never tried, got %v", validateErr)
    }
}

func TestJwtTokenValidator_UnknownKey_RefusedNotAnInfrastructureFailure(t *testing.T) {
    keySet := &stubJwtKeySet{}
    tokenString := signJwtWithHeader([]byte(thirtyTwoByteSecret), map[string]any{"alg": "HS256", "kid": "key-gone"}, keySetTestClaims())

    _, validateErr := NewJwtTokenValidator(keySet, JwtConfig{}).Validate(testRuntime(), tokenString)
    if nil == validateErr || "jwt key is not known" != validateErr.Error() {
        t.Fatalf("expected the key not known, got %v", validateErr)
    }

    if true == exception.IsInfrastructureFailure(validateErr) {
        t.Fatalf("expected an unknown key refused as the caller's, not marked, got %v", validateErr)
    }

    if context := exception.LogContext(validateErr, exception.LogContextOptions{}); "key-gone" != context["keyId"] {
        t.Fatalf("expected the key id named, got %v", context)
    }

    mismatch := &stubJwtKeySet{keys: []securitycontract.JwtKey{hs256Key("another-key-padded-to-the-hs256-minimum")}}
    _, mismatchErr := NewJwtTokenValidator(mismatch, JwtConfig{}).Validate(testRuntime(), tokenString)
    if nil == mismatchErr || "jwt signature mismatch" != mismatchErr.Error() || true == exception.IsInfrastructureFailure(mismatchErr) {
        t.Fatalf("expected a candidate that does not match answered as a mismatch, got %v", mismatchErr)
    }
}

func TestJwtTokenValidator_KeySetOutage_IsAnInfrastructureFailure(t *testing.T) {
    outage := errors.New("the key service is down")
    keySet := &stubJwtKeySet{err: outage, keys: []securitycontract.JwtKey{hs256Key(thirtyTwoByteSecret)}}

    _, validateErr := NewJwtTokenValidator(keySet, JwtConfig{}).Validate(testRuntime(), signJwtHs256([]byte(thirtyTwoByteSecret), keySetTestClaims()))
    if nil == validateErr || "jwt verification keys are unavailable" != validateErr.Error() {
        t.Fatalf("expected the key set's failure, got %v", validateErr)
    }

    if false == exception.IsInfrastructureFailure(validateErr) || false == errors.Is(validateErr, outage) {
        t.Fatalf("expected the outage marked as an infrastructure failure carrying its cause, got %v", validateErr)
    }
}

func TestJwtTokenValidator_NineKeysRefused_EightAdmitted(t *testing.T) {
    keys := make([]securitycontract.JwtKey, 0, 9)
    for index := 0; index < 7; index++ {
        keys = append(keys, hs256Key(strings.Repeat(string(rune('a'+index)), 32)))
    }
    keys = append(keys, hs256Key(thirtyTwoByteSecret))
    tokenString := signJwtHs256([]byte(thirtyTwoByteSecret), keySetTestClaims())

    if _, validateErr := NewJwtTokenValidator(&stubJwtKeySet{keys: keys}, JwtConfig{}).Validate(testRuntime(), tokenString); nil != validateErr {
        t.Fatalf("expected eight keys tried, got %v", validateErr)
    }

    nine := append([]securitycontract.JwtKey{hs256Key(strings.Repeat("z", 32))}, keys...)
    _, nineErr := NewJwtTokenValidator(&stubJwtKeySet{keys: nine}, JwtConfig{}).Validate(testRuntime(), tokenString)
    if nil == nineErr || false == exception.IsInfrastructureFailure(nineErr) {
        t.Fatalf("expected nine keys refused as a failure of the set, got %v", nineErr)
    }

    if context := exception.LogContext(nineErr, exception.LogContextOptions{}); 9 != context["keys"] || 8 != context["maximum"] {
        t.Fatalf("expected the count and the cap named, got %v", context)
    }

    if _, raisedErr := NewJwtTokenValidator(&stubJwtKeySet{keys: nine}, JwtConfig{MaxCandidateKeys: bound.Of(9)}).Validate(testRuntime(), tokenString); nil != raisedErr {
        t.Fatalf("expected a raised cap to try nine keys, got %v", raisedErr)
    }
}

func TestJwtTokenValidator_MaxCandidateKeys_UnlimitedRefused(t *testing.T) {
    keySet := &stubJwtKeySet{}

    expectPanicNamingField(t, "JwtConfig.MaxCandidateKeys", func() {
        NewJwtTokenValidator(keySet, JwtConfig{MaxCandidateKeys: bound.UnlimitedCount()})
    })

    expectPanicNamingField(t, "JwtConfig.MaxCandidateKeys", func() {
        NewJwtTokenValidator(keySet, JwtConfig{MaxCandidateKeys: bound.Of(0)})
    })

    NewJwtTokenValidator(keySet, JwtConfig{MaxCandidateKeys: bound.Of(1)})
}

func TestJwtTokenValidator_UnsupportedAlgorithm_KeySetNotAsked(t *testing.T) {
    keySet := &stubJwtKeySet{keys: []securitycontract.JwtKey{{Algorithm: "none"}, {Algorithm: "HS512", Secret: []byte(thirtyTwoByteSecret)}, {Algorithm: "PS256", Secret: []byte(thirtyTwoByteSecret)}}}
    validator := NewJwtTokenValidator(keySet, JwtConfig{})

    for _, algorithm := range []string{"none", "NONE", "HS512", "PS256", ""} {
        _, validateErr := validator.Validate(testRuntime(), signJwtWithAlg([]byte(thirtyTwoByteSecret), algorithm, keySetTestClaims()))
        if nil == validateErr || "jwt algorithm is not supported" != validateErr.Error() {
            t.Fatalf("%s: expected the algorithm refused, got %v", algorithm, validateErr)
        }
    }

    if 0 != len(keySet.queriesSeen()) {
        t.Fatalf("expected the key set never asked for an algorithm the validator does not implement, got %v", keySet.queriesSeen())
    }
}

func TestJwtTokenValidator_RefusedType_KeySetNotAsked(t *testing.T) {
    keySet := &stubJwtKeySet{keys: []securitycontract.JwtKey{hs256Key(thirtyTwoByteSecret)}}
    tokenString := signJwtWithHeader([]byte(thirtyTwoByteSecret), map[string]any{"alg": "HS256", "typ": "melody-hmac"}, keySetTestClaims())

    _, validateErr := NewJwtTokenValidator(keySet, JwtConfig{}).Validate(testRuntime(), tokenString)
    if nil == validateErr || "jwt type is not accepted" != validateErr.Error() {
        t.Fatalf("expected the type refused, got %v", validateErr)
    }

    if 0 != len(keySet.queriesSeen()) {
        t.Fatalf("expected the key set never asked for a refused type, got %v", keySet.queriesSeen())
    }
}

func TestJwtTokenValidator_AShortKeyOfACustomSetVerifiesNothing(t *testing.T) {
    for _, secret := range []string{"", "short-custom-secret"} {
        keySet := &stubJwtKeySet{keys: []securitycontract.JwtKey{{KeyId: "key-custom", Algorithm: JwtAlgorithmHs256, Secret: []byte(secret)}}}

        _, validateErr := NewJwtTokenValidator(keySet, JwtConfig{}).Validate(testRuntime(), signJwtHs256([]byte(secret), keySetTestClaims()))
        if nil == validateErr || false == exception.IsInfrastructureFailure(validateErr) {
            t.Fatalf("secret %q: expected the short key refused as a failure of the set, got %v", secret, validateErr)
        }

        context := exception.LogContext(validateErr, exception.LogContextOptions{})
        if "keySet" != context["argument"] || "key-custom" != context["keyId"] || len(secret) != context["secretLength"] || 32 != context["minimumLength"] {
            t.Fatalf("secret %q: expected the short key named by argument, key id and length, got %v", secret, context)
        }
    }

    keySet := &stubJwtKeySet{keys: []securitycontract.JwtKey{hs256Key(thirtyTwoByteSecret)}}
    if _, validateErr := NewJwtTokenValidator(keySet, JwtConfig{}).Validate(testRuntime(), signJwtHs256([]byte(thirtyTwoByteSecret), keySetTestClaims())); nil != validateErr {
        t.Fatalf("expected a 32-byte key to verify, got %v", validateErr)
    }
}

func jwtTestSigningInput(header map[string]any, claims map[string]any) string {
    headerJson, _ := json.Marshal(header)
    payloadJson, _ := json.Marshal(claims)

    return base64.RawURLEncoding.EncodeToString(headerJson) + "." + base64.RawURLEncoding.EncodeToString(payloadJson)
}

func TestJwtTokenValidator_AnHs256TokenOverAnAsymmetricKeyIsRefused(t *testing.T) {
    rsaKey := jwtTestRsaKey(t, 0)
    ring := NewJwtKeyRing(JwtKeyRingConfig{Keys: []securitycontract.JwtKey{{KeyId: "rsa-1", Algorithm: JwtAlgorithmRs256, PrivateKey: rsaKey}}, CurrentKeyId: "rsa-1"})

    publicDer, marshalErr := x509.MarshalPKIXPublicKey(rsaKey.Public())
    if nil != marshalErr {
        t.Fatalf("marshal: %v", marshalErr)
    }

    publicPem := pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: publicDer})

    for name, secret := range map[string][]byte{"the der public key": publicDer, "the pem public key": publicPem} {
        tokenString := signJwtWithHeader(secret, map[string]any{"alg": JwtAlgorithmHs256, "typ": "JWT", "kid": "rsa-1"}, keySetTestClaims())

        _, validateErr := NewJwtTokenValidator(ring, JwtConfig{}).Validate(testRuntime(), tokenString)
        if nil == validateErr || "jwt key is not known" != validateErr.Error() {
            t.Fatalf("%s: expected the HS256 token refused against an RS256 key, got %v", name, validateErr)
        }
    }
}

func TestJwtTokenValidator_AlgNoneIsRefusedWhateverTheKey(t *testing.T) {
    ring := NewJwtKeyRing(JwtKeyRingConfig{Keys: []securitycontract.JwtKey{{KeyId: "hmac-1", Algorithm: JwtAlgorithmHs256, Secret: []byte(thirtyTwoByteSecret)}}, CurrentKeyId: "hmac-1"})

    for _, algorithm := range []string{"none", "None", "NONE"} {
        tokenString := jwtTestSigningInput(map[string]any{"alg": algorithm, "typ": "JWT", "kid": "hmac-1"}, keySetTestClaims()) + "."

        _, validateErr := NewJwtTokenValidator(ring, JwtConfig{}).Validate(testRuntime(), tokenString)
        if nil == validateErr || "jwt algorithm is not supported" != validateErr.Error() {
            t.Fatalf("%s: expected alg none refused, got %v", algorithm, validateErr)
        }
    }
}

func TestJwtTokenValidator_ACriticalHeaderExtensionIsRefused(t *testing.T) {
    validator := newTestJwtValidator([]byte(thirtyTwoByteSecret), JwtConfig{})

    for name, critical := range map[string]any{
        "an extension it does not understand": []string{"http://example.com/ext"},
        "a registered name":                   []string{"exp"},
        "an empty list":                       []string{},
        "a malformed value":                   "exp",
    } {
        t.Run(name, func(t *testing.T) {
            tokenString := signJwtWithHeader([]byte(thirtyTwoByteSecret), map[string]any{"alg": JwtAlgorithmHs256, "typ": "JWT", "crit": critical, "http://example.com/ext": true, "exp": 1}, keySetTestClaims())

            _, validateErr := validator.Validate(testRuntime(), tokenString)
            if nil == validateErr || "jwt critical header extension is not understood" != validateErr.Error() {
                t.Fatalf("expected the critical extension refused, got %v", validateErr)
            }
        })
    }

    tokenString := signJwtWithHeader([]byte(thirtyTwoByteSecret), map[string]any{"alg": JwtAlgorithmHs256, "typ": "JWT"}, keySetTestClaims())
    if _, validateErr := validator.Validate(testRuntime(), tokenString); nil != validateErr {
        t.Fatalf("expected a header without crit to verify, got %v", validateErr)
    }
}

func TestResolveJwtSubjectClaim_TheIssuerAndTheValidatorJudgeTheSubjectClaimAlike(t *testing.T) {
    ring := jwtIssuerTestRing(t)

    for _, refusedClaim := range []string{" ", "\t", " uid", "uid ", "iss", "aud", "exp", "nbf", "iat", "jti"} {
        expectPanicNamingField(t, "JwtIssuerConfig.SubjectClaim", func() {
            NewJwtIssuer(ring, JwtIssuerConfig{SubjectClaim: refusedClaim})
        })

        expectPanicNamingField(t, "JwtConfig.SubjectClaim", func() {
            NewJwtTokenValidator(ring, JwtConfig{SubjectClaim: refusedClaim})
        })
    }

    for _, admittedClaim := range []string{"", "sub", "uid", "EXP", "Jti"} {
        issuer := NewJwtIssuer(ring, JwtIssuerConfig{SubjectClaim: admittedClaim})
        tokenString, issueErr := issuer.Issue(testRuntime(), JwtIssueOptions{Subject: "user-7"})
        if nil != issueErr {
            t.Fatalf("%q: unexpected issue error: %v", admittedClaim, issueErr)
        }

        claims, validateErr := NewJwtTokenValidator(ring, JwtConfig{SubjectClaim: admittedClaim}).Validate(testRuntime(), tokenString)
        if nil != validateErr || "user-7" != claims.UserIdentifier {
            t.Fatalf("%q: expected the subject read back under the same claim, got %+v %v", admittedClaim, claims, validateErr)
        }
    }
}

func TestJwtTokenValidator_AcceptedTypes_DefaultRefusesAtJwtAndTheDoorAdmitsIt(t *testing.T) {
    keySet := &stubJwtKeySet{keys: []securitycontract.JwtKey{hs256Key(thirtyTwoByteSecret)}}
    tokenString := signJwtWithHeader([]byte(thirtyTwoByteSecret), map[string]any{"alg": "HS256", "typ": "at+jwt"}, keySetTestClaims())

    if _, validateErr := NewJwtTokenValidator(keySet, JwtConfig{}).Validate(testRuntime(), tokenString); nil == validateErr || "jwt type is not accepted" != validateErr.Error() {
        t.Fatalf("expected at+jwt refused by default, got %v", validateErr)
    }

    if _, validateErr := NewJwtTokenValidator(keySet, JwtConfig{AcceptedTypes: []string{"JWT", "AT+JWT"}}).Validate(testRuntime(), tokenString); nil != validateErr {
        t.Fatalf("expected at+jwt admitted through the door, got %v", validateErr)
    }

    plainToken := signJwtWithHeader([]byte(thirtyTwoByteSecret), map[string]any{"alg": "HS256", "typ": "JWT"}, keySetTestClaims())
    if _, validateErr := NewJwtTokenValidator(keySet, JwtConfig{AcceptedTypes: []string{"at+jwt"}}).Validate(testRuntime(), plainToken); nil == validateErr {
        t.Fatalf("expected JWT refused once the door lists at+jwt alone")
    }
}

func TestNewJwtTokenValidator_AcceptedTypes_ABlankOrPaddedValue_PanicsNamingField(t *testing.T) {
    keySet := &stubJwtKeySet{keys: []securitycontract.JwtKey{hs256Key(thirtyTwoByteSecret)}}

    for _, acceptedType := range []string{"", " ", " at+jwt"} {
        expectPanicNamingField(t, "JwtConfig.AcceptedTypes", func() {
            NewJwtTokenValidator(keySet, JwtConfig{AcceptedTypes: []string{"JWT", acceptedType}})
        })
    }
}
