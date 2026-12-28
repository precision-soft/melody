package cli

import (
    "bytes"
    "context"
    "errors"
    "io"
    "strings"
    "testing"

    clicontract "github.com/precision-soft/melody/v3/cli/contract"
    "github.com/precision-soft/melody/v3/cli/output"
    "github.com/precision-soft/melody/v3/container"
    containercontract "github.com/precision-soft/melody/v3/container/contract"
    "github.com/precision-soft/melody/v3/internal/testhelper"
    runtimecontract "github.com/precision-soft/melody/v3/runtime/contract"
)

func TestDispatchCommand_ParsesTheArgumentsAgainstTheCommandsOwnFlags(t *testing.T) {
    observedFormat := ""
    observedArguments := []string{}

    command := &testCommand{
        nameValue:        "probe",
        descriptionValue: "probe",
        flagsValue:       []clicontract.Flag{&clicontract.StringFlag{Name: "format", Value: "table"}},
        runCallback: func(runtimeInstance runtimecontract.Runtime, commandContext *clicontract.CommandContext) error {
            observedFormat = commandContext.String("format")
            observedArguments = commandContext.Args().Slice()

            return nil
        },
    }

    runErr := DispatchCommand(
        context.Background(),
        command,
        newTestRuntime(t),
        []string{"probe", "--format=json", "alpha"},
        nil,
    )
    if nil != runErr {
        t.Fatalf("expected no error, got %v", runErr)
    }

    if "json" != observedFormat {
        t.Fatalf("expected the parsed flag, got %q", observedFormat)
    }
    if 1 != len(observedArguments) || "alpha" != observedArguments[0] {
        t.Fatalf("expected the positional argument, got %v", observedArguments)
    }
}

func TestDispatchCommand_AnswersTheCommandsOwnError(t *testing.T) {
    expectedErr := errors.New("the command failed")

    command := &testCommand{
        nameValue:        "probe",
        descriptionValue: "probe",
        flagsValue:       nil,
        runCallback: func(runtimeInstance runtimecontract.Runtime, commandContext *clicontract.CommandContext) error {
            return expectedErr
        },
    }

    runErr := DispatchCommand(context.Background(), command, newTestRuntime(t), []string{"probe"}, nil)

    if false == errors.Is(runErr, expectedErr) {
        t.Fatalf("expected the command's own error, got %v", runErr)
    }
}

type typedNilDispatchFailure struct {
    message string
}

func (instance *typedNilDispatchFailure) Error() string {
    return instance.message
}

/* a command declaring a concrete error type hands back a typed nil boxed into a non-nil interface: read as the failure it is not, the caller of the dispatch would report a run that succeeded as failed, and the first render of it would dereference the nil receiver */
func TestDispatchCommand_ReadsATypedNilCommandErrorAsSuccess(t *testing.T) {
    command := &testCommand{
        nameValue:        "probe",
        descriptionValue: "probe",
        flagsValue:       nil,
        runCallback: func(runtimeInstance runtimecontract.Runtime, commandContext *clicontract.CommandContext) error {
            var typedNil *typedNilDispatchFailure

            return typedNil
        },
    }

    runErr := DispatchCommand(context.Background(), command, newTestRuntime(t), []string{"probe"}, nil)

    if nil != runErr {
        t.Fatalf("expected a typed nil to read as success, got %v", runErr)
    }
}

func TestDispatchCommand_WritesTheCommandsOutputToTheGivenWriter(t *testing.T) {
    buffer := &bytes.Buffer{}

    command := &testCommand{
        nameValue:        "probe",
        descriptionValue: "probe",
        flagsValue:       nil,
        runCallback: func(runtimeInstance runtimecontract.Runtime, commandContext *clicontract.CommandContext) error {
            _, _ = commandContext.Writer.Write([]byte("the command wrote this"))

            return nil
        },
    }

    if runErr := DispatchCommand(context.Background(), command, newTestRuntime(t), []string{"probe"}, buffer); nil != runErr {
        t.Fatalf("expected no error, got %v", runErr)
    }

    if false == strings.Contains(buffer.String(), "the command wrote this") {
        t.Fatalf("expected the command output on the given writer, got %q", buffer.String())
    }
}

/* the dispatch adds none of what the registration path adds around a command: no banner on the stream, and no scope close under a caller that still owns it */
func TestDispatchCommand_AddsNoBannerAndClosesNoScope(t *testing.T) {
    buffer := &bytes.Buffer{}

    /* the scope is built here rather than through the shared fixture so the test owns its close: what is asserted is that the dispatch leaves it open */
    serviceContainer := container.NewContainer()
    scope := serviceContainer.NewScope()
    defer scope.Close()

    runtimeInstance := &testRuntime{
        contextValue:   context.Background(),
        scopeValue:     scope,
        containerValue: serviceContainer,
    }

    command := &testCommand{
        nameValue:        "probe",
        descriptionValue: "probe",
        flagsValue:       nil,
        runCallback: func(dispatchedRuntime runtimecontract.Runtime, commandContext *clicontract.CommandContext) error {
            return nil
        },
    }

    if runErr := DispatchCommand(context.Background(), command, runtimeInstance, []string{"probe"}, buffer); nil != runErr {
        t.Fatalf("expected no error, got %v", runErr)
    }

    if 0 != buffer.Len() {
        t.Fatalf("expected nothing but the command's own output on the stream, got %q", buffer.String())
    }

    /* a closed scope refuses every resolution, so a scope that still answers is one the dispatch left alone — which is what a caller driving many commands through one scope depends on */
    container.MustRegisterScoped(
        runtimeInstance.Scope().(containercontract.ScopedRegistrar),
        "probe.service",
        func(resolver containercontract.Resolver) (string, error) {
            return "resolved", nil
        },
    )

    resolved, resolveErr := runtimeInstance.Scope().Get("probe.service")
    if nil != resolveErr || "resolved" != resolved {
        t.Fatalf("expected the caller's scope to be left open and usable, got %v, %v", resolved, resolveErr)
    }
}

func TestDispatchCommand_PanicsOnANilCommand(t *testing.T) {
    testhelper.AssertPanicsWithError(t, func() {
        _ = DispatchCommand(context.Background(), nil, newTestRuntime(t), []string{"probe"}, nil)
    }, "cli command may not be nil")
}

/* read through the interface: a caller handing back a typed nil of its own command type produces a non-nil interface that a plain comparison lets through, and the command.Name() read after the guard dereferences it */
func TestDispatchCommand_PanicsOnATypedNilCommand(t *testing.T) {
    var typedNilCommand *testCommand

    testhelper.AssertPanicsWithError(t, func() {
        _ = DispatchCommand(context.Background(), typedNilCommand, newTestRuntime(t), []string{"probe"}, nil)
    }, "cli command may not be nil")
}

func TestDispatchCommand_PanicsOnANilRuntime(t *testing.T) {
    command := &testCommand{
        nameValue:        "probe",
        descriptionValue: "probe",
        flagsValue:       nil,
        runCallback: func(runtimeInstance runtimecontract.Runtime, commandContext *clicontract.CommandContext) error {
            return nil
        },
    }

    testhelper.AssertPanicsWithError(t, func() {
        _ = DispatchCommand(context.Background(), command, nil, []string{"probe"}, nil)
    }, "runtime instance may not be nil in cli dispatch")
}

/* the engine reads arguments[0] as the invoked name and parses the rest: handed nothing at all it would index an empty slice inside the engine, which is a refusal worth naming here */
func TestDispatchCommand_PanicsOnEmptyArguments(t *testing.T) {
    command := &testCommand{
        nameValue:        "probe",
        descriptionValue: "probe",
        flagsValue:       nil,
        runCallback: func(runtimeInstance runtimecontract.Runtime, commandContext *clicontract.CommandContext) error {
            return nil
        },
    }

    testhelper.AssertPanicsWithError(t, func() {
        _ = DispatchCommand(context.Background(), command, newTestRuntime(t), nil, nil)
    }, "cli dispatch arguments may not be empty")
}

/* a typed-nil writer is a non-nil io.Writer and must discard as nil does. The probe writes through the engine: its message about a refused flag, written before any command runs, is the one effect this guard alone produces. */
func TestDispatchCommand_ATypedNilWriterDiscardsRatherThanPanicking(t *testing.T) {
    var absentBuffer *bytes.Buffer

    command := &testCommand{
        nameValue:        "probe",
        descriptionValue: "probe",
        runCallback: func(runtimeInstance runtimecontract.Runtime, commandContext *clicontract.CommandContext) error {
            t.Fatalf("the probe no longer refuses at the parser: the command ran")

            return nil
        },
    }

    runErr := DispatchCommand(
        context.Background(),
        command,
        newTestRuntime(t),
        []string{"probe", "--no-such-flag"},
        absentBuffer,
    )

    if nil == runErr {
        t.Fatalf("expected the refused flag to be answered as an error")
    }
}

func TestDispatchCommand_RewritesTheRepeatedVerbosityFlag(t *testing.T) {
    observedVerbosity := -1

    command := &testCommand{
        nameValue:        "probe",
        descriptionValue: "probe",
        flagsValue:       output.StandardFlags(),
        runCallback: func(runtimeInstance runtimecontract.Runtime, commandContext *clicontract.CommandContext) error {
            observedVerbosity = commandContext.Int(output.FlagNameVerbosity)

            return nil
        },
    }

    runErr := DispatchCommand(context.Background(), command, newTestRuntime(t), []string{"probe", "-vv"}, nil)
    if nil != runErr {
        t.Fatalf("expected -vv accepted, got %v", runErr)
    }

    if 2 != observedVerbosity {
        t.Fatalf("expected verbosity level 2, got %d", observedVerbosity)
    }
}

func TestDispatchCommand_APositionalHelpReachesTheCommandAndTheHelpFlagPrintsTheUsage(t *testing.T) {
    for _, positional := range []string{"h", "help"} {
        observedArguments := []string(nil)

        command := &testCommand{
            nameValue:        "probe",
            descriptionValue: "probe",
            runCallback: func(runtimeInstance runtimecontract.Runtime, commandContext *clicontract.CommandContext) error {
                observedArguments = commandContext.Args().Slice()

                return nil
            },
        }

        runErr := DispatchCommand(context.Background(), command, newTestRuntime(t), []string{"probe", positional}, nil)
        if nil != runErr {
            t.Fatalf("expected %q dispatched, got %v", positional, runErr)
        }

        if 1 != len(observedArguments) || positional != observedArguments[0] {
            t.Fatalf("expected %q handed to the command, got %v", positional, observedArguments)
        }
    }

    ran := false
    command := &testCommand{
        nameValue:        "probe",
        descriptionValue: "probe description",
        runCallback: func(runtimeInstance runtimecontract.Runtime, commandContext *clicontract.CommandContext) error {
            ran = true

            return nil
        },
    }

    buffer := &bytes.Buffer{}
    _ = DispatchCommand(context.Background(), command, newTestRuntime(t), []string{"probe", "--help"}, buffer)

    if true == ran || false == strings.Contains(buffer.String(), "probe description") {
        t.Fatalf("expected --help to print the usage without running, ran=%v output=%q", ran, buffer.String())
    }
}

/* the dispatch hands the command's own flags to the engine, so it runs the same spelling refusal the registration runs */
func TestDispatchCommand_RefusesARepeatedFlagSpelling(t *testing.T) {
    command := &testCommand{
        nameValue:        "probe",
        descriptionValue: "probe",
        flagsValue:       []clicontract.Flag{&clicontract.StringFlag{Name: "host", Aliases: []string{"h"}}},
        runCallback: func(runtimeInstance runtimecontract.Runtime, commandContext *clicontract.CommandContext) error {
            return nil
        },
    }

    testhelper.AssertPanicsWithError(t, func() {
        _ = DispatchCommand(context.Background(), command, newTestRuntime(t), []string{"probe"}, nil)
    }, "cli flag spelling declared twice")
}

type plainFlag struct{ clicontract.Flag }

func TestDispatchCommandAndRoot_AnArgumentNeverHidesAFlagAfterIt(t *testing.T) {
    for name, testCase := range map[string]struct {
        line    []string
        refused bool
        dryRun  bool
    }{
        "empty":                      {line: []string{"orders", "", "--dry-run"}, refused: true},
        "blank":                      {line: []string{" ", "--dry-run"}, refused: true},
        "empty before an argument":   {line: []string{"--dry-run", "", "orders"}, refused: true},
        "lone dash":                  {line: []string{"-", "--dry-run"}, refused: true},
        "negative number":            {line: []string{"-5", "--dry-run"}, refused: true},
        "negative, then a padded flag": {line: []string{"-5", " --dry-run "}, refused: true},
        "negative number, then text": {line: []string{"-5", "orders"}},
        "empty at the end":           {line: []string{"--dry-run", "orders", ""}, dryRun: true},
        "several empty at the end":   {line: []string{"--dry-run", "orders", "", " ", ""}, dryRun: true},
        "empty value of a flag":      {line: []string{"--name", "", "--dry-run"}, dryRun: true},
        "dash as value of a flag":    {line: []string{"--name", "-", "--dry-run"}, dryRun: true},
        "negative value of a flag":   {line: []string{"--limit", "-5", "--dry-run"}, dryRun: true},
        "after the terminator":       {line: []string{"--dry-run", "--", "", "-5", "--text"}, dryRun: true},
        "flag after an argument":     {line: []string{"orders", "--dry-run"}, dryRun: true},
    } {
        for _, door := range []string{"dispatch", "root"} {
            ran, dryRun := false, false
            command := &testCommand{
                nameValue:        "probe",
                descriptionValue: "probe",
                flagsValue:       []clicontract.Flag{&clicontract.BoolFlag{Name: "dry-run"}, &clicontract.StringFlag{Name: "name"}, plainFlag{&clicontract.IntFlag{Name: "limit"}}},
                runCallback: func(runtimeInstance runtimecontract.Runtime, commandContext *clicontract.CommandContext) error {
                    ran, dryRun = true, commandContext.Bool("dry-run")

                    return nil
                },
            }

            var runErr error
            if "dispatch" == door {
                runErr = DispatchCommand(context.Background(), command, newTestRuntime(t), append([]string{"probe"}, testCase.line...), io.Discard)
            } else {
                root := NewRoot("app", "app")
                root.Register(command, newTestRuntime(t))
                runErr = root.Run(context.Background(), append([]string{"app", "probe"}, testCase.line...))
            }

            if testCase.refused != (nil != runErr) || testCase.refused == ran || testCase.dryRun != dryRun {
                t.Fatalf("%s, %s: ran %v, dry run %v, error %v", name, door, ran, dryRun, runErr)
            }
        }
    }
}
