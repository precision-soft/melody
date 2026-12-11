package internal

import (
    "testing"
)

func TestBuiltRecord_CountsAndCallsTheArmedHookOnARecord(t *testing.T) {
    record := &builtRecord{}

    calls := 0
    disarm := record.armAfterBoot(func() { calls++ })

    record.record()
    record.record()
    record.forget()

    if 1 != record.count() || 2 != calls {
        t.Fatalf("expected one counted and the hook called twice, got %d and %d", record.count(), calls)
    }

    disarm()
    record.record()

    if 2 != calls {
        t.Fatalf("expected a disarmed hook called no more, got %d calls", calls)
    }
}

func TestBuiltRecord_ADisarmLeavesAHookArmedSinceInPlace(t *testing.T) {
    record := &builtRecord{}

    firstCalls, secondCalls := 0, 0
    disarmFirst := record.armAfterBoot(func() { firstCalls++ })
    record.armAfterBoot(func() { secondCalls++ })

    disarmFirst()
    record.record()

    if 0 != firstCalls || 1 != secondCalls {
        t.Fatalf("expected the first disarm to leave the second hook armed, got %d and %d", firstCalls, secondCalls)
    }
}
