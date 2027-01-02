package security

import (
    "crypto/ecdsa"
    "crypto/elliptic"
    "crypto/rand"
    "crypto/rsa"
    "math/big"
    "testing"

    "github.com/precision-soft/melody/v4/exception"
    securitycontract "github.com/precision-soft/melody/v4/security/contract"
)

func TestJwtKeyRing_ATokenOfThePreviousKeyStillVerifiesAfterTheCurrentMoved(t *testing.T) {
    previous := securitycontract.JwtKey{KeyId: "rsa-1", Algorithm: JwtAlgorithmRs256, PrivateKey: jwtTestRsaKey(t, 0)}
    next := securitycontract.JwtKey{KeyId: "rsa-2", Algorithm: JwtAlgorithmRs256, PrivateKey: jwtTestRsaKey(t, 1)}

    before := NewJwtKeyRing(JwtKeyRingConfig{Keys: []securitycontract.JwtKey{previous}, CurrentKeyId: "rsa-1"})
    previousToken, issueErr := NewJwtIssuer(before, JwtIssuerConfig{}).Issue(testRuntime(), JwtIssueOptions{Subject: "user-7"})
    if nil != issueErr {
        t.Fatalf("issue: %v", issueErr)
    }

    moved := NewJwtKeyRing(JwtKeyRingConfig{Keys: []securitycontract.JwtKey{previous, next}, CurrentKeyId: "rsa-2"})
    if _, validateErr := NewJwtTokenValidator(moved, JwtTokenValidatorConfig{}).Validate(testRuntime(), previousToken); nil != validateErr {
        t.Fatalf("expected the previous key's token to verify after the move, got %v", validateErr)
    }

    nextToken, _ := NewJwtIssuer(moved, JwtIssuerConfig{}).Issue(testRuntime(), JwtIssueOptions{Subject: "user-7"})
    if "rsa-2" != decodeJwtSegment(t, nextToken, 0)["kid"] {
        t.Fatalf("expected the moved ring to sign under rsa-2")
    }

    dropped := NewJwtKeyRing(JwtKeyRingConfig{Keys: []securitycontract.JwtKey{next}, CurrentKeyId: "rsa-2"})
    if _, validateErr := NewJwtTokenValidator(dropped, JwtTokenValidatorConfig{}).Validate(testRuntime(), previousToken); nil == validateErr || "jwt key is not known" != validateErr.Error() {
        t.Fatalf("expected the dropped key's token refused as unknown, got %v", validateErr)
    }
}

func TestJwtKeyRing_AnUnknownKeyIdAnswersNoKey(t *testing.T) {
    ring := jwtIssuerTestRing(t)

    for _, keyId := range []string{"", "missing"} {
        keys, keysErr := ring.VerificationKeys(testRuntime(), securitycontract.JwtKeyQuery{KeyId: keyId, Algorithm: JwtAlgorithmHs256})
        if nil != keysErr || 0 != len(keys) {
            t.Fatalf("%q: expected no key, got %d %v", keyId, len(keys), keysErr)
        }
    }
}

func TestJwtKeyRing_AnswersThePublicHalfAloneForVerification(t *testing.T) {
    keys, _ := jwtIssuerTestRing(t).VerificationKeys(testRuntime(), securitycontract.JwtKeyQuery{KeyId: "rsa-1", Algorithm: JwtAlgorithmRs256})
    if 1 != len(keys) || nil != keys[0].PrivateKey || nil == keys[0].PublicKey {
        t.Fatalf("expected the public half alone, got %+v", keys)
    }
}

func TestNewJwtKeyRing_RefusesARepeatedKeyIdAndACurrentIdNoKeyCarries(t *testing.T) {
    hmacKey := securitycontract.JwtKey{KeyId: "hmac-1", Algorithm: JwtAlgorithmHs256, Secret: []byte(thirtyTwoByteSecret)}

    expectPanicNamingField(t, "JwtKeyRingConfig.Keys", func() {
        NewJwtKeyRing(JwtKeyRingConfig{Keys: []securitycontract.JwtKey{hmacKey, hmacKey}, CurrentKeyId: "hmac-1"})
    })

    expectPanicNamingField(t, "JwtKeyRingConfig.CurrentKeyId", func() {
        NewJwtKeyRing(JwtKeyRingConfig{Keys: []securitycontract.JwtKey{hmacKey}, CurrentKeyId: "hmac-2"})
    })

    expectPanicNamingField(t, "JwtKeyRingConfig.Keys", func() {
        NewJwtKeyRing(JwtKeyRingConfig{})
    })
}

func TestNewJwtKeyRing_RefusesAShortSecretByTheValidatorsRule(t *testing.T) {
    expectPanicNamingField(t, "JwtKeyRingConfig.Keys", func() {
        NewJwtKeyRing(JwtKeyRingConfig{Keys: []securitycontract.JwtKey{{KeyId: "hmac-1", Algorithm: JwtAlgorithmHs256, Secret: []byte(thirtyTwoByteSecret[:minimumHmacSha256SecretLength-1])}}, CurrentKeyId: "hmac-1"})
    })
}

func TestNewJwtKeyRing_RefusesAKeyItsAlgorithmRefuses(t *testing.T) {
    shortRsa, generateErr := rsa.GenerateKey(rand.Reader, 1024)
    if nil != generateErr {
        t.Fatalf("generate: %v", generateErr)
    }

    /* one bit under the floor, so the floor is pinned at 2048 and not merely above 1024 */
    oneBitShortRsa, oneBitShortErr := rsa.GenerateKey(rand.Reader, 2047)
    if nil != oneBitShortErr {
        t.Fatalf("generate: %v", oneBitShortErr)
    }

    p256 := jwtTestEcdsaKey(t, elliptic.P256())

    for name, testCase := range map[string]struct {
        key     securitycontract.JwtKey
        message string
    }{
        "an empty key id":                        {securitycontract.JwtKey{Algorithm: JwtAlgorithmHs256, Secret: []byte(thirtyTwoByteSecret)}, "jwt key ring key has an empty key id"},
        "alg none":                               {securitycontract.JwtKey{KeyId: "k", Algorithm: "none", Secret: []byte(thirtyTwoByteSecret)}, "jwt algorithm is not supported"},
        "an algorithm not implemented":           {securitycontract.JwtKey{KeyId: "k", Algorithm: "HS512", Secret: []byte(thirtyTwoByteSecret)}, "jwt algorithm is not supported"},
        "an rsa key under 2048 bits":             {securitycontract.JwtKey{KeyId: "k", Algorithm: JwtAlgorithmRs256, PrivateKey: shortRsa}, "jwt rs256 key is shorter than 2048 bits"},
        "an rsa key of 2047 bits":                {securitycontract.JwtKey{KeyId: "k", Algorithm: JwtAlgorithmRs256, PrivateKey: oneBitShortRsa}, "jwt rs256 key is shorter than 2048 bits"},
        "an ec key as rs256":                     {securitycontract.JwtKey{KeyId: "k", Algorithm: JwtAlgorithmRs256, PrivateKey: p256}, "jwt rs256 key is not an rsa key"},
        "a p-384 key as es256":                   {securitycontract.JwtKey{KeyId: "k", Algorithm: JwtAlgorithmEs256, PrivateKey: jwtTestEcdsaKey(t, elliptic.P384())}, "jwt es256 key is not a p-256 ecdsa key"},
        "an rsa key as es256":                    {securitycontract.JwtKey{KeyId: "k", Algorithm: JwtAlgorithmEs256, PrivateKey: jwtTestRsaKey(t, 0)}, "jwt es256 key is not a p-256 ecdsa key"},
        "an asymmetric key's secret":             {securitycontract.JwtKey{KeyId: "k", Algorithm: JwtAlgorithmEs256, PrivateKey: p256, Secret: []byte(thirtyTwoByteSecret)}, "jwt asymmetric key carries a secret"},
        "an hmac key's private key":              {securitycontract.JwtKey{KeyId: "k", Algorithm: JwtAlgorithmHs256, Secret: []byte(thirtyTwoByteSecret), PrivateKey: p256}, "jwt hs256 key carries an asymmetric key"},
        "an hmac key's public key":               {securitycontract.JwtKey{KeyId: "k", Algorithm: JwtAlgorithmHs256, Secret: []byte(thirtyTwoByteSecret), PublicKey: p256.Public()}, "jwt hs256 key carries an asymmetric key"},
        "mismatched halves":                      {securitycontract.JwtKey{KeyId: "k", Algorithm: JwtAlgorithmRs256, PrivateKey: jwtTestRsaKey(t, 0), PublicKey: jwtTestRsaKey(t, 1).Public()}, "jwt key public half does not match its private half"},
        "a current key without its private half": {securitycontract.JwtKey{KeyId: "k", Algorithm: JwtAlgorithmEs256, PublicKey: p256.Public()}, "jwt signing key carries no private key"},
    } {
        t.Run(name, func(t *testing.T) {
            defer func() {
                refusal, isRefusal := recover().(*exception.Error)
                if false == isRefusal || testCase.message != refusal.Message() {
                    t.Fatalf("expected %q, got %v", testCase.message, refusal)
                }
            }()

            NewJwtKeyRing(JwtKeyRingConfig{Keys: []securitycontract.JwtKey{testCase.key}, CurrentKeyId: "k"})
        })
    }
}

func TestNewJwtKeyRing_AdmitsAVerificationOnlyKeyBesideTheCurrentOne(t *testing.T) {
    retired := jwtTestEcdsaKey(t, elliptic.P256())

    ring := NewJwtKeyRing(JwtKeyRingConfig{
        Keys: []securitycontract.JwtKey{
            {KeyId: "ec-retired", Algorithm: JwtAlgorithmEs256, PublicKey: retired.Public()},
            {KeyId: "ec-current", Algorithm: JwtAlgorithmEs256, PrivateKey: jwtTestEcdsaKey(t, elliptic.P256())},
        },
        CurrentKeyId: "ec-current",
    })

    retiredToken, _ := NewJwtIssuer(NewJwtKeyRing(JwtKeyRingConfig{Keys: []securitycontract.JwtKey{{KeyId: "ec-retired", Algorithm: JwtAlgorithmEs256, PrivateKey: retired}}, CurrentKeyId: "ec-retired"}), JwtIssuerConfig{}).Issue(testRuntime(), JwtIssueOptions{Subject: "user-7"})
    if _, validateErr := NewJwtTokenValidator(ring, JwtTokenValidatorConfig{}).Validate(testRuntime(), retiredToken); nil != validateErr {
        t.Fatalf("expected the verification-only key to verify, got %v", validateErr)
    }
}

func TestNewJwtKeyRing_RefusesAMalformedAsymmetricKeyNamingItsKeyIdAndField(t *testing.T) {
    rsaKey := jwtTestRsaKey(t, 0)
    ecKey := jwtTestEcdsaKey(t, elliptic.P256())
    otherEcKey := jwtTestEcdsaKey(t, elliptic.P256())
    ecKeyWithScalar := func(scalar *big.Int) *ecdsa.PrivateKey {
        return &ecdsa.PrivateKey{PublicKey: ecKey.PublicKey, D: scalar}
    }
    /* a variable, since the constant does not fit an int on a 32-bit platform */
    exponentAboveLimit := int64(1)<<31 + 1

    for name, testCase := range map[string]struct {
        key      securitycontract.JwtKey
        keyField string
    }{
        "a typed-nil rsa private key":                       {securitycontract.JwtKey{KeyId: "k", Algorithm: JwtAlgorithmRs256, PrivateKey: (*rsa.PrivateKey)(nil)}, "JwtKey.PrivateKey"},
        "a typed-nil ecdsa private key":                     {securitycontract.JwtKey{KeyId: "k", Algorithm: JwtAlgorithmEs256, PrivateKey: (*ecdsa.PrivateKey)(nil)}, "JwtKey.PrivateKey"},
        "a typed-nil rsa public key":                        {securitycontract.JwtKey{KeyId: "k", Algorithm: JwtAlgorithmRs256, PublicKey: (*rsa.PublicKey)(nil)}, "JwtKey.PublicKey"},
        "a typed-nil ecdsa public key":                      {securitycontract.JwtKey{KeyId: "k", Algorithm: JwtAlgorithmEs256, PublicKey: (*ecdsa.PublicKey)(nil)}, "JwtKey.PublicKey"},
        "an rsa public key without n":                       {securitycontract.JwtKey{KeyId: "k", Algorithm: JwtAlgorithmRs256, PublicKey: &rsa.PublicKey{E: 65537}}, "JwtKey.PublicKey"},
        "an rsa public key with e of 1":                     {securitycontract.JwtKey{KeyId: "k", Algorithm: JwtAlgorithmRs256, PublicKey: &rsa.PublicKey{N: jwtTestRsaKey(t, 0).N, E: 1}}, "JwtKey.PublicKey"},
        "a zero rsa private key":                            {securitycontract.JwtKey{KeyId: "k", Algorithm: JwtAlgorithmRs256, PrivateKey: &rsa.PrivateKey{}}, "JwtKey.PrivateKey"},
        "an ecdsa public key without x":                     {securitycontract.JwtKey{KeyId: "k", Algorithm: JwtAlgorithmEs256, PublicKey: &ecdsa.PublicKey{Curve: elliptic.P256(), Y: big.NewInt(1)}}, "JwtKey.PublicKey"},
        "an ecdsa public key without y":                     {securitycontract.JwtKey{KeyId: "k", Algorithm: JwtAlgorithmEs256, PublicKey: &ecdsa.PublicKey{Curve: elliptic.P256(), X: big.NewInt(1)}}, "JwtKey.PublicKey"},
        "an ecdsa point off its curve":                      {securitycontract.JwtKey{KeyId: "k", Algorithm: JwtAlgorithmEs256, PublicKey: &ecdsa.PublicKey{Curve: elliptic.P256(), X: big.NewInt(1), Y: big.NewInt(1)}}, "JwtKey.PublicKey"},
        "an rsa private key without its private exponent":   {securitycontract.JwtKey{KeyId: "k", Algorithm: JwtAlgorithmRs256, PrivateKey: &rsa.PrivateKey{PublicKey: rsaKey.PublicKey, Primes: rsaKey.Primes}}, "JwtKey.PrivateKey"},
        "an rsa private key another public key names":       {securitycontract.JwtKey{KeyId: "k", Algorithm: JwtAlgorithmRs256, PrivateKey: rsaKey, PublicKey: jwtTestRsaKey(t, 1).Public()}, "JwtKey.PublicKey"},
        "an ecdsa private key without its scalar":           {securitycontract.JwtKey{KeyId: "k", Algorithm: JwtAlgorithmEs256, PrivateKey: ecKeyWithScalar(nil)}, "JwtKey.PrivateKey"},
        "an ecdsa private key with a zero scalar":           {securitycontract.JwtKey{KeyId: "k", Algorithm: JwtAlgorithmEs256, PrivateKey: ecKeyWithScalar(big.NewInt(0))}, "JwtKey.PrivateKey"},
        "an ecdsa private key with a negative scalar":       {securitycontract.JwtKey{KeyId: "k", Algorithm: JwtAlgorithmEs256, PrivateKey: ecKeyWithScalar(new(big.Int).Neg(ecKey.D))}, "JwtKey.PrivateKey"},
        "an ecdsa private key with the curve's order":       {securitycontract.JwtKey{KeyId: "k", Algorithm: JwtAlgorithmEs256, PrivateKey: ecKeyWithScalar(elliptic.P256().Params().N)}, "JwtKey.PrivateKey"},
        "an ecdsa private key holding another key's scalar": {securitycontract.JwtKey{KeyId: "k", Algorithm: JwtAlgorithmEs256, PrivateKey: ecKeyWithScalar(otherEcKey.D)}, "JwtKey.PrivateKey"},
        "an ecdsa private key without its curve":            {securitycontract.JwtKey{KeyId: "k", Algorithm: JwtAlgorithmEs256, PrivateKey: &ecdsa.PrivateKey{D: ecKey.D}, PublicKey: ecKey.Public()}, "JwtKey.PrivateKey"},
        "an ecdsa private key without its public point":     {securitycontract.JwtKey{KeyId: "k", Algorithm: JwtAlgorithmEs256, PrivateKey: &ecdsa.PrivateKey{PublicKey: ecdsa.PublicKey{Curve: elliptic.P256()}, D: ecKey.D}}, "JwtKey.PrivateKey"},
        "an ecdsa private key another public key names":     {securitycontract.JwtKey{KeyId: "k", Algorithm: JwtAlgorithmEs256, PrivateKey: ecKey, PublicKey: otherEcKey.Public()}, "JwtKey.PublicKey"},
        "an rsa public key with an even modulus":            {securitycontract.JwtKey{KeyId: "k", Algorithm: JwtAlgorithmRs256, PublicKey: &rsa.PublicKey{N: new(big.Int).Add(rsaKey.N, big.NewInt(1)), E: 65537}}, "JwtKey.PublicKey"},
        "an rsa public key with a negative modulus":         {securitycontract.JwtKey{KeyId: "k", Algorithm: JwtAlgorithmRs256, PublicKey: &rsa.PublicKey{N: new(big.Int).Neg(rsaKey.N), E: 65537}}, "JwtKey.PublicKey"},
        "an rsa public key with an even exponent":           {securitycontract.JwtKey{KeyId: "k", Algorithm: JwtAlgorithmRs256, PublicKey: &rsa.PublicKey{N: rsaKey.N, E: 65536}}, "JwtKey.PublicKey"},
        "an rsa public key with an exponent above 2^31-1":   {securitycontract.JwtKey{KeyId: "k", Algorithm: JwtAlgorithmRs256, PublicKey: &rsa.PublicKey{N: rsaKey.N, E: int(exponentAboveLimit)}}, "JwtKey.PublicKey"},
    } {
        t.Run(name, func(t *testing.T) {
            defer func() {
                refusal, isRefusal := recover().(*exception.Error)
                if false == isRefusal {
                    t.Fatalf("expected a named refusal, got %v", refusal)
                }

                if "k" != refusal.Context()["keyId"] || testCase.keyField != refusal.Context()["keyField"] || "JwtKeyRingConfig.Keys" != refusal.Context()["field"] {
                    t.Fatalf("expected the key id, %s and the ring's field named, got %q %v", testCase.keyField, refusal.Message(), refusal.Context())
                }
            }()

            NewJwtKeyRing(JwtKeyRingConfig{
                Keys: []securitycontract.JwtKey{
                    testCase.key,
                    {KeyId: "current", Algorithm: JwtAlgorithmHs256, Secret: []byte(thirtyTwoByteSecret)},
                },
                CurrentKeyId: "current",
            })
        })
    }
}

func TestNewJwtKeyRing_AnEcdsaScalarOutsideTheCurvesOrderIsRefusedAsSuch(t *testing.T) {
    ecKey := jwtTestEcdsaKey(t, elliptic.P256())

    for _, scalar := range []*big.Int{big.NewInt(0), elliptic.P256().Params().N, new(big.Int).Lsh(big.NewInt(1), 300)} {
        func() {
            defer func() {
                refusal, isRefusal := recover().(*exception.Error)
                if false == isRefusal || "jwt es256 private key scalar is not between 1 and the order of p-256" != refusal.Message() {
                    t.Fatalf("%s: expected the scalar refused as out of range, got %v", scalar, refusal)
                }
            }()

            NewJwtKeyRing(JwtKeyRingConfig{Keys: []securitycontract.JwtKey{{KeyId: "k", Algorithm: JwtAlgorithmEs256, PrivateKey: &ecdsa.PrivateKey{PublicKey: ecKey.PublicKey, D: scalar}}}, CurrentKeyId: "k"})
        }()
    }
}

func TestJwtKeyRing_HoldsItsOwnCopyOfASecret(t *testing.T) {
    secret := []byte(thirtyTwoByteSecret)
    ring := NewJwtKeyRing(JwtKeyRingConfig{Keys: []securitycontract.JwtKey{{KeyId: "hmac-1", Algorithm: JwtAlgorithmHs256, Secret: secret}}, CurrentKeyId: "hmac-1"})

    secret[0] = 'X'

    signingKey, _ := ring.SigningKey(testRuntime())
    if thirtyTwoByteSecret != string(signingKey.Secret) {
        t.Fatalf("expected the caller's later write not to reach the ring, got %q", signingKey.Secret)
    }

    signingKey.Secret[0] = 'Y'

    verificationKeys, _ := ring.VerificationKeys(testRuntime(), securitycontract.JwtKeyQuery{KeyId: "hmac-1", Algorithm: JwtAlgorithmHs256})
    if 1 != len(verificationKeys) || thirtyTwoByteSecret != string(verificationKeys[0].Secret) {
        t.Fatalf("expected a reader's write not to reach the ring, got %+v", verificationKeys)
    }

    verificationKeys[0].Secret[1] = 'Z'

    again, _ := ring.SigningKey(testRuntime())
    if thirtyTwoByteSecret != string(again.Secret) {
        t.Fatalf("expected a verifier's write not to reach the ring, got %q", again.Secret)
    }
}
