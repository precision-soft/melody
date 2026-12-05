package security

import (
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
    securitycontract "github.com/precision-soft/melody/v4/security/contract"
)

/* JwtKeyRingConfig is the keys a ring holds and the one new tokens are signed with. */
type JwtKeyRingConfig struct {
    /* Keys each name a KeyId, unique and not empty, and an Algorithm: JwtAlgorithmHs256 with a Secret of at least 32 bytes and no asymmetric key, JwtAlgorithmRs256 with an RSA key of at least 2048 bits, JwtAlgorithmEs256 with a P-256 key, each asymmetric one without a Secret. A key that only verifies carries its PublicKey alone. */
    Keys []securitycontract.JwtKey

    /* CurrentKeyId names the key new tokens are signed with; it must carry its private half, or its Secret. */
    CurrentKeyId string
}

/* NewJwtKeyRing builds a ring of keys told apart by their kid, panicking at construction, naming the field, on no key, an empty or repeated KeyId, a key its algorithm refuses, an algorithm the validator does not implement and a CurrentKeyId no key carries or whose key cannot sign. */
func NewJwtKeyRing(config JwtKeyRingConfig) *JwtKeyRing {
    if 0 == len(config.Keys) {
        exception.Panic(exception.NewError("jwt key ring holds no key", exceptioncontract.Context{"field": "JwtKeyRingConfig.Keys"}, nil))
    }

    keys := make(map[string]securitycontract.JwtKey, len(config.Keys))
    for index, key := range config.Keys {
        if "" == key.KeyId {
            exception.Panic(exception.NewError("jwt key ring key has an empty key id", exceptioncontract.Context{"field": "JwtKeyRingConfig.Keys", "index": index}, nil))
        }

        if _, repeated := keys[key.KeyId]; true == repeated {
            exception.Panic(exception.NewError("jwt key ring key id is repeated", exceptioncontract.Context{"field": "JwtKeyRingConfig.Keys", "keyId": key.KeyId}, nil))
        }

        if judgeErr := judgeJwtKey(key, false); nil != judgeErr {
            refusal := exception.FromError(judgeErr)
            refusal.SetContextValue("field", "JwtKeyRingConfig.Keys")

            exception.Panic(refusal)
        }

        keys[key.KeyId] = copyJwtKey(key)
    }

    current, exists := keys[config.CurrentKeyId]
    if false == exists {
        exception.Panic(exception.NewError("jwt key ring current key id names no key", exceptioncontract.Context{"field": "JwtKeyRingConfig.CurrentKeyId", "keyId": config.CurrentKeyId}, nil))
    }

    if judgeErr := judgeJwtKey(current, true); nil != judgeErr {
        refusal := exception.FromError(judgeErr)
        refusal.SetContextValue("field", "JwtKeyRingConfig.CurrentKeyId")

        exception.Panic(refusal)
    }

    return &JwtKeyRing{
        keys:         keys,
        currentKeyId: config.CurrentKeyId,
    }
}

/* JwtKeyRing is a JwtKeySet and a JwtSigningKeySource over keys held in memory. */
type JwtKeyRing struct {
    keys         map[string]securitycontract.JwtKey
    currentKeyId string
}

/* VerificationKeys answers the key the token's kid names, its public half alone, or no key for a kid the ring does not hold: a token is never tried against every key. */
func (instance *JwtKeyRing) VerificationKeys(
    runtimeInstance containercontract.Runtime,
    query securitycontract.JwtKeyQuery,
) ([]securitycontract.JwtKey, error) {
    key, exists := instance.keys[query.KeyId]
    if false == exists {
        return nil, nil
    }

    verificationKey := copyJwtKey(key)
    verificationKey.PublicKey = jwtVerificationKey(key)
    verificationKey.PrivateKey = nil

    return []securitycontract.JwtKey{verificationKey}, nil
}

func (instance *JwtKeyRing) SigningKey(runtimeInstance containercontract.Runtime) (securitycontract.JwtKey, error) {
    return copyJwtKey(instance.keys[instance.currentKeyId]), nil
}

/* copyJwtKey copies the secret, so neither the caller's slice nor a reader of the ring changes what later tokens are signed and verified with */
func copyJwtKey(key securitycontract.JwtKey) securitycontract.JwtKey {
    if nil != key.Secret {
        key.Secret = append([]byte{}, key.Secret...)
    }

    return key
}

var _ securitycontract.JwtKeySet = (*JwtKeyRing)(nil)

var _ securitycontract.JwtSigningKeySource = (*JwtKeyRing)(nil)
