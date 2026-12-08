package security

import (
    "encoding/base64"
    "encoding/json"
    "math"
    "strings"
    "time"

    "github.com/precision-soft/melody/v4/bound"
    "github.com/precision-soft/melody/v4/clock"
    clockcontract "github.com/precision-soft/melody/v4/clock/contract"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
    "github.com/precision-soft/melody/v4/internal"
    securitycontract "github.com/precision-soft/melody/v4/security/contract"
)

const (
    jwtDefaultSubject      = "sub"
    jwtDefaultRoles        = "roles"
    jwtDefaultAcceptedType = "JWT"
    jwtMaxNumericDate      = 253402300799
)

/* jwtRegisteredClaimsOtherThanTheSubject are the RFC 7519 registered claim names a subject may not travel under */
var jwtRegisteredClaimsOtherThanTheSubject = []string{"iss", "aud", "exp", "nbf", "iat", "jti"}

/* resolveJwtSubjectClaim is the one judgement of the issuer's and the validator's subject claim: sub when left out, a blank name, one with surrounding whitespace and another registered claim's name refused, compared as written since RFC 7519 claim names are case-sensitive */
func resolveJwtSubjectClaim(subjectClaim string, field string) (string, error) {
    if "" == subjectClaim {
        return jwtDefaultSubject, nil
    }

    if strings.TrimSpace(subjectClaim) != subjectClaim {
        return "", exception.NewError("jwt subject claim is blank or carries surrounding whitespace", exceptioncontract.Context{"field": field, "claim": subjectClaim}, nil)
    }

    for _, registeredClaim := range jwtRegisteredClaimsOtherThanTheSubject {
        if registeredClaim == subjectClaim {
            return "", exception.NewError("jwt subject claim names another registered claim", exceptioncontract.Context{"field": field, "claim": subjectClaim}, nil)
        }
    }

    return subjectClaim, nil
}

/* jwtNumericDateResolution is the resolution the future checks grant a NumericDate: issuers write whole seconds, their instant truncated down, so a validator whose clock trails the issuer's by a millisecond across a second boundary reads a fresh token as issued in its future */
const jwtNumericDateResolution = time.Second

var jwtMaxCandidateKeysRule = bound.Rule[int]{
    Name:    "JwtConfig.MaxCandidateKeys",
    Default: defaultJwtMaxCandidateKeys,
    Minimum: 1,
}

/* defaultJwtMaxCandidateKeys bounds the signatures one token may cost: a rotation overlap answers two or three keys, a key set answering more is refused as a failure of the set */
const defaultJwtMaxCandidateKeys = 8

var jwtLeewayRule = bound.Rule[time.Duration]{
    Name:    "JwtConfig.Leeway",
    Default: defaultLeeway,
    Maximum: maximumLeeway,
}

/* NewJwtTokenValidator builds the validator over the key set its tokens are verified with, panicking on a nil or typed-nil key set by the argument's name, and on a typed-nil revocation generation store and a candidate-key cap or leeway its rule refuses, each by the field's name. */
func NewJwtTokenValidator(keySet securitycontract.JwtKeySet, config JwtConfig) *JwtTokenValidator {
    if true == exception.IsNil(keySet) {
        exception.Panic(exception.NewError("jwt key set is nil", exceptioncontract.Context{"argument": "keySet"}, nil))
    }

    maxCandidateKeys, maxCandidateKeysErr := bound.Resolve(config.MaxCandidateKeys, jwtMaxCandidateKeysRule)
    if nil != maxCandidateKeysErr {
        exception.Panic(exception.FromError(maxCandidateKeysErr))
    }

    if nil != config.RevocationGenerationStore && true == exception.IsNil(config.RevocationGenerationStore) {
        exception.Panic(exception.NewError(
            "jwt revocation generation store is a typed nil",
            exceptioncontract.Context{"field": "JwtConfig.RevocationGenerationStore"},
            nil,
        ))
    }

    leeway, leewayErr := bound.Resolve(config.Leeway, jwtLeewayRule)
    if nil != leewayErr {
        exception.Panic(exception.FromError(leewayErr))
    }

    rejectFutureIssuedAt := false == config.AllowFutureIssuedAt

    subjectClaim, subjectClaimErr := resolveJwtSubjectClaim(config.SubjectClaim, "JwtConfig.SubjectClaim")
    if nil != subjectClaimErr {
        exception.Panic(exception.FromError(subjectClaimErr))
    }

    rolesClaim := config.RolesClaim
    if "" == rolesClaim {
        rolesClaim = jwtDefaultRoles
    }

    clockInstance, clockErr := clock.ResolveOptionalClock(config.Clock, "jwt token validator", "JwtConfig.Clock")
    if nil != clockErr {
        exception.Panic(exception.FromError(clockErr))
    }

    acceptedTypes := []string{jwtDefaultAcceptedType}
    if 0 < len(config.AcceptedTypes) {
        acceptedTypes = make([]string, 0, len(config.AcceptedTypes))
        for index, acceptedType := range config.AcceptedTypes {
            if "" == strings.TrimSpace(acceptedType) || acceptedType != strings.TrimSpace(acceptedType) {
                exception.Panic(exception.NewError(
                    "jwt accepted type is blank or carries surrounding whitespace",
                    exceptioncontract.Context{"field": "JwtConfig.AcceptedTypes", "index": index},
                    nil,
                ))
            }

            acceptedTypes = append(acceptedTypes, acceptedType)
        }
    }

    return &JwtTokenValidator{
        acceptedTypes:        acceptedTypes,
        keySet:               keySet,
        maxCandidateKeys:     maxCandidateKeys.Value,
        clock:                clockInstance,
        subjectClaim:         subjectClaim,
        rolesClaim:           rolesClaim,
        scopeClaim:           config.ScopeClaim,
        deviceClaim:          config.DeviceClaim,
        leeway:               leeway.Value,
        allowWithoutExpiry:   config.AllowWithoutExpiry,
        rejectFutureIssuedAt: rejectFutureIssuedAt,
        audience:             config.Audience,
        issuer:               config.Issuer,
        generationStore:      config.RevocationGenerationStore,
    }
}

type JwtConfig struct {
    /* MaxCandidateKeys is the most keys of the key set one token is tried against: 8 when left out, at least 1, unlimited refused; a set answering more is refused as unavailable. */
    MaxCandidateKeys bound.Count

    /* SubjectClaim is the claim the subject is read from: sub when left out; a blank name, one with surrounding whitespace and iss, aud, exp, nbf, iat or jti are refused. */
    SubjectClaim string
    /* RolesClaim is the claim the roles are read from: roles when left out, an array whose string entries are kept or a space-separated string, any other value read as no role. */
    RolesClaim   string
    ScopeClaim   string
    DeviceClaim  string

    /* Clock is the clock the time claims are verified against; nil uses the system clock. Inject a frozen clock for deterministic tests. */
    Clock clockcontract.Clock

    /* RevocationGenerationStore, when set, reads the current revocation generation of the token's user and device and refuses a token whose JwtClaimRevocationGeneration claim, written by JwtIssuer from JwtIssueOptions.RevocationGeneration, differs from it, its incarnation included, so a token stamped before the store lost its counters is refused, an absent or malformed claim included; no clock takes part, so a token issued right after a RevokeAll is honoured whatever the issuer's clock read. nil reads no generation; a typed nil is refused. Tokens issued per device pair it with DeviceClaim, the claim the issuer writes the device the generation was read for under: without it the validator reads the user's generation alone, a device's RevokeAll does not reach a token, and a token carrying a device generation is refused naming DeviceClaim. */
    RevocationGenerationStore securitycontract.RevocationGenerationStore

    /* Leeway widens the exp, nbf and iat checks by this much, and the future checks of nbf and iat tolerate one second more, the resolution of a whole-second claim: 5s when left out, bound.Of(time.Duration(0)) for strict, at most 5m, since a wider skew is a misconfigured clock rather than drift, unlimited refused. */
    Leeway             bound.Duration
    AllowWithoutExpiry bool

    /* AllowFutureIssuedAt accepts a token whose iat is ahead of the clock by more than the leeway; left out, such a token is refused. */
    AllowFutureIssuedAt bool
    Issuer              string
    Audience            string

    /* AcceptedTypes lists the typ header values accepted beside an absent typ, compared case-insensitively: JWT when left out; add at+jwt for RFC 9068 access tokens; a blank value or one with surrounding whitespace is refused. */
    AcceptedTypes []string
}

type JwtTokenValidator struct {
    acceptedTypes        []string
    keySet               securitycontract.JwtKeySet
    maxCandidateKeys     int
    clock                clockcontract.Clock
    subjectClaim         string
    rolesClaim           string
    scopeClaim           string
    deviceClaim          string
    leeway               time.Duration
    allowWithoutExpiry   bool
    rejectFutureIssuedAt bool
    audience             string
    issuer               string
    generationStore      securitycontract.RevocationGenerationStore
}

func (instance *JwtTokenValidator) acceptsType(headerType string) bool {
    for _, acceptedType := range instance.acceptedTypes {
        if true == strings.EqualFold(acceptedType, headerType) {
            return true
        }
    }

    return false
}

func (instance *JwtTokenValidator) Validate(
    runtimeInstance containercontract.Runtime,
    tokenString string,
) (securitycontract.Claims, error) {
    parts := strings.Split(tokenString, ".")
    if 3 != len(parts) {
        return securitycontract.Claims{}, exception.NewError("jwt has an invalid structure", nil, nil)
    }

    headerBytes, headerErr := base64.RawURLEncoding.DecodeString(parts[0])
    if nil != headerErr {
        return securitycontract.Claims{}, exception.NewError("jwt header is not valid base64url", nil, headerErr)
    }

    var header struct {
        Algorithm string          `json:"alg"`
        Type      string          `json:"typ"`
        KeyId     string          `json:"kid"`
        Critical  json.RawMessage `json:"crit"`
    }
    if unmarshalErr := json.Unmarshal(headerBytes, &header); nil != unmarshalErr {
        return securitycontract.Claims{}, exception.NewError("jwt header is not valid json", nil, unmarshalErr)
    }

    /* the validator understands no header extension, and RFC 7515 refuses a token whose crit names one it does not, or is empty or malformed */
    if nil != header.Critical {
        return securitycontract.Claims{}, exception.NewError("jwt critical header extension is not understood", nil, nil)
    }

    if false == isImplementedJwtAlgorithm(header.Algorithm) {
        return securitycontract.Claims{}, exception.NewError(
            "jwt algorithm is not supported",
            map[string]any{"algorithm": internal.BoundDiagnosticText(header.Algorithm)},
            nil,
        )
    }

    /* domain separation from melody's other HS256 credentials and from the issuer's other token kinds */
    if "" != header.Type && false == instance.acceptsType(header.Type) {
        return securitycontract.Claims{}, exception.NewError(
            "jwt type is not accepted",
            map[string]any{"type": internal.BoundDiagnosticText(header.Type)},
            nil,
        )
    }

    signature, signatureErr := base64.RawURLEncoding.DecodeString(parts[2])
    if nil != signatureErr {
        return securitycontract.Claims{}, exception.NewError("jwt signature is not valid base64url", nil, signatureErr)
    }

    if verifyErr := instance.verifySignature(runtimeInstance, header.KeyId, header.Algorithm, parts[0]+"."+parts[1], signature); nil != verifyErr {
        return securitycontract.Claims{}, verifyErr
    }

    payloadBytes, payloadErr := base64.RawURLEncoding.DecodeString(parts[1])
    if nil != payloadErr {
        return securitycontract.Claims{}, exception.NewError("jwt payload is not valid base64url", nil, payloadErr)
    }

    var rawClaims map[string]any
    if unmarshalErr := json.Unmarshal(payloadBytes, &rawClaims); nil != unmarshalErr {
        return securitycontract.Claims{}, exception.NewError("jwt payload is not valid json", nil, unmarshalErr)
    }

    issuedAt, expiryErr := instance.verifyTimeClaims(rawClaims, instance.clock.Now())
    if nil != expiryErr {
        return securitycontract.Claims{}, expiryErr
    }

    registeredErr := instance.verifyRegisteredClaims(rawClaims)
    if nil != registeredErr {
        return securitycontract.Claims{}, registeredErr
    }

    subject := stringClaim(rawClaims, instance.subjectClaim)
    if "" == subject {
        return securitycontract.Claims{}, exception.NewError(
            "jwt subject claim is absent, not a string or empty",
            map[string]any{"claim": instance.subjectClaim},
            nil,
        )
    }

    claims := securitycontract.Claims{
        UserIdentifier: subject,
        Roles:          stringSliceClaim(rawClaims, instance.rolesClaim),
        IssuedAt:       issuedAt,
    }

    if "" != instance.scopeClaim {
        claims.Scope = mapClaim(rawClaims, instance.scopeClaim)
    }

    if "" != instance.deviceClaim {
        claims.DeviceIdentifier = stringClaim(rawClaims, instance.deviceClaim)
    }

    if revocationErr := instance.verifyRevocationGeneration(runtimeInstance, rawClaims, claims); nil != revocationErr {
        return securitycontract.Claims{}, revocationErr
    }

    return claims, nil
}

func (instance *JwtTokenValidator) verifySignature(
    runtimeInstance containercontract.Runtime,
    keyId string,
    algorithm string,
    signingInput string,
    signature []byte,
) error {
    keys, keysErr := instance.keySet.VerificationKeys(runtimeInstance, securitycontract.JwtKeyQuery{KeyId: keyId, Algorithm: algorithm})
    if nil != keysErr {
        return exception.NewError("jwt verification keys are unavailable", nil, exception.MarkInfrastructureFailure(keysErr))
    }

    if instance.maxCandidateKeys < len(keys) {
        return exception.MarkInfrastructureFailure(exception.NewError(
            "jwt key set answered more keys than the validator tries",
            map[string]any{"keys": len(keys), "maximum": instance.maxCandidateKeys},
            nil,
        ))
    }

    candidates := 0
    for _, key := range keys {
        /* a key verifies only under the algorithm it names, so a token cannot choose how its key is used: an HS256 token never meets an RSA or an EC key as an HMAC secret */
        if key.Algorithm != algorithm {
            continue
        }

        /* a custom set's empty or short secret would verify a token anyone can sign, so it verifies nothing and is reported as the set's failure */
        if JwtAlgorithmHs256 == key.Algorithm && minimumHmacSha256SecretLength > len(key.Secret) {
            shortSecret := shortSecretContext("argument", "keySet", len(key.Secret), minimumHmacSha256SecretLength)
            shortSecret["keyId"] = internal.BoundDiagnosticText(key.KeyId)

            return exception.MarkInfrastructureFailure(
                exception.NewError("jwt key secret is shorter than its minimum, so it verifies nothing", shortSecret, nil),
            )
        }

        if JwtAlgorithmHs256 != key.Algorithm {
            if judgeErr := judgeJwtKey(key, false); nil != judgeErr {
                return exception.MarkInfrastructureFailure(
                    exception.NewError("jwt key cannot verify under its algorithm", map[string]any{"keyId": internal.BoundDiagnosticText(key.KeyId)}, judgeErr),
                )
            }
        }

        candidates++
        if true == verifyJwtSignature(key, signingInput, signature) {
            return nil
        }
    }

    if 0 == candidates {
        return exception.NewError("jwt key is not known", map[string]any{"keyId": internal.BoundDiagnosticText(keyId)}, nil)
    }

    return exception.NewError("jwt signature mismatch", nil, nil)
}

func (instance *JwtTokenValidator) verifyRevocationGeneration(
    runtimeInstance containercontract.Runtime,
    rawClaims map[string]any,
    claims securitycontract.Claims,
) error {
    if nil == instance.generationStore {
        return nil
    }

    carried, carriedErr := revocationGenerationClaim(rawClaims)
    if nil != carriedErr {
        return carriedErr
    }

    /* a device generation is read only under the token's device: a validator that reads no device would refuse the token as revoked for a counter it never consulted */
    if 0 != carried.Device && "" == claims.DeviceIdentifier {
        return exception.NewError(
            "jwt carries a device revocation generation the validator reads no device for",
            map[string]any{"field": "JwtConfig.DeviceClaim", "carriedDevice": carried.Device},
            nil,
        )
    }

    current, currentErr := instance.generationStore.RevocationGeneration(runtimeInstance, claims.UserIdentifier, securitycontract.RevocationOptions{DeviceIdentifier: claims.DeviceIdentifier})
    if nil != currentErr {
        /* the store failing to answer is the platform's failure, marked so the bearer source logs it as an incident; the request fails closed either way */
        return exception.NewError(
            "jwt revocation generation is unavailable",
            map[string]any{"userDigest": internal.DiagnosticIdentifierDigest(claims.UserIdentifier)},
            exception.MarkInfrastructureFailure(currentErr),
        )
    }

    if true == carried.RevokedBy(current) {
        return exception.NewError(
            "jwt was issued under a revoked generation",
            map[string]any{
                "carriedUser":        carried.User,
                "carriedDevice":      carried.Device,
                "currentUser":        current.User,
                "currentDevice":      current.Device,
                "incarnationDiffers": carried.Incarnation != current.Incarnation,
            },
            nil,
        )
    }

    return nil
}

/* the claim is the object JwtIssuer writes, {"user": n, "device": n, "incarnation": s}, each counter a non-negative whole number a float64 keeps exactly and the incarnation a string */
func revocationGenerationClaim(rawClaims map[string]any) (securitycontract.RevocationGeneration, error) {
    value, exists := rawClaims[JwtClaimRevocationGeneration]
    if false == exists {
        return securitycontract.RevocationGeneration{}, exception.NewError(
            "jwt has no revocation generation claim and a revocation generation store is configured",
            map[string]any{"claim": JwtClaimRevocationGeneration},
            nil,
        )
    }

    object, isObject := value.(map[string]any)
    if false == isObject || 3 != len(object) {
        return securitycontract.RevocationGeneration{}, exception.NewError("jwt revocation generation claim is malformed", map[string]any{"claim": JwtClaimRevocationGeneration}, nil)
    }

    user, userValid := revocationGenerationCounter(object["user"])
    device, deviceValid := revocationGenerationCounter(object["device"])
    incarnation, incarnationValid := object["incarnation"].(string)
    if false == userValid || false == deviceValid || false == incarnationValid {
        return securitycontract.RevocationGeneration{}, exception.NewError("jwt revocation generation claim is malformed", map[string]any{"claim": JwtClaimRevocationGeneration}, nil)
    }

    return securitycontract.RevocationGeneration{User: user, Device: device, Incarnation: incarnation}, nil
}

const jwtMaxExactCounter = 1 << 53

func revocationGenerationCounter(value any) (uint64, bool) {
    number, isNumber := value.(float64)
    if false == isNumber || number < 0 || number > jwtMaxExactCounter || number != math.Trunc(number) {
        return 0, false
    }

    return uint64(number), true
}

func mapClaim(rawClaims map[string]any, name string) map[string]any {
    value, exists := rawClaims[name]
    if false == exists {
        return nil
    }

    mapValue, isMap := value.(map[string]any)
    if false == isMap {
        return nil
    }

    return mapValue
}

func (instance *JwtTokenValidator) verifyTimeClaims(rawClaims map[string]any, now time.Time) (time.Time, error) {
    expiry, hasExpiry, expiryValid := numericClaim(rawClaims, "exp")
    if true == hasExpiry && false == expiryValid {
        return time.Time{}, exception.NewError("jwt exp claim is malformed", nil, nil)
    }

    if false == hasExpiry && false == instance.allowWithoutExpiry {
        return time.Time{}, exception.NewError("jwt is missing the required exp claim", nil, nil)
    }

    if true == expiryValid {
        deadline := time.Unix(expiry, 0).Add(instance.leeway)
        if true == now.After(deadline) {
            return time.Time{}, exception.NewError("jwt is expired", nil, nil)
        }
    }

    notBefore, hasNotBefore, notBeforeValid := numericClaim(rawClaims, "nbf")
    if true == hasNotBefore && false == notBeforeValid {
        return time.Time{}, exception.NewError("jwt nbf claim is malformed", nil, nil)
    }

    if true == notBeforeValid {
        activation := time.Unix(notBefore, 0).Add(-instance.leeway).Add(-jwtNumericDateResolution)
        if true == now.Before(activation) {
            return time.Time{}, exception.NewError("jwt is not yet valid", nil, nil)
        }
    }

    /* every time claim is read rounded down: the future checks of nbf and iat tolerate the claim's one-second resolution on top of the leeway and the expiry is not widened by it */
    issuedAt, hasIssuedAt, issuedAtValid := numericClaim(rawClaims, "iat")
    if true == hasIssuedAt && false == issuedAtValid {
        return time.Time{}, exception.NewError("jwt iat claim is malformed", nil, nil)
    }

    if false == issuedAtValid {
        return time.Time{}, nil
    }

    if true == instance.rejectFutureIssuedAt {
        issued := time.Unix(issuedAt, 0).Add(-instance.leeway).Add(-jwtNumericDateResolution)
        if true == now.Before(issued) {
            return time.Time{}, exception.NewError("jwt is issued in the future", nil, nil)
        }
    }

    return time.Unix(issuedAt, 0).UTC(), nil
}

func (instance *JwtTokenValidator) verifyRegisteredClaims(rawClaims map[string]any) error {
    if "" != instance.issuer && instance.issuer != stringClaim(rawClaims, "iss") {
        return exception.NewError("jwt issuer is not accepted", nil, nil)
    }

    if "" != instance.audience && false == audienceContains(rawClaims, instance.audience) {
        return exception.NewError("jwt audience is not accepted", nil, nil)
    }

    return nil
}

func audienceContains(rawClaims map[string]any, expected string) bool {
    value, exists := rawClaims["aud"]
    if false == exists {
        return false
    }

    switch typed := value.(type) {
    case string:
        return expected == typed
    case []any:
        for _, entry := range typed {
            stringEntry, isString := entry.(string)
            if true == isString && expected == stringEntry {
                return true
            }
        }
        return false
    default:
        return false
    }
}

func stringClaim(rawClaims map[string]any, name string) string {
    value, exists := rawClaims[name]
    if false == exists {
        return ""
    }

    stringValue, isString := value.(string)
    if false == isString {
        return ""
    }

    return stringValue
}

func stringSliceClaim(rawClaims map[string]any, name string) []string {
    value, exists := rawClaims[name]
    if false == exists {
        return []string{}
    }

    switch typed := value.(type) {
    case []any:
        roles := make([]string, 0, len(typed))
        for _, entry := range typed {
            stringEntry, isString := entry.(string)
            if true == isString {
                roles = append(roles, stringEntry)
            }
        }
        return roles
    case string:
        return strings.Fields(typed)
    default:
        return []string{}
    }
}

func numericClaim(rawClaims map[string]any, name string) (int64, bool, bool) {
    value, exists := rawClaims[name]
    if false == exists {
        return 0, false, false
    }

    floatValue, isFloat := value.(float64)
    if false == isFloat {
        return 0, true, false
    }

    if true == math.IsNaN(floatValue) || true == math.IsInf(floatValue, 0) {
        return 0, true, false
    }

    if floatValue < 0 || floatValue > jwtMaxNumericDate {
        return 0, true, false
    }

    return int64(math.Floor(floatValue)), true, true
}

var _ securitycontract.TokenValidator = (*JwtTokenValidator)(nil)
