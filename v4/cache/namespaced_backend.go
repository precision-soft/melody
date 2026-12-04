package cache

import (
    "context"
    "sort"
    "strings"
    "sync/atomic"
    "unicode"
    "unicode/utf8"

    "github.com/precision-soft/melody/v4/bound"
    cachecontract "github.com/precision-soft/melody/v4/cache/contract"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
    "github.com/precision-soft/melody/v4/internal"
)

const NamespaceSeparator = ":"

type NamespacedBackendConfig struct {
    /* OwnsBackend closes the inner backend with the namespace; off, whoever built the backend closes it. */
    OwnsBackend bool
}

/* NamespacedBackend judges the caller's key within the room the namespace leaves under the inner backend's key limit, so a key refusal names the caller's key; any other refusal of the inner backend, a counter's included, names the stored key. */
type NamespacedBackend struct {
    backend      cachecontract.Backend
    namespace    string
    prefix       string
    maxKeyLength int
    ownsBackend  bool
    closed       atomic.Bool
}

/* NewNamespacedBackend refuses an empty namespace or one holding NamespaceSeparator, either of which would reach keys outside it, and one that leaves no byte for a key under the inner backend's limit; an inner backend answering a MaxKeyLength below 1 is refused as breaking the contract. */
func NewNamespacedBackend(backend cachecontract.Backend, namespace string, config NamespacedBackendConfig) (*NamespacedBackend, error) {
    if true == internal.IsNilInterface(backend) {
        return nil, exception.NewError(
            "cache backend is nil",
            exceptioncontract.Context{"argument": "backend"},
            nil,
        )
    }

    if namespaceErr := validateNamespace(namespace); nil != namespaceErr {
        return nil, namespaceErr
    }

    innerMaxKeyLength := backend.MaxKeyLength()
    if 1 > innerMaxKeyLength {
        return nil, exception.NewError(
            "cache backend max key length is not positive",
            exceptioncontract.Context{"argument": "backend", "maxKeyLength": innerMaxKeyLength},
            nil,
        )
    }

    prefix := namespace + NamespaceSeparator
    if innerMaxKeyLength <= len(prefix) {
        return nil, exception.NewError(
            "cache namespace is too long",
            exceptioncontract.Context{
                "argument":        "namespace",
                "namespace":       renderedCacheKey(namespace),
                "namespaceLength": len(namespace),
                "maxKeyLength":    innerMaxKeyLength,
            },
            nil,
        )
    }

    return &NamespacedBackend{
        backend:      backend,
        namespace:    namespace,
        prefix:       prefix,
        maxKeyLength: innerMaxKeyLength - len(prefix),
        ownsBackend:  config.OwnsBackend,
    }, nil
}

func validateNamespace(namespace string) error {
    if "" == namespace {
        return exception.NewError(
            "cache namespace is empty",
            exceptioncontract.Context{"argument": "namespace"},
            nil,
        )
    }

    if true == strings.Contains(namespace, NamespaceSeparator) {
        return exception.NewError(
            "cache namespace holds the namespace separator",
            exceptioncontract.Context{"argument": "namespace", "namespace": renderedCacheKey(namespace), "separator": NamespaceSeparator},
            nil,
        )
    }

    if false == utf8.ValidString(namespace) {
        return exception.NewError(
            "cache namespace is not valid utf-8",
            exceptioncontract.Context{"argument": "namespace"},
            nil,
        )
    }

    for _, character := range namespace {
        if true == unicode.IsSpace(character) || true == unicode.IsControl(character) {
            return exception.NewError(
                "cache namespace holds whitespace or a control character",
                exceptioncontract.Context{"argument": "namespace", "namespace": renderedCacheKey(namespace)},
                nil,
            )
        }
    }

    return nil
}

func (instance *NamespacedBackend) Namespace() string {
    return instance.namespace
}

/* MaxKeyLength is the room the namespace leaves for the caller's key. */
func (instance *NamespacedBackend) MaxKeyLength() int {
    return instance.maxKeyLength
}

func (instance *NamespacedBackend) Closed() bool {
    if true == instance.closed.Load() {
        return true
    }

    return instance.backend.Closed()
}

func (instance *NamespacedBackend) refuseBeforeArguments(runtimeInstance containercontract.Runtime, door string) error {
    if nilErr := containercontract.RefuseNilRuntime(runtimeInstance, door); nil != nilErr {
        return nilErr
    }

    if true == instance.Closed() {
        return closedBackendError()
    }

    return nil
}

func (instance *NamespacedBackend) namespacedKey(key string) (string, error) {
    if keyErr := validateKey(key, instance.maxKeyLength); nil != keyErr {
        return "", keyErr
    }

    return instance.prefix + key, nil
}

func (instance *NamespacedBackend) namespacedKeys(keys []string) ([]string, error) {
    namespacedKeys := make([]string, 0, len(keys))
    for _, key := range keys {
        namespacedKey, keyErr := instance.namespacedKey(key)
        if nil != keyErr {
            return nil, keyErr
        }

        namespacedKeys = append(namespacedKeys, namespacedKey)
    }

    return namespacedKeys, nil
}

func (instance *NamespacedBackend) Get(runtimeInstance containercontract.Runtime, key string) ([]byte, bool, error) {
    if refusalErr := instance.refuseBeforeArguments(runtimeInstance, "cache.NamespacedBackend.Get"); nil != refusalErr {
        return nil, false, refusalErr
    }

    namespacedKey, keyErr := instance.namespacedKey(key)
    if nil != keyErr {
        return nil, false, keyErr
    }

    return instance.backend.Get(runtimeInstance, namespacedKey)
}

func (instance *NamespacedBackend) Set(runtimeInstance containercontract.Runtime, key string, payload []byte, ttl bound.Duration, options cachecontract.SetOptions) error {
    if refusalErr := instance.refuseBeforeArguments(runtimeInstance, "cache.NamespacedBackend.Set"); nil != refusalErr {
        return refusalErr
    }

    namespacedKey, keyErr := instance.namespacedKey(key)
    if nil != keyErr {
        return keyErr
    }

    return instance.backend.Set(runtimeInstance, namespacedKey, payload, ttl, options)
}

func (instance *NamespacedBackend) Delete(runtimeInstance containercontract.Runtime, key string) error {
    if refusalErr := instance.refuseBeforeArguments(runtimeInstance, "cache.NamespacedBackend.Delete"); nil != refusalErr {
        return refusalErr
    }

    namespacedKey, keyErr := instance.namespacedKey(key)
    if nil != keyErr {
        return keyErr
    }

    return instance.backend.Delete(runtimeInstance, namespacedKey)
}

func (instance *NamespacedBackend) Has(runtimeInstance containercontract.Runtime, key string) (bool, error) {
    if refusalErr := instance.refuseBeforeArguments(runtimeInstance, "cache.NamespacedBackend.Has"); nil != refusalErr {
        return false, refusalErr
    }

    namespacedKey, keyErr := instance.namespacedKey(key)
    if nil != keyErr {
        return false, keyErr
    }

    return instance.backend.Has(runtimeInstance, namespacedKey)
}

/* Clear deletes the namespace's keys alone. */
func (instance *NamespacedBackend) Clear(runtimeInstance containercontract.Runtime) error {
    if refusalErr := instance.refuseBeforeArguments(runtimeInstance, "cache.NamespacedBackend.Clear"); nil != refusalErr {
        return refusalErr
    }

    return instance.backend.ClearByPrefix(runtimeInstance, instance.prefix)
}

func (instance *NamespacedBackend) ClearByPrefix(runtimeInstance containercontract.Runtime, prefix string) error {
    if refusalErr := instance.refuseBeforeArguments(runtimeInstance, "cache.NamespacedBackend.ClearByPrefix"); nil != refusalErr {
        return refusalErr
    }

    namespacedPrefix, prefixErr := instance.namespacedKey(prefix)
    if nil != prefixErr {
        return prefixErr
    }

    return instance.backend.ClearByPrefix(runtimeInstance, namespacedPrefix)
}

func (instance *NamespacedBackend) Many(runtimeInstance containercontract.Runtime, keys []string) (map[string][]byte, error) {
    if refusalErr := instance.refuseBeforeArguments(runtimeInstance, "cache.NamespacedBackend.Many"); nil != refusalErr {
        return nil, refusalErr
    }

    namespacedKeys, keyErr := instance.namespacedKeys(keys)
    if nil != keyErr {
        return nil, keyErr
    }

    namespacedPayloads, manyErr := instance.backend.Many(runtimeInstance, namespacedKeys)
    if nil != manyErr {
        return nil, manyErr
    }

    payloads := make(map[string][]byte, len(namespacedPayloads))
    for index, namespacedKey := range namespacedKeys {
        payload, present := namespacedPayloads[namespacedKey]
        if false == present {
            continue
        }

        payloads[keys[index]] = payload
    }

    return payloads, nil
}

func (instance *NamespacedBackend) SetMultiple(runtimeInstance containercontract.Runtime, items map[string][]byte, ttl bound.Duration, options cachecontract.SetOptions) error {
    if refusalErr := instance.refuseBeforeArguments(runtimeInstance, "cache.NamespacedBackend.SetMultiple"); nil != refusalErr {
        return refusalErr
    }

    /* the ttl is judged before the keys, as every backend judges a batch write */
    if _, ttlErr := cachecontract.ResolveTtl(ttl); nil != ttlErr {
        return ttlErr
    }

    /* sorted, so a malformed batch answers the same refusal every time */
    keys := make([]string, 0, len(items))
    for key := range items {
        keys = append(keys, key)
    }
    sort.Strings(keys)

    namespacedItems := make(map[string][]byte, len(items))
    for _, key := range keys {
        namespacedKey, keyErr := instance.namespacedKey(key)
        if nil != keyErr {
            return keyErr
        }

        namespacedItems[namespacedKey] = items[key]
    }

    return instance.backend.SetMultiple(runtimeInstance, namespacedItems, ttl, options)
}

func (instance *NamespacedBackend) DeleteMultiple(runtimeInstance containercontract.Runtime, keys []string) error {
    if refusalErr := instance.refuseBeforeArguments(runtimeInstance, "cache.NamespacedBackend.DeleteMultiple"); nil != refusalErr {
        return refusalErr
    }

    namespacedKeys, keyErr := instance.namespacedKeys(keys)
    if nil != keyErr {
        return keyErr
    }

    return instance.backend.DeleteMultiple(runtimeInstance, namespacedKeys)
}

func (instance *NamespacedBackend) Increment(runtimeInstance containercontract.Runtime, key string, delta int64, options cachecontract.CounterOptions) (int64, error) {
    if refusalErr := instance.refuseBeforeArguments(runtimeInstance, "cache.NamespacedBackend.Increment"); nil != refusalErr {
        return 0, refusalErr
    }

    namespacedKey, keyErr := instance.namespacedKey(key)
    if nil != keyErr {
        return 0, keyErr
    }

    return instance.backend.Increment(runtimeInstance, namespacedKey, delta, options)
}

func (instance *NamespacedBackend) Decrement(runtimeInstance containercontract.Runtime, key string, delta int64, options cachecontract.CounterOptions) (int64, error) {
    if refusalErr := instance.refuseBeforeArguments(runtimeInstance, "cache.NamespacedBackend.Decrement"); nil != refusalErr {
        return 0, refusalErr
    }

    namespacedKey, keyErr := instance.namespacedKey(key)
    if nil != keyErr {
        return 0, keyErr
    }

    return instance.backend.Decrement(runtimeInstance, namespacedKey, delta, options)
}

func (instance *NamespacedBackend) CloseWithContext(closeContext context.Context) error {
    instance.closed.Store(true)

    if false == instance.ownsBackend {
        return nil
    }

    return instance.backend.CloseWithContext(closeContext)
}

var _ cachecontract.Backend = (*NamespacedBackend)(nil)
