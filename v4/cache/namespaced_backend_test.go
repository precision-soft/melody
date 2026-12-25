package cache

import (
    "context"
    "errors"
    "strings"
    "testing"
    "time"

    "github.com/precision-soft/melody/v4/bound"
    cachecontract "github.com/precision-soft/melody/v4/cache/contract"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/exception"
)

func newNamespacedTestInner(t *testing.T) *InMemoryBackend {
    t.Helper()

    inner := NewInMemoryBackend(InMemoryBackendConfig{MaxItems: bound.Of(100), CleanupInterval: bound.Of(time.Hour)})
    t.Cleanup(func() {
        _ = inner.CloseWithContext(context.Background())
    })

    return inner
}

func mustNamespacedBackend(t *testing.T, inner cachecontract.Backend, namespace string) *NamespacedBackend {
    t.Helper()

    namespaced, namespacedErr := NewNamespacedBackend(inner, namespace, NamespacedBackendConfig{})
    if nil != namespacedErr {
        t.Fatalf("NewNamespacedBackend(%q): %v", namespace, namespacedErr)
    }

    return namespaced
}

func TestNewNamespacedBackend_RefusesAnEmptyNameAndOneHoldingTheSeparator(t *testing.T) {
    inner := newNamespacedTestInner(t)

    for name, testCase := range map[string]struct {
        namespace string
        message   string
    }{
        "empty":             {namespace: "", message: "cache namespace is empty"},
        "separator":         {namespace: "a" + NamespaceSeparator + "b", message: "cache namespace holds the namespace separator"},
        "separator alone":   {namespace: NamespaceSeparator, message: "cache namespace holds the namespace separator"},
        "space":             {namespace: "a b", message: "cache namespace holds whitespace or a control character"},
        "tab":               {namespace: "a\tb", message: "cache namespace holds whitespace or a control character"},
        "newline":           {namespace: "a\n", message: "cache namespace holds whitespace or a control character"},
        "non-breaking":      {namespace: "a b", message: "cache namespace holds whitespace or a control character"},
        "control character": {namespace: "a\x00b", message: "cache namespace holds whitespace or a control character"},
        "delete character":  {namespace: "a\x7f", message: "cache namespace holds whitespace or a control character"},
        "invalid utf-8":     {namespace: "a\xffb", message: "cache namespace is not valid utf-8"},
    } {
        namespaced, namespacedErr := NewNamespacedBackend(inner, testCase.namespace, NamespacedBackendConfig{})
        if nil != namespaced || nil == namespacedErr || testCase.message != namespacedErr.Error() {
            t.Fatalf("%s: expected %q, got %v, %v", name, testCase.message, namespaced, namespacedErr)
        }

        if "namespace" != exception.LogContext(namespacedErr, exception.LogContextOptions{})["argument"] {
            t.Fatalf("%s: expected the refusal to name the namespace argument, got %v", name, exception.LogContext(namespacedErr, exception.LogContextOptions{}))
        }
    }

    for _, namespace := range []string{"catalogue", "currency-rate", "a.b_c", "katalóg"} {
        if _, namespacedErr := NewNamespacedBackend(inner, namespace, NamespacedBackendConfig{}); nil != namespacedErr {
            t.Fatalf("expected %q admitted, got %v", namespace, namespacedErr)
        }
    }
}

func TestNewNamespacedBackend_RefusesANilBackendByName(t *testing.T) {
    var typedNil *InMemoryBackend

    for name, backend := range map[string]cachecontract.Backend{"nil": nil, "typed nil": typedNil} {
        namespaced, namespacedErr := NewNamespacedBackend(backend, "catalogue", NamespacedBackendConfig{})
        if nil != namespaced || nil == namespacedErr || "cache backend is nil" != namespacedErr.Error() {
            t.Fatalf("%s: expected the nil backend refused, got %v, %v", name, namespaced, namespacedErr)
        }

        if "backend" != exception.LogContext(namespacedErr, exception.LogContextOptions{})["argument"] {
            t.Fatalf("%s: expected the refusal to name the backend argument", name)
        }
    }
}

func TestNamespacedBackend_StoresEveryKeyUnderTheNamespaceOfTheInnerBackend(t *testing.T) {
    inner := newNamespacedTestInner(t)
    namespaced := mustNamespacedBackend(t, inner, "catalogue")

    if setErr := namespaced.Set(testRuntime(), "product", []byte("42"), bound.Of(time.Minute), cachecontract.SetOptions{}); nil != setErr {
        t.Fatalf("Set: %v", setErr)
    }

    if setMultipleErr := namespaced.SetMultiple(testRuntime(), map[string][]byte{"category": []byte("7")}, bound.Of(time.Minute), cachecontract.SetOptions{}); nil != setMultipleErr {
        t.Fatalf("SetMultiple: %v", setMultipleErr)
    }

    for _, key := range []string{"catalogue:product", "catalogue:category"} {
        if exists, hasErr := inner.Has(testRuntime(), key); nil != hasErr || false == exists {
            t.Fatalf("expected the inner backend to hold %s, got %v, %v", key, exists, hasErr)
        }
    }

    for _, key := range []string{"product", "category"} {
        if exists, hasErr := inner.Has(testRuntime(), key); nil != hasErr || true == exists {
            t.Fatalf("expected no bare %s in the inner backend, got %v, %v", key, exists, hasErr)
        }
    }

    payload, exists, getErr := namespaced.Get(testRuntime(), "product")
    if nil != getErr || false == exists || "42" != string(payload) {
        t.Fatalf("expected the namespace to read its own key back, got %q, %v, %v", payload, exists, getErr)
    }

    if exists, hasErr := namespaced.Has(testRuntime(), "category"); nil != hasErr || false == exists {
        t.Fatalf("Has: %v, %v", exists, hasErr)
    }

    if deleteErr := namespaced.Delete(testRuntime(), "product"); nil != deleteErr {
        t.Fatalf("Delete: %v", deleteErr)
    }

    if deleteMultipleErr := namespaced.DeleteMultiple(testRuntime(), []string{"category"}); nil != deleteMultipleErr {
        t.Fatalf("DeleteMultiple: %v", deleteMultipleErr)
    }

    if 0 != inner.lruList.Len() {
        t.Fatalf("expected the deletes to reach the namespaced keys, %d left", inner.lruList.Len())
    }
}

func TestNamespacedBackend_ManyAnswersTheCallersKeys(t *testing.T) {
    inner := newNamespacedTestInner(t)
    namespaced := mustNamespacedBackend(t, inner, "catalogue")

    if setMultipleErr := namespaced.SetMultiple(testRuntime(), map[string][]byte{"a": []byte("1"), "b": []byte("2")}, bound.Of(time.Minute), cachecontract.SetOptions{}); nil != setMultipleErr {
        t.Fatalf("SetMultiple: %v", setMultipleErr)
    }

    payloads, manyErr := namespaced.Many(testRuntime(), []string{"a", "b", "missing"})
    if nil != manyErr {
        t.Fatalf("Many: %v", manyErr)
    }

    if 2 != len(payloads) || "1" != string(payloads["a"]) || "2" != string(payloads["b"]) {
        t.Fatalf("expected the caller's keys a and b, got %v", payloads)
    }

    for key := range payloads {
        if true == strings.HasPrefix(key, "catalogue") {
            t.Fatalf("expected no namespaced key answered, got %q", key)
        }
    }
}

func TestNamespacedBackend_ACounterOfOneNamespaceIsNotReadFromAnother(t *testing.T) {
    inner := newNamespacedTestInner(t)
    catalogue := mustNamespacedBackend(t, inner, "catalogue")
    currency := mustNamespacedBackend(t, inner, "currency")
    options := cachecontract.CounterOptions{Ttl: bound.Of(time.Minute)}

    if _, incrementErr := catalogue.Increment(testRuntime(), "hits", 5, options); nil != incrementErr {
        t.Fatalf("Increment: %v", incrementErr)
    }

    counted, incrementErr := currency.Increment(testRuntime(), "hits", 1, options)
    if nil != incrementErr || 1 != counted {
        t.Fatalf("expected the other namespace's counter to start at its own zero, got %d, %v", counted, incrementErr)
    }

    decremented, decrementErr := catalogue.Decrement(testRuntime(), "hits", 2, options)
    if nil != decrementErr || 3 != decremented {
        t.Fatalf("expected the namespace's own counter decremented to 3, got %d, %v", decremented, decrementErr)
    }

    if exists, hasErr := inner.Has(testRuntime(), "catalogue:hits"); nil != hasErr || false == exists {
        t.Fatalf("expected the counter stored under the namespace, got %v, %v", exists, hasErr)
    }
}

func TestNamespacedBackend_ClearRemovesItsOwnKeysAndLeavesItsNeighbours(t *testing.T) {
    inner := newNamespacedTestInner(t)
    catalogue := mustNamespacedBackend(t, inner, "catalogue")
    currency := mustNamespacedBackend(t, inner, "currency")

    for _, backend := range []cachecontract.Backend{catalogue, currency, inner} {
        if setErr := backend.Set(testRuntime(), "shared", []byte("1"), bound.Of(time.Minute), cachecontract.SetOptions{}); nil != setErr {
            t.Fatalf("planting: %v", setErr)
        }
    }

    if clearErr := catalogue.Clear(testRuntime()); nil != clearErr {
        t.Fatalf("Clear: %v", clearErr)
    }

    if exists, hasErr := catalogue.Has(testRuntime(), "shared"); nil != hasErr || true == exists {
        t.Fatalf("expected the cleared namespace empty, got %v, %v", exists, hasErr)
    }

    if exists, hasErr := currency.Has(testRuntime(), "shared"); nil != hasErr || false == exists {
        t.Fatalf("expected the neighbouring namespace untouched, got %v, %v", exists, hasErr)
    }

    if exists, hasErr := inner.Has(testRuntime(), "shared"); nil != hasErr || false == exists {
        t.Fatalf("expected the inner backend's own key untouched, got %v, %v", exists, hasErr)
    }
}

func TestNamespacedBackend_TwoNamespacesWhereOneIsAPrefixOfTheOtherDoNotCollide(t *testing.T) {
    inner := newNamespacedTestInner(t)
    short := mustNamespacedBackend(t, inner, "a")
    long := mustNamespacedBackend(t, inner, "ab")

    if setErr := short.Set(testRuntime(), "bkey", []byte("short"), bound.Of(time.Minute), cachecontract.SetOptions{}); nil != setErr {
        t.Fatalf("Set: %v", setErr)
    }

    if setErr := long.Set(testRuntime(), "key", []byte("long"), bound.Of(time.Minute), cachecontract.SetOptions{}); nil != setErr {
        t.Fatalf("Set: %v", setErr)
    }

    if _, exists, getErr := long.Get(testRuntime(), "key"); nil != getErr || false == exists {
        t.Fatalf("Get: %v, %v", exists, getErr)
    }

    if exists, hasErr := long.Has(testRuntime(), "bkey"); nil != hasErr || true == exists {
        t.Fatalf("expected the longer namespace not to see the shorter one's key, got %v, %v", exists, hasErr)
    }

    if clearErr := short.Clear(testRuntime()); nil != clearErr {
        t.Fatalf("Clear: %v", clearErr)
    }

    payload, exists, getErr := long.Get(testRuntime(), "key")
    if nil != getErr || false == exists || "long" != string(payload) {
        t.Fatalf("expected the clear of a to leave ab, got %q, %v, %v", payload, exists, getErr)
    }

    if exists, hasErr := short.Has(testRuntime(), "bkey"); nil != hasErr || true == exists {
        t.Fatalf("expected the shorter namespace cleared, got %v, %v", exists, hasErr)
    }
}

func TestNamespacedBackend_ClearByPrefixStaysInsideTheNamespaceAndRefusesAnEmptyPrefix(t *testing.T) {
    inner := newNamespacedTestInner(t)
    catalogue := mustNamespacedBackend(t, inner, "catalogue")
    currency := mustNamespacedBackend(t, inner, "currency")

    for _, backend := range []cachecontract.Backend{catalogue, currency} {
        for _, key := range []string{"product:1", "category:1"} {
            if setErr := backend.Set(testRuntime(), key, []byte("1"), bound.Of(time.Minute), cachecontract.SetOptions{}); nil != setErr {
                t.Fatalf("planting: %v", setErr)
            }
        }
    }

    if clearErr := catalogue.ClearByPrefix(testRuntime(), ""); nil == clearErr || "cache key is empty" != clearErr.Error() {
        t.Fatalf("expected the empty prefix refused, got %v", clearErr)
    }

    if clearErr := catalogue.ClearByPrefix(testRuntime(), "product:"); nil != clearErr {
        t.Fatalf("ClearByPrefix: %v", clearErr)
    }

    if exists, _ := catalogue.Has(testRuntime(), "product:1"); true == exists {
        t.Fatal("expected the namespace's product:1 cleared")
    }

    for name, backend := range map[string]cachecontract.Backend{"catalogue category": catalogue, "currency": currency} {
        if exists, hasErr := backend.Has(testRuntime(), "category:1"); nil != hasErr || false == exists {
            t.Fatalf("%s: expected category:1 untouched, got %v, %v", name, exists, hasErr)
        }
    }

    if exists, hasErr := currency.Has(testRuntime(), "product:1"); nil != hasErr || false == exists {
        t.Fatalf("expected the other namespace's product:1 untouched, got %v, %v", exists, hasErr)
    }
}

func TestNamespacedBackend_RefusesTheEmptyKeyItself(t *testing.T) {
    inner := newNamespacedTestInner(t)
    namespaced := mustNamespacedBackend(t, inner, "catalogue")

    for name, operation := range namespacedOperations(namespaced) {
        if "Clear" == name {
            continue
        }

        if keyErr := operation(testRuntime(), ""); nil == keyErr || "cache key is empty" != keyErr.Error() {
            t.Fatalf("%s: expected the empty key refused, got %v", name, keyErr)
        }
    }

    if 0 != inner.lruList.Len() {
        t.Fatalf("expected nothing written under the bare namespace, got %d entries", inner.lruList.Len())
    }
}

func TestNamespacedBackend_SetMultipleJudgesTheTtlBeforeItsKeys(t *testing.T) {
    namespaced := mustNamespacedBackend(t, newNamespacedTestInner(t), "catalogue")

    setErr := namespaced.SetMultiple(testRuntime(), map[string][]byte{"": []byte("1")}, bound.Duration{}, cachecontract.SetOptions{})
    if nil == setErr || "the cache ttl is required" != setErr.Error() {
        t.Fatalf("expected the ttl refused before the empty key, got %v", setErr)
    }
}

func namespacedOperations(backend *NamespacedBackend) map[string]func(runtimeInstance containercontract.Runtime, key string) error {
    return map[string]func(runtimeInstance containercontract.Runtime, key string) error{
        "Get": func(runtimeInstance containercontract.Runtime, key string) error {
            _, _, err := backend.Get(runtimeInstance, key)
            return err
        },
        "Set": func(runtimeInstance containercontract.Runtime, key string) error {
            return backend.Set(runtimeInstance, key, []byte("written"), bound.Of(time.Minute), cachecontract.SetOptions{})
        },
        "Delete": func(runtimeInstance containercontract.Runtime, key string) error {
            return backend.Delete(runtimeInstance, key)
        },
        "Has": func(runtimeInstance containercontract.Runtime, key string) error {
            _, err := backend.Has(runtimeInstance, key)
            return err
        },
        "Clear": func(runtimeInstance containercontract.Runtime, key string) error {
            return backend.Clear(runtimeInstance)
        },
        "ClearByPrefix": func(runtimeInstance containercontract.Runtime, key string) error {
            return backend.ClearByPrefix(runtimeInstance, key)
        },
        "Many": func(runtimeInstance containercontract.Runtime, key string) error {
            _, err := backend.Many(runtimeInstance, []string{key})
            return err
        },
        "SetMultiple": func(runtimeInstance containercontract.Runtime, key string) error {
            return backend.SetMultiple(runtimeInstance, map[string][]byte{key: []byte("written")}, bound.Of(time.Minute), cachecontract.SetOptions{})
        },
        "DeleteMultiple": func(runtimeInstance containercontract.Runtime, key string) error {
            return backend.DeleteMultiple(runtimeInstance, []string{key})
        },
        "Increment": func(runtimeInstance containercontract.Runtime, key string) error {
            _, err := backend.Increment(runtimeInstance, key, 1, cachecontract.CounterOptions{Ttl: bound.UnlimitedDuration()})
            return err
        },
        "Decrement": func(runtimeInstance containercontract.Runtime, key string) error {
            _, err := backend.Decrement(runtimeInstance, key, 1, cachecontract.CounterOptions{Ttl: bound.UnlimitedDuration()})
            return err
        },
    }
}

func TestNamespacedBackend_EveryOperationRefusesAnAbsentRuntimeFirstAndAClosedNamespaceNext(t *testing.T) {
    namespaced := mustNamespacedBackend(t, newNamespacedTestInner(t), "catalogue")
    if closeErr := namespaced.CloseWithContext(context.Background()); nil != closeErr {
        t.Fatalf("close: %v", closeErr)
    }

    for name, operation := range namespacedOperations(namespaced) {
        for _, refusedRuntime := range refusedTestRuntimes() {
            if operationErr := operation(refusedRuntime, ""); nil == operationErr || refusedRuntimeMessage != operationErr.Error() {
                t.Fatalf("%s: expected the absent runtime refused first, got %v", name, operationErr)
            }
        }

        if closedErr := operation(testRuntime(), ""); nil == closedErr || "cache backend is closed" != closedErr.Error() {
            t.Fatalf("%s: expected the closed namespace refused before the key, got %v", name, closedErr)
        }
    }
}

func TestNamespacedBackend_ADoneContextIsAnsweredByTheInnerBackendAndTouchesNothing(t *testing.T) {
    canceledContext, cancel := context.WithCancel(context.Background())
    cancel()

    inner := newNamespacedTestInner(t)
    namespaced := mustNamespacedBackend(t, inner, "catalogue")

    if setErr := namespaced.Set(testRuntime(), "held", []byte("7"), bound.Of(time.Minute), cachecontract.SetOptions{}); nil != setErr {
        t.Fatalf("planting: %v", setErr)
    }

    for name, operation := range namespacedOperations(namespaced) {
        if doneErr := operation(testRuntimeUnder(canceledContext), "held"); false == errors.Is(doneErr, context.Canceled) {
            t.Fatalf("%s: expected the done context's error, got %v", name, doneErr)
        }
    }

    payload, exists, getErr := namespaced.Get(testRuntime(), "held")
    if nil != getErr || false == exists || "7" != string(payload) {
        t.Fatalf("expected the held entry untouched, got %q, %v, %v", payload, exists, getErr)
    }
}

func TestNamespacedBackend_CloseLeavesASharedBackendOpenAndClosesAnOwnedOne(t *testing.T) {
    shared := newNamespacedTestInner(t)
    namespaced := mustNamespacedBackend(t, shared, "catalogue")

    if closeErr := namespaced.CloseWithContext(context.Background()); nil != closeErr {
        t.Fatalf("close: %v", closeErr)
    }

    if setErr := shared.Set(testRuntime(), "key", []byte("1"), bound.Of(time.Minute), cachecontract.SetOptions{}); nil != setErr {
        t.Fatalf("expected the shared backend left open, got %v", setErr)
    }

    owned := newNamespacedTestInner(t)
    owner, ownerErr := NewNamespacedBackend(owned, "catalogue", NamespacedBackendConfig{OwnsBackend: true})
    if nil != ownerErr {
        t.Fatalf("NewNamespacedBackend: %v", ownerErr)
    }

    if closeErr := owner.CloseWithContext(context.Background()); nil != closeErr {
        t.Fatalf("close: %v", closeErr)
    }

    if setErr := owned.Set(testRuntime(), "key", []byte("1"), bound.Of(time.Minute), cachecontract.SetOptions{}); nil == setErr || "cache backend is closed" != setErr.Error() {
        t.Fatalf("expected the owned backend closed with its namespace, got %v", setErr)
    }
}

func TestNamespacedBackend_ANamespaceOverANamespaceNestsItsPrefix(t *testing.T) {
    inner := newNamespacedTestInner(t)
    outer := mustNamespacedBackend(t, inner, "module")
    nested := mustNamespacedBackend(t, outer, "catalogue")

    if setErr := nested.Set(testRuntime(), "product", []byte("1"), bound.Of(time.Minute), cachecontract.SetOptions{}); nil != setErr {
        t.Fatalf("Set: %v", setErr)
    }

    if exists, hasErr := inner.Has(testRuntime(), "module:catalogue:product"); nil != hasErr || false == exists {
        t.Fatalf("expected the nested key under both namespaces, got %v, %v", exists, hasErr)
    }

    if "catalogue" != nested.Namespace() {
        t.Fatalf("expected the namespace's own name, got %q", nested.Namespace())
    }
}

type ttlRecordingTestBackend struct {
    cachecontract.Backend
    ttls []bound.Duration
}

func (instance *ttlRecordingTestBackend) Set(runtimeInstance containercontract.Runtime, key string, payload []byte, ttl bound.Duration, options cachecontract.SetOptions) error {
    instance.ttls = append(instance.ttls, ttl)

    return instance.Backend.Set(runtimeInstance, key, payload, ttl, options)
}

func (instance *ttlRecordingTestBackend) SetMultiple(runtimeInstance containercontract.Runtime, items map[string][]byte, ttl bound.Duration, options cachecontract.SetOptions) error {
    instance.ttls = append(instance.ttls, ttl)

    return instance.Backend.SetMultiple(runtimeInstance, items, ttl, options)
}

func TestNewNamespacedBackend_RefusesANamespaceThatLeavesNoRoomForAKey(t *testing.T) {
    inner := NewInMemoryBackend(InMemoryBackendConfig{MaxKeyLength: bound.Of(16), CleanupInterval: bound.Of(time.Hour)})
    t.Cleanup(func() {
        _ = inner.CloseWithContext(context.Background())
    })

    namespaced, namespacedErr := NewNamespacedBackend(inner, strings.Repeat("n", 15), NamespacedBackendConfig{})
    if nil != namespaced || nil == namespacedErr || "cache namespace is too long" != namespacedErr.Error() {
        t.Fatalf("expected the namespace that leaves no room refused, got %v, %v", namespaced, namespacedErr)
    }

    logContext := exception.LogContext(namespacedErr, exception.LogContextOptions{})
    if "namespace" != logContext["argument"] || 16 != logContext["maxKeyLength"] || 15 != logContext["namespaceLength"] {
        t.Fatalf("expected the refusal to name the argument, the limit and the length, got %v", logContext)
    }

    roomForOne := mustNamespacedBackend(t, inner, strings.Repeat("n", 14))
    if 1 != roomForOne.MaxKeyLength() {
        t.Fatalf("expected one byte left for a key, got %d", roomForOne.MaxKeyLength())
    }

    if setErr := roomForOne.Set(testRuntime(), "k", []byte("1"), bound.Of(time.Minute), cachecontract.SetOptions{}); nil != setErr {
        t.Fatalf("expected the one-byte key stored, got %v", setErr)
    }
}

func TestNamespacedBackend_AKeyRefusalNamesTheCallersKeyAndTheRoomTheNamespaceLeaves(t *testing.T) {
    namespaced := mustNamespacedBackend(t, newNamespacedTestInner(t), "catalogue")
    roomLeft := 1024 - len("catalogue"+NamespaceSeparator)

    tooLong := strings.Repeat("k", roomLeft+1)
    for name, operation := range namespacedOperations(namespaced) {
        if "Clear" == name {
            continue
        }

        keyErr := operation(testRuntime(), tooLong)
        if nil == keyErr || "cache key is too long" != keyErr.Error() {
            t.Fatalf("%s: expected the key refused as too long, got %v", name, keyErr)
        }

        logContext := exception.LogContext(keyErr, exception.LogContextOptions{})
        if renderedCacheKey(tooLong) != logContext["key"] || roomLeft+1 != logContext["keyLength"] || roomLeft != logContext["maxKeyLength"] {
            t.Fatalf("%s: expected the caller's key, its length and the room left, got %v", name, logContext)
        }

        spaceErr := operation(testRuntime(), "a b")
        if nil == spaceErr || "cache key contains spaces" != spaceErr.Error() || "a b" != exception.LogContext(spaceErr, exception.LogContextOptions{})["key"] {
            t.Fatalf("%s: expected the caller's key named in the refusal, got %v", name, spaceErr)
        }
    }

    if setErr := namespaced.Set(testRuntime(), strings.Repeat("k", roomLeft), []byte("1"), bound.Of(time.Minute), cachecontract.SetOptions{}); nil != setErr {
        t.Fatalf("expected the key filling the room left stored, got %v", setErr)
    }
}

func TestNamespacedBackend_AnInnerBackendClosedByItsOwnerIsAnsweredBeforeTheKeyAndTheTtl(t *testing.T) {
    inner := newNamespacedTestInner(t)
    namespaced := mustNamespacedBackend(t, inner, "catalogue")
    if closeErr := inner.CloseWithContext(context.Background()); nil != closeErr {
        t.Fatalf("close: %v", closeErr)
    }

    if false == namespaced.Closed() {
        t.Fatalf("expected the namespace to answer closed with its backend")
    }

    for name, operation := range namespacedOperations(namespaced) {
        if closedErr := operation(testRuntime(), ""); nil == closedErr || "cache backend is closed" != closedErr.Error() {
            t.Fatalf("%s: expected the closed backend answered before the key, got %v", name, closedErr)
        }
    }

    setErr := namespaced.SetMultiple(testRuntime(), map[string][]byte{"key": []byte("1")}, bound.Duration{}, cachecontract.SetOptions{})
    if nil == setErr || "cache backend is closed" != setErr.Error() {
        t.Fatalf("expected the closed backend answered before the ttl, got %v", setErr)
    }
}

func TestNamespacedBackend_HandsTheCallersTtlToTheInnerBackend(t *testing.T) {
    recording := &ttlRecordingTestBackend{Backend: newNamespacedTestInner(t)}
    namespaced := mustNamespacedBackend(t, recording, "catalogue")

    if setErr := namespaced.Set(testRuntime(), "single", []byte("1"), bound.Of(time.Minute), cachecontract.SetOptions{}); nil != setErr {
        t.Fatalf("Set: %v", setErr)
    }

    if setErr := namespaced.SetMultiple(testRuntime(), map[string][]byte{"batch": []byte("1")}, bound.Of(2*time.Minute), cachecontract.SetOptions{}); nil != setErr {
        t.Fatalf("SetMultiple: %v", setErr)
    }

    if 2 != len(recording.ttls) || bound.Of(time.Minute) != recording.ttls[0] || bound.Of(2*time.Minute) != recording.ttls[1] {
        t.Fatalf("expected the caller's ttls handed through, got %+v", recording.ttls)
    }
}

func TestNamespacedBackend_SetMultipleAnswersTheRefusalTheInnerBackendAnswersForABatchOfSeveralMalformedKeys(t *testing.T) {
    inner := newNamespacedTestInner(t)
    namespaced := mustNamespacedBackend(t, inner, "catalogue")

    batches := map[string]map[string][]byte{
        "with the empty key": {
            "a b":                     []byte("1"),
            "c\nd":                    []byte("1"),
            strings.Repeat("k", 2000): []byte("1"),
            "":                        []byte("1"),
            "ok":                      []byte("1"),
        },
        "without the empty key": {
            "zz z":                    []byte("1"),
            "c\nd":                    []byte("1"),
            strings.Repeat("m", 2000): []byte("1"),
            "ok":                      []byte("1"),
        },
    }

    for name, batch := range batches {
        expectedErr := inner.SetMultiple(testRuntime(), batch, bound.Of(time.Minute), cachecontract.SetOptions{})
        if nil == expectedErr {
            t.Fatalf("%s: expected the inner backend to refuse the batch", name)
        }

        expectedKey := exception.LogContext(expectedErr, exception.LogContextOptions{})["key"]
        for attempt := 0; attempt < 200; attempt++ {
            setErr := namespaced.SetMultiple(testRuntime(), batch, bound.Of(time.Minute), cachecontract.SetOptions{})
            if nil == setErr || expectedErr.Error() != setErr.Error() || expectedKey != exception.LogContext(setErr, exception.LogContextOptions{})["key"] {
                t.Fatalf("%s, attempt %d: expected %v naming %v, got %v", name, attempt, expectedErr, expectedKey, setErr)
            }
        }
    }

    if 0 != inner.lruList.Len() {
        t.Fatalf("expected nothing stored, got %d entries", inner.lruList.Len())
    }
}

type maxKeyLengthTestBackend struct {
    cachecontract.Backend
    maxKeyLength int
}

func (instance *maxKeyLengthTestBackend) MaxKeyLength() int {
    return instance.maxKeyLength
}

func TestNewNamespacedBackend_RefusesAnInnerBackendWhoseKeyLimitIsNotPositiveWithoutBlamingTheNamespace(t *testing.T) {
    for _, maxKeyLength := range []int{0, -1} {
        namespaced, namespacedErr := NewNamespacedBackend(&maxKeyLengthTestBackend{maxKeyLength: maxKeyLength}, "catalogue", NamespacedBackendConfig{})
        if nil != namespaced || nil == namespacedErr || "cache backend max key length is not positive" != namespacedErr.Error() {
            t.Fatalf("maxKeyLength %d: expected the backend's limit refused, got %v, %v", maxKeyLength, namespaced, namespacedErr)
        }

        logContext := exception.LogContext(namespacedErr, exception.LogContextOptions{})
        if "backend" != logContext["argument"] || maxKeyLength != logContext["maxKeyLength"] {
            t.Fatalf("maxKeyLength %d: expected the refusal to name the backend and its limit, got %v", maxKeyLength, logContext)
        }

        if _, namespaceNamed := logContext["namespace"]; true == namespaceNamed {
            t.Fatalf("maxKeyLength %d: expected the namespace not named, got %v", maxKeyLength, logContext)
        }
    }
}
