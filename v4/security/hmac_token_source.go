package security

import (
    "bytes"
    "fmt"
    "io"
    nethttp "net/http"
    "strconv"
    "time"

    "github.com/precision-soft/melody/v4/bound"
    "github.com/precision-soft/melody/v4/clock"
    clockcontract "github.com/precision-soft/melody/v4/clock/contract"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
    "github.com/precision-soft/melody/v4/http"
    httpcontract "github.com/precision-soft/melody/v4/http/contract"
    "github.com/precision-soft/melody/v4/internal"
    "github.com/precision-soft/melody/v4/logging"
    securitycontract "github.com/precision-soft/melody/v4/security/contract"
)

const hmacTokenSourceName = "hmacInternal"

/* HmacTokenSourceConfig configures the verifying side of the internal-auth scheme, whose secrets provider and application registry are NewHmacTokenSource's arguments. NonceGuard rejects replayed envelopes (defaults to an in-process guard — supply a shared one for multi-instance deployments); MaxFutureExpiry bounds how far ahead an envelope's expiry may sit. */
type HmacTokenSourceConfig struct {
    NonceGuard securitycontract.NonceGuard
    HeaderName string

    /* Leeway tolerates clock skew on the issued and expiry checks, and the issued check one second more, the resolution of the IssuedAt claim: 5s when left out, bound.Of(time.Duration(0)) for strict, at most 5m, since a wider skew is a misconfigured clock rather than drift, unlimited refused. The nonce guard remembers a nonce for the leeway too, since an envelope past its expiry by less than the leeway is still honoured and must still be refused as a replay. */
    Leeway bound.Duration

    /* MaxFutureExpiry caps how far past the verifier's clock an envelope's ExpiresAt may sit, since the nonce guard remembers each nonce until its envelope expires and the Leeway passes: 1h by default, at least 1s, unlimited refused, so a signer cannot make the guard hold a nonce for as long as it likes. */
    MaxFutureExpiry bound.Duration

    /* MinimumSecretLength is the fewest bytes a secret the Secrets provider resolves may hold: 32 by default, the RFC 7518 floor for an HMAC-SHA256 key, at least 32, unlimited refused. A shorter secret answers the unavailable token, its cause an infrastructure failure naming the key id that the resolution listener files at Error, so a custom provider handing a short key verifies nothing with it; the static provider refuses one when it is built. */
    MinimumSecretLength bound.Count

    /* ServiceIdentity, when set, turns on audience enforcement: an envelope whose signed Audience differs is refused. Empty skips the audience check. */
    ServiceIdentity string

    /* VerifyBodyBeforeNonce selects the default order of the body and nonce checks. When false (the default) the nonce is consumed before the body is read, so a captured valid envelope can force at most one body buffering — but an on-path party who replays the header with a mutated body burns the nonce and fails the legitimate request as a replay. When true the body hash is verified first, so a body mismatch is rejected without consuming the nonce, at the cost of letting a captured envelope force body buffering until it expires. A route's RouteOptions.Protection.HmacCheckOrder takes precedence, in either direction, for a route that needs the opposite trade-off. */
    VerifyBodyBeforeNonce bool

    /* Clock is the clock the envelope's time window and the nonce ttl are read from; nil uses the system clock. Inject a frozen clock for deterministic tests. */
    Clock clockcontract.Clock
}

var hmacTokenSourceLeewayRule = bound.Rule[time.Duration]{
    Name:    "HmacTokenSourceConfig.Leeway",
    Default: defaultLeeway,
    Maximum: maximumLeeway,
}

var hmacTokenSourceMaxFutureExpiryRule = bound.Rule[time.Duration]{
    Name:    "HmacTokenSourceConfig.MaxFutureExpiry",
    Default: time.Hour,
    Minimum: bound.TtlMinimum,
}

/* NewHmacTokenSource verifies envelopes signed with a key secrets resolves, granting the roles applications maps to the caller; a nil secrets or applications panics naming the argument. */
func NewHmacTokenSource(secrets HmacSecretProvider, applications HmacApplicationRegistry, config HmacTokenSourceConfig) *HmacTokenSource {
    if true == exception.IsNil(secrets) {
        exception.Panic(exception.NewError("hmac token source secrets provider is nil", exceptioncontract.Context{"argument": "secrets"}, nil))
    }

    if true == exception.IsNil(applications) {
        exception.Panic(exception.NewError("hmac token source application registry is nil", exceptioncontract.Context{"argument": "applications"}, nil))
    }

    headerName := config.HeaderName
    if "" == headerName {
        headerName = DefaultHmacHeaderName
    }

    clockInstance, clockErr := clock.ResolveOptionalClock(config.Clock, "hmac token source", "HmacTokenSourceConfig.Clock")
    if nil != clockErr {
        exception.Panic(exception.FromError(clockErr))
    }

    refuseTypedNilField(
        "hmac token source nonce guard is a typed nil",
        "HmacTokenSourceConfig.NonceGuard",
        "NewHmacTokenSource",
        config.NonceGuard,
    )

    var nonceGuard securitycontract.NonceGuard = config.NonceGuard
    if nil == nonceGuard {
        nonceGuard = NewMemoryNonceGuard(MemoryNonceGuardConfig{Clock: clockInstance})
        internal.RecordInMemoryHmacNonceGuardBuilt()
    }

    leeway, leewayErr := bound.Resolve(config.Leeway, hmacTokenSourceLeewayRule)
    if nil != leewayErr {
        exception.Panic(exception.FromError(leewayErr))
    }

    minimumSecretLength := resolveMinimumSecretLength(config.MinimumSecretLength, "HmacTokenSourceConfig.MinimumSecretLength")

    maxFutureExpiry, maxFutureExpiryErr := bound.Resolve(config.MaxFutureExpiry, hmacTokenSourceMaxFutureExpiryRule)
    if nil != maxFutureExpiryErr {
        exception.Panic(exception.FromError(maxFutureExpiryErr))
    }

    return &HmacTokenSource{
        secrets:               secrets,
        applications:          applications,
        nonceGuard:            nonceGuard,
        headerName:            headerName,
        leeway:                leeway.Value,
        maxFutureExpiry:       maxFutureExpiry.Value,
        minimumSecretLength:   minimumSecretLength,
        verifyBodyBeforeNonce: config.VerifyBodyBeforeNonce,
        serviceIdentity:       config.ServiceIdentity,
        clock:                 clockInstance,
    }
}

type HmacTokenSource struct {
    secrets               HmacSecretProvider
    applications          HmacApplicationRegistry
    nonceGuard            securitycontract.NonceGuard
    headerName            string
    leeway                time.Duration
    maxFutureExpiry       time.Duration
    minimumSecretLength   int
    verifyBodyBeforeNonce bool
    serviceIdentity       string
    clock                 clockcontract.Clock
}

func (instance *HmacTokenSource) Name() string {
    return hmacTokenSourceName
}

/* Stateless: the signed envelope is a header the caller writes on every request. */
func (instance *HmacTokenSource) Stateless() bool {
    return true
}

func (instance *HmacTokenSource) Resolve(
    runtimeInstance containercontract.Runtime,
    request httpcontract.Request,
) (securitycontract.Token, error) {
    headerValue := request.Header(instance.headerName)
    if "" == headerValue {
        return NewAnonymousToken(), nil
    }

    envelope, keyId, decodeErr := decodeHmacHeaderValue(runtimeInstance, headerValue, instance.secrets, instance.minimumSecretLength)
    if nil != decodeErr {
        return instance.reject(runtimeInstance, decodeErr)
    }

    /* otherwise any holder of a valid secret could impersonate another application */
    boundApplication, keyBound, boundErr := instance.secrets.ApplicationForKeyId(runtimeInstance, keyId)
    if nil != boundErr {
        return instance.reject(
            runtimeInstance,
            exception.NewError(
                "internal-auth secret provider failed",
                map[string]any{"keyId": internal.BoundDiagnosticText(keyId)},
                exception.MarkInfrastructureFailure(boundErr),
            ),
        )
    }

    if false == keyBound || boundApplication != envelope.Application {
        return instance.reject(
            runtimeInstance,
            exception.NewError(
                "internal-auth key id is not authorized for the claimed application",
                map[string]any{"keyId": internal.BoundDiagnosticText(keyId), "claimedApplication": internal.BoundDiagnosticText(envelope.Application), "boundApplication": boundApplication},
                nil,
            ),
        )
    }

    roles, applicationKnown, rolesErr := instance.applications.RolesForApplication(runtimeInstance, envelope.Application)
    if nil != rolesErr {
        return instance.reject(
            runtimeInstance,
            exception.NewError(
                "internal-auth application registry failed",
                map[string]any{"application": internal.BoundDiagnosticText(envelope.Application)},
                exception.MarkInfrastructureFailure(rolesErr),
            ),
        )
    }

    if false == applicationKnown {
        return instance.reject(
            runtimeInstance,
            exception.NewError("internal-auth application is not known", map[string]any{"application": internal.BoundDiagnosticText(envelope.Application)}, nil),
        )
    }

    if audienceErr := instance.verifyAudience(envelope); nil != audienceErr {
        return instance.reject(runtimeInstance, audienceErr)
    }

    if bindErr := instance.verifyEndpoint(envelope, request); nil != bindErr {
        return instance.reject(runtimeInstance, bindErr)
    }

    if timeErr := instance.verifyTimeWindow(envelope, instance.clock.Now()); nil != timeErr {
        return instance.reject(runtimeInstance, timeErr)
    }

    if checkErr := instance.guardNonceAndBody(runtimeInstance, request, keyId, envelope); nil != checkErr {
        /* a signed caller's body past the cap is its own 413, not a forged envelope */
        if true == exception.ChainIs(checkErr, http.ErrRequestBodyTooLarge) {
            return nil, checkErr
        }

        return instance.reject(runtimeInstance, checkErr)
    }

    var actor securitycontract.Actor
    if rebuilt := NewActorFromData(envelope.Actor); nil != rebuilt {
        actor = rebuilt
    }

    return NewAuthenticatedToken(envelope.Application, roles, actor), nil
}

func (instance *HmacTokenSource) verifyAudience(envelope hmacEnvelope) error {
    if "" == instance.serviceIdentity {
        return nil
    }

    if envelope.Audience != instance.serviceIdentity {
        return exception.NewError(
            "internal-auth audience does not match this service",
            map[string]any{"signed": internal.BoundDiagnosticText(envelope.Audience), "service": instance.serviceIdentity},
            nil,
        )
    }

    return nil
}

func (instance *HmacTokenSource) verifyEndpoint(envelope hmacEnvelope, request httpcontract.Request) error {
    httpRequest := request.HttpRequest()
    if nil == httpRequest {
        return exception.NewError("internal-auth request is nil", nil, nil)
    }

    if nil == httpRequest.URL {
        return exception.NewError("internal-auth request url is nil", nil, nil)
    }

    if envelope.Method != httpRequest.Method {
        return exception.NewError(
            "internal-auth method does not match the request",
            map[string]any{"signed": internal.BoundDiagnosticText(envelope.Method), "request": internal.BoundDiagnosticText(httpRequest.Method)},
            nil,
        )
    }

    /* bound to the routed spelling, so "/files/a/b" does not verify for the one segment "a/b" */
    requestPath := http.RequestPathAsRouted(internal.RequestPathAsSent(httpRequest.URL))

    /* a literal "%2F" shares its routed spelling with an encoded separator, so it cannot be signed */
    if true == internal.RequestPathCarriesLiteralEncodedSeparator(httpRequest.URL) {
        return exception.NewError(
            "internal-auth path carries a literal encoded separator the signed path cannot name",
            map[string]any{"request": internal.BoundDiagnosticText(requestPath)},
            nil,
        )
    }

    if envelope.Path != requestPath {
        return exception.NewError(
            "internal-auth path does not match the request",
            map[string]any{"signed": internal.BoundDiagnosticText(envelope.Path), "request": internal.BoundDiagnosticText(requestPath)},
            nil,
        )
    }

    if envelope.Query != httpRequest.URL.RawQuery {
        /* the values may be credentials */
        return exception.NewError(
            "internal-auth query does not match the request",
            map[string]any{
                "signed":  internal.BoundDiagnosticText(internal.RedactQueryValuesForDiagnostics(envelope.Query)),
                "request": internal.BoundDiagnosticText(internal.RedactQueryValuesForDiagnostics(httpRequest.URL.RawQuery)),
            },
            nil,
        )
    }

    return nil
}

func (instance *HmacTokenSource) verifyTimeWindow(envelope hmacEnvelope, now time.Time) error {
    if 0 >= envelope.ExpiresAt {
        return exception.NewError("internal-auth envelope is missing an expiry", nil, nil)
    }

    expiry := time.Unix(envelope.ExpiresAt, 0)

    /* the nonce guard remembers the nonce until exp+leeway, so an unbounded expiry would pin memory */
    if true == expiry.After(now.Add(instance.maxFutureExpiry)) {
        return exception.NewError("internal-auth envelope expiry is too far in the future", nil, nil)
    }

    deadline := expiry.Add(instance.leeway)
    if true == now.After(deadline) {
        return exception.NewError("internal-auth envelope is expired", nil, nil)
    }

    if 0 < envelope.IssuedAt {
        /* IssuedAt is truncated to the second, so a millisecond of skew across a second must pass */
        activation := time.Unix(envelope.IssuedAt, 0).Add(-instance.leeway).Add(-hmacIssuedAtResolution)
        if true == now.Before(activation) {
            return exception.NewError("internal-auth envelope is not yet valid", nil, nil)
        }
    }

    return nil
}

const hmacIssuedAtResolution = time.Second

func (instance *HmacTokenSource) verifyBody(envelope hmacEnvelope, request httpcontract.Request) error {
    httpRequest := request.HttpRequest()
    if nil == httpRequest {
        return exception.NewError("internal-auth request is nil", nil, nil)
    }

    bodyBytes, readErr := readAndRestoreBody(httpRequest)
    if nil != readErr {
        var maxBytesError *nethttp.MaxBytesError
        if true == exception.ChainAs(readErr, &maxBytesError) {
            refusal := exception.NewHttpError(
                nethttp.StatusRequestEntityTooLarge,
                exception.HttpErrorConfig{Message: "payload too large", Cause: fmt.Errorf("%w: %w", http.ErrRequestBodyTooLarge, readErr)},
            )
            refusal.SetContextValue("maxBodyBytes", maxBytesError.Limit)

            return refusal
        }

        return readErr
    }

    if hashBody(bodyBytes) != envelope.BodyHash {
        return exception.NewError("internal-auth body hash does not match the request body", nil, nil)
    }

    return nil
}

func (instance *HmacTokenSource) guardNonce(runtimeInstance containercontract.Runtime, keyId string, envelope hmacEnvelope) error {
    if "" == envelope.Nonce {
        return exception.NewError("internal-auth envelope is missing a nonce", nil, nil)
    }

    ttl := time.Unix(envelope.ExpiresAt, 0).Add(instance.leeway).Sub(instance.clock.Now())
    if securitycontract.NonceTtlRule().Minimum > ttl {
        /* the guard refuses a ttl under its minimum, so this is the envelope's failure, not the guard's */
        return exception.NewError("internal-auth envelope is too close to expiry to guard against replay", nil, nil)
    }

    seen, rememberErr := instance.nonceGuard.Remember(runtimeInstance, hmacNonceGuardKey(keyId, envelope.Nonce), bound.Of(ttl))
    if nil != rememberErr {
        return exception.NewError("internal-auth nonce guard failed", nil, exception.MarkInfrastructureFailure(rememberErr))
    }

    if true == seen {
        return exception.NewError("internal-auth nonce has already been used", nil, nil)
    }

    return nil
}

/* the nonce is caller-chosen, so it is namespaced away from other users of the shared guard */
func hmacNonceGuardKey(keyId string, nonce string) string {
    return "hmac:" + strconv.Itoa(len(keyId)) + ":" + keyId + ":" + nonce
}

func (instance *HmacTokenSource) guardNonceAndBody(
    runtimeInstance containercontract.Runtime,
    request httpcontract.Request,
    keyId string,
    envelope hmacEnvelope,
) error {
    if true == instance.effectiveVerifyBodyBeforeNonce(request) {
        if bodyErr := instance.verifyBody(envelope, request); nil != bodyErr {
            return bodyErr
        }

        return instance.guardNonce(runtimeInstance, keyId, envelope)
    }

    if replayErr := instance.guardNonce(runtimeInstance, keyId, envelope); nil != replayErr {
        return replayErr
    }

    return instance.verifyBody(envelope, request)
}

func (instance *HmacTokenSource) effectiveVerifyBodyBeforeNonce(request httpcontract.Request) bool {
    switch http.RouteProtection(request).HmacCheckOrder {
    case httpcontract.HmacCheckOrderBodyFirst:
        return true
    case httpcontract.HmacCheckOrderNonceFirst:
        return false
    }

    return instance.verifyBodyBeforeNonce
}

func (instance *HmacTokenSource) reject(
    runtimeInstance containercontract.Runtime,
    cause error,
) (securitycontract.Token, error) {
    if true == exception.IsInfrastructureFailure(cause) {
        return NewUnavailableToken(cause), nil
    }

    logger := logging.LoggerFromRuntime(runtimeInstance)
    if nil != logger {
        logger.Info("internal-auth envelope rejected", exception.LogContext(cause, exception.LogContextOptions{}))
    }

    return NewAnonymousToken(), nil
}

/* read only after the signature verified, so an unauthenticated caller cannot make the server buffer a body */
func readAndRestoreBody(httpRequest *nethttp.Request) ([]byte, error) {
    if nil == httpRequest.Body {
        return []byte{}, nil
    }

    bodyBytes, readErr := io.ReadAll(httpRequest.Body)
    if nil != readErr {
        return nil, exception.NewError("could not read the request body for internal-auth", nil, readErr)
    }

    _ = httpRequest.Body.Close()

    httpRequest.Body = io.NopCloser(bytes.NewReader(bodyBytes))
    httpRequest.GetBody = func() (io.ReadCloser, error) {
        return io.NopCloser(bytes.NewReader(bodyBytes)), nil
    }

    return bodyBytes, nil
}

var _ securitycontract.TokenSource = (*HmacTokenSource)(nil)
