package config

import (
    "strings"
    "time"

    "github.com/precision-soft/melody/v4/.example/security"
    "github.com/precision-soft/melody/v4/bound"
    melodyexception "github.com/precision-soft/melody/v4/exception"
    melodyexceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
    melodysecurity "github.com/precision-soft/melody/v4/security"
    melodysecuritycontract "github.com/precision-soft/melody/v4/security/contract"
)

const (
    /* the development values of APP_JWT_SECRET and APP_JWT_PREVIOUS_SECRET, the ones .env commits: public, so outside development either refuses the boot */
    exampleJwtSecret         = "melody-example-signing-secret-change-me"
    exampleJwtPreviousSecret = "melody-example-previous-signing-secret-change-me"

    /* a blank key id takes these; a key id names a secret, so a rotation moves the pair, never the secret alone */
    exampleJwtKeyId         = "example-jwt-2"
    exampleJwtPreviousKeyId = "example-jwt-1"

    /* tokenRevocationEpochSkew widens a revoke-all two seconds past the instant it was drawn: the replicas behind the balancer issue and revoke on clocks that may differ by that much, so a token another node stamped just after the revoke, on a clock behind this one's, is still refused; the price is that a sign-in inside those two seconds signs in once more */
    tokenRevocationEpochSkew = 2 * time.Second
)

/* exampleJwtKeys are the HS256 keys of the token firewall: the current one signs and verifies, the previous one, when it holds a secret, only verifies, so a token issued before a rotation keeps working until it expires */
func exampleJwtKeys(keyId string, secret []byte, previousKeyId string, previousSecret []byte) []melodysecuritycontract.JwtKey {
    keys := []melodysecuritycontract.JwtKey{{KeyId: keyId, Algorithm: melodysecurity.JwtAlgorithmHs256, Secret: secret}}
    if 0 < len(previousSecret) {
        keys = append(keys, melodysecuritycontract.JwtKey{KeyId: previousKeyId, Algorithm: melodysecurity.JwtAlgorithmHs256, Secret: previousSecret})
    }

    return keys
}

/* exampleJwtConfig is the configuration the token firewall verifies bearer tokens with */
func exampleJwtConfig() melodysecurity.JwtConfig {
    return melodysecurity.JwtConfig{
        ScopeClaim:          "scope",
        DeviceClaim:         security.DeviceClaim,
        RevocationEpochSkew: bound.Of(tokenRevocationEpochSkew),
    }
}

func (instance *Module) buildTokenAuth() {
    instance.jwtCurrentKeyId = strings.TrimSpace(instance.parameterValue(parameterJwtKeyId))
    previousKeyId := strings.TrimSpace(instance.parameterValue(parameterJwtPreviousKeyId))

    /* both committed secrets are public, so outside development neither key may hold either of them: the previous key is where a rotation moves the committed current one */
    secret := instance.credential(environmentKeyJwtSecret, parameterJwtSecret, exampleJwtSecret, exampleJwtPreviousSecret)
    previousSecret := instance.optionalCredential(environmentKeyJwtPreviousSecret, parameterJwtPreviousSecret, exampleJwtPreviousSecret, exampleJwtSecret)

    if "" != previousSecret {
        refuseJwtPreviousKeyRepeatingTheCurrent(instance.jwtCurrentKeyId, secret, previousKeyId, previousSecret)
    }

    instance.jwtKeys = exampleJwtKeys(instance.jwtCurrentKeyId, []byte(secret), previousKeyId, []byte(previousSecret))

    jwtConfig := exampleJwtConfig()
    jwtConfig.RevocationEpochStore = security.ResolvedTokenStore{}
    instance.tokenValidator = melodysecurity.NewJwtTokenValidator(
        melodysecurity.NewJwtKeyRing(melodysecurity.JwtKeyRingConfig{Keys: instance.jwtKeys, CurrentKeyId: instance.jwtCurrentKeyId}),
        jwtConfig,
    )

    instance.opaqueTokenStore = melodysecurity.NewInMemoryTokenStore(melodysecurity.InMemoryTokenStoreConfig{})

    instance.opaqueTokenValidator = melodysecurity.NewOpaqueTokenValidator(security.ResolvedTokenStore{})
}

/* refuseJwtPreviousKeyRepeatingTheCurrent panics the boot, naming the environment key, when the previous key repeats the current key id or secret: a rotation that moved nothing */
func refuseJwtPreviousKeyRepeatingTheCurrent(keyId string, secret string, previousKeyId string, previousSecret string) {
    if keyId == previousKeyId {
        melodyexception.Panic(melodyexception.NewError(
            environmentKeyJwtPreviousKeyId+" names the current key id; the previous key needs an id of its own",
            melodyexceptioncontract.Context{"environmentKey": environmentKeyJwtPreviousKeyId, "conflictsWith": environmentKeyJwtKeyId},
            nil,
        ))
    }

    if secret == previousSecret {
        melodyexception.Panic(melodyexception.NewError(
            environmentKeyJwtPreviousSecret+" holds the current secret; the previous key needs the secret the tokens before the rotation were signed with",
            melodyexceptioncontract.Context{"environmentKey": environmentKeyJwtPreviousSecret, "conflictsWith": environmentKeyJwtSecret},
            nil,
        ))
    }
}
