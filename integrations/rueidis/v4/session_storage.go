package rueidis

import (
    "context"
    "crypto/sha256"
    "encoding/hex"
    "errors"
    "slices"
    "strconv"
    "strings"
    "sync/atomic"
    "time"

    "github.com/redis/rueidis"

    applicationcontract "github.com/precision-soft/melody/v4/application/contract"
    "github.com/precision-soft/melody/v4/bound"
    "github.com/precision-soft/melody/v4/config"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    melodyruntime "github.com/precision-soft/melody/v4/container/runtime"
    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
    "github.com/precision-soft/melody/v4/logging"
    loggingcontract "github.com/precision-soft/melody/v4/logging/contract"
    melodyserializer "github.com/precision-soft/melody/v4/serializer"
    serializercontract "github.com/precision-soft/melody/v4/serializer/contract"
    "github.com/precision-soft/melody/v4/session"
    sessioncontract "github.com/precision-soft/melody/v4/session/contract"
)

const (
    sessionStoragePrefixSuffix = "session"

    sessionStorageAccountSegment   = "account:"
    sessionStorageTombstoneSegment = "tombstone:"

    sessionStorageFieldValues = "values"

    sessionStorageCauseDeleted = "deleted"
    sessionStorageCauseRotated = "rotated"

    defaultSessionStorageCallTimeout   = time.Second
    defaultSessionStorageMaxValueBytes = 1 << 20
)

/* every member is named by its id's digest and counts only while its entry is held under the index's account, so a member a lapse left behind is dropped where it is met; the index lives as long as its longest-lived member */
const sessionIndexFunctions = `
local function recomputeIndexExpiry(indexKey, account, sessionPrefix)
    local longest = 0
    for _, member in ipairs(redis.call("zrange", indexKey, 0, -1)) do
        local remaining = redis.call("pttl", sessionPrefix .. member)
        if redis.call("hget", sessionPrefix .. member, "account") ~= account then
            redis.call("zrem", indexKey, member)
        elseif remaining == -1 then
            longest = -1
        elseif longest ~= -1 and remaining > longest then
            longest = remaining
        end
    end
    if longest == -1 then
        redis.call("persist", indexKey)
    elseif longest > 0 then
        redis.call("pexpire", indexKey, longest)
    else
        redis.call("del", indexKey)
    end
end

local function followIndexExpiry(indexKey, account, sessionPrefix, previous, remaining)
    local current = redis.call("pttl", indexKey)
    if current == -2 then
        return
    end
    if remaining == -1 then
        redis.call("persist", indexKey)
        return
    end
    if current ~= -1 and remaining >= current then
        redis.call("pexpire", indexKey, remaining)
        return
    end
    if previous == -1 or (current ~= -1 and previous >= current) then
        recomputeIndexExpiry(indexKey, account, sessionPrefix)
    end
end

local function leaveIndex(indexKey, account, member, sessionPrefix, previous)
    redis.call("zrem", indexKey, member)
    if redis.call("zcard", indexKey) == 0 then
        redis.call("del", indexKey)
        return
    end
    followIndexExpiry(indexKey, account, sessionPrefix, previous, -2)
end

local function enterIndex(indexKey, account, member, sessionPrefix)
    if redis.call("zscore", indexKey, member) then
        return
    end
    local existed = redis.call("exists", indexKey)
    local now = redis.call("time")
    local score = tonumber(now[1]) * 1000000 + tonumber(now[2])
    local newest = redis.call("zrange", indexKey, -1, -1, "WITHSCORES")
    if newest[2] and tonumber(newest[2]) >= score then
        score = tonumber(newest[2]) + 1
    end
    redis.call("zadd", indexKey, score, member)
    local remaining = redis.call("pttl", sessionPrefix .. member)
    if existed == 0 then
        if remaining > 0 then
            redis.call("pexpire", indexKey, remaining)
        end
        return
    end
    followIndexExpiry(indexKey, account, sessionPrefix, -2, remaining)
end
`

var sessionSaveScript = rueidis.NewLuaScript(sessionIndexFunctions + `
local cause = redis.call("get", KEYS[2])
if cause then
    return cause
end
local previous = redis.call("pttl", KEYS[1])
redis.call("hset", KEYS[1], "values", ARGV[1])
if ARGV[2] == "0" then
    redis.call("persist", KEYS[1])
else
    redis.call("pexpire", KEYS[1], ARGV[2])
end
local account = redis.call("hget", KEYS[1], "account")
if account then
    followIndexExpiry(ARGV[5] .. account, account, ARGV[6], previous, redis.call("pttl", KEYS[1]))
elseif ARGV[4] ~= "" then
    redis.call("hset", KEYS[1], "account", ARGV[4])
    redis.call("zrem", ARGV[5] .. ARGV[4], ARGV[3])
    enterIndex(ARGV[5] .. ARGV[4], ARGV[4], ARGV[3], ARGV[6])
end
return ""
`)

var sessionDeleteScript = rueidis.NewLuaScript(sessionIndexFunctions + `
if ARGV[6] and redis.call("hget", KEYS[1], "values") ~= ARGV[6] then
    return 0
end
local previous = redis.call("pttl", KEYS[1])
local account = redis.call("hget", KEYS[1], "account")
redis.call("del", KEYS[1])
if account then
    leaveIndex(ARGV[2] .. account, account, ARGV[1], ARGV[5], previous)
end
if ARGV[4] ~= "0" then
    local cause = ARGV[3]
    if redis.call("get", KEYS[2]) == "rotated" then
        cause = "rotated"
    end
    redis.call("set", KEYS[2], cause, "PX", ARGV[4])
end
return 1
`)

var sessionTouchScript = rueidis.NewLuaScript(sessionIndexFunctions + `
local remaining = redis.call("pttl", KEYS[1])
if remaining < 0 then
    return 0
end
if remaining >= tonumber(ARGV[1]) - tonumber(ARGV[2]) then
    return 0
end
redis.call("pexpire", KEYS[1], ARGV[1])
local account = redis.call("hget", KEYS[1], "account")
if account then
    followIndexExpiry(ARGV[3] .. account, account, ARGV[4], remaining, tonumber(ARGV[1]))
end
return 1
`)

var sessionShortenScript = rueidis.NewLuaScript(sessionIndexFunctions + `
local remaining = redis.call("pttl", KEYS[1])
if remaining == -2 then
    return 0
end
if remaining ~= -1 and remaining <= tonumber(ARGV[1]) then
    return 0
end
redis.call("pexpire", KEYS[1], ARGV[1])
local account = redis.call("hget", KEYS[1], "account")
if account then
    followIndexExpiry(ARGV[2] .. account, account, ARGV[3], remaining, tonumber(ARGV[1]))
end
return 1
`)

/* an unlimited cap walks no index; under a cap, an evicted entry is fenced here, since the store holds no id the manager could fence */
var sessionAdmitScript = rueidis.NewLuaScript(sessionIndexFunctions + `
if redis.call("exists", KEYS[1]) == 0 then
    return {0, 0}
end
local remaining = redis.call("pttl", KEYS[1])
local previous = redis.call("hget", KEYS[1], "account")
if previous and previous ~= ARGV[2] then
    leaveIndex(ARGV[6] .. previous, previous, ARGV[1], ARGV[5], remaining)
end
if previous ~= ARGV[2] then
    redis.call("zrem", KEYS[2], ARGV[1])
end
redis.call("hset", KEYS[1], "account", ARGV[2])
enterIndex(KEYS[2], ARGV[2], ARGV[1], ARGV[5])
local limit = tonumber(ARGV[3])
if limit == 0 then
    return {1, 0}
end
local live = {}
for _, member in ipairs(redis.call("zrange", KEYS[2], 0, -1)) do
    if redis.call("hget", ARGV[5] .. member, "account") ~= ARGV[2] then
        redis.call("zrem", KEYS[2], member)
    else
        table.insert(live, member)
    end
end
local evicted = 0
local kept = {}
local excess = #live - limit
for _, member in ipairs(live) do
    if excess > 0 and member ~= ARGV[1] then
        redis.call("del", ARGV[5] .. member)
        redis.call("zrem", KEYS[2], member)
        if ARGV[4] ~= "0" then
            redis.call("set", ARGV[7] .. member, "deleted", "PX", ARGV[4])
        end
        evicted = evicted + 1
        excess = excess - 1
    else
        table.insert(kept, member)
    end
end
local longest = 0
for _, member in ipairs(kept) do
    local memberRemaining = redis.call("pttl", ARGV[5] .. member)
    if memberRemaining == -1 then
        longest = -1
        break
    end
    if memberRemaining > longest then
        longest = memberRemaining
    end
end
if longest == -1 then
    redis.call("persist", KEYS[2])
elseif longest > 0 then
    redis.call("pexpire", KEYS[2], longest)
end
return {1, evicted}
`)

/* SessionUnboundedTtlBootWarningName is the code of the warning the module's session storage writes when the session ttl is unlimited, the code a process lists in MELODY_BOOT_WARNINGS_IGNORED to leave it out */
const SessionUnboundedTtlBootWarningName = "rueidis.sessionUnboundedTtl"

const sessionUnboundedTtlWarningMessage = "the redis session storage is paired with an unbounded session ttl, so every request that arrives without a session cookie and reads the session can leave an entry no expiry removes and the store grows until an operator clears it; set the session ttl to the lifetime this deployment wants"

/* UndecodableSessionRemovedMessage is the warning a load writes when it removes a stored value that does not decode. */
const UndecodableSessionRemovedMessage = "a stored session that does not decode was removed"

/* SessionStorageConfig declares the storage's tunables, read once at NewSessionStorage. */
type SessionStorageConfig struct {
    /* KeyPrefix is used verbatim; empty is {<namespace>:session}: under the connection's namespace, its hash tag keeping every key of the storage in one cluster slot. On a cluster client a prefix without a hash tag is refused at the first call. */
    KeyPrefix string

    /* MaxValueBytes bounds one session's encoded values: 1 MiB by default, at least 1 KiB, unlimited admitted. */
    MaxValueBytes bound.Count

    /* CallTimeout bounds the wait for a lazy dial and the round trip together: 1s by default, at least 1ms, unlimited refused. */
    CallTimeout bound.Duration

    /* Logger receives the format version refusal warning and the removal of a stored value that does not decode; nil journals nothing, a typed nil is refused. */
    Logger loggingcontract.Logger

    /* SupportedFormatVersions is the application's Kernel().SupportedFormatVersions(); nil is the current version and FormatVersion3. */
    SupportedFormatVersions []serializercontract.FormatVersion
}

var sessionStorageMaxValueBytesRule = bound.Rule[int]{
    Name:              "SessionStorageConfig.MaxValueBytes",
    Default:           defaultSessionStorageMaxValueBytes,
    Minimum:           1024,
    UnlimitedAdmitted: true,
}

var sessionStorageCallTimeoutRule = callTimeoutRule("SessionStorageConfig.CallTimeout", defaultSessionStorageCallTimeout)

/* a fence that never lapses would keep one key for every session ever ended */
var sessionStorageRetentionRule = bound.Rule[time.Duration]{
    Name:    "retention",
    Minimum: bound.TimeoutMinimum,
}

type resolvedSessionStorage struct {
    keyPrefix               string
    maxValueBytes           int
    callTimeout             time.Duration
    logger                  loggingcontract.Logger
    supportedFormatVersions []serializercontract.FormatVersion
}

func resolveSessionStorageConfig(config SessionStorageConfig) (resolvedSessionStorage, error) {
    maxValueBytes, maxValueBytesErr := bound.Resolve(config.MaxValueBytes, sessionStorageMaxValueBytesRule)
    if nil != maxValueBytesErr {
        return resolvedSessionStorage{}, maxValueBytesErr
    }

    callTimeout, callTimeoutErr := bound.Resolve(config.CallTimeout, sessionStorageCallTimeoutRule)
    if nil != callTimeoutErr {
        return resolvedSessionStorage{}, callTimeoutErr
    }

    if nil != config.Logger {
        if _, loggerErr := logging.ResolveOptionalLogger(config.Logger, "rueidis session storage", "SessionStorageConfig.Logger"); nil != loggerErr {
            return resolvedSessionStorage{}, loggerErr
        }
    }

    supportedFormatVersions, supportedErr := melodyserializer.ResolveSupportedFormatVersions(config.SupportedFormatVersions, "SessionStorageConfig.SupportedFormatVersions")
    if nil != supportedErr {
        return resolvedSessionStorage{}, supportedErr
    }

    resolvedMaxValueBytes := 0
    if false == maxValueBytes.Unlimited {
        resolvedMaxValueBytes = maxValueBytes.Value
    }

    return resolvedSessionStorage{
        keyPrefix:               config.KeyPrefix,
        maxValueBytes:           resolvedMaxValueBytes,
        callTimeout:             callTimeout.Value,
        logger:                  config.Logger,
        supportedFormatVersions: supportedFormatVersions,
    }, nil
}

/* NewSessionStorage borrows the connection: CloseWithContext never closes it. */
func NewSessionStorage(connection *Connection, config SessionStorageConfig) *SessionStorage {
    refuseNilConnection(connection)

    resolved, resolveErr := resolveSessionStorageConfig(config)
    if nil != resolveErr {
        exception.Panic(exception.FromError(resolveErr))
    }

    return newSessionStorageFromResolved(connection, resolved)
}

func newSessionStorageFromResolved(connection *Connection, resolved resolvedSessionStorage) *SessionStorage {
    keyPrefix := resolved.keyPrefix
    if "" == keyPrefix {
        keyPrefix = "{" + connection.namespacedName(sessionStoragePrefixSuffix) + "}:"
    }

    return &SessionStorage{
        connection:              connection,
        keyPrefix:               keyPrefix,
        maxValueBytes:           resolved.maxValueBytes,
        callTimeout:             resolved.callTimeout,
        logger:                  resolved.logger,
        supportedFormatVersions: resolved.supportedFormatVersions,
    }
}

/* SessionStorage is shared by every instance of the namespace: an ended id's tombstone refuses its write-back on every instance. */
type SessionStorage struct {
    connection              *Connection
    keyPrefix               string
    maxValueBytes           int
    callTimeout             time.Duration
    logger                  loggingcontract.Logger
    supportedFormatVersions []serializercontract.FormatVersion
    closed                  atomic.Bool
}

func (instance *SessionStorage) Load(runtimeInstance containercontract.Runtime, sessionId string) (map[string]any, bool, error) {
    if nilErr := containercontract.RefuseNilRuntime(runtimeInstance, "rueidis.SessionStorage.Load"); nil != nilErr {
        return nil, false, nilErr
    }

    if closedErr := instance.refuseClosed(); nil != closedErr {
        return nil, false, closedErr
    }

    if "" == sessionId {
        return nil, false, exception.NewError("session id is required in load session", nil, nil)
    }

    if doneErr := runtimeInstance.Context().Err(); nil != doneErr {
        return nil, false, doneErr
    }

    callContext, client, cancel, clientErr := instance.clientWithin(runtimeInstance, "load")
    if nil != clientErr {
        return nil, false, clientErr
    }
    defer cancel()

    encoded, getErr := client.Do(callContext, client.B().Hget().Key(instance.sessionKey(sessionId)).Field(sessionStorageFieldValues).Build()).AsBytes()
    if nil != getErr {
        if true == rueidis.IsRedisNil(getErr) {
            return nil, false, nil
        }

        return nil, false, instance.failure("load", runtimeInstance.Context(), callContext, getErr)
    }

    values, decodeErr := session.DecodeValues(encoded, instance.supportedFormatVersions, instance.logger)
    if nil != decodeErr {
        /* a later build sharing the store reads it, so it is kept */
        if true == exception.ChainIs(decodeErr, session.ErrValuesOfALaterFormatVersion) {
            return nil, false, nil
        }

        return nil, false, instance.removeUndecodable(runtimeInstance, callContext, client, sessionId, encoded, decodeErr)
    }

    return values, true, nil
}

/* an entry no build can read is removed, so its cookie meets a fresh session rather than a failure for the entry's whole life; a value saved since the read is kept */
func (instance *SessionStorage) removeUndecodable(runtimeInstance containercontract.Runtime, callContext context.Context, client rueidis.Client, sessionId string, encoded []byte, decodeErr error) error {
    removed, removeErr := sessionDeleteScript.Exec(
        callContext,
        client,
        []string{instance.sessionKey(sessionId), instance.tombstoneKey(sessionId)},
        []string{sessionKeyDigest(sessionId), instance.accountKeyPrefix(), sessionStorageCauseDeleted, "0", instance.keyPrefix, string(encoded)},
    ).AsInt64()
    if nil != removeErr {
        return instance.failure("load", runtimeInstance.Context(), callContext, removeErr)
    }

    if 1 == removed && nil != instance.logger {
        logContext := exception.LogContext(decodeErr, exception.LogContextOptions{})
        logContext["sessionKey"] = instance.sessionKey(sessionId)

        instance.logger.Warning(UndecodableSessionRemovedMessage, logContext)
    }

    return nil
}

/* Save refuses a fenced id with session.ErrSessionDeleted in the chain, and session.ErrSessionRotated after a rotation. */
func (instance *SessionStorage) Save(runtimeInstance containercontract.Runtime, sessionId string, data map[string]any, ttl bound.Duration) error {
    if nilErr := containercontract.RefuseNilRuntime(runtimeInstance, "rueidis.SessionStorage.Save"); nil != nilErr {
        return nilErr
    }

    if closedErr := instance.refuseClosed(); nil != closedErr {
        return closedErr
    }

    if "" == sessionId {
        return exception.NewError("session id is required in save session", nil, nil)
    }

    expiry, ttlErr := sessioncontract.ResolveTtl(ttl)
    if nil != ttlErr {
        return ttlErr
    }

    if doneErr := runtimeInstance.Context().Err(); nil != doneErr {
        return doneErr
    }

    encoded, encodeErr := session.EncodeValues(data)
    if nil != encodeErr {
        return encodeErr
    }

    if 0 != instance.maxValueBytes && len(encoded) > instance.maxValueBytes {
        return exception.NewError(
            "the session value is past its size bound",
            exceptioncontract.Context{
                "field":    sessionStorageMaxValueBytesRule.Name,
                "bytes":    len(encoded),
                "maxBytes": instance.maxValueBytes,
            },
            nil,
        )
    }

    keys := []string{instance.sessionKey(sessionId), instance.tombstoneKey(sessionId)}
    accountDigest := ""
    if account := session.SavedAccount(data); "" != account {
        accountDigest = sessionKeyDigest(account)
        keys = append(keys, instance.accountKeyPrefix()+accountDigest)
    }

    callContext, client, cancel, clientErr := instance.clientWithin(runtimeInstance, "save")
    if nil != clientErr {
        return clientErr
    }
    defer cancel()

    cause, saveErr := sessionSaveScript.Exec(
        callContext,
        client,
        keys,
        []string{string(encoded), sessionScriptMilliseconds(expiry), sessionKeyDigest(sessionId), accountDigest, instance.accountKeyPrefix(), instance.keyPrefix},
    ).ToString()
    if nil != saveErr {
        return instance.failure("save", runtimeInstance.Context(), callContext, saveErr)
    }

    switch cause {
    case "":
        return nil
    case sessionStorageCauseRotated:
        return exception.NewError("session was rotated away and cannot be saved again", nil, errors.Join(session.ErrSessionDeleted, session.ErrSessionRotated))
    default:
        return exception.NewError("session was deleted and cannot be saved again", nil, session.ErrSessionDeleted)
    }
}

/* Delete fences the id for options.Retention: unlimited is refused, absent writes no fence; a deletion of an id a rotation fenced keeps the rotation as the cause. */
func (instance *SessionStorage) Delete(runtimeInstance containercontract.Runtime, sessionId string, options sessioncontract.DeleteOptions) error {
    if nilErr := containercontract.RefuseNilRuntime(runtimeInstance, "rueidis.SessionStorage.Delete"); nil != nilErr {
        return nilErr
    }

    if closedErr := instance.refuseClosed(); nil != closedErr {
        return closedErr
    }

    if "" == sessionId {
        return exception.NewError("session id is required in delete session", nil, nil)
    }

    retention, retentionErr := resolveSessionRetention(options.Retention)
    if nil != retentionErr {
        return retentionErr
    }

    if doneErr := runtimeInstance.Context().Err(); nil != doneErr {
        return doneErr
    }

    cause := sessionStorageCauseDeleted
    if true == options.Rotated {
        cause = sessionStorageCauseRotated
    }

    callContext, client, cancel, clientErr := instance.clientWithin(runtimeInstance, "delete")
    if nil != clientErr {
        return clientErr
    }
    defer cancel()

    deleteErr := sessionDeleteScript.Exec(
        callContext,
        client,
        []string{instance.sessionKey(sessionId), instance.tombstoneKey(sessionId)},
        []string{sessionKeyDigest(sessionId), instance.accountKeyPrefix(), cause, retention, instance.keyPrefix},
    ).Error()
    if nil != deleteErr {
        return instance.failure("delete", runtimeInstance.Context(), callContext, deleteErr)
    }

    return nil
}

/* Touch moves the store's own expiry; an entry saved with no expiry is never given one here. */
func (instance *SessionStorage) Touch(runtimeInstance containercontract.Runtime, sessionId string, ttl bound.Duration, interval time.Duration) (bool, error) {
    if nilErr := containercontract.RefuseNilRuntime(runtimeInstance, "rueidis.SessionStorage.Touch"); nil != nilErr {
        return false, nilErr
    }

    if closedErr := instance.refuseClosed(); nil != closedErr {
        return false, closedErr
    }

    if "" == sessionId {
        return false, exception.NewError("session id is required in touch session", nil, nil)
    }

    expiry, ttlErr := sessioncontract.ResolveTtl(ttl)
    if nil != ttlErr {
        return false, ttlErr
    }

    if intervalErr := sessioncontract.ResolveTouchInterval(interval); nil != intervalErr {
        return false, intervalErr
    }

    if doneErr := runtimeInstance.Context().Err(); nil != doneErr {
        return false, doneErr
    }

    if 0 == expiry {
        return false, nil
    }

    callContext, client, cancel, clientErr := instance.clientWithin(runtimeInstance, "touch")
    if nil != clientErr {
        return false, clientErr
    }
    defer cancel()

    written, touchErr := sessionTouchScript.Exec(
        callContext,
        client,
        []string{instance.sessionKey(sessionId)},
        []string{sessionScriptMilliseconds(expiry), strconv.FormatInt(interval.Milliseconds(), 10), instance.accountKeyPrefix(), instance.keyPrefix},
    ).AsInt64()
    if nil != touchErr {
        return false, instance.failure("touch", runtimeInstance.Context(), callContext, touchErr)
    }

    return 1 == written, nil
}

/* Shorten moves the store's own expiry in one script, so an entry deleted or rotated meanwhile is never recreated. */
func (instance *SessionStorage) Shorten(runtimeInstance containercontract.Runtime, sessionId string, ttl bound.Duration) (bool, error) {
    if nilErr := containercontract.RefuseNilRuntime(runtimeInstance, "rueidis.SessionStorage.Shorten"); nil != nilErr {
        return false, nilErr
    }

    if closedErr := instance.refuseClosed(); nil != closedErr {
        return false, closedErr
    }

    if "" == sessionId {
        return false, exception.NewError("session id is required in shorten session", nil, nil)
    }

    expiry, ttlErr := sessioncontract.ResolveTtl(ttl)
    if nil != ttlErr {
        return false, ttlErr
    }

    if doneErr := runtimeInstance.Context().Err(); nil != doneErr {
        return false, doneErr
    }

    if 0 == expiry {
        return false, nil
    }

    callContext, client, cancel, clientErr := instance.clientWithin(runtimeInstance, "shorten")
    if nil != clientErr {
        return false, clientErr
    }
    defer cancel()

    written, shortenErr := sessionShortenScript.Exec(
        callContext,
        client,
        []string{instance.sessionKey(sessionId)},
        []string{sessionScriptMilliseconds(expiry), instance.accountKeyPrefix(), instance.keyPrefix},
    ).AsInt64()
    if nil != shortenErr {
        return false, instance.failure("shorten", runtimeInstance.Context(), callContext, shortenErr)
    }

    return 1 == written, nil
}

/* Admit runs as one script, so two sign-ins of one account on two instances are counted one after the other; it answers the count it removed and no id, since the store keeps none, and fences each removal for options.Retention itself. */
func (instance *SessionStorage) Admit(runtimeInstance containercontract.Runtime, sessionId string, account string, options sessioncontract.AdmitOptions) (sessioncontract.AdmitResult, error) {
    if nilErr := containercontract.RefuseNilRuntime(runtimeInstance, "rueidis.SessionStorage.Admit"); nil != nilErr {
        return sessioncontract.AdmitResult{}, nilErr
    }

    if closedErr := instance.refuseClosed(); nil != closedErr {
        return sessioncontract.AdmitResult{}, closedErr
    }

    if "" == sessionId {
        return sessioncontract.AdmitResult{}, exception.NewError("session id is required in admit session", nil, nil)
    }

    if "" == account {
        return sessioncontract.AdmitResult{}, exception.NewError("the account is required in admit session", exceptioncontract.Context{"argument": "account"}, nil)
    }

    limit, limitErr := sessioncontract.ResolveAdmissionLimit(options.Limit)
    if nil != limitErr {
        return sessioncontract.AdmitResult{}, limitErr
    }

    retention, retentionErr := resolveSessionRetention(options.Retention)
    if nil != retentionErr {
        return sessioncontract.AdmitResult{}, retentionErr
    }

    if doneErr := runtimeInstance.Context().Err(); nil != doneErr {
        return sessioncontract.AdmitResult{}, doneErr
    }

    callContext, client, cancel, clientErr := instance.clientWithin(runtimeInstance, "admit")
    if nil != clientErr {
        return sessioncontract.AdmitResult{}, clientErr
    }
    defer cancel()

    answer, admitErr := sessionAdmitScript.Exec(
        callContext,
        client,
        []string{instance.sessionKey(sessionId), instance.accountKeyPrefix() + sessionKeyDigest(account)},
        []string{
            sessionKeyDigest(sessionId),
            sessionKeyDigest(account),
            strconv.Itoa(limit),
            retention,
            instance.keyPrefix,
            instance.accountKeyPrefix(),
            instance.tombstoneKeyPrefix(),
        },
    ).ToArray()
    if nil != admitErr {
        return sessioncontract.AdmitResult{}, instance.failure("admit", runtimeInstance.Context(), callContext, admitErr)
    }

    if 2 != len(answer) {
        return sessioncontract.AdmitResult{}, instance.failure("admit", runtimeInstance.Context(), callContext, errors.New("the admission script answered an unexpected reply"))
    }

    admitted, admittedErr := answer[0].AsInt64()
    if nil != admittedErr {
        return sessioncontract.AdmitResult{}, instance.failure("admit", runtimeInstance.Context(), callContext, admittedErr)
    }

    if 0 == admitted {
        return sessioncontract.AdmitResult{}, exception.NewError("the session admitted is not stored", nil, nil)
    }

    evicted, evictedErr := answer[1].AsInt64()
    if nil != evictedErr {
        return sessioncontract.AdmitResult{}, instance.failure("admit", runtimeInstance.Context(), callContext, evictedErr)
    }

    return sessioncontract.AdmitResult{EvictedCount: int(evicted)}, nil
}

/* CloseWithContext refuses every later call; the connection is the container's and stays open. */
func (instance *SessionStorage) CloseWithContext(closeContext context.Context) error {
    instance.closed.Store(true)

    return nil
}

func (instance *SessionStorage) refuseClosed() error {
    if true == instance.closed.Load() {
        return exception.NewError("session storage is closed", nil, nil)
    }

    return nil
}

/* the wait for a lazy dial and the round trip share one CallTimeout */
func (instance *SessionStorage) clientWithin(runtimeInstance containercontract.Runtime, door string) (context.Context, rueidis.Client, context.CancelFunc, error) {
    parentContext := runtimeInstance.Context()
    callContext, cancel := context.WithTimeout(parentContext, instance.callTimeout)

    client, clientErr := instance.connection.ClientWithRuntime(melodyruntime.WithContext(runtimeInstance, callContext))
    if nil != clientErr {
        failure := instance.failure(door, parentContext, callContext, clientErr)
        cancel()

        return nil, nil, nil, failure
    }

    /* the scripts reach keys only the store can name, so on a cluster every key must share the declared keys' slot */
    if rueidis.ClientModeCluster == client.Mode() && false == hasHashTag(instance.keyPrefix) {
        cancel()

        return nil, nil, nil, exception.NewError(
            "the session storage's key prefix carries no hash tag on a cluster client",
            exceptioncontract.Context{"field": "SessionStorageConfig.KeyPrefix", "door": door},
            nil,
        )
    }

    return callContext, client, cancel, nil
}

func (instance *SessionStorage) failure(door string, parentContext context.Context, callContext context.Context, cause error) error {
    errorContext := exceptioncontract.Context{"door": door}

    if nil == parentContext.Err() && true == deadlinePassed(callContext) && true == exception.ChainIs(cause, context.DeadlineExceeded) {
        errorContext["bound"] = sessionStorageCallTimeoutRule.Name
    }

    if false == storeCouldNotAnswer(parentContext, instance.connection, cause) {
        return exception.NewError("redis session storage "+door+" failed", errorContext, cause)
    }

    return exception.NewError("redis session storage "+door+" failed", errorContext, exception.MarkInfrastructureFailure(cause))
}

func (instance *SessionStorage) sessionKey(sessionId string) string {
    return instance.keyPrefix + sessionKeyDigest(sessionId)
}

func (instance *SessionStorage) tombstoneKey(sessionId string) string {
    return instance.tombstoneKeyPrefix() + sessionKeyDigest(sessionId)
}

func (instance *SessionStorage) accountKeyPrefix() string {
    return instance.keyPrefix + sessionStorageAccountSegment
}

func (instance *SessionStorage) tombstoneKeyPrefix() string {
    return instance.keyPrefix + sessionStorageTombstoneSegment
}

/* the store sees a bearer id and an account only as their digests, in a key, a field and a script argument alike */
func sessionKeyDigest(value string) string {
    sum := sha256.Sum256([]byte(value))

    return hex.EncodeToString(sum[:])
}

/* a positive ttl under one millisecond must not become 0, which the scripts read as no expiry */
func sessionScriptMilliseconds(expiry time.Duration) string {
    if 0 == expiry {
        return "0"
    }

    return strconv.FormatInt(max(expiry.Milliseconds(), 1), 10)
}

func warnOfUnboundedSessionTtl(resolver containercontract.Resolver, logger loggingcontract.Logger) {
    if nil == logger {
        return
    }

    configuration, configurationErr := config.ConfigFromResolver(resolver.Runtime().Context(), resolver)
    if nil != configurationErr || nil == configuration {
        return
    }

    if false == configuration.Http().SessionTtl().Unlimited || true == slices.Contains(configuration.Kernel().BootWarningsIgnored(), SessionUnboundedTtlBootWarningName) {
        return
    }

    logger.Warning(sessionUnboundedTtlWarningMessage, loggingcontract.Context{applicationcontract.BootWarningContextKey: SessionUnboundedTtlBootWarningName, "configurationKey": config.HttpSessionTtlKey})
}

/* hasHashTag follows the cluster's rule: the first "{" followed, later, by a "}" with at least one byte between them */
func hasHashTag(keyPrefix string) bool {
    opening := strings.IndexByte(keyPrefix, '{')
    if -1 == opening {
        return false
    }

    closing := strings.IndexByte(keyPrefix[opening+1:], '}')

    return 0 < closing
}

func resolveSessionRetention(retention bound.Duration) (string, error) {
    if true == retention.IsAbsent() {
        return "0", nil
    }

    resolved, resolveErr := bound.Resolve(retention, sessionStorageRetentionRule)
    if nil != resolveErr {
        return "", resolveErr
    }

    return sessionScriptMilliseconds(resolved.Value), nil
}

var _ sessioncontract.Storage = (*SessionStorage)(nil)
