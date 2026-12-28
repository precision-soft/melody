package cli

import (
    "bytes"
    "context"
    "errors"
    "io"
    "strings"
    "testing"
    "time"

    clicontract "github.com/precision-soft/melody/v4/cli/contract"
    "github.com/precision-soft/melody/v4/cli/output"
    "github.com/precision-soft/melody/v4/container"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/internal/testhelper"
)

func TestDispatchCommand_ParsesTheArgumentsAgainstTheCommandsOwnFlags(t *testing.T) {
    observedFormat := ""
    observedArguments := []string{}

    command := &testCommand{
        nameValue:        "probe",
        descriptionValue: "probe",
        flagsValue:       []clicontract.Flag{&clicontract.StringFlag{Name: "format", Value: "table"}},
        runCallback: func(runtimeInstance containercontract.Runtime, commandContext *clicontract.CommandContext) error {
            observedFormat = commandContext.String("format")
            observedArguments = commandContext.Args().Slice()

            return nil
        },
    }

    runErr := DispatchCommand(
        newTestRuntime(t),
        command,
        []string{"probe", "--format=json", "alpha"},
        DispatchOptions{},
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

func TestDispatchCommand_ReadsADurationFlag(t *testing.T) {
    observed := []time.Duration{}

    command := &testCommand{
        nameValue:        "probe",
        descriptionValue: "probe",
        flagsValue:       []clicontract.Flag{&clicontract.DurationFlag{Name: "wait", Value: 2 * time.Second}},
        runCallback: func(runtimeInstance containercontract.Runtime, commandContext *clicontract.CommandContext) error {
            observed = append(observed, commandContext.Duration("wait"))

            return nil
        },
    }

    for _, arguments := range [][]string{{"probe", "--wait", "1m30s"}, {"probe"}} {
        runErr := DispatchCommand(newTestRuntime(t), command, arguments, DispatchOptions{})
        if nil != runErr {
            t.Fatalf("expected %v to dispatch, got %v", arguments, runErr)
        }
    }
    if 2 != len(observed) || 90*time.Second != observed[0] || 2*time.Second != observed[1] {
        t.Fatalf("expected the parsed duration then the default, got %v", observed)
    }

    runErr := DispatchCommand(newTestRuntime(t), command, []string{"probe", "--wait", "soon"}, DispatchOptions{})
    if nil == runErr || false == strings.Contains(runErr.Error(), "for flag -wait") {
        t.Fatalf("expected the parse to refuse the value naming the flag, got %v", runErr)
    }
    if 2 != len(observed) {
        t.Fatalf("expected the command not to run on a refused value, got %v", observed)
    }
}

func TestDispatchCommand_AnswersTheCommandsOwnError(t *testing.T) {
    expectedErr := errors.New("the command failed")

    command := &testCommand{
        nameValue:        "probe",
        descriptionValue: "probe",
        flagsValue:       nil,
        runCallback: func(runtimeInstance containercontract.Runtime, commandContext *clicontract.CommandContext) error {
            return expectedErr
        },
    }

    runErr := DispatchCommand(newTestRuntime(t), command, []string{"probe"}, DispatchOptions{})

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

func TestDispatchCommand_ReadsATypedNilCommandErrorAsSuccess(t *testing.T) {
    command := &testCommand{
        nameValue:        "probe",
        descriptionValue: "probe",
        flagsValue:       nil,
        runCallback: func(runtimeInstance containercontract.Runtime, commandContext *clicontract.CommandContext) error {
            var typedNil *typedNilDispatchFailure

            return typedNil
        },
    }

    runErr := DispatchCommand(newTestRuntime(t), command, []string{"probe"}, DispatchOptions{})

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
        runCallback: func(runtimeInstance containercontract.Runtime, commandContext *clicontract.CommandContext) error {
            _, _ = commandContext.Writer.Write([]byte("the command wrote this"))

            return nil
        },
    }

    if runErr := DispatchCommand(newTestRuntime(t), command, []string{"probe"}, DispatchOptions{Writer: buffer}); nil != runErr {
        t.Fatalf("expected no error, got %v", runErr)
    }

    if false == strings.Contains(buffer.String(), "the command wrote this") {
        t.Fatalf("expected the command output on the given writer, got %q", buffer.String())
    }
}

func TestDispatchCommand_AddsNoBannerAndClosesNoScope(t *testing.T) {
    buffer := &bytes.Buffer{}

    serviceContainer := container.NewContainer(container.ContainerConfig{})
    scope := serviceContainer.NewScope()
    defer scope.CloseWithContext(context.Background())

    runtimeInstance := &testRuntime{
        contextValue:   context.Background(),
        scopeValue:     scope,
        containerValue: serviceContainer,
    }

    command := &testCommand{
        nameValue:        "probe",
        descriptionValue: "probe",
        flagsValue:       nil,
        runCallback: func(dispatchedRuntime containercontract.Runtime, commandContext *clicontract.CommandContext) error {
            return nil
        },
    }

    if runErr := DispatchCommand(runtimeInstance, command, []string{"probe"}, DispatchOptions{Writer: buffer}); nil != runErr {
        t.Fatalf("expected no error, got %v", runErr)
    }

    if 0 != buffer.Len() {
        t.Fatalf("expected nothing but the command's own output on the stream, got %q", buffer.String())
    }

    container.MustRegisterScoped(
        runtimeInstance.Scope(),
        "probe.service",
        func(resolver containercontract.Resolver) (string, error) {
            return "resolved", nil
        },
        container.RegisterOptions{},
    )

    resolved, resolveErr := runtimeInstance.Scope().Get(runtimeInstance.Context(), "probe.service")
    if nil != resolveErr || "resolved" != resolved {
        t.Fatalf("expected the caller's scope to be left open and usable, got %v, %v", resolved, resolveErr)
    }
}

func TestDispatchCommand_PanicsOnANilCommand(t *testing.T) {
    testhelper.AssertPanicsWithError(t, func() {
        _ = DispatchCommand(newTestRuntime(t), nil, []string{"probe"}, DispatchOptions{})
    }, "cli command may not be nil")
}

func TestDispatchCommand_PanicsOnATypedNilCommand(t *testing.T) {
    var typedNilCommand *testCommand

    testhelper.AssertPanicsWithError(t, func() {
        _ = DispatchCommand(newTestRuntime(t), typedNilCommand, []string{"probe"}, DispatchOptions{})
    }, "cli command may not be nil")
}

func TestDispatchCommand_PanicsOnANilRuntime(t *testing.T) {
    command := &testCommand{
        nameValue:        "probe",
        descriptionValue: "probe",
        flagsValue:       nil,
        runCallback: func(runtimeInstance containercontract.Runtime, commandContext *clicontract.CommandContext) error {
            return nil
        },
    }

    testhelper.AssertPanicsWithError(t, func() {
        _ = DispatchCommand(nil, command, []string{"probe"}, DispatchOptions{})
    }, "runtime instance may not be nil in cli dispatch")
}

func TestDispatchCommand_PanicsOnEmptyArguments(t *testing.T) {
    command := &testCommand{
        nameValue:        "probe",
        descriptionValue: "probe",
        flagsValue:       nil,
        runCallback: func(runtimeInstance containercontract.Runtime, commandContext *clicontract.CommandContext) error {
            return nil
        },
    }

    testhelper.AssertPanicsWithError(t, func() {
        _ = DispatchCommand(newTestRuntime(t), command, nil, DispatchOptions{})
    }, "cli dispatch arguments may not be empty")
}

func TestDispatchCommand_ATypedNilWriterDiscardsRatherThanPanicking(t *testing.T) {
    var absentBuffer *bytes.Buffer

    command := &testCommand{
        nameValue:        "probe",
        descriptionValue: "probe",
        runCallback: func(runtimeInstance containercontract.Runtime, commandContext *clicontract.CommandContext) error {
            t.Fatalf("the probe no longer refuses at the parser: the command ran")

            return nil
        },
    }

    runErr := DispatchCommand(
        newTestRuntime(t),
        command,
        []string{"probe", "--no-such-flag"},
        DispatchOptions{Writer: absentBuffer},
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
        runCallback: func(runtimeInstance containercontract.Runtime, commandContext *clicontract.CommandContext) error {
            observedVerbosity = commandContext.Int(output.VerbosityFlagName)

            return nil
        },
    }

    runErr := DispatchCommand(newTestRuntime(t), command, []string{"probe", "-vv"}, DispatchOptions{})
    if nil != runErr {
        t.Fatalf("expected -vv accepted, got %v", runErr)
    }

    if 2 != observedVerbosity {
        t.Fatalf("expected verbosity level 2, got %d", observedVerbosity)
    }
}

func TestDispatchCommand_AValueTakingFlagKeepsAVerbosityShapedValue(t *testing.T) {
    observedPattern := ""
    observedVerbosity := -1

    command := &testCommand{
        nameValue:        "probe",
        descriptionValue: "probe",
        flagsValue:       append(output.StandardFlags(), &clicontract.StringFlag{Name: "pattern"}),
        runCallback: func(runtimeInstance containercontract.Runtime, commandContext *clicontract.CommandContext) error {
            observedPattern = commandContext.String("pattern")
            observedVerbosity = commandContext.Int(output.VerbosityFlagName)

            return nil
        },
    }

    runErr := DispatchCommand(newTestRuntime(t), command, []string{"probe", "--pattern", "-vv", "-v"}, DispatchOptions{})
    if nil != runErr {
        t.Fatalf("expected the line accepted, got %v", runErr)
    }

    if "-vv" != observedPattern || 1 != observedVerbosity {
        t.Fatalf("expected the pattern -vv and verbosity 1, got %q and %d", observedPattern, observedVerbosity)
    }
}

func TestDispatchCommand_APositionalHelpReachesTheCommandAndTheHelpFlagPrintsTheUsage(t *testing.T) {
    for _, positional := range []string{"h", "help"} {
        observedArguments := []string(nil)

        command := &testCommand{
            nameValue:        "probe",
            descriptionValue: "probe",
            runCallback: func(runtimeInstance containercontract.Runtime, commandContext *clicontract.CommandContext) error {
                observedArguments = commandContext.Args().Slice()

                return nil
            },
        }

        runErr := DispatchCommand(newTestRuntime(t), command, []string{"probe", positional}, DispatchOptions{})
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
        runCallback: func(runtimeInstance containercontract.Runtime, commandContext *clicontract.CommandContext) error {
            ran = true

            return nil
        },
    }

    buffer := &bytes.Buffer{}
    _ = DispatchCommand(newTestRuntime(t), command, []string{"probe", "--help"}, DispatchOptions{Writer: buffer})

    if true == ran || false == strings.Contains(buffer.String(), "probe description") {
        t.Fatalf("expected --help to print the usage without running, ran=%v output=%q", ran, buffer.String())
    }
}

func TestDispatchCommand_RefusesARepeatedFlagSpelling(t *testing.T) {
    command := &testCommand{
        nameValue:        "probe",
        descriptionValue: "probe",
        flagsValue:       []clicontract.Flag{&clicontract.StringFlag{Name: "host", Aliases: []string{"h"}}},
        runCallback: func(runtimeInstance containercontract.Runtime, commandContext *clicontract.CommandContext) error {
            return nil
        },
    }

    testhelper.AssertPanicsWithError(t, func() {
        _ = DispatchCommand(newTestRuntime(t), command, []string{"probe"}, DispatchOptions{})
    }, "cli flag spelling declared twice")
}

func TestDispatchCommand_CarriesTheApplicationVersion(t *testing.T) {
    for _, version := range []string{"3.1.4", ""} {
        observed := "unset"

        command := &testCommand{
            nameValue:        "probe",
            descriptionValue: "probe",
            runCallback: func(runtimeInstance containercontract.Runtime, commandContext *clicontract.CommandContext) error {
                observed = output.ParseOptionsFromCommand(commandContext).ApplicationVersion

                return nil
            },
        }

        if runErr := DispatchCommand(newTestRuntime(t), command, []string{"probe"}, DispatchOptions{ApplicationVersion: version}); nil != runErr {
            t.Fatalf("expected no error, got %v", runErr)
        }

        if version != observed {
            t.Fatalf("expected the dispatched command to read %q, got %q", version, observed)
        }
    }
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
                runCallback: func(runtimeInstance containercontract.Runtime, commandContext *clicontract.CommandContext) error {
                    ran, dryRun = true, commandContext.Bool("dry-run")

                    return nil
                },
            }

            var runErr error
            if "dispatch" == door {
                runErr = DispatchCommand(newTestRuntime(t), command, append([]string{"probe"}, testCase.line...), DispatchOptions{})
            } else {
                root := NewRoot("app", "app", RootConfig{Writer: io.Discard, ErrorWriter: io.Discard})
                root.Register(command, newTestRuntime(t))
                runErr = root.Run(context.Background(), append([]string{"app", "probe"}, testCase.line...))
            }

            if testCase.refused != (nil != runErr) || testCase.refused == ran || testCase.dryRun != dryRun {
                t.Fatalf("%s, %s: ran %v, dry run %v, error %v", name, door, ran, dryRun, runErr)
            }
        }
    }
}
