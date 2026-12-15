package tokenstoretest

import (
    "os"
    "os/exec"
    "strings"
    "sync/atomic"
    "testing"
    "time"

    "github.com/precision-soft/melody/v4/bound"
    "github.com/precision-soft/melody/v4/clock"
    clockcontract "github.com/precision-soft/melody/v4/clock/contract"
    "github.com/precision-soft/melody/v4/security"
)

const runProbeMarker = "MELODY_TOKENSTORETEST_RUN_PROBE"

type probeLeadClock struct {
    inner *clock.FrozenClock
    lead  atomic.Int64
}

func (instance *probeLeadClock) Now() time.Time {
    return instance.inner.Now().Add(time.Duration(instance.lead.Load()))
}

func (instance *probeLeadClock) NewTicker(interval time.Duration) clockcontract.Ticker {
    return instance.inner.NewTicker(interval)
}

func (instance *probeLeadClock) NewTimer(duration time.Duration) clockcontract.Timer {
    return instance.inner.NewTimer(duration)
}

func probeHarness(t *testing.T, options FactoryOptions) Harness {
    storeClock := &probeLeadClock{inner: clock.NewFrozenClock(time.Unix(1000, 0))}

    return Harness{
        Store:     security.NewInMemoryTokenStore(security.InMemoryTokenStoreConfig{Clock: storeClock, SweepInterval: bound.UnlimitedDuration()}),
        ClockLead: func(lead time.Duration) { storeClock.lead.Store(int64(lead)) },
        Elapse:    storeClock.inner.Advance,
    }
}

/* a probe child runs the table on its own t, so the parent judges a refusal the kit raises through t.Fatalf without failing itself */
func TestRun_Probe(t *testing.T) {
    switch os.Getenv(runProbeMarker) {
    case "nil-factory":
        Run(t, nil, Config{})
    case "bare-harness":
        Run(t, func(t *testing.T, options FactoryOptions) Harness { return Harness{} }, Config{})
    case "optional-rows-off":
        Run(t, probeHarness, Config{MaxDeviceGenerationsUnsupported: true})
    default:
        t.Skip("run only as a probe child")
    }
}

func runProbe(mode string) (string, error) {
    command := exec.Command(os.Args[0], "-test.run=^TestRun_Probe$", "-test.v")
    command.Env = append(os.Environ(), runProbeMarker+"="+mode)

    output, runErr := command.CombinedOutput()

    return string(output), runErr
}

func TestRun_RefusesANilFactory(t *testing.T) {
    output, runErr := runProbe("nil-factory")
    if nil == runErr || false == strings.Contains(output, "tokenstoretest.Run: the factory is nil") {
        t.Fatalf("expected the table refused for a nil factory, got %v: %s", runErr, output)
    }
}

func TestRun_RefusesAHarnessWithoutAStoreOrAClockLead(t *testing.T) {
    output, runErr := runProbe("bare-harness")
    if nil == runErr || false == strings.Contains(output, "the factory answered a harness without a store or a clock lead") {
        t.Fatalf("expected the table refused for a bare harness, got %v: %s", runErr, output)
    }
}

func TestRun_LeavesOutTheRowsAStoreDeclaresNoDoorFor(t *testing.T) {
    output, runErr := runProbe("optional-rows-off")
    if nil != runErr {
        t.Fatalf("expected the table to pass on the in-memory store, got %v: %s", runErr, output)
    }

    for _, row := range []string{"a_device_past_the_device_bound", "a_generation_the_store_lost"} {
        if false == strings.Contains(output, "--- SKIP: TestRun_Probe/"+row) {
            t.Fatalf("expected the row %q left out, got: %s", row, output)
        }
    }
}
