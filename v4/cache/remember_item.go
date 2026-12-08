package cache

import (
    "sync"

    "github.com/precision-soft/melody/v4/bound"
)

/* RememberItem is what the callback of one Remember computation says about the entry it computes. */
type RememberItem struct {
    mutex          sync.Mutex
    ttl            bound.Duration
    isStoreSkipped bool
}

/* SetTtl chooses the lifetime of the entry this computation stores; see .documentation/package/CACHE.md. */
func (instance *RememberItem) SetTtl(ttl bound.Duration) {
    if nil == instance {
        return
    }

    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    instance.ttl = ttl
}

/* SkipStore asks that the value this computation answers is not stored; see .documentation/package/CACHE.md. */
func (instance *RememberItem) SkipStore() {
    if nil == instance {
        return
    }

    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    instance.isStoreSkipped = true
}

/* Ttl answers the ttl SetTtl chose, absent when none was chosen. */
func (instance *RememberItem) Ttl() bound.Duration {
    if nil == instance {
        return bound.Duration{}
    }

    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    return instance.ttl
}

/* IsStoreSkipped answers true once SkipStore asked that the value is not stored. */
func (instance *RememberItem) IsStoreSkipped() bool {
    if nil == instance {
        return false
    }

    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    return instance.isStoreSkipped
}

/* the item read once, when the callback returned: what the store is told */
type rememberStoreChoice struct {
    ttl            bound.Duration
    isStoreSkipped bool
}

func (instance *RememberItem) storeChoice() rememberStoreChoice {
    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    return rememberStoreChoice{
        ttl:            instance.ttl,
        isStoreSkipped: instance.isStoreSkipped,
    }
}
