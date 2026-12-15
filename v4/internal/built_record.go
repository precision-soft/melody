package internal

import (
    "slices"
    "sync"
    "sync/atomic"
    "weak"
)

/* builtRecord counts a kind of value the boot warns of: each one is the application's whose container's provider built it on the recording goroutine, and one built outside every provider is counted for every application */
type builtRecord struct {
    built     atomic.Int64
    unclaimed atomic.Int64
    mutex     sync.Mutex
    /* weak, so an application dropped without its close does not pin its container's graph for the process */
    claims    []weak.Pointer[BuiltValueClaim]
}

/* BuiltValueClaim is one application's share of a kind of built value: the ones a creation of its own container built, and the hook it armed for one built after its boot warnings were written */
type BuiltValueClaim struct {
    record    *builtRecord
    owns      func() bool
    claimed   atomic.Int64
    afterBoot atomic.Pointer[func()]
}

func (instance *builtRecord) record() {
    instance.built.Add(1)

    claims := instance.liveClaims()

    for _, claim := range claims {
        if true == claim.owns() {
            claim.claimed.Add(1)
            claim.callAfterBoot()

            return
        }
    }

    instance.unclaimed.Add(1)

    for _, claim := range claims {
        claim.callAfterBoot()
    }
}

/* forget takes back a count no application claimed first, since a test forgets what it recorded outside a provider */
func (instance *builtRecord) forget() {
    instance.built.Add(-1)

    for {
        unclaimed := instance.unclaimed.Load()
        if 0 >= unclaimed || true == instance.unclaimed.CompareAndSwap(unclaimed, unclaimed-1) {
            return
        }
    }
}

/* liveClaims answers the claims an application still holds and drops the ones collected */
func (instance *builtRecord) liveClaims() []*BuiltValueClaim {
    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    claims := make([]*BuiltValueClaim, 0, len(instance.claims))
    instance.claims = slices.DeleteFunc(instance.claims, func(pointer weak.Pointer[BuiltValueClaim]) bool {
        claim := pointer.Value()
        if nil == claim {
            return true
        }

        claims = append(claims, claim)

        return false
    })

    return claims
}

func (instance *builtRecord) count() int64 {
    return instance.built.Load()
}

/* claim registers an application's share; owns answers whether the recording goroutine runs one of its container's providers */
func (instance *builtRecord) claim(owns func() bool) *BuiltValueClaim {
    claim := &BuiltValueClaim{record: instance, owns: owns}

    instance.mutex.Lock()
    instance.claims = append(instance.claims, weak.Make(claim))
    instance.mutex.Unlock()

    return claim
}

/* Built answers the values of the kind this application's providers built, plus those built outside every provider */
func (instance *BuiltValueClaim) Built() int64 {
    return instance.claimed.Load() + max(0, instance.record.unclaimed.Load())
}

/* ArmAfterBoot installs the hook a later value of the kind, this application's or one built outside every provider, calls */
func (instance *BuiltValueClaim) ArmAfterBoot(hook func()) {
    instance.afterBoot.Store(&hook)
}

func (instance *BuiltValueClaim) Release() {
    instance.afterBoot.Store(nil)

    instance.record.mutex.Lock()
    defer instance.record.mutex.Unlock()

    instance.record.claims = slices.DeleteFunc(instance.record.claims, func(pointer weak.Pointer[BuiltValueClaim]) bool {
        claim := pointer.Value()

        return nil == claim || claim == instance
    })
}

func (instance *BuiltValueClaim) callAfterBoot() {
    if hook := instance.afterBoot.Load(); nil != hook {
        (*hook)()
    }
}
