package cache

import (
    "context"
    "math"
    "sort"
    "strconv"
    "strings"
    "sync/atomic"
    "time"
    "unicode/utf8"

    melodyrueidis "github.com/precision-soft/melody/integrations/rueidis/v4"
    "github.com/precision-soft/melody/v4/bound"
    cachecontract "github.com/precision-soft/melody/v4/cache/contract"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    melodyruntime "github.com/precision-soft/melody/v4/container/runtime"
    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
    "github.com/redis/rueidis"

    "github.com/precision-soft/melody/integrations/rueidis/v4/internal/callbound"
    "github.com/precision-soft/melody/integrations/rueidis/v4/internal/redisglob"
    "github.com/precision-soft/melody/integrations/rueidis/v4/internal/redisnode"
    "github.com/precision-soft/melody/integrations/rueidis/v4/internal/storefailure"
)

const backendPrefixSuffix = "cache:"

const roundTripCauseGrace = 100 * time.Millisecond

/* ErrCallTimeout marks a round trip cut by CallTimeout; it unwraps to context.DeadlineExceeded. */
var ErrCallTimeout error = callTimeoutCause{}

type callTimeoutCause struct{}

func (callTimeoutCause) Error() string {
    return "the round trip ran past BackendConfig.CallTimeout"
}

func (callTimeoutCause) Unwrap() error {
    return context.DeadlineExceeded
}

func (callTimeoutCause) Timeout() bool {
    return true
}

/* BackendConfig declares the backend; its zero value is the default. */
type BackendConfig struct {
    /* KeyPrefix isolates the backend, used verbatim: <namespace>:cache: when empty, the connection's namespace, so applications sharing a store are kept apart by their namespaces. */
    KeyPrefix string

    /* ScanCount is the COUNT hint of the SCAN walk: 1000 by default, at least 1. */
    ScanCount bound.Count

    /* DeleteBatch bounds the keys one UNLINK batch of Clear and ClearByPrefix carries: 500 by default, at least 1. */
    DeleteBatch bound.Count

    /* MaxKeyLength bounds the key before the prefix: 1024 by default, at least 1. */
    MaxKeyLength bound.Count

    /* CallTimeout bounds every round trip on top of the runtime's context: 1s by default, at least 1ms. */
    CallTimeout bound.Duration
}

var backendScanCountRule = bound.Rule[int]{
    Name:    "BackendConfig.ScanCount",
    Default: 1000,
    Minimum: 1,
}

var backendDeleteBatchRule = bound.Rule[int]{
    Name:    "BackendConfig.DeleteBatch",
    Default: 500,
    Minimum: 1,
}

var backendMaxKeyLengthRule = bound.Rule[int]{
    Name:    "BackendConfig.MaxKeyLength",
    Default: cachecontract.MaxKeyLength,
    Minimum: 1,
}

var backendCallTimeoutRule = bound.Rule[time.Duration]{
    Name:    "BackendConfig.CallTimeout",
    Default: time.Second,
    Minimum: bound.TimeoutMinimum,
}

type resolvedBackend struct {
    prefix       string
    scanCount    int
    deleteBatch  int
    maxKeyLength int
    callTimeout  time.Duration
}

func resolveBackendConfig(config BackendConfig) (resolvedBackend, error) {
    scanCount, scanCountErr := bound.Resolve(config.ScanCount, backendScanCountRule)
    if nil != scanCountErr {
        return resolvedBackend{}, scanCountErr
    }

    deleteBatch, deleteBatchErr := bound.Resolve(config.DeleteBatch, backendDeleteBatchRule)
    if nil != deleteBatchErr {
        return resolvedBackend{}, deleteBatchErr
    }

    maxKeyLength, maxKeyLengthErr := bound.Resolve(config.MaxKeyLength, backendMaxKeyLengthRule)
    if nil != maxKeyLengthErr {
        return resolvedBackend{}, maxKeyLengthErr
    }

    callTimeout, callTimeoutErr := bound.Resolve(config.CallTimeout, backendCallTimeoutRule)
    if nil != callTimeoutErr {
        return resolvedBackend{}, callTimeoutErr
    }

    /* empty is the connection's default, filled at construction */
    prefix := config.KeyPrefix

    return resolvedBackend{
        prefix:       prefix,
        scanCount:    scanCount.Value,
        deleteBatch:  deleteBatch.Value,
        maxKeyLength: maxKeyLength.Value,
        callTimeout:  callTimeout.Value,
    }, nil
}

/* NewBackend builds the redis-backed cache; a nil connection or a limit outside its rule is refused. */
func NewBackend(connection *melodyrueidis.Connection, config BackendConfig) (*Backend, error) {
    if nil == connection {
        return nil, exception.NewError(
            "redis connection is nil",
            exceptioncontract.Context{"argument": "connection"},
            nil,
        )
    }

    resolved, resolveErr := resolveBackendConfig(config)
    if nil != resolveErr {
        return nil, resolveErr
    }

    return newBackendFromResolved(connection, resolved), nil
}

func newBackendFromResolved(connection *melodyrueidis.Connection, resolved resolvedBackend) *Backend {
    prefix := resolved.prefix
    if "" == prefix {
        prefix = connection.Namespace() + ":" + backendPrefixSuffix
    }

    return &Backend{
        connection:   connection,
        prefix:       prefix,
        scanCount:    resolved.scanCount,
        deleteBatch:  resolved.deleteBatch,
        maxKeyLength: resolved.maxKeyLength,
        callTimeout:  resolved.callTimeout,
    }
}

type Backend struct {
    connection   *melodyrueidis.Connection
    prefix       string
    scanCount    int
    deleteBatch  int
    maxKeyLength int
    callTimeout  time.Duration
    closed       atomic.Bool
    /* readNodeRole asks a node ROLE; nil is redisnode.ReadRole, a test replaces it to stand a replica in */
    readNodeRole func(ctx context.Context, node rueidis.Client) (redisnode.Role, error)
}

type roundTripContext func() (context.Context, context.CancelFunc, func(error) error)

func (instance *Backend) commandContext(ctx context.Context) (context.Context, context.CancelFunc) {
    return context.WithTimeoutCause(ctx, instance.callTimeout, ErrCallTimeout)
}

/* roundTripError names a round trip the call timeout cut and marks the store's outage, a call timeout included, as an infrastructure failure; the caller's own cancellation or deadline is answered as it is */
func (instance *Backend) roundTripError(commandContext context.Context, operation string, roundTripErr error) error {
    if true == storefailure.IsCallPanic(roundTripErr) {
        return roundTripErr
    }

    namedErr := instance.namedRoundTripError(commandContext, operation, roundTripErr)
    if nil == namedErr {
        return nil
    }

    if true == exception.ChainIs(namedErr, ErrCallTimeout) {
        return exception.MarkInfrastructureFailure(namedErr)
    }

    /* the connection does not tell this package it was closed, so the client's own closing answer is read */
    if true == exception.ChainIs(namedErr, rueidis.ErrClosing) {
        return namedErr
    }

    if true == endedByTheCaller(commandContext) || false == storefailure.CouldNotAnswer(namedErr) {
        return namedErr
    }

    return exception.MarkInfrastructureFailure(namedErr)
}

/* endedByTheCaller reads a command context that ended, or whose deadline passed, for another cause than the call timeout */
func endedByTheCaller(commandContext context.Context) bool {
    if nil != commandContext.Err() {
        return ErrCallTimeout != context.Cause(commandContext)
    }

    deadline, hasDeadline := commandContext.Deadline()

    return true == hasDeadline && false == time.Now().Before(deadline)
}

func (instance *Backend) namedRoundTripError(commandContext context.Context, operation string, roundTripErr error) error {
    if nil == roundTripErr || false == exception.ChainIs(roundTripErr, context.DeadlineExceeded) {
        return roundTripErr
    }

    /* the client can see the deadline before the timer records its cause, so a past deadline is waited out */
    if nil == commandContext.Err() {
        deadline, hasDeadline := commandContext.Deadline()
        if false == hasDeadline || true == time.Now().Before(deadline) {
            return roundTripErr
        }

        /* a context reporting a deadline it never signals is answered unnamed past the grace */
        causeGraceTimer := time.NewTimer(roundTripCauseGrace)
        defer causeGraceTimer.Stop()

        select {
        case <-commandContext.Done():
        case <-causeGraceTimer.C:
            return roundTripErr
        }
    }

    if ErrCallTimeout != context.Cause(commandContext) {
        return roundTripErr
    }

    return exception.NewError(
        "cache round trip was cut by BackendConfig.CallTimeout",
        exceptioncontract.Context{
            "field":       "BackendConfig.CallTimeout",
            "callTimeout": instance.callTimeout.String(),
            "operation":   operation,
        },
        ErrCallTimeout,
    )
}

func (instance *Backend) walkRoundTrip(ctx context.Context, operation string) roundTripContext {
    return func() (context.Context, context.CancelFunc, func(error) error) {
        commandContext, cancel := instance.commandContext(ctx)

        return commandContext, cancel, func(roundTripErr error) error {
            return instance.roundTripError(commandContext, operation, roundTripErr)
        }
    }
}

/* clientWithin waits for the connection's client within the door's command context, so a lazy dial counts against BackendConfig.CallTimeout and a cut one is named as the call timeout */
func (instance *Backend) clientWithin(runtimeInstance containercontract.Runtime, commandContext context.Context, operation string) (rueidis.Client, error) {
    client, clientErr := instance.connection.ClientWithRuntime(melodyruntime.WithContext(runtimeInstance, commandContext))
    if nil != clientErr {
        return nil, instance.roundTripError(commandContext, operation, clientErr)
    }

    return client, nil
}

/* setCommand is the SET of one key, with its expiry when the ttl is not unlimited */
/* the value is copied, since a call its caller stopped waiting for still writes it after the caller may have reused the slice */
func setCommand(client rueidis.Client, normalizedKey string, payload []byte, expiry time.Duration) rueidis.Completed {
    if 0 < expiry {
        return client.B().Set().Key(normalizedKey).Value(string(payload)).Px(expiry).Build()
    }

    return client.B().Set().Key(normalizedKey).Value(string(payload)).Build()
}

func (instance *Backend) refuseBeforeArguments(runtimeInstance containercontract.Runtime, door string) error {
    if nilErr := containercontract.RefuseNilRuntime(runtimeInstance, door); nil != nilErr {
        return nilErr
    }

    return instance.refuseWhenClosed()
}

func (instance *Backend) refuseWhenClosed() error {
    if true == instance.closed.Load() {
        return exception.NewError(
            "cache backend is closed",
            nil,
            nil,
        )
    }

    return nil
}

func (instance *Backend) Get(runtimeInstance containercontract.Runtime, key string) ([]byte, bool, error) {
    if refusalErr := instance.refuseBeforeArguments(runtimeInstance, "cache.Backend.Get"); nil != refusalErr {
        return nil, false, refusalErr
    }

    ctx := runtimeInstance.Context()

    normalizedKey, normalizeErr := instance.normalizeKey(key)
    if nil != normalizeErr {
        return nil, false, normalizeErr
    }

    if doneErr := ctx.Err(); nil != doneErr {
        return nil, false, doneErr
    }

    commandContext, cancel := instance.commandContext(ctx)
    defer cancel()

    client, clientErr := instance.clientWithin(runtimeInstance, commandContext, "Get")
    if nil != clientErr {
        return nil, false, clientErr
    }

    payload, getErr := callbound.Within(commandContext, func() ([]byte, error) {
        return client.Do(
            commandContext,
            client.B().Get().Key(normalizedKey).Build(),
        ).AsBytes()
    })
    if nil != getErr {
        if true == rueidis.IsRedisNil(getErr) {
            return nil, false, nil
        }

        return nil, false, instance.roundTripError(commandContext, "Get", getErr)
    }

    return payload, true, nil
}

func (instance *Backend) Set(runtimeInstance containercontract.Runtime, key string, payload []byte, ttl bound.Duration, _ cachecontract.SetOptions) error {
    if refusalErr := instance.refuseBeforeArguments(runtimeInstance, "cache.Backend.Set"); nil != refusalErr {
        return refusalErr
    }

    ctx := runtimeInstance.Context()

    normalizedKey, normalizeErr := instance.normalizeKey(key)
    if nil != normalizeErr {
        return normalizeErr
    }

    expiry, ttlErr := cachecontract.ResolveTtl(ttl)
    if nil != ttlErr {
        return ttlErr
    }

    if doneErr := ctx.Err(); nil != doneErr {
        return doneErr
    }

    commandContext, cancel := instance.commandContext(ctx)
    defer cancel()

    client, clientErr := instance.clientWithin(runtimeInstance, commandContext, "Set")
    if nil != clientErr {
        return clientErr
    }

    /* pinned, since callbound may run the call again and the client recycles a command it has sent */
    command := setCommand(client, normalizedKey, payload, expiry).Pin()

    _, setErr := callbound.Within(commandContext, func() (struct{}, error) {
        return struct{}{}, client.Do(commandContext, command).Error()
    })

    return instance.roundTripError(commandContext, "Set", setErr)
}

func (instance *Backend) Delete(runtimeInstance containercontract.Runtime, key string) error {
    if refusalErr := instance.refuseBeforeArguments(runtimeInstance, "cache.Backend.Delete"); nil != refusalErr {
        return refusalErr
    }

    ctx := runtimeInstance.Context()

    normalizedKey, normalizeErr := instance.normalizeKey(key)
    if nil != normalizeErr {
        return normalizeErr
    }

    if doneErr := ctx.Err(); nil != doneErr {
        return doneErr
    }

    commandContext, cancel := instance.commandContext(ctx)
    defer cancel()

    client, clientErr := instance.clientWithin(runtimeInstance, commandContext, "Delete")
    if nil != clientErr {
        return clientErr
    }

    _, deleteErr := callbound.Within(commandContext, func() (struct{}, error) {
        return struct{}{}, client.Do(
            commandContext,
            client.B().Del().Key(normalizedKey).Build(),
        ).Error()
    })

    return instance.roundTripError(commandContext, "Delete", deleteErr)
}

func (instance *Backend) Has(runtimeInstance containercontract.Runtime, key string) (bool, error) {
    if refusalErr := instance.refuseBeforeArguments(runtimeInstance, "cache.Backend.Has"); nil != refusalErr {
        return false, refusalErr
    }

    ctx := runtimeInstance.Context()

    normalizedKey, normalizeErr := instance.normalizeKey(key)
    if nil != normalizeErr {
        return false, normalizeErr
    }

    if doneErr := ctx.Err(); nil != doneErr {
        return false, doneErr
    }

    commandContext, cancel := instance.commandContext(ctx)
    defer cancel()

    client, clientErr := instance.clientWithin(runtimeInstance, commandContext, "Has")
    if nil != clientErr {
        return false, clientErr
    }

    count, hasErr := callbound.Within(commandContext, func() (int64, error) {
        return client.Do(
            commandContext,
            client.B().Exists().Key(normalizedKey).Build(),
        ).AsInt64()
    })
    if nil != hasErr {
        return false, instance.roundTripError(commandContext, "Has", hasErr)
    }

    return 0 != count, nil
}

func (instance *Backend) Clear(runtimeInstance containercontract.Runtime) error {
    if refusalErr := instance.refuseBeforeArguments(runtimeInstance, "cache.Backend.Clear"); nil != refusalErr {
        return refusalErr
    }

    ctx := runtimeInstance.Context()

    if doneErr := ctx.Err(); nil != doneErr {
        return doneErr
    }

    dialContext, dialCancel := instance.commandContext(ctx)
    client, clientErr := instance.clientWithin(runtimeInstance, dialContext, "Clear")
    dialCancel()
    if nil != clientErr {
        return clientErr
    }

    return instance.deleteMatching(client, instance.walkRoundTrip(ctx, "Clear"), redisglob.Escape(instance.prefix)+"*")
}

/* deleteMatching deletes page by page as the scan walks, so memory holds one delete batch whatever the key count; a failure leaves the keys deleted so far deleted and names how many. */
func (instance *Backend) deleteMatching(client rueidis.Client, roundTrip roundTripContext, pattern string) error {
    deleter := instance.newBatchDeleter(client, roundTrip)

    walkedNodes, walkedErr := instance.walkedNodes(client, roundTrip)
    if nil != walkedErr {
        return walkedErr
    }

    for _, node := range walkedNodes {
        if scanErr := scanNodeKeys(roundTrip, node, pattern, instance.scanCount, deleter.add); nil != scanErr {
            /* a failed batch reaches here already answered by its flush, so only the scan's own failure is wrapped */
            if true == deleter.failed {
                return scanErr
            }

            return deleter.failure(scanErr)
        }
    }

    return deleter.flush()
}

/* walkedNodes asks every node rueidis knows its ROLE and answers the masters, plus a node whose role the server would not tell; a replica is skipped, and one that does not answer is skipped when a master names it */
func (instance *Backend) walkedNodes(client rueidis.Client, roundTrip roundTripContext) ([]rueidis.Client, error) {
    readNodeRole := instance.readNodeRole
    if nil == readNodeRole {
        readNodeRole = redisnode.ReadRole
    }

    return redisnode.Walked(client.Nodes(), func(address string, node rueidis.Client) (redisnode.Role, error) {
        ctx, cancel, name := roundTrip()
        defer cancel()

        role, roleErr := callbound.Within(ctx, func() (redisnode.Role, error) {
            return readNodeRole(ctx, node)
        })

        return role, name(roleErr)
    })
}

/* ClearByPrefix matches prefix literally, whatever glob characters it holds. */
func (instance *Backend) ClearByPrefix(runtimeInstance containercontract.Runtime, prefix string) error {
    if refusalErr := instance.refuseBeforeArguments(runtimeInstance, "cache.Backend.ClearByPrefix"); nil != refusalErr {
        return refusalErr
    }

    ctx := runtimeInstance.Context()

    normalizedPrefix, normalizeErr := instance.normalizeKey(prefix)
    if nil != normalizeErr {
        return normalizeErr
    }

    if doneErr := ctx.Err(); nil != doneErr {
        return doneErr
    }

    dialContext, dialCancel := instance.commandContext(ctx)
    client, clientErr := instance.clientWithin(runtimeInstance, dialContext, "ClearByPrefix")
    dialCancel()
    if nil != clientErr {
        return clientErr
    }

    return instance.deleteMatching(client, instance.walkRoundTrip(ctx, "ClearByPrefix"), redisglob.Escape(normalizedPrefix)+"*")
}

func (instance *Backend) Many(runtimeInstance containercontract.Runtime, keys []string) (map[string][]byte, error) {
    if refusalErr := instance.refuseBeforeArguments(runtimeInstance, "cache.Backend.Many"); nil != refusalErr {
        return nil, refusalErr
    }

    ctx := runtimeInstance.Context()

    result := make(map[string][]byte, len(keys))

    normalizedKeys := make([]string, 0, len(keys))
    for _, key := range keys {
        normalizedKey, normalizeErr := instance.normalizeKey(key)
        if nil != normalizeErr {
            return nil, normalizeErr
        }

        normalizedKeys = append(normalizedKeys, normalizedKey)
    }

    if doneErr := ctx.Err(); nil != doneErr {
        return nil, doneErr
    }

    if 0 == len(normalizedKeys) {
        return result, nil
    }

    commandContext, cancel := instance.commandContext(ctx)
    defer cancel()

    client, clientErr := instance.clientWithin(runtimeInstance, commandContext, "Many")
    if nil != clientErr {
        return nil, clientErr
    }

    values, err := callbound.Within(commandContext, func() (map[string]rueidis.RedisMessage, error) {
        return rueidis.MGet(
            client,
            commandContext,
            normalizedKeys,
        )
    })
    if nil != err {
        return nil, instance.roundTripError(commandContext, "Many", err)
    }

    for fullKey, message := range values {
        if true == message.IsNil() {
            continue
        }

        originalKey := instance.stripPrefix(fullKey)

        payload, payloadErr := message.AsBytes()
        if nil != payloadErr {
            return nil, exception.NewError(
                "cache entry could not be read as a payload",
                exceptioncontract.Context{
                    "key": originalKey,
                },
                payloadErr,
            )
        }

        result[originalKey] = payload
    }

    return result, nil
}

func (instance *Backend) SetMultiple(runtimeInstance containercontract.Runtime, items map[string][]byte, ttl bound.Duration, _ cachecontract.SetOptions) error {
    if refusalErr := instance.refuseBeforeArguments(runtimeInstance, "cache.Backend.SetMultiple"); nil != refusalErr {
        return refusalErr
    }

    ctx := runtimeInstance.Context()

    /* the ttl is judged before the keys, as the in-memory backend judges it */
    expiry, ttlErr := cachecontract.ResolveTtl(ttl)
    if nil != ttlErr {
        return ttlErr
    }

    /* sorted for a deterministic refusal; a failing response is identified by position only */
    sortedKeys := make([]string, 0, len(items))
    for key := range items {
        sortedKeys = append(sortedKeys, key)
    }
    sort.Strings(sortedKeys)

    /* every key is judged before the store is asked for anything */
    normalizedKeys := make([]string, 0, len(items))
    for _, key := range sortedKeys {
        normalizedKey, normalizeErr := instance.normalizeKey(key)
        if nil != normalizeErr {
            return normalizeErr
        }

        normalizedKeys = append(normalizedKeys, normalizedKey)
    }

    if doneErr := ctx.Err(); nil != doneErr {
        return doneErr
    }

    if 0 == len(normalizedKeys) {
        return nil
    }

    commandContext, cancel := instance.commandContext(ctx)
    defer cancel()

    client, clientErr := instance.clientWithin(runtimeInstance, commandContext, "SetMultiple")
    if nil != clientErr {
        return clientErr
    }

    commandKeys := sortedKeys
    commandByKey := make(map[string]rueidis.Completed, len(normalizedKeys))
    for index, normalizedKey := range normalizedKeys {
        commandByKey[sortedKeys[index]] = setCommand(client, normalizedKey, items[sortedKeys[index]], expiry).Pin()
    }

    /* every failure is collected first, so the report is deterministic */
    setErrors, setMultipleErr := callbound.WithinKeys(commandContext, commandKeys, func(keys []string) map[string]error {
        commands := make(rueidis.Commands, 0, len(keys))
        for _, key := range keys {
            commands = append(commands, commandByKey[key])
        }

        responseErrors := make(map[string]error, len(keys))
        for index, response := range client.DoMulti(commandContext, commands...) {
            if err := response.Error(); nil != err {
                responseErrors[keys[index]] = err
            }
        }

        return responseErrors
    })
    if nil != setMultipleErr {
        setErrors = everyKeyFailed(commandKeys, setMultipleErr)
    }

    for key, setErr := range setErrors {
        setErrors[key] = instance.roundTripError(commandContext, "SetMultiple", setErr)
    }

    return instance.firstSetFailure(setErrors, len(commandKeys))
}

func (instance *Backend) firstSetFailure(setErrors map[string]error, requestedCount int) error {
    if 0 == len(setErrors) {
        return nil
    }

    failedKeys := make([]string, 0, len(setErrors))
    for key := range setErrors {
        failedKeys = append(failedKeys, key)
    }

    sort.Strings(failedKeys)

    return exception.NewError(
        "cache set failed",
        exceptioncontract.Context{
            "key":            failedKeys[0],
            "failedKeyCount": len(failedKeys),
            "requestedCount": requestedCount,
        },
        setErrors[failedKeys[0]],
    )
}

func (instance *Backend) DeleteMultiple(runtimeInstance containercontract.Runtime, keys []string) error {
    if refusalErr := instance.refuseBeforeArguments(runtimeInstance, "cache.Backend.DeleteMultiple"); nil != refusalErr {
        return refusalErr
    }

    ctx := runtimeInstance.Context()

    normalizedKeys := make([]string, 0, len(keys))
    for _, key := range keys {
        normalizedKey, normalizeErr := instance.normalizeKey(key)
        if nil != normalizeErr {
            return normalizeErr
        }

        normalizedKeys = append(normalizedKeys, normalizedKey)
    }

    if doneErr := ctx.Err(); nil != doneErr {
        return doneErr
    }

    if 0 == len(normalizedKeys) {
        return nil
    }

    commandContext, cancel := instance.commandContext(ctx)
    defer cancel()

    client, clientErr := instance.clientWithin(runtimeInstance, commandContext, "DeleteMultiple")
    if nil != clientErr {
        return clientErr
    }

    deleteErrors, deleteMultipleErr := callbound.WithinKeys(commandContext, normalizedKeys, func(keys []string) map[string]error {
        return rueidis.MDel(client, commandContext, keys)
    })
    if nil != deleteMultipleErr {
        deleteErrors = everyKeyFailed(normalizedKeys, deleteMultipleErr)
    }

    return instance.firstDeleteFailure(instance.namedDeleteErrors(commandContext, "DeleteMultiple", deleteErrors))
}

/* counterScript writes the count and its expiry atomically, answering text: Lua doubles round past 2^53. */
var counterScript = rueidis.NewLuaScript(`redis.call("incrby", KEYS[1], ARGV[1])
local ttl = tonumber(ARGV[2])
if ttl > 0 and (ARGV[3] == "1" or redis.call("pttl", KEYS[1]) < 0) then
    redis.call("pexpire", KEYS[1], ttl)
elseif ttl == 0 and ARGV[3] == "1" then
    redis.call("persist", KEYS[1])
end
return redis.call("get", KEYS[1])`)

func (instance *Backend) Increment(runtimeInstance containercontract.Runtime, key string, delta int64, options cachecontract.CounterOptions) (int64, error) {
    if refusalErr := instance.refuseBeforeArguments(runtimeInstance, "cache.Backend.Increment"); nil != refusalErr {
        return 0, refusalErr
    }

    normalizedKey, normalizeErr := instance.normalizeKey(key)
    if nil != normalizeErr {
        return 0, normalizeErr
    }

    return instance.addToCounter(runtimeInstance, "Increment", key, normalizedKey, delta, options)
}

func (instance *Backend) addToCounter(runtimeInstance containercontract.Runtime, operation string, key string, normalizedKey string, delta int64, options cachecontract.CounterOptions) (int64, error) {
    expiry, ttlErr := cachecontract.ResolveTtl(options.Ttl)
    if nil != ttlErr {
        return 0, ttlErr
    }

    ctx := runtimeInstance.Context()

    if doneErr := ctx.Err(); nil != doneErr {
        return 0, doneErr
    }

    refresh := "0"
    if true == options.RefreshTtl {
        refresh = "1"
    }

    commandContext, cancel := instance.commandContext(ctx)
    defer cancel()

    client, clientErr := instance.clientWithin(runtimeInstance, commandContext, operation)
    if nil != clientErr {
        return 0, clientErr
    }

    value, err := callbound.Within(commandContext, func() (int64, error) {
        return counterScript.Exec(
            commandContext,
            client,
            []string{normalizedKey},
            []string{strconv.FormatInt(delta, 10), strconv.FormatInt(expiry.Milliseconds(), 10), refresh},
        ).AsInt64()
    })
    if nil != err {
        /* named before counterError, whose message would bury the call timeout */
        namedErr := instance.roundTripError(commandContext, operation, err)
        if true == exception.ChainIs(namedErr, ErrCallTimeout) {
            return 0, namedErr
        }

        return 0, counterError(key, namedErr)
    }

    return value, nil
}

func (instance *Backend) Decrement(runtimeInstance containercontract.Runtime, key string, delta int64, options cachecontract.CounterOptions) (int64, error) {
    if refusalErr := instance.refuseBeforeArguments(runtimeInstance, "cache.Backend.Decrement"); nil != refusalErr {
        return 0, refusalErr
    }

    normalizedKey, normalizeErr := instance.normalizeKey(key)
    if nil != normalizeErr {
        return 0, normalizeErr
    }

    if math.MinInt64 == delta {
        return 0, exception.NewError(
            "delta overflows int64 when negated",
            exceptioncontract.Context{
                "key": key,
            },
            nil,
        )
    }

    return instance.addToCounter(runtimeInstance, "Decrement", key, normalizedKey, -delta, options)
}

/* MaxKeyLength bounds the key before the prefix. */
func (instance *Backend) MaxKeyLength() int {
    return instance.maxKeyLength
}

func (instance *Backend) Closed() bool {
    return instance.closed.Load()
}

/* CloseWithContext refuses every later operation; the shared client is not closed here. */
func (instance *Backend) CloseWithContext(closeContext context.Context) error {
    instance.closed.Store(true)

    return nil
}

func counterError(key string, causeErr error) error {
    return exception.NewError(
        counterErrorMessage(causeErr),
        exceptioncontract.Context{
            "key": key,
        },
        causeErr,
    )
}

/* counterRefusalMessages maps redis's wording onto the in-memory backend's messages, matched on a fragment. */
var counterRefusalMessages = []struct {
    fragment string
    message  string
}{
    {fragment: "increment or decrement would overflow", message: "cache increment overflow"},
    {fragment: "not an integer or out of range", message: "cache value is not a valid int64"},
}

func counterErrorMessage(causeErr error) string {
    if nil == causeErr {
        return counterStoreFailureMessage
    }

    causeText := strings.ToLower(causeErr.Error())
    for _, refusal := range counterRefusalMessages {
        if true == strings.Contains(causeText, refusal.fragment) {
            return refusal.message
        }
    }

    return counterStoreFailureMessage
}

const counterStoreFailureMessage = "cache counter operation failed"

func (instance *Backend) normalizeKey(key string) (string, error) {
    if "" == key {
        return "", exception.NewError(
            "cache key is empty",
            exceptioncontract.Context{
                "key": renderedCacheKey(key),
            },
            nil,
        )
    }

    if true == strings.Contains(key, " ") {
        return "", exception.NewError(
            "cache key contains spaces",
            exceptioncontract.Context{
                "key": renderedCacheKey(key),
            },
            nil,
        )
    }

    if true == strings.Contains(key, "\n") {
        return "", exception.NewError(
            "cache key contains newlines",
            exceptioncontract.Context{
                "key": renderedCacheKey(key),
            },
            nil,
        )
    }

    if instance.maxKeyLength < len(key) {
        return "", exception.NewError(
            "cache key is too long",
            exceptioncontract.Context{
                "key":          renderedCacheKey(key),
                "maxKeyLength": instance.maxKeyLength,
                "keyLength":    len(key),
            },
            nil,
        )
    }

    return instance.prefix + key, nil
}

func (instance *Backend) stripPrefix(fullKey string) string {
    return strings.TrimPrefix(fullKey, instance.prefix)
}

/* the caller scans every master on its own cursor: on a cluster one master holds only its slice of the keyspace, and a replica holds a copy of its master's */
func scanNodeKeys(roundTrip roundTripContext, node rueidis.Client, pattern string, scanCount int, visit func(key string) error) error {
    cursor := uint64(0)

    for {
        ctx, cancel, name := roundTrip()
        array, arrayErr := callbound.Within(ctx, func() ([]rueidis.RedisMessage, error) {
            return node.Do(
                ctx,
                node.B().Scan().Cursor(cursor).Match(pattern).Count(int64(scanCount)).Build(),
            ).ToArray()
        })
        arrayErr = name(arrayErr)
        cancel()

        if nil != arrayErr {
            return arrayErr
        }

        if 2 != len(array) {
            return exception.NewError(
                "unexpected scan response length",
                exceptioncontract.Context{
                    "length": len(array),
                },
                nil,
            )
        }

        cursorString, cursorErr := array[0].ToString()
        if nil != cursorErr {
            return cursorErr
        }

        parsedCursor, parseErr := strconv.ParseUint(cursorString, 10, 64)
        if nil != parseErr {
            return parseErr
        }
        cursor = parsedCursor

        keysArray, keysArrayErr := array[1].ToArray()
        if nil != keysArrayErr {
            return keysArrayErr
        }

        for _, keyMessage := range keysArray {
            keyString, keyErr := keyMessage.ToString()
            if nil != keyErr {
                return keyErr
            }
            if "" == keyString {
                continue
            }

            if visitErr := visit(keyString); nil != visitErr {
                return visitErr
            }
        }

        if 0 == cursor {
            break
        }
    }

    return nil
}

/* unlinkKeys sends one UNLINK per hash slot on a cluster, which refuses a command whose keys span slots */
func unlinkKeys(client rueidis.Client, ctx context.Context, keys []string) map[string]error {
    keyGroups := [][]string{keys}
    if rueidis.ClientModeCluster == client.Mode() {
        keyGroups = keysByHashSlot(client, keys)
    }

    commands := make(rueidis.Commands, 0, len(keyGroups))
    for _, keyGroup := range keyGroups {
        commands = append(commands, client.B().Unlink().Key(keyGroup...).Build())
    }

    unlinkErrors := make(map[string]error, len(keys))
    for index, response := range client.DoMulti(ctx, commands...) {
        for _, key := range keyGroups[index] {
            unlinkErrors[key] = response.Error()
        }
    }

    return unlinkErrors
}

func keysByHashSlot(client rueidis.Client, keys []string) [][]string {
    groupIndexBySlot := make(map[uint16]int)
    keyGroups := make([][]string, 0, 1)
    for _, key := range keys {
        probe := client.B().Unlink().Key(key).Build()
        slot := probe.Slot()

        groupIndex, known := groupIndexBySlot[slot]
        if false == known {
            groupIndex = len(keyGroups)
            groupIndexBySlot[slot] = groupIndex
            keyGroups = append(keyGroups, nil)
        }

        keyGroups[groupIndex] = append(keyGroups[groupIndex], key)
    }

    return keyGroups
}

/* batchDeleter unlinks keys DeleteBatch at a time as they are added, counting what it deleted so a failure after a batch names the extent */
type batchDeleter struct {
    backend   *Backend
    client    rueidis.Client
    roundTrip roundTripContext
    pending   []string
    deleted   int
    failed    bool
}

func (instance *Backend) newBatchDeleter(client rueidis.Client, roundTrip roundTripContext) *batchDeleter {
    return &batchDeleter{backend: instance, client: client, roundTrip: roundTrip, pending: make([]string, 0, instance.deleteBatch)}
}

func (instance *batchDeleter) add(key string) error {
    instance.pending = append(instance.pending, key)
    if len(instance.pending) < instance.backend.deleteBatch {
        return nil
    }

    return instance.flush()
}

func (instance *batchDeleter) flush() error {
    if 0 == len(instance.pending) {
        return nil
    }

    ctx, cancel, name := instance.roundTrip()
    pending := instance.pending
    unlinkErrors, unlinkErr := callbound.WithinKeys(ctx, pending, func(keys []string) map[string]error {
        return unlinkKeys(instance.client, ctx, keys)
    })
    if nil != unlinkErr {
        unlinkErrors = everyKeyFailed(pending, unlinkErr)
    }

    batchErr := instance.backend.firstDeleteFailure(namedEachError(name, unlinkErrors))
    cancel()

    if nil != batchErr {
        instance.failed = true

        return instance.failure(batchErr)
    }

    instance.deleted += len(instance.pending)
    instance.pending = instance.pending[:0]

    return nil
}

/* failure answers a failure as it is before any batch was deleted, and otherwise with the count already gone */
func (instance *batchDeleter) failure(cause error) error {
    if 0 == instance.deleted {
        return cause
    }

    return exception.NewError(
        "cache clear failed part-way through its batches",
        exceptioncontract.Context{
            "deletedBeforeFailure": instance.deleted,
        },
        cause,
    )
}

func (instance *Backend) namedDeleteErrors(commandContext context.Context, operation string, deleteErrors map[string]error) map[string]error {
    return namedEachError(func(roundTripErr error) error {
        return instance.roundTripError(commandContext, operation, roundTripErr)
    }, deleteErrors)
}

func namedEachError(name func(error) error, deleteErrors map[string]error) map[string]error {
    for key, deleteErr := range deleteErrors {
        if nil != deleteErr {
            deleteErrors[key] = name(deleteErr)
        }
    }

    return deleteErrors
}

func (instance *Backend) firstDeleteFailure(deleteErrors map[string]error) error {
    failedKeys := make([]string, 0, len(deleteErrors))
    for key, deleteErr := range deleteErrors {
        if nil != deleteErr {
            failedKeys = append(failedKeys, key)
        }
    }

    if 0 == len(failedKeys) {
        return nil
    }

    sort.Strings(failedKeys)

    return exception.NewError(
        "cache delete failed",
        exceptioncontract.Context{
            "key":            instance.stripPrefix(failedKeys[0]),
            "failedKeyCount": len(failedKeys),
            "requestedCount": len(deleteErrors),
        },
        deleteErrors[failedKeys[0]],
    )
}

var _ cachecontract.Backend = (*Backend)(nil)

func renderedCacheKey(key string) string {
    const renderedCacheKeyLimit = 128

    if renderedCacheKeyLimit >= len(key) {
        return key
    }

    cut := renderedCacheKeyLimit
    for 0 < cut && false == utf8.RuneStart(key[cut]) {
        cut = cut - 1
    }

    return key[:cut] + "...(truncated)"
}

/* everyKeyFailed answers a batch the caller stopped waiting for as failed for each of its keys */
func everyKeyFailed(keys []string, cause error) map[string]error {
    keyErrors := make(map[string]error, len(keys))
    for _, key := range keys {
        keyErrors[key] = cause
    }

    return keyErrors
}
