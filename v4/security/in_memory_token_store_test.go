package security

import (
    "context"
    "strconv"
    "strings"
    "sync"
    "sync/atomic"
    "testing"
    "time"

    "github.com/precision-soft/melody/v4/bound"
    "github.com/precision-soft/melody/v4/clock"
    clockcontract "github.com/precision-soft/melody/v4/clock/contract"
    "github.com/precision-soft/melody/v4/container"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/container/runtime"
    "github.com/precision-soft/melody/v4/exception"
    securitycontract "github.com/precision-soft/melody/v4/security/contract"
    "github.com/precision-soft/melody/v4/security/tokenstoretest"
)

func tokenStoreRuntime() containercontract.Runtime {
    serviceContainer := container.NewContainer(container.ContainerConfig{})
    return runtime.NewRequest(context.Background(), serviceContainer.NewScope())
}

func TestInMemoryTokenStore_PreservesOriginatingActor(t *testing.T) {
    store := NewInMemoryTokenStore(InMemoryTokenStoreConfig{})

    store.Put(newTestRuntime(), "opaque-actor", securitycontract.Claims{
        UserIdentifier: "billing-service",
        Roles:          []string{"ROLE_SERVICE"},
        OriginatingActor: &securitycontract.ActorData{
            Identifier: "client-42",
            Type:       securitycontract.ActorTypeApiClient,
            Roles:      []string{"ROLE_CLIENT"},
            Attributes: map[string]string{"region": "eu"},
        },
    }, bound.UnlimitedDuration())

    claims, found, lookupErr := store.Lookup(testRuntime(), "opaque-actor")
    if nil != lookupErr || false == found {
        t.Fatalf("expected the token to be found: found=%v err=%v", found, lookupErr)
    }

    if nil == claims.OriginatingActor {
        t.Fatal("expected the originating actor to survive the store round-trip")
    }

    if "client-42" != claims.OriginatingActor.Identifier || "eu" != claims.OriginatingActor.Attributes["region"] {
        t.Fatalf("unexpected actor after round-trip: %+v", claims.OriginatingActor)
    }

    token := NewAuthenticatedTokenFromClaims(claims)
    if _, present := token.OnBehalfOf(); false == present {
        t.Fatal("expected the rebuilt token to carry the actor")
    }
}

func TestInMemoryTokenStore_TtlExpiresToken(t *testing.T) {
    frozen := clock.NewFrozenClock(time.Unix(1000, 0))
    store := NewInMemoryTokenStore(InMemoryTokenStoreConfig{Clock: frozen})
    store.Put(newTestRuntime(), "short-lived", securitycontract.Claims{UserIdentifier: "user-1"}, bound.Of(30*time.Second))

    runtimeInstance := testRuntime()

    if _, found, _ := store.Lookup(runtimeInstance, "short-lived"); false == found {
        t.Fatalf("expected token to resolve before expiry")
    }

    frozen.Advance(time.Minute)

    if _, found, _ := store.Lookup(runtimeInstance, "short-lived"); true == found {
        t.Fatalf("expected token to stop resolving after the ttl elapses")
    }
}

func TestInMemoryTokenStore_DeleteByUserRevokesEveryToken(t *testing.T) {
    store := NewInMemoryTokenStore(InMemoryTokenStoreConfig{})
    store.Put(newTestRuntime(), "token-a", securitycontract.Claims{UserIdentifier: "user-1"}, bound.UnlimitedDuration())
    store.Put(newTestRuntime(), "token-b", securitycontract.Claims{UserIdentifier: "user-1"}, bound.UnlimitedDuration())
    store.Put(newTestRuntime(), "token-c", securitycontract.Claims{UserIdentifier: "user-2"}, bound.UnlimitedDuration())

    runtimeInstance := testRuntime()

    if removed, _ := store.DeleteByUser(newTestRuntime(), "user-1"); 2 != removed {
        t.Fatalf("expected two tokens revoked, got %d", removed)
    }

    if _, found, _ := store.Lookup(runtimeInstance, "token-a"); true == found {
        t.Fatalf("expected token-a to be revoked")
    }
    if _, found, _ := store.Lookup(runtimeInstance, "token-c"); false == found {
        t.Fatalf("expected the other user's token to survive")
    }
}

func TestInMemoryTokenStore_PurgeExpiredDropsElapsedEntries(t *testing.T) {
    frozen := clock.NewFrozenClock(time.Unix(1000, 0))
    store := NewInMemoryTokenStore(InMemoryTokenStoreConfig{Clock: frozen})
    store.Put(newTestRuntime(), "short", securitycontract.Claims{UserIdentifier: "user-1"}, bound.Of(30*time.Second))
    store.Put(newTestRuntime(), "forever", securitycontract.Claims{UserIdentifier: "user-2"}, bound.UnlimitedDuration())

    frozen.Advance(time.Minute)

    if purged, _ := store.PurgeExpired(newTestRuntime()); 1 != purged {
        t.Fatalf("expected exactly one expired entry purged, got %d", purged)
    }

    if _, found, _ := store.Lookup(testRuntime(), "forever"); false == found {
        t.Fatalf("expected the non-expiring token to survive the purge")
    }
}

func TestInMemoryTokenStore_LookupReturnsIsolatedClaims(t *testing.T) {
    store := NewInMemoryTokenStore(InMemoryTokenStoreConfig{})
    store.Put(newTestRuntime(), "opaque-iso", securitycontract.Claims{
        UserIdentifier: "user-1",
        Roles:          []string{"ROLE_USER"},
        Scope:          map[string]any{"company": "acme"},
    }, bound.UnlimitedDuration())

    first, _, _ := store.Lookup(testRuntime(), "opaque-iso")
    first.Roles[0] = "ROLE_ADMIN"
    first.Scope["company"] = "evil"

    second, _, _ := store.Lookup(testRuntime(), "opaque-iso")
    if "ROLE_USER" != second.Roles[0] {
        t.Fatalf("expected stored roles to be isolated from a returned copy, got %v", second.Roles)
    }
    if "acme" != second.Scope["company"] {
        t.Fatalf("expected stored scope to be isolated from a returned copy, got %v", second.Scope)
    }
}

func TestInMemoryTokenStore_LookupDeepCopiesNestedAttributeMap(t *testing.T) {
    store := NewInMemoryTokenStore(InMemoryTokenStoreConfig{})
    runtimeInstance := tokenStoreRuntime()

    store.Put(newTestRuntime(), "tok", securitycontract.Claims{
        UserIdentifier: "u1",
        Attributes: map[string]any{
            "meta": map[string]any{"x": 1},
        },
    }, bound.UnlimitedDuration())

    firstClaims, found, err := store.Lookup(runtimeInstance, "tok")
    if nil != err || false == found {
        t.Fatalf("lookup failed: found=%v err=%v", found, err)
    }

    firstClaims.Attributes["meta"].(map[string]any)["x"] = 99

    secondClaims, _, _ := store.Lookup(runtimeInstance, "tok")
    if 99 == secondClaims.Attributes["meta"].(map[string]any)["x"] {
        t.Fatalf("mutating a nested map returned by Lookup corrupted the stored entry")
    }
}

func TestInMemoryTokenStore_LookupDeepCopiesImpersonatorSubtree(t *testing.T) {
    store := NewInMemoryTokenStore(InMemoryTokenStoreConfig{})
    runtimeInstance := tokenStoreRuntime()

    store.Put(newTestRuntime(), "tok-imp", securitycontract.Claims{
        UserIdentifier: "billing-service",
        OriginatingActor: &securitycontract.ActorData{
            Identifier: "client-42",
            Type:       securitycontract.ActorTypeUser,
            Impersonator: &securitycontract.ActorData{
                Identifier: "admin-7",
                Type:       securitycontract.ActorTypeUser,
                Roles:      []string{"ROLE_ADMIN"},
                Attributes: map[string]string{"region": "eu"},
            },
        },
    }, bound.UnlimitedDuration())

    first, found, err := store.Lookup(runtimeInstance, "tok-imp")
    if nil != err || false == found {
        t.Fatalf("lookup failed: found=%v err=%v", found, err)
    }

    first.OriginatingActor.Impersonator.Roles[0] = "ROLE_PWNED"
    first.OriginatingActor.Impersonator.Attributes["region"] = "evil"

    second, _, _ := store.Lookup(runtimeInstance, "tok-imp")
    if "ROLE_ADMIN" != second.OriginatingActor.Impersonator.Roles[0] {
        t.Fatalf("mutating a returned impersonator role corrupted the stored entry, got %v", second.OriginatingActor.Impersonator.Roles)
    }
    if "eu" != second.OriginatingActor.Impersonator.Attributes["region"] {
        t.Fatalf("mutating a returned impersonator attribute corrupted the stored entry, got %v", second.OriginatingActor.Impersonator.Attributes)
    }
}

func TestInMemoryTokenStore_PutDeepCopiesImpersonatorSubtree(t *testing.T) {
    store := NewInMemoryTokenStore(InMemoryTokenStoreConfig{})
    runtimeInstance := tokenStoreRuntime()

    original := securitycontract.Claims{
        UserIdentifier: "billing-service",
        OriginatingActor: &securitycontract.ActorData{
            Identifier: "client-42",
            Type:       securitycontract.ActorTypeUser,
            Impersonator: &securitycontract.ActorData{
                Identifier: "admin-7",
                Type:       securitycontract.ActorTypeUser,
                Roles:      []string{"ROLE_ADMIN"},
            },
        },
    }

    store.Put(newTestRuntime(), "tok-imp-put", original, bound.UnlimitedDuration())

    original.OriginatingActor.Impersonator.Roles[0] = "ROLE_PWNED"

    stored, found, err := store.Lookup(runtimeInstance, "tok-imp-put")
    if nil != err || false == found {
        t.Fatalf("lookup failed: found=%v err=%v", found, err)
    }

    if "ROLE_ADMIN" != stored.OriginatingActor.Impersonator.Roles[0] {
        t.Fatalf("mutating the caller's impersonator after Put corrupted the stored entry, got %v", stored.OriginatingActor.Impersonator.Roles)
    }
}

func TestInMemoryTokenStore_CyclicImpersonatorChainTerminates(t *testing.T) {
    store := NewInMemoryTokenStore(InMemoryTokenStoreConfig{})
    runtimeInstance := tokenStoreRuntime()

    actor := &securitycontract.ActorData{
        Identifier: "client-42",
        Type:       securitycontract.ActorTypeUser,
        Roles:      []string{"ROLE_USER"},
    }
    actor.Impersonator = actor

    store.Put(newTestRuntime(), "tok-cycle", securitycontract.Claims{
        UserIdentifier:   "billing-service",
        OriginatingActor: actor,
    }, bound.UnlimitedDuration())

    stored, found, err := store.Lookup(runtimeInstance, "tok-cycle")
    if nil != err || false == found {
        t.Fatalf("lookup failed: found=%v err=%v", found, err)
    }

    if nil == stored.OriginatingActor || "client-42" != stored.OriginatingActor.Identifier {
        t.Fatalf("expected the cyclic actor to round-trip its top link, got %+v", stored.OriginatingActor)
    }
}

func TestInMemoryTokenStore_PutDeepCopiesNestedScopeMap(t *testing.T) {
    store := NewInMemoryTokenStore(InMemoryTokenStoreConfig{})
    runtimeInstance := tokenStoreRuntime()

    original := securitycontract.Claims{
        UserIdentifier: "u1",
        Scope: map[string]any{
            "ns": map[string]any{"read": true},
        },
    }

    store.Put(newTestRuntime(), "tok", original, bound.UnlimitedDuration())

    original.Scope["ns"].(map[string]any)["read"] = false

    claims, found, err := store.Lookup(runtimeInstance, "tok")
    if nil != err || false == found {
        t.Fatalf("lookup failed: found=%v err=%v", found, err)
    }

    if false == claims.Scope["ns"].(map[string]any)["read"].(bool) {
        t.Fatalf("mutating the caller's Scope map after Put corrupted the stored entry")
    }
}

func TestInMemoryTokenStore_ClonedClaimsCarryEveryField(t *testing.T) {
    frozen := clock.NewFrozenClock(time.Unix(1000, 0))
    store := NewInMemoryTokenStore(InMemoryTokenStoreConfig{Clock: frozen})
    runtimeInstance := tokenStoreRuntime()

    store.Put(newTestRuntime(), "tok", securitycontract.Claims{UserIdentifier: "u1", DeviceIdentifier: "phone"}, bound.UnlimitedDuration())

    claims, found, err := store.Lookup(runtimeInstance, "tok")
    if nil != err || false == found {
        t.Fatalf("lookup failed: found=%v err=%v", found, err)
    }

    if "phone" != claims.DeviceIdentifier {
        t.Fatalf("the device identifier did not survive the clone, got %q", claims.DeviceIdentifier)
    }

    if false == claims.IssuedAt.Equal(frozen.Now()) {
        t.Fatalf("the issue instant did not survive the clone, got %v", claims.IssuedAt)
    }
}

func TestInMemoryTokenStore_PutAlwaysStampsTheIssueInstant(t *testing.T) {
    frozen := clock.NewFrozenClock(time.Unix(1000, 0))
    store := NewInMemoryTokenStore(InMemoryTokenStoreConfig{Clock: frozen})
    runtimeInstance := tokenStoreRuntime()

    store.Put(newTestRuntime(), "tok", securitycontract.Claims{UserIdentifier: "u1", IssuedAt: time.Unix(500, 0)}, bound.UnlimitedDuration())

    claims, found, err := store.Lookup(runtimeInstance, "tok")
    if false == found || nil != err {
        t.Fatalf("expected the token found: found=%v err=%v", found, err)
    }

    if false == claims.IssuedAt.Equal(frozen.Now()) {
        t.Fatalf("expected the store's clock to stamp %v, got %v", frozen.Now(), claims.IssuedAt)
    }
}

func TestNewInMemoryTokenStore_ANilClockIsTheSystemClock(t *testing.T) {
    store := NewInMemoryTokenStore(InMemoryTokenStoreConfig{})
    before := time.Now()

    store.Put(newTestRuntime(), "tok", securitycontract.Claims{UserIdentifier: "u1"}, bound.UnlimitedDuration())

    claims, found, _ := store.Lookup(tokenStoreRuntime(), "tok")
    if false == found || true == claims.IssuedAt.Before(before.Add(-time.Second)) || true == claims.IssuedAt.After(time.Now().Add(time.Second)) {
        t.Fatalf("expected the issue stamp from the system clock, got %v (found=%t)", claims.IssuedAt, found)
    }
}

func TestInMemoryTokenStore_PutRefusesAnAbsentTtlAndOneUnderASecond(t *testing.T) {
    for _, ttl := range []bound.Duration{{}, bound.Of(time.Second - time.Nanosecond), bound.Of(time.Duration(0)), bound.Of(-time.Second)} {
        putErr := NewInMemoryTokenStore(InMemoryTokenStoreConfig{}).Put(newTestRuntime(), "tok", securitycontract.Claims{UserIdentifier: "u1"}, ttl)
        expectErrorNamingField(t, putErr, securitycontract.TokenTtlRule().Name)

        if true == exception.AnswersUnavailable(putErr) {
            t.Fatalf("expected a refused ttl to be an unmarked error, got %v", putErr)
        }
    }
}

type gateClock struct {
    inner    clockcontract.Clock
    entered  chan struct{}
    release  chan struct{}
    gateOnce sync.Once
}

func (instance *gateClock) Now() time.Time {
    instance.gateOnce.Do(func() {
        close(instance.entered)
        <-instance.release
    })

    return instance.inner.Now()
}

func (instance *gateClock) NewTicker(interval time.Duration) clockcontract.Ticker {
    return instance.inner.NewTicker(interval)
}

func (instance *gateClock) NewTimer(duration time.Duration) clockcontract.Timer {
    return clock.NewSystemClock().NewTimer(duration)
}

func TestInMemoryTokenStore_PutStampsAndInsertsAtomicallyAgainstRevokeAll(t *testing.T) {
    frozen := clock.NewFrozenClock(time.Unix(1000, 0))
    gate := &gateClock{inner: frozen, entered: make(chan struct{}), release: make(chan struct{})}
    store := NewInMemoryTokenStore(InMemoryTokenStoreConfig{Clock: gate})

    putDone := make(chan struct{})
    go func() {
        store.Put(newTestRuntime(), "tok", securitycontract.Claims{UserIdentifier: "u1"}, bound.UnlimitedDuration())
        close(putDone)
    }()

    <-gate.entered

    revokeDone := make(chan struct{})
    go func() {
        store.RevokeAll(newTestRuntime(), "u1", securitycontract.RevocationOptions{})
        close(revokeDone)
    }()

    select {
    case <-revokeDone:
        t.Fatal("RevokeAll completed while put held the store's lock, so a generation could still move between the stamp and the insert")
    case <-time.After(50 * time.Millisecond):
    }

    close(gate.release)
    <-putDone
    <-revokeDone

    if _, found, _ := store.Lookup(newTestRuntime(), "tok"); true == found {
        t.Fatal("expected the token stored before the revoke-all revoked")
    }
}

func TestInMemoryTokenStore_ConcurrentRevokeAndLookupIsRaceFree(t *testing.T) {
    store := NewInMemoryTokenStore(InMemoryTokenStoreConfig{})
    runtimeInstance := tokenStoreRuntime()

    store.Put(newTestRuntime(), "tok", securitycontract.Claims{UserIdentifier: "u1", DeviceIdentifier: "phone"}, bound.UnlimitedDuration())

    waitGroup := sync.WaitGroup{}
    failures := atomic.Int64{}

    for worker := 0; worker < 8; worker++ {
        waitGroup.Add(2)

        go func() {
            defer waitGroup.Done()

            for round := 0; round < 200; round++ {
                if _, revokeErr := store.RevokeAll(newTestRuntime(), "u1", securitycontract.RevocationOptions{DeviceIdentifier: "phone"}); nil != revokeErr {
                    failures.Add(1)
                }
            }
        }()

        go func() {
            defer waitGroup.Done()

            for round := 0; round < 200; round++ {
                if _, _, lookupErr := store.Lookup(runtimeInstance, "tok"); nil != lookupErr {
                    failures.Add(1)
                }
            }
        }()
    }

    waitGroup.Wait()

    if 0 != failures.Load() {
        t.Fatalf("expected every concurrent revoke and lookup answered without an error, got %d errors", failures.Load())
    }

    if generation, _ := store.RevocationGeneration(runtimeInstance, "u1", securitycontract.RevocationOptions{DeviceIdentifier: "phone"}); 1600 != generation.Device {
        t.Fatalf("expected the 1,600 revocations counted, got %+v", generation)
    }

    if _, found, lookupErr := store.Lookup(runtimeInstance, "tok"); true == found || nil != lookupErr {
        t.Fatalf("expected the token revoked once the revocations settled, found %v, error %v", found, lookupErr)
    }
}

func TestInMemoryTokenStore_PutForAnotherUserLeavesThePreviousUsersIndex(t *testing.T) {
    store := NewInMemoryTokenStore(InMemoryTokenStoreConfig{})
    store.Put(newTestRuntime(), "shared", securitycontract.Claims{UserIdentifier: "alice"}, bound.UnlimitedDuration())
    store.Put(newTestRuntime(), "shared", securitycontract.Claims{UserIdentifier: "bob"}, bound.UnlimitedDuration())

    if removed, _ := store.DeleteByUser(newTestRuntime(), "alice"); 0 != removed {
        t.Fatalf("expected alice to hold no token, removed %d", removed)
    }

    claims, found, err := store.Lookup(testRuntime(), "shared")
    if nil != err || false == found || "bob" != claims.UserIdentifier {
        t.Fatalf("expected bob's token kept, got %+v found=%v err=%v", claims, found, err)
    }
}

func TestInMemoryTokenStore_PurgeExpiredDropsTheRevokedTokensAndKeepsEveryGeneration(t *testing.T) {
    frozenClock := clock.NewFrozenClock(time.Now())
    store := NewInMemoryTokenStore(InMemoryTokenStoreConfig{Clock: frozenClock})

    store.Put(newTestRuntime(), "revoked", securitycontract.Claims{UserIdentifier: "user"}, bound.UnlimitedDuration())
    store.Put(newTestRuntime(), "other-device", securitycontract.Claims{UserIdentifier: "device-user", DeviceIdentifier: "phone"}, bound.UnlimitedDuration())

    store.RevokeAll(newTestRuntime(), "user", securitycontract.RevocationOptions{})
    store.RevokeAll(newTestRuntime(), "device-user", securitycontract.RevocationOptions{DeviceIdentifier: "tablet"})

    store.Put(newTestRuntime(), "after", securitycontract.Claims{UserIdentifier: "user"}, bound.UnlimitedDuration())

    frozenClock.Advance(365 * 24 * time.Hour)
    if purged, _ := store.PurgeExpired(newTestRuntime()); 1 != purged {
        t.Fatalf("expected the revoked token alone purged, got %d", purged)
    }

    for token, wanted := range map[string]bool{"revoked": false, "after": true, "other-device": true} {
        if _, found, _ := store.Lookup(tokenStoreRuntime(), token); wanted != found {
            t.Fatalf("token %q: expected found %t after the purge", token, wanted)
        }
    }

    if generation, _ := store.RevocationGeneration(newTestRuntime(), "user", securitycontract.RevocationOptions{}); 1 != generation.User {
        t.Fatalf("expected the purge to keep the user's generation, a counter dropped would start again from zero, got %+v", generation)
    }
}

func TestInMemoryTokenStore_AWriteSweepsTheLapsedEntriesOnceTheIntervalPassed(t *testing.T) {
    frozen := clock.NewFrozenClock(time.Unix(1000, 0))
    store := NewInMemoryTokenStore(InMemoryTokenStoreConfig{Clock: frozen, SweepInterval: bound.Of(time.Minute)})

    store.Put(newTestRuntime(), "lapsing", securitycontract.Claims{UserIdentifier: "u1"}, bound.Of(time.Second))

    frozen.Advance(30 * time.Second)
    store.Put(newTestRuntime(), "second", securitycontract.Claims{UserIdentifier: "u2"}, bound.Of(time.Hour))
    if _, held := store.entriesByToken["lapsing"]; false == held {
        t.Fatal("expected no sweep before the interval passed")
    }

    frozen.Advance(31 * time.Second)
    store.Put(newTestRuntime(), "third", securitycontract.Claims{UserIdentifier: "u3"}, bound.Of(time.Hour))
    if _, held := store.entriesByToken["lapsing"]; true == held {
        t.Fatal("expected the lapsed entry swept by the write after the interval")
    }

    if _, indexed := store.tokensByUser["u1"]; true == indexed {
        t.Fatal("expected the lapsed entry's user index swept with it")
    }
}

func TestInMemoryTokenStore_AnUnlimitedSweepIntervalLeavesThePurgeToTheCaller(t *testing.T) {
    frozen := clock.NewFrozenClock(time.Unix(1000, 0))
    store := NewInMemoryTokenStore(InMemoryTokenStoreConfig{Clock: frozen, SweepInterval: bound.UnlimitedDuration()})

    store.Put(newTestRuntime(), "lapsing", securitycontract.Claims{UserIdentifier: "u1"}, bound.Of(time.Second))
    frozen.Advance(time.Hour)
    store.Put(newTestRuntime(), "second", securitycontract.Claims{UserIdentifier: "u2"}, bound.Of(time.Hour))

    if _, held := store.entriesByToken["lapsing"]; false == held {
        t.Fatal("expected no sweep when the interval is unlimited")
    }
}

func TestNewInMemoryTokenStore_RefusesASweepIntervalUnderAMillisecond(t *testing.T) {
    expectPanicNamingField(t, "InMemoryTokenStoreConfig.SweepInterval", func() {
        NewInMemoryTokenStore(InMemoryTokenStoreConfig{SweepInterval: bound.Of(time.Microsecond)})
    })
}

func TestInMemoryTokenStore_ARevocationAloneSweepsTheLapsedTokensAndKeepsEveryGeneration(t *testing.T) {
    frozen := clock.NewFrozenClock(time.Unix(1000, 0))
    store := NewInMemoryTokenStore(InMemoryTokenStoreConfig{Clock: frozen, SweepInterval: bound.Of(time.Minute)})

    store.Put(newTestRuntime(), "lapsing", securitycontract.Claims{UserIdentifier: "u1"}, bound.Of(time.Second))
    store.RevokeAll(newTestRuntime(), "u2", securitycontract.RevocationOptions{})

    frozen.Advance(2 * time.Minute)
    store.RevokeAll(newTestRuntime(), "u3", securitycontract.RevocationOptions{})

    if _, held := store.entriesByToken["lapsing"]; true == held {
        t.Fatal("expected a revocation to sweep the lapsed token")
    }

    store.PurgeExpired(newTestRuntime())
    if _, kept := store.generationsByUser["u2"]; false == kept {
        t.Fatal("expected the sweep and the purge to keep every generation")
    }
}

func TestInMemoryTokenStore_ADeleteSweepsTheLapsedTokens(t *testing.T) {
    frozen := clock.NewFrozenClock(time.Unix(1000, 0))
    store := NewInMemoryTokenStore(InMemoryTokenStoreConfig{Clock: frozen, SweepInterval: bound.Of(time.Minute)})

    store.Put(newTestRuntime(), "lapsing", securitycontract.Claims{UserIdentifier: "u1"}, bound.Of(time.Second))
    store.Put(newTestRuntime(), "other", securitycontract.Claims{UserIdentifier: "u2"}, bound.Of(time.Second))

    frozen.Advance(2 * time.Minute)
    store.Delete(newTestRuntime(), "absent")
    if _, held := store.entriesByToken["lapsing"]; true == held {
        t.Fatal("expected a Delete to sweep")
    }

    store.Put(newTestRuntime(), "third", securitycontract.Claims{UserIdentifier: "u3"}, bound.Of(time.Second))
    frozen.Advance(2 * time.Minute)
    store.DeleteByUser(newTestRuntime(), "nobody")
    if _, held := store.entriesByToken["third"]; true == held {
        t.Fatal("expected a DeleteByUser to sweep")
    }
}

func TestInMemoryTokenStore_AClockSteppedBackSweepsOnTheNextWrite(t *testing.T) {
    frozen := clock.NewFrozenClock(time.Unix(100000, 0))
    store := NewInMemoryTokenStore(InMemoryTokenStoreConfig{Clock: frozen, SweepInterval: bound.Of(time.Minute)})

    store.Put(newTestRuntime(), "first", securitycontract.Claims{UserIdentifier: "u1"}, bound.Of(time.Second))
    store.entriesByToken["lapsed"] = tokenEntry{claims: securitycontract.Claims{UserIdentifier: "u9"}, expiresAt: time.Unix(10, 0)}

    frozen.TravelTo(time.Unix(50000, 0))
    store.Put(newTestRuntime(), "second", securitycontract.Claims{UserIdentifier: "u2"}, bound.Of(time.Hour))

    if _, held := store.entriesByToken["lapsed"]; true == held {
        t.Fatal("expected a write after the clock stepped back to sweep")
    }
}

func TestNewInMemoryTokenStore_RefusesASweepIntervalUnderASecond(t *testing.T) {
    expectPanicNamingField(t, "InMemoryTokenStoreConfig.SweepInterval", func() {
        NewInMemoryTokenStore(InMemoryTokenStoreConfig{SweepInterval: bound.Of(500 * time.Millisecond)})
    })
}

func fillTokenStore(t *testing.T, store *InMemoryTokenStore, ttl bound.Duration, tokens ...string) {
    t.Helper()

    for _, tokenString := range tokens {
        if putErr := store.Put(newTestRuntime(), tokenString, securitycontract.Claims{UserIdentifier: "u-" + tokenString}, ttl); nil != putErr {
            t.Fatalf("put %s: %v", tokenString, putErr)
        }
    }
}

func TestInMemoryTokenStore_PutAtTheCeilingIsRefusedMarkedAndFull(t *testing.T) {
    store := NewInMemoryTokenStore(InMemoryTokenStoreConfig{MaxEntries: bound.Of(2)})
    fillTokenStore(t, store, bound.UnlimitedDuration(), "a", "b")

    putErr := store.Put(newTestRuntime(), "c", securitycontract.Claims{UserIdentifier: "u-c"}, bound.UnlimitedDuration())
    if false == exception.AnswersUnavailable(putErr) || false == exception.ChainIs(putErr, ErrTokenStoreFull) {
        t.Fatalf("expected a marked refusal carrying ErrTokenStoreFull, got %v", putErr)
    }

    if refusalContext := exception.LogContext(putErr, exception.LogContextOptions{}); "InMemoryTokenStoreConfig.MaxEntries" != refusalContext["field"] || 2 != refusalContext["maxEntries"] {
        t.Fatalf("expected the refusal to name the field and the ceiling, got %v", refusalContext)
    }
}

func TestInMemoryTokenStore_AnOverwriteAtTheCeilingIsAdmitted(t *testing.T) {
    store := NewInMemoryTokenStore(InMemoryTokenStoreConfig{MaxEntries: bound.Of(2)})
    fillTokenStore(t, store, bound.UnlimitedDuration(), "a", "b")

    if putErr := store.Put(newTestRuntime(), "a", securitycontract.Claims{UserIdentifier: "u-other"}, bound.UnlimitedDuration()); nil != putErr {
        t.Fatalf("expected an overwrite at the ceiling to be admitted, got %v", putErr)
    }

    if claims, found, _ := store.Lookup(newTestRuntime(), "a"); false == found || "u-other" != claims.UserIdentifier {
        t.Fatalf("expected the overwritten claims, got %+v (found=%t)", claims, found)
    }
}

func TestInMemoryTokenStore_TheCeilingSweepsLapsedAndRevokedTokensBeforeRefusing(t *testing.T) {
    frozen := clock.NewFrozenClock(time.Unix(1000, 0))
    store := NewInMemoryTokenStore(InMemoryTokenStoreConfig{MaxEntries: bound.Of(2), SweepInterval: bound.UnlimitedDuration(), Clock: frozen})
    fillTokenStore(t, store, bound.Of(time.Second), "lapsing")
    fillTokenStore(t, store, bound.UnlimitedDuration(), "kept")

    frozen.Advance(2 * time.Second)

    if putErr := store.Put(newTestRuntime(), "after-lapse", securitycontract.Claims{UserIdentifier: "u-after"}, bound.UnlimitedDuration()); nil != putErr {
        t.Fatalf("expected the lapsed token swept to make room, got %v", putErr)
    }

    revoking := NewInMemoryTokenStore(InMemoryTokenStoreConfig{MaxEntries: bound.Of(1), SweepInterval: bound.UnlimitedDuration(), Clock: frozen})
    fillTokenStore(t, revoking, bound.UnlimitedDuration(), "revoked")

    frozen.Advance(time.Second)

    if _, revokeErr := revoking.RevokeAll(newTestRuntime(), "u-revoked", securitycontract.RevocationOptions{}); nil != revokeErr {
        t.Fatalf("revoke: %v", revokeErr)
    }

    if putErr := revoking.Put(newTestRuntime(), "after-revocation", securitycontract.Claims{UserIdentifier: "u-after"}, bound.UnlimitedDuration()); nil != putErr {
        t.Fatalf("expected the revoked token swept to make room, got %v", putErr)
    }
}

func TestInMemoryTokenStore_ARefusedPutEvictsNothing(t *testing.T) {
    store := NewInMemoryTokenStore(InMemoryTokenStoreConfig{MaxEntries: bound.Of(2)})
    fillTokenStore(t, store, bound.UnlimitedDuration(), "a", "b")

    if putErr := store.Put(newTestRuntime(), "c", securitycontract.Claims{UserIdentifier: "u-c"}, bound.UnlimitedDuration()); nil == putErr {
        t.Fatalf("expected the put at the ceiling refused")
    }

    for _, tokenString := range []string{"a", "b"} {
        if _, found, _ := store.Lookup(newTestRuntime(), tokenString); false == found {
            t.Fatalf("expected %s kept after a refused put", tokenString)
        }
    }

    if _, found, _ := store.Lookup(newTestRuntime(), "c"); true == found {
        t.Fatalf("expected the refused token absent")
    }
}

func TestInMemoryTokenStore_RevokeAllAtTheCeilingIsAdmitted(t *testing.T) {
    store := NewInMemoryTokenStore(InMemoryTokenStoreConfig{MaxEntries: bound.Of(1)})
    fillTokenStore(t, store, bound.UnlimitedDuration(), "a")

    generation, revokeErr := store.RevokeAll(newTestRuntime(), "someone-else", securitycontract.RevocationOptions{})
    if nil != revokeErr {
        t.Fatalf("expected a revocation at the ceiling admitted, got %v", revokeErr)
    }

    if 1 != generation.User {
        t.Fatalf("expected the generation raised, got %+v", generation)
    }
}

func TestInMemoryTokenStore_MaxEntriesDefaultsToAHundredThousand(t *testing.T) {
    if maxEntries := NewInMemoryTokenStore(InMemoryTokenStoreConfig{}).maxEntries; 100_000 != maxEntries {
        t.Fatalf("expected 100,000 by default, got %d", maxEntries)
    }
}

func TestInMemoryTokenStore_UnlimitedMaxEntriesIsTheDoor(t *testing.T) {
    store := NewInMemoryTokenStore(InMemoryTokenStoreConfig{MaxEntries: bound.UnlimitedCount(), SweepInterval: bound.UnlimitedDuration()})
    runtimeInstance := newTestRuntime()

    for index := 0; index <= 100_000; index++ {
        if putErr := store.Put(runtimeInstance, strconv.Itoa(index), securitycontract.Claims{UserIdentifier: "u"}, bound.UnlimitedDuration()); nil != putErr {
            t.Fatalf("expected an unlimited store to admit token %d, got %v", index, putErr)
        }
    }
}

func TestInMemoryTokenStore_MaxEntriesBelowOneIsRefusedAtConstruction(t *testing.T) {
    expectPanicNamingField(t, "InMemoryTokenStoreConfig.MaxEntries", func() {
        NewInMemoryTokenStore(InMemoryTokenStoreConfig{MaxEntries: bound.Of(0)})
    })
}

func TestInMemoryTokenStore_AFullStoreDoesNotWalkEveryEntryPerRefusedPut(t *testing.T) {
    frozen := clock.NewFrozenClock(time.Unix(1000, 0))
    store := NewInMemoryTokenStore(InMemoryTokenStoreConfig{MaxEntries: bound.Of(2), SweepInterval: bound.UnlimitedDuration(), Clock: frozen})
    fillTokenStore(t, store, bound.Of(time.Hour), "a")
    fillTokenStore(t, store, bound.UnlimitedDuration(), "b")

    for range 2 {
        frozen.Advance(time.Minute)

        if putErr := store.Put(newTestRuntime(), "c", securitycontract.Claims{UserIdentifier: "u-c"}, bound.UnlimitedDuration()); nil == putErr {
            t.Fatalf("expected the put at the ceiling refused")
        }

        if false == store.lastSweep.IsZero() {
            t.Fatalf("expected no sweep while nothing could have lapsed, got one at %v", store.lastSweep)
        }
    }
}

func TestInMemoryTokenStore_ArgumentRefusalsAreUnmarkedErrors(t *testing.T) {
    store := NewInMemoryTokenStore(InMemoryTokenStoreConfig{})
    runtimeInstance := newTestRuntime()

    for refusal, call := range map[string]func() error{
        "ttl absent": func() error {
            return store.Put(runtimeInstance, "t", securitycontract.Claims{UserIdentifier: "u"}, bound.Duration{})
        },
        "empty user": func() error {
            _, revokeErr := store.RevokeAll(runtimeInstance, "", securitycontract.RevocationOptions{})

            return revokeErr
        },
        "non-UTF-8 user at Put": func() error {
            return store.Put(runtimeInstance, "t", securitycontract.Claims{UserIdentifier: "\xff"}, bound.UnlimitedDuration())
        },
        "non-UTF-8 user at DeleteByUser": func() error {
            _, deleteErr := store.DeleteByUser(runtimeInstance, "\xff")

            return deleteErr
        },
        "non-UTF-8 user at RevokeAll": func() error {
            _, revokeErr := store.RevokeAll(runtimeInstance, "\xff", securitycontract.RevocationOptions{})

            return revokeErr
        },
    } {
        if refusalErr := call(); nil == refusalErr || true == exception.IsInfrastructureFailure(refusalErr) {
            t.Fatalf("expected the %s refusal to be an unmarked error, got %v", refusal, refusalErr)
        }
    }
}

func TestInMemoryTokenStore_ANonUtf8DeviceIdentifierIsRefusedNamingTheField(t *testing.T) {
    store := NewInMemoryTokenStore(InMemoryTokenStoreConfig{})
    runtimeInstance := newTestRuntime()

    for field, call := range map[string]func() error{
        "Claims.DeviceIdentifier": func() error {
            return store.Put(runtimeInstance, "t", securitycontract.Claims{UserIdentifier: "u", DeviceIdentifier: "phone\xff"}, bound.UnlimitedDuration())
        },
        "RevocationOptions.DeviceIdentifier": func() error {
            _, revokeErr := store.RevokeAll(runtimeInstance, "u", securitycontract.RevocationOptions{DeviceIdentifier: "phone\xff"})

            return revokeErr
        },
    } {
        refusal := call()
        if nil == refusal || false == strings.Contains(refusal.Error(), "device identifier must be valid UTF-8") || true == exception.IsInfrastructureFailure(refusal) {
            t.Fatalf("expected %s refused unmarked as not UTF-8, got %v", field, refusal)
        }

        refusalContext := exception.FromError(refusal).Context()
        if field != refusalContext["field"] || 6 != refusalContext["deviceLength"] {
            t.Fatalf("expected the refusal to name %s and the length, never the bytes, got %v", field, refusalContext)
        }
    }

    if _, found, _ := store.Lookup(runtimeInstance, "t"); true == found {
        t.Fatalf("expected the refused put to store nothing")
    }

    if generation, _ := store.RevocationGeneration(runtimeInstance, "u", securitycontract.RevocationOptions{DeviceIdentifier: "phone\xff"}); (securitycontract.RevocationGeneration{}) != (securitycontract.RevocationGeneration{User: generation.User, Device: generation.Device}) {
        t.Fatalf("expected the refused revocation to raise no generation, got %+v", generation)
    }
}

func TestInMemoryTokenStore_AnIdentifierPastMaxIdentifierBytesIsRefusedNamingTheFieldAndTheLength(t *testing.T) {
    runtimeInstance := newTestRuntime()
    oversized := strings.Repeat("a", 256)
    longest := strings.Repeat("a", 255)

    store := NewInMemoryTokenStore(InMemoryTokenStoreConfig{})

    for field, call := range map[string]func() error{
        "Claims.UserIdentifier": func() error {
            return store.Put(runtimeInstance, "t", securitycontract.Claims{UserIdentifier: oversized}, bound.UnlimitedDuration())
        },
        "Claims.DeviceIdentifier": func() error {
            return store.Put(runtimeInstance, "t", securitycontract.Claims{UserIdentifier: "u", DeviceIdentifier: oversized}, bound.UnlimitedDuration())
        },
        "userIdentifier": func() error {
            _, revokeErr := store.RevokeAll(runtimeInstance, oversized, securitycontract.RevocationOptions{})

            return revokeErr
        },
        "RevocationOptions.DeviceIdentifier": func() error {
            _, revokeErr := store.RevokeAll(runtimeInstance, "u", securitycontract.RevocationOptions{DeviceIdentifier: oversized})

            return revokeErr
        },
    } {
        refusal := call()
        if nil == refusal || true == exception.IsInfrastructureFailure(refusal) {
            t.Fatalf("expected %s of 256 bytes refused unmarked, got %v", field, refusal)
        }

        refusalContext := exception.FromError(refusal).Context()
        if field != refusalContext["field"] || 256 != refusalContext["identifierLength"] || 255 != refusalContext["maxIdentifierBytes"] || "InMemoryTokenStoreConfig.MaxIdentifierBytes" != refusalContext["limit"] {
            t.Fatalf("expected the refusal to name %s, its length and the limit, never the bytes, got %v", field, refusalContext)
        }

        if true == strings.Contains(refusal.Error(), oversized) {
            t.Fatalf("expected the refusal never to carry the identifier, got %v", refusal)
        }
    }

    if _, found, _ := store.Lookup(runtimeInstance, "t"); true == found {
        t.Fatalf("expected the refused put to store nothing")
    }

    if putErr := store.Put(runtimeInstance, "kept", securitycontract.Claims{UserIdentifier: longest, DeviceIdentifier: longest}, bound.UnlimitedDuration()); nil != putErr {
        t.Fatalf("expected identifiers of 255 bytes admitted, got %v", putErr)
    }

    if _, revokeErr := store.RevokeAll(runtimeInstance, longest, securitycontract.RevocationOptions{DeviceIdentifier: longest}); nil != revokeErr {
        t.Fatalf("expected identifiers of 255 bytes admitted at the revocation, got %v", revokeErr)
    }

    bounded := NewInMemoryTokenStore(InMemoryTokenStoreConfig{MaxIdentifierBytes: bound.Of(4)})
    if putErr := bounded.Put(runtimeInstance, "t", securitycontract.Claims{UserIdentifier: "abcd", DeviceIdentifier: "abcd"}, bound.UnlimitedDuration()); nil != putErr {
        t.Fatalf("expected identifiers at the configured bound admitted, got %v", putErr)
    }

    refusal := bounded.Put(runtimeInstance, "t", securitycontract.Claims{UserIdentifier: "abcde"}, bound.UnlimitedDuration())
    if nil == refusal || 4 != exception.FromError(refusal).Context()["maxIdentifierBytes"] {
        t.Fatalf("expected the configured bound applied, got %v", refusal)
    }

    unlimited := NewInMemoryTokenStore(InMemoryTokenStoreConfig{MaxIdentifierBytes: bound.UnlimitedCount()})
    if putErr := unlimited.Put(runtimeInstance, "t", securitycontract.Claims{UserIdentifier: oversized + oversized, DeviceIdentifier: oversized}, bound.UnlimitedDuration()); nil != putErr {
        t.Fatalf("expected an unlimited bound to admit any length, got %v", putErr)
    }
}

func TestInMemoryTokenStore_RevocationGenerationAnswersTheUsersForADeviceNoWriteAccepts(t *testing.T) {
    store := NewInMemoryTokenStore(InMemoryTokenStoreConfig{})
    runtimeInstance := newTestRuntime()

    if _, revokeErr := store.RevokeAll(runtimeInstance, "u", securitycontract.RevocationOptions{}); nil != revokeErr {
        t.Fatalf("revoke: %v", revokeErr)
    }

    for _, device := range []string{"phone\xff", strings.Repeat("a", 256)} {
        generation, generationErr := store.RevocationGeneration(runtimeInstance, "u", securitycontract.RevocationOptions{DeviceIdentifier: device})
        if nil != generationErr {
            t.Fatalf("expected the read to answer for a device no write accepts, got %v", generationErr)
        }

        if (securitycontract.RevocationGeneration{User: 1}) != (securitycontract.RevocationGeneration{User: generation.User, Device: generation.Device}) {
            t.Fatalf("expected the user's generation alone, got %+v", generation)
        }
    }
}

func TestInMemoryTokenStore_AMaxIdentifierBytesBelowOnePanicsNamingTheField(t *testing.T) {
    expectPanicNamingField(t, "InMemoryTokenStoreConfig.MaxIdentifierBytes", func() {
        NewInMemoryTokenStore(InMemoryTokenStoreConfig{MaxIdentifierBytes: bound.Of(0)})
    })
}

func TestInMemoryTokenStore_RefusesADoneContextAtEveryDoorMarked(t *testing.T) {
    store := NewInMemoryTokenStore(InMemoryTokenStoreConfig{})
    fillTokenStore(t, store, bound.UnlimitedDuration(), "kept")

    cancelledContext, cancel := context.WithCancel(context.Background())
    cancel()
    serviceContainer := container.NewContainer(container.ContainerConfig{})
    cancelledRuntime := runtime.NewRequest(cancelledContext, serviceContainer.NewScope())

    for door, call := range map[string]func() error{
        "Lookup": func() error {
            _, _, lookupErr := store.Lookup(cancelledRuntime, "kept")

            return lookupErr
        },
        "Put": func() error {
            return store.Put(cancelledRuntime, "t", securitycontract.Claims{UserIdentifier: "u"}, bound.UnlimitedDuration())
        },
        "Delete": func() error { return store.Delete(cancelledRuntime, "kept") },
        "DeleteByUser": func() error {
            _, deleteErr := store.DeleteByUser(cancelledRuntime, "u-kept")

            return deleteErr
        },
        "PurgeExpired": func() error {
            _, purgeErr := store.PurgeExpired(cancelledRuntime)

            return purgeErr
        },
        "RevokeAll": func() error {
            _, revokeErr := store.RevokeAll(cancelledRuntime, "u-kept", securitycontract.RevocationOptions{})

            return revokeErr
        },
        "RevocationGeneration": func() error {
            _, generationErr := store.RevocationGeneration(cancelledRuntime, "u-kept", securitycontract.RevocationOptions{})

            return generationErr
        },
    } {
        doorErr := call()
        if false == exception.AnswersUnavailable(doorErr) || false == exception.ChainIs(doorErr, context.Canceled) {
            t.Fatalf("expected %s to refuse a done context marked, carrying its error, got %v", door, doorErr)
        }
    }

    if claims, found, _ := store.Lookup(newTestRuntime(), "kept"); false == found || "u-kept" != claims.UserIdentifier {
        t.Fatalf("expected the refused calls to change nothing, got %+v (found=%t)", claims, found)
    }

    if generation, _ := store.RevocationGeneration(newTestRuntime(), "u-kept", securitycontract.RevocationOptions{}); (securitycontract.RevocationGeneration{}) != (securitycontract.RevocationGeneration{User: generation.User, Device: generation.Device}) {
        t.Fatalf("expected no generation raised by a refused revocation, got %+v", generation)
    }
}

func TestInMemoryTokenStore_TheCeilingSweepsAShortTokenStoredAfterALongOne(t *testing.T) {
    frozen := clock.NewFrozenClock(time.Unix(1000, 0))
    store := NewInMemoryTokenStore(InMemoryTokenStoreConfig{MaxEntries: bound.Of(2), SweepInterval: bound.UnlimitedDuration(), Clock: frozen})
    fillTokenStore(t, store, bound.Of(time.Hour), "long")
    fillTokenStore(t, store, bound.Of(time.Second), "short")

    frozen.Advance(2 * time.Second)

    if putErr := store.Put(newTestRuntime(), "after-lapse", securitycontract.Claims{UserIdentifier: "u-after"}, bound.UnlimitedDuration()); nil != putErr {
        t.Fatalf("expected the lapsed short token swept to make room, got %v", putErr)
    }
}

func TestInMemoryTokenStore_ARevocationOfAUserWithNoStoredTokenForcesNoWalk(t *testing.T) {
    frozen := clock.NewFrozenClock(time.Unix(1000, 0))
    store := NewInMemoryTokenStore(InMemoryTokenStoreConfig{MaxEntries: bound.Of(2), SweepInterval: bound.UnlimitedDuration(), Clock: frozen})
    fillTokenStore(t, store, bound.UnlimitedDuration(), "a", "b")

    for range 2 {
        frozen.Advance(time.Minute)

        if _, revokeErr := store.RevokeAll(newTestRuntime(), "nobody", securitycontract.RevocationOptions{}); nil != revokeErr {
            t.Fatalf("revoke: %v", revokeErr)
        }

        if putErr := store.Put(newTestRuntime(), "c", securitycontract.Claims{UserIdentifier: "u-c"}, bound.UnlimitedDuration()); nil == putErr {
            t.Fatalf("expected the put at the ceiling refused")
        }

        if false == store.lastSweep.IsZero() {
            t.Fatalf("expected no sweep for a revocation that frees nothing, got one at %v", store.lastSweep)
        }
    }
}

/* leadClock reads the frozen clock moved ahead by the lead, as a node whose clock runs ahead would */
type leadClock struct {
    inner *clock.FrozenClock
    lead  atomic.Int64
}

func (instance *leadClock) Now() time.Time {
    return instance.inner.Now().Add(time.Duration(instance.lead.Load()))
}

func (instance *leadClock) NewTicker(interval time.Duration) clockcontract.Ticker {
    return instance.inner.NewTicker(interval)
}

func (instance *leadClock) NewTimer(duration time.Duration) clockcontract.Timer {
    return instance.inner.NewTimer(duration)
}

func TestInMemoryTokenStore_PassesTheTokenStoreConformanceTable(t *testing.T) {
    tokenstoretest.Run(t, func(t *testing.T, options tokenstoretest.FactoryOptions) tokenstoretest.Harness {
        storeClock := &leadClock{inner: clock.NewFrozenClock(time.Unix(1000, 0))}

        return tokenstoretest.Harness{
            Store:     NewInMemoryTokenStore(InMemoryTokenStoreConfig{Clock: storeClock, MaxDeviceGenerations: options.MaxDeviceGenerations}),
            ClockLead: func(lead time.Duration) { storeClock.lead.Store(int64(lead)) },
            Elapse:    storeClock.inner.Advance,
        }
    }, tokenstoretest.Config{})
}

func TestInMemoryTokenStore_AFoldOfAUserHoldingNoTokenFreesTheCeilingOfTheTokensItRefuses(t *testing.T) {
    store := NewInMemoryTokenStore(InMemoryTokenStoreConfig{MaxEntries: bound.Of(1), MaxRevokedUsers: bound.Of(1), SweepInterval: bound.UnlimitedDuration()})
    runtimeInstance := newTestRuntime()

    if putErr := store.Put(runtimeInstance, "holder-token", securitycontract.Claims{UserIdentifier: "holder"}, bound.UnlimitedDuration()); nil != putErr {
        t.Fatalf("put: %v", putErr)
    }

    for _, userIdentifier := range []string{"ghost-a", "ghost-b"} {
        if _, revokeErr := store.RevokeAll(runtimeInstance, userIdentifier, securitycontract.RevocationOptions{}); nil != revokeErr {
            t.Fatalf("revoke %s: %v", userIdentifier, revokeErr)
        }
    }

    if _, found, _ := store.Lookup(runtimeInstance, "holder-token"); true == found {
        t.Fatal("expected the fold of the single bucket to refuse the never-revoked holder's token")
    }

    if putErr := store.Put(runtimeInstance, "next", securitycontract.Claims{UserIdentifier: "u-next"}, bound.UnlimitedDuration()); nil != putErr {
        t.Fatalf("expected the refused token swept to make room, got %v", putErr)
    }
}

func TestInMemoryTokenStore_PastMaxRevokedUsersTheOldestUserFoldsAndNoTokenOfItIsAnsweredAgain(t *testing.T) {
    store := NewInMemoryTokenStore(InMemoryTokenStoreConfig{MaxRevokedUsers: bound.Of(2)})
    runtimeInstance := newTestRuntime()

    beforeRevocation, _ := store.RevocationGeneration(runtimeInstance, "a", securitycontract.RevocationOptions{})
    store.Put(runtimeInstance, "a-before", securitycontract.Claims{UserIdentifier: "a"}, bound.Of(time.Hour))
    store.RevokeAll(runtimeInstance, "a", securitycontract.RevocationOptions{})
    afterRevocation, _ := store.RevocationGeneration(runtimeInstance, "a", securitycontract.RevocationOptions{})
    store.Put(runtimeInstance, "a-after", securitycontract.Claims{UserIdentifier: "a"}, bound.Of(time.Hour))

    store.RevokeAll(runtimeInstance, "b", securitycontract.RevocationOptions{})
    store.Put(runtimeInstance, "b-after", securitycontract.Claims{UserIdentifier: "b"}, bound.Of(time.Hour))
    store.RevokeAll(runtimeInstance, "c", securitycontract.RevocationOptions{DeviceIdentifier: "phone"})

    if 2 != len(store.generationsByUser) || 2 != len(store.incarnationByUser) {
        t.Fatalf("expected the counters of two users kept, got %v", store.generationsByUser)
    }

    if _, remembered := store.generationsByUser["a"]; true == remembered {
        t.Fatal("expected the least recently revoked user folded")
    }

    for _, tokenString := range []string{"a-before", "a-after"} {
        if _, found, _ := store.Lookup(runtimeInstance, tokenString); true == found {
            t.Fatalf("expected %s refused after the fold", tokenString)
        }
    }

    folded, _ := store.RevocationGeneration(runtimeInstance, "a", securitycontract.RevocationOptions{})
    if false == beforeRevocation.RevokedBy(folded) || false == afterRevocation.RevokedBy(folded) {
        t.Fatalf("expected every generation the folded user carried refused, got %v then %v against %v", beforeRevocation, afterRevocation, folded)
    }

    if _, found, _ := store.Lookup(runtimeInstance, "b-after"); false == found {
        t.Fatal("expected a remembered user's current token kept")
    }

    store.Put(runtimeInstance, "a-again", securitycontract.Claims{UserIdentifier: "a"}, bound.Of(time.Hour))
    if _, found, _ := store.Lookup(runtimeInstance, "a-again"); false == found {
        t.Fatal("expected a token stamped after the fold admitted")
    }

    store.RevokeAll(runtimeInstance, "a", securitycontract.RevocationOptions{})
    remembered, _ := store.RevocationGeneration(runtimeInstance, "a", securitycontract.RevocationOptions{})
    for _, carried := range []securitycontract.RevocationGeneration{beforeRevocation, afterRevocation, folded} {
        if false == carried.RevokedBy(remembered) {
            t.Fatalf("expected %v refused once the folded user is revoked again, current %v", carried, remembered)
        }
    }
}

func TestInMemoryTokenStore_MaxRevokedUsersDefaultsToAHundredThousandAndUnlimitedIsTheDoor(t *testing.T) {
    if maxRevokedUsers := NewInMemoryTokenStore(InMemoryTokenStoreConfig{}).maxRevokedUsers; 100_000 != maxRevokedUsers {
        t.Fatalf("expected 100,000 by default, got %d", maxRevokedUsers)
    }

    store := NewInMemoryTokenStore(InMemoryTokenStoreConfig{MaxRevokedUsers: bound.UnlimitedCount()})
    for index := 0; index < 10; index++ {
        store.RevokeAll(newTestRuntime(), strconv.Itoa(index), securitycontract.RevocationOptions{})
    }

    if 10 != len(store.generationsByUser) {
        t.Fatalf("expected an unlimited store to keep every user's counters, got %d", len(store.generationsByUser))
    }

    expectPanicNamingField(t, "InMemoryTokenStoreConfig.MaxRevokedUsers", func() {
        NewInMemoryTokenStore(InMemoryTokenStoreConfig{MaxRevokedUsers: bound.Of(0)})
    })
}

func TestInMemoryTokenStore_ARevocationMakesAUserTheMostRecentlyRevoked(t *testing.T) {
    store := NewInMemoryTokenStore(InMemoryTokenStoreConfig{MaxRevokedUsers: bound.Of(2)})
    runtimeInstance := newTestRuntime()

    store.RevokeAll(runtimeInstance, "a", securitycontract.RevocationOptions{})
    store.RevokeAll(runtimeInstance, "b", securitycontract.RevocationOptions{})
    store.RevokeAll(runtimeInstance, "a", securitycontract.RevocationOptions{})
    store.RevokeAll(runtimeInstance, "c", securitycontract.RevocationOptions{})

    if _, kept := store.generationsByUser["a"]; false == kept {
        t.Fatal("expected the user revoked again kept")
    }

    if _, kept := store.generationsByUser["b"]; true == kept {
        t.Fatal("expected the least recently revoked user folded")
    }
}
