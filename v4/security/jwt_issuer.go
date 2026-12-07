package security

import (
    "encoding/base64"
    "encoding/json"
    "time"

    "github.com/precision-soft/melody/v4/bound"
    "github.com/precision-soft/melody/v4/clock"
    clockcontract "github.com/precision-soft/melody/v4/clock/contract"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
    securitycontract "github.com/precision-soft/melody/v4/security/contract"
)

var jwtIssuerTtlRule = bound.Rule[time.Duration]{
    Name:    "JwtIssuerConfig.Ttl",
    Default: 15 * time.Minute,
    Minimum: bound.TtlMinimum,
}

/* no Default: an absent per-call ttl takes the issuer's */
var jwtIssueTtlRule = bound.Rule[time.Duration]{
    Name:    "JwtIssueOptions.Ttl",
    Minimum: bound.TtlMinimum,
}

/* JwtClaimRevocationGeneration is the claim JwtIssuer writes JwtIssueOptions.RevocationGeneration under, {"user": n, "device": n, "incarnation": s}, and JwtConfig.RevocationGenerationStore reads. */
const JwtClaimRevocationGeneration = "revocation_generation"

/* jwtRegisteredClaims are the claims the issuer writes itself beside its subject claim; a caller's claim of one of these names is refused, not overwritten */
var jwtRegisteredClaims = []string{"iat", "nbf", "exp", "iss", "aud", JwtClaimRevocationGeneration}

type JwtIssuerConfig struct {
    /* Issuer is written as iss when set. */
    Issuer string

    /* Audience is written as aud when set: one entry as a string, several as an array. */
    Audience []string

    /* SubjectClaim is the claim the subject is written under, the one JwtConfig.SubjectClaim reads, judged alike: sub when left out; a blank name, one with surrounding whitespace and iss, aud, exp, nbf, iat or jti are refused. */
    SubjectClaim string

    /* Ttl is how long a token stays valid from its issue: 15m when left out, at least 1s, unlimited refused. */
    Ttl bound.Duration

    /* Clock is the clock iat, nbf and exp are stamped from; nil uses the system clock. */
    Clock clockcontract.Clock
}

/* JwtIssueOptions is what one token carries beside what the issuer writes. */
type JwtIssueOptions struct {
    /* Subject is written under the issuer's SubjectClaim, sub when left out; empty is refused. */
    Subject string

    /* Claims are written beside the registered ones; a claim named iat, nbf, exp, iss, aud, revocation_generation or the issuer's SubjectClaim is refused. */
    Claims map[string]any

    /* RevocationGeneration is written under JwtClaimRevocationGeneration when set: the generation the token's user and device stand at, read from the store the validator's JwtConfig.RevocationGenerationStore names through RevocationGeneration before the issue, so a RevokeAll landing between the read and the signature revokes the token; nil writes no claim, which a validator under a store refuses. */
    RevocationGeneration *securitycontract.RevocationGeneration

    /* Ttl replaces the issuer's for this token: absent is the issuer's, at least 1s, unlimited refused. */
    Ttl bound.Duration
}

/* NewJwtIssuer builds the issuer of tokens the framework's JwtTokenValidator verifies, signed with the key its source answers, panicking on a nil source by the argument's name and on a ttl or a clock its rule refuses and a SubjectClaim the validator's rule refuses by the field's name. */
func NewJwtIssuer(keys securitycontract.JwtSigningKeySource, config JwtIssuerConfig) *JwtIssuer {
    if true == exception.IsNil(keys) {
        exception.Panic(exception.NewError("jwt issuer signing key source is nil", exceptioncontract.Context{"argument": "keys"}, nil))
    }

    ttl, ttlErr := bound.Resolve(config.Ttl, jwtIssuerTtlRule)
    if nil != ttlErr {
        exception.Panic(exception.FromError(ttlErr))
    }

    clockInstance, clockErr := clock.ResolveOptionalClock(config.Clock, "jwt issuer", "JwtIssuerConfig.Clock")
    if nil != clockErr {
        exception.Panic(exception.FromError(clockErr))
    }

    subjectClaim, subjectClaimErr := resolveJwtSubjectClaim(config.SubjectClaim, "JwtIssuerConfig.SubjectClaim")
    if nil != subjectClaimErr {
        exception.Panic(exception.FromError(subjectClaimErr))
    }

    return &JwtIssuer{
        keys:         keys,
        issuer:       config.Issuer,
        audience:     append([]string{}, config.Audience...),
        subjectClaim: subjectClaim,
        ttl:          ttl.Value,
        clock:        clockInstance,
    }
}

type JwtIssuer struct {
    keys         securitycontract.JwtSigningKeySource
    issuer       string
    audience     []string
    subjectClaim string
    ttl          time.Duration
    clock        clockcontract.Clock
}

/* Issue signs a token for the subject with the source's current key, its header carrying alg, typ and the key's kid. A source that could not answer is returned marked as an infrastructure failure; a key its algorithm refuses, a missing subject, a registered claim among the caller's and a ttl its rule refuses are errors naming what they refuse. */
func (instance *JwtIssuer) Issue(runtimeInstance containercontract.Runtime, options JwtIssueOptions) (string, error) {
    if runtimeErr := containercontract.RefuseNilRuntime(runtimeInstance, "security.JwtIssuer.Issue"); nil != runtimeErr {
        return "", runtimeErr
    }

    if "" == options.Subject {
        return "", exception.NewError("jwt issue subject is empty", exceptioncontract.Context{"field": "JwtIssueOptions.Subject"}, nil)
    }

    for _, registeredClaim := range append([]string{instance.subjectClaim}, jwtRegisteredClaims...) {
        if _, exists := options.Claims[registeredClaim]; true == exists {
            return "", exception.NewError(
                "jwt issue claim is one the issuer writes",
                exceptioncontract.Context{"field": "JwtIssueOptions.Claims", "claim": registeredClaim},
                nil,
            )
        }
    }

    ttlRule := jwtIssueTtlRule
    ttlRule.Default = instance.ttl

    ttl, ttlErr := bound.Resolve(options.Ttl, ttlRule)
    if nil != ttlErr {
        return "", ttlErr
    }

    key, keyErr := instance.keys.SigningKey(runtimeInstance)
    if nil != keyErr {
        return "", exception.NewError("jwt signing key is unavailable", nil, exception.MarkInfrastructureFailure(keyErr))
    }

    if judgeErr := judgeJwtKey(key, true); nil != judgeErr {
        return "", judgeErr
    }

    header := map[string]any{"alg": key.Algorithm, "typ": "JWT"}
    if "" != key.KeyId {
        header["kid"] = key.KeyId
    }

    issuedAt := instance.clock.Now().Unix()

    payload := make(map[string]any, len(options.Claims)+len(jwtRegisteredClaims)+1)
    for name, value := range options.Claims {
        payload[name] = value
    }

    payload[instance.subjectClaim] = options.Subject
    payload["iat"] = issuedAt
    payload["nbf"] = issuedAt
    payload["exp"] = issuedAt + int64(ttl.Value/time.Second)

    if nil != options.RevocationGeneration {
        payload[JwtClaimRevocationGeneration] = *options.RevocationGeneration
    }

    if "" != instance.issuer {
        payload["iss"] = instance.issuer
    }

    if 1 == len(instance.audience) {
        payload["aud"] = instance.audience[0]
    } else if 1 < len(instance.audience) {
        payload["aud"] = instance.audience
    }

    headerJson, headerErr := json.Marshal(header)
    if nil != headerErr {
        return "", exception.NewError("jwt header could not be encoded", nil, headerErr)
    }

    payloadJson, payloadErr := json.Marshal(payload)
    if nil != payloadErr {
        return "", exception.NewError("jwt claims could not be encoded", exceptioncontract.Context{"field": "JwtIssueOptions.Claims"}, payloadErr)
    }

    signingInput := base64.RawURLEncoding.EncodeToString(headerJson) + "." + base64.RawURLEncoding.EncodeToString(payloadJson)

    signature, signErr := signJwt(key, signingInput)
    if nil != signErr {
        return "", exception.NewError("jwt could not be signed", exceptioncontract.Context{"keyId": key.KeyId}, signErr)
    }

    return signingInput + "." + base64.RawURLEncoding.EncodeToString(signature), nil
}
