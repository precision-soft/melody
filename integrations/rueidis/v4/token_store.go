package rueidis

import (
    "context"
    "crypto/rand"
    "crypto/sha256"
    "encoding/hex"
    "errors"
    "fmt"
    "strconv"
    "strings"
    "time"
    "unicode/utf8"

    "github.com/precision-soft/melody/v4/bound"
    melodyclock "github.com/precision-soft/melody/v4/clock"
    clockcontract "github.com/precision-soft/melody/v4/clock/contract"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/exception"
    securitycontract "github.com/precision-soft/melody/v4/security/contract"
    serializercontract "github.com/precision-soft/melody/v4/serializer/contract"
    "github.com/redis/rueidis"
)

const (
    tokenStorePrefixSuffix     = "token"
    defaultTokenStoreScanCount = 256
)

const defaultTokenStoreMaximumClockSkew = 30 * time.Second

const defaultTokenStoreCallTimeout = time.Second

const (
    revocationUserField = "user"

    revocationDeviceFieldPrefix = "device:"
)

/* the fields of a token's hash: the claims as EncodeClaims writes them, the user and the device the scripts match on, and the generations the token was stamped with */
const (
    tokenFieldClaims = "claims"

    tokenFieldUser = "user"

    tokenFieldDevice = "device"

    tokenFieldUserGeneration = "userGeneration"

    tokenFieldDeviceGeneration = "deviceGeneration"

    tokenFieldIncarnation = "incarnation"
)

/* the index set outlives its longest-lived token, or that token would become unrevocable */
const tokenIndexExpiryGraceMilliseconds = 1000

/* the index expiry is only ever raised: a set expiring before a listed token would leave that token unrevocable. The generations are read in the same script as the write, so a RevokeAll lands before the stamp or after the token is stored, never between, and they are read before any write, so a generation key of another type aborts the script with the stored entry intact; a token key of another type, a hand's write, is replaced. The generation hash carries an incarnation, created with the hash and stamped on the token: a hash the server lost comes back under another one, so no token stamped before the loss resolves again. A hash no RevokeAll raised expires with its longest-lived token, as the index does */
var tokenPutScript = rueidis.NewLuaScript(`
local indexKey = ARGV[3] .. ARGV[4]
local generation = redis.call("hmget", KEYS[2], "user", "incarnation")
local userGeneration = generation[1] or "0"
local incarnation = generation[2]
local deviceGeneration = "0"
if ARGV[6] ~= "" then
    deviceGeneration = redis.call("hget", KEYS[2], ARGV[7] .. ARGV[6]) or "0"
end
local generationExisted = redis.call("exists", KEYS[2]) == 1
local existingType = redis.call("type", KEYS[1]).ok
if existingType == "hash" then
    local oldUser = redis.call("hget", KEYS[1], "user")
    if oldUser and oldUser ~= ARGV[4] then
        redis.call("srem", ARGV[3] .. oldUser, KEYS[1])
    end
end
if existingType ~= "none" then
    redis.call("del", KEYS[1])
end
if not incarnation then
    incarnation = ARGV[8]
    redis.call("hset", KEYS[2], "incarnation", incarnation)
end
redis.call("hset", KEYS[1], "claims", ARGV[1], "user", ARGV[4], "device", ARGV[6], "userGeneration", userGeneration, "deviceGeneration", deviceGeneration, "incarnation", incarnation)
if ARGV[2] ~= "0" then
    redis.call("pexpire", KEYS[1], tonumber(ARGV[2]))
end
local indexExisted = redis.call("exists", indexKey) == 1
redis.call("sadd", indexKey, KEYS[1])
if ARGV[2] == "0" then
    redis.call("persist", indexKey)
    redis.call("persist", KEYS[2])
else
    local wantedTtl = tonumber(ARGV[5])
    local indexTtl = redis.call("pttl", indexKey)
    if not indexExisted or (indexTtl >= 0 and indexTtl < wantedTtl) then
        redis.call("pexpire", indexKey, wantedTtl)
    end
    local generationTtl = redis.call("pttl", KEYS[2])
    if not generationExisted or (generationTtl >= 0 and generationTtl < wantedTtl) then
        redis.call("pexpire", KEYS[2], wantedTtl)
    end
end
return 1
`)

var tokenDeleteScript = rueidis.NewLuaScript(`
local existingType = redis.call("type", KEYS[1]).ok
if existingType == "none" then
    return 0
end
local user = false
if existingType == "hash" then
    user = redis.call("hget", KEYS[1], "user")
end
redis.call("del", KEYS[1])
if user then
    redis.call("srem", ARGV[1] .. user, KEYS[1])
end
return 1
`)

/* an entry of another shape is removed */
var tokenDeleteByUserScript = rueidis.NewLuaScript(`
local removed = 0
for index = 2, #KEYS do
    local existingType = redis.call("type", KEYS[index]).ok
    if existingType == "none" then
        redis.call("srem", KEYS[1], KEYS[index])
    else
        local user = false
        if existingType == "hash" then
            user = redis.call("hget", KEYS[index], "user")
        end
        if not user or user == ARGV[1] then
            redis.call("del", KEYS[index])
            redis.call("srem", KEYS[1], KEYS[index])
            removed = removed + 1
        end
    end
end
if redis.call("scard", KEYS[1]) == 0 then
    redis.call("del", KEYS[1])
end
return removed
`)

/* SREM is counted, since a walked set may hand the same member back twice */
var tokenPurgeUserScript = rueidis.NewLuaScript(`
local pruned = 0
for index = 2, #KEYS do
    if redis.call("exists", KEYS[index]) == 0 then
        pruned = pruned + redis.call("srem", KEYS[1], KEYS[index])
    end
end
if redis.call("scard", KEYS[1]) == 0 then
    redis.call("del", KEYS[1])
end
return pruned
`)

/* an entry of another shape answers its marker alone, read as revoked; the current generations and incarnation are read in the same script as the entry */
var tokenLookupScript = rueidis.NewLuaScript(`
local existingType = redis.call("type", KEYS[1]).ok
if existingType == "none" then
    return {}
end
if existingType ~= "hash" then
    return {""}
end
local entry = redis.call("hmget", KEYS[1], "claims", "user", "device", "userGeneration", "deviceGeneration", "incarnation")
local claims, user, device = entry[1] or "", entry[2] or "", entry[3] or ""
local generationKey = ARGV[1] .. user
local current = redis.call("hmget", generationKey, "user", "incarnation")
local currentDevice = "0"
if device ~= "" then
    currentDevice = redis.call("hget", generationKey, ARGV[2] .. device) or "0"
end
return {claims, entry[4] or "", entry[5] or "", current[1] or "0", currentDevice, entry[6] or "", current[2] or ""}
`)

/* the hash is made persistent and keeps no expiry: a counter that expired would start again from zero and hand back the tokens issued under the generations it had passed. A device raise is ordered in the devices set by a sequence the hash keeps; past the bound the oldest device counters are dropped and the user's counter raised once, so every token of the user is revoked rather than one handed back by a counter starting again from zero */
var tokenRevokeAllScript = rueidis.NewLuaScript(`
redis.call("hsetnx", KEYS[1], "incarnation", ARGV[4])
redis.call("persist", KEYS[1])
redis.call("hincrby", KEYS[1], ARGV[1], 1)
if ARGV[2] ~= "" then
    local sequence = redis.call("hincrby", KEYS[1], "deviceSequence", 1)
    redis.call("zadd", KEYS[2], sequence, ARGV[2])
    local maxDevices = tonumber(ARGV[3])
    if maxDevices > 0 then
        local excess = redis.call("zcard", KEYS[2]) - maxDevices
        if excess > 0 then
            local oldest = redis.call("zrange", KEYS[2], 0, excess - 1)
            for _, field in ipairs(oldest) do
                redis.call("zrem", KEYS[2], field)
                redis.call("hdel", KEYS[1], field)
            end
            redis.call("hincrby", KEYS[1], "user", 1)
        end
    end
end
local userGeneration = redis.call("hget", KEYS[1], "user") or "0"
local deviceGeneration = "0"
if ARGV[2] ~= "" then
    deviceGeneration = redis.call("hget", KEYS[1], ARGV[2]) or "0"
end
return {userGeneration, deviceGeneration, redis.call("hget", KEYS[1], "incarnation")}
`)

/* a read that may write creates the hash's incarnation when it is absent and makes the hash persistent: a stateless token carries the incarnation it read, so the hash must outlive it, and a hash recreated after a loss answers another incarnation, revoking every token stamped before. An identifier no write accepts is only read, its incarnation empty when no hash holds one */
var tokenRevocationGenerationScript = rueidis.NewLuaScript(`
if ARGV[3] == "1" then
    redis.call("hsetnx", KEYS[1], "incarnation", ARGV[1])
    redis.call("persist", KEYS[1])
end
local values = redis.call("hmget", KEYS[1], "user", "incarnation")
local deviceGeneration = false
if ARGV[2] ~= "" then
    deviceGeneration = redis.call("hget", KEYS[1], ARGV[2])
end
return {values[1], deviceGeneration, values[2]}
`)

/* TokenStoreConfig declares the store's tunables, read once at NewTokenStore. */
type TokenStoreConfig struct {
    /* Prefix opens every token, index set and revocation generation hash, used verbatim, inside one hash tag so every key of the store shares a slot: <namespace>:token when empty, the connection's namespace. */
    Prefix string

    /* ScanCount is the COUNT hint and the batch of the SSCAN and SCAN walks: 256 by default, at least 1, unlimited refused. */
    ScanCount bound.Count

    /* CallTimeout bounds one round trip of every door, capping the caller's context so a request without a deadline, as melody's http kernel leaves it, fails fast while a tighter deadline is kept; a round trip it cut answers an infrastructure failure naming this field. 1s by default, at least 1ms, unlimited refused, since unbounded a store that stops answering would hold a write for the client's write deadline and a read forever, the client retrying the SSCAN, SCAN and HMGET read-only commands for as long as the context allows. The bound is per round trip, so a walk over a large index gets one budget per batch. */
    CallTimeout bound.Duration

    /* Clock is where the issue stamps are read; nil is the system clock, and the container's when the store is registered through the module. Revocation reads no clock. */
    Clock clockcontract.Clock

    /* MaximumClockSkew is how far a token's issue instant, stamped by the node that stored it, may sit ahead of the reading node's clock before Lookup refuses it as issued in the future: 30s by default, 0 the strict door, which refuses any issue instant ahead of the clock, at least 0, unlimited refused, since an unbounded tolerance admits any future issue instant. It takes no part in revocation, which compares generations. */
    MaximumClockSkew bound.Duration

    /* MaxIdentifierBytes bounds the user and the device identifier Put and RevokeAll accept, each a key or a hash field the store keeps, a generation kept for ever: past it the call is refused before any round trip naming the identifier's field and its length, never its bytes. 255 by default, at least 1, unlimited for identifiers the application bounds itself. */
    MaxIdentifierBytes bound.Count

    /* MaxDeviceGenerations bounds the device revocation counters one user's generation hash keeps: a RevokeAll naming a device past it drops the user's oldest device counters, the ones raised longest ago, and raises the user's counter in the same script, so every token of that user is revoked and none a dropped counter would hand back resolves again. 1,024 by default, at least 1, unlimited for device identifiers the application bounds itself. */
    MaxDeviceGenerations bound.Count
}

var tokenStoreMaxDeviceGenerationsRule = bound.Rule[int]{
    Name:              "TokenStoreConfig.MaxDeviceGenerations",
    Default:           1024,
    Minimum:           1,
    UnlimitedAdmitted: true,
}

var tokenStoreMaxIdentifierBytesRule = bound.Rule[int]{
    Name:              "TokenStoreConfig.MaxIdentifierBytes",
    Default:           255,
    Minimum:           1,
    UnlimitedAdmitted: true,
}

var tokenStoreScanCountRule = bound.Rule[int]{
    Name:    "TokenStoreConfig.ScanCount",
    Default: defaultTokenStoreScanCount,
    Minimum: 1,
}

var tokenStoreCallTimeoutRule = callTimeoutRule("TokenStoreConfig.CallTimeout", defaultTokenStoreCallTimeout)

var tokenStoreMaximumClockSkewRule = bound.Rule[time.Duration]{
    Name:    "TokenStoreConfig.MaximumClockSkew",
    Default: defaultTokenStoreMaximumClockSkew,
    Minimum: 0,
}

type resolvedTokenStore struct {
    prefix             string
    scanCount          int
    callTimeout        time.Duration
    clock              clockcontract.Clock
    maximumClockSkew   time.Duration
    maxIdentifierBytes int

    /* 0 is unlimited */
    maxDeviceGenerations int
}

func resolveTokenStoreConfig(config TokenStoreConfig) (resolvedTokenStore, error) {
    /* only the refusal is taken here: an absent clock stays absent so the module can hand the container's */
    if _, clockErr := melodyclock.ResolveOptionalClock(config.Clock, "rueidis token store", "TokenStoreConfig.Clock"); nil != clockErr {
        return resolvedTokenStore{}, clockErr
    }

    scanCount, scanCountErr := bound.Resolve(config.ScanCount, tokenStoreScanCountRule)
    if nil != scanCountErr {
        return resolvedTokenStore{}, scanCountErr
    }

    callTimeout, callTimeoutErr := bound.Resolve(config.CallTimeout, tokenStoreCallTimeoutRule)
    if nil != callTimeoutErr {
        return resolvedTokenStore{}, callTimeoutErr
    }

    maximumClockSkew, maximumClockSkewErr := bound.Resolve(config.MaximumClockSkew, tokenStoreMaximumClockSkewRule)
    if nil != maximumClockSkewErr {
        return resolvedTokenStore{}, maximumClockSkewErr
    }

    maxIdentifierBytes, maxIdentifierBytesErr := bound.Resolve(config.MaxIdentifierBytes, tokenStoreMaxIdentifierBytesRule)
    if nil != maxIdentifierBytesErr {
        return resolvedTokenStore{}, maxIdentifierBytesErr
    }

    maxDeviceGenerations, maxDeviceGenerationsErr := bound.Resolve(config.MaxDeviceGenerations, tokenStoreMaxDeviceGenerationsRule)
    if nil != maxDeviceGenerationsErr {
        return resolvedTokenStore{}, maxDeviceGenerationsErr
    }

    /* empty is the connection's default, filled at construction */
    prefix := config.Prefix

    return resolvedTokenStore{
        prefix:             prefix,
        scanCount:          scanCount.Value,
        callTimeout:        callTimeout.Value,
        clock:              config.Clock,
        maximumClockSkew:   maximumClockSkew.Value,
        maxIdentifierBytes: maxIdentifierBytes.Value,

        maxDeviceGenerations: maxDeviceGenerations.Value,
    }, nil
}

/* NewTokenStore resolves the configuration once; a nil connection or a limit outside its rule panics naming it. */
func NewTokenStore(connection *Connection, config TokenStoreConfig) *RedisTokenStore {
    refuseNilConnection(connection)

    resolved, resolveErr := resolveTokenStoreConfig(config)
    if nil != resolveErr {
        exception.Panic(exception.FromError(resolveErr))
    }

    return newTokenStoreFromResolved(connection, resolved)
}

func newTokenStoreFromResolved(connection *Connection, resolved resolvedTokenStore) *RedisTokenStore {
    prefix := resolved.prefix
    if "" == prefix {
        prefix = connection.namespacedName(tokenStorePrefixSuffix)
    }

    clockInstance := resolved.clock
    if nil == clockInstance {
        clockInstance = melodyclock.NewSystemClock()
    }

    return &RedisTokenStore{
        connection:         connection,
        prefix:             prefix,
        scanCount:          resolved.scanCount,
        clock:              clockInstance,
        maximumClockSkew:   resolved.maximumClockSkew,
        callTimeout:        resolved.callTimeout,
        maxIdentifierBytes: resolved.maxIdentifierBytes,

        maxDeviceGenerations: resolved.maxDeviceGenerations,
    }
}

/* RedisTokenStore holds the connection and the settings of the store — the key prefix, the scan batch, the clock, the skew bound and the per-call timeout — all fixed at construction. The tokens and the revocation generations live in redis, so one store serves concurrent callers without a lock. */
type RedisTokenStore struct {
    connection         *Connection
    prefix             string
    scanCount          int
    clock              clockcontract.Clock
    maximumClockSkew   time.Duration
    callTimeout        time.Duration
    maxIdentifierBytes int

    maxDeviceGenerations int
}

func (instance *RedisTokenStore) runtimeCallContext(parentContext context.Context) (context.Context, context.CancelFunc) {
    return context.WithTimeout(parentContext, instance.callTimeout)
}

/* a nil call context and a nil cause are a call refused before its round trip because the caller's context had already ended; the caller's own end stays marked, and past it only a store that could not answer is, as storeCouldNotAnswer tells it */
func (instance *RedisTokenStore) storeFailure(message string, errorContext map[string]any, parentContext context.Context, callContext context.Context, cause error) error {
    if nil == errorContext {
        errorContext = map[string]any{}
    }

    parentErr := parentContext.Err()
    if nil == parentErr && true == deadlinePassed(parentContext) {
        parentErr = context.DeadlineExceeded
    }

    if nil != parentErr {
        if nil == cause {
            cause = parentErr
        } else if false == exception.ChainIs(cause, parentErr) {
            cause = fmt.Errorf("%w: %w", parentErr, cause)
        }

        return exception.NewError(message, errorContext, exception.MarkInfrastructureFailure(cause))
    }

    if nil != callContext && true == deadlinePassed(callContext) && true == exception.ChainIs(cause, context.DeadlineExceeded) {
        errorContext["bound"] = tokenStoreCallTimeoutRule.Name

        return exception.NewError(message, errorContext, exception.MarkInfrastructureFailure(cause))
    }

    if false == storeCouldNotAnswer(parentContext, instance.connection, cause) {
        return exception.NewError(message, errorContext, cause)
    }

    return exception.NewError(message, errorContext, exception.MarkInfrastructureFailure(cause))
}

/* the store can answer a deadline a moment before the context records it, and a call context is read after its cancel */
func deadlinePassed(ctx context.Context) bool {
    deadline, hasDeadline := ctx.Deadline()

    return true == hasDeadline && false == time.Now().Before(deadline)
}

/* Put stores the token under the ttl, read against the contract's TokenTtlRule: an absent ttl and one under a second are refused naming the ttl, since the likeliest caller of a lapsed one computed a remaining lifetime that already elapsed, and unlimited stores it with no expiry. The user and the device identifiers must be valid UTF-8. The token is keyed by its SHA-256 digest, which an unkeyed hash makes safe only for a token of at least 128 bits of entropy: a guessable token is found from its digest by whoever reads the keyspace. */
func (instance *RedisTokenStore) Put(
    runtimeInstance containercontract.Runtime,
    tokenString string,
    claims securitycontract.Claims,
    ttl bound.Duration,
) error {
    if runtimeErr := containercontract.RefuseNilRuntime(runtimeInstance, "rueidis.RedisTokenStore.Put"); nil != runtimeErr {
        return runtimeErr
    }

    expiry, err := securitycontract.ResolveTokenTtl(ttl)
    if nil != err {
        return err
    }

    return instance.put(runtimeInstance, tokenString, claims, expiry)
}

func (instance *RedisTokenStore) Delete(runtimeInstance containercontract.Runtime, tokenString string) error {
    if runtimeErr := containercontract.RefuseNilRuntime(runtimeInstance, "rueidis.RedisTokenStore.Delete"); nil != runtimeErr {
        return runtimeErr
    }

    parentContext := runtimeInstance.Context()
    if nil != parentContext.Err() {
        return instance.storeFailure("redis token store delete failed", nil, parentContext, nil, nil)
    }

    callContext, cancel := instance.runtimeCallContext(parentContext)
    defer cancel()

    client, clientErr := instance.connection.clientWithContext(callContext)
    if nil != clientErr {
        return instance.storeFailure("redis token store delete failed", nil, parentContext, callContext, clientErr)
    }

    result := tokenDeleteScript.Exec(
        callContext,
        client,
        []string{instance.tokenKey(tokenString)},
        []string{instance.userKeyPrefix()},
    )
    if resultErr := result.Error(); nil != resultErr {
        return instance.storeFailure("redis token store delete failed", nil, parentContext, callContext, resultErr)
    }

    return nil
}

/* DeleteByUser reclaims what a revocation made unusable; it is not the revocation itself. SSCAN may miss a member added while the walk runs, so a token issued during the call survives it — RevokeAll is what ends a user's sessions. A walk the store or the caller's context cut answers what it removed before beside the error. */
func (instance *RedisTokenStore) DeleteByUser(runtimeInstance containercontract.Runtime, userIdentifier string) (int, error) {
    if runtimeErr := containercontract.RefuseNilRuntime(runtimeInstance, "rueidis.RedisTokenStore.DeleteByUser"); nil != runtimeErr {
        return 0, runtimeErr
    }

    if utf8Err := refuseNonUtf8UserIdentifier(userIdentifier); nil != utf8Err {
        return 0, utf8Err
    }

    parentContext := runtimeInstance.Context()
    indexKey := instance.userKey(userIdentifier)

    /* a lazy dial is waited for within the call timeout */
    dialContext, dialCancel := instance.runtimeCallContext(parentContext)
    client, clientErr := instance.connection.clientWithContext(dialContext)
    dialCancel()
    if nil != clientErr {
        return 0, instance.storeFailure("redis token store delete by user scan failed", map[string]any{"userLength": len(userIdentifier)}, parentContext, dialContext, clientErr)
    }

    removed := 0
    cursor := uint64(0)

    for {
        if nil != parentContext.Err() {
            return removed, instance.storeFailure("redis token store delete by user scan failed", map[string]any{"userLength": len(userIdentifier)}, parentContext, nil, nil)
        }

        scanContext, scanCancel := instance.runtimeCallContext(parentContext)
        scan, scanErr := client.Do(
            scanContext,
            client.B().Sscan().Key(indexKey).Cursor(cursor).Count(int64(instance.scanCount)).Build(),
        ).AsScanEntry()
        scanCancel()
        if nil != scanErr {
            return removed, instance.storeFailure("redis token store delete by user scan failed", map[string]any{"userLength": len(userIdentifier)}, parentContext, scanContext, scanErr)
        }

        for offset := 0; offset < len(scan.Elements); offset += instance.scanCount {
            limit := offset + instance.scanCount
            if len(scan.Elements) < limit {
                limit = len(scan.Elements)
            }

            batchRemoved, batchErr := instance.deleteTokenBatch(parentContext, client, indexKey, userIdentifier, scan.Elements[offset:limit])
            removed += batchRemoved
            if nil != batchErr {
                return removed, batchErr
            }
        }

        cursor = scan.Cursor
        if 0 == cursor {
            break
        }
    }

    return removed, nil
}

func (instance *RedisTokenStore) deleteTokenBatch(parentContext context.Context, client rueidis.Client, indexKey string, userIdentifier string, members []string) (int, error) {
    if nil != parentContext.Err() {
        return 0, instance.storeFailure("redis token store delete by user failed", map[string]any{"userLength": len(userIdentifier)}, parentContext, nil, nil)
    }

    keys := make([]string, 0, len(members)+1)
    keys = append(keys, indexKey)
    keys = append(keys, members...)

    callContext, cancel := instance.runtimeCallContext(parentContext)
    defer cancel()

    result := tokenDeleteByUserScript.Exec(callContext, client, keys, []string{userIdentifier})

    removed, resultErr := result.AsInt64()
    if nil != resultErr {
        return 0, instance.storeFailure("redis token store delete by user failed", map[string]any{"userLength": len(userIdentifier)}, parentContext, callContext, resultErr)
    }

    return int(removed), nil
}

/* PurgeExpired drops the index entries of tokens that already expired, walking every user's index set in bounded batches. A set's own expiry bounds only a set whose members all died, since an account that keeps logging in keeps raising its deadline. The outer SCAN finds the user sets, walked one at a time, and each set is pruned by its own SSCAN, the results sliced to the batch size since the count is a hint, each slice tested by one purge script under DeleteByUser's bound, so no script's hold on the server depends on the largest account; the script drops only the members whose token is gone, a live token keeping its entry. Pruning while scanning is what SSCAN tolerates: a present member is returned at least once, and a re-visit is harmless. A walk the store or the caller's context cut answers what it pruned before beside the error. */
func (instance *RedisTokenStore) PurgeExpired(runtimeInstance containercontract.Runtime) (int, error) {
    if runtimeErr := containercontract.RefuseNilRuntime(runtimeInstance, "rueidis.RedisTokenStore.PurgeExpired"); nil != runtimeErr {
        return 0, runtimeErr
    }

    parentContext := runtimeInstance.Context()
    if nil != parentContext.Err() {
        return 0, instance.storeFailure("redis token store purge scan failed", nil, parentContext, nil, nil)
    }

    /* a lazy dial is waited for within the call timeout */
    dialContext, dialCancel := instance.runtimeCallContext(parentContext)
    client, clientErr := instance.connection.clientWithContext(dialContext)
    dialCancel()
    if nil != clientErr {
        return 0, instance.storeFailure("redis token store purge scan failed", nil, parentContext, dialContext, clientErr)
    }

    pruned := 0
    pattern := escapeRedisGlobMeta(instance.userKeyPrefix()) + "*"

    /* a keyless SCAN on a cluster client lands on an arbitrary node, so each node is walked on its own cursor */
    for _, node := range client.Nodes() {
        cursor := uint64(0)

        for {
            if nil != parentContext.Err() {
                return pruned, instance.storeFailure("redis token store purge scan failed", nil, parentContext, nil, nil)
            }

            scanContext, scanCancel := instance.runtimeCallContext(parentContext)
            scan, scanErr := node.Do(
                scanContext,
                node.B().Scan().Cursor(cursor).Match(pattern).Count(int64(instance.scanCount)).Build(),
            ).AsScanEntry()
            scanCancel()
            if nil != scanErr {
                return pruned, instance.storeFailure("redis token store purge scan failed", nil, parentContext, scanContext, scanErr)
            }

            for _, setKey := range scan.Elements {
                setPruned, setErr := instance.purgeUserIndex(parentContext, client, setKey)
                pruned += setPruned
                if nil != setErr {
                    return pruned, setErr
                }
            }

            cursor = scan.Cursor
            if 0 == cursor {
                break
            }
        }
    }

    return pruned, nil
}

func (instance *RedisTokenStore) purgeUserIndex(parentContext context.Context, client rueidis.Client, indexKey string) (int, error) {
    pruned := 0
    cursor := uint64(0)

    for {
        if nil != parentContext.Err() {
            return pruned, instance.storeFailure("redis token store purge member scan failed", instance.userIndexContext(indexKey), parentContext, nil, nil)
        }

        scanContext, scanCancel := instance.runtimeCallContext(parentContext)
        scan, scanErr := client.Do(
            scanContext,
            client.B().Sscan().Key(indexKey).Cursor(cursor).Count(int64(instance.scanCount)).Build(),
        ).AsScanEntry()
        scanCancel()
        if nil != scanErr {
            return pruned, instance.storeFailure("redis token store purge member scan failed", instance.userIndexContext(indexKey), parentContext, scanContext, scanErr)
        }

        for offset := 0; offset < len(scan.Elements); offset += instance.scanCount {
            limit := offset + instance.scanCount
            if len(scan.Elements) < limit {
                limit = len(scan.Elements)
            }

            batchPruned, batchErr := instance.pruneTokenBatch(parentContext, client, indexKey, scan.Elements[offset:limit])
            pruned += batchPruned
            if nil != batchErr {
                return pruned, batchErr
            }
        }

        cursor = scan.Cursor
        if 0 == cursor {
            break
        }
    }

    return pruned, nil
}

func (instance *RedisTokenStore) pruneTokenBatch(parentContext context.Context, client rueidis.Client, indexKey string, members []string) (int, error) {
    if nil != parentContext.Err() {
        return 0, instance.storeFailure("redis token store purge failed", instance.userIndexContext(indexKey), parentContext, nil, nil)
    }

    keys := make([]string, 0, len(members)+1)
    keys = append(keys, indexKey)
    keys = append(keys, members...)

    callContext, cancel := instance.runtimeCallContext(parentContext)
    defer cancel()

    result := tokenPurgeUserScript.Exec(callContext, client, keys, nil)

    pruned, resultErr := result.AsInt64()
    if nil != resultErr {
        return 0, instance.storeFailure("redis token store purge failed", instance.userIndexContext(indexKey), parentContext, callContext, resultErr)
    }

    return int(pruned), nil
}

func (instance *RedisTokenStore) Lookup(
    runtimeInstance containercontract.Runtime,
    tokenString string,
) (securitycontract.Claims, bool, error) {
    if runtimeErr := containercontract.RefuseNilRuntime(runtimeInstance, "rueidis.RedisTokenStore.Lookup"); nil != runtimeErr {
        return securitycontract.Claims{}, false, runtimeErr
    }

    parentContext := runtimeInstance.Context()
    if nil != parentContext.Err() {
        return securitycontract.Claims{}, false, instance.storeFailure("redis token store lookup failed", nil, parentContext, nil, nil)
    }

    callContext, cancel := instance.runtimeCallContext(parentContext)
    defer cancel()

    client, clientErr := instance.connection.clientWithContext(callContext)
    if nil != clientErr {
        return securitycontract.Claims{}, false, instance.storeFailure("redis token store lookup failed", nil, parentContext, callContext, clientErr)
    }

    values, lookupErr := tokenLookupScript.Exec(
        callContext,
        client,
        []string{instance.tokenKey(tokenString)},
        []string{instance.generationKeyPrefix(), revocationDeviceFieldPrefix},
    ).ToArray()

    if nil != lookupErr {
        return securitycontract.Claims{}, false, instance.storeFailure("redis token store lookup failed", nil, parentContext, callContext, lookupErr)
    }

    if 0 == len(values) {
        return securitycontract.Claims{}, false, nil
    }

    /* an entry of another shape, or one carrying no generation, is refused as revoked: it was not written by this store's Put */
    if 7 != len(values) {
        return securitycontract.Claims{}, false, nil
    }

    payload, payloadErr := values[0].ToString()
    if nil != payloadErr {
        return securitycontract.Claims{}, false, exception.NewError("redis token store lookup returned no payload", nil, payloadErr)
    }

    if "" == payload {
        return securitycontract.Claims{}, false, nil
    }

    /* an entry without the format marker was written before this major, which keyed it elsewhere, or by a hand outside the store: not a token */
    claims, decodeErr := securitycontract.DecodeClaims([]byte(payload))
    if true == errors.Is(decodeErr, serializercontract.ErrFormatVersionRefused) {
        return securitycontract.Claims{}, false, nil
    }

    if nil != decodeErr {
        return securitycontract.Claims{}, false, exception.NewError("redis token store could not decode claims", nil, decodeErr)
    }

    /* stamped by the node that stored it: past the skew it is one whose clock runs too far ahead to trust */
    if true == claims.IssuedAt.After(instance.clock.Now().Add(instance.maximumClockSkew)) {
        return securitycontract.Claims{}, false, nil
    }

    stored, storedValid := generationOf(values[1], values[2])
    if false == storedValid {
        return securitycontract.Claims{}, false, nil
    }

    current, currentValid := generationOf(values[3], values[4])
    if false == currentValid {
        return securitycontract.Claims{}, false, exception.NewError("redis token store could not decode a revocation generation", map[string]any{"userLength": len(claims.UserIdentifier)}, nil)
    }

    if true == stored.RevokedBy(current) {
        return securitycontract.Claims{}, false, nil
    }

    /* a lost generation hash restarted its counters from zero, which would hand a revoked token back */
    storedIncarnation, storedIncarnationErr := values[5].ToString()
    currentIncarnation, currentIncarnationErr := values[6].ToString()
    if nil != storedIncarnationErr || nil != currentIncarnationErr || "" == storedIncarnation || storedIncarnation != currentIncarnation {
        return securitycontract.Claims{}, false, nil
    }

    return claims, true, nil
}

/* RevokeAll raises the user's generation, or the device's alone under a DeviceIdentifier, by one HINCRBY, and answers the generation it left current: every token stamped before it is revoked, and every token Put after it carries the new one. The counters never expire. */
func (instance *RedisTokenStore) RevokeAll(
    runtimeInstance containercontract.Runtime,
    userIdentifier string,
    options securitycontract.RevocationOptions,
) (securitycontract.RevocationGeneration, error) {
    if runtimeErr := containercontract.RefuseNilRuntime(runtimeInstance, "rueidis.RedisTokenStore.RevokeAll"); nil != runtimeErr {
        return securitycontract.RevocationGeneration{}, runtimeErr
    }

    if "" == userIdentifier {
        return securitycontract.RevocationGeneration{}, exception.NewError("redis token store revocation needs a user identifier", nil, nil)
    }

    if utf8Err := refuseNonUtf8UserIdentifier(userIdentifier); nil != utf8Err {
        return securitycontract.RevocationGeneration{}, utf8Err
    }

    if utf8Err := refuseNonUtf8DeviceIdentifier(options.DeviceIdentifier, revocationOptionsDeviceField); nil != utf8Err {
        return securitycontract.RevocationGeneration{}, utf8Err
    }

    if lengthErr := refuseOversizedIdentifier(userIdentifier, revocationUserArgument, instance.maxIdentifierBytes); nil != lengthErr {
        return securitycontract.RevocationGeneration{}, lengthErr
    }

    if lengthErr := refuseOversizedIdentifier(options.DeviceIdentifier, revocationOptionsDeviceField, instance.maxIdentifierBytes); nil != lengthErr {
        return securitycontract.RevocationGeneration{}, lengthErr
    }

    parentContext := runtimeInstance.Context()
    if nil != parentContext.Err() {
        return securitycontract.RevocationGeneration{}, instance.storeFailure("redis token store revoke failed", map[string]any{"userLength": len(userIdentifier)}, parentContext, nil, nil)
    }

    callContext, cancel := instance.runtimeCallContext(parentContext)
    defer cancel()

    client, clientErr := instance.connection.clientWithContext(callContext)
    if nil != clientErr {
        return securitycontract.RevocationGeneration{}, instance.storeFailure("redis token store revoke failed", map[string]any{"userLength": len(userIdentifier)}, parentContext, callContext, clientErr)
    }

    deviceField := ""
    if "" != options.DeviceIdentifier {
        deviceField = revocationField(options.DeviceIdentifier)
    }

    incarnation, incarnationErr := newGenerationIncarnation()
    if nil != incarnationErr {
        return securitycontract.RevocationGeneration{}, incarnationErr
    }

    values, resultErr := tokenRevokeAllScript.Exec(
        callContext,
        client,
        []string{instance.generationKey(userIdentifier), instance.deviceOrderKey(userIdentifier)},
        []string{revocationField(options.DeviceIdentifier), deviceField, strconv.Itoa(instance.maxDeviceGenerations), incarnation},
    ).ToArray()
    if nil != resultErr {
        return securitycontract.RevocationGeneration{}, instance.storeFailure("redis token store revoke failed", map[string]any{"userLength": len(userIdentifier)}, parentContext, callContext, resultErr)
    }

    generation, generationValid := generationAt(values, 0, 1, 2)
    if false == generationValid || "" == generation.Incarnation {
        return securitycontract.RevocationGeneration{}, exception.NewError("redis token store could not decode a revocation generation", map[string]any{"userLength": len(userIdentifier)}, nil)
    }

    return generation, nil
}

/* RevocationGeneration reads the user's counter, the device's under a DeviceIdentifier, and the hash's incarnation, creating the incarnation when the hash holds none and making the hash persistent, for an identifier a write accepts: a stateless token stamped with it is refused once the hash is lost and recreated. */
func (instance *RedisTokenStore) RevocationGeneration(
    runtimeInstance containercontract.Runtime,
    userIdentifier string,
    options securitycontract.RevocationOptions,
) (securitycontract.RevocationGeneration, error) {
    if runtimeErr := containercontract.RefuseNilRuntime(runtimeInstance, "rueidis.RedisTokenStore.RevocationGeneration"); nil != runtimeErr {
        return securitycontract.RevocationGeneration{}, runtimeErr
    }

    deviceField := ""
    if "" != options.DeviceIdentifier {
        deviceField = revocationDeviceFieldPrefix + options.DeviceIdentifier
    }

    /* an identifier Put and RevokeAll refuse is read and never written, so a read on the request path neither fails nor stores a key no write could have stored */
    writeAdmitted := "0"
    if true == instance.identifierWritable(userIdentifier) && true == instance.identifierWritable(options.DeviceIdentifier) {
        writeAdmitted = "1"
    }

    incarnation, incarnationErr := newGenerationIncarnation()
    if nil != incarnationErr {
        return securitycontract.RevocationGeneration{}, incarnationErr
    }

    parentContext := runtimeInstance.Context()
    if nil != parentContext.Err() {
        return securitycontract.RevocationGeneration{}, instance.storeFailure("redis token store revocation generation read failed", map[string]any{"userLength": len(userIdentifier)}, parentContext, nil, nil)
    }

    callContext, cancel := instance.runtimeCallContext(parentContext)
    defer cancel()

    client, clientErr := instance.connection.clientWithContext(callContext)
    if nil != clientErr {
        return securitycontract.RevocationGeneration{}, instance.storeFailure("redis token store revocation generation read failed", map[string]any{"userLength": len(userIdentifier)}, parentContext, callContext, clientErr)
    }

    values, readErr := tokenRevocationGenerationScript.Exec(
        callContext,
        client,
        []string{instance.generationKey(userIdentifier)},
        []string{incarnation, deviceField, writeAdmitted},
    ).ToArray()

    if nil != readErr {
        return securitycontract.RevocationGeneration{}, instance.storeFailure(
            "redis token store revocation generation read failed",
            map[string]any{"userLength": len(userIdentifier)},
            parentContext,
            callContext,
            readErr,
        )
    }

    generation, generationValid := generationAt(values, 0, 1, 2)
    if false == generationValid || ("1" == writeAdmitted && "" == generation.Incarnation) {
        return securitycontract.RevocationGeneration{}, exception.NewError("redis token store could not decode a revocation generation", map[string]any{"userLength": len(userIdentifier)}, nil)
    }

    return generation, nil
}

/* the identifiers Put and RevokeAll accept: valid UTF-8 within MaxIdentifierBytes */
func (instance *RedisTokenStore) identifierWritable(identifier string) bool {
    return true == utf8.ValidString(identifier) && nil == refuseOversizedIdentifier(identifier, revocationUserArgument, instance.maxIdentifierBytes)
}

func revocationField(deviceIdentifier string) string {
    if "" == deviceIdentifier {
        return revocationUserField
    }

    return revocationDeviceFieldPrefix + deviceIdentifier
}

/* a field the hash does not hold, a nil reply, is the counter at zero and the incarnation empty */
func generationAt(values []rueidis.RedisMessage, userIndex int, deviceIndex int, incarnationIndex int) (securitycontract.RevocationGeneration, bool) {
    user, userValid := counterAt(values, userIndex)
    device, deviceValid := counterAt(values, deviceIndex)

    incarnation := ""
    incarnationValid := true
    if incarnationIndex < len(values) && false == values[incarnationIndex].IsNil() {
        read, readErr := values[incarnationIndex].ToString()
        incarnation = read
        incarnationValid = nil == readErr
    }

    return securitycontract.RevocationGeneration{User: user, Device: device, Incarnation: incarnation}, true == userValid && true == deviceValid && true == incarnationValid
}

func counterAt(values []rueidis.RedisMessage, index int) (uint64, bool) {
    if index >= len(values) || true == values[index].IsNil() {
        return 0, true
    }

    value, valueErr := values[index].ToString()
    if nil != valueErr {
        return 0, false
    }

    return parseCounter(value)
}

func parseCounter(value string) (uint64, bool) {
    parsed, parseErr := strconv.ParseUint(value, 10, 64)
    if nil != parseErr {
        return 0, false
    }

    return parsed, true
}

/* the entry's stamped generations: an empty one, an entry that carries none, is not valid */
func generationOf(userValue rueidis.RedisMessage, deviceValue rueidis.RedisMessage) (securitycontract.RevocationGeneration, bool) {
    user, userErr := userValue.ToString()
    device, deviceErr := deviceValue.ToString()
    if nil != userErr || nil != deviceErr {
        return securitycontract.RevocationGeneration{}, false
    }

    userCounter, userValid := parseCounter(user)
    deviceCounter, deviceValid := parseCounter(device)

    return securitycontract.RevocationGeneration{User: userCounter, Device: deviceCounter}, true == userValid && true == deviceValid
}

/* json rewrites an invalid byte, so the scripts would never match a non-UTF-8 user and its tokens would stand */
func refuseNonUtf8UserIdentifier(userIdentifier string) error {
    if false == utf8.ValidString(userIdentifier) {
        return exception.NewError(
            "redis token store user identifier must be valid UTF-8",
            map[string]any{"userLength": len(userIdentifier)},
            nil,
        )
    }

    return nil
}

const (
    claimsUserField = "Claims.UserIdentifier"

    claimsDeviceField = "Claims.DeviceIdentifier"

    revocationUserArgument = "userIdentifier"

    revocationOptionsDeviceField = "RevocationOptions.DeviceIdentifier"
)

/* a maxIdentifierBytes of 0 is the unlimited bound */
func refuseOversizedIdentifier(identifier string, field string, maxIdentifierBytes int) error {
    if 0 == maxIdentifierBytes || maxIdentifierBytes >= len(identifier) {
        return nil
    }

    return exception.NewError(
        "redis token store identifier is longer than the maximum",
        map[string]any{"field": field, "identifierLength": len(identifier), "maxIdentifierBytes": maxIdentifierBytes, "limit": tokenStoreMaxIdentifierBytesRule.Name},
        nil,
    )
}

/* the lookup script reads the device from the stored json, which rewrites an invalid byte, so a device boundary written under the raw identifier would never match its tokens */
func refuseNonUtf8DeviceIdentifier(deviceIdentifier string, field string) error {
    if false == utf8.ValidString(deviceIdentifier) {
        return exception.NewError(
            "redis token store device identifier must be valid UTF-8",
            map[string]any{"deviceLength": len(deviceIdentifier), "field": field},
            nil,
        )
    }

    return nil
}

func (instance *RedisTokenStore) put(runtimeInstance containercontract.Runtime, tokenString string, claims securitycontract.Claims, ttl time.Duration) error {
    if utf8Err := refuseNonUtf8UserIdentifier(claims.UserIdentifier); nil != utf8Err {
        return utf8Err
    }

    if utf8Err := refuseNonUtf8DeviceIdentifier(claims.DeviceIdentifier, claimsDeviceField); nil != utf8Err {
        return utf8Err
    }

    if lengthErr := refuseOversizedIdentifier(claims.UserIdentifier, claimsUserField, instance.maxIdentifierBytes); nil != lengthErr {
        return lengthErr
    }

    if lengthErr := refuseOversizedIdentifier(claims.DeviceIdentifier, claimsDeviceField, instance.maxIdentifierBytes); nil != lengthErr {
        return lengthErr
    }

    /* the issue instant is stamped from the injected clock, not redis's, and serves the future check alone; the revocation generation is stamped by the script */
    claims.IssuedAt = instance.clock.Now()

    payload, marshalErr := securitycontract.EncodeClaims(claims)
    if nil != marshalErr {
        return exception.NewError("redis token store could not encode claims", map[string]any{"userLength": len(claims.UserIdentifier)}, marshalErr)
    }

    pttl := "0"
    indexPttl := "0"
    if 0 < ttl {
        tokenMilliseconds := floorPositiveMilliseconds(ttl)

        pttl = strconv.FormatInt(tokenMilliseconds, 10)
        indexPttl = strconv.FormatInt(tokenMilliseconds+tokenIndexExpiryGraceMilliseconds, 10)
    }

    parentContext := runtimeInstance.Context()
    if nil != parentContext.Err() {
        return instance.storeFailure("redis token store put failed", map[string]any{"userLength": len(claims.UserIdentifier)}, parentContext, nil, nil)
    }

    callContext, cancel := instance.runtimeCallContext(parentContext)
    defer cancel()

    client, clientErr := instance.connection.clientWithContext(callContext)
    if nil != clientErr {
        return instance.storeFailure("redis token store put failed", map[string]any{"userLength": len(claims.UserIdentifier)}, parentContext, callContext, clientErr)
    }

    incarnation, incarnationErr := newGenerationIncarnation()
    if nil != incarnationErr {
        return incarnationErr
    }

    result := tokenPutScript.Exec(
        callContext,
        client,
        []string{instance.tokenKey(tokenString), instance.generationKey(claims.UserIdentifier)},
        []string{string(payload), pttl, instance.userKeyPrefix(), claims.UserIdentifier, indexPttl, claims.DeviceIdentifier, revocationDeviceFieldPrefix, incarnation},
    )
    if resultErr := result.Error(); nil != resultErr {
        return instance.storeFailure("redis token store put failed", map[string]any{"userLength": len(claims.UserIdentifier)}, parentContext, callContext, resultErr)
    }

    return nil
}

func (instance *RedisTokenStore) keyspace() string {
    return "{" + instance.prefix + "}"
}

func (instance *RedisTokenStore) tokenKey(tokenString string) string {
    digest := sha256.Sum256([]byte(tokenString))

    return instance.keyspace() + ":token:" + hex.EncodeToString(digest[:])
}

func (instance *RedisTokenStore) userKey(userIdentifier string) string {
    return instance.keyspace() + ":user:" + userIdentifier
}

/* the user's index key carries the raw identifier, so a failure names its length alone, as every other door does */
func (instance *RedisTokenStore) userIndexContext(indexKey string) map[string]any {
    return map[string]any{"userLength": len(strings.TrimPrefix(indexKey, instance.userKeyPrefix()))}
}

func (instance *RedisTokenStore) userKeyPrefix() string {
    return instance.keyspace() + ":user:"
}

func (instance *RedisTokenStore) generationKey(userIdentifier string) string {
    return instance.keyspace() + ":generation:" + userIdentifier
}

func (instance *RedisTokenStore) generationKeyPrefix() string {
    return instance.keyspace() + ":generation:"
}

/* the devices set orders a user's device counters by their last raise, so the bound drops the oldest */
func (instance *RedisTokenStore) deviceOrderKey(userIdentifier string) string {
    return instance.keyspace() + ":devices:" + userIdentifier
}

/* an incarnation is created with a generation hash and only offered to the script, which keeps the one the hash already holds */
func newGenerationIncarnation() (string, error) {
    randomBytes := make([]byte, 16)
    if _, randomErr := rand.Read(randomBytes); nil != randomErr {
        return "", exception.NewError("redis token store could not draw a generation incarnation", nil, randomErr)
    }

    return hex.EncodeToString(randomBytes), nil
}

var _ securitycontract.RevocableTokenStore = (*RedisTokenStore)(nil)
var _ securitycontract.GenerationRevocableTokenStore = (*RedisTokenStore)(nil)
