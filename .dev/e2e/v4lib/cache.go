package main

import (
    "bytes"
    "fmt"
    "strings"
    "time"

    melodyrueidis "github.com/precision-soft/melody/integrations/rueidis/v4"
    rueidiscache "github.com/precision-soft/melody/integrations/rueidis/v4/cache"
    "github.com/precision-soft/melody/v4/bound"
    melodycache "github.com/precision-soft/melody/v4/cache"
    cachecontract "github.com/precision-soft/melody/v4/cache/contract"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
)

/* runCacheCheck drives the v4 rueidis cache backend against a live redis: the round trip, a miss, a ttl that expires, the counter, and the key grammar and nil payload answered as the in-memory backend answers them */
func runCacheCheck(address string) {
    runtimeInstance := newRuntime()

    connection := openRedisConnection(runtimeInstance, address, "cache")
    defer connection.CloseWithContext(runtimeInstance.Context())

    backend, backendErr := rueidiscache.NewBackend(connection, rueidiscache.BackendConfig{KeyPrefix: fmt.Sprintf("melody-e2e-v4:cache:%d:", time.Now().UnixNano())})
    if nil != backendErr {
        fail("v4 cache: new backend: %v", backendErr)
    }

    key := "greeting"
    payload := []byte("hello from the v4 cache e2e")

    if setErr := backend.Set(runtimeInstance, key, payload, bound.Of(time.Minute), cachecontract.SetOptions{}); nil != setErr {
        fail("v4 cache: set: %v", setErr)
    }

    stored, found, getErr := backend.Get(runtimeInstance, key)
    if nil != getErr || false == found || false == bytes.Equal(payload, stored) {
        fail("v4 cache: the round trip read back %q found=%v err=%v, wanted %q", stored, found, getErr, payload)
    }
    pass("v4 cache set/get round trip on live redis (%d bytes)", len(stored))

    _, foundMissing, missErr := backend.Get(runtimeInstance, "never-written")
    if nil != missErr || true == foundMissing {
        fail("v4 cache: an unwritten key answered found=%v err=%v, wanted a miss", foundMissing, missErr)
    }
    pass("v4 cache miss reported for an absent key")

    /* a ttl under the contract's one-second minimum is refused before redis is asked, as the in-memory backend refuses it */
    inMemory := melodycache.NewInMemoryBackend(melodycache.InMemoryBackendConfig{})
    shortErr := backend.Set(runtimeInstance, "too-short", []byte("transient"), bound.Of(250*time.Millisecond), cachecontract.SetOptions{})
    memoryShortErr := inMemory.Set(runtimeInstance, "too-short", []byte("transient"), bound.Of(250*time.Millisecond), cachecontract.SetOptions{})
    _ = inMemory.CloseWithContext(runtimeInstance.Context())
    if nil == shortErr || nil == memoryShortErr || false == strings.Contains(shortErr.Error(), "below its minimum") || shortErr.Error() != memoryShortErr.Error() {
        fail("v4 cache: a 250ms ttl answered redis %v and in-memory %v, wanted the same refusal below the minimum from both", shortErr, memoryShortErr)
    }
    if _, written, _ := backend.Get(runtimeInstance, "too-short"); true == written {
        fail("v4 cache: the refused write reached redis")
    }
    pass("v4 cache refused a ttl under its minimum on both backends, writing nothing")

    expiringKey := "expiring"
    if setErr := backend.Set(runtimeInstance, expiringKey, []byte("transient"), bound.Of(time.Second), cachecontract.SetOptions{}); nil != setErr {
        fail("v4 cache: set expiring: %v", setErr)
    }

    time.Sleep(1600 * time.Millisecond)

    _, stillThere, expiredErr := backend.Get(runtimeInstance, expiringKey)
    if nil != expiredErr || true == stillThere {
        fail("v4 cache: the key outlived its ttl (found=%v err=%v)", stillThere, expiredErr)
    }
    pass("v4 cache honoured the ttl (key expired)")

    counterOptions := cachecontract.CounterOptions{Ttl: bound.Of(time.Minute)}
    first, firstErr := backend.Increment(runtimeInstance, "counter", 3, counterOptions)
    second, secondErr := backend.Increment(runtimeInstance, "counter", 4, counterOptions)
    if nil != firstErr || nil != secondErr || 3 != first || 7 != second {
        fail("v4 cache: the counter answered %d (%v) then %d (%v), wanted 3 then 7", first, firstErr, second, secondErr)
    }
    pass("v4 cache atomic increment counter (3 -> 7)")

    assertCacheKeyGrammarIsOneContract(runtimeInstance, backend)

    assertClearingOneNamespaceLeavesTheOther(runtimeInstance, backend)

    if clearErr := backend.Clear(runtimeInstance); nil != clearErr {
        fail("v4 cache: clear the run's keys: %v", clearErr)
    }
}

/* assertClearingOneNamespaceLeavesTheOther clears one of two namespaces over one redis backend holding the same key names; the other namespace and the backend's own key are kept */
func assertClearingOneNamespaceLeavesTheOther(runtimeInstance containercontract.Runtime, backend *rueidiscache.Backend) {
    catalogue, catalogueErr := melodycache.NewNamespacedBackend(backend, "catalogue", melodycache.NamespacedBackendConfig{})
    currency, currencyErr := melodycache.NewNamespacedBackend(backend, "currency", melodycache.NamespacedBackendConfig{})
    if nil != catalogueErr || nil != currencyErr {
        fail("v4 cache namespaces: new namespaced backend: %v, %v", catalogueErr, currencyErr)
    }

    counterOptions := cachecontract.CounterOptions{Ttl: bound.Of(time.Minute)}
    for _, target := range []cachecontract.Backend{catalogue, currency, backend} {
        if setErr := target.Set(runtimeInstance, "list", []byte("held"), bound.Of(time.Minute), cachecontract.SetOptions{}); nil != setErr {
            fail("v4 cache namespaces: set: %v", setErr)
        }
    }

    for _, target := range []cachecontract.Backend{catalogue, currency} {
        if _, incrementErr := target.Increment(runtimeInstance, "views", 2, counterOptions); nil != incrementErr {
            fail("v4 cache namespaces: increment: %v", incrementErr)
        }
    }

    if clearErr := catalogue.Clear(runtimeInstance); nil != clearErr {
        fail("v4 cache namespaces: clear the catalogue: %v", clearErr)
    }

    if cleared, manyErr := catalogue.Many(runtimeInstance, []string{"list", "views"}); nil != manyErr || 0 != len(cleared) {
        fail("v4 cache namespaces: the cleared namespace still answered %v (%v)", cleared, manyErr)
    }

    kept, keptErr := currency.Many(runtimeInstance, []string{"list", "views"})
    if nil != keptErr || 2 != len(kept) || "held" != string(kept["list"]) || "2" != string(kept["views"]) {
        fail("v4 cache namespaces: the other namespace answered %v (%v), wanted list and views kept under their own names", kept, keptErr)
    }

    if _, bareHeld, bareErr := backend.Get(runtimeInstance, "list"); nil != bareErr || false == bareHeld {
        fail("v4 cache namespaces: the backend's own key was cleared with the namespace (held=%v err=%v)", bareHeld, bareErr)
    }

    pass("v4 cache namespaces over live redis: clearing one left the other namespace and the backend's own key")
}

/* openRedisConnection opens the v4 provider's connection under the harness's own namespace */
func openRedisConnection(runtimeInstance containercontract.Runtime, address string, label string) *melodyrueidis.Connection {
    provider := melodyrueidis.NewProvider("melody-e2e-v4", melodyrueidis.ProviderConfig{})

    connection, openErr := provider.Open(runtimeInstance, melodyrueidis.ConnectionParameters{Address: address})
    if nil != openErr {
        fail("v4 %s: open redis: %v", label, openErr)
    }

    return connection
}

/* assertCacheKeyGrammarIsOneContract asks the in-memory backend and live redis the same malformed keys in one process: the contract states every implementation refuses them with the same answer, which a fake cannot prove; a nil payload reads back from both as an empty non-nil slice, since redis has no nil to store */
func assertCacheKeyGrammarIsOneContract(runtimeInstance containercontract.Runtime, redisBackend *rueidiscache.Backend) {
    inMemory := melodycache.NewInMemoryBackend(melodycache.InMemoryBackendConfig{})
    defer inMemory.CloseWithContext(runtimeInstance.Context())

    malformedKeys := []struct {
        key      string
        expected string
    }{
        {key: "", expected: "cache key is empty"},
        {key: "with space", expected: "cache key contains spaces"},
        {key: "with\nnewline", expected: "cache key contains newlines"},
        {key: strings.Repeat("k", 1025), expected: "cache key is too long"},
    }

    for _, malformed := range malformedKeys {
        _, _, memoryErr := inMemory.Get(runtimeInstance, malformed.key)
        _, _, redisErr := redisBackend.Get(runtimeInstance, malformed.key)

        if nil == memoryErr || nil == redisErr {
            fail("v4 cache: the key %q was refused by only one backend: in-memory %v, redis %v", malformed.key, memoryErr, redisErr)
        }
        if false == strings.Contains(memoryErr.Error(), malformed.expected) || false == strings.Contains(redisErr.Error(), malformed.expected) {
            fail("v4 cache: the refusals of %q were in-memory %v and redis %v, wanted %q from both", malformed.key, memoryErr, redisErr, malformed.expected)
        }
    }
    pass("v4 cache key grammar answered identically by the in-memory backend and by live redis (4 refusals)")

    if setErr := inMemory.Set(runtimeInstance, "nil-payload", nil, bound.Of(time.Minute), cachecontract.SetOptions{}); nil != setErr {
        fail("v4 cache: in-memory nil payload set: %v", setErr)
    }
    if setErr := redisBackend.Set(runtimeInstance, "nil-payload", nil, bound.Of(time.Minute), cachecontract.SetOptions{}); nil != setErr {
        fail("v4 cache: redis nil payload set: %v", setErr)
    }

    memoryPayload, memoryFound, memoryReadErr := inMemory.Get(runtimeInstance, "nil-payload")
    redisPayload, redisFound, redisReadErr := redisBackend.Get(runtimeInstance, "nil-payload")
    if nil != memoryReadErr || false == memoryFound || nil != redisReadErr || false == redisFound {
        fail("v4 cache: a nil payload read back found=%v/%v err=%v/%v (in-memory/redis)", memoryFound, redisFound, memoryReadErr, redisReadErr)
    }
    if nil == memoryPayload || 0 != len(memoryPayload) || nil == redisPayload || 0 != len(redisPayload) {
        fail("v4 cache: a nil payload read back as %#v from memory and %#v from redis, wanted an empty non-nil slice from both", memoryPayload, redisPayload)
    }
    pass("v4 cache: a nil payload reads back as an empty non-nil slice from both backends")
}
