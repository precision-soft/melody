package security

import (
    "crypto/ecdsa"
    "crypto/elliptic"
    "crypto/rsa"
    "encoding/base64"
    "encoding/json"
    "errors"
    "strings"
    "testing"
    "time"

    "github.com/precision-soft/melody/v4/bound"
    "github.com/precision-soft/melody/v4/clock"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/exception"
    securitycontract "github.com/precision-soft/melody/v4/security/contract"
)

type failingJwtSigningKeySource struct {
    err error
}

func (instance *failingJwtSigningKeySource) SigningKey(runtimeInstance containercontract.Runtime) (securitycontract.JwtKey, error) {
    return securitycontract.JwtKey{}, instance.err
}

type staticJwtSigningKeySource struct {
    key securitycontract.JwtKey
}

func (instance *staticJwtSigningKeySource) SigningKey(runtimeInstance containercontract.Runtime) (securitycontract.JwtKey, error) {
    return instance.key, nil
}

func decodeJwtSegment(t *testing.T, tokenString string, index int) map[string]any {
    t.Helper()

    segment, decodeErr := base64.RawURLEncoding.DecodeString(strings.Split(tokenString, ".")[index])
    if nil != decodeErr {
        t.Fatalf("decode: %v", decodeErr)
    }

    decoded := map[string]any{}
    if unmarshalErr := json.Unmarshal(segment, &decoded); nil != unmarshalErr {
        t.Fatalf("unmarshal: %v", unmarshalErr)
    }

    return decoded
}

func jwtIssuerTestRing(t *testing.T) *JwtKeyRing {
    t.Helper()

    return NewJwtKeyRing(JwtKeyRingConfig{
        Keys: []securitycontract.JwtKey{
            {KeyId: "hmac-1", Algorithm: JwtAlgorithmHs256, Secret: []byte(thirtyTwoByteSecret)},
            {KeyId: "rsa-1", Algorithm: JwtAlgorithmRs256, PrivateKey: jwtTestRsaKey(t, 0)},
            {KeyId: "ec-1", Algorithm: JwtAlgorithmEs256, PrivateKey: jwtTestEcdsaKey(t, elliptic.P256())},
        },
        CurrentKeyId: "hmac-1",
    })
}

func TestJwtIssuer_ATokenItIssuesValidatesUnderTheFrameworksValidator(t *testing.T) {
    keys := []securitycontract.JwtKey{
        {KeyId: "hmac-1", Algorithm: JwtAlgorithmHs256, Secret: []byte(thirtyTwoByteSecret)},
        {KeyId: "rsa-1", Algorithm: JwtAlgorithmRs256, PrivateKey: jwtTestRsaKey(t, 0)},
        {KeyId: "ec-1", Algorithm: JwtAlgorithmEs256, PrivateKey: jwtTestEcdsaKey(t, elliptic.P256())},
    }

    for _, current := range keys {
        t.Run(current.Algorithm, func(t *testing.T) {
            ring := NewJwtKeyRing(JwtKeyRingConfig{Keys: keys, CurrentKeyId: current.KeyId})
            issuer := NewJwtIssuer(ring, JwtIssuerConfig{Issuer: "melody", Audience: []string{"api", "admin"}})

            store := &revocationGenerationStoreStub{}
            store.RevokeAll(nil, "user-7", securitycontract.RevocationOptions{})
            generation, _ := store.RevocationGeneration(nil, "user-7", securitycontract.RevocationOptions{})

            tokenString, issueErr := issuer.Issue(testRuntime(), JwtIssueOptions{Subject: "user-7", Claims: map[string]any{"roles": []string{"ROLE_USER"}}, RevocationGeneration: &generation})
            if nil != issueErr {
                t.Fatalf("issue: %v", issueErr)
            }

            validator := NewJwtTokenValidator(ring, JwtConfig{Issuer: "melody", Audience: "admin", RevocationGenerationStore: store})
            claims, validateErr := validator.Validate(testRuntime(), tokenString)
            if nil != validateErr {
                t.Fatalf("validate: %v", validateErr)
            }

            if revocationClaim, isObject := decodeJwtSegment(t, tokenString, 1)[JwtClaimRevocationGeneration].(map[string]any); false == isObject || float64(1) != revocationClaim["user"] || float64(0) != revocationClaim["device"] {
                t.Fatalf("expected the generation written under %s, got %v", JwtClaimRevocationGeneration, decodeJwtSegment(t, tokenString, 1))
            }

            store.RevokeAll(nil, "user-7", securitycontract.RevocationOptions{})
            if _, revokedErr := validator.Validate(testRuntime(), tokenString); nil == revokedErr {
                t.Fatalf("expected the issued token revoked by a later revoke-all")
            }

            if "user-7" != claims.UserIdentifier || 1 != len(claims.Roles) || "ROLE_USER" != claims.Roles[0] || true == claims.IssuedAt.IsZero() {
                t.Fatalf("expected the issued claims back, got %+v", claims)
            }
        })
    }
}

func TestJwtIssuer_CarriesTheCurrentKeyIdInItsHeader(t *testing.T) {
    ring := jwtIssuerTestRing(t)

    tokenString, issueErr := NewJwtIssuer(ring, JwtIssuerConfig{}).Issue(testRuntime(), JwtIssueOptions{Subject: "user-7"})
    if nil != issueErr {
        t.Fatalf("issue: %v", issueErr)
    }

    header := decodeJwtSegment(t, tokenString, 0)
    if "hmac-1" != header["kid"] || JwtAlgorithmHs256 != header["alg"] || "JWT" != header["typ"] {
        t.Fatalf("expected alg, typ and the current kid, got %v", header)
    }
}

func TestJwtIssuer_RefusesACallerClaimNamedAsARegisteredOne(t *testing.T) {
    issuer := NewJwtIssuer(jwtIssuerTestRing(t), JwtIssuerConfig{})

    for _, claim := range []string{"iat", "nbf", "exp", "iss", "aud", "sub", JwtClaimRevocationGeneration} {
        _, issueErr := issuer.Issue(testRuntime(), JwtIssueOptions{Subject: "user-7", Claims: map[string]any{claim: 1}})

        var refusal *exception.Error
        if false == errors.As(issueErr, &refusal) || claim != refusal.Context()["claim"] {
            t.Fatalf("%s: expected the claim refused by name, got %v", claim, issueErr)
        }
    }
}

func TestJwtIssuer_APerCallTtlOverridesAndAnAbsentOneIsTheIssuers(t *testing.T) {
    issuer := NewJwtIssuer(jwtIssuerTestRing(t), JwtIssuerConfig{Ttl: bound.Of(10 * time.Minute), Clock: clock.NewFrozenClock(time.Unix(1_700_000_000, 0))})

    for expectedExpiry, ttl := range map[float64]bound.Duration{
        1_700_000_600: {},
        1_700_000_030: bound.Of(30 * time.Second),
    } {
        tokenString, issueErr := issuer.Issue(testRuntime(), JwtIssueOptions{Subject: "user-7", Ttl: ttl})
        if nil != issueErr {
            t.Fatalf("issue: %v", issueErr)
        }

        payload := decodeJwtSegment(t, tokenString, 1)
        if expectedExpiry != payload["exp"] || float64(1_700_000_000) != payload["iat"] || float64(1_700_000_000) != payload["nbf"] {
            t.Fatalf("expected exp %v, got %v", expectedExpiry, payload)
        }
    }

    if _, unlimitedErr := issuer.Issue(testRuntime(), JwtIssueOptions{Subject: "user-7", Ttl: bound.UnlimitedDuration()}); nil == unlimitedErr {
        t.Fatalf("expected an unlimited per-call ttl refused")
    }
}

func TestJwtIssuer_RefusesAnEmptySubject(t *testing.T) {
    _, issueErr := NewJwtIssuer(jwtIssuerTestRing(t), JwtIssuerConfig{}).Issue(testRuntime(), JwtIssueOptions{})

    var refusal *exception.Error
    if false == errors.As(issueErr, &refusal) || "JwtIssueOptions.Subject" != refusal.Context()["field"] {
        t.Fatalf("expected the empty subject refused, got %v", issueErr)
    }
}

func TestJwtIssuer_ASourceThatCouldNotAnswerIsAnInfrastructureFailure(t *testing.T) {
    sourceErr := errors.New("key store down")

    _, issueErr := NewJwtIssuer(&failingJwtSigningKeySource{err: sourceErr}, JwtIssuerConfig{}).Issue(testRuntime(), JwtIssueOptions{Subject: "user-7"})
    if false == errors.Is(issueErr, sourceErr) || false == exception.IsInfrastructureFailure(issueErr) {
        t.Fatalf("expected the source's error marked, got %v", issueErr)
    }
}

func TestNewJwtIssuer_RefusesANilSourceAndAnUnlimitedTtl(t *testing.T) {
    expectPanicNamingField(t, "JwtIssuerConfig.Ttl", func() {
        NewJwtIssuer(jwtIssuerTestRing(t), JwtIssuerConfig{Ttl: bound.UnlimitedDuration()})
    })

    expectPanicNamingField(t, "JwtIssuerConfig.Ttl", func() {
        NewJwtIssuer(jwtIssuerTestRing(t), JwtIssuerConfig{Ttl: bound.Of(500 * time.Millisecond)})
    })

    defer func() {
        refusal, isRefusal := recover().(*exception.Error)
        if false == isRefusal || "keys" != refusal.Context()["argument"] {
            t.Fatalf("expected the nil source refused by name, got %v", refusal)
        }
    }()

    NewJwtIssuer(nil, JwtIssuerConfig{})
}

func TestJwtIssuer_RefusesAKeyItsSourceAnswersThatCannotSignAsAnError(t *testing.T) {
    for name, key := range map[string]securitycontract.JwtKey{
        "a short secret":              {KeyId: "k", Algorithm: JwtAlgorithmHs256, Secret: []byte("short")},
        "mismatched halves":           {KeyId: "k", Algorithm: JwtAlgorithmRs256, PrivateKey: jwtTestRsaKey(t, 0), PublicKey: jwtTestRsaKey(t, 1).Public()},
        "a public half alone":         {KeyId: "k", Algorithm: JwtAlgorithmEs256, PublicKey: jwtTestEcdsaKey(t, elliptic.P256()).Public()},
        "a typed-nil rsa private key": {KeyId: "k", Algorithm: JwtAlgorithmRs256, PrivateKey: (*rsa.PrivateKey)(nil)},
        "a typed-nil ec private key":  {KeyId: "k", Algorithm: JwtAlgorithmEs256, PrivateKey: (*ecdsa.PrivateKey)(nil)},
        "an ec private key without its scalar": {KeyId: "k", Algorithm: JwtAlgorithmEs256, PrivateKey: &ecdsa.PrivateKey{PublicKey: jwtTestEcdsaKey(t, elliptic.P256()).PublicKey}},
        "an rsa private key without its private exponent": {KeyId: "k", Algorithm: JwtAlgorithmRs256, PrivateKey: &rsa.PrivateKey{PublicKey: jwtTestRsaKey(t, 0).PublicKey}},
    } {
        t.Run(name, func(t *testing.T) {
            tokenString, issueErr := NewJwtIssuer(&staticJwtSigningKeySource{key: key}, JwtIssuerConfig{}).Issue(testRuntime(), JwtIssueOptions{Subject: "user-7"})

            var refusal *exception.Error
            if false == errors.As(issueErr, &refusal) || "" != tokenString || "k" != refusal.Context()["keyId"] {
                t.Fatalf("expected the key refused by its id, got %q %v", tokenString, issueErr)
            }
        })
    }
}

func TestJwtIssuer_RefusesANilRuntime(t *testing.T) {
    if _, issueErr := NewJwtIssuer(jwtIssuerTestRing(t), JwtIssuerConfig{}).Issue(nil, JwtIssueOptions{Subject: "user-7"}); nil == issueErr {
        t.Fatalf("expected a nil runtime refused")
    }
}

func TestJwtIssuer_TheTtlLeftOutIsFifteenMinutes(t *testing.T) {
    issuer := NewJwtIssuer(jwtIssuerTestRing(t), JwtIssuerConfig{Clock: clock.NewFrozenClock(time.Unix(1_700_000_000, 0))})

    tokenString, issueErr := issuer.Issue(testRuntime(), JwtIssueOptions{Subject: "user-7"})
    if nil != issueErr {
        t.Fatalf("issue: %v", issueErr)
    }

    if float64(1_700_000_900) != decodeJwtSegment(t, tokenString, 1)["exp"] {
        t.Fatalf("expected exp 15m after iat, got %v", decodeJwtSegment(t, tokenString, 1))
    }
}

func TestJwtIssuer_WritesOneAudienceAsAStringAndKeepsItsOwnCopy(t *testing.T) {
    audience := []string{"api"}
    issuer := NewJwtIssuer(jwtIssuerTestRing(t), JwtIssuerConfig{Audience: audience})

    audience[0] = "changed"

    tokenString, issueErr := issuer.Issue(testRuntime(), JwtIssueOptions{Subject: "user-7"})
    if nil != issueErr {
        t.Fatalf("issue: %v", issueErr)
    }

    if "api" != decodeJwtSegment(t, tokenString, 1)["aud"] {
        t.Fatalf("expected the one audience written as the string the issuer was built with, got %v", decodeJwtSegment(t, tokenString, 1)["aud"])
    }
}

func TestJwtIssuer_WritesTheSubjectUnderTheClaimTheValidatorReads(t *testing.T) {
    ring := jwtIssuerTestRing(t)
    issuer := NewJwtIssuer(ring, JwtIssuerConfig{SubjectClaim: "uid"})

    tokenString, issueErr := issuer.Issue(testRuntime(), JwtIssueOptions{Subject: "user-7", Claims: map[string]any{"sub": "an application value"}})
    if nil != issueErr {
        t.Fatalf("issue: %v", issueErr)
    }

    claims, validateErr := NewJwtTokenValidator(ring, JwtConfig{SubjectClaim: "uid"}).Validate(testRuntime(), tokenString)
    if nil != validateErr || "user-7" != claims.UserIdentifier {
        t.Fatalf("expected the subject read under uid, got %+v %v", claims, validateErr)
    }

    _, refusedErr := issuer.Issue(testRuntime(), JwtIssueOptions{Subject: "user-7", Claims: map[string]any{"uid": "user-8"}})

    var refusal *exception.Error
    if false == errors.As(refusedErr, &refusal) || "uid" != refusal.Context()["claim"] {
        t.Fatalf("expected a caller's claim under the subject claim refused, got %v", refusedErr)
    }

    expectPanicNamingField(t, "JwtIssuerConfig.SubjectClaim", func() {
        NewJwtIssuer(ring, JwtIssuerConfig{SubjectClaim: "exp"})
    })
}
