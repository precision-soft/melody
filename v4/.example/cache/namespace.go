package cache

import (
    melodycache "github.com/precision-soft/melody/v4/cache"
    melodycachecontract "github.com/precision-soft/melody/v4/cache/contract"
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
    melodyruntime "github.com/precision-soft/melody/v4/container/runtime"
)

/* the accounts and the catalogue report's reading stay on the application's cache, outside both namespaces */
const (
    NamespaceCatalogue = "catalogue"
    NamespaceCurrency  = "currency"

    ServiceCatalogueCache = "service.example.cache.catalogue"
    ServiceCurrencyCache  = "service.example.cache.currency"
)

/* CatalogueCache is a type of its own so the wiring injects it by type beside the application's cache */
type CatalogueCache interface {
    melodycachecontract.Cache
}

type CurrencyCache interface {
    melodycachecontract.Cache
}

func Namespaces() []string {
    return []string{NamespaceCatalogue, NamespaceCurrency}
}

func NamespaceServiceName(namespace string) (string, bool) {
    switch namespace {
    case NamespaceCatalogue:
        return ServiceCatalogueCache, true
    case NamespaceCurrency:
        return ServiceCurrencyCache, true
    }

    return "", false
}

/* NewNamespacedCache leaves the backend to the container, so closing the cache closes the namespace alone. */
func NewNamespacedCache(backend melodycachecontract.Backend, serializer melodycachecontract.Serializer, namespace string) (*melodycache.Manager, error) {
    namespacedBackend, namespaceErr := melodycache.NewNamespacedBackend(backend, namespace, melodycache.NamespacedBackendConfig{})
    if nil != namespaceErr {
        return nil, namespaceErr
    }

    return melodycache.NewManager(namespacedBackend, serializer, melodycache.ManagerConfig{OwnsBackend: true}), nil
}

func CatalogueFromRuntime(runtimeInstance melodycontainercontract.Runtime) (melodycache.Bound, error) {
    cacheInstance, resolveErr := melodyruntime.FromRuntime[CatalogueCache](runtimeInstance, ServiceCatalogueCache)
    if nil != resolveErr {
        return melodycache.Bound{}, resolveErr
    }

    return melodycache.For(runtimeInstance, cacheInstance), nil
}

func CurrencyFromRuntime(runtimeInstance melodycontainercontract.Runtime) (melodycache.Bound, error) {
    cacheInstance, resolveErr := melodyruntime.FromRuntime[CurrencyCache](runtimeInstance, ServiceCurrencyCache)
    if nil != resolveErr {
        return melodycache.Bound{}, resolveErr
    }

    return melodycache.For(runtimeInstance, cacheInstance), nil
}
