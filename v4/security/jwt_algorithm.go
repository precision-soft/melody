package security

import (
    "crypto"
    "crypto/ecdsa"
    "crypto/elliptic"
    "crypto/hmac"
    "crypto/rand"
    "crypto/rsa"
    "crypto/sha256"
    "encoding/asn1"
    "math/big"

    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
    securitycontract "github.com/precision-soft/melody/v4/security/contract"
)

/* JwtAlgorithmHs256 is HMAC with SHA-256, a key's Secret of at least 32 bytes. */
const JwtAlgorithmHs256 = "HS256"

/* JwtAlgorithmRs256 is RSASSA-PKCS1-v1_5 with SHA-256, an RSA key of at least 2048 bits. */
const JwtAlgorithmRs256 = "RS256"

/* JwtAlgorithmEs256 is ECDSA on P-256 with SHA-256, its signature the 64 bytes of R and S each padded to 32, as RFC 7518 writes it, never DER. */
const JwtAlgorithmEs256 = "ES256"

/* minimumRsaKeyBits is the smallest RSA modulus RFC 7518 admits for RS256 */
const minimumRsaKeyBits = 2048

/* maximumRsaPublicExponent is the largest public exponent crypto/rsa verifies with */
const maximumRsaPublicExponent = 1<<31 - 1

/* es256CoordinateLength is the byte length of one P-256 coordinate, and of R and S in an ES256 signature */
const es256CoordinateLength = 32

func isImplementedJwtAlgorithm(algorithm string) bool {
    return JwtAlgorithmHs256 == algorithm || JwtAlgorithmRs256 == algorithm || JwtAlgorithmEs256 == algorithm
}

/* jwtVerificationKey answers the public half a key verifies with, read from the private half when the public one is left out; the key's own Algorithm decides the type it must be, never the token */
func jwtVerificationKey(key securitycontract.JwtKey) crypto.PublicKey {
    if nil != key.PublicKey {
        return key.PublicKey
    }

    if nil != key.PrivateKey {
        return key.PrivateKey.Public()
    }

    return nil
}

/* judgeJwtKey answers why a key cannot serve its algorithm, nil when it can; requirePrivate asks for the half a signature needs */
func judgeJwtKey(key securitycontract.JwtKey, requirePrivate bool) error {
    keyContext := func(keyField string) exceptioncontract.Context {
        return exceptioncontract.Context{"keyId": key.KeyId, "algorithm": key.Algorithm, "keyField": keyField}
    }

    switch key.Algorithm {
    case JwtAlgorithmHs256:
        if nil != key.PrivateKey {
            return exception.NewError("jwt hs256 key carries an asymmetric key", keyContext("JwtKey.PrivateKey"), nil)
        }

        if nil != key.PublicKey {
            return exception.NewError("jwt hs256 key carries an asymmetric key", keyContext("JwtKey.PublicKey"), nil)
        }

        if minimumHmacSha256SecretLength > len(key.Secret) {
            shortSecret := shortSecretContext("keyId", key.KeyId, len(key.Secret), minimumHmacSha256SecretLength)
            shortSecret["algorithm"] = key.Algorithm
            shortSecret["keyField"] = "JwtKey.Secret"

            return exception.NewError("jwt secret is shorter than its minimum, the 32 bytes RFC 7518 asks of an HS256 key", shortSecret, nil)
        }

        return nil
    case JwtAlgorithmRs256, JwtAlgorithmEs256:
        if 0 != len(key.Secret) {
            return exception.NewError("jwt asymmetric key carries a secret", keyContext("JwtKey.Secret"), nil)
        }

        /* a typed-nil private half would reach Public as a nil dereference; a typed-nil public half is refused below as no public key */
        if nil != key.PrivateKey && true == exception.IsNil(key.PrivateKey) {
            return exception.NewError("jwt key private half is a typed nil", keyContext("JwtKey.PrivateKey"), nil)
        }

        if privateErr := judgeJwtPrivateHalf(key.PrivateKey, keyContext); nil != privateErr {
            return privateErr
        }

        if true == requirePrivate && nil == key.PrivateKey {
            return exception.NewError("jwt signing key carries no private key", keyContext("JwtKey.PrivateKey"), nil)
        }

        publicKeyField := "JwtKey.PublicKey"
        if nil == key.PublicKey {
            publicKeyField = "JwtKey.PrivateKey"
        }

        publicKey := jwtVerificationKey(key)
        if true == exception.IsNil(publicKey) {
            return exception.NewError("jwt asymmetric key carries no public key", keyContext(publicKeyField), nil)
        }

        if JwtAlgorithmRs256 == key.Algorithm {
            rsaKey, isRsa := publicKey.(*rsa.PublicKey)
            if false == isRsa {
                return exception.NewError("jwt rs256 key is not an rsa key", keyContext(publicKeyField), nil)
            }

            /* an even or negative modulus, an even exponent and one crypto/rsa refuses verify nothing, so they are told at construction rather than as every token's mismatch */
            if nil == rsaKey.N || 0 >= rsaKey.N.Sign() || 0 == rsaKey.N.Bit(0) || 2 > rsaKey.E || 0 == rsaKey.E%2 || maximumRsaPublicExponent < rsaKey.E {
                return exception.NewError("jwt rs256 key has no odd positive modulus or no odd exponent between 3 and 2^31-1", keyContext(publicKeyField), nil)
            }

            if minimumRsaKeyBits > rsaKey.N.BitLen() {
                shortKey := keyContext(publicKeyField)
                shortKey["bits"] = rsaKey.N.BitLen()
                shortKey["minimumBits"] = minimumRsaKeyBits

                return exception.NewError("jwt rs256 key is shorter than 2048 bits", shortKey, nil)
            }
        } else {
            ecdsaKey, isEcdsa := publicKey.(*ecdsa.PublicKey)
            if false == isEcdsa || elliptic.P256() != ecdsaKey.Curve {
                return exception.NewError("jwt es256 key is not a p-256 ecdsa key", keyContext(publicKeyField), nil)
            }

            /* a point off the curve verifies nothing, so it is told at construction rather than as every token's mismatch */
            if nil == ecdsaKey.X || nil == ecdsaKey.Y || false == ecdsaKey.Curve.IsOnCurve(ecdsaKey.X, ecdsaKey.Y) {
                return exception.NewError("jwt es256 key is not a point on p-256", keyContext(publicKeyField), nil)
            }
        }

        if nil != key.PrivateKey && nil != key.PublicKey {
            comparable, isComparable := key.PublicKey.(interface{ Equal(crypto.PublicKey) bool })
            if false == isComparable || false == comparable.Equal(key.PrivateKey.Public()) {
                return exception.NewError("jwt key public half does not match its private half", keyContext("JwtKey.PublicKey"), nil)
            }
        }

        return nil
    default:
        return exception.NewError("jwt algorithm is not supported", keyContext("JwtKey.Algorithm"), nil)
    }
}

/* judgeJwtPrivateHalf refuses a private half of crypto's own key types that cannot sign, which Public and Sign read without judging; another crypto.Signer is its owner's to judge */
func judgeJwtPrivateHalf(privateKey crypto.Signer, keyContext func(keyField string) exceptioncontract.Context) error {
    switch typedKey := privateKey.(type) {
    case *rsa.PrivateKey:
        if nil == typedKey.N || nil == typedKey.D || 0 >= typedKey.D.Sign() {
            return exception.NewError("jwt rs256 private key has no modulus or no private exponent", keyContext("JwtKey.PrivateKey"), nil)
        }
    case *ecdsa.PrivateKey:
        if elliptic.P256() != typedKey.Curve {
            return exception.NewError("jwt es256 key is not a p-256 ecdsa key", keyContext("JwtKey.PrivateKey"), nil)
        }

        if nil == typedKey.D || 0 >= typedKey.D.Sign() || 0 <= typedKey.D.Cmp(typedKey.Curve.Params().N) {
            return exception.NewError("jwt es256 private key scalar is not between 1 and the order of p-256", keyContext("JwtKey.PrivateKey"), nil)
        }

        if nil == typedKey.X || nil == typedKey.Y {
            return exception.NewError("jwt es256 private key does not match its own public point", keyContext("JwtKey.PrivateKey"), nil)
        }

        ecdhPrivateKey, privateErr := typedKey.ECDH()
        ecdhPublicKey, publicErr := typedKey.PublicKey.ECDH()
        if nil != privateErr || nil != publicErr || false == ecdhPublicKey.Equal(ecdhPrivateKey.PublicKey()) {
            return exception.NewError("jwt es256 private key does not match its own public point", keyContext("JwtKey.PrivateKey"), nil)
        }
    }

    return nil
}

/* signJwt signs the signing input under the key's own algorithm; the key was judged with its private half */
func signJwt(key securitycontract.JwtKey, signingInput string) ([]byte, error) {
    if JwtAlgorithmHs256 == key.Algorithm {
        return signHmacSha256(signingInput, key.Secret), nil
    }

    digest := sha256.Sum256([]byte(signingInput))

    signature, signErr := signDigestWithoutPanic(key.PrivateKey, digest[:])
    if nil != signErr {
        return nil, signErr
    }

    if JwtAlgorithmRs256 == key.Algorithm {
        return signature, nil
    }

    return es256RawSignature(signature)
}

/* signDigestWithoutPanic answers a signer's panic as an error, since the issuer documents an error and a crypto.Signer the framework does not own is judged by its type alone */
func signDigestWithoutPanic(signer crypto.Signer, digest []byte) (signature []byte, signErr error) {
    defer func() {
        if recovered := recover(); nil != recovered {
            signature = nil
            signErr = exception.NewError("jwt private key panicked while signing", nil, nil)
        }
    }()

    return signer.Sign(rand.Reader, digest, crypto.SHA256)
}

/* es256RawSignature turns the ASN.1 signature crypto.Signer answers into the fixed-width R || S a JWS carries */
func es256RawSignature(derSignature []byte) ([]byte, error) {
    var parsed struct {
        R *big.Int
        S *big.Int
    }

    rest, parseErr := asn1.Unmarshal(derSignature, &parsed)
    if nil != parseErr || 0 != len(rest) {
        return nil, exception.NewError("jwt es256 signature is not an ecdsa signature", nil, parseErr)
    }

    /* a coordinate wider than its slot would panic in FillBytes, and no valid P-256 signature carries one */
    if 1 != parsed.R.Sign() || 1 != parsed.S.Sign() || 8*es256CoordinateLength < parsed.R.BitLen() || 8*es256CoordinateLength < parsed.S.BitLen() {
        return nil, exception.NewError("jwt es256 signature coordinate is out of range", nil, nil)
    }

    raw := make([]byte, 2*es256CoordinateLength)
    parsed.R.FillBytes(raw[:es256CoordinateLength])
    parsed.S.FillBytes(raw[es256CoordinateLength:])

    return raw, nil
}

/* verifyJwtSignature checks the signature under the key's own algorithm; the caller matched that algorithm to the token's */
func verifyJwtSignature(key securitycontract.JwtKey, signingInput string, signature []byte) bool {
    if JwtAlgorithmHs256 == key.Algorithm {
        return hmac.Equal(signature, signHmacSha256(signingInput, key.Secret))
    }

    digest := sha256.Sum256([]byte(signingInput))
    publicKey := jwtVerificationKey(key)

    if JwtAlgorithmRs256 == key.Algorithm {
        return nil == rsa.VerifyPKCS1v15(publicKey.(*rsa.PublicKey), crypto.SHA256, digest[:], signature)
    }

    if 2*es256CoordinateLength != len(signature) {
        return false
    }

    signatureR := new(big.Int).SetBytes(signature[:es256CoordinateLength])
    signatureS := new(big.Int).SetBytes(signature[es256CoordinateLength:])

    return ecdsa.Verify(publicKey.(*ecdsa.PublicKey), digest[:], signatureR, signatureS)
}

func signHmacSha256(signingInput string, secret []byte) []byte {
    hasher := hmac.New(sha256.New, secret)
    hasher.Write([]byte(signingInput))
    return hasher.Sum(nil)
}
