package contract

import (
    "context"

    "github.com/precision-soft/melody/v4/bound"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
)

/* SetOptions is what one write declares beside its ttl, at the cache and at the backend alike; it has no field yet, so that one can be added after the tag where a parameter could not. */
type SetOptions struct{}

/* Cache is the application's view of a store of typed values; see .documentation/package/CACHE.md. */
type Cache interface {
    Get(runtimeInstance containercontract.Runtime, key string, target any) (bool, error)

    Set(runtimeInstance containercontract.Runtime, key string, value any, ttl bound.Duration, options SetOptions) error

    Delete(runtimeInstance containercontract.Runtime, key string) error

    Has(runtimeInstance containercontract.Runtime, key string) (bool, error)

    Clear(runtimeInstance containercontract.Runtime) error

    /* Many reads the present, decodable keys into target, a non-nil pointer to a map; see .documentation/package/CACHE.md. */
    Many(runtimeInstance containercontract.Runtime, keys []string, target any) error

    SetMultiple(runtimeInstance containercontract.Runtime, items map[string]any, ttl bound.Duration, options SetOptions) error

    DeleteMultiple(runtimeInstance containercontract.Runtime, keys []string) error

    Increment(runtimeInstance containercontract.Runtime, key string, delta int64, options CounterOptions) (int64, error)

    Decrement(runtimeInstance containercontract.Runtime, key string, delta int64, options CounterOptions) (int64, error)

    /* GetCounter reads a key Increment or Decrement wrote, counting nothing: the count is stored as decimal text rather than through the serializer, so Get cannot read it. An absent or expired key answers false and no error; a payload that is not such a count is refused naming the key. */
    GetCounter(runtimeInstance containercontract.Runtime, key string) (int64, bool, error)

    /* RoundTrip writes into target what value reads back as once stored, the store untouched. */
    RoundTrip(value any, target any) error

    CloseWithContext(closeContext context.Context) error
}
