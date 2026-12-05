package cache

import (
    "context"
    "testing"
    "time"

    melodybound "github.com/precision-soft/melody/v4/bound"
    melodycache "github.com/precision-soft/melody/v4/cache"
    melodycachecontract "github.com/precision-soft/melody/v4/cache/contract"
    melodyclock "github.com/precision-soft/melody/v4/clock"
    melodycontainer "github.com/precision-soft/melody/v4/container"
    melodyruntime "github.com/precision-soft/melody/v4/container/runtime"
)

func TestNewNamespacedCache_ClosingTheCacheClosesItsNamespaceAndLeavesTheSharedBackendOpen(t *testing.T) {
    backend := melodycache.NewInMemoryBackend(melodycache.InMemoryBackendConfig{Clock: melodyclock.NewSystemClock()})
    t.Cleanup(func() {
        _ = backend.CloseWithContext(context.Background())
    })

    runtimeInstance := melodyruntime.NewRun(context.Background(), melodycontainer.NewContainer(melodycontainer.ContainerConfig{}).NewScope())

    catalogue, catalogueErr := NewNamespacedCache(backend, melodycache.NewJsonSerializer(), NamespaceCatalogue)
    if nil != catalogueErr {
        t.Fatalf("catalogue: %v", catalogueErr)
    }

    currency, currencyErr := NewNamespacedCache(backend, melodycache.NewJsonSerializer(), NamespaceCurrency)
    if nil != currencyErr {
        t.Fatalf("currency: %v", currencyErr)
    }

    for _, cacheInstance := range []*melodycache.Manager{catalogue, currency} {
        if setErr := cacheInstance.Set(runtimeInstance, "entry", "value", melodybound.Of(time.Minute), melodycachecontract.SetOptions{}); nil != setErr {
            t.Fatalf("set: %v", setErr)
        }
    }

    if closeErr := catalogue.CloseWithContext(context.Background()); nil != closeErr {
        t.Fatalf("close: %v", closeErr)
    }

    if _, getErr := catalogue.Has(runtimeInstance, "entry"); nil == getErr || "cache backend is closed" != getErr.Error() {
        t.Fatalf("expected the closed cache's namespace closed with it, got %v", getErr)
    }

    if exists, hasErr := currency.Has(runtimeInstance, "entry"); nil != hasErr || false == exists {
        t.Fatalf("expected the other namespace served by the shared backend, got %v, %v", exists, hasErr)
    }

    if exists, hasErr := backend.Has(runtimeInstance, "catalogue:entry"); nil != hasErr || false == exists {
        t.Fatalf("expected the shared backend left open, got %v, %v", exists, hasErr)
    }
}
