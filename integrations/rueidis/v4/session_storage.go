package rueidis

import (
    "context"
    "crypto/sha256"
    "encoding/hex"
    "errors"
    "math/rand/v2"
    "slices"
    "strconv"
    "strings"
    "sync/atomic"
    "time"

    "github.com/redis/rueidis"

    applicationcontract "github.com/precision-soft/melody/v4/application/contract"
    "github.com/precision-soft/melody/integrations/rueidis/v4/internal/callbound"
    "github.com/precision-soft/melody/integrations/rueidis/v4/internal/storefailure"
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

    sessionStorageAccountSegment    = "account:"
    sessionStorageTombstoneSegment  = "tombstone:"
    sessionStorageLiveSegment       = "live"
    sessionStorageLiveCursorSegment = "live:cursor"

    sessionLiveAuditBatch = 128

    sessionStorageFieldValues = "values"

    sessionStorageCauseDeleted = "deleted"
    sessionStorageCauseRotated = "rotated"
    sessionStorageAnswerFull   = "full"

    sessionDeleteAnswerFencedDeleted = 2
    sessionDeleteAnswerFencedRotated = 3

    defaultSessionStorageCallTimeout   = time.Second
    defaultSessionStorageMaxValueBytes = 1 << 20
)

/* DefaultSessionStorageMaxSessions is SessionStorageConfig.MaxSessions when left out. */
const DefaultSessionStorageMaxSessions = 1_000_000

/* DefaultSessionStorageMaxSessionsAuditBatch is SessionStorageConfig.MaxSessionsAuditBatch when left out: about 9ms of the server at 1µs a member. */
const DefaultSessionStorageMaxSessionsAuditBatch = 8192

/* a member counts only while its entry is held under the index's account; one a lapse left behind is dropped where it is met */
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

/* a whole pass that found every member held lets refusals read one batch until its window ends */
const sessionLiveFunctions = `
local function liveNow()
    local now = redis.call("time")
    return tonumber(now[1]) * 1000 + math.floor(tonumber(now[2]) / 1000)
end

local function liveEnter(liveKey, member, remaining)
    if liveKey == "" or remaining == -2 then
        return
    end
    if remaining == -1 then
        redis.call("zadd", liveKey, "+inf", member)
        return
    end
    redis.call("zadd", liveKey, liveNow() + remaining, member)
end

local function liveLeave(liveKey, member)
    if liveKey ~= "" then
        redis.call("zrem", liveKey, member)
    end
end

local function liveReserve(liveKey, member, lifetime)
    if liveKey == "" or member == "" or lifetime <= 0 then
        return
    end
    redis.call("zadd", liveKey, liveNow() + lifetime, "r:" .. member)
end

local function liveTakeReservation(liveKey, member)
    local reservation = "r:" .. member
    local expiry = redis.call("zscore", liveKey, reservation)
    if not expiry then
        return false
    end
    redis.call("zrem", liveKey, reservation)
    return tonumber(expiry) > liveNow()
end

local function liveHandOn(liveKey, member, replacedBy)
    if liveKey == "" then
        return
    end
    local reservation = "r:" .. member
    local expiry = redis.call("zscore", liveKey, reservation)
    if not expiry then
        return
    end
    redis.call("zrem", liveKey, reservation)
    if replacedBy ~= "" and tonumber(expiry) > liveNow() then
        redis.call("zadd", liveKey, expiry, "r:" .. replacedBy)
    end
end

local function liveAudit(liveKey, sessionPrefix, cursor, batch)
    local total = redis.call("zcard", liveKey)
    if cursor >= total then
        cursor = 0
    end
    local members = redis.call("zrange", liveKey, cursor, cursor + batch - 1)
    local removed = 0
    for _, member in ipairs(members) do
        if string.sub(member, 1, 2) ~= "r:" and redis.call("exists", sessionPrefix .. member) == 0 then
            redis.call("zrem", liveKey, member)
            removed = removed + 1
        end
    end
    cursor = cursor + #members - removed
    if cursor >= total - removed then
        cursor = 0
    end
    return cursor, #members, removed
end

local function liveHoldsTheCap(liveKey, cursorKey, sessionPrefix, cap, batch, passBudget)
    local now = liveNow()
    redis.call("zremrangebyscore", liveKey, "-inf", "(" .. now)
    local total = redis.call("zcard", liveKey)
    if total < cap then
        return false
    end
    local state = redis.call("get", cursorKey) or "0"
    local cursor = tonumber(string.match(state, "^(%d+)")) or 0
    local cleanUntil = tonumber(string.match(state, "^%d+:(%d+)")) or 0
    local clean = tonumber(string.match(state, "^%d+:%d+:(%d+)$")) or 0
    local budget = passBudget
    if cleanUntil > now then
        budget = batch
    end
    local read = 0
    repeat
        local batchRead, removed
        cursor, batchRead, removed = liveAudit(liveKey, sessionPrefix, cursor, batch)
        read = read + batchRead
        if removed > 0 then
            clean = 0
        else
            clean = clean + batchRead
        end
        total = redis.call("zcard", liveKey)
    until total < cap or read >= budget or batchRead == 0 or clean >= total
    if total >= cap and clean >= total then
        cleanUntil = now + math.max(1000, math.floor(total / 100))
        clean = 0
    end
    redis.call("set", cursorKey, string.format("%d:%d:%d", cursor, cleanUntil, clean))
    return total >= cap
end
`

/* the fence answers before the cap is read; the cap refuses a new id only, and a new id a rotation reserved a place for takes it */
var sessionSaveScript = rueidis.NewLuaScript(sessionIndexFunctions + sessionLiveFunctions + `
local liveKey = ""
if ARGV[7] ~= "0" then
    liveKey = KEYS[3]
elseif ARGV[9] == "1" then
    redis.call("unlink", KEYS[3], KEYS[4])
end
local cause = redis.call("get", KEYS[2])
if cause then
    return cause
end
if liveKey ~= "" and redis.call("exists", KEYS[1]) == 0 and liveTakeReservation(liveKey, ARGV[3]) == false then
    if liveHoldsTheCap(liveKey, KEYS[4], ARGV[6], tonumber(ARGV[7]), tonumber(ARGV[8]), tonumber(ARGV[10])) then
        return "full"
    end
end
local previous = redis.call("pttl", KEYS[1])
redis.call("hset", KEYS[1], "values", ARGV[1])
if ARGV[2] == "0" then
    redis.call("persist", KEYS[1])
else
    redis.call("pexpire", KEYS[1], ARGV[2])
end
local account = redis.call("hget", KEYS[1], "account")
if account and redis.call("zscore", ARGV[5] .. account, ARGV[3]) == false then
    enterIndex(ARGV[5] .. account, account, ARGV[3], ARGV[6])
elseif account then
    followIndexExpiry(ARGV[5] .. account, account, ARGV[6], previous, redis.call("pttl", KEYS[1]))
elseif ARGV[4] ~= "" then
    redis.call("hset", KEYS[1], "account", ARGV[4])
    redis.call("zrem", ARGV[5] .. ARGV[4], ARGV[3])
    enterIndex(ARGV[5] .. ARGV[4], ARGV[4], ARGV[3], ARGV[6])
end
liveEnter(liveKey, ARGV[3], redis.call("pttl", KEYS[1]))
return ""
`)

/* a rotation's removal reserves the entry's place for the id it names, for the entry's remaining life or, without an expiry, the retention; the removal of an id with no entry hands the place it holds on to that id, or frees it; a rotation of an absent id under a standing fence changes nothing and answers the fence's cause */
var sessionDeleteScript = rueidis.NewLuaScript(sessionIndexFunctions + sessionLiveFunctions + `
local liveKey = ""
if ARGV[6] ~= "0" then
    liveKey = KEYS[3]
end
if ARGV[8] and redis.call("hget", KEYS[1], "values") ~= ARGV[8] then
    return 0
end
if ARGV[7] ~= "" and redis.call("exists", KEYS[1]) == 0 then
    local fence = redis.call("get", KEYS[2])
    if fence == "rotated" then
        return 3
    elseif fence then
        return 2
    end
end
local previous = redis.call("pttl", KEYS[1])
local account = redis.call("hget", KEYS[1], "account")
redis.call("del", KEYS[1])
liveLeave(liveKey, ARGV[1])
if previous == -2 then
    liveHandOn(liveKey, ARGV[1], ARGV[7])
elseif previous == -1 then
    liveReserve(liveKey, ARGV[7], tonumber(ARGV[4]))
elseif previous > 0 then
    liveReserve(liveKey, ARGV[7], previous)
end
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

var sessionTouchScript = rueidis.NewLuaScript(sessionIndexFunctions + sessionLiveFunctions + `
local liveKey = ""
if ARGV[5] ~= "0" then
    liveKey = KEYS[2]
end
local remaining = redis.call("pttl", KEYS[1])
if remaining < 0 then
    return 0
end
if remaining >= tonumber(ARGV[1]) - tonumber(ARGV[2]) then
    return 0
end
if ARGV[9] == "1" then
    return 1
end
if ARGV[7] ~= "" then
    if redis.call("hget", KEYS[1], "values") ~= ARGV[7] then
        return 0
    end
    redis.call("hset", KEYS[1], "values", ARGV[8])
end
redis.call("pexpire", KEYS[1], ARGV[1])
liveEnter(liveKey, ARGV[6], tonumber(ARGV[1]))
local account = redis.call("hget", KEYS[1], "account")
if account then
    followIndexExpiry(ARGV[3] .. account, account, ARGV[4], remaining, tonumber(ARGV[1]))
end
return 1
`)

var sessionShortenScript = rueidis.NewLuaScript(sessionIndexFunctions + sessionLiveFunctions + `
local liveKey = ""
if ARGV[4] ~= "0" then
    liveKey = KEYS[2]
end
local remaining = redis.call("pttl", KEYS[1])
if remaining == -2 then
    return 0
end
local wrote = 0
if ARGV[6] ~= "" and redis.call("hget", KEYS[1], "values") == ARGV[6] then
    redis.call("hset", KEYS[1], "values", ARGV[7])
    wrote = 1
end
if ARGV[1] == "0" or (remaining ~= -1 and remaining <= tonumber(ARGV[1])) then
    return wrote
end
redis.call("pexpire", KEYS[1], ARGV[1])
liveEnter(liveKey, ARGV[5], tonumber(ARGV[1]))
local account = redis.call("hget", KEYS[1], "account")
if account then
    followIndexExpiry(ARGV[2] .. account, account, ARGV[3], remaining, tonumber(ARGV[1]))
end
return 1
`)

/* the batch starts at a random rank, so the batches cover the whole index whatever order its members lapse in */
var sessionAdmitScript = rueidis.NewLuaScript(sessionIndexFunctions + sessionLiveFunctions + `
local liveKey = ""
if ARGV[8] ~= "0" then
    liveKey = KEYS[3]
end
if redis.call("exists", KEYS[1]) == 0 then
    return {0, 0}
end
if ARGV[11] ~= "" and redis.call("hget", KEYS[1], "values") == ARGV[11] then
    redis.call("hset", KEYS[1], "values", ARGV[12])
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
    local batch = tonumber(ARGV[9])
    local count = redis.call("zcard", KEYS[2])
    local first = 0
    if count > batch then
        first = tonumber(ARGV[10]) % count
    end
    local members = redis.call("zrange", KEYS[2], first, first + batch - 1)
    if first + batch > count and first > 0 then
        for _, member in ipairs(redis.call("zrange", KEYS[2], 0, first + batch - count - 1)) do
            table.insert(members, member)
        end
    end
    for _, member in ipairs(members) do
        if member ~= ARGV[1] and redis.call("hget", ARGV[5] .. member, "account") ~= ARGV[2] then
            redis.call("zrem", KEYS[2], member)
        end
    end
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
        liveLeave(liveKey, member)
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

/* BootWarningNameSessionUnboundedTtl is the boot warning code written when the session ttl is unlimited, listable in MELODY_BOOT_WARNINGS_IGNORED. */
const BootWarningNameSessionUnboundedTtl = "rueidis.sessionUnboundedTtl"

const sessionUnboundedTtlWarningMessage = "the redis session storage is paired with an unbounded session ttl, so every request that arrives without a session cookie and reads the session can leave an entry no expiry removes and the store grows until an operator clears it; set the session ttl to the lifetime this deployment wants"

const sessionUnboundedTtlOnBoundedStorageWarningMessage = "the redis session storage is paired with an unbounded session ttl, so every request that arrives without a session cookie and reads the session can leave an entry no expiry removes, and once the store holds SessionStorageConfig.MaxSessions entries every new session is refused; set the session ttl to the lifetime this deployment wants"

/* UndecodableSessionRemovedMessage is the warning a load writes when it removes a stored value that does not decode. */
const UndecodableSessionRemovedMessage = "a stored session that does not decode was removed"

/* SessionStorageConfig declares the storage's tunables, read once at NewSessionStorage. */
type SessionStorageConfig struct {
    /* KeyPrefix is used verbatim; empty is {<namespace>:session}: under the connection's namespace, its hash tag keeping every key of the storage in one cluster slot. On a cluster client a prefix without a hash tag is refused at the first call. */
    KeyPrefix string

    /* MaxValueBytes bounds one session's encoded values: 1 MiB by default, at least 1 KiB, unlimited admitted; a Save past it is refused with session.ErrSessionValueTooLarge. */
    MaxValueBytes bound.Count

    /* CallTimeout bounds the wait for a lazy dial and the round trip together: 1s by default, at least 1ms, unlimited refused. */
    CallTimeout bound.Duration

    /* Logger receives the format version refusal warning and the removal of a stored value that does not decode; nil journals nothing, a typed nil is refused. */
    Logger loggingcontract.Logger

    /* SupportedFormatVersions is the application's Kernel().SupportedFormatVersions(); nil is the current version and FormatVersion3. */
    SupportedFormatVersions []serializercontract.FormatVersion

    /* MaxSessions bounds the sessions held across every instance sharing the prefix; at the cap a new id is refused. */
    MaxSessions bound.Count

    /* MaxSessionsAuditBatch bounds the members one refused save audits; see the README. */
    MaxSessionsAuditBatch bound.Count
}

var sessionStorageMaxValueBytesRule = bound.Rule[int]{
    Name:              "SessionStorageConfig.MaxValueBytes",
    Default:           defaultSessionStorageMaxValueBytes,
    Minimum:           1024,
    UnlimitedAdmitted: true,
}

var sessionStorageMaxSessionsRule = bound.Rule[int]{
    Name:              "SessionStorageConfig.MaxSessions",
    Default:           DefaultSessionStorageMaxSessions,
    Minimum:           1,
    UnlimitedAdmitted: true,
}

var sessionStorageMaxSessionsAuditBatchRule = bound.Rule[int]{
    Name:    "SessionStorageConfig.MaxSessionsAuditBatch",
    Default: DefaultSessionStorageMaxSessionsAuditBatch,
    Minimum: sessionLiveAuditBatch,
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
    maxSessions             int
    maxSessionsAuditBatch   int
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

    maxSessions, maxSessionsErr := bound.Resolve(config.MaxSessions, sessionStorageMaxSessionsRule)
    if nil != maxSessionsErr {
        return resolvedSessionStorage{}, maxSessionsErr
    }

    maxSessionsAuditBatch, maxSessionsAuditBatchErr := bound.Resolve(config.MaxSessionsAuditBatch, sessionStorageMaxSessionsAuditBatchRule)
    if nil != maxSessionsAuditBatchErr {
        return resolvedSessionStorage{}, maxSessionsAuditBatchErr
    }

    resolvedMaxSessions := 0
    if false == maxSessions.Unlimited {
        resolvedMaxSessions = maxSessions.Value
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
        maxSessions:             resolvedMaxSessions,
        maxSessionsAuditBatch:   maxSessionsAuditBatch.Value,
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
        maxSessions:             resolved.maxSessions,
        maxSessionsAuditBatch:   resolved.maxSessionsAuditBatch,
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
    maxSessions             int
    maxSessionsAuditBatch   int
    liveRetired             atomic.Bool
    closed                  atomic.Bool
}

func (instance *SessionStorage) Load(runtimeInstance containercontract.Runtime, sessionId string, options sessioncontract.LoadOptions) (sessioncontract.LoadResult, error) {
    if nilErr := containercontract.RefuseNilRuntime(runtimeInstance, "rueidis.SessionStorage.Load"); nil != nilErr {
        return sessioncontract.LoadResult{}, nilErr
    }

    if closedErr := instance.refuseClosed(); nil != closedErr {
        return sessioncontract.LoadResult{}, closedErr
    }

    if "" == sessionId {
        return sessioncontract.LoadResult{}, exception.NewError("session id is required in load session", nil, session.ErrSessionIdRequired)
    }

    if doneErr := runtimeInstance.Context().Err(); nil != doneErr {
        return sessioncontract.LoadResult{}, doneErr
    }

    callContext, client, cancel, clientErr := instance.clientWithin(runtimeInstance, "load")
    if nil != clientErr {
        return sessioncontract.LoadResult{}, clientErr
    }
    defer cancel()

    encoded, getErr := callbound.Within(callContext, func() ([]byte, error) {
        return client.Do(callContext, client.B().Hget().Key(instance.sessionKey(sessionId)).Field(sessionStorageFieldValues).Build()).AsBytes()
    })
    if nil != getErr {
        if true == rueidis.IsRedisNil(getErr) {
            return sessioncontract.LoadResult{}, nil
        }

        return sessioncontract.LoadResult{}, instance.failure("load", runtimeInstance.Context(), callContext, getErr)
    }

    values, decodeErr := session.DecodeValues(encoded, instance.supportedFormatVersions, instance.logger)
    if nil != decodeErr {
        /* a later build sharing the store reads it, so it is kept */
        if true == exception.ChainIs(decodeErr, session.ErrValuesOfALaterFormatVersion) {
            return sessioncontract.LoadResult{}, nil
        }

        return sessioncontract.LoadResult{}, instance.removeUndecodable(runtimeInstance, callContext, client, sessionId, encoded, decodeErr)
    }

    return sessioncontract.LoadResult{Values: values, Found: true}, nil
}

/* removed so its cookie meets a fresh session rather than a failure for the entry's whole life */
func (instance *SessionStorage) removeUndecodable(runtimeInstance containercontract.Runtime, callContext context.Context, client rueidis.Client, sessionId string, encoded []byte, decodeErr error) error {
    removed, removeErr := callbound.Within(callContext, func() (int64, error) {
        return sessionDeleteScript.Exec(
            callContext,
            client,
            []string{instance.sessionKey(sessionId), instance.tombstoneKey(sessionId), instance.liveKey()},
            []string{sessionKeyDigest(sessionId), instance.accountKeyPrefix(), sessionStorageCauseDeleted, "0", instance.keyPrefix, instance.capArgument(), "", string(encoded)},
        ).AsInt64()
    })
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
func (instance *SessionStorage) Save(runtimeInstance containercontract.Runtime, sessionId string, data map[string]any, ttl bound.Duration, options sessioncontract.SaveOptions) error {
    if nilErr := containercontract.RefuseNilRuntime(runtimeInstance, "rueidis.SessionStorage.Save"); nil != nilErr {
        return nilErr
    }

    if closedErr := instance.refuseClosed(); nil != closedErr {
        return closedErr
    }

    if "" == sessionId {
        return exception.NewError("session id is required in save session", nil, session.ErrSessionIdRequired)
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
            session.ErrSessionValueTooLarge,
        )
    }

    keys := []string{instance.sessionKey(sessionId), instance.tombstoneKey(sessionId), instance.liveKey(), instance.liveCursorKey()}
    accountDigest := ""
    if account := session.SavedAccount(data); "" != account {
        accountDigest = sessionKeyDigest(account)
        keys = append(keys, instance.accountKeyPrefix()+accountDigest)
    }

    /* an unlimited storage's first save removes the live set and cursor a bounded storage keeps under the prefix */
    retire := "0"
    if 0 == instance.maxSessions && false == instance.liveRetired.Load() {
        retire = "1"
    }

    callContext, client, cancel, clientErr := instance.clientWithin(runtimeInstance, "save")
    if nil != clientErr {
        return clientErr
    }
    defer cancel()

    cause, saveErr := callbound.Within(callContext, func() (string, error) {
        return sessionSaveScript.Exec(
            callContext,
            client,
            keys,
            []string{
                string(encoded),
                sessionScriptMilliseconds(expiry),
                sessionKeyDigest(sessionId),
                accountDigest,
                instance.accountKeyPrefix(),
                instance.keyPrefix,
                instance.capArgument(),
                strconv.Itoa(sessionLiveAuditBatch),
                retire,
                strconv.Itoa(instance.maxSessionsAuditBatch),
            },
        ).ToString()
    })
    if nil != saveErr {
        return instance.failure("save", runtimeInstance.Context(), callContext, saveErr)
    }

    if "1" == retire {
        instance.liveRetired.Store(true)
    }

    switch cause {
    case "":
        return nil
    case sessionStorageAnswerFull:
        return exception.NewError(
            "the redis session storage is full",
            exceptioncontract.Context{
                "field":       sessionStorageMaxSessionsRule.Name,
                "maxSessions": instance.maxSessions,
            },
            exception.MarkInfrastructureFailure(session.ErrStorageFull),
        )
    case sessionStorageCauseRotated:
        return exception.NewError("session was rotated away and cannot be saved again", nil, errors.Join(session.ErrSessionDeleted, session.ErrSessionRotated))
    default:
        return exception.NewError("session was deleted and cannot be saved again", nil, session.ErrSessionDeleted)
    }
}

/* Delete fences the id for options.Retention: unlimited is refused, absent writes no fence; a deletion of an id a rotation fenced keeps the rotation as the cause. A rotation of an id already gone under a standing fence is refused with the cause Save answers. */
func (instance *SessionStorage) Delete(runtimeInstance containercontract.Runtime, sessionId string, options sessioncontract.DeleteOptions) error {
    if nilErr := containercontract.RefuseNilRuntime(runtimeInstance, "rueidis.SessionStorage.Delete"); nil != nilErr {
        return nilErr
    }

    if closedErr := instance.refuseClosed(); nil != closedErr {
        return closedErr
    }

    if "" == sessionId {
        return exception.NewError("session id is required in delete session", nil, session.ErrSessionIdRequired)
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

    replacedDigest := ""
    if "" != options.ReplacedBy {
        replacedDigest = sessionKeyDigest(options.ReplacedBy)
    }

    callContext, client, cancel, clientErr := instance.clientWithin(runtimeInstance, "delete")
    if nil != clientErr {
        return clientErr
    }
    defer cancel()

    answer, deleteErr := callbound.Within(callContext, func() (int64, error) {
        return sessionDeleteScript.Exec(
            callContext,
            client,
            []string{instance.sessionKey(sessionId), instance.tombstoneKey(sessionId), instance.liveKey()},
            []string{sessionKeyDigest(sessionId), instance.accountKeyPrefix(), cause, retention, instance.keyPrefix, instance.capArgument(), replacedDigest},
        ).AsInt64()
    })
    if nil != deleteErr {
        return instance.failure("delete", runtimeInstance.Context(), callContext, deleteErr)
    }

    switch answer {
    case sessionDeleteAnswerFencedRotated:
        return exception.NewError("session was rotated away and cannot be rotated", nil, errors.Join(session.ErrSessionDeleted, session.ErrSessionRotated))
    case sessionDeleteAnswerFencedDeleted:
        return exception.NewError("session was deleted and cannot be rotated", nil, session.ErrSessionDeleted)
    default:
        return nil
    }
}

/* Touch moves the store's own expiry, never giving one to an entry saved without; a save landing mid-touch keeps its values. */
func (instance *SessionStorage) Touch(runtimeInstance containercontract.Runtime, sessionId string, ttl bound.Duration, options sessioncontract.TouchOptions) (bool, error) {
    if nilErr := containercontract.RefuseNilRuntime(runtimeInstance, "rueidis.SessionStorage.Touch"); nil != nilErr {
        return false, nilErr
    }

    if closedErr := instance.refuseClosed(); nil != closedErr {
        return false, closedErr
    }

    if "" == sessionId {
        return false, exception.NewError("session id is required in touch session", nil, session.ErrSessionIdRequired)
    }

    expiry, ttlErr := sessioncontract.ResolveTtl(ttl)
    if nil != ttlErr {
        return false, ttlErr
    }

    interval, intervalErr := sessioncontract.ResolveTouchInterval(options.Interval)
    if nil != intervalErr {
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

    touchArguments := func(readValues string, rewrittenValues string, probe string) []string {
        return []string{sessionScriptMilliseconds(expiry), strconv.FormatInt(interval.Milliseconds(), 10), instance.accountKeyPrefix(), instance.keyPrefix, instance.capArgument(), sessionKeyDigest(sessionId), readValues, rewrittenValues, probe}
    }
    touchKeys := []string{instance.sessionKey(sessionId), instance.liveKey()}

    readValues, rewrittenValues := "", ""
    if false == options.WrittenAt.IsZero() {
        due, probeErr := callbound.Within(callContext, func() (int64, error) {
            return sessionTouchScript.Exec(callContext, client, touchKeys, touchArguments("", "", "1")).AsInt64()
        })
        if nil != probeErr {
            return false, instance.failure("touch", runtimeInstance.Context(), callContext, probeErr)
        }

        if 1 != due {
            return false, nil
        }

        var readErr error
        readValues, rewrittenValues, readErr = instance.rewrittenValues(callContext, client, sessionId, func(data map[string]any) (map[string]any, bool) {
            return session.TouchedValues(data, ttl, options)
        })
        if nil != readErr {
            return false, instance.failure("touch", runtimeInstance.Context(), callContext, readErr)
        }
    }

    written, touchErr := callbound.Within(callContext, func() (int64, error) {
        return sessionTouchScript.Exec(callContext, client, touchKeys, touchArguments(readValues, rewrittenValues, "0")).AsInt64()
    })
    if nil != touchErr {
        return false, instance.failure("touch", runtimeInstance.Context(), callContext, touchErr)
    }

    return 1 == written, nil
}

/* Shorten moves the store's own expiry in one script, so an entry deleted or rotated meanwhile is never recreated; the stored ttl is rewritten only over the values it read, so a save landing in between keeps its own. */
func (instance *SessionStorage) Shorten(runtimeInstance containercontract.Runtime, sessionId string, ttl bound.Duration, options sessioncontract.ShortenOptions) (bool, error) {
    if nilErr := containercontract.RefuseNilRuntime(runtimeInstance, "rueidis.SessionStorage.Shorten"); nil != nilErr {
        return false, nilErr
    }

    if closedErr := instance.refuseClosed(); nil != closedErr {
        return false, closedErr
    }

    if "" == sessionId {
        return false, exception.NewError("session id is required in shorten session", nil, session.ErrSessionIdRequired)
    }

    expiry, ttlErr := sessioncontract.ResolveTtl(ttl)
    if nil != ttlErr {
        return false, ttlErr
    }

    if doneErr := runtimeInstance.Context().Err(); nil != doneErr {
        return false, doneErr
    }

    if 0 == expiry && true == options.RecordedTtl.IsAbsent() && true == options.StoredTtl.IsAbsent() {
        return false, nil
    }

    callContext, client, cancel, clientErr := instance.clientWithin(runtimeInstance, "shorten")
    if nil != clientErr {
        return false, clientErr
    }
    defer cancel()

    readValues, rewrittenValues, readErr := instance.rewrittenValues(callContext, client, sessionId, func(data map[string]any) (map[string]any, bool) {
        return session.ShortenedValues(data, options)
    })
    if nil != readErr {
        return false, instance.failure("shorten", runtimeInstance.Context(), callContext, readErr)
    }

    written, shortenErr := callbound.Within(callContext, func() (int64, error) {
        return sessionShortenScript.Exec(
            callContext,
            client,
            []string{instance.sessionKey(sessionId), instance.liveKey()},
            []string{sessionScriptMilliseconds(expiry), instance.accountKeyPrefix(), instance.keyPrefix, instance.capArgument(), sessionKeyDigest(sessionId), readValues, rewrittenValues},
        ).AsInt64()
    })
    if nil != shortenErr {
        return false, instance.failure("shorten", runtimeInstance.Context(), callContext, shortenErr)
    }

    return 1 == written, nil
}

/* Admit counts concurrent sign-ins of one account in turn; it answers the removed count and no id, and fences each removal for options.Retention itself. */
func (instance *SessionStorage) Admit(runtimeInstance containercontract.Runtime, sessionId string, account string, options sessioncontract.AdmitOptions) (sessioncontract.AdmitResult, error) {
    if nilErr := containercontract.RefuseNilRuntime(runtimeInstance, "rueidis.SessionStorage.Admit"); nil != nilErr {
        return sessioncontract.AdmitResult{}, nilErr
    }

    if closedErr := instance.refuseClosed(); nil != closedErr {
        return sessioncontract.AdmitResult{}, closedErr
    }

    if "" == sessionId {
        return sessioncontract.AdmitResult{}, exception.NewError("session id is required in admit session", nil, session.ErrSessionIdRequired)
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

    readValues, admittedValues, readErr := instance.rewrittenValues(callContext, client, sessionId, session.AdmittedValues)
    if nil != readErr {
        return sessioncontract.AdmitResult{}, instance.failure("admit", runtimeInstance.Context(), callContext, readErr)
    }

    answer, admitErr := callbound.Within(callContext, func() ([]rueidis.RedisMessage, error) {
        return sessionAdmitScript.Exec(
            callContext,
            client,
            []string{instance.sessionKey(sessionId), instance.accountKeyPrefix() + sessionKeyDigest(account), instance.liveKey()},
            []string{
                sessionKeyDigest(sessionId),
                sessionKeyDigest(account),
                strconv.Itoa(limit),
                retention,
                instance.keyPrefix,
                instance.accountKeyPrefix(),
                instance.tombstoneKeyPrefix(),
                instance.capArgument(),
                strconv.Itoa(sessionLiveAuditBatch),
                strconv.FormatUint(rand.Uint64N(1<<53), 10),
                readValues,
                admittedValues,
            },
        ).ToArray()
    })
    if nil != admitErr {
        return sessioncontract.AdmitResult{}, instance.failure("admit", runtimeInstance.Context(), callContext, admitErr)
    }

    if shapeErr := admitAnswerShapeRefusal(answer); nil != shapeErr {
        return sessioncontract.AdmitResult{}, shapeErr
    }

    admitted, admittedErr := answer[0].AsInt64()
    if nil != admittedErr {
        return sessioncontract.AdmitResult{}, instance.failure("admit", runtimeInstance.Context(), callContext, admittedErr)
    }

    if 0 == admitted {
        return sessioncontract.AdmitResult{}, exception.NewError("the session admitted is not stored", nil, session.ErrAdmittedSessionNotStored)
    }

    evicted, evictedErr := answer[1].AsInt64()
    if nil != evictedErr {
        return sessioncontract.AdmitResult{}, instance.failure("admit", runtimeInstance.Context(), callContext, evictedErr)
    }

    return sessioncontract.AdmitResult{EvictedCount: int(evicted)}, nil
}

/* a reply of another shape is an answer that cannot be read, as a reply of another type is, never an outage */
func admitAnswerShapeRefusal(answer []rueidis.RedisMessage) error {
    if 2 == len(answer) {
        return nil
    }

    return exception.NewError("redis session storage admit failed", exceptioncontract.Context{"door": "admit", "length": len(answer)}, errors.New("the admission script answered an unexpected reply"))
}

/* CloseWithContext refuses every later call; the connection is the container's and stays open. */
func (instance *SessionStorage) CloseWithContext(closeContext context.Context) error {
    instance.closed.Store(true)

    return nil
}

func (instance *SessionStorage) refuseClosed() error {
    if true == instance.closed.Load() {
        return exception.NewError("session storage is closed", nil, session.ErrStorageClosed)
    }

    return nil
}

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

    if nil == parentContext.Err() && true == deadlinePassed(callContext) && true == exception.ChainIs(cause, context.DeadlineExceeded) && false == storefailure.IsCallPanic(cause) {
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

func (instance *SessionStorage) liveKey() string {
    return instance.keyPrefix + sessionStorageLiveSegment
}

func (instance *SessionStorage) liveCursorKey() string {
    return instance.keyPrefix + sessionStorageLiveCursorSegment
}

/* "0" is an unlimited cap: the scripts then keep no live set */
func (instance *SessionStorage) capArgument() string {
    return strconv.Itoa(instance.maxSessions)
}

func (instance *SessionStorage) tombstoneKeyPrefix() string {
    return instance.keyPrefix + sessionStorageTombstoneSegment
}

/* a bearer id and an account reach the store only as their digests */
func sessionKeyDigest(value string) string {
    sum := sha256.Sum256([]byte(value))

    return hex.EncodeToString(sum[:])
}

/* sessionValuesReadObserved runs once the values a rewrite reads are read; a test replaces it to land a save before the script runs */
var sessionValuesReadObserved = func() {}

/* rewrittenValues answers the stored values as read and as rewrite changes them, both empty when the entry is gone, does not decode or rewrite changes nothing; the script writes the second only over the first */
func (instance *SessionStorage) rewrittenValues(callContext context.Context, client rueidis.Client, sessionId string, rewrite func(map[string]any) (map[string]any, bool)) (string, string, error) {
    encoded, getErr := callbound.Within(callContext, func() ([]byte, error) {
        return client.Do(callContext, client.B().Hget().Key(instance.sessionKey(sessionId)).Field(sessionStorageFieldValues).Build()).AsBytes()
    })
    if nil != getErr {
        if true == rueidis.IsRedisNil(getErr) {
            return "", "", nil
        }

        return "", "", getErr
    }

    sessionValuesReadObserved()

    values, decodeErr := session.DecodeValues(encoded, instance.supportedFormatVersions, instance.logger)
    if nil != decodeErr {
        return "", "", nil
    }

    rewritten, changed := rewrite(values)
    if false == changed {
        return "", "", nil
    }

    /* MaxValueBytes bounds a Save alone: a rewrite dropped at the bound would leave the expiry moved over the values it read */
    reencoded, encodeErr := session.EncodeValues(rewritten)
    if nil != encodeErr {
        return "", "", nil
    }

    return string(encoded), string(reencoded), nil
}

/* a positive ttl under one millisecond must not become 0, which the scripts read as no expiry */
func sessionScriptMilliseconds(expiry time.Duration) string {
    if 0 == expiry {
        return "0"
    }

    return strconv.FormatInt(max(expiry.Milliseconds(), 1), 10)
}

func warnOfUnboundedSessionTtl(resolver containercontract.Resolver, logger loggingcontract.Logger, maxSessions int) {
    if nil == logger {
        return
    }

    configuration, configurationErr := config.ConfigFromResolver(resolver.Runtime().Context(), resolver)
    if nil != configurationErr || true == exception.IsNil(configuration) || true == exception.IsNil(configuration.Http()) {
        return
    }

    if false == configuration.Http().SessionTtl().Unlimited || (false == exception.IsNil(configuration.Kernel()) && true == slices.Contains(configuration.Kernel().BootWarningsIgnored(), BootWarningNameSessionUnboundedTtl)) {
        return
    }

    if 0 == maxSessions {
        logger.Warning(sessionUnboundedTtlWarningMessage, loggingcontract.Context{applicationcontract.BootWarningContextKey: BootWarningNameSessionUnboundedTtl, "configurationKey": config.HttpSessionTtlKey})

        return
    }

    logger.Warning(
        sessionUnboundedTtlOnBoundedStorageWarningMessage,
        loggingcontract.Context{
            applicationcontract.BootWarningContextKey: BootWarningNameSessionUnboundedTtl,
            "configurationKey":                        config.HttpSessionTtlKey,
            "maxSessions":                             maxSessions,
        },
    )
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
