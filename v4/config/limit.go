package config

import (
    "fmt"
    "math"
    nethttp "net/http"
    "os"
    "strconv"
    "strings"
    "time"

    "github.com/precision-soft/melody/v4/bound"
    configcontract "github.com/precision-soft/melody/v4/config/contract"
    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
    "github.com/precision-soft/melody/v4/internal"
    "github.com/precision-soft/melody/v4/session"
)

const maximumUnavailableRetryAfter = time.Hour

/* ResolveUnavailableRetryAfter decides the delay against UnavailableRetryAfterRule and refuses a value that is not a whole number of seconds, naming field. */
func ResolveUnavailableRetryAfter(limit bound.Duration, field string) (time.Duration, error) {
    rule := UnavailableRetryAfterRule()
    rule.Name = field

    resolved, resolveErr := bound.Resolve(limit, rule)
    if nil != resolveErr {
        return 0, resolveErr
    }

    if 0 != resolved.Value%time.Second {
        return 0, exception.NewError(
            "the limit is not a whole number of seconds, and Retry-After is served in whole seconds",
            exceptioncontract.Context{
                "field": field,
                "value": resolved.Value.String(),
            },
            nil,
        )
    }

    return resolved.Value, nil
}

func parameterLimit[T bound.Unit](parameter configcontract.Parameter, environmentKey string) (bound.Limit[T], error) {
    text := ""
    if value := parameter.Value(); nil != value {
        if stringValue, isString := value.(string); true == isString {
            text = stringValue
        } else {
            text = fmt.Sprint(value)
        }
    }

    limit := bound.Limit[T]{}
    if unmarshalErr := limit.UnmarshalText([]byte(text)); nil != unmarshalErr {
        return bound.Limit[T]{}, exception.NewError(
            "invalid environment value",
            limitRefusalContext(parameter, environmentKey),
            limitRefusalCause(parameter, unmarshalErr),
        )
    }

    return limit, nil
}

func resolveParameter[T bound.Unit](parameter configcontract.Parameter, environmentKey string, rule bound.Rule[T]) (bound.Resolved[T], error) {
    limit, limitErr := parameterLimit[T](parameter, environmentKey)
    if nil != limitErr {
        return bound.Resolved[T]{}, limitErr
    }

    resolved, resolveErr := bound.Resolve(limit, rule)
    if nil != resolveErr {
        return bound.Resolved[T]{}, exception.NewError(
            "invalid environment value",
            limitRefusalContext(parameter, environmentKey),
            limitRefusalCause(parameter, resolveErr),
        )
    }

    return resolved, nil
}

func checkedParameterLimit[T bound.Unit](parameter configcontract.Parameter, environmentKey string, rule bound.Rule[T]) (bound.Limit[T], error) {
    limit, limitErr := parameterLimit[T](parameter, environmentKey)
    if nil != limitErr {
        return bound.Limit[T]{}, limitErr
    }

    if true == limit.IsAbsent() {
        return limit, nil
    }

    if _, resolveErr := bound.Resolve(limit, rule); nil != resolveErr {
        return bound.Limit[T]{}, exception.NewError(
            "invalid environment value",
            limitRefusalContext(parameter, environmentKey),
            limitRefusalCause(parameter, resolveErr),
        )
    }

    return limit, nil
}

func checkedUnavailableRetryAfter(parameter configcontract.Parameter) (bound.Duration, error) {
    limit, limitErr := checkedParameterLimit(parameter, HttpUnavailableRetryAfterKey, UnavailableRetryAfterRule())
    if nil != limitErr || true == limit.IsAbsent() {
        return limit, limitErr
    }

    if _, resolveErr := ResolveUnavailableRetryAfter(limit, UnavailableRetryAfterRule().Name); nil != resolveErr {
        return bound.Duration{}, exception.NewError(
            "invalid environment value",
            limitRefusalContext(parameter, HttpUnavailableRetryAfterKey),
            limitRefusalCause(parameter, resolveErr),
        )
    }

    return limit, nil
}

func checkedParameterSwitch(parameter configcontract.Parameter, environmentKey string) (configcontract.Switch, error) {
    value := parameter.Value()
    if text, isString := value.(string); true == isString && "" == strings.TrimSpace(text) {
        return configcontract.Switch{}, nil
    }

    switchValue, isSet, parseErr := internal.Bool(value, environmentKey)
    if nil != parseErr {
        return configcontract.Switch{}, exception.NewError(
            "invalid environment value",
            limitRefusalContext(parameter, environmentKey),
            limitRefusalCause(parameter, parseErr),
        )
    }

    return configcontract.Switch{Value: switchValue, IsSet: isSet}, nil
}

/* checkedSessionEmptyOnOutage admits false alone: the key wins over the Go field, so true would let a deployment serve an empty session in an outage the composition root answers 503; only the Go field loosens it */
func checkedSessionEmptyOnOutage(parameter configcontract.Parameter) (configcontract.Switch, error) {
    switchValue, switchErr := checkedParameterSwitch(parameter, HttpSessionEmptyOnOutageKey)
    if nil != switchErr {
        return configcontract.Switch{}, switchErr
    }

    if false == switchValue.Value {
        return switchValue, nil
    }

    refusalContext := limitRefusalContext(parameter, HttpSessionEmptyOnOutageKey)
    refusalContext["admitted"] = []bool{false}
    if false == parameter.IsSecret() {
        refusalContext["value"] = parameter.Value()
    }

    return configcontract.Switch{}, exception.NewError("invalid environment value", refusalContext, nil)
}

/* checkedSessionCookieSecure admits always alone: the key wins over the Go field, so from-scheme or never would let a deployment lower an always the composition root chose; only the Go field lowers the policy */
func checkedSessionCookieSecure(parameter configcontract.Parameter) (string, error) {
    value := parameter.Value()
    text, isString := value.(string)
    if true == isString && "" == strings.TrimSpace(text) {
        return "", nil
    }

    if true == isString && HttpSessionCookieSecureAlways == text {
        return text, nil
    }

    refusalContext := limitRefusalContext(parameter, HttpSessionCookieSecureKey)
    refusalContext["admitted"] = []string{HttpSessionCookieSecureAlways}
    if false == parameter.IsSecret() {
        refusalContext["value"] = value
    }

    return "", exception.NewError("invalid environment value", refusalContext, nil)
}

/* checkedSessionCookieDomain refuses a domain net/http leaves out of the cookie with a line in its own log, which would keep the session on one host in silence */
func checkedSessionCookieDomain(parameter configcontract.Parameter) error {
    value := parameter.Value()

    var cause error
    if domain, isString := value.(string); true == isString {
        if "" == domain {
            return nil
        }

        if cause = (&nethttp.Cookie{Name: "domain", Domain: domain}).Valid(); nil == cause {
            return nil
        }
    }

    refusalContext := limitRefusalContext(parameter, HttpSessionCookieDomainKey)
    if false == parameter.IsSecret() {
        refusalContext["value"] = value
    }

    return exception.NewError("invalid environment value", refusalContext, cause)
}

/* checkedTrustedProxies refuses here, naming the key, an entry the kernel would refuse later naming only the application's field */
func checkedTrustedProxies(parameter configcontract.Parameter) error {
    value := parameter.Value()

    var cause error
    if trustedProxyList, isList := internal.TrustedProxyListOf(value); true == isList {
        validationErr := internal.ValidateTrustedProxyList(trustedProxyList)
        if nil == validationErr && (0 < len(trustedProxyList) || false == namesOnlySeparators(value)) {
            return nil
        }

        if nil != validationErr {
            cause = validationErr
        } else {
            cause = exception.NewError("the trusted proxies key is set to separators that name no proxy", nil, nil)
        }
    }

    refusalContext := limitRefusalContext(parameter, HttpTrustedProxiesKey)
    if false == parameter.IsSecret() {
        refusalContext["value"] = value
    }

    return exception.NewError("invalid environment value", refusalContext, cause)
}

/* a set value of commas alone reads as unset, keeping the application's list in silence where the deployment meant to replace it */
func namesOnlySeparators(value any) bool {
    text, isString := value.(string)

    return true == isString && "" != strings.TrimSpace(text)
}

/* an empty value is refused, not read as the default: the key has a default, so an empty line is a typo, and a second spelling of the default would be a second source */
func checkedParameterJournalMode(parameter configcontract.Parameter, environmentKey string, floor os.FileMode, refusal string) (os.FileMode, error) {
    value := parameter.Value()

    text, isString := value.(string)
    if true == isString {
        text = strings.TrimPrefix(strings.TrimSpace(text), "0o")

        if "" != text {
            mode, parseErr := strconv.ParseUint(text, 8, 32)
            if nil == parseErr && true == internal.IsJournalMode(os.FileMode(mode), floor) {
                return os.FileMode(mode), nil
            }
        }
    }

    refusalContext := limitRefusalContext(parameter, environmentKey)
    if false == parameter.IsSecret() {
        refusalContext["value"] = value
    }

    return 0, exception.NewError(refusal, refusalContext, nil)
}

/* an overridden parameter does not read its key, so the refusal names the parameter the override wrote */
func limitRefusalContext(parameter configcontract.Parameter, environmentKey string) exceptioncontract.Context {
    context := exceptioncontract.Context{
        "environmentKey": environmentKey,
    }

    if configParameter, isConfigParameter := parameter.(*Parameter); true == isConfigParameter && true == configParameter.overridden {
        context["parameterName"] = configParameter.name
        context["overridden"] = true
    }

    return context
}

/* secretRefusal rebuilds a refusal whose parameters an override may feed from a secret key: every context text quoting a secret value becomes the marker and a foreign cause quoting one is dropped */
func (instance *Configuration) secretRefusal(refusal error, parameterNames ...string) error {
    secretValues := make([]string, 0, len(parameterNames))
    for _, parameterName := range parameterNames {
        parameter := instance.MustGet(parameterName)
        if false == parameter.IsSecret() {
            continue
        }

        secretValue, textErr := parameter.Text()
        if nil != textErr || "" == secretValue {
            continue
        }

        secretValues = append(secretValues, secretValue)
        secretValues = append(secretValues, splitConfigurationList(secretValue)...)
    }

    if 0 == len(secretValues) {
        return refusal
    }

    return redactedSecretValues(refusal, secretValues)
}

const secretCutMinimumBytes = 6

/* the context keys whose text is a part cut from the refused value: inside a secret they are redacted at any length, a short port being as much the secret as a long one */
var secretCutContextKeys = map[string]struct{}{
    "port": {},
}

func redactedSecretValues(refusal error, secretValues []string) error {
    if nil == refusal {
        return nil
    }

    quotesSecret := func(text string) bool {
        for _, secretValue := range secretValues {
            if "" != secretValue && true == strings.Contains(text, secretValue) {
                return true
            }
        }

        return false
    }

    refusalErr, isRefusalErr := refusal.(*exception.Error)
    if false == isRefusalErr {
        if true == quotesSecret(refusal.Error()) {
            return nil
        }

        return refusal
    }

    /* a value cut out of a secret, the port of an address, is as much the secret as the whole, at any length; any other text under secretCutMinimumBytes, a scheme or a level, names too little of a secret to leak it */
    redactsText := func(key string, text string) bool {
        if true == quotesSecret(text) {
            return true
        }

        if "" == text {
            return false
        }

        if _, isCut := secretCutContextKeys[key]; false == isCut && secretCutMinimumBytes > len(text) {
            return false
        }

        for _, secretValue := range secretValues {
            if true == strings.Contains(secretValue, text) {
                return true
            }
        }

        return false
    }

    context := refusalErr.Context()
    for key, value := range context {
        switch typedValue := value.(type) {
        case string:
            if true == redactsText(key, typedValue) {
                context[key] = internal.RedactedQueryValue
            }
        case []string:
            redactedList := make([]string, len(typedValue))
            for index, text := range typedValue {
                redactedList[index] = text
                if true == redactsText(key, text) {
                    redactedList[index] = internal.RedactedQueryValue
                }
            }

            context[key] = redactedList
        }
    }

    return exception.NewError(refusalErr.Message(), context, redactedSecretValues(refusalErr.CauseErr(), secretValues))
}

/* the cause quotes the value, and an override may feed a limit from a secret key */
func limitRefusalCause(parameter configcontract.Parameter, causeErr error) error {
    if true == parameter.IsSecret() {
        return nil
    }

    return causeErr
}

func MaxRequestBodyBytesRule() bound.Rule[int] {
    return bound.Rule[int]{
        Name:    "HttpConfiguration.MaxRequestBodyBytes",
        Default: DefaultHttpMaxRequestBodyBytes,
        Minimum: 1,
    }
}

func StaticCacheMaxAgeRule() bound.Rule[int] {
    return bound.Rule[int]{
        Name:    "HttpConfiguration.StaticCacheMaxAge",
        Default: DefaultStaticCacheMaxAge,
        Minimum: 0,
    }
}

func SessionTtlRule() bound.Rule[time.Duration] {
    return bound.Rule[time.Duration]{
        Name:              "HttpConfiguration.SessionTtl",
        Default:           DefaultSessionTtl,
        Minimum:           bound.TtlMinimum,
        UnlimitedAdmitted: true,
    }
}

func SessionTombstoneRetentionRule() bound.Rule[time.Duration] {
    return bound.Rule[time.Duration]{
        Name:    "HttpConfiguration.SessionTombstoneRetention",
        Default: DefaultSessionTombstoneRetention,
        Minimum: bound.TtlMinimum,
    }
}

func SessionStorageTimeoutRule() bound.Rule[time.Duration] {
    return bound.Rule[time.Duration]{
        Name:              "HttpConfiguration.SessionStorageTimeout",
        Default:           session.DefaultStorageTimeout,
        Minimum:           bound.TimeoutMinimum,
        UnlimitedAdmitted: true,
    }
}

func SessionMaxSessionsRule() bound.Rule[int] {
    return bound.Rule[int]{
        Name:              "HttpConfiguration.SessionMaxSessions",
        Default:           session.DefaultMaxSessions,
        Minimum:           1,
        UnlimitedAdmitted: true,
    }
}

func SessionMaxPerAccountRule() bound.Rule[int] {
    return bound.Rule[int]{
        Name:              "HttpConfiguration.SessionMaxPerAccount",
        Default:           session.DefaultMaxSessionsPerAccount,
        Minimum:           1,
        UnlimitedAdmitted: true,
    }
}

/* SessionMaxTtlRule has no default: the session manager takes the resolved ttl, so no session outlives it until the key is set. */
func SessionMaxTtlRule() bound.Rule[time.Duration] {
    return bound.Rule[time.Duration]{
        Name:              "HttpConfiguration.SessionMaxTtl",
        Minimum:           bound.TtlMinimum,
        UnlimitedAdmitted: true,
    }
}

func checkedSessionMaxTtl(maxTtl bound.Duration, sessionTtl bound.Resolved[time.Duration]) error {
    if true == maxTtl.IsAbsent() || true == maxTtl.IsUnlimited() {
        return nil
    }

    maxTtlValue, _ := maxTtl.Value()
    if true == sessionTtl.Unlimited || maxTtlValue < sessionTtl.Value {
        return exception.NewError(
            "the maximum session ttl is below the session ttl",
            exceptioncontract.Context{"environmentKey": HttpSessionMaxTtlKey, "ttlKey": HttpSessionTtlKey},
            nil,
        )
    }

    return nil
}

/* SessionAbsoluteLifetimeRule is unlimited by default: a session ends a set time after its sign-in once the key is set. */
func SessionAbsoluteLifetimeRule() bound.Rule[time.Duration] {
    return bound.Rule[time.Duration]{
        Name:             "HttpConfiguration.SessionAbsoluteLifetime",
        Minimum:          bound.TtlMinimum,
        DefaultUnlimited: true,
    }
}

/* checkedSessionAbsoluteLifetime refuses a set maximum session ttl above a bounded absolute lifetime, an unlimited one included, since one of the two lines would be dead */
func checkedSessionAbsoluteLifetime(absoluteLifetime bound.Duration, maxTtl bound.Duration) error {
    lifetimeValue, isBounded := absoluteLifetime.Value()
    if false == isBounded || true == maxTtl.IsAbsent() {
        return nil
    }

    if maxTtlValue, maxTtlBounded := maxTtl.Value(); true == maxTtlBounded && maxTtlValue <= lifetimeValue {
        return nil
    }

    return exception.NewError(
        "the maximum session ttl is above the absolute lifetime",
        exceptioncontract.Context{"environmentKey": HttpSessionMaxTtlKey, "lifetimeKey": HttpSessionAbsoluteLifetimeKey},
        nil,
    )
}

/* SessionTouchIntervalRule has no default: the session manager takes half the resolved ttl. */
func SessionTouchIntervalRule() bound.Rule[time.Duration] {
    return bound.Rule[time.Duration]{
        Name:    "HttpConfiguration.SessionTouchInterval",
        Minimum: bound.TtlMinimum,
    }
}

func checkedSessionSliding(slidingExpiry bool, touchInterval bound.Duration, sessionTtl bound.Resolved[time.Duration]) error {
    if false == slidingExpiry {
        if false == touchInterval.IsAbsent() {
            return exception.NewError(
                "the session touch interval is set with sliding expiry off",
                exceptioncontract.Context{"environmentKey": HttpSessionTouchIntervalKey, "requires": HttpSessionSlidingExpiryKey},
                nil,
            )
        }

        return nil
    }

    if true == sessionTtl.Unlimited {
        return exception.NewError(
            "sliding session expiry has nothing to slide under an unlimited session ttl",
            exceptioncontract.Context{"environmentKey": HttpSessionSlidingExpiryKey, "ttlKey": HttpSessionTtlKey},
            nil,
        )
    }

    if touchIntervalValue, isSet := touchInterval.Value(); true == isSet && sessionTtl.Value <= touchIntervalValue {
        return exception.NewError(
            "the session touch interval is not below the session ttl",
            exceptioncontract.Context{"environmentKey": HttpSessionTouchIntervalKey, "ttlKey": HttpSessionTtlKey},
            nil,
        )
    }

    return nil
}

func ShutdownTimeoutRule() bound.Rule[time.Duration] {
    return bound.Rule[time.Duration]{
        Name:    "ApplicationConfig.HttpServer.ShutdownTimeout",
        Default: DefaultHttpShutdownTimeout,
        Minimum: bound.TimeoutMinimum,
    }
}

/* HttpReadTimeoutRule and the three http timeout rules after it refuse unlimited: net/http reads no bound as no timeout. */
func HttpReadTimeoutRule() bound.Rule[time.Duration] {
    return bound.Rule[time.Duration]{
        Name:    "ApplicationConfig.HttpServer.ReadTimeout",
        Default: DefaultHttpReadTimeout,
        Minimum: bound.TimeoutMinimum,
    }
}

func HttpReadHeaderTimeoutRule() bound.Rule[time.Duration] {
    return bound.Rule[time.Duration]{
        Name:    "ApplicationConfig.HttpServer.ReadHeaderTimeout",
        Default: DefaultHttpReadHeaderTimeout,
        Minimum: bound.TimeoutMinimum,
    }
}

func HttpWriteTimeoutRule() bound.Rule[time.Duration] {
    return bound.Rule[time.Duration]{
        Name:    "ApplicationConfig.HttpServer.WriteTimeout",
        Default: DefaultHttpWriteTimeout,
        Minimum: bound.TimeoutMinimum,
    }
}

func HttpIdleTimeoutRule() bound.Rule[time.Duration] {
    return bound.Rule[time.Duration]{
        Name:    "ApplicationConfig.HttpServer.IdleTimeout",
        Default: DefaultHttpIdleTimeout,
        Minimum: bound.TimeoutMinimum,
    }
}

func HttpMaxHeaderBytesRule() bound.Rule[int] {
    return bound.Rule[int]{
        Name:    "ApplicationConfig.HttpServer.MaxHeaderBytes",
        Default: DefaultHttpMaxHeaderBytes,
        Minimum: 4 << 10,
        /* net/http adds 4 KiB of its own, and a sum past the largest int refuses every request */
        Maximum: math.MaxInt - 4<<10,
    }
}

func TeardownTimeoutRule() bound.Rule[time.Duration] {
    return bound.Rule[time.Duration]{
        Name:              "ApplicationConfig.TeardownTimeout",
        Default:           DefaultTeardownTimeout,
        Minimum:           bound.TimeoutMinimum,
        UnlimitedAdmitted: true,
    }
}

/* UnavailableRetryAfterRule bounds the Retry-After of an infrastructure-failure 503: 5s when left out, 1s to 1h, unlimited refused. */
func UnavailableRetryAfterRule() bound.Rule[time.Duration] {
    return bound.Rule[time.Duration]{
        Name:    "ApplicationConfig.HttpKernel.UnavailableRetryAfter",
        Default: DefaultUnavailableRetryAfter,
        Minimum: bound.TtlMinimum,
        Maximum: maximumUnavailableRetryAfter,
    }
}
