package outbox

import (
    "context"
    "strings"
    "testing"
    "time"

    "github.com/precision-soft/melody/v4/bound"
    "github.com/precision-soft/melody/v4/clock"
    clockcontract "github.com/precision-soft/melody/v4/clock/contract"
    "github.com/precision-soft/melody/v4/container"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/container/runtime"
    "github.com/precision-soft/melody/v4/exception"
)

func pruneTestRuntime(ctx context.Context, now time.Time) containercontract.Runtime {
    serviceContainer := container.NewContainer(container.ContainerConfig{})
    container.MustRegister[clockcontract.Clock](
        serviceContainer,
        clock.ServiceClock,
        func(resolver containercontract.Resolver) (clockcontract.Clock, error) {
            return clock.NewFrozenClock(now), nil
        },
        container.RegisterOptions{},
    )

    return runtime.NewRun(ctx, serviceContainer.NewScope())
}

func TestPruneSentCommand_RefusesARunWithoutOlderThan(t *testing.T) {
    repository := &maintenanceRepositoryDouble{}

    _, runErr := runMaintenanceCommand(t, pruneTestRuntime(context.Background(), time.Now()), repository, NewPruneSentCommand(PruneSentCommandConfig{}), []string{"--limit", "10"})
    if nil == runErr || false == strings.Contains(runErr.Error(), "has no cut-off") || 0 != len(repository.pruneCalls) {
        t.Fatalf("expected a run without a cut-off refused, got %v", runErr)
    }
}

func TestPruneSentCommand_RefusesAnOlderThanBelowOneMinute(t *testing.T) {
    repository := &maintenanceRepositoryDouble{}

    _, runErr := runMaintenanceCommand(t, pruneTestRuntime(context.Background(), time.Now()), repository, NewPruneSentCommand(PruneSentCommandConfig{}), []string{"--older-than", "59s"})
    if nil == runErr || 0 != len(repository.pruneCalls) {
        t.Fatalf("expected a cut-off below 1m refused, got %v", runErr)
    }
}

func TestPruneSentCommand_HandsTheStoreOnePassOfBatchesOfTheLimitAndReportsItsTotal(t *testing.T) {
    repository := &maintenanceRepositoryDouble{pruned: 24}

    output, runErr := runMaintenanceCommand(t, pruneTestRuntime(context.Background(), time.Now()), repository, NewPruneSentCommand(PruneSentCommandConfig{}), []string{"--older-than", "24h", "--limit", "10"})
    if nil != runErr || "pruned 24 sent outbox rows\n" != output || 1 != len(repository.pruneCalls) || 10 != repository.pruneCalls[0].Limit {
        t.Fatalf("expected one pass of batches of 10 and its total, got %q %v %+v", output, runErr, repository.pruneCalls)
    }
}

func TestPruneSentCommand_RefusesABatchSizeBelowOneOrAboveTheMaximum(t *testing.T) {
    for _, limit := range []string{"0", "-1", "100001"} {
        repository := &maintenanceRepositoryDouble{}

        _, runErr := runMaintenanceCommand(t, pruneTestRuntime(context.Background(), time.Now()), repository, NewPruneSentCommand(PruneSentCommandConfig{}), []string{"--older-than", "24h", "--limit", limit})
        if nil == runErr || 0 != len(repository.pruneCalls) {
            t.Fatalf("%s: expected a refusal at the parse, got %v", limit, runErr)
        }
    }
}

func TestPruneSentCommand_ReadsTheCutOffFromTheRuntimesClock(t *testing.T) {
    now := time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)
    repository := &maintenanceRepositoryDouble{}

    _, runErr := runMaintenanceCommand(t, pruneTestRuntime(context.Background(), now), repository, NewPruneSentCommand(PruneSentCommandConfig{}), []string{"--older-than", "48h"})
    if nil != runErr || 1 != len(repository.pruneCalls) || false == now.Add(-48*time.Hour).Equal(repository.pruneCalls[0].SentBefore) || DefaultMaintenanceBatchSize != repository.pruneCalls[0].Limit {
        t.Fatalf("expected the cut-off read from the frozen clock and the default batch, got %v %+v", runErr, repository.pruneCalls)
    }
}

func TestPruneSentCommand_AnInterruptedPassIsReportedAsSuchAndFails(t *testing.T) {
    runContext, cancel := context.WithCancel(context.Background())
    defer cancel()

    repository := &maintenanceRepositoryDouble{pruned: 20, during: cancel}

    command := NewPruneSentCommand(PruneSentCommandConfig{})
    capturing := &capturingCommand{Command: command, runtimeInstance: pruneTestRuntime(runContext, time.Now())}

    output, dispatchErr := runMaintenanceCommand(t, capturing.runtimeInstance, repository, capturing, []string{"--older-than", "1h", "--limit", "10"})
    if nil != dispatchErr || false == exception.ChainIs(capturing.capturedErr, context.Canceled) || "interrupted: pruned 20 sent outbox rows\n" != output {
        t.Fatalf("expected the interrupted pass reported with its 20 and failed, got %q %v %v", output, dispatchErr, capturing.capturedErr)
    }
}

func TestPruneSentCommand_ResolvesTheStoreNamedByTheStoreFlag(t *testing.T) {
    repository := &maintenanceRepositoryDouble{pruned: 6}
    runtimeInstance := pruneTestRuntime(context.Background(), time.Now())
    runtimeInstance.Scope().MustOverrideProtectedInstance("service.outbox.store.billing", repository, containercontract.OverrideOptions{})

    output, runErr := runMaintenanceCommand(t, runtimeInstance, nil, NewPruneSentCommand(PruneSentCommandConfig{}), []string{"--older-than", "1h", "--" + MaintenanceStoreFlagName, "service.outbox.store.billing"})
    if nil != runErr || "pruned 6 sent outbox rows\n" != output || 1 != len(repository.pruneCalls) {
        t.Fatalf("expected the billing store's sent rows pruned, got %q %v", output, runErr)
    }
}

func TestPruneSentCommand_TheMinimumAgeHasADoor(t *testing.T) {
    for _, door := range []struct {
        minimumAge bound.Duration
        olderThan  string
        admitted   bool
    }{
        {bound.Of(time.Hour), "59m", false},
        {bound.Of(time.Hour), "1h", true},
        {bound.Of(time.Duration(0)), "0s", true},
        {bound.Of(time.Duration(0)), "-1s", false},
    } {
        repository := &maintenanceRepositoryDouble{}

        _, runErr := runMaintenanceCommand(t, pruneTestRuntime(context.Background(), time.Now()), repository, NewPruneSentCommand(PruneSentCommandConfig{MinimumAge: door.minimumAge}), []string{"--older-than=" + door.olderThan})
        if door.admitted != (nil == runErr && 1 == len(repository.pruneCalls)) {
            t.Fatalf("%s under %s: expected admitted %v, got %v", door.olderThan, door.minimumAge, door.admitted, runErr)
        }
    }

    for _, refused := range []bound.Duration{bound.Of(-time.Second), bound.UnlimitedDuration()} {
        func() {
            defer func() {
                if nil == recover() {
                    t.Fatalf("expected the minimum age %s refused at construction", refused)
                }
            }()

            NewPruneSentCommand(PruneSentCommandConfig{MinimumAge: refused})
        }()
    }
}

func TestPruneSentCommand_AnswersAFailureOfThePassAfterReportingItsCount(t *testing.T) {
    repository := &failingMaintenanceRepository{maintenanceRepositoryDouble: maintenanceRepositoryDouble{pruned: 3}}

    output, runErr := runMaintenanceCommand(t, pruneTestRuntime(context.Background(), time.Now()), repository, NewPruneSentCommand(PruneSentCommandConfig{}), []string{"--older-than", "1h"})
    if nil == runErr || "pruned 3 sent outbox rows\n" != output {
        t.Fatalf("expected the count reported and the failure answered, got %q %v", output, runErr)
    }
}
