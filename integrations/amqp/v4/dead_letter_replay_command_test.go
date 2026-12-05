package amqp

import (
    "bytes"
    "context"
    "reflect"
    "testing"

    "github.com/precision-soft/melody/v4/bound"
    melodycli "github.com/precision-soft/melody/v4/cli"
    "github.com/precision-soft/melody/v4/container"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/container/runtime"
    "github.com/precision-soft/melody/v4/exception"
    melodymessagebus "github.com/precision-soft/melody/v4/messagebus"
    messagebuscontract "github.com/precision-soft/melody/v4/messagebus/contract"
)

type recordingReplayer struct {
    options []ReplayDeadLettersOptions
    result  ReplayDeadLettersResult
}

func (instance *recordingReplayer) ReplayDeadLetters(_ containercontract.Runtime, options ReplayDeadLettersOptions) (ReplayDeadLettersResult, error) {
    instance.options = append(instance.options, options)

    return instance.result, nil
}

func runDeadLetterReplayCommand(t *testing.T, replayer *recordingReplayer, arguments []string) (string, error) {
    t.Helper()

    runtimeInstance := runtime.NewRun(context.Background(), container.NewContainer(container.ContainerConfig{}).NewScope())
    runtimeInstance.Scope().MustOverrideProtectedInstance("service.amqp.transport.orders", replayer, containercontract.OverrideOptions{})

    command := NewDeadLetterReplayCommand(DeadLetterReplayCommandConfig{})
    output := &bytes.Buffer{}
    dispatchErr := melodycli.DispatchCommand(context.Background(), command, runtimeInstance, append([]string{command.Name()}, arguments...), output, melodycli.DispatchOptions{})

    return output.String(), dispatchErr
}

func TestDeadLetterReplayCommand_ReportsTheThreeCounts(t *testing.T) {
    replayer := &recordingReplayer{result: ReplayDeadLettersResult{Replayed: 4, Skipped: 2, Remaining: 1}}

    output, runErr := runDeadLetterReplayCommand(t, replayer, []string{"--limit", "unlimited", "--hold-limit", "5", "--message-type", "order.placed", "--message-type", "order.cancelled", "--dry-run", "service.amqp.transport.orders"})
    if nil != runErr || "replayed 4, skipped 2, remaining 1 dead letters of service.amqp.transport.orders\n" != output {
        t.Fatalf("expected the three counts, got %q %v", output, runErr)
    }

    expected := ReplayDeadLettersOptions{Limit: bound.UnlimitedCount(), HoldLimit: bound.Of(5), MessageTypes: []string{"order.placed", "order.cancelled"}, DryRun: true}
    if 1 != len(replayer.options) || false == reflect.DeepEqual(expected, replayer.options[0]) {
        t.Fatalf("expected the flags handed to the door, got %+v", replayer.options)
    }
}

func TestDeadLetterReplayCommand_LeavesTheLimitAbsentWhenNotGiven(t *testing.T) {
    replayer := &recordingReplayer{}

    if _, runErr := runDeadLetterReplayCommand(t, replayer, []string{"service.amqp.transport.orders"}); nil != runErr || 1 != len(replayer.options) || false == replayer.options[0].Limit.IsAbsent() || false == replayer.options[0].HoldLimit.IsAbsent() || 0 != len(replayer.options[0].MessageTypes) || true == replayer.options[0].DryRun {
        t.Fatalf("expected the door's defaults, got %+v %v", replayer.options, runErr)
    }
}

func TestDeadLetterReplayCommand_RefusesAMissingTransportAndAMalformedLimit(t *testing.T) {
    for _, arguments := range [][]string{{}, {"service.amqp.transport.orders", "another"}, {"--limit", "0", "service.amqp.transport.orders"}, {"--limit", "many", "service.amqp.transport.orders"}, {"--hold-limit", "0", "service.amqp.transport.orders"}, {"--hold-limit", "many", "service.amqp.transport.orders"}} {
        replayer := &recordingReplayer{}

        if _, runErr := runDeadLetterReplayCommand(t, replayer, arguments); nil == runErr || 0 != len(replayer.options) {
            t.Fatalf("%v: expected a refusal before the door, got %v", arguments, runErr)
        }
    }
}

func TestDeadLetterReplayCommand_AnUnknownTransportIsTheRunsError(t *testing.T) {
    if _, runErr := runDeadLetterReplayCommand(t, &recordingReplayer{}, []string{"service.amqp.transport.missing"}); nil == runErr || "service.amqp.transport.missing" != exception.LogContext(runErr, exception.LogContextOptions{})["transport"] {
        t.Fatalf("expected the unknown transport refused naming it, got %v", runErr)
    }
}

type replayingBusTransport struct {
    messagebuscontract.Transport
    *recordingReplayer
}

func TestDeadLetterReplayCommand_ResolvesATransportOfTheMessageBusByItsName(t *testing.T) {
    replayer := &recordingReplayer{result: ReplayDeadLettersResult{Replayed: 1}}

    serviceContainer := container.NewContainer(container.ContainerConfig{})
    melodymessagebus.RegisterTransports(&containerRegistrar{serviceContainer: serviceContainer}, map[string]messagebuscontract.Transport{
        "async": &replayingBusTransport{recordingReplayer: replayer},
        "plain": &replayingBusTransport{},
    })

    runtimeInstance := runtime.NewRun(context.Background(), serviceContainer.NewScope())
    command := NewDeadLetterReplayCommand(DeadLetterReplayCommandConfig{})

    output := &bytes.Buffer{}
    if runErr := melodycli.DispatchCommand(context.Background(), command, runtimeInstance, []string{command.Name(), "async"}, output, melodycli.DispatchOptions{}); nil != runErr || 1 != len(replayer.options) || "replayed 1, skipped 0, remaining 0 dead letters of async\n" != output.String() {
        t.Fatalf("expected the message bus transport async replayed, got %q %v", output.String(), runErr)
    }

    if runErr := melodycli.DispatchCommand(context.Background(), command, runtimeInstance, []string{command.Name(), "missing"}, &bytes.Buffer{}, melodycli.DispatchOptions{}); nil == runErr || "missing" != exception.LogContext(runErr, exception.LogContextOptions{})["transport"] {
        t.Fatalf("expected a name of no transport refused, got %v", runErr)
    }
}

func TestDeadLetterReplayCommand_ANameOfBothAServiceAndAMessageBusTransportIsRefusedNamingBoth(t *testing.T) {
    for name, service := range map[string]any{"a replayer": &recordingReplayer{}, "another type": "not a transport"} {
        busReplayer := &recordingReplayer{}

        serviceContainer := container.NewContainer(container.ContainerConfig{})
        melodymessagebus.RegisterTransports(&containerRegistrar{serviceContainer: serviceContainer}, map[string]messagebuscontract.Transport{
            "orders": &replayingBusTransport{recordingReplayer: busReplayer},
        })

        runtimeInstance := runtime.NewRun(context.Background(), serviceContainer.NewScope())
        runtimeInstance.Scope().MustOverrideProtectedInstance("orders", service, containercontract.OverrideOptions{})

        command := NewDeadLetterReplayCommand(DeadLetterReplayCommandConfig{})
        runErr := melodycli.DispatchCommand(context.Background(), command, runtimeInstance, []string{command.Name(), "orders"}, &bytes.Buffer{}, melodycli.DispatchOptions{})

        logContext := exception.LogContext(runErr, exception.LogContextOptions{})
        if nil == runErr || "orders" != logContext["service"] || "orders" != logContext["messageBusTransport"] || 0 != len(busReplayer.options) {
            t.Fatalf("%s: expected the name refused naming the service and the message bus transport, got %v %v", name, runErr, logContext)
        }

        if replayer, isReplayer := service.(*recordingReplayer); true == isReplayer && 0 != len(replayer.options) {
            t.Fatalf("%s: expected the service not replayed", name)
        }
    }
}

type interruptingReplayer struct {
    cancel context.CancelFunc
}

func (instance *interruptingReplayer) ReplayDeadLetters(runtimeInstance containercontract.Runtime, _ ReplayDeadLettersOptions) (ReplayDeadLettersResult, error) {
    instance.cancel()

    return ReplayDeadLettersResult{Replayed: 2, Remaining: 3}, runtimeInstance.Context().Err()
}

func TestDeadLetterReplayCommand_AnInterruptedRunIsReportedAsSuchAndFails(t *testing.T) {
    runContext, cancel := context.WithCancel(context.Background())
    defer cancel()

    runtimeInstance := runtime.NewRun(runContext, container.NewContainer(container.ContainerConfig{}).NewScope())
    runtimeInstance.Scope().MustOverrideProtectedInstance("service.amqp.transport.orders", &interruptingReplayer{cancel: cancel}, containercontract.OverrideOptions{})

    command := NewDeadLetterReplayCommand(DeadLetterReplayCommandConfig{})
    output := &bytes.Buffer{}
    runErr := melodycli.DispatchCommand(context.Background(), command, runtimeInstance, []string{command.Name(), "service.amqp.transport.orders"}, output, melodycli.DispatchOptions{})

    if nil == runErr || false == exception.ChainIs(runErr, context.Canceled) || "interrupted: replayed 2, skipped 0, remaining 3 dead letters of service.amqp.transport.orders\n" != output.String() {
        t.Fatalf("expected the interrupted run reported and failed, got %q %v", output.String(), runErr)
    }
}
