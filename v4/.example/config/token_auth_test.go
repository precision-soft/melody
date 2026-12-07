package config

import (
    "crypto/hmac"
    "crypto/sha256"
    "encoding/base64"
    "encoding/json"
    "testing"
    "time"

    melodyclock "github.com/precision-soft/melody/v4/clock"
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
    melodysecurity "github.com/precision-soft/melody/v4/security"
    melodysecuritycontract "github.com/precision-soft/melody/v4/security/contract"
)

type fixedRevocationGenerationStore struct {
    generation melodysecuritycontract.RevocationGeneration
}

func (instance fixedRevocationGenerationStore) RevokeAll(
    _ melodycontainercontract.Runtime,
    _ string,
    _ melodysecuritycontract.RevocationOptions,
) (melodysecuritycontract.RevocationGeneration, error) {
    return instance.generation, nil
}

func (instance fixedRevocationGenerationStore) RevocationGeneration(_ melodycontainercontract.Runtime, _ string, _ melodysecuritycontract.RevocationOptions) (melodysecuritycontract.RevocationGeneration, error) {
    return instance.generation, nil
}

func exampleJwtKeyRing(secret []byte) *melodysecurity.JwtKeyRing {
    return melodysecurity.NewJwtKeyRing(melodysecurity.JwtKeyRingConfig{Keys: exampleJwtKeys(exampleJwtKeyId, secret, exampleJwtPreviousKeyId, nil), CurrentKeyId: exampleJwtKeyId})
}

func signedTestJwt(t *testing.T, secret []byte, claims map[string]any) string {
    t.Helper()

    headerBytes, _ := json.Marshal(map[string]any{"alg": "HS256", "typ": "JWT", "kid": exampleJwtKeyId})
    claimBytes, marshalErr := json.Marshal(claims)
    if nil != marshalErr {
        t.Fatalf("marshal claims: %v", marshalErr)
    }

    signingInput := base64.RawURLEncoding.EncodeToString(headerBytes) + "." + base64.RawURLEncoding.EncodeToString(claimBytes)

    mac := hmac.New(sha256.New, secret)
    mac.Write([]byte(signingInput))

    return signingInput + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func TestExampleJwtConfig_RefusesATokenIssuedBeforeARevocationAndAcceptsOneIssuedInItsSecondAfterIt(t *testing.T) {
    revokedAt := time.Unix(1700000000, 0).UTC()

    config := exampleJwtConfig()
    config.Clock = melodyclock.NewFrozenClock(revokedAt.Add(10 * time.Second))

    config.RevocationGenerationStore = fixedRevocationGenerationStore{generation: melodysecuritycontract.RevocationGeneration{User: 1}}
    validator := melodysecurity.NewJwtTokenValidator(exampleJwtKeyRing([]byte(exampleJwtSecret)), config)

    tokenAtGeneration := func(user uint64) string {
        return signedTestJwt(t, []byte(exampleJwtSecret), map[string]any{
            "sub":   "user-1",
            "roles": []string{"ROLE_USER"},
            "iat":   revokedAt.Unix(),
            "exp":   revokedAt.Add(time.Hour).Unix(),
            melodysecurity.JwtClaimRevocationGeneration: map[string]any{"user": user, "device": 0, "incarnation": ""},
        })
    }

    if _, validateErr := validator.Validate(nil, tokenAtGeneration(0)); nil == validateErr {
        t.Fatal("expected a token issued before the revocation refused")
    }

    if _, validateErr := validator.Validate(nil, tokenAtGeneration(1)); nil != validateErr {
        t.Fatalf("expected a token issued in the revocation's second, after it, accepted, got %v", validateErr)
    }
}
