package cache

import (
    melodycache "github.com/precision-soft/melody/v4/cache"
    melodycachecontract "github.com/precision-soft/melody/v4/cache/contract"
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
    melodyruntime "github.com/precision-soft/melody/v4/container/runtime"
)

/* the two stores hold counters and existence marks the serializer never decodes, so their keys carry no layout token and outlive a deploy that changed a cached type: <namespace>:welcome_email: and <namespace>:product_view: on redis */
const (
    StoreWelcomeEmail = "welcome_email"
    StoreProductView  = "product_view"

    ServiceWelcomeEmailCache = "service.example.cache.welcome_email"
    ServiceProductViewCache  = "service.example.cache.product_view"
)

/* WelcomeEmailCache records the welcome messages sent where the catalogue has no database to record them in */
type WelcomeEmailCache interface {
    melodycachecontract.Cache
}

/* ProductViewCache holds the product view counters */
type ProductViewCache interface {
    melodycachecontract.Cache
}

func Stores() []string {
    return []string{StoreWelcomeEmail, StoreProductView}
}

func StoreServiceName(store string) (string, bool) {
    switch store {
    case StoreWelcomeEmail:
        return ServiceWelcomeEmailCache, true
    case StoreProductView:
        return ServiceProductViewCache, true
    }

    return "", false
}

/* StoreKeyPrefix is a store's prefix on redis, the namespace and the store's name with no layout token */
func StoreKeyPrefix(namespace string, store string) string {
    return namespace + ":" + store + ":"
}

func ProductViewFromRuntime(runtimeInstance melodycontainercontract.Runtime) (melodycache.Bound, error) {
    cacheInstance, resolveErr := melodyruntime.FromRuntime[ProductViewCache](runtimeInstance, ServiceProductViewCache)
    if nil != resolveErr {
        return melodycache.Bound{}, resolveErr
    }

    return melodycache.For(runtimeInstance, cacheInstance), nil
}
