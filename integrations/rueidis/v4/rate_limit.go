package rueidis

import (
    "context"
    "errors"
    "strconv"
    "time"

    "github.com/precision-soft/melody/integrations/rueidis/v4/internal/callbound"
    "github.com/precision-soft/melody/integrations/rueidis/v4/internal/storefailure"
    "github.com/precision-soft/melody/v4/bound"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
    httpcontract "github.com/precision-soft/melody/v4/http/contract"
    "github.com/redis/rueidis"
)

/* not rate_limit:, the prefix the earlier majors' string counters live under, so a hash counter never lands on a key a third-major instance sharing the store increments */
const rateLimiterPrefixSuffix = "rate_limiter:"

const defaultRateLimiterCallTimeout = 250 * time.Millisecond

/* the expiry is armed by any call finding the key without one: a key that lost its ttl would otherwise refuse its requests for good under the fail-closed default */
var rateLimiterScript = rueidis.NewLuaScript(`local count = redis.call("hincrby", KEYS[1], "count", 1)
local ttl = -1
if count ~= 1 then
    ttl = redis.call("pttl", KEYS[1])
end
local window = redis.call("hget", KEYS[1], "window")
if count == 1 or not window then
    local now = redis.call("time")
    window = now[1] .. "." .. now[2]
    redis.call("hset", KEYS[1], "window", window)
end
if count == 1 or ttl < 0 then
    redis.call("pexpire", KEYS[1], tonumber(ARGV[1]))
    ttl = tonumber(ARGV[1])
end
return {count, ttl, window}`)

/* rateLimiterRefundScript takes back at most the units the counter holds, only while the counter's window is the one the refund names, so a refund never goes below zero nor reaches a newer window; HINCRBY keeps the counter's ttl and a lapsed counter is absent, so a refund never creates a counter. */
var rateLimiterRefundScript = rueidis.NewLuaScript(`local count = tonumber(redis.call("hget", KEYS[1], "count"))
if not count or count <= 0 then
    return 0
end
if redis.call("hget", KEYS[1], "window") ~= ARGV[2] then
    return 0
end
local refunded = math.min(count, tonumber(ARGV[1]))
redis.call("hincrby", KEYS[1], "count", -refunded)
return refunded`)

type RateLimiterFailureMode string

const (
    /* RateLimiterFailureClosed denies the request when the store cannot be reached — the strict default, right for login/OTP-style endpoints where an outage must not lift the limit. */
    RateLimiterFailureClosed RateLimiterFailureMode = "closed"

    /* RateLimiterFailureOpen allows the request when the store cannot be reached — availability over strictness, right for plain traffic shaping where a store outage must not become an outage of every limited route. */
    RateLimiterFailureOpen RateLimiterFailureMode = "open"
)

/* RateLimiterConfig declares the limiter beside its name, limit and window; every field has a default. */
type RateLimiterConfig struct {
    /* KeyPrefix opens every counter, used verbatim: <namespace>:rate_limiter: when empty, the connection's namespace; a counter is keyed <KeyPrefix><name>:<key>, so a prefix ends with its separator, or two limiters can share a counter. */
    KeyPrefix string

    /* FailureMode is the answer when the store cannot be reached, RateLimiterFailureClosed when left out; any other value is refused, so a misspelt mode is not read as closed. */
    FailureMode RateLimiterFailureMode

    /* CallTimeout caps every round trip on top of the caller's runtime context, so a request without a deadline, as melody's http kernel leaves it, fails fast, which fail-closed login and OTP routes depend on. 250ms by default, at least 1ms, unlimited refused. */
    CallTimeout bound.Duration
}

var rateLimiterCallTimeoutRule = callTimeoutRule("RateLimiterConfig.CallTimeout", defaultRateLimiterCallTimeout)

/* NewRateLimiter returns a Redis-backed fixed-window limiter shared by every instance, admitting up to twice the limit across a window edge; the name, 1 to 64 bytes of [A-Za-z0-9._-], keys the counters; an argument or a field outside its rule panics naming it. */
func NewRateLimiter(connection *Connection, name string, limit int, window time.Duration, config RateLimiterConfig) *RateLimiter {
    refuseNilConnection(connection)

    refuseMalformedLimiterName(name)
    refuseArgumentBelowMinimum(1 > limit, "limit", name, strconv.Itoa(limit), "1")
    refuseArgumentBelowMinimum(bound.TimeoutMinimum > window, "window", name, window.String(), bound.TimeoutMinimum.String())

    failureMode := config.FailureMode
    if "" == failureMode {
        failureMode = RateLimiterFailureClosed
    }

    if RateLimiterFailureClosed != failureMode && RateLimiterFailureOpen != failureMode {
        exception.Panic(
            exception.NewError(
                "the rate limiter failure mode is unknown",
                exceptioncontract.Context{
                    "field":   "RateLimiterConfig.FailureMode",
                    "value":   string(config.FailureMode),
                    "allowed": string(RateLimiterFailureClosed) + ", " + string(RateLimiterFailureOpen),
                },
                nil,
            ),
        )
    }

    callTimeout, callTimeoutErr := bound.Resolve(config.CallTimeout, rateLimiterCallTimeoutRule)
    if nil != callTimeoutErr {
        exception.Panic(exception.FromError(callTimeoutErr))
    }

    prefix := config.KeyPrefix
    if "" == prefix {
        prefix = connection.namespacedName(rateLimiterPrefixSuffix)
    }

    return &RateLimiter{
        connection:  connection,
        name:        name,
        limit:       limit,
        window:      window,
        prefix:      prefix,
        failureMode: failureMode,
        callTimeout: callTimeout.Value,
    }
}

const limiterNameMaximumLength = 64

/* the colon is left out so a counter key <name>:<key> splits one way only */
func refuseMalformedLimiterName(name string) {
    wellFormed := 0 < len(name) && limiterNameMaximumLength >= len(name)

    for index := 0; true == wellFormed && index < len(name); index++ {
        character := name[index]
        wellFormed = ('a' <= character && 'z' >= character) ||
            ('A' <= character && 'Z' >= character) ||
            ('0' <= character && '9' >= character) ||
            '.' == character || '_' == character || '-' == character
    }

    if true == wellFormed {
        return
    }

    exception.Panic(
        exception.NewError(
            "the limiter name is malformed",
            exceptioncontract.Context{
                "argument": "name",
                "value":    name,
                "grammar":  "[A-Za-z0-9._-]{1,64}",
            },
            nil,
        ),
    )
}

func refuseArgumentBelowMinimum(isBelow bool, argument string, name string, value string, minimum string) {
    if false == isBelow {
        return
    }

    exception.Panic(
        exception.NewError(
            "the limit is below its minimum",
            exceptioncontract.Context{
                "argument": argument,
                "limiter":  name,
                "value":    value,
                "minimum":  minimum,
            },
            nil,
        ),
    )
}

type RateLimiter struct {
    connection  *Connection
    name        string
    limit       int
    window      time.Duration
    prefix      string
    failureMode RateLimiterFailureMode
    callTimeout time.Duration
}

func (instance *RateLimiter) Name() string {
    return instance.name
}

/* Allow charges one call to the key under the runtime's context, capped by CallTimeout. On a store failure the decision is the failure mode's, answered beside the error. */
func (instance *RateLimiter) Allow(runtimeInstance containercontract.Runtime, key string, _ httpcontract.AllowOptions) (httpcontract.RateLimitDecision, error) {
    if refusalErr := containercontract.RefuseNilRuntime(runtimeInstance, "rueidis.RateLimiter.Allow"); nil != refusalErr {
        return httpcontract.RateLimitDecision{Limit: instance.limit}, refusalErr
    }

    parentContext := runtimeInstance.Context()
    callContext, cancel := context.WithTimeout(parentContext, instance.callTimeout)
    defer cancel()

    milliseconds := strconv.FormatInt(instance.window.Milliseconds(), 10)

    /* a lazy dial is waited for within the call timeout, and one that fails is a store failure, answered under the failure mode */
    client, resultErr := instance.connection.clientWithContext(callContext)

    var count, ttl int64
    var window string
    if nil == resultErr {
        var reply rateLimiterReply
        reply, resultErr = callbound.Within(callContext, func() (rateLimiterReply, error) {
            replyCount, replyTtl, replyWindow, replyErr := readRateLimiterReply(rateLimiterScript.Exec(callContext, client, []string{instance.counterKey(key)}, []string{milliseconds}))

            return rateLimiterReply{count: replyCount, ttl: replyTtl, window: replyWindow}, replyErr
        })
        count, ttl, window = reply.count, reply.ttl, reply.window
    }

    if nil != resultErr {
        failureErr := instance.failure(
            parentContext,
            callContext,
            key,
            resultErr,
            "redis rate limiter call cancelled by the caller",
            "redis rate limiter call ended by the caller's deadline",
            "redis rate limiter store failure",
        )

        return httpcontract.RateLimitDecision{Allowed: RateLimiterFailureOpen == instance.failureMode, Limit: instance.limit}, failureErr
    }

    if int64(instance.limit) >= count {
        return httpcontract.RateLimitDecision{Allowed: true, Remaining: instance.limit - int(count), Limit: instance.limit, Window: httpcontract.RateLimitWindow(window)}, nil
    }

    return httpcontract.RateLimitDecision{RetryAfter: time.Duration(max(ttl, 0)) * time.Millisecond, Limit: instance.limit}, nil
}

type rateLimiterReply struct {
    count  int64
    ttl    int64
    window string
}

func readRateLimiterReply(result rueidis.RedisResult) (int64, int64, string, error) {
    reply, replyErr := result.ToArray()
    if nil != replyErr {
        return 0, 0, "", replyErr
    }

    if 3 != len(reply) {
        return 0, 0, "", exception.NewError(errRateLimiterUnexpectedReply.Error(), map[string]any{"length": len(reply)}, errRateLimiterUnexpectedReply)
    }

    count, countErr := reply[0].AsInt64()
    ttl, ttlErr := reply[1].AsInt64()
    window, windowErr := reply[2].ToString()
    if joinedErr := errors.Join(countErr, ttlErr, windowErr); nil != joinedErr {
        return 0, 0, "", exception.NewError(errRateLimiterUnexpectedReply.Error(), nil, errors.Join(errRateLimiterUnexpectedReply, joinedErr))
    }

    return count, ttl, window, nil
}

/* Reset drops the key's counter under the runtime's context, capped by CallTimeout, and answers a failure to do so: a failed reset leaves an account locked after a successful login. */
func (instance *RateLimiter) Reset(runtimeInstance containercontract.Runtime, key string) error {
    if refusalErr := containercontract.RefuseNilRuntime(runtimeInstance, "rueidis.RateLimiter.Reset"); nil != refusalErr {
        return refusalErr
    }

    parentContext := runtimeInstance.Context()
    callContext, cancel := context.WithTimeout(parentContext, instance.callTimeout)
    defer cancel()

    client, resultErr := instance.connection.clientWithContext(callContext)
    if nil == resultErr {
        _, resultErr = callbound.Within(callContext, func() (struct{}, error) {
            return struct{}{}, client.Do(callContext, client.B().Del().Key(instance.counterKey(key)).Build()).Error()
        })
    }

    if nil != resultErr {
        return instance.failure(
            parentContext,
            callContext,
            key,
            resultErr,
            "redis rate limiter reset cancelled by the caller",
            "redis rate limiter reset ended by the caller's deadline",
            "redis rate limiter reset failed",
        )
    }

    return nil
}

/* Refund takes back up to units calls counted against the key in the window options.Window names; see the README. */
func (instance *RateLimiter) Refund(runtimeInstance containercontract.Runtime, key string, units int, options httpcontract.RefundOptions) error {
    if refusalErr := containercontract.RefuseNilRuntime(runtimeInstance, "rueidis.RateLimiter.Refund"); nil != refusalErr {
        return refusalErr
    }

    if 1 > units {
        return exception.NewError(
            httpcontract.ErrRefundUnitsBelowOne.Error(),
            exceptioncontract.Context{"argument": "units", "limiter": instance.name, "value": units, "minimum": 1},
            httpcontract.ErrRefundUnitsBelowOne,
        )
    }

    if "" == options.Window {
        return exception.NewError(
            httpcontract.ErrRefundWindowMissing.Error(),
            exceptioncontract.Context{"field": "RefundOptions.Window", "limiter": instance.name},
            httpcontract.ErrRefundWindowMissing,
        )
    }

    parentContext := runtimeInstance.Context()
    callContext, cancel := context.WithTimeout(parentContext, instance.callTimeout)
    defer cancel()

    client, resultErr := instance.connection.clientWithContext(callContext)
    if nil == resultErr {
        _, resultErr = callbound.Within(callContext, func() (struct{}, error) {
            return struct{}{}, rateLimiterRefundScript.Exec(callContext, client, []string{instance.counterKey(key)}, []string{strconv.Itoa(units), string(options.Window)}).Error()
        })
    }

    if nil != resultErr {
        return instance.failure(
            parentContext,
            callContext,
            key,
            resultErr,
            "redis rate limiter refund cancelled by the caller",
            "redis rate limiter refund ended by the caller's deadline",
            "redis rate limiter refund failed",
        )
    }

    return nil
}

func (instance *RateLimiter) counterKey(key string) string {
    return instance.prefix + instance.name + ":" + key
}

/* the caller's own cancellation or deadline is not a store failure and stays unmarked; the call timeout's deadline is, since that budget exists to catch a slow store */
func (instance *RateLimiter) failure(
    parentContext context.Context,
    callContext context.Context,
    key string,
    resultErr error,
    cancelledMessage string,
    deadlineMessage string,
    storeMessage string,
) error {
    errorContext := map[string]any{"keyLength": len(key), "limiter": instance.name, "failureMode": string(instance.failureMode)}

    if true == storefailure.IsCallPanic(resultErr) {
        return exception.NewError(storeMessage, errorContext, resultErr)
    }

    if true == exception.ChainIs(resultErr, context.Canceled) {
        return exception.NewError(cancelledMessage, errorContext, resultErr)
    }

    if true == exception.ChainIs(resultErr, context.DeadlineExceeded) && (nil != parentContext.Err() || true == deadlinePassed(parentContext)) {
        return exception.NewError(deadlineMessage, errorContext, resultErr)
    }

    if true == exception.ChainIs(resultErr, context.DeadlineExceeded) && true == deadlinePassed(callContext) {
        errorContext["bound"] = rateLimiterCallTimeoutRule.Name
    }

    /* any reply, one of another shape included, is an answer: only a store that could not answer is marked */
    if true == exception.ChainIs(resultErr, errRateLimiterUnexpectedReply) || false == storeCouldNotAnswer(parentContext, instance.connection, resultErr) {
        return exception.NewError(storeMessage, errorContext, resultErr)
    }

    return exception.NewError(storeMessage, errorContext, exception.MarkInfrastructureFailure(resultErr))
}

/* errRateLimiterUnexpectedReply is a script reply this limiter cannot read: an answer, never an outage */
var errRateLimiterUnexpectedReply = errors.New("redis rate limiter script answered an unexpected reply")

var _ httpcontract.RateLimiter = (*RateLimiter)(nil)
