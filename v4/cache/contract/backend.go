package contract

import (
    "context"

    "github.com/precision-soft/melody/v4/bound"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
)

/* MaxKeyLength is the default longest key in bytes of the shipped backends. */
const MaxKeyLength = 1024

/* Backend is the byte store behind a cache, one key grammar and one refusal order across implementations; see .documentation/package/CACHE.md. */
type Backend interface {
    Get(runtimeInstance containercontract.Runtime, key string) ([]byte, bool, error)

    Set(runtimeInstance containercontract.Runtime, key string, payload []byte, ttl bound.Duration, options SetOptions) error

    Delete(runtimeInstance containercontract.Runtime, key string) error

    Has(runtimeInstance containercontract.Runtime, key string) (bool, error)

    Clear(runtimeInstance containercontract.Runtime) error

    /* ClearByPrefix judges prefix as a key, so the empty prefix is refused: Clear is the door for every key. */
    ClearByPrefix(runtimeInstance containercontract.Runtime, prefix string) error

    Many(runtimeInstance containercontract.Runtime, keys []string) (map[string][]byte, error)

    SetMultiple(runtimeInstance containercontract.Runtime, items map[string][]byte, ttl bound.Duration, options SetOptions) error

    DeleteMultiple(runtimeInstance containercontract.Runtime, keys []string) error

    Increment(runtimeInstance containercontract.Runtime, key string, delta int64, options CounterOptions) (int64, error)

    Decrement(runtimeInstance containercontract.Runtime, key string, delta int64, options CounterOptions) (int64, error)

    /* MaxKeyLength answers the longest key the backend admits, at least 1, so a decorator over it judges a key against it; a backend without a limit of its own answers math.MaxInt. */
    MaxKeyLength() int

    /* Closed answers whether the backend refuses with cache backend is closed, so a decorator over it answers that before it judges a key or a ttl. */
    Closed() bool

    CloseWithContext(closeContext context.Context) error
}
