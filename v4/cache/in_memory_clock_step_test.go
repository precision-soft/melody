package cache

import (
    "context"
    "fmt"
    "testing"
    "time"

    "github.com/precision-soft/melody/v4/bound"
    cachecontract "github.com/precision-soft/melody/v4/cache/contract"
    "github.com/precision-soft/melody/v4/clock"
)

func hotKeySurvives(t *testing.T, step time.Duration) bool {
    frozen := clock.NewFrozenClock(time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC))
    backend := NewInMemoryBackend(InMemoryBackendConfig{MaxItems: bound.Of(100), Clock: frozen})
    defer func() { _ = backend.CloseWithContext(context.Background()) }()
    runtimeInstance := testRuntime()

    set := func(key string) {
        if err := backend.Set(runtimeInstance, key, []byte("v"), bound.Of(24*time.Hour), cachecontract.SetOptions{}); nil != err {
            t.Fatal(err)
        }
    }

    set("hot")
    frozen.TravelTo(frozen.Now().Add(step))

    for index := 0; index < 300; index++ {
        frozen.Advance(2 * time.Second)
        if _, found, err := backend.Get(runtimeInstance, "hot"); nil != err || false == found {
            return false
        }
        set(fmt.Sprintf("cold-%d", index))
    }

    return true
}

func TestInMemoryBackend_AStepBackOfTheClockKeepsTheMostReadKey(t *testing.T) {
    for _, step := range []time.Duration{0, -time.Hour} {
        if false == hotKeySurvives(t, step) {
            t.Fatalf("expected the most read key kept after a step of %s", step)
        }
    }
}
