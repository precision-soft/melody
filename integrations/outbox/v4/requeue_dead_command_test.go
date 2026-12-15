package outbox

import (
    "context"
    "reflect"
    "strings"
    "testing"
    "time"

    "github.com/precision-soft/melody/v4/bound"

    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/exception"
)

func TestRequeueDeadCommand_RefusesARunThatNamesNeitherIdsNorAll(t *testing.T) {
    repository := &maintenanceRepositoryDouble{}

    _, runErr := runMaintenanceCommand(t, relayTestRuntime(), repository, NewRequeueDeadCommand(RequeueDeadCommandConfig{}), nil)
    if nil == runErr || false == strings.Contains(runErr.Error(), "names neither ids nor every dead row") || 0 != len(repository.requeueCalls) {
        t.Fatalf("expected the run refused before the store, got %v and %d calls", runErr, len(repository.requeueCalls))
    }
}

func TestRequeueDeadCommand_RefusesIdsTogetherWithAll(t *testing.T) {
    repository := &maintenanceRepositoryDouble{}

    _, runErr := runMaintenanceCommand(t, relayTestRuntime(), repository, NewRequeueDeadCommand(RequeueDeadCommandConfig{}), []string{"--id", "3", "--all"})
    if nil == runErr || false == strings.Contains(runErr.Error(), "ids together with every dead row") || 0 != len(repository.requeueCalls) {
        t.Fatalf("expected ids beside --all refused, got %v and %d calls", runErr, len(repository.requeueCalls))
    }
}

func TestRequeueDeadCommand_RequeuesTheNamedRowsAndReportsTheCount(t *testing.T) {
    repository := &maintenanceRepositoryDouble{requeued: 3}

    output, runErr := runMaintenanceCommand(t, relayTestRuntime(), repository, NewRequeueDeadCommand(RequeueDeadCommandConfig{}), []string{"--id", "3", "--id", "5,8", "--limit", "10"})
    if nil != runErr || "requeued 3 dead outbox rows\n" != output {
        t.Fatalf("expected the count reported, got %q %v", output, runErr)
    }

    if 1 != len(repository.requeueCalls) || false == reflect.DeepEqual(RequeueDeadOptions{Ids: []int64{3, 5, 8}, Limit: bound.Of(10)}, repository.requeueCalls[0]) {
        t.Fatalf("expected the named rows handed to the store, got %+v", repository.requeueCalls)
    }
}

func TestRequeueDeadCommand_AllHandsTheStoreNoIds(t *testing.T) {
    repository := &maintenanceRepositoryDouble{requeued: 7}

    output, runErr := runMaintenanceCommand(t, relayTestRuntime(), repository, NewRequeueDeadCommand(RequeueDeadCommandConfig{}), []string{"--all"})
    if nil != runErr || "requeued 7 dead outbox rows\n" != output || 1 != len(repository.requeueCalls) || 0 != len(repository.requeueCalls[0].Ids) || bound.Of(DefaultMaintenanceBatchSize) != repository.requeueCalls[0].Limit {
        t.Fatalf("expected every dead row requeued, got %q %v %+v", output, runErr, repository.requeueCalls)
    }
}

func TestRequeueDeadCommand_RefusesAnIdThatIsNotAPositiveIntegerAndABatchSizeOutOfBounds(t *testing.T) {
    for _, arguments := range [][]string{{"--id", "0"}, {"--id", "x"}, {"--id", "-4"}, {"--all", "--limit", "-1"}, {"--all", "--limit", "0"}, {"--all", "--limit", "100001"}} {
        repository := &maintenanceRepositoryDouble{}

        _, runErr := runMaintenanceCommand(t, relayTestRuntime(), repository, NewRequeueDeadCommand(RequeueDeadCommandConfig{}), arguments)
        if nil == runErr || 0 != len(repository.requeueCalls) {
            t.Fatalf("%v: expected a refusal at the parse, got %v", arguments, runErr)
        }
    }
}

func TestRequeueDeadCommand_AnInterruptedPassIsReportedAsSuchAndFails(t *testing.T) {
    runContext, cancel := context.WithCancel(context.Background())
    defer cancel()

    repository := &maintenanceRepositoryDouble{requeued: 12, during: cancel}

    command := NewRequeueDeadCommand(RequeueDeadCommandConfig{})
    capturing := &capturingCommand{Command: command, runtimeInstance: pruneTestRuntime(runContext, time.Now())}

    output, dispatchErr := runMaintenanceCommand(t, capturing.runtimeInstance, repository, capturing, []string{"--all"})
    if nil != dispatchErr || false == exception.ChainIs(capturing.capturedErr, context.Canceled) || "interrupted: requeued 12 dead outbox rows\n" != output {
        t.Fatalf("expected the interrupted pass reported with its 12 and failed, got %q %v %v", output, dispatchErr, capturing.capturedErr)
    }
}

func TestRequeueDeadCommand_ResolvesTheStoreNamedByTheStoreFlag(t *testing.T) {
    repository := &maintenanceRepositoryDouble{requeued: 4}
    runtimeInstance := relayTestRuntime()
    runtimeInstance.Scope().MustOverrideProtectedInstance("service.outbox.store.billing", repository, containercontract.OverrideOptions{})

    output, runErr := runMaintenanceCommand(t, runtimeInstance, nil, NewRequeueDeadCommand(RequeueDeadCommandConfig{}), []string{"--all", "--" + MaintenanceStoreFlagName, "service.outbox.store.billing"})
    if nil != runErr || "requeued 4 dead outbox rows\n" != output || 1 != len(repository.requeueCalls) {
        t.Fatalf("expected the billing store's dead rows requeued, got %q %v", output, runErr)
    }
}

func TestRequeueDeadCommand_AnswersAFailureOfThePassAfterReportingItsCount(t *testing.T) {
    repository := &failingMaintenanceRepository{maintenanceRepositoryDouble: maintenanceRepositoryDouble{requeued: 2}}

    output, runErr := runMaintenanceCommand(t, relayTestRuntime(), repository, NewRequeueDeadCommand(RequeueDeadCommandConfig{}), []string{"--all"})
    if nil == runErr || "requeued 2 dead outbox rows\n" != output {
        t.Fatalf("expected the count reported and the failure answered, got %q %v", output, runErr)
    }
}
