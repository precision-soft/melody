package cli

import (
    "bytes"
    "errors"
    "strings"
    "testing"
    "time"

    examplecache "github.com/precision-soft/melody/v4/.example/cache"
    "github.com/precision-soft/melody/v4/.example/persistence"
    melodybound "github.com/precision-soft/melody/v4/bound"
    melodycache "github.com/precision-soft/melody/v4/cache"
    melodycachecontract "github.com/precision-soft/melody/v4/cache/contract"
    melodyruntime "github.com/precision-soft/melody/v4/container/runtime"
)

func TestCacheClearCommandEmptiesTheCacheAndSaysWhatItReached(t *testing.T) {
    runtimeInstance, cacheInstance := newResetRuntimeWithArchive(t, persistence.NewCatalogStorage(nil), persistence.NewArchiveStorage(nil))

    cache := melodyruntime.MustFromRuntime[melodycachecontract.Cache](runtimeInstance, melodycache.ServiceCache)
    if setErr := cache.Set(exampleTestRuntime(), "zz-cached", "value", melodybound.Of(time.Hour), melodycachecontract.SetOptions{}); nil != setErr {
        t.Fatalf("planting an entry failed: %v", setErr)
    }

    buffer := &bytes.Buffer{}
    if runErr := NewCacheClearCommand().Run(runtimeInstance, newBoolFlagContext("unused", false, buffer)); nil != runErr {
        t.Fatalf("expected the clear to complete, got %v", runErr)
    }

    if 1 != cacheInstance.clears() {
        t.Errorf("expected one clear, got %d", cacheInstance.clears())
    }

    if _, exists, _ := melodycache.Get[any](melodycache.For(exampleTestRuntime(), cache), "zz-cached"); true == exists {
        t.Errorf("the planted entry survived the clear")
    }

    if "cache cleared: "+cacheClearedScope(runtimeInstance)+"\n" != buffer.String() {
        t.Errorf("expected the one line naming what the clear reached, got %q", buffer.String())
    }
}

func TestCacheClearCommandNamesItselfWhenTheClearFails(t *testing.T) {
    runtimeInstance, cacheInstance := newResetRuntimeWithArchive(t, persistence.NewCatalogStorage(nil), persistence.NewArchiveStorage(nil))
    cacheInstance.refusal = errors.New("redis: connection refused")

    runErr := NewCacheClearCommand().Run(runtimeInstance, newBoolFlagContext("unused", false, &bytes.Buffer{}))
    if nil == runErr || false == strings.HasPrefix(runErr.Error(), "cache clear: clearing the cache did not complete") {
        t.Fatalf("expected the refusal under the command's own name, got %v", runErr)
    }

    if false == errors.Is(runErr, cacheInstance.refusal) {
        t.Errorf("expected the backend's refusal to stay the cause, got %v", runErr)
    }
}

func TestCacheClearCommandWithANamespaceEmptiesThatNamespaceAndLeavesTheOther(t *testing.T) {
    for _, testCase := range []struct {
        namespace string
        cleared   string
    }{
        {namespace: "currency", cleared: "currency:zz-cached"},
        {namespace: "catalogue", cleared: "catalogue:zz-cached"},
    } {
        runtimeInstance, cacheInstance := newResetRuntimeWithArchive(t, persistence.NewCatalogStorage(nil), persistence.NewArchiveStorage(nil))
        backend := melodyruntime.MustFromRuntime[melodycachecontract.Backend](runtimeInstance, melodycache.ServiceCacheBackend)

        storedKeys := []string{"catalogue:zz-cached", "currency:zz-cached", "zz-cached"}
        for _, storedKey := range storedKeys {
            if setErr := backend.Set(exampleTestRuntime(), storedKey, []byte(`"planted"`), melodybound.Of(time.Hour), melodycachecontract.SetOptions{}); nil != setErr {
                t.Fatalf("planting %s failed: %v", storedKey, setErr)
            }
        }

        buffer := &bytes.Buffer{}
        if runErr := NewCacheClearCommand().Run(runtimeInstance, newStringFlagContext(map[string]string{"namespace": testCase.namespace}, buffer)); nil != runErr {
            t.Fatalf("%s: expected the namespace cleared, got %v", testCase.namespace, runErr)
        }

        if 0 != cacheInstance.clears() {
            t.Errorf("%s: expected the application's cache not cleared whole, got %d clears", testCase.namespace, cacheInstance.clears())
        }

        for _, storedKey := range storedKeys {
            exists, hasErr := backend.Has(exampleTestRuntime(), storedKey)
            if nil != hasErr || (testCase.cleared == storedKey) == exists {
                t.Errorf("%s: expected %s kept unless it is the cleared namespace's, got exists=%v, %v", testCase.namespace, storedKey, exists, hasErr)
            }
        }

        if "cache cleared: the "+testCase.namespace+" namespace alone of "+cacheClearedScope(runtimeInstance)+"\n" != buffer.String() {
            t.Errorf("%s: expected the one line naming the namespace, got %q", testCase.namespace, buffer.String())
        }
    }
}

func TestCacheClearCommandRefusesAnEmptyNamespaceAndClearsNothing(t *testing.T) {
    runtimeInstance, cacheInstance := newResetRuntimeWithArchive(t, persistence.NewCatalogStorage(nil), persistence.NewArchiveStorage(nil))

    catalogue := melodyruntime.MustFromRuntime[melodycachecontract.Cache](runtimeInstance, examplecache.ServiceCatalogueCache)
    if setErr := catalogue.Set(exampleTestRuntime(), "zz-cached", "value", melodybound.Of(time.Hour), melodycachecontract.SetOptions{}); nil != setErr {
        t.Fatalf("planting an entry failed: %v", setErr)
    }

    runErr := NewCacheClearCommand().Run(runtimeInstance, newStringFlagContext(map[string]string{"namespace": ""}, &bytes.Buffer{}))
    if nil == runErr || "cache clear: --namespace is set and empty" != runErr.Error() {
        t.Fatalf("expected the empty namespace refused naming the flag, got %v", runErr)
    }

    if 0 != cacheInstance.clears() {
        t.Errorf("expected nothing cleared, got %d clears", cacheInstance.clears())
    }

    if _, exists, _ := melodycache.Get[string](melodycache.For(exampleTestRuntime(), catalogue), "zz-cached"); false == exists {
        t.Errorf("expected the catalogue's entry kept")
    }
}

func TestCacheClearCommandRefusesANamespaceTheApplicationDoesNotDeclare(t *testing.T) {
    runtimeInstance, cacheInstance := newResetRuntimeWithArchive(t, persistence.NewCatalogStorage(nil), persistence.NewArchiveStorage(nil))

    catalogue := melodyruntime.MustFromRuntime[melodycachecontract.Cache](runtimeInstance, examplecache.ServiceCatalogueCache)
    if setErr := catalogue.Set(exampleTestRuntime(), "zz-cached", "value", melodybound.Of(time.Hour), melodycachecontract.SetOptions{}); nil != setErr {
        t.Fatalf("planting an entry failed: %v", setErr)
    }

    runErr := NewCacheClearCommand().Run(runtimeInstance, newStringFlagContext(map[string]string{"namespace": "catalog"}, &bytes.Buffer{}))
    if nil == runErr || "cache clear: the namespace is not one this application declares" != runErr.Error() {
        t.Fatalf("expected the undeclared namespace refused, got %v", runErr)
    }

    if 0 != cacheInstance.clears() {
        t.Errorf("expected nothing cleared, got %d clears", cacheInstance.clears())
    }

    if _, exists, _ := melodycache.Get[string](melodycache.For(exampleTestRuntime(), catalogue), "zz-cached"); false == exists {
        t.Errorf("expected the catalogue's entry kept")
    }
}
