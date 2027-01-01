package security

import (
    "crypto"
    "crypto/ecdsa"
    "crypto/elliptic"
    "crypto/rand"
    "crypto/rsa"
    "crypto/sha256"
    "encoding/asn1"
    "encoding/base64"
    "io"
    "math/big"
    "strings"
    "testing"

    "github.com/precision-soft/melody/v4/exception"
    securitycontract "github.com/precision-soft/melody/v4/security/contract"
)

func TestJwtIssuer_AnEs256SignatureIsTheJoseRawForm(t *testing.T) {
    privateKey := jwtTestEcdsaKey(t, elliptic.P256())
    ring := NewJwtKeyRing(JwtKeyRingConfig{Keys: []securitycontract.JwtKey{{KeyId: "ec-1", Algorithm: JwtAlgorithmEs256, PrivateKey: privateKey}}, CurrentKeyId: "ec-1"})

    for range 16 {
        tokenString, issueErr := NewJwtIssuer(ring, JwtIssuerConfig{}).Issue(testRuntime(), JwtIssueOptions{Subject: "user-7"})
        if nil != issueErr {
            t.Fatalf("issue: %v", issueErr)
        }

        parts := strings.Split(tokenString, ".")
        signature, _ := base64.RawURLEncoding.DecodeString(parts[2])
        if 64 != len(signature) {
            t.Fatalf("expected the 64-byte R || S form, got %d bytes", len(signature))
        }

        digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
        if false == ecdsa.Verify(&privateKey.PublicKey, digest[:], new(big.Int).SetBytes(signature[:32]), new(big.Int).SetBytes(signature[32:])) {
            t.Fatalf("expected R and S at their fixed offsets")
        }
    }
}

func TestJwtTokenValidator_ADerEncodedEs256SignatureIsRefused(t *testing.T) {
    privateKey := jwtTestEcdsaKey(t, elliptic.P256())
    ring := NewJwtKeyRing(JwtKeyRingConfig{Keys: []securitycontract.JwtKey{{KeyId: "ec-1", Algorithm: JwtAlgorithmEs256, PrivateKey: privateKey}}, CurrentKeyId: "ec-1"})

    signingInput := jwtTestSigningInput(map[string]any{"alg": JwtAlgorithmEs256, "typ": "JWT", "kid": "ec-1"}, keySetTestClaims())
    digest := sha256.Sum256([]byte(signingInput))

    derSignature, signErr := privateKey.Sign(rand.Reader, digest[:], crypto.SHA256)
    if nil != signErr {
        t.Fatalf("sign: %v", signErr)
    }

    _, validateErr := NewJwtTokenValidator(ring, JwtTokenValidatorConfig{}).Validate(testRuntime(), signingInput+"."+base64.RawURLEncoding.EncodeToString(derSignature))
    if nil == validateErr || "jwt signature mismatch" != validateErr.Error() {
        t.Fatalf("expected the DER signature refused, got %v", validateErr)
    }
}

func jwtTestEs256Signature(t *testing.T, privateKey *ecdsa.PrivateKey, signingInput string) []byte {
    t.Helper()

    digest := sha256.Sum256([]byte(signingInput))

    derSignature, signErr := privateKey.Sign(rand.Reader, digest[:], crypto.SHA256)
    if nil != signErr {
        t.Fatalf("sign: %v", signErr)
    }

    signature, rawErr := es256RawSignature(derSignature)
    if nil != rawErr {
        t.Fatalf("raw: %v", rawErr)
    }

    return signature
}

func TestJwtTokenValidator_AnEs256SignatureOfAnotherLengthIsRefusedNeverAPanic(t *testing.T) {
    privateKey := jwtTestEcdsaKey(t, elliptic.P256())
    ring := NewJwtKeyRing(JwtKeyRingConfig{Keys: []securitycontract.JwtKey{{KeyId: "ec-1", Algorithm: JwtAlgorithmEs256, PrivateKey: privateKey}}, CurrentKeyId: "ec-1"})
    validator := NewJwtTokenValidator(ring, JwtTokenValidatorConfig{})

    /* the 63-byte form needs an S whose first byte is zero, one signature in 256 */
    var signingInput string
    var signature []byte
    for attempt := 0; 65536 > attempt; attempt++ {
        claims := keySetTestClaims()
        claims["attempt"] = attempt
        signingInput = jwtTestSigningInput(map[string]any{"alg": JwtAlgorithmEs256, "typ": "JWT", "kid": "ec-1"}, claims)
        signature = jwtTestEs256Signature(t, privateKey, signingInput)

        if 0 == signature[es256CoordinateLength] {
            break
        }
    }

    if 0 != signature[es256CoordinateLength] {
        t.Fatalf("expected a signature whose S starts with a zero byte")
    }

    if _, validateErr := validator.Validate(testRuntime(), signingInput+"."+base64.RawURLEncoding.EncodeToString(signature)); nil != validateErr {
        t.Fatalf("expected the 64-byte form to verify, got %v", validateErr)
    }

    rWithShortS := append(append([]byte{}, signature[:es256CoordinateLength]...), signature[es256CoordinateLength+1:]...)
    rWithLongS := append(append(append([]byte{}, signature[:es256CoordinateLength]...), 0), signature[es256CoordinateLength:]...)

    for name, malformed := range map[string][]byte{
        "0 bytes":  {},
        "10 bytes": signature[:10],
        "63 bytes": rWithShortS,
        "65 bytes": rWithLongS,
    } {
        t.Run(name, func(t *testing.T) {
            _, validateErr := validator.Validate(testRuntime(), signingInput+"."+base64.RawURLEncoding.EncodeToString(malformed))
            if nil == validateErr || "jwt signature mismatch" != validateErr.Error() {
                t.Fatalf("expected a %s signature refused as malformed, got %v", name, validateErr)
            }
        })
    }
}

func TestJwtTokenValidator_AMalformedAsymmetricKeyOfACustomSetIsTheSetsFailure(t *testing.T) {
    rsaKey := jwtTestRsaKey(t, 0)
    ecKey := jwtTestEcdsaKey(t, elliptic.P256())

    shortRsa, generateErr := rsa.GenerateKey(rand.Reader, 1024)
    if nil != generateErr {
        t.Fatalf("generate: %v", generateErr)
    }

    rsaSigningInput := jwtTestSigningInput(map[string]any{"alg": JwtAlgorithmRs256, "typ": "JWT"}, keySetTestClaims())
    rsaDigest := sha256.Sum256([]byte(rsaSigningInput))
    rsaSignature, _ := rsa.SignPKCS1v15(rand.Reader, rsaKey, crypto.SHA256, rsaDigest[:])
    shortRsaSignature, _ := rsa.SignPKCS1v15(rand.Reader, shortRsa, crypto.SHA256, rsaDigest[:])

    ecSigningInput := jwtTestSigningInput(map[string]any{"alg": JwtAlgorithmEs256, "typ": "JWT"}, keySetTestClaims())
    ecSignature := jwtTestEs256Signature(t, ecKey, ecSigningInput)

    for name, testCase := range map[string]struct {
        key         securitycontract.JwtKey
        tokenString string
    }{
        "a typed-nil rsa public key":     {securitycontract.JwtKey{Algorithm: JwtAlgorithmRs256, PublicKey: (*rsa.PublicKey)(nil)}, rsaSigningInput + "." + base64.RawURLEncoding.EncodeToString(rsaSignature)},
        "a typed-nil rsa private key":    {securitycontract.JwtKey{Algorithm: JwtAlgorithmRs256, PrivateKey: (*rsa.PrivateKey)(nil)}, rsaSigningInput + "." + base64.RawURLEncoding.EncodeToString(rsaSignature)},
        "a zero rsa public key":          {securitycontract.JwtKey{Algorithm: JwtAlgorithmRs256, PublicKey: &rsa.PublicKey{}}, rsaSigningInput + "." + base64.RawURLEncoding.EncodeToString(rsaSignature)},
        "a 1024-bit rsa public key":      {securitycontract.JwtKey{Algorithm: JwtAlgorithmRs256, PublicKey: shortRsa.Public()}, rsaSigningInput + "." + base64.RawURLEncoding.EncodeToString(shortRsaSignature)},
        "a typed-nil ecdsa public key":   {securitycontract.JwtKey{Algorithm: JwtAlgorithmEs256, PublicKey: (*ecdsa.PublicKey)(nil)}, ecSigningInput + "." + base64.RawURLEncoding.EncodeToString(ecSignature)},
        "an ecdsa key without its point": {securitycontract.JwtKey{Algorithm: JwtAlgorithmEs256, PublicKey: &ecdsa.PublicKey{Curve: elliptic.P256()}}, ecSigningInput + "." + base64.RawURLEncoding.EncodeToString(ecSignature)},
        "an ecdsa point off its curve":   {securitycontract.JwtKey{Algorithm: JwtAlgorithmEs256, PublicKey: &ecdsa.PublicKey{Curve: elliptic.P256(), X: big.NewInt(1), Y: big.NewInt(1)}}, ecSigningInput + "." + base64.RawURLEncoding.EncodeToString(ecSignature)},
    } {
        t.Run(name, func(t *testing.T) {
            keySet := &stubJwtKeySet{keys: []securitycontract.JwtKey{testCase.key}}

            _, validateErr := NewJwtTokenValidator(keySet, JwtTokenValidatorConfig{}).Validate(testRuntime(), testCase.tokenString)
            if nil == validateErr || "jwt key cannot verify under its algorithm" != validateErr.Error() {
                t.Fatalf("expected the key refused as the set's failure, got %v", validateErr)
            }

            if false == exception.IsInfrastructureFailure(validateErr) {
                t.Fatalf("expected the refusal marked as an infrastructure failure, got %v", validateErr)
            }
        })
    }
}

type panickingJwtSigner struct {
    publicKey crypto.PublicKey
}

func (instance *panickingJwtSigner) Public() crypto.PublicKey {
    return instance.publicKey
}

func (instance *panickingJwtSigner) Sign(random io.Reader, digest []byte, options crypto.SignerOpts) ([]byte, error) {
    panic("signer broken")
}

func TestJwtIssuer_APrivateKeyThatPanicsWhileSigningIsAnErrorNeverAPanic(t *testing.T) {
    key := securitycontract.JwtKey{KeyId: "k", Algorithm: JwtAlgorithmEs256, PrivateKey: &panickingJwtSigner{publicKey: jwtTestEcdsaKey(t, elliptic.P256()).Public()}}

    tokenString, issueErr := NewJwtIssuer(&staticJwtSigningKeySource{key: key}, JwtIssuerConfig{}).Issue(testRuntime(), JwtIssueOptions{Subject: "user-7"})
    if nil == issueErr || "" != tokenString {
        t.Fatalf("expected the panic answered as an error, got %q %v", tokenString, issueErr)
    }
}

func TestEs256RawSignature_AnOverWideOrNonPositiveCoordinateIsRefusedNeverAPanic(t *testing.T) {
    overWide := new(big.Int).Lsh(big.NewInt(1), 8*es256CoordinateLength)

    for name, coordinates := range map[string][2]*big.Int{
        "over-wide r": {overWide, big.NewInt(1)},
        "over-wide s": {big.NewInt(1), overWide},
        "zero r":      {big.NewInt(0), big.NewInt(1)},
        "negative s":  {big.NewInt(1), big.NewInt(-1)},
    } {
        derSignature, marshalErr := asn1.Marshal(struct{ R, S *big.Int }{coordinates[0], coordinates[1]})
        if nil != marshalErr {
            t.Fatalf("%s: marshal: %v", name, marshalErr)
        }

        signature, rawErr := es256RawSignature(derSignature)
        if nil == rawErr || nil != signature || "jwt es256 signature coordinate is out of range" != rawErr.Error() {
            t.Fatalf("%s: expected the coordinate refused, got %v %v", name, signature, rawErr)
        }
    }
}
