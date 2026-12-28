package cron

import (
    "context"
    "sync"
    "testing"
    "time"

    "github.com/precision-soft/melody/v4/clock"
)

func runTheMinuteArmedBeforeAStall(t *testing.T, stall time.Duration, schedule *Schedule) {
    t.Helper()

    start := time.Date(2026, 12, 27, 10, 0, 59, 900_000_000, time.UTC)
    leaseClock := clock.NewFrozenClock(start)
    locker := newSharedInMemoryLocker(leaseClock)

    onTime := &countingCommand{commandName: "job"}
    held := &countingCommand{commandName: "job"}

    other := newTickDedupRunner(onTime, EntryConfig{Schedule: schedule}, RunnerConfig{TickDedup: TickDedupConfig{Locker: locker}})
    if report, _ := dispatchMinute(t, other, newRunnerTestRuntime(context.Background()), start.Truncate(time.Minute).Add(time.Minute)); 1 != len(report.Ran) {
        t.Fatalf("expected the replica on time to run its minute, got %d", len(report.Ran))
    }

    runner := newTickDedupRunner(held, EntryConfig{Schedule: schedule}, RunnerConfig{TickDedup: TickDedupConfig{Locker: locker}})
    var mutex sync.Mutex
    reads := 0
    runner.now = func() time.Time {
        mutex.Lock()
        defer mutex.Unlock()
        reads++
        if 1 == reads {
            return start
        }

        return start.Add(stall)
    }
    leaseClock.Advance(stall)

    ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
    defer cancel()
    _ = runner.runLoop(newRunnerTestRuntime(ctx), time.UTC, nil)

    if 0 != held.runCount.Load() {
        t.Errorf("the 10:01 tick ran a second time, %s late", stall)
    }
}

func TestRunnerCommand_AMinuteArmedBeforeAStallIsNotRunAgainAfterAnotherReplica(t *testing.T) {
    hourly := &Schedule{Minute: "1"}
    daily := &Schedule{Minute: "1", Hour: "10"}

    runTheMinuteArmedBeforeAStall(t, 4*time.Minute, hourly)
    runTheMinuteArmedBeforeAStall(t, 10*time.Minute, hourly)
    runTheMinuteArmedBeforeAStall(t, 2*time.Hour, daily)
    runTheMinuteArmedBeforeAStall(t, 8*time.Hour, daily)
}
