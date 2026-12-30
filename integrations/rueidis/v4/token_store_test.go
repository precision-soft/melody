package rueidis

import (
    "context"
    "errors"
    "fmt"
    "strconv"
    "strings"
    "sync/atomic"
    "testing"
    "time"

    "github.com/precision-soft/melody/v4/bound"
    melodyclock "github.com/precision-soft/melody/v4/clock"
    clockcontract "github.com/precision-soft/melody/v4/clock/contract"
    "github.com/precision-soft/melody/v4/container"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/container/runtime"
    "github.com/precision-soft/melody/v4/exception"
    melodysecurity "github.com/precision-soft/melody/v4/security"
    securitycontract "github.com/precision-soft/melody/v4/security/contract"
    "github.com/precision-soft/melody/v4/security/tokenstoretest"
    redisclient "github.com/redis/rueidis"

    "github.com/precision-soft/melody/integrations/rueidis/v4/internal/redisglob"
    "github.com/precision-soft/melody/integrations/rueidis/v4/internal/redisnode"
    "github.com/precision-soft/melody/integrations/rueidis/v4/internal/storefailure"
)

func TestRedisTokenStore_PutThenLookupRoundTrips(t *testing.T) {
    client := newTokenStoreClient(t)
    store := NewTokenStore(newTestConnection(client), TokenStoreConfig{KeyPrefix: "melody:token:test:roundtrip"})

    claims := securitycontract.Claims{
        UserIdentifier: "alice",
        Roles:          []string{"ROLE_USER", "ROLE_ADMIN"},
        Scope:          map[string]any{"tenant": "acme"},
        Attributes:     map[string]any{"name": "Alice"},
    }

    store.Put(newTokenStoreRuntime(), "token-roundtrip", claims, bound.UnlimitedDuration())
    defer store.Delete(newTokenStoreRuntime(), "token-roundtrip")

    found, exists, lookupErr := store.Lookup(newTokenStoreRuntime(), "token-roundtrip")
    if nil != lookupErr {
        t.Fatalf("lookup: %v", lookupErr)
    }

    if false == exists {
        t.Fatalf("expected the token to be found")
    }

    if "alice" != found.UserIdentifier || 2 != len(found.Roles) {
        t.Fatalf("unexpected claims: %+v", found)
    }

    if "acme" != found.Scope["tenant"] || "Alice" != found.Attributes["name"] {
        t.Fatalf("scope/attributes did not round-trip: %+v", found)
    }
}

func TestRedisTokenStore_LookupMissingReturnsFalse(t *testing.T) {
    client := newTokenStoreClient(t)
    store := NewTokenStore(newTestConnection(client), TokenStoreConfig{KeyPrefix: "melody:token:test:missing"})

    _, exists, lookupErr := store.Lookup(newTokenStoreRuntime(), "absent")
    if nil != lookupErr {
        t.Fatalf("lookup: %v", lookupErr)
    }

    if true == exists {
        t.Fatalf("expected an unknown token to be absent")
    }
}

func TestRedisTokenStore_PutWithATtlExpires(t *testing.T) {
    client := newTokenStoreClient(t)
    store := NewTokenStore(newTestConnection(client), TokenStoreConfig{KeyPrefix: "melody:token:test:ttl"})

    store.Put(newTokenStoreRuntime(), "token-ttl", securitycontract.Claims{UserIdentifier: "bob"}, bound.Of(time.Second))

    time.Sleep(1150 * time.Millisecond)

    _, exists, lookupErr := store.Lookup(newTokenStoreRuntime(), "token-ttl")
    if nil != lookupErr {
        t.Fatalf("lookup: %v", lookupErr)
    }

    if true == exists {
        t.Fatalf("expected the token to have expired")
    }
}

func TestRedisTokenStore_ZeroTtlDoesNotExpire(t *testing.T) {
    client := newTokenStoreClient(t)
    store := NewTokenStore(newTestConnection(client), TokenStoreConfig{KeyPrefix: "melody:token:test:noexpiry"})

    store.Put(newTokenStoreRuntime(), "token-noexpiry", securitycontract.Claims{UserIdentifier: "carol"}, bound.UnlimitedDuration())
    defer store.Delete(newTokenStoreRuntime(), "token-noexpiry")

    time.Sleep(150 * time.Millisecond)

    _, exists, lookupErr := store.Lookup(newTokenStoreRuntime(), "token-noexpiry")
    if nil != lookupErr {
        t.Fatalf("lookup: %v", lookupErr)
    }

    if false == exists {
        t.Fatalf("expected a token without ttl to persist")
    }
}

func TestRedisTokenStore_DeleteRemovesTokenAndIndex(t *testing.T) {
    client := newTokenStoreClient(t)
    store := NewTokenStore(newTestConnection(client), TokenStoreConfig{KeyPrefix: "melody:token:test:delete"})

    store.Put(newTokenStoreRuntime(), "token-delete", securitycontract.Claims{UserIdentifier: "dave"}, bound.UnlimitedDuration())
    store.Delete(newTokenStoreRuntime(), "token-delete")

    _, exists, lookupErr := store.Lookup(newTokenStoreRuntime(), "token-delete")
    if nil != lookupErr {
        t.Fatalf("lookup: %v", lookupErr)
    }

    if true == exists {
        t.Fatalf("expected the deleted token to be gone")
    }

    if 0 != mustDeleteByUser(t, store, "dave") {
        t.Fatalf("expected the index member to have been removed by delete")
    }
}

func TestRedisTokenStore_PutReindexesOnUserChange(t *testing.T) {
    client := newTokenStoreClient(t)
    store := NewTokenStore(newTestConnection(client), TokenStoreConfig{KeyPrefix: "melody:token:test:reindex"})

    store.Put(newTokenStoreRuntime(), "token-shared", securitycontract.Claims{UserIdentifier: "userA"}, bound.UnlimitedDuration())
    store.Put(newTokenStoreRuntime(), "token-shared", securitycontract.Claims{UserIdentifier: "userB"}, bound.UnlimitedDuration())
    defer store.Delete(newTokenStoreRuntime(), "token-shared")

    if 0 != mustDeleteByUser(t, store, "userA") {
        t.Fatalf("expected userA to no longer index the re-issued token")
    }

    found, exists, lookupErr := store.Lookup(newTokenStoreRuntime(), "token-shared")
    if nil != lookupErr || false == exists || "userB" != found.UserIdentifier {
        t.Fatalf("expected the token to resolve to userB: %+v %v %v", found, exists, lookupErr)
    }
}

func TestRedisTokenStore_DeleteByUserCountsAndClears(t *testing.T) {
    client := newTokenStoreClient(t)
    store := NewTokenStore(newTestConnection(client), TokenStoreConfig{KeyPrefix: "melody:token:test:deleteuser"})

    store.Put(newTokenStoreRuntime(), "token-1", securitycontract.Claims{UserIdentifier: "erin"}, bound.UnlimitedDuration())
    store.Put(newTokenStoreRuntime(), "token-2", securitycontract.Claims{UserIdentifier: "erin"}, bound.UnlimitedDuration())
    store.Put(newTokenStoreRuntime(), "token-3", securitycontract.Claims{UserIdentifier: "erin"}, bound.UnlimitedDuration())

    if removed, _ := store.DeleteByUser(newTokenStoreRuntime(), "erin"); 3 != removed {
        t.Fatalf("expected 3 tokens removed, got %d", removed)
    }

    for _, tokenString := range []string{"token-1", "token-2", "token-3"} {
        _, exists, _ := store.Lookup(newTokenStoreRuntime(), tokenString)
        if true == exists {
            t.Fatalf("expected %s to be revoked", tokenString)
        }
    }

    if 0 != mustDeleteByUser(t, store, "erin") {
        t.Fatalf("expected the user set to be cleared")
    }
}

func TestRedisTokenStore_DeleteByUserSkipsExpiredMembers(t *testing.T) {
    client := newTokenStoreClient(t)
    store := NewTokenStore(newTestConnection(client), TokenStoreConfig{KeyPrefix: "melody:token:test:expiredmember"})

    store.Put(newTokenStoreRuntime(), "token-live", securitycontract.Claims{UserIdentifier: "frank"}, bound.UnlimitedDuration())
    store.Put(newTokenStoreRuntime(), "token-expiring", securitycontract.Claims{UserIdentifier: "frank"}, bound.Of(time.Second))

    time.Sleep(1150 * time.Millisecond)

    if removed, _ := store.DeleteByUser(newTokenStoreRuntime(), "frank"); 1 != removed {
        t.Fatalf("expected only the live token counted, got %d", removed)
    }
}

func TestRedisTokenStore_PurgeExpiredPrunesStaleMembers(t *testing.T) {
    client := newTokenStoreClient(t)
    store := NewTokenStore(newTestConnection(client), TokenStoreConfig{KeyPrefix: "melody:token:test:purge"})

    store.Put(newTokenStoreRuntime(), "token-stale", securitycontract.Claims{UserIdentifier: "grace"}, bound.Of(time.Second))

    time.Sleep(1150 * time.Millisecond)

    if pruned, _ := store.PurgeExpired(newTokenStoreRuntime()); 1 > pruned {
        t.Fatalf("expected at least one stale index member pruned, got %d", pruned)
    }

    if 0 != mustDeleteByUser(t, store, "grace") {
        t.Fatalf("expected the user set to have been dropped by purge")
    }
}

func TestRedisTokenStore_DeleteByUserDoesNotRevokeReissuedTokenOfAnotherUser(t *testing.T) {
    client := newTokenStoreClient(t)
    store := NewTokenStore(newTestConnection(client), TokenStoreConfig{KeyPrefix: "melody:token:test:staleindex"})

    store.Put(newTokenStoreRuntime(), "reused-token", securitycontract.Claims{UserIdentifier: "userA"}, bound.Of(time.Second))

    time.Sleep(1150 * time.Millisecond)

    store.Put(newTokenStoreRuntime(), "reused-token", securitycontract.Claims{UserIdentifier: "userB"}, bound.UnlimitedDuration())
    defer store.Delete(newTokenStoreRuntime(), "reused-token")

    store.PurgeExpired(newTokenStoreRuntime())

    if removed, _ := store.DeleteByUser(newTokenStoreRuntime(), "userA"); 0 != removed {
        t.Fatalf("expected userA to own no live token (its token expired before being re-issued to userB), got removed=%d", removed)
    }

    found, exists, lookupErr := store.Lookup(newTokenStoreRuntime(), "reused-token")
    if nil != lookupErr || false == exists || "userB" != found.UserIdentifier {
        t.Fatalf("expected userB's live token to survive DeleteByUser(userA): %+v %v %v", found, exists, lookupErr)
    }
}

var _ securitycontract.RevocableTokenStore = (*TokenStore)(nil)

func hashTagOf(key string) string {
    start := strings.Index(key, "{")
    if -1 == start {
        return ""
    }

    end := strings.Index(key[start+1:], "}")
    if -1 == end {
        return ""
    }

    return key[start+1 : start+1+end]
}

func TestTokenStoreKeysShareHashTagForClusterColocation(t *testing.T) {
    store := &TokenStore{prefix: "melody:token"}

    tokenTag := hashTagOf(store.tokenKey("abc"))
    userTag := hashTagOf(store.userKey("alice"))
    userPrefixTag := hashTagOf(store.userKeyPrefix())
    generationTag := hashTagOf(store.generationKey("alice"))
    generationPrefixTag := hashTagOf(store.generationKeyPrefix())

    if "" == tokenTag {
        t.Fatalf("expected the token key to carry a hash tag, got %q", store.tokenKey("abc"))
    }

    if tokenTag != userTag || tokenTag != userPrefixTag || tokenTag != generationTag || tokenTag != generationPrefixTag {
        t.Fatalf(
            "expected every token-store key to share one hash tag for cluster co-location, got token=%q user=%q userPrefix=%q generation=%q generationPrefix=%q",
            tokenTag,
            userTag,
            userPrefixTag,
            generationTag,
            generationPrefixTag,
        )
    }
}

func TestNewTokenStore_KeepsAConfiguredScanCount(t *testing.T) {
    store := NewTokenStore(newTestConnection(&stubClient{}), TokenStoreConfig{ScanCount: bound.Of(512)})

    if 512 != store.scanCount {
        t.Fatalf("expected scan count 512, got %d", store.scanCount)
    }
}

func TestNewTokenStore_AnEmptyPrefixIsTheDefault(t *testing.T) {
    if store := NewTokenStore(newTestConnection(&stubClient{}), TokenStoreConfig{}); "melody:token" != store.prefix {
        t.Fatalf("expected the default prefix, got %q", store.prefix)
    }

    if store := NewTokenStore(newTestConnection(&stubClient{}), TokenStoreConfig{KeyPrefix: "app:token"}); "app:token" != store.prefix {
        t.Fatalf("expected the configured prefix, got %q", store.prefix)
    }
}

func TestNewTokenStore_DefaultScanCount(t *testing.T) {
    client := newTokenStoreClient(t)
    store := NewTokenStore(newTestConnection(client), TokenStoreConfig{})

    if defaultTokenStoreScanCount != store.scanCount {
        t.Fatalf("expected default scan count %d, got %d", defaultTokenStoreScanCount, store.scanCount)
    }
}

func TestNewTokenStore_ScanCountOverride(t *testing.T) {
    client := newTokenStoreClient(t)
    store := NewTokenStore(newTestConnection(client), TokenStoreConfig{ScanCount: bound.Of(512)})

    if 512 != store.scanCount {
        t.Fatalf("expected overridden scan count 512, got %d", store.scanCount)
    }
}

func tokenStorePttl(t *testing.T, client redisclient.Client, key string) int64 {
    t.Helper()

    pttl, pttlErr := client.Do(context.Background(), client.B().Pttl().Key(key).Build()).AsInt64()
    if nil != pttlErr {
        t.Fatalf("pttl %q: %v", key, pttlErr)
    }

    return pttl
}

func TestRedisTokenStore_PutGivesTheUserIndexAnExpiryThatOutlivesItsToken(t *testing.T) {
    client := newTokenStoreClient(t)
    store := NewTokenStore(newTestConnection(client), TokenStoreConfig{KeyPrefix: "melody:token:test:indexttl"})

    store.Put(newTokenStoreRuntime(), "token-indexed", securitycontract.Claims{UserIdentifier: "helen"}, bound.Of(30*time.Second))
    defer store.DeleteByUser(newTokenStoreRuntime(), "helen")

    tokenPttl := tokenStorePttl(t, client, store.tokenKey("token-indexed"))
    indexPttl := tokenStorePttl(t, client, store.userKey("helen"))

    if 0 >= indexPttl {
        t.Fatalf("expected the user index to carry an expiry, got pttl %d", indexPttl)
    }

    if indexPttl <= tokenPttl {
        t.Fatalf("expected the user index (pttl %d) to outlive its token (pttl %d), or a live token would become unrevocable", indexPttl, tokenPttl)
    }
}

func TestRedisTokenStore_PutRaisesButNeverShortensTheUserIndexExpiry(t *testing.T) {
    client := newTokenStoreClient(t)
    store := NewTokenStore(newTestConnection(client), TokenStoreConfig{KeyPrefix: "melody:token:test:indexraise"})

    store.Put(newTokenStoreRuntime(), "token-long", securitycontract.Claims{UserIdentifier: "ivan"}, bound.Of(5*time.Minute))
    defer store.DeleteByUser(newTokenStoreRuntime(), "ivan")

    afterLong := tokenStorePttl(t, client, store.userKey("ivan"))

    store.Put(newTokenStoreRuntime(), "token-short", securitycontract.Claims{UserIdentifier: "ivan"}, bound.Of(2*time.Second))

    afterShort := tokenStorePttl(t, client, store.userKey("ivan"))
    if 4*time.Minute.Milliseconds() > afterShort {
        t.Fatalf("expected the index to keep the long-lived deadline (was %d), got %d", afterLong, afterShort)
    }

    store.Put(newTokenStoreRuntime(), "token-longer", securitycontract.Claims{UserIdentifier: "ivan"}, bound.Of(30*time.Minute))

    if afterLonger := tokenStorePttl(t, client, store.userKey("ivan")); 25*time.Minute.Milliseconds() > afterLonger {
        t.Fatalf("expected a longer-lived token to raise the index deadline, got %d", afterLonger)
    }
}

func TestRedisTokenStore_NonExpiringTokenKeepsTheUserIndexPersistent(t *testing.T) {
    client := newTokenStoreClient(t)
    store := NewTokenStore(newTestConnection(client), TokenStoreConfig{KeyPrefix: "melody:token:test:indexpersist"})

    store.Put(newTokenStoreRuntime(), "token-expiring", securitycontract.Claims{UserIdentifier: "judy"}, bound.Of(10*time.Second))
    store.Put(newTokenStoreRuntime(), "token-forever", securitycontract.Claims{UserIdentifier: "judy"}, bound.UnlimitedDuration())
    defer store.DeleteByUser(newTokenStoreRuntime(), "judy")

    if indexPttl := tokenStorePttl(t, client, store.userKey("judy")); -1 != indexPttl {
        t.Fatalf("expected the index of a non-expiring token to be persistent, got pttl %d", indexPttl)
    }
}

func sscanCallCount(t *testing.T, client redisclient.Client) int64 {
    t.Helper()

    info, infoErr := client.Do(context.Background(), client.B().Info().Section("commandstats").Build()).ToString()
    if nil != infoErr {
        t.Fatalf("info commandstats: %v", infoErr)
    }

    for _, line := range strings.Split(info, "\n") {
        if false == strings.HasPrefix(line, "cmdstat_sscan:") {
            continue
        }

        for _, field := range strings.Split(strings.TrimPrefix(strings.TrimSpace(line), "cmdstat_sscan:"), ",") {
            if false == strings.HasPrefix(field, "calls=") {
                continue
            }

            calls, parseErr := strconv.ParseInt(strings.TrimPrefix(field, "calls="), 10, 64)
            if nil != parseErr {
                t.Fatalf("parse %q: %v", field, parseErr)
            }

            return calls
        }
    }

    return 0
}

func TestRedisTokenStore_DeleteByUserRevokesInBoundedBatches(t *testing.T) {
    client := newTokenStoreClient(t)
    store := NewTokenStore(newTestConnection(client), TokenStoreConfig{KeyPrefix: "melody:token:test:batched", ScanCount: bound.Of(10)})

    tokenCount := 250
    for index := 0; index < tokenCount; index++ {
        store.Put(newTokenStoreRuntime(), "batched-token-"+strconv.Itoa(index), securitycontract.Claims{UserIdentifier: "karl"}, bound.UnlimitedDuration())
    }

    store.Put(newTokenStoreRuntime(), "batched-token-other", securitycontract.Claims{UserIdentifier: "lena"}, bound.UnlimitedDuration())
    defer store.DeleteByUser(newTokenStoreRuntime(), "lena")

    before := sscanCallCount(t, client)

    removed, _ := store.DeleteByUser(newTokenStoreRuntime(), "karl")
    if tokenCount != removed {
        t.Fatalf("expected %d tokens removed, got %d", tokenCount, removed)
    }

    if calls := sscanCallCount(t, client) - before; 2 > calls {
        t.Fatalf("expected the revocation to walk the index in more than one bounded batch, got %d sscan calls", calls)
    }

    for index := 0; index < tokenCount; index++ {
        if _, exists, _ := store.Lookup(newTokenStoreRuntime(), "batched-token-"+strconv.Itoa(index)); true == exists {
            t.Fatalf("expected batched-token-%d to be revoked", index)
        }
    }

    if indexPttl := tokenStorePttl(t, client, store.userKey("karl")); -2 != indexPttl {
        t.Fatalf("expected the emptied index set to be gone, got pttl %d", indexPttl)
    }

    found, exists, lookupErr := store.Lookup(newTokenStoreRuntime(), "batched-token-other")
    if nil != lookupErr || false == exists || "lena" != found.UserIdentifier {
        t.Fatalf("expected another user's token to survive: %+v %v %v", found, exists, lookupErr)
    }
}

func TestRedisTokenStore_PurgeExpiredPrunesInBoundedBatches(t *testing.T) {
    client := newTokenStoreClient(t)
    store := NewTokenStore(newTestConnection(client), TokenStoreConfig{KeyPrefix: "melody:token:test:purgebatched", ScanCount: bound.Of(10)})

    defer store.DeleteByUser(newTokenStoreRuntime(), "mona")

    staleCount := 250
    for index := 0; index < staleCount; index++ {
        tokenString := "purge-batched-token-" + strconv.Itoa(index)

        store.Put(newTokenStoreRuntime(), tokenString, securitycontract.Claims{UserIdentifier: "mona"}, bound.UnlimitedDuration())

        if deleteErr := client.Do(
            context.Background(),
            client.B().Del().Key(store.tokenKey(tokenString)).Build(),
        ).Error(); nil != deleteErr {
            t.Fatalf("del: %v", deleteErr)
        }
    }

    store.Put(newTokenStoreRuntime(), "purge-batched-token-live", securitycontract.Claims{UserIdentifier: "mona"}, bound.UnlimitedDuration())

    before := sscanCallCount(t, client)

    if pruned, _ := store.PurgeExpired(newTokenStoreRuntime()); staleCount != pruned {
        t.Fatalf("expected %d stale index members pruned, got %d", staleCount, pruned)
    }

    if calls := sscanCallCount(t, client) - before; 2 > calls {
        t.Fatalf("expected the purge to walk the index in more than one bounded batch, got %d sscan calls", calls)
    }

    if members := tokenStoreCardinality(t, client, store.userKey("mona")); 1 != members {
        t.Fatalf("expected only the live token left in the index, got %d members", members)
    }

    found, exists, lookupErr := store.Lookup(newTokenStoreRuntime(), "purge-batched-token-live")
    if nil != lookupErr || false == exists || "mona" != found.UserIdentifier {
        t.Fatalf("expected the live token to survive the purge: %+v %v %v", found, exists, lookupErr)
    }
}

func tokenStoreCardinality(t *testing.T, client redisclient.Client, key string) int64 {
    t.Helper()

    cardinality, cardinalityErr := client.Do(context.Background(), client.B().Scard().Key(key).Build()).AsInt64()
    if nil != cardinalityErr {
        t.Fatalf("scard %q: %v", key, cardinalityErr)
    }

    return cardinality
}

func tokenStoreKeyExists(t *testing.T, client redisclient.Client, key string) bool {
    t.Helper()

    exists, existsErr := client.Do(context.Background(), client.B().Exists().Key(key).Build()).AsInt64()
    if nil != existsErr {
        t.Fatalf("exists %q: %v", key, existsErr)
    }

    return 1 == exists
}

func TestRedisTokenStore_PutStampsTheIssueInstantFromTheInjectedClock(t *testing.T) {
    client := newTokenStoreClient(t)
    frozen := melodyclock.NewFrozenClock(time.Unix(1_700_000_000, 0))
    store := NewTokenStore(newTestConnection(client), TokenStoreConfig{KeyPrefix: "melody:token:test:revokestamp", Clock: frozen})
    runtimeInstance := newTokenStoreRuntime()

    stale := time.Unix(1_600_000_000, 0)
    store.Put(newTokenStoreRuntime(), "token-stamped", securitycontract.Claims{UserIdentifier: "vera", IssuedAt: stale}, bound.UnlimitedDuration())
    defer store.DeleteByUser(newTokenStoreRuntime(), "vera")
    defer client.Do(context.Background(), client.B().Del().Key(store.generationKey("vera")).Build())

    claims, found, lookupErr := store.Lookup(runtimeInstance, "token-stamped")
    if false == found || nil != lookupErr {
        t.Fatalf("lookup: found=%v err=%v", found, lookupErr)
    }

    if false == claims.IssuedAt.Equal(frozen.Now()) {
        t.Fatalf("expected the store's clock to stamp %v, got %v", frozen.Now(), claims.IssuedAt)
    }
}

func TestRedisTokenStore_LookupReportsACorruptPayloadRatherThanFailingTheScript(t *testing.T) {
    client := newTokenStoreClient(t)
    store := NewTokenStore(newTestConnection(client), TokenStoreConfig{KeyPrefix: "melody:token:test:revokecorrupt"})
    runtimeInstance := newTokenStoreRuntime()

    tokenKey := store.tokenKey("token-corrupt")
    defer client.Do(context.Background(), client.B().Del().Key(tokenKey).Build())

    if setErr := client.Do(context.Background(), plantTokenHash(client, tokenKey, "not json at all", "u")).Error(); nil != setErr {
        t.Fatalf("planting the corrupt payload: %v", setErr)
    }

    _, found, lookupErr := store.Lookup(runtimeInstance, "token-corrupt")
    if true == found {
        t.Fatalf("a corrupt payload resolved")
    }

    if nil == lookupErr || false == strings.Contains(lookupErr.Error(), "could not decode claims") {
        t.Fatalf("expected the decode error, got %v", lookupErr)
    }
}

func TestRedisTokenStore_RevokeAllRefusesAnEmptyUserIdentifier(t *testing.T) {
    client := newTokenStoreClient(t)
    store := NewTokenStore(newTestConnection(client), TokenStoreConfig{KeyPrefix: "melody:token:test:revokenouser"})

    revokeErr := revokeAllError(store.RevokeAll(newTokenStoreRuntime(), "", securitycontract.RevocationOptions{}))
    if nil == revokeErr || true == exception.AnswersUnavailable(revokeErr) {
        t.Fatalf("expected an unmarked refusal for an empty user identifier, got %v", revokeErr)
    }
}

func TestRedisTokenStore_PurgeExpiredDoesNotWalkTheGenerationKeys(t *testing.T) {
    client := newTokenStoreClient(t)
    store := NewTokenStore(newTestConnection(client), TokenStoreConfig{KeyPrefix: "melody:token:test:revokepurgescan"})

    defer client.Do(context.Background(), client.B().Del().Key(store.generationKey("abby")).Build())

    revokeAllError(store.RevokeAll(newTokenStoreRuntime(), "abby", securitycontract.RevocationOptions{}))

    store.PurgeExpired(newTokenStoreRuntime())

    if false == tokenStoreKeyExists(t, client, store.generationKey("abby")) {
        t.Fatalf("the purge removed a generation it should never have walked")
    }

    if ttl, ttlErr := client.Do(context.Background(), client.B().Pttl().Key(store.generationKey("abby")).Build()).AsInt64(); nil != ttlErr || -1 != ttl {
        t.Fatalf("expected the generation kept with no expiry, a counter that expired would start again from zero, got pttl %d (%v)", ttl, ttlErr)
    }
}

func TestRedisTokenStore_ClockSkewBoundRefusesATokenStampedByAnAheadNode(t *testing.T) {
    client := newTokenStoreClient(t)
    runtimeInstance := newTokenStoreRuntime()

    realTime := time.Unix(1_800_000_000, 0)
    issuingNode := NewTokenStore(newTestConnection(client), TokenStoreConfig{KeyPrefix: "melody:token:test:skew", Clock: melodyclock.NewFrozenClock(realTime.Add(30 * time.Second))})
    bounded := NewTokenStore(newTestConnection(client), TokenStoreConfig{KeyPrefix: "melody:token:test:skew", Clock: melodyclock.NewFrozenClock(realTime), MaximumClockSkew: bound.Of(10 * time.Second)})

    defer issuingNode.DeleteByUser(newTokenStoreRuntime(), "compromised")

    issuingNode.Put(newTokenStoreRuntime(), "attacker-token", securitycontract.Claims{UserIdentifier: "compromised", Roles: []string{"ROLE_USER"}}, bound.UnlimitedDuration())

    if _, found, lookupErr := bounded.Lookup(runtimeInstance, "attacker-token"); true == found || nil != lookupErr {
        t.Fatalf("a token stamped further ahead than the skew bound resolved: found=%v err=%v", found, lookupErr)
    }
}

func TestRedisTokenStore_TheDefaultClockSkewRefusesATokenStampedMoreThan30SecondsAhead(t *testing.T) {
    client := newTokenStoreClient(t)
    runtimeInstance := newTokenStoreRuntime()

    realTime := time.Unix(1_800_000_000, 0)
    verifyingNodeClock := melodyclock.NewFrozenClock(realTime)
    verifyingNode := NewTokenStore(newTestConnection(client), TokenStoreConfig{KeyPrefix: "melody:token:test:skewdefault", Clock: verifyingNodeClock})

    for _, testCase := range []struct {
        token string
        lead  time.Duration
        found bool
    }{
        {token: "lead-30s", lead: 30 * time.Second, found: true},
        {token: "lead-31s", lead: 31 * time.Second, found: false},
    } {
        issuingNode := NewTokenStore(newTestConnection(client), TokenStoreConfig{KeyPrefix: "melody:token:test:skewdefault", Clock: melodyclock.NewFrozenClock(realTime.Add(testCase.lead))})
        if putErr := issuingNode.Put(newTokenStoreRuntime(), testCase.token, securitycontract.Claims{UserIdentifier: "dora"}, bound.UnlimitedDuration()); nil != putErr {
            t.Fatalf("put %s: %v", testCase.token, putErr)
        }
    }

    defer verifyingNode.DeleteByUser(newTokenStoreRuntime(), "dora")
    defer client.Do(context.Background(), client.B().Del().Key(verifyingNode.generationKey("dora")).Build())

    for token, expected := range map[string]bool{"lead-30s": true, "lead-31s": false} {
        if _, found, lookupErr := verifyingNode.Lookup(runtimeInstance, token); expected != found || nil != lookupErr {
            t.Fatalf("%s at the default skew: expected found %v, got found=%v err=%v", token, expected, found, lookupErr)
        }
    }

    revokeAllError(verifyingNode.RevokeAll(newTokenStoreRuntime(), "dora", securitycontract.RevocationOptions{}))

    if _, found, lookupErr := verifyingNode.Lookup(runtimeInstance, "lead-30s"); true == found || nil != lookupErr {
        t.Fatalf("a token stamped 30s ahead outlived a RevokeAll: found=%v err=%v", found, lookupErr)
    }

    verifyingNode.Put(newTokenStoreRuntime(), "issued-right-after", securitycontract.Claims{UserIdentifier: "dora"}, bound.UnlimitedDuration())

    if _, found, lookupErr := verifyingNode.Lookup(runtimeInstance, "issued-right-after"); false == found || nil != lookupErr {
        t.Fatalf("a token issued right after the revocation was refused at the default skew: found=%v err=%v", found, lookupErr)
    }
}

func TestRedisTokenStore_AZeroClockSkewRefusesAnyIssueInstantAheadOfTheClock(t *testing.T) {
    client := newTokenStoreClient(t)
    runtimeInstance := newTokenStoreRuntime()

    realTime := time.Unix(1_800_000_000, 0)
    verifyingNode := NewTokenStore(newTestConnection(client), TokenStoreConfig{KeyPrefix: "melody:token:test:skewstrict", Clock: melodyclock.NewFrozenClock(realTime), MaximumClockSkew: bound.Of(time.Duration(0))})

    defer verifyingNode.DeleteByUser(newTokenStoreRuntime(), "strict")

    for token, lead := range map[string]time.Duration{"lead-none": 0, "lead-1ms": time.Millisecond} {
        issuingNode := NewTokenStore(newTestConnection(client), TokenStoreConfig{KeyPrefix: "melody:token:test:skewstrict", Clock: melodyclock.NewFrozenClock(realTime.Add(lead))})
        if putErr := issuingNode.Put(newTokenStoreRuntime(), token, securitycontract.Claims{UserIdentifier: "strict"}, bound.UnlimitedDuration()); nil != putErr {
            t.Fatalf("put %s: %v", token, putErr)
        }
    }

    if _, found, lookupErr := verifyingNode.Lookup(runtimeInstance, "lead-none"); false == found || nil != lookupErr {
        t.Fatalf("a token stamped at the verifying clock's now was refused at a zero skew: found=%v err=%v", found, lookupErr)
    }

    if _, found, lookupErr := verifyingNode.Lookup(runtimeInstance, "lead-1ms"); true == found || nil != lookupErr {
        t.Fatalf("a zero skew is strict, yet a token stamped 1ms ahead of the verifying clock resolved: found=%v err=%v", found, lookupErr)
    }
}

func TestRedisTokenStore_PutRefusesAnAbsentTtlAndOneUnderASecond(t *testing.T) {
    client := &stubClient{}
    store := NewTokenStore(newTestConnection(client), TokenStoreConfig{KeyPrefix: "melody:token:test:refusedttl"})

    for name, ttl := range map[string]bound.Duration{
        "absent":     {},
        "zero":       bound.Of(time.Duration(0)),
        "negative":   bound.Of(-time.Second),
        "sub-second": bound.Of(time.Second - time.Nanosecond),
    } {
        putErr := store.Put(newTokenStoreRuntime(), "token-bad-ttl", securitycontract.Claims{UserIdentifier: "alice"}, ttl)
        if nil == putErr || securitycontract.TokenTtlRule().Name != exception.LogContext(putErr, exception.LogContextOptions{})["field"] || true == exception.AnswersUnavailable(putErr) {
            t.Fatalf("a %s ttl fell through to a store, where a lapsed remaining lifetime must be refused unmarked naming the ttl, got %v", name, putErr)
        }
    }
}

func TestNewTokenStore_RefusesALimitOutsideItsRuleNamingTheField(t *testing.T) {
    for _, testCase := range []struct {
        field  string
        config TokenStoreConfig
    }{
        {field: "TokenStoreConfig.ScanCount", config: TokenStoreConfig{ScanCount: bound.Of(0)}},
        {field: "TokenStoreConfig.ScanCount", config: TokenStoreConfig{ScanCount: bound.UnlimitedCount()}},
        {field: "TokenStoreConfig.CallTimeout", config: TokenStoreConfig{CallTimeout: bound.Of(time.Microsecond)}},
        {field: "TokenStoreConfig.CallTimeout", config: TokenStoreConfig{CallTimeout: bound.UnlimitedDuration()}},
        {field: "TokenStoreConfig.MaximumClockSkew", config: TokenStoreConfig{MaximumClockSkew: bound.Of(-time.Second)}},
        {field: "TokenStoreConfig.MaximumClockSkew", config: TokenStoreConfig{MaximumClockSkew: bound.UnlimitedDuration()}},
        {field: "TokenStoreConfig.MaxIdentifierBytes", config: TokenStoreConfig{MaxIdentifierBytes: bound.Of(0)}},
    } {
        expectPanicNamingField(t, testCase.field, func() {
            NewTokenStore(newTestConnection(&stubClient{}), testCase.config)
        })
    }
}

func TestNewTokenStore_AnAbsentMaximumClockSkewIs30SecondsAndAZeroOneNoTolerance(t *testing.T) {
    if store := NewTokenStore(newTestConnection(&stubClient{}), TokenStoreConfig{}); 30*time.Second != store.maximumClockSkew {
        t.Fatalf("expected the 30s default, got %s", store.maximumClockSkew)
    }

    if store := NewTokenStore(newTestConnection(&stubClient{}), TokenStoreConfig{MaximumClockSkew: bound.Of(time.Duration(0))}); 0 != store.maximumClockSkew {
        t.Fatalf("expected no tolerance, got %s", store.maximumClockSkew)
    }

    if store := NewTokenStore(newTestConnection(&stubClient{}), TokenStoreConfig{MaximumClockSkew: bound.Of(time.Second)}); time.Second != store.maximumClockSkew {
        t.Fatalf("expected a 1s tolerance, got %s", store.maximumClockSkew)
    }
}

func newWedgedTokenStore(t *testing.T, config TokenStoreConfig) (*TokenStore, *gate) {
    t.Helper()

    config.KeyPrefix = "melody:token:test:wedge:" + t.Name()
    if true == config.CallTimeout.IsAbsent() {
        config.CallTimeout = bound.Of(50 * time.Millisecond)
    }

    client, storeGate := dialGated(t)
    store := NewTokenStore(newTestConnection(client), config)

    store.Put(newTokenStoreRuntime(), "warm", securitycontract.Claims{UserIdentifier: "wedge"}, bound.UnlimitedDuration())
    store.Delete(newTokenStoreRuntime(), "warm")

    storeGate.Wedge()

    return store, storeGate
}

func TestRedisTokenStore_PutIsBoundedByTheCallTimeout(t *testing.T) {
    store, _ := newWedgedTokenStore(t, TokenStoreConfig{})

    requireDeadlineExceeded(t, awaitOutcome(t, boundProbeBudget, func() error {
        return store.Put(newTokenStoreRuntime(), "token", securitycontract.Claims{UserIdentifier: "wedge"}, bound.UnlimitedDuration())
    }))
}

func TestRedisTokenStore_DeleteIsBoundedByTheCallTimeout(t *testing.T) {
    store, _ := newWedgedTokenStore(t, TokenStoreConfig{})

    requireDeadlineExceeded(t, awaitOutcome(t, boundProbeBudget, func() error {
        return store.Delete(newTokenStoreRuntime(), "token")
    }))
}

func TestRedisTokenStore_DeleteByUserScanIsBoundedByTheCallTimeout(t *testing.T) {
    store, _ := newWedgedTokenStore(t, TokenStoreConfig{})

    requireDeadlineExceeded(t, awaitOutcome(t, boundProbeBudget, func() error {
        _, walkErr := store.DeleteByUser(newTokenStoreRuntime(), "wedge")

        return walkErr
    }))
}

func TestRedisTokenStore_PurgeExpiredScanIsBoundedByTheCallTimeout(t *testing.T) {
    store, _ := newWedgedTokenStore(t, TokenStoreConfig{})

    requireDeadlineExceeded(t, awaitOutcome(t, boundProbeBudget, func() error {
        _, walkErr := store.PurgeExpired(newTokenStoreRuntime())

        return walkErr
    }))
}

func TestRedisTokenStore_RevokeAllIsBoundedByTheCallTimeout(t *testing.T) {
    store, _ := newWedgedTokenStore(t, TokenStoreConfig{})

    requireDeadlineExceeded(t, awaitOutcome(t, boundProbeBudget, func() error {
        return revokeAllError(store.RevokeAll(newTokenStoreRuntime(), "wedge", securitycontract.RevocationOptions{}))
    }))
}

func TestRedisTokenStore_LookupCapsARuntimeWithoutDeadlineAtTheCallTimeout(t *testing.T) {
    store, _ := newWedgedTokenStore(t, TokenStoreConfig{})

    requireDeadlineExceeded(t, awaitOutcome(t, boundProbeBudget, func() error {
        _, _, lookupErr := store.Lookup(newTokenStoreRuntime(), "token")

        return lookupErr
    }))
}

func TestRedisTokenStore_RevocationGenerationCapsARuntimeWithoutDeadlineAtTheCallTimeout(t *testing.T) {
    store, _ := newWedgedTokenStore(t, TokenStoreConfig{})

    requireDeadlineExceeded(t, awaitOutcome(t, boundProbeBudget, func() error {
        _, epochErr := store.RevocationGeneration(newTokenStoreRuntime(), "wedge", securitycontract.RevocationOptions{})

        return epochErr
    }))
}

func TestRedisTokenStore_LookupKeepsATighterRequestDeadline(t *testing.T) {
    store, _ := newWedgedTokenStore(t, TokenStoreConfig{CallTimeout: bound.Of(5 * time.Second)})

    ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
    defer cancel()

    serviceContainer := container.NewContainer(container.ContainerConfig{})
    runtimeInstance := runtime.NewRun(ctx, serviceContainer.NewScope())

    started := time.Now()
    requireDeadlineExceeded(t, awaitOutcome(t, 10*time.Second, func() error {
        _, _, lookupErr := store.Lookup(runtimeInstance, "token")

        return lookupErr
    }))

    if elapsed := time.Since(started); 500*time.Millisecond < elapsed {
        t.Fatalf("expected the request's own deadline to end the lookup, it took %s", elapsed)
    }
}

func TestNewTokenStore_KeepsAConfiguredCallTimeout(t *testing.T) {
    store := NewTokenStore(newTestConnection(&stubClient{}), TokenStoreConfig{CallTimeout: bound.Of(750 * time.Millisecond)})

    if 750*time.Millisecond != store.callTimeout {
        t.Fatalf("expected the configured call timeout, got %v", store.callTimeout)
    }
}

func TestNewTokenStore_DefaultCallTimeout(t *testing.T) {
    store := NewTokenStore(newTestConnection(newTokenStoreClient(t)), TokenStoreConfig{})

    if defaultTokenStoreCallTimeout != store.callTimeout {
        t.Fatalf("expected the default call timeout, got %v", store.callTimeout)
    }
}

func TestRedisTokenStore_DeleteByUserBatchIsBoundedByTheCallTimeout(t *testing.T) {
    client, storeGate := dialGated(t)
    store := NewTokenStore(newTestConnection(client), TokenStoreConfig{KeyPrefix: "melody:token:test:wedge:" + t.Name(), CallTimeout: bound.Of(50 * time.Millisecond)})

    store.Put(newTokenStoreRuntime(), "member", securitycontract.Claims{UserIdentifier: "batch"}, bound.UnlimitedDuration())

    storeGate.WedgeIntegerReplies()

    requireDeadlineExceeded(t, awaitOutcome(t, boundProbeBudget, func() error {
        _, walkErr := store.DeleteByUser(newTokenStoreRuntime(), "batch")

        return walkErr
    }))
}

func TestRedisTokenStore_PurgeExpiredBatchIsBoundedByTheCallTimeout(t *testing.T) {
    client, storeGate := dialGated(t)
    store := NewTokenStore(newTestConnection(client), TokenStoreConfig{KeyPrefix: "melody:token:test:wedge:" + t.Name(), CallTimeout: bound.Of(50 * time.Millisecond)})

    store.Put(newTokenStoreRuntime(), "member", securitycontract.Claims{UserIdentifier: "purge"}, bound.UnlimitedDuration())

    storeGate.WedgeIntegerReplies()

    requireDeadlineExceeded(t, awaitOutcome(t, boundProbeBudget, func() error {
        _, walkErr := store.PurgeExpired(newTokenStoreRuntime())

        return walkErr
    }))
}

func TestRedisTokenStore_PurgeExpiredMemberScanIsBoundedByTheCallTimeout(t *testing.T) {
    client, storeGate := dialGated(t)
    store := NewTokenStore(newTestConnection(client), TokenStoreConfig{KeyPrefix: "melody:token:test:wedge:" + t.Name(), CallTimeout: bound.Of(50 * time.Millisecond)})

    store.Put(newTokenStoreRuntime(), "member", securitycontract.Claims{UserIdentifier: "members"}, bound.UnlimitedDuration())

    storeGate.WedgeArrayRepliesAfter(1)

    requireDeadlineExceeded(t, awaitOutcome(t, boundProbeBudget, func() error {
        _, walkErr := store.PurgeExpired(newTokenStoreRuntime())

        return walkErr
    }))
}

func TestRedisTokenStore_ANonUtf8UserIdentifierIsRefusedAtEveryWriteDoor(t *testing.T) {
    store := NewTokenStore(newTestConnection(&stubClient{}), TokenStoreConfig{})
    invalid := "alice\xff"

    for door, call := range map[string]func() error{
        "Put": func() error {
            return store.Put(newTokenStoreRuntime(), "token", securitycontract.Claims{UserIdentifier: invalid}, bound.UnlimitedDuration())
        },
        "Put with ttl": func() error {
            return store.Put(newTokenStoreRuntime(), "token", securitycontract.Claims{UserIdentifier: invalid}, bound.Of(time.Minute))
        },
        "RevokeAll": func() error { return revokeAllError(store.RevokeAll(newTokenStoreRuntime(), invalid, securitycontract.RevocationOptions{})) },
        "DeleteByUser": func() error {
            _, deleteErr := store.DeleteByUser(newTokenStoreRuntime(), invalid)

            return deleteErr
        },
    } {
        refusal := call()
        if nil == refusal || false == strings.Contains(refusal.Error(), "must be valid UTF-8") || true == exception.AnswersUnavailable(refusal) {
            t.Fatalf("expected %s to refuse the identifier unmarked by name before any round trip, got %v", door, refusal)
        }
    }
}

func TestRedisTokenStore_ANonUtf8DeviceIdentifierIsRefusedNamingTheField(t *testing.T) {
    store := NewTokenStore(newTestConnection(&stubClient{}), TokenStoreConfig{})

    for field, call := range map[string]func() error{
        "Claims.DeviceIdentifier": func() error {
            return store.Put(newTokenStoreRuntime(), "token", securitycontract.Claims{UserIdentifier: "alice", DeviceIdentifier: "phone\xff"}, bound.UnlimitedDuration())
        },
        "RevocationOptions.DeviceIdentifier": func() error {
            return revokeAllError(store.RevokeAll(newTokenStoreRuntime(), "alice", securitycontract.RevocationOptions{DeviceIdentifier: "phone\xff"}))
        },
    } {
        refusal := call()
        if nil == refusal || false == strings.Contains(refusal.Error(), "device identifier must be valid UTF-8") || true == exception.AnswersUnavailable(refusal) {
            t.Fatalf("expected %s refused unmarked before any round trip, got %v", field, refusal)
        }

        refusalContext := exception.FromError(refusal).Context()
        if field != refusalContext["field"] || 6 != refusalContext["deviceLength"] {
            t.Fatalf("expected the refusal to name %s and the length, never the bytes, got %v", field, refusalContext)
        }
    }
}

func TestRedisTokenStore_AnIdentifierPastMaxIdentifierBytesIsRefusedNamingTheFieldAndTheLength(t *testing.T) {
    oversized := strings.Repeat("a", 256)
    store := NewTokenStore(newTestConnection(&stubClient{}), TokenStoreConfig{})

    for field, call := range map[string]func() error{
        "Claims.UserIdentifier": func() error {
            return store.Put(newTokenStoreRuntime(), "token", securitycontract.Claims{UserIdentifier: oversized}, bound.UnlimitedDuration())
        },
        "Claims.DeviceIdentifier": func() error {
            return store.Put(newTokenStoreRuntime(), "token", securitycontract.Claims{UserIdentifier: "alice", DeviceIdentifier: oversized}, bound.UnlimitedDuration())
        },
        "userIdentifier": func() error {
            return revokeAllError(store.RevokeAll(newTokenStoreRuntime(), oversized, securitycontract.RevocationOptions{}))
        },
        "RevocationOptions.DeviceIdentifier": func() error {
            return revokeAllError(store.RevokeAll(newTokenStoreRuntime(), "alice", securitycontract.RevocationOptions{DeviceIdentifier: oversized}))
        },
    } {
        refusal := call()
        if nil == refusal || true == exception.AnswersUnavailable(refusal) {
            t.Fatalf("expected %s of 256 bytes refused unmarked before any round trip, got %v", field, refusal)
        }

        refusalContext := exception.FromError(refusal).Context()
        if field != refusalContext["field"] || 256 != refusalContext["identifierLength"] || 255 != refusalContext["maxIdentifierBytes"] || "TokenStoreConfig.MaxIdentifierBytes" != refusalContext["limit"] {
            t.Fatalf("expected the refusal to name %s, its length and the limit, never the bytes, got %v", field, refusalContext)
        }

        if true == strings.Contains(refusal.Error(), oversized) {
            t.Fatalf("expected the refusal never to carry the identifier, got %v", refusal)
        }
    }

    for _, testCase := range []struct {
        config             TokenStoreConfig
        maxIdentifierBytes int
    }{
        {config: TokenStoreConfig{}, maxIdentifierBytes: 255},
        {config: TokenStoreConfig{MaxIdentifierBytes: bound.Of(4)}, maxIdentifierBytes: 4},
        {config: TokenStoreConfig{MaxIdentifierBytes: bound.UnlimitedCount()}, maxIdentifierBytes: 0},
    } {
        if resolved := NewTokenStore(newTestConnection(&stubClient{}), testCase.config); testCase.maxIdentifierBytes != resolved.maxIdentifierBytes {
            t.Fatalf("expected the bound %d resolved, got %d", testCase.maxIdentifierBytes, resolved.maxIdentifierBytes)
        }
    }

    bounded := NewTokenStore(newTestConnection(&stubClient{}), TokenStoreConfig{MaxIdentifierBytes: bound.Of(4)})
    refusal := revokeAllError(bounded.RevokeAll(newTokenStoreRuntime(), "abcde", securitycontract.RevocationOptions{}))
    if nil == refusal || 4 != exception.FromError(refusal).Context()["maxIdentifierBytes"] {
        t.Fatalf("expected the configured bound applied, got %v", refusal)
    }
}

func TestRefuseOversizedIdentifier_AdmitsTheBoundItselfAndAnyLengthWhenUnlimited(t *testing.T) {
    if refusal := refuseOversizedIdentifier(strings.Repeat("a", 255), claimsUserField, 255); nil != refusal {
        t.Fatalf("expected an identifier of 255 bytes admitted under a bound of 255, got %v", refusal)
    }

    if refusal := refuseOversizedIdentifier(strings.Repeat("a", 256), claimsUserField, 255); nil == refusal {
        t.Fatalf("expected an identifier of 256 bytes refused under a bound of 255")
    }

    if refusal := refuseOversizedIdentifier(strings.Repeat("a", 1<<16), claimsDeviceField, 0); nil != refusal {
        t.Fatalf("expected the unlimited bound to admit any length, got %v", refusal)
    }
}

func TestRedisTokenStore_RevocationGenerationAnswersTheUsersForADeviceNoWriteAccepts(t *testing.T) {
    client := newTokenStoreClient(t)
    store := NewTokenStore(newTestConnection(client), TokenStoreConfig{KeyPrefix: "melody:token:test:generationunwritabledevice"})
    defer client.Do(context.Background(), client.B().Del().Key(store.generationKey("wanda")).Build())

    if revokeErr := revokeAllError(store.RevokeAll(newTokenStoreRuntime(), "wanda", securitycontract.RevocationOptions{})); nil != revokeErr {
        t.Fatalf("revoke: %v", revokeErr)
    }

    for _, device := range []string{"phone\xff", strings.Repeat("a", 256)} {
        generation, generationErr := store.RevocationGeneration(newTokenStoreRuntime(), "wanda", securitycontract.RevocationOptions{DeviceIdentifier: device})
        if nil != generationErr {
            t.Fatalf("expected the read to answer for a device no write accepts, got %v", generationErr)
        }

        if (securitycontract.RevocationGeneration{User: 1}) != (securitycontract.RevocationGeneration{User: generation.User, Device: generation.Device}) {
            t.Fatalf("expected the user's generation alone, got %+v", generation)
        }
    }
}

func TestRedisTokenStore_ANonUtf8DeviceCanNotBeAcceptedAndThenEscapeItsRevocation(t *testing.T) {
    client := newTokenStoreClient(t)
    store := NewTokenStore(newTestConnection(client), TokenStoreConfig{KeyPrefix: "melody:token:test:nonutf8device"})
    defer store.DeleteByUser(newTokenStoreRuntime(), "vera")
    defer client.Do(context.Background(), client.B().Del().Key(store.generationKey("vera")).Build())

    putErr := store.Put(newTokenStoreRuntime(), "token-vera", securitycontract.Claims{UserIdentifier: "vera", DeviceIdentifier: "phone\xff"}, bound.UnlimitedDuration())
    revokeErr := revokeAllError(store.RevokeAll(newTokenStoreRuntime(), "vera", securitycontract.RevocationOptions{DeviceIdentifier: "phone\xff"}))
    _, found, _ := store.Lookup(newTokenStoreRuntime(), "token-vera")

    if nil == putErr && nil == revokeErr && true == found {
        t.Fatalf("a device revocation answered success and its token still resolves")
    }

    if nil == putErr || nil == revokeErr {
        t.Fatalf("expected both the put and the revocation of a non-UTF-8 device refused, got put=%v revoke=%v", putErr, revokeErr)
    }
}

func TestRedisTokenStore_DeleteOverAnUnreachableStoreAnswersAMarkedError(t *testing.T) {
    store := NewTokenStore(newTestConnection(closedTestClient(t)), TokenStoreConfig{KeyPrefix: "melody:token:test:unreachable"})

    deleteErr := store.Delete(newTokenStoreRuntime(), "t")
    if nil == deleteErr || false == strings.Contains(deleteErr.Error(), "redis token store delete failed") {
        t.Fatalf("expected the delete failure, got %v", deleteErr)
    }

    if false == exception.AnswersUnavailable(deleteErr) {
        t.Fatalf("expected the delete failure marked as an infrastructure failure, got %v", deleteErr)
    }
}

func TestRedisTokenStore_EveryWriteDoorAnswersAMarkedErrorOverAnUnreachableStore(t *testing.T) {
    store := NewTokenStore(newTestConnection(closedTestClient(t)), TokenStoreConfig{KeyPrefix: "melody:token:test:unreachable"})
    runtimeInstance := newTokenStoreRuntime()

    for door, call := range map[string]func() error{
        "Put": func() error {
            return store.Put(runtimeInstance, "t", securitycontract.Claims{UserIdentifier: "u"}, bound.UnlimitedDuration())
        },
        "Delete": func() error { return store.Delete(runtimeInstance, "t") },
        "DeleteByUser": func() error {
            _, walkErr := store.DeleteByUser(runtimeInstance, "u")

            return walkErr
        },
        "PurgeExpired": func() error {
            _, walkErr := store.PurgeExpired(runtimeInstance)

            return walkErr
        },
        "RevokeAll": func() error { return revokeAllError(store.RevokeAll(runtimeInstance, "u", securitycontract.RevocationOptions{})) },
    } {
        if doorErr := call(); false == exception.AnswersUnavailable(doorErr) {
            t.Fatalf("expected %s over an unreachable store to answer a marked error, got %v", door, doorErr)
        }
    }
}

func TestRedisTokenStore_AWriteIsCancelledWithTheRuntimesContext(t *testing.T) {
    client, commands := newCommandCountingClient(t)
    store := NewTokenStore(newTestConnection(client), TokenStoreConfig{KeyPrefix: "melody:token:test:cancelled"})

    cancelledContext, cancel := context.WithCancel(context.Background())
    cancel()
    runtimeInstance := &contextOnlyRuntime{ctx: cancelledContext}

    for door, call := range map[string]func() error{
        "Put": func() error {
            return store.Put(runtimeInstance, "t", securitycontract.Claims{UserIdentifier: "u"}, bound.UnlimitedDuration())
        },
        "Delete": func() error { return store.Delete(runtimeInstance, "t") },
        "DeleteByUser": func() error {
            _, walkErr := store.DeleteByUser(runtimeInstance, "u")

            return walkErr
        },
        "PurgeExpired": func() error {
            _, walkErr := store.PurgeExpired(runtimeInstance)

            return walkErr
        },
        "RevokeAll": func() error { return revokeAllError(store.RevokeAll(runtimeInstance, "u", securitycontract.RevocationOptions{})) },
    } {
        before := commands.Load()
        doorErr := call()

        if false == exception.AnswersUnavailable(doorErr) || false == errors.Is(doorErr, context.Canceled) {
            t.Fatalf("expected %s under a cancelled context to answer a marked error carrying the cancellation, got %v", door, doorErr)
        }

        if before != commands.Load() {
            t.Fatalf("expected %s under a cancelled context to make no round trip, got %d", door, commands.Load()-before)
        }
    }
}

func TestRedisTokenStore_AWriteInFlightEndsAtTheRuntimesDeadline(t *testing.T) {
    store, _ := newWedgedTokenStore(t, TokenStoreConfig{CallTimeout: bound.Of(10 * time.Second)})

    tight, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
    defer cancel()

    started := time.Now()
    deleteErr := awaitOutcome(t, boundProbeBudget, func() error {
        return store.Delete(&contextOnlyRuntime{ctx: tight}, "token")
    })

    if elapsed := time.Since(started); time.Second < elapsed {
        t.Fatalf("expected the round trip ended at the caller's deadline, it ran %s: %v", elapsed, deleteErr)
    }

    if false == errors.Is(deleteErr, context.DeadlineExceeded) || false == exception.AnswersUnavailable(deleteErr) || nil != exceptionContextOf(deleteErr)["bound"] {
        t.Fatalf("expected a marked failure of the caller's deadline, naming no bound of the store, got %v %v", deleteErr, exceptionContextOf(deleteErr))
    }
}

func TestRedisTokenStore_ACallersPassedDeadlineIsNotTheCallTimeout(t *testing.T) {
    store := NewTokenStore(newTestConnection(newTokenStoreClient(t)), TokenStoreConfig{KeyPrefix: "melody:token:test:lapsed"})

    deleteErr := store.Delete(&contextOnlyRuntime{ctx: lapsedDeadlineContext{Context: context.Background()}}, "token")
    if false == errors.Is(deleteErr, context.DeadlineExceeded) || false == exception.AnswersUnavailable(deleteErr) || nil != exceptionContextOf(deleteErr)["bound"] {
        t.Fatalf("expected the caller's deadline answered marked, naming no bound of the store, got %v %v", deleteErr, exceptionContextOf(deleteErr))
    }
}

func TestRedisTokenStore_ARoundTripCutByTheCallTimeoutNamesTheBound(t *testing.T) {
    store, _ := newWedgedTokenStore(t, TokenStoreConfig{})

    deleteErr := awaitOutcome(t, boundProbeBudget, func() error {
        return store.Delete(newTokenStoreRuntime(), "token")
    })

    requireDeadlineExceeded(t, deleteErr)

    if false == exception.AnswersUnavailable(deleteErr) || "TokenStoreConfig.CallTimeout" != exceptionContextOf(deleteErr)["bound"] {
        t.Fatalf("expected a marked failure naming the call timeout, got %v %v", deleteErr, exceptionContextOf(deleteErr))
    }
}

type countdownContext struct {
    context.Context
    remaining atomic.Int64
}

func (instance *countdownContext) Err() error {
    if 0 > instance.remaining.Add(-1) {
        return context.Canceled
    }

    return nil
}

func TestRedisTokenStore_DeleteByUserAnswersWhatItRemovedBeforeTheFailure(t *testing.T) {
    client := newTokenStoreClient(t)
    store := NewTokenStore(newTestConnection(client), TokenStoreConfig{KeyPrefix: "melody:token:test:partial", ScanCount: bound.Of(1)})

    for _, tokenString := range []string{"partial-1", "partial-2"} {
        if putErr := store.Put(newTokenStoreRuntime(), tokenString, securitycontract.Claims{UserIdentifier: "pat"}, bound.UnlimitedDuration()); nil != putErr {
            t.Fatalf("put: %v", putErr)
        }
    }
    defer mustDeleteByUser(t, store, "pat")

    cutContext := &countdownContext{Context: context.Background()}
    cutContext.remaining.Store(2)

    removed, deleteErr := store.DeleteByUser(&contextOnlyRuntime{ctx: cutContext}, "pat")
    if 1 != removed || false == exception.AnswersUnavailable(deleteErr) {
        t.Fatalf("expected the one token removed before the cut beside a marked error, got %d %v", removed, deleteErr)
    }
}

func TestRedisTokenStore_DeleteByUserAnswersWhatItRemovedBeforeABatchFailed(t *testing.T) {
    client, storeGate := dialGated(t)
    store := NewTokenStore(newTestConnection(client), TokenStoreConfig{KeyPrefix: "melody:token:test:wedge:" + t.Name(), ScanCount: bound.Of(1), CallTimeout: bound.Of(50 * time.Millisecond)})

    for _, tokenString := range []string{"batch-1", "batch-2"} {
        if putErr := store.Put(newTokenStoreRuntime(), tokenString, securitycontract.Claims{UserIdentifier: "bart"}, bound.UnlimitedDuration()); nil != putErr {
            t.Fatalf("put: %v", putErr)
        }
    }

    storeGate.WedgeIntegerRepliesAfter(1)

    var removed int
    deleteErr := awaitOutcome(t, boundProbeBudget, func() error {
        var walkErr error
        removed, walkErr = store.DeleteByUser(newTokenStoreRuntime(), "bart")

        return walkErr
    })

    if 1 != removed || false == exception.AnswersUnavailable(deleteErr) {
        t.Fatalf("expected the one token removed before the wedged batch beside a marked error, got %d %v", removed, deleteErr)
    }
}

func TestRedisTokenStore_ArgumentRefusalsAreUnmarkedErrors(t *testing.T) {
    store := NewTokenStore(newTestConnection(&stubClient{}), TokenStoreConfig{})
    runtimeInstance := newTokenStoreRuntime()

    for refusal, call := range map[string]func() error{
        "ttl absent": func() error {
            return store.Put(runtimeInstance, "t", securitycontract.Claims{UserIdentifier: "u"}, bound.Duration{})
        },
        "empty user": func() error { return revokeAllError(store.RevokeAll(runtimeInstance, "", securitycontract.RevocationOptions{})) },
        "non-UTF-8 user": func() error {
            _, deleteErr := store.DeleteByUser(runtimeInstance, "u\xff")

            return deleteErr
        },
    } {
        if refusalErr := call(); nil == refusalErr || true == exception.IsInfrastructureFailure(refusalErr) {
            t.Fatalf("expected the %s refusal to be an unmarked error, got %v", refusal, refusalErr)
        }
    }
}

func TestTokenStores_RefuseANilRuntimeAtEveryDoor(t *testing.T) {
    stores := map[string]securitycontract.GenerationRevocableTokenStore{
        "redis":     NewTokenStore(newTestConnection(&stubClient{}), TokenStoreConfig{}),
        "in-memory": melodysecurity.NewInMemoryTokenStore(melodysecurity.InMemoryTokenStoreConfig{}),
    }

    var typedNil *contextOnlyRuntime
    runtimes := map[string]containercontract.Runtime{
        "nil":         nil,
        "typed nil":   typedNil,
        "nil context": &contextOnlyRuntime{},
    }

    for storeName, store := range stores {
        for runtimeName, runtimeInstance := range runtimes {
            doors := map[string]func() error{
                "Lookup": func() error {
                    _, _, lookupErr := store.Lookup(runtimeInstance, "t")

                    return lookupErr
                },
                "Put": func() error {
                    return store.Put(runtimeInstance, "t", securitycontract.Claims{UserIdentifier: "u"}, bound.UnlimitedDuration())
                },
                "Delete": func() error { return store.Delete(runtimeInstance, "t") },
                "DeleteByUser": func() error {
                    _, deleteErr := store.DeleteByUser(runtimeInstance, "u")

                    return deleteErr
                },
                "PurgeExpired": func() error {
                    _, purgeErr := store.PurgeExpired(runtimeInstance)

                    return purgeErr
                },
                "RevokeAll": func() error { return revokeAllError(store.RevokeAll(runtimeInstance, "u", securitycontract.RevocationOptions{})) },
                "RevocationGeneration": func() error {
                    _, epochErr := store.RevocationGeneration(runtimeInstance, "u", securitycontract.RevocationOptions{})

                    return epochErr
                },
            }

            for door, call := range doors {
                doorErr := call()
                if "runtimeInstance" != exceptionContextOf(doorErr)["argument"] || true == exception.IsInfrastructureFailure(doorErr) {
                    t.Fatalf("expected the %s store's %s to refuse a %s runtime unmarked, naming the argument, got %v", storeName, door, runtimeName, doorErr)
                }
            }
        }
    }
}

func TestRedisTokenStore_LookupMarksAFailedRoundTripAndLeavesACorruptPayloadUnmarked(t *testing.T) {
    unreachable := NewTokenStore(newTestConnection(closedTestClient(t)), TokenStoreConfig{KeyPrefix: "melody:token:test:lookupfailure"})
    if _, _, lookupErr := unreachable.Lookup(newTokenStoreRuntime(), "t"); false == exception.AnswersUnavailable(lookupErr) {
        t.Fatalf("expected a failed lookup round trip marked, got %v", lookupErr)
    }

    if _, epochErr := unreachable.RevocationGeneration(newTokenStoreRuntime(), "u", securitycontract.RevocationOptions{}); false == exception.AnswersUnavailable(epochErr) {
        t.Fatalf("expected a failed epoch round trip marked, got %v", epochErr)
    }

    client := newTokenStoreClient(t)
    store := NewTokenStore(newTestConnection(client), TokenStoreConfig{KeyPrefix: "melody:token:test:lookupcorrupt"})
    tokenKey := store.tokenKey("corrupt")
    defer client.Do(context.Background(), client.B().Del().Key(tokenKey).Build())

    if setErr := client.Do(context.Background(), plantTokenHash(client, tokenKey, "not json", "u")).Error(); nil != setErr {
        t.Fatalf("planting the corrupt payload: %v", setErr)
    }

    _, _, lookupErr := store.Lookup(newTokenStoreRuntime(), "corrupt")
    if nil == lookupErr || true == exception.IsInfrastructureFailure(lookupErr) {
        t.Fatalf("expected a corrupt payload to be an unmarked error, got %v", lookupErr)
    }
}

func TestRedisTokenStore_NoKeyAndNoIndexMemberCarriesTheToken(t *testing.T) {
    client := newTokenStoreClient(t)
    store := NewTokenStore(newTestConnection(client), TokenStoreConfig{KeyPrefix: "melody:token:test:digest"})

    if putErr := store.Put(newTokenStoreRuntime(), "secret-token", securitycontract.Claims{UserIdentifier: "dora"}, bound.UnlimitedDuration()); nil != putErr {
        t.Fatalf("put: %v", putErr)
    }
    defer mustDeleteByUser(t, store, "dora")

    keys, scanErr := client.Do(context.Background(), client.B().Keys().Pattern(redisglob.Escape(store.keyspace())+"*").Build()).AsStrSlice()
    if nil != scanErr || 0 == len(keys) {
        t.Fatalf("expected the namespace to hold keys, got %v %v", keys, scanErr)
    }

    members, membersErr := client.Do(context.Background(), client.B().Smembers().Key(store.userKey("dora")).Build()).AsStrSlice()
    if nil != membersErr || 1 != len(members) {
        t.Fatalf("expected one index member, got %v %v", members, membersErr)
    }

    for _, element := range append(keys, members...) {
        if true == strings.Contains(element, "secret-token") {
            t.Fatalf("expected no key or index member to carry the token, got %q", element)
        }
    }
}

func TestRedisTokenStore_TheTokenKeyIsTheHexSha256OfTheToken(t *testing.T) {
    store := NewTokenStore(newTestConnection(&stubClient{}), TokenStoreConfig{KeyPrefix: "melody:token"})

    if "{melody:token}:token:930bbdc51b6aed5c2a5678fd6e28dee7a05e8a4b643cfc0b4427c3efb86c0d94" != store.tokenKey("secret-token") {
        t.Fatalf("expected the key to be the hex SHA-256 of the token, got %q", store.tokenKey("secret-token"))
    }
}

func TestRedisTokenStore_ATokenUnderItsVerbatimKeyIsNotFound(t *testing.T) {
    client := newTokenStoreClient(t)
    store := NewTokenStore(newTestConnection(client), TokenStoreConfig{KeyPrefix: "melody:token:test:verbatim"})
    verbatimKey := store.keyspace() + ":token:verbatim-token"
    defer client.Do(context.Background(), client.B().Del().Key(verbatimKey).Build())

    if setErr := client.Do(context.Background(), client.B().Set().Key(verbatimKey).Value(`{"UserIdentifier":"vera","Roles":["ROLE_USER"]}`).Build()).Error(); nil != setErr {
        t.Fatalf("planting the verbatim key: %v", setErr)
    }

    if _, found, lookupErr := store.Lookup(newTokenStoreRuntime(), "verbatim-token"); true == found || nil != lookupErr {
        t.Fatalf("expected a token stored under its verbatim key to be refused, got found=%v err=%v", found, lookupErr)
    }
}

func TestRedisTokenStore_DeleteByUserReadsTheOwnerByItsExactKey(t *testing.T) {
    client := newTokenStoreClient(t)
    store := NewTokenStore(newTestConnection(client), TokenStoreConfig{KeyPrefix: "melody:token:test:exactowner"})
    otherCaseKey := store.tokenKey("other-case-token")
    indexKey := store.userKey("walt")
    defer client.Do(context.Background(), client.B().Del().Key(otherCaseKey).Build())
    defer client.Do(context.Background(), client.B().Del().Key(indexKey).Build())

    if setErr := client.Do(context.Background(), plantTokenHash(client, otherCaseKey, `{"_melody":4,"userIdentifier":"Walt","roles":["ROLE_USER"]}`, "Walt")).Error(); nil != setErr {
        t.Fatalf("planting the entry: %v", setErr)
    }

    if addErr := client.Do(context.Background(), client.B().Sadd().Key(indexKey).Member(otherCaseKey).Build()).Error(); nil != addErr {
        t.Fatalf("planting the index member: %v", addErr)
    }

    if removed := mustDeleteByUser(t, store, "walt"); 0 != removed {
        t.Fatalf("expected an owner spelled in another case not read as the user, got %d removed", removed)
    }

    if exists, _ := client.Do(context.Background(), client.B().Exists().Key(otherCaseKey).Build()).AsInt64(); 1 != exists {
        t.Fatalf("expected the entry kept, its owner unread")
    }
}

func TestRedisTokenStore_PutWritesTheFormatMarkerBeforeTheClaims(t *testing.T) {
    client := newTokenStoreClient(t)
    store := NewTokenStore(newTestConnection(client), TokenStoreConfig{KeyPrefix: "melody:token:test:marker"})
    defer store.DeleteByUser(newTokenStoreRuntime(), "mara")

    if putErr := store.Put(newTokenStoreRuntime(), "token-marked", securitycontract.Claims{UserIdentifier: "mara", Roles: []string{"ROLE_USER"}}, bound.UnlimitedDuration()); nil != putErr {
        t.Fatalf("unexpected put error: %v", putErr)
    }

    stored, getErr := client.Do(context.Background(), client.B().Hget().Key(store.tokenKey("token-marked")).Field(tokenFieldClaims).Build()).ToString()
    if nil != getErr || false == strings.HasPrefix(stored, `{"_melody":4,"userIdentifier":"mara",`) {
        t.Fatalf("expected the entry marked with the format version, got %s %v", stored, getErr)
    }
}

func TestRedisTokenStore_AnEntryWithoutTheFormatMarkerIsNotAToken(t *testing.T) {
    client := newTokenStoreClient(t)
    store := NewTokenStore(newTestConnection(client), TokenStoreConfig{KeyPrefix: "melody:token:test:unmarked"})
    tokenKey := store.tokenKey("token-unmarked")
    defer client.Do(context.Background(), client.B().Del().Key(tokenKey).Build())

    for _, payload := range []string{
        `{"userIdentifier":"una","roles":["ROLE_USER"]}`,
        `{"_melody":3,"userIdentifier":"una","roles":["ROLE_USER"]}`,
    } {
        if setErr := client.Do(context.Background(), plantTokenHash(client, tokenKey, payload, "una")).Error(); nil != setErr {
            t.Fatalf("planting the entry: %v", setErr)
        }

        claims, found, lookupErr := store.Lookup(newTokenStoreRuntime(), "token-unmarked")
        if true == found || nil != lookupErr || "" != claims.UserIdentifier {
            t.Fatalf("%s: expected the entry answered as no token, got found=%v claims=%+v err=%v", payload, found, claims, lookupErr)
        }
    }
}

func mustDeleteByUser(t *testing.T, store *TokenStore, userIdentifier string) int {
    t.Helper()

    removed, deleteErr := store.DeleteByUser(newTokenStoreRuntime(), userIdentifier)
    if nil != deleteErr {
        t.Fatalf("delete by user: %v", deleteErr)
    }

    return removed
}

func TestTokenStores_RefuseADoneContextAtEveryDoorMarked(t *testing.T) {
    stores := map[string]securitycontract.GenerationRevocableTokenStore{
        "redis":     NewTokenStore(newTestConnection(&stubClient{}), TokenStoreConfig{}),
        "in-memory": melodysecurity.NewInMemoryTokenStore(melodysecurity.InMemoryTokenStoreConfig{}),
    }

    cancelledContext, cancel := context.WithCancel(context.Background())
    cancel()
    runtimeInstance := &contextOnlyRuntime{ctx: cancelledContext}

    for storeName, store := range stores {
        doors := map[string]func() error{
            "Lookup": func() error {
                _, _, lookupErr := store.Lookup(runtimeInstance, "t")

                return lookupErr
            },
            "Put": func() error {
                return store.Put(runtimeInstance, "t", securitycontract.Claims{UserIdentifier: "u"}, bound.UnlimitedDuration())
            },
            "Delete": func() error { return store.Delete(runtimeInstance, "t") },
            "DeleteByUser": func() error {
                _, deleteErr := store.DeleteByUser(runtimeInstance, "u")

                return deleteErr
            },
            "PurgeExpired": func() error {
                _, purgeErr := store.PurgeExpired(runtimeInstance)

                return purgeErr
            },
            "RevokeAll": func() error { return revokeAllError(store.RevokeAll(runtimeInstance, "u", securitycontract.RevocationOptions{})) },
            "RevocationGeneration": func() error {
                _, epochErr := store.RevocationGeneration(runtimeInstance, "u", securitycontract.RevocationOptions{})

                return epochErr
            },
        }

        for door, call := range doors {
            doorErr := call()
            if false == exception.AnswersUnavailable(doorErr) || false == errors.Is(doorErr, context.Canceled) {
                t.Fatalf("expected the %s store's %s to refuse a done context marked, carrying its error, got %v", storeName, door, doorErr)
            }
        }
    }
}

func plantUndecodableRecord(t *testing.T, client redisclient.Client, store *TokenStore, tokenString string, userIdentifier string) string {
    t.Helper()

    tokenKey := store.tokenKey(tokenString)
    if setErr := client.Do(context.Background(), client.B().Set().Key(tokenKey).Value("not json").Build()).Error(); nil != setErr {
        t.Fatalf("planting the undecodable record: %v", setErr)
    }

    if "" != userIdentifier {
        if addErr := client.Do(context.Background(), client.B().Sadd().Key(store.userKey(userIdentifier)).Member(tokenKey).Build()).Error(); nil != addErr {
            t.Fatalf("indexing the undecodable record: %v", addErr)
        }
    }

    return tokenKey
}

func keyExists(t *testing.T, client redisclient.Client, key string) bool {
    t.Helper()

    exists, existsErr := client.Do(context.Background(), client.B().Exists().Key(key).Build()).AsInt64()
    if nil != existsErr {
        t.Fatalf("exists: %v", existsErr)
    }

    return 1 == exists
}

func TestRedisTokenStore_DeleteRemovesAnUndecodableRecord(t *testing.T) {
    client := newTokenStoreClient(t)
    store := NewTokenStore(newTestConnection(client), TokenStoreConfig{KeyPrefix: "melody:token:test:undecodable:delete"})
    tokenKey := plantUndecodableRecord(t, client, store, "corrupt", "")
    defer client.Do(context.Background(), client.B().Del().Key(tokenKey).Build())

    if deleteErr := store.Delete(newTokenStoreRuntime(), "corrupt"); nil != deleteErr {
        t.Fatalf("expected the undecodable record deleted, got %v", deleteErr)
    }

    if true == keyExists(t, client, tokenKey) {
        t.Fatalf("expected the undecodable record gone")
    }
}

func TestRedisTokenStore_PutOverAnUndecodableRecordReplacesIt(t *testing.T) {
    client := newTokenStoreClient(t)
    store := NewTokenStore(newTestConnection(client), TokenStoreConfig{KeyPrefix: "melody:token:test:undecodable:put"})
    tokenKey := plantUndecodableRecord(t, client, store, "corrupt", "")
    defer client.Do(context.Background(), client.B().Del().Key(tokenKey).Build())
    defer mustDeleteByUser(t, store, "replacer")

    if putErr := store.Put(newTokenStoreRuntime(), "corrupt", securitycontract.Claims{UserIdentifier: "replacer"}, bound.UnlimitedDuration()); nil != putErr {
        t.Fatalf("expected the put over the undecodable record admitted, got %v", putErr)
    }

    if claims, found, lookupErr := store.Lookup(newTokenStoreRuntime(), "corrupt"); nil != lookupErr || false == found || "replacer" != claims.UserIdentifier {
        t.Fatalf("expected the replacing claims, got %+v %t %v", claims, found, lookupErr)
    }
}

func TestRedisTokenStore_DeleteByUserIsNotBlockedByAnUndecodableMember(t *testing.T) {
    client := newTokenStoreClient(t)
    store := NewTokenStore(newTestConnection(client), TokenStoreConfig{KeyPrefix: "melody:token:test:undecodable:byuser"})

    if putErr := store.Put(newTokenStoreRuntime(), "sound", securitycontract.Claims{UserIdentifier: "uma"}, bound.UnlimitedDuration()); nil != putErr {
        t.Fatalf("put: %v", putErr)
    }

    tokenKey := plantUndecodableRecord(t, client, store, "corrupt", "uma")
    defer client.Do(context.Background(), client.B().Del().Key(tokenKey).Build())

    removed, deleteErr := store.DeleteByUser(newTokenStoreRuntime(), "uma")
    if nil != deleteErr || 2 != removed {
        t.Fatalf("expected both records removed, got %d %v", removed, deleteErr)
    }

    if true == keyExists(t, client, tokenKey) || true == keyExists(t, client, store.userKey("uma")) {
        t.Fatalf("expected the undecodable record and the index gone")
    }
}

func TestRedisTokenStore_PurgeExpiredAnswersWhatItPrunedBeforeTheFailure(t *testing.T) {
    client, storeGate := dialGated(t)
    store := NewTokenStore(newTestConnection(client), TokenStoreConfig{KeyPrefix: "melody:token:test:wedge:" + t.Name(), ScanCount: bound.Of(1), CallTimeout: bound.Of(50 * time.Millisecond)})

    for _, tokenString := range []string{"lapsed-1", "lapsed-2"} {
        if putErr := store.Put(newTokenStoreRuntime(), tokenString, securitycontract.Claims{UserIdentifier: "petra"}, bound.UnlimitedDuration()); nil != putErr {
            t.Fatalf("put: %v", putErr)
        }

        if delErr := client.Do(context.Background(), client.B().Del().Key(store.tokenKey(tokenString)).Build()).Error(); nil != delErr {
            t.Fatalf("dropping the token record: %v", delErr)
        }
    }
    cleanupClient := newTokenStoreClient(t)
    defer cleanupClient.Do(context.Background(), cleanupClient.B().Del().Key(store.userKey("petra")).Build())

    storeGate.WedgeIntegerRepliesAfter(1)

    var pruned int
    purgeErr := awaitOutcome(t, boundProbeBudget, func() error {
        var walkErr error
        pruned, walkErr = store.PurgeExpired(newTokenStoreRuntime())

        return walkErr
    })

    if 1 != pruned || false == exception.AnswersUnavailable(purgeErr) {
        t.Fatalf("expected the one member pruned before the wedged batch beside a marked error, got %d %v", pruned, purgeErr)
    }
}

type answeredDeadlineContext struct {
    context.Context
    deadline time.Time
}

func (instance answeredDeadlineContext) Deadline() (time.Time, bool) {
    return instance.deadline, true
}

func TestStoreFailure_NamesTheCallTimeoutOnlyWhenTheCallsOwnDeadlinePassed(t *testing.T) {
    store := NewTokenStore(newTestConnection(&stubClient{}), TokenStoreConfig{})
    clientDeadline := fmt.Errorf("client read: %w", context.DeadlineExceeded)

    liveCall := answeredDeadlineContext{Context: context.Background(), deadline: time.Now().Add(time.Hour)}
    if nil != exceptionContextOf(store.storeFailure("m", nil, context.Background(), liveCall, clientDeadline))["bound"] {
        t.Fatalf("expected a deadline the client answered before the call's own to name no bound")
    }

    lapsedCall := answeredDeadlineContext{Context: context.Background(), deadline: time.Now().Add(-time.Second)}
    if "TokenStoreConfig.CallTimeout" != exceptionContextOf(store.storeFailure("m", nil, context.Background(), lapsedCall, clientDeadline))["bound"] {
        t.Fatalf("expected the call's passed deadline to name the call timeout")
    }
}

func TestStoreFailure_AClientPanicOverADeadlineIsNoOutage(t *testing.T) {
    store := NewTokenStore(newTestConnection(&stubClient{}), TokenStoreConfig{})
    lapsedCall := answeredDeadlineContext{Context: context.Background(), deadline: time.Now().Add(-time.Second)}

    failure := store.storeFailure("m", nil, context.Background(), lapsedCall, storefailure.NewCallPanic(context.DeadlineExceeded))
    if true == exception.IsInfrastructureFailure(failure) || nil != exceptionContextOf(failure)["bound"] {
        t.Fatalf("expected the panic neither marked an outage nor named the call timeout, got %v", failure)
    }

    endedCaller, cancel := context.WithCancel(context.Background())
    cancel()

    if failure := store.storeFailure("m", nil, endedCaller, lapsedCall, storefailure.NewCallPanic(nil)); true == exception.IsInfrastructureFailure(failure) {
        t.Fatalf("expected the panic of a call whose caller had ended to stay unmarked, got %v", failure)
    }

    sessionFailure := newSessionStorageForPanic().failure("Load", context.Background(), lapsedCall, storefailure.NewCallPanic(context.DeadlineExceeded))
    if true == exception.IsInfrastructureFailure(sessionFailure) || nil != exceptionContextOf(sessionFailure)["bound"] {
        t.Fatalf("expected the session storage to neither mark the panic nor name its call timeout, got %v", sessionFailure)
    }

    limiter := &RateLimiter{failureMode: RateLimiterFailureClosed}
    for _, panicked := range []error{context.Canceled, context.DeadlineExceeded} {
        limiterFailure := limiter.failure(context.Background(), lapsedCall, "key", storefailure.NewCallPanic(panicked), "cancelled", "deadline", "store")
        if true == exception.IsInfrastructureFailure(limiterFailure) || nil != exceptionContextOf(limiterFailure)["bound"] || false == strings.Contains(limiterFailure.Error(), "store") {
            t.Fatalf("expected the limiter to report a panic of the client as its own, got %v", limiterFailure)
        }
    }
}

func newSessionStorageForPanic() *SessionStorage {
    return NewSessionStorage(newTestConnection(&stubClient{}), SessionStorageConfig{})
}

func TestStoreFailure_ACancelledCallerIsNamedOnce(t *testing.T) {
    store := NewTokenStore(newTestConnection(&stubClient{}), TokenStoreConfig{})
    cancelledContext, cancel := context.WithCancel(context.Background())
    cancel()

    failure := store.storeFailure("m", nil, cancelledContext, cancelledContext, context.Canceled)
    if "context canceled" != exceptionContextOf(failure)["cause"] {
        t.Fatalf("expected the caller's cancellation named once, got %q %v", failure.Error(), exceptionContextOf(failure))
    }

    wrapped := store.storeFailure("m", nil, cancelledContext, nil, errors.New("connection reset"))
    if false == errors.Is(wrapped, context.Canceled) || false == exception.AnswersUnavailable(wrapped) {
        t.Fatalf("expected the caller's cancellation in the chain of a failed round trip, got %v", wrapped)
    }
}

func TestRedisTokenStore_AFailureNamesTheUserByItsLengthAlone(t *testing.T) {
    client := newTokenStoreClient(t)
    store := NewTokenStore(newTestConnection(client), TokenStoreConfig{KeyPrefix: "melody:token:test:userlength"})

    cancelledContext, cancel := context.WithCancel(context.Background())
    cancel()
    cancelledRuntime := runtime.NewRun(cancelledContext, container.NewContainer(container.ContainerConfig{}).NewScope())

    revokeErr := revokeAllError(store.RevokeAll(cancelledRuntime, "alice@example.com", securitycontract.RevocationOptions{}))

    var refusal *exception.Error
    if false == errors.As(revokeErr, &refusal) || nil != refusal.Context()["user"] || len("alice@example.com") != refusal.Context()["userLength"] {
        t.Fatalf("expected the user named by its length alone, got %v", revokeErr)
    }
}

func TestRedisTokenStore_APurgeFailureNamesTheUsersLengthNeverTheIdentifier(t *testing.T) {
    store := NewTokenStore(newTestConnection(&stubClient{}), TokenStoreConfig{KeyPrefix: "melody:token:test:purgeredact"})

    const userIdentifier = "alice@example.com"
    indexKey := store.userKey(userIdentifier)

    cancelledContext, cancel := context.WithCancel(context.Background())
    cancel()

    _, scanErr := store.purgeUserIndex(cancelledContext, nil, indexKey)
    _, batchErr := store.pruneTokenBatch(cancelledContext, nil, indexKey, nil)

    for name, purgeErr := range map[string]error{"member scan": scanErr, "batch": batchErr} {
        errorContext := exceptionContextOf(purgeErr)
        if nil == purgeErr || len(userIdentifier) != errorContext["userLength"] {
            t.Fatalf("expected the %s failure to name the user's length, got %v %v", name, purgeErr, errorContext)
        }

        if true == strings.Contains(fmt.Sprint(errorContext), userIdentifier) || true == strings.Contains(purgeErr.Error(), userIdentifier) {
            t.Fatalf("expected the %s failure to carry no raw user identifier, got %v %v", name, purgeErr, errorContext)
        }
    }
}

func TestRedisTokenStore_AReplyTheStoreGaveIsLeftUnmarked(t *testing.T) {
    client := newTokenStoreClient(t)
    store := NewTokenStore(newTestConnection(client), TokenStoreConfig{KeyPrefix: "melody:token:test:replyclass"})
    ctx := context.Background()

    for reply, marked := range map[string]bool{"WRONGTYPE Operation against a key holding the wrong kind of value": false, "NOPERM no permission": false, "OOM over maxmemory": false, "LOADING loading the dataset": true, "CLUSTERDOWN the cluster is down": true, "TRYAGAIN multiple keys": true, "READONLY You can't write against a read only replica.": true, "MASTERDOWN Link with MASTER is down": true, "MISCONF Redis is configured to save RDB snapshots": true, "NOREPLICAS Not enough good replicas to write.": true} {
        replyErr := client.Do(ctx, client.B().Eval().Script("return redis.error_reply(ARGV[1])").Numkeys(0).Arg(reply).Build()).Error()
        if nil == replyErr {
            t.Fatalf("%s: expected an error reply", reply)
        }

        if marked != exception.IsInfrastructureFailure(store.storeFailure("redis token store put failed", nil, ctx, ctx, replyErr)) {
            t.Fatalf("%s: expected marked %t", reply, marked)
        }
    }

    if false == exception.IsInfrastructureFailure(store.storeFailure("redis token store put failed", nil, ctx, nil, errors.New("dial tcp: connection refused"))) {
        t.Fatal("expected a store that could not be reached marked")
    }

    cancelledContext, cancel := context.WithCancel(ctx)
    cancel()
    if false == exception.IsInfrastructureFailure(store.storeFailure("redis token store put failed", nil, cancelledContext, nil, nil)) {
        t.Fatal("expected the caller's own end to stay marked, as the token store documents it")
    }
}

func revokeAllError(_ securitycontract.RevocationGeneration, revokeErr error) error {
    return revokeErr
}

/* leadClock reads the real clock moved ahead by the lead, as a node whose clock runs ahead would */
type leadClock struct {
    lead atomic.Int64
}

func (instance *leadClock) Now() time.Time {
    return time.Now().Add(time.Duration(instance.lead.Load()))
}

func (instance *leadClock) NewTicker(interval time.Duration) clockcontract.Ticker {
    return melodyclock.NewSystemClock().NewTicker(interval)
}

func (instance *leadClock) NewTimer(duration time.Duration) clockcontract.Timer {
    return melodyclock.NewSystemClock().NewTimer(duration)
}

func TestRedisTokenStore_PassesTheTokenStoreConformanceTable(t *testing.T) {
    client := newTokenStoreClient(t)

    tokenstoretest.Run(t, func(t *testing.T, options tokenstoretest.FactoryOptions) tokenstoretest.Harness {
        storeClock := &leadClock{}
        prefix := "melody:token:test:conformance:" + t.Name()
        store := NewTokenStore(newTestConnection(client), TokenStoreConfig{KeyPrefix: prefix, Clock: storeClock, MaxDeviceGenerations: options.MaxDeviceGenerations})

        clearTokenStorePrefix(t, client, prefix)
        t.Cleanup(func() { clearTokenStorePrefix(t, client, prefix) })

        return tokenstoretest.Harness{
            Store:     store,
            ClockLead: func(lead time.Duration) { storeClock.lead.Store(int64(lead)) },
            LoseGenerations: func(userIdentifier string) {
                client.Do(context.Background(), client.B().Del().Key(store.generationKey(userIdentifier), store.deviceOrderKey(userIdentifier)).Build())
            },
        }
    }, tokenstoretest.Config{})
}

func clearTokenStorePrefix(t *testing.T, client redisclient.Client, prefix string) {
    t.Helper()

    keys, scanErr := client.Do(context.Background(), client.B().Keys().Pattern("{"+prefix+"}*").Build()).AsStrSlice()
    if nil != scanErr {
        t.Fatalf("list the conformance keys: %v", scanErr)
    }

    for _, key := range keys {
        client.Do(context.Background(), client.B().Del().Key(key).Build())
    }
}

func TestRedisTokenStore_AnEntryWithoutAGenerationIsRefusedAsRevoked(t *testing.T) {
    client := newTokenStoreClient(t)
    prefix := "melody:token:test:nogeneration"
    store := NewTokenStore(newTestConnection(client), TokenStoreConfig{KeyPrefix: prefix})
    clearTokenStorePrefix(t, client, prefix)
    defer clearTokenStorePrefix(t, client, prefix)

    if putErr := store.Put(newTokenStoreRuntime(), "written", securitycontract.Claims{UserIdentifier: "nina"}, bound.Of(time.Minute)); nil != putErr {
        t.Fatalf("put: %v", putErr)
    }

    claims, readErr := client.Do(context.Background(), client.B().Hget().Key(store.tokenKey("written")).Field(tokenFieldClaims).Build()).ToString()
    if nil != readErr {
        t.Fatalf("read the written claims: %v", readErr)
    }

    if _, found, lookupErr := store.Lookup(newTokenStoreRuntime(), "written"); false == found || nil != lookupErr {
        t.Fatalf("expected the store's own entry honoured, got found=%v err=%v", found, lookupErr)
    }

    plants := map[string]func(key string) redisclient.Completed{
        "a string entry": func(key string) redisclient.Completed {
            return client.B().Set().Key(key).Value(claims).Build()
        },
        "a hash without the user generation": func(key string) redisclient.Completed {
            return client.B().Hset().Key(key).FieldValue().FieldValue(tokenFieldClaims, claims).FieldValue(tokenFieldUser, "nina").FieldValue(tokenFieldDevice, "").FieldValue(tokenFieldDeviceGeneration, "0").Build()
        },
        "a hash with a malformed generation": func(key string) redisclient.Completed {
            return client.B().Hset().Key(key).FieldValue().FieldValue(tokenFieldClaims, claims).FieldValue(tokenFieldUser, "nina").FieldValue(tokenFieldDevice, "").FieldValue(tokenFieldUserGeneration, "-1").FieldValue(tokenFieldDeviceGeneration, "0").Build()
        },
    }

    for name, plant := range plants {
        tokenString := "planted " + name
        if plantErr := client.Do(context.Background(), plant(store.tokenKey(tokenString))).Error(); nil != plantErr {
            t.Fatalf("%s: plant: %v", name, plantErr)
        }

        if _, found, lookupErr := store.Lookup(newTokenStoreRuntime(), tokenString); true == found || nil != lookupErr {
            t.Fatalf("%s: expected refused as revoked, got found=%v err=%v", name, found, lookupErr)
        }
    }
}

func TestRedisTokenStore_AGenerationTheStoreLostRefusesTheTokensStampedAboveIt(t *testing.T) {
    client := newTokenStoreClient(t)
    prefix := "melody:token:test:lostgeneration"
    store := NewTokenStore(newTestConnection(client), TokenStoreConfig{KeyPrefix: prefix})
    clearTokenStorePrefix(t, client, prefix)
    defer clearTokenStorePrefix(t, client, prefix)

    revokeAllError(store.RevokeAll(newTokenStoreRuntime(), "lena", securitycontract.RevocationOptions{}))
    store.Put(newTokenStoreRuntime(), "stamped-at-one", securitycontract.Claims{UserIdentifier: "lena"}, bound.Of(time.Minute))

    client.Do(context.Background(), client.B().Del().Key(store.generationKey("lena")).Build())

    if _, found, lookupErr := store.Lookup(newTokenStoreRuntime(), "stamped-at-one"); true == found || nil != lookupErr {
        t.Fatalf("expected the token stamped above a lost counter refused, got found=%v err=%v", found, lookupErr)
    }
}

func TestRedisTokenStore_ALostGenerationHashRefusesTheRevokedTokensStampedAtZero(t *testing.T) {
    client := newTokenStoreClient(t)
    prefix := "melody:token:test:lostgenerationzero"
    store := NewTokenStore(newTestConnection(client), TokenStoreConfig{KeyPrefix: prefix})
    clearTokenStorePrefix(t, client, prefix)
    defer clearTokenStorePrefix(t, client, prefix)

    if putErr := store.Put(newTokenStoreRuntime(), "stamped-at-zero", securitycontract.Claims{UserIdentifier: "zora"}, bound.Of(time.Minute)); nil != putErr {
        t.Fatalf("Put: %v", putErr)
    }

    revokeAllError(store.RevokeAll(newTokenStoreRuntime(), "zora", securitycontract.RevocationOptions{}))

    client.Do(context.Background(), client.B().Del().Key(store.generationKey("zora")).Build())

    if _, found, lookupErr := store.Lookup(newTokenStoreRuntime(), "stamped-at-zero"); true == found || nil != lookupErr {
        t.Fatalf("expected the revoked token stamped at zero refused once its generation hash was lost, got found=%v err=%v", found, lookupErr)
    }

    if putErr := store.Put(newTokenStoreRuntime(), "issued-after-the-loss", securitycontract.Claims{UserIdentifier: "zora"}, bound.Of(time.Minute)); nil != putErr {
        t.Fatalf("Put after the loss: %v", putErr)
    }

    if _, found, lookupErr := store.Lookup(newTokenStoreRuntime(), "stamped-at-zero"); true == found || nil != lookupErr {
        t.Fatalf("expected the revoked token stamped at zero refused once a Put recreated the hash, got found=%v err=%v", found, lookupErr)
    }

    if _, found, lookupErr := store.Lookup(newTokenStoreRuntime(), "issued-after-the-loss"); false == found || nil != lookupErr {
        t.Fatalf("expected the token issued after the loss to resolve, got found=%v err=%v", found, lookupErr)
    }
}

func TestRedisTokenStore_AGenerationHashNoRevokeAllRaisedExpiresWithItsTokens(t *testing.T) {
    client := newTokenStoreClient(t)
    prefix := "melody:token:test:generationexpiry"
    store := NewTokenStore(newTestConnection(client), TokenStoreConfig{KeyPrefix: prefix})
    clearTokenStorePrefix(t, client, prefix)
    defer clearTokenStorePrefix(t, client, prefix)

    if putErr := store.Put(newTokenStoreRuntime(), "short", securitycontract.Claims{UserIdentifier: "yara"}, bound.Of(time.Minute)); nil != putErr {
        t.Fatalf("Put: %v", putErr)
    }

    ttl, ttlErr := client.Do(context.Background(), client.B().Pttl().Key(store.generationKey("yara")).Build()).AsInt64()
    if nil != ttlErr || 0 >= ttl {
        t.Fatalf("expected the generation hash a Put created to expire with its token, got pttl %d (%v)", ttl, ttlErr)
    }

    revokeAllError(store.RevokeAll(newTokenStoreRuntime(), "yara", securitycontract.RevocationOptions{}))

    ttl, ttlErr = client.Do(context.Background(), client.B().Pttl().Key(store.generationKey("yara")).Build()).AsInt64()
    if nil != ttlErr || -1 != ttl {
        t.Fatalf("expected a revoke-all to keep the generation hash for good, got pttl %d (%v)", ttl, ttlErr)
    }
}

func TestRedisTokenStore_APutOverAGenerationKeyOfAnotherTypeKeepsTheOldEntry(t *testing.T) {
    client := newTokenStoreClient(t)
    prefix := "melody:token:test:generationwrongtype"
    store := NewTokenStore(newTestConnection(client), TokenStoreConfig{KeyPrefix: prefix})
    clearTokenStorePrefix(t, client, prefix)
    defer clearTokenStorePrefix(t, client, prefix)

    if putErr := store.Put(newTokenStoreRuntime(), "kept", securitycontract.Claims{UserIdentifier: "wanda"}, bound.Of(time.Minute)); nil != putErr {
        t.Fatalf("Put: %v", putErr)
    }

    client.Do(context.Background(), client.B().Del().Key(store.generationKey("wanda")).Build())
    client.Do(context.Background(), client.B().Set().Key(store.generationKey("wanda")).Value("a hand's write").Build())

    if putErr := store.Put(newTokenStoreRuntime(), "kept", securitycontract.Claims{UserIdentifier: "wanda"}, bound.Of(time.Minute)); nil == putErr {
        t.Fatalf("expected the Put over a generation key of another type refused")
    }

    exists, existsErr := client.Do(context.Background(), client.B().Exists().Key(store.tokenKey("kept")).Build()).AsInt64()
    if nil != existsErr || 1 != exists {
        t.Fatalf("expected the refused Put to keep the old entry, got exists %d (%v)", exists, existsErr)
    }
}

func TestRedisTokenStore_ATokenIsAHashCarryingItsGenerations(t *testing.T) {
    client := newTokenStoreClient(t)
    prefix := "melody:token:test:entryshape"
    store := NewTokenStore(newTestConnection(client), TokenStoreConfig{KeyPrefix: prefix})
    clearTokenStorePrefix(t, client, prefix)
    defer clearTokenStorePrefix(t, client, prefix)

    revokeAllError(store.RevokeAll(newTokenStoreRuntime(), "hana", securitycontract.RevocationOptions{}))
    revokeAllError(store.RevokeAll(newTokenStoreRuntime(), "hana", securitycontract.RevocationOptions{DeviceIdentifier: "tablet"}))
    revokeAllError(store.RevokeAll(newTokenStoreRuntime(), "hana", securitycontract.RevocationOptions{DeviceIdentifier: "tablet"}))
    store.Put(newTokenStoreRuntime(), "shaped", securitycontract.Claims{UserIdentifier: "hana", DeviceIdentifier: "tablet"}, bound.Of(time.Minute))

    fields, readErr := client.Do(context.Background(), client.B().Hgetall().Key(store.tokenKey("shaped")).Build()).AsStrMap()
    if nil != readErr {
        t.Fatalf("read the entry: %v", readErr)
    }

    if "hana" != fields[tokenFieldUser] || "tablet" != fields[tokenFieldDevice] || "1" != fields[tokenFieldUserGeneration] || "2" != fields[tokenFieldDeviceGeneration] || "" == fields[tokenFieldClaims] || "" == fields[tokenFieldIncarnation] {
        t.Fatalf("expected the entry to carry its user, device and the generations 1 and 2, got %v", fields)
    }
}

func plantTokenHash(client redisclient.Client, key string, claims string, userIdentifier string) redisclient.Completed {
    return client.B().Hset().Key(key).FieldValue().
        FieldValue(tokenFieldClaims, claims).
        FieldValue(tokenFieldUser, userIdentifier).
        FieldValue(tokenFieldDevice, "").
        FieldValue(tokenFieldUserGeneration, "0").
        FieldValue(tokenFieldDeviceGeneration, "0").
        Build()
}

func TestRedisTokenStore_ALostGenerationHashKeepsARevokedJwtRefused(t *testing.T) {
    client := newTokenStoreClient(t)
    prefix := "melody:token:test:lost-jwt"
    store := NewTokenStore(newTestConnection(client), TokenStoreConfig{KeyPrefix: prefix})
    clearTokenStorePrefix(t, client, prefix)
    t.Cleanup(func() { clearTokenStorePrefix(t, client, prefix) })

    ring := melodysecurity.NewJwtKeyRing(melodysecurity.JwtKeyRingConfig{
        Keys:         []securitycontract.JwtKey{{KeyId: "hmac-1", Algorithm: melodysecurity.JwtAlgorithmHs256, Secret: []byte("secret-padded-to-the-hs256-minimum")}},
        CurrentKeyId: "hmac-1",
    })
    issuer := melodysecurity.NewJwtIssuer(ring, melodysecurity.JwtIssuerConfig{})
    validator := melodysecurity.NewJwtTokenValidator(ring, melodysecurity.JwtTokenValidatorConfig{RevocationGenerationStore: store})

    generation, readErr := store.RevocationGeneration(newTokenStoreRuntime(), "alice", securitycontract.RevocationOptions{})
    if nil != readErr {
        t.Fatalf("read the generation: %v", readErr)
    }

    tokenString, issueErr := issuer.Issue(newTokenStoreRuntime(), melodysecurity.JwtIssueOptions{Subject: "alice", Ttl: bound.Of(time.Hour), RevocationGeneration: &generation})
    if nil != issueErr {
        t.Fatalf("issue: %v", issueErr)
    }

    if _, validateErr := validator.Validate(newTokenStoreRuntime(), tokenString); nil != validateErr {
        t.Fatalf("expected the token accepted before the revoke-all, got %v", validateErr)
    }

    if _, revokeErr := store.RevokeAll(newTokenStoreRuntime(), "alice", securitycontract.RevocationOptions{}); nil != revokeErr {
        t.Fatalf("RevokeAll: %v", revokeErr)
    }

    client.Do(context.Background(), client.B().Del().Key(store.generationKey("alice")).Build())

    current, _ := store.RevocationGeneration(newTokenStoreRuntime(), "alice", securitycontract.RevocationOptions{})
    if current.User != generation.User || current.Device != generation.Device {
        t.Fatalf("expected the recreated hash back at the token's counters, got %+v against %+v", current, generation)
    }

    if _, validateErr := validator.Validate(newTokenStoreRuntime(), tokenString); nil == validateErr || "jwt was issued under a revoked generation" != validateErr.Error() {
        t.Fatalf("expected the revoked token refused after the hash was lost, got %v", validateErr)
    }

    pttl, pttlErr := client.Do(context.Background(), client.B().Pttl().Key(store.generationKey("alice")).Build()).AsInt64()
    if nil != pttlErr || -1 != pttl {
        t.Fatalf("expected the hash a generation read created persistent, got pttl %d (%v)", pttl, pttlErr)
    }
}

type replicaStandInClient struct {
    redisclient.Client
    replica *unreachableReplicaNode
}

func (instance *replicaStandInClient) Nodes() map[string]redisclient.Client {
    nodes := instance.Client.Nodes()
    nodes["replica.invalid:6379"] = instance.replica

    return nodes
}

type unreachableReplicaNode struct {
    redisclient.Client
    commands atomic.Int64
}

func (instance *unreachableReplicaNode) Do(ctx context.Context, command redisclient.Completed) redisclient.RedisResult {
    instance.commands.Add(1)
    /* a deadline already passed, as a node that is down answers; a cancellation would read as another caller's and be run again */
    expired, cancel := context.WithDeadline(ctx, time.Now().Add(-time.Second))
    defer cancel()

    return instance.Client.Do(expired, command)
}

func TestRedisTokenStore_PurgeExpiredSkipsAReplicaThatIsDown(t *testing.T) {
    client := newTokenStoreClient(t)

    var liveNode redisclient.Client
    for _, node := range client.Nodes() {
        liveNode = node
    }

    replica := &unreachableReplicaNode{Client: liveNode}
    store := NewTokenStore(newTestConnection(&replicaStandInClient{Client: client, replica: replica}), TokenStoreConfig{KeyPrefix: "melody:token:test:replicadown"})
    store.readNodeRole = func(ctx context.Context, node redisclient.Client) (redisnode.Role, error) {
        role, roleErr := redisnode.ReadRole(ctx, node)
        if _, isStandIn := node.(*unreachableReplicaNode); false == isStandIn {
            role.Replicas = append(role.Replicas, "replica.invalid:6379")
        }

        return role, roleErr
    }

    store.Put(newTokenStoreRuntime(), "token-stale-replica", securitycontract.Claims{UserIdentifier: "replica-grace"}, bound.Of(time.Second))

    time.Sleep(1150 * time.Millisecond)

    pruned, purgeErr := store.PurgeExpired(newTokenStoreRuntime())
    if nil != purgeErr {
        t.Fatalf("expected the replica that is down skipped, got %v", purgeErr)
    }

    if 1 > pruned {
        t.Fatalf("expected the master walked and the stale member pruned, got %d", pruned)
    }

    if 1 != replica.commands.Load() {
        t.Fatalf("expected only the role read sent to the replica, %d commands were", replica.commands.Load())
    }
}

func TestRedisTokenStore_PurgeExpiredFailsOnANodeThatAnswersNoRoleAndNoMasterNames(t *testing.T) {
    client := newTokenStoreClient(t)

    var liveNode redisclient.Client
    for _, node := range client.Nodes() {
        liveNode = node
    }

    store := NewTokenStore(newTestConnection(&replicaStandInClient{Client: client, replica: &unreachableReplicaNode{Client: liveNode}}), TokenStoreConfig{KeyPrefix: "melody:token:test:nodedown"})

    _, purgeErr := store.PurgeExpired(newTokenStoreRuntime())
    if nil == purgeErr || false == strings.Contains(fmt.Sprint(exception.LogContext(purgeErr, exception.LogContextOptions{})), "no master names it a replica") {
        t.Fatalf("expected the walk refused naming the node that may be a master, got %v", purgeErr)
    }
}

func TestRedisTokenStore_ADeadlineEndingAsTheRedialConnectsIsAnsweredAtOnce(t *testing.T) {
    client, storeGate := dialGatedOnOneWire(t)
    store := NewTokenStore(newTestConnection(client), TokenStoreConfig{KeyPrefix: "melody:token:test:redial:" + t.Name(), CallTimeout: bound.Of(5 * time.Second)})

    requireDeadlineExceeded(t, requireAnsweredAtTheDeadlineAsTheRedialConnects(t, client, storeGate, func(runtimeInstance containercontract.Runtime) error {
        _, _, lookupErr := store.Lookup(runtimeInstance, "token")

        return lookupErr
    }))
}

func TestRedisTokenStore_AWriteIsNotFailedByTheCancelledDialOfAnother(t *testing.T) {
    storeOver := func(client redisclient.Client) *TokenStore {
        return NewTokenStore(newTestConnection(client), TokenStoreConfig{})
    }

    for name, testCase := range map[string]struct {
        answer string
        write  func(client redisclient.Client) error
    }{
        "put": {answer: ":1\r\n", write: func(client redisclient.Client) error {
            return storeOver(client).Put(newTokenStoreRuntime(), "token", securitycontract.Claims{UserIdentifier: "user"}, bound.Of(time.Minute))
        }},
        "lookup": {answer: "*0\r\n", write: func(client redisclient.Client) error {
            _, _, lookupErr := storeOver(client).Lookup(newTokenStoreRuntime(), "token")

            return lookupErr
        }},
        "delete": {answer: ":1\r\n", write: func(client redisclient.Client) error {
            return storeOver(client).Delete(newTokenStoreRuntime(), "token")
        }},
        "delete by user batch": {answer: ":1\r\n", write: func(client redisclient.Client) error {
            removed, removeErr := storeOver(client).deleteTokenBatch(context.Background(), client, "index", "user", []string{"token"})
            if nil == removeErr && 1 != removed {
                return fmt.Errorf("removed %d tokens", removed)
            }

            return removeErr
        }},
        "purge batch": {answer: ":1\r\n", write: func(client redisclient.Client) error {
            pruned, pruneErr := storeOver(client).pruneTokenBatch(context.Background(), client, "index", []string{"token"})
            if nil == pruneErr && 1 != pruned {
                return fmt.Errorf("pruned %d entries", pruned)
            }

            return pruneErr
        }},
        "revoke": {answer: "*3\r\n$1\r\n1\r\n$1\r\n0\r\n$11\r\nincarnation\r\n", write: func(client redisclient.Client) error {
            _, revokeErr := storeOver(client).RevokeAll(newTokenStoreRuntime(), "user", securitycontract.RevocationOptions{})

            return revokeErr
        }},
    } {
        t.Run(name, func(t *testing.T) {
            requireRunAgainPastACancelledDial(t, map[string]string{"EVALSHA": testCase.answer}, testCase.write)
        })
    }
}
