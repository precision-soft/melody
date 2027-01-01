package internal

import (
    "runtime"
    "testing"
)

func TestBuiltRecord_CountsAValueForTheApplicationWhoseProviderBuiltItAndCallsOnlyItsHook(t *testing.T) {
    record := &builtRecord{}

    firstOwns, secondOwns := false, false
    first := record.claim(func() bool { return firstOwns })
    second := record.claim(func() bool { return secondOwns })

    firstCalls, secondCalls := 0, 0
    first.ArmAfterBoot(func() { firstCalls++ })
    second.ArmAfterBoot(func() { secondCalls++ })

    firstOwns = true
    record.record()
    firstOwns = false

    if 1 != first.Built() || 0 != second.Built() || 1 != firstCalls || 0 != secondCalls {
        t.Fatalf("expected the value counted and announced for its own application only, got %d/%d built and %d/%d calls", first.Built(), second.Built(), firstCalls, secondCalls)
    }

    secondOwns = true
    record.record()

    if 1 != first.Built() || 1 != second.Built() || 1 != firstCalls || 1 != secondCalls {
        t.Fatalf("expected the second application's hook left in place by the first's, got %d/%d built and %d/%d calls", first.Built(), second.Built(), firstCalls, secondCalls)
    }

    if 2 != record.count() {
        t.Fatalf("expected the process count to hold both, got %d", record.count())
    }

    record.forget()
    secondOwns = false
    record.record()

    if 2 != first.Built() || 2 != second.Built() {
        t.Fatalf("expected an unclaimed value after a forget counted for both, got %d and %d", first.Built(), second.Built())
    }
}

func TestBuiltRecord_AValueBuiltOutsideEveryProviderCountsForEveryApplication(t *testing.T) {
    record := &builtRecord{}

    first := record.claim(func() bool { return false })
    second := record.claim(func() bool { return false })

    calls := 0
    first.ArmAfterBoot(func() { calls++ })
    second.ArmAfterBoot(func() { calls++ })

    record.record()

    if 1 != first.Built() || 1 != second.Built() || 2 != calls {
        t.Fatalf("expected an unclaimed value counted and announced for both, got %d/%d built and %d calls", first.Built(), second.Built(), calls)
    }

    record.forget()

    if 0 != first.Built() || 0 != record.count() {
        t.Fatalf("expected the forget to take the unclaimed count back, got %d and %d", first.Built(), record.count())
    }
}

func TestBuiltValueClaim_AReleasedClaimIsCalledNoMoreAndClaimsNothing(t *testing.T) {
    record := &builtRecord{}

    released := record.claim(func() bool { return true })
    calls := 0
    released.ArmAfterBoot(func() { calls++ })
    released.Release()

    remaining := record.claim(func() bool { return false })

    record.record()

    if 0 != calls || 0 != released.claimed.Load() || 1 != remaining.Built() {
        t.Fatalf("expected a released claim neither called nor claiming, got %d calls, %d claimed, %d for the remaining", calls, released.claimed.Load(), remaining.Built())
    }
}

func TestBuiltRecord_AClaimNoApplicationHoldsAnyMoreIsDroppedWithoutARelease(t *testing.T) {
    record := &builtRecord{}

    _ = record.claim(func() bool { return false })
    kept := record.claim(func() bool { return false })

    for attempt := 0; 5 > attempt; attempt++ {
        runtime.GC()
    }

    record.record()

    record.mutex.Lock()
    remaining := len(record.claims)
    record.mutex.Unlock()

    if 1 != remaining || 1 != kept.Built() {
        t.Fatalf("expected the record to hold only the claim still referenced, got %d claims and %d built for the kept one", remaining, kept.Built())
    }

    runtime.KeepAlive(kept)
}
