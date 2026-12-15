package debugcommand

import (
    "strings"
    "testing"
    "time"

    clicontract "github.com/precision-soft/melody/v4/cli/contract"
    "github.com/precision-soft/melody/v4/clock"
    clockcontract "github.com/precision-soft/melody/v4/clock/contract"
    "github.com/precision-soft/melody/v4/container"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
)

func TestDebugCommand_TheEnvelopeStartsAtTheKernelClock(t *testing.T) {
    frozenTime := time.Date(2001, time.February, 3, 4, 5, 6, 0, time.UTC)

    serviceContainer := container.NewContainer(container.ContainerConfig{})
    container.MustRegister[clockcontract.Clock](serviceContainer, clock.ServiceClock, func(resolver containercontract.Resolver) (clockcontract.Clock, error) {
        return clock.NewFrozenClock(frozenTime), nil
    }, container.RegisterOptions{})

    rendered, runErr := runContainerCommand(newTestRuntime(serviceContainer), []string{"--format=json"})
    if nil != runErr {
        t.Fatalf("unexpected run error: %v", runErr)
    }

    if false == strings.Contains(rendered, `"startedAt":"2001-02-03T04:05:06Z"`) {
        t.Fatalf("expected the envelope to start at the kernel clock, got %q", rendered)
    }
}

func TestDebugCommand_EveryCommandsEnvelopeStartsAtTheKernelClock(t *testing.T) {
    frozenTime := time.Date(2001, time.February, 3, 4, 5, 6, 0, time.UTC)

    registerFrozenClock := func(runtimeInstance *testRuntime) *testRuntime {
        container.MustRegister[clockcontract.Clock](runtimeInstance.containerValue, clock.ServiceClock, func(resolver containercontract.Resolver) (clockcontract.Clock, error) {
            return clock.NewFrozenClock(frozenTime), nil
        }, container.RegisterOptions{})

        return runtimeInstance
    }

    for name, testCase := range map[string]struct {
        command         clicontract.Command
        runtimeInstance *testRuntime
    }{
        "version":    {command: &VersionCommand{}, runtimeInstance: registerFrozenClock(newTestRuntime(container.NewContainer(container.ContainerConfig{})))},
        "event":      {command: NewEventCommand(func() []DeferredListener { return nil }), runtimeInstance: registerFrozenClock(newEventTestRuntime(1))},
        "middleware": {command: newTestMiddlewareCommandWithEmptyProviders(), runtimeInstance: registerFrozenClock(newTestRuntime(container.NewContainer(container.ContainerConfig{})))},
        "parameter":  {command: &ParameterCommand{}, runtimeInstance: registerFrozenClock(newParameterTestRuntime(t))},
        "router":     {command: &RouterCommand{}, runtimeInstance: registerFrozenClock(newRouterTestRuntime(1))},
    } {
        rendered, runErr := runDebugCommand(testCase.command, testCase.runtimeInstance, []string{"--format=json"})
        if nil != runErr {
            t.Fatalf("%s: unexpected run error: %v", name, runErr)
        }

        if false == strings.Contains(rendered, `"startedAt":"2001-02-03T04:05:06Z"`) {
            t.Fatalf("%s: expected the envelope to start at the kernel clock, got %q", name, rendered)
        }
    }
}
