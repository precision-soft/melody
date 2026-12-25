package cache

import (
    "sync/atomic"
    "time"
)

/* memoryEntryConfig is what an item carries beside its key and payload; no ExpiresAt is an item that does not expire. */
type memoryEntryConfig struct {
    CreatedAt time.Time
    ExpiresAt *time.Time
}

func newMemoryEntry(key string, payload []byte, config memoryEntryConfig) *memoryEntry {
    var expiresAtCopy *time.Time
    if nil != config.ExpiresAt {
        value := *config.ExpiresAt
        expiresAtCopy = &value
    }

    var payloadCopy []byte
    if nil != payload {
        payloadCopy = append([]byte{}, payload...)
    }

    item := &memoryEntry{
        key:       key,
        payload:   payloadCopy,
        createdAt: config.CreatedAt,
        expiresAt: expiresAtCopy,
    }

    item.lastAccessedAtNano.Store(config.CreatedAt.UnixNano())

    return item
}

type memoryEntry struct {
    key                string
    payload            []byte
    createdAt          time.Time
    expiresAt          *time.Time
    lastAccessedAtNano atomic.Int64
    hitCount           atomic.Uint64
}

func (instance *memoryEntry) Key() string {
    return instance.key
}

func (instance *memoryEntry) Payload() []byte {
    if nil == instance.payload {
        return nil
    }

    return append([]byte{}, instance.payload...)
}

func (instance *memoryEntry) CreatedAt() time.Time {
    return instance.createdAt
}

func (instance *memoryEntry) ExpiresAt() *time.Time {
    if nil == instance.expiresAt {
        return nil
    }

    value := *instance.expiresAt

    return &value
}

func (instance *memoryEntry) Touch(accessTime time.Time) {
    instance.lastAccessedAtNano.Store(accessTime.UnixNano())
    instance.hitCount.Add(1)
}

func (instance *memoryEntry) LastAccessedAt() time.Time {
    return time.Unix(0, instance.lastAccessedAtNano.Load())
}

func (instance *memoryEntry) HitCount() uint64 {
    return instance.hitCount.Load()
}
