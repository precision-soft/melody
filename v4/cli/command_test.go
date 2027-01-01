package cli

import (
    "bytes"
    "context"
    "encoding/json"
    "errors"
    "fmt"
    "io"
    "strings"
    "testing"
    "time"

    clicontract "github.com/precision-soft/melody/v4/cli/contract"
    "github.com/precision-soft/melody/v4/cli/output"
    "github.com/precision-soft/melody/v4/container"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/exception"
    "github.com/precision-soft/melody/v4/internal/testhelper"
    urfavecli "github.com/urfave/cli/v3"
)

func TestRegister_PanicsOnNilRootCommand(t *testing.T) {
    runtimeInstance := newTestRuntime(t)

    command := &testCommand{
        nameValue:        "test",
        descriptionValue: "test",
        flagsValue:       nil,
        runCallback: func(runtimeInstance containercontract.Runtime, commandContext *clicontract.CommandContext) error {
            return nil
        },
    }

    testhelper.AssertPanicsWithError(t, func() {
        Register(nil, command, runtimeInstance)
    }, "root cli command may not be nil")
}

func TestRegister_PanicsOnNilCommand(t *testing.T) {
    runtimeInstance := newTestRuntime(t)

    rootCommand := NewRoot("app", "desc", RootConfig{})

    testhelper.AssertPanicsWithError(t, func() {
        rootCommand.Register(nil, runtimeInstance)
    }, "cli command may not be nil")
}

func TestRegister_PanicsOnNilRuntime(t *testing.T) {
    rootCommand := NewRoot("app", "desc", RootConfig{})

    command := &testCommand{
        nameValue:        "test",
        descriptionValue: "test",
        flagsValue:       nil,
        runCallback: func(runtimeInstance containercontract.Runtime, commandContext *clicontract.CommandContext) error {
            return nil
        },
    }

    testhelper.AssertPanicsWithError(t, func() {
        rootCommand.Register(command, nil)
    }, "runtime instance may not be nil in cli register")
}

func TestRegister_PanicsOnEmptyCommandName(t *testing.T) {
    runtimeInstance := newTestRuntime(t)
    rootCommand := NewRoot("app", "desc", RootConfig{})

    command := &testCommand{
        nameValue:        "   ",
        descriptionValue: "test",
        flagsValue:       nil,
        runCallback: func(runtimeInstance containercontract.Runtime, commandContext *clicontract.CommandContext) error {
            return nil
        },
    }

    testhelper.AssertPanicsWithError(t, func() {
        rootCommand.Register(command, runtimeInstance)
    }, "cli command name may not be empty")
}

func TestRegister_AppendsCommandAndBindsFields(t *testing.T) {
    runtimeInstance := newTestRuntime(t)

    rootCommand := NewRoot("app", "desc", RootConfig{})

    command := &testCommand{
        nameValue:        "hello",
        descriptionValue: "hello command",
        flagsValue: []clicontract.Flag{
            &clicontract.StringFlag{Name: "name"},
        },
        runCallback: func(runtimeInstance containercontract.Runtime, commandContext *clicontract.CommandContext) error {
            return nil
        },
    }

    if 0 != len(rootCommand.command.Commands) {
        t.Fatalf("expected empty commands")
    }

    rootCommand.Register(command, runtimeInstance)

    if 1 != len(rootCommand.command.Commands) {
        t.Fatalf("expected 1 command, got %d", len(rootCommand.command.Commands))
    }

    registered := rootCommand.command.Commands[0]

    if "hello" != strings.TrimSpace(registered.Name) {
        t.Fatalf("expected name %q, got %q", "hello", registered.Name)
    }
    if "hello command" != registered.Usage {
        t.Fatalf("expected usage %q, got %q", "hello command", registered.Usage)
    }
    if 1 != len(registered.Flags) {
        t.Fatalf("expected 1 flag, got %d", len(registered.Flags))
    }

    registeredFlagNames := registered.Flags[0].Names()
    if 1 != len(registeredFlagNames) || "name" != registeredFlagNames[0] {
        t.Fatalf("expected flag name %q, got %v", "name", registeredFlagNames)
    }
}

func TestRegister_PanicsOnDuplicateCommandName(t *testing.T) {
    runtimeInstance := newTestRuntime(t)
    rootCommand := NewRoot("app", "desc", RootConfig{})

    commandA := &testCommand{
        nameValue:        "hello",
        descriptionValue: "a",
        flagsValue:       nil,
        runCallback: func(runtimeInstance containercontract.Runtime, commandContext *clicontract.CommandContext) error {
            return nil
        },
    }

    commandB := &testCommand{
        nameValue:        "  hello  ",
        descriptionValue: "b",
        flagsValue:       nil,
        runCallback: func(runtimeInstance containercontract.Runtime, commandContext *clicontract.CommandContext) error {
            return nil
        },
    }

    rootCommand.Register(commandA, runtimeInstance)

    testhelper.AssertPanicsWithError(t, func() {
        rootCommand.Register(commandB, runtimeInstance)
    }, "cli command name already registered")
}

type closeCountingScope struct {
    containercontract.Scope
    closeCalls int
}

func (instance *closeCountingScope) CloseWithContext(closeContext context.Context) error {
    instance.closeCalls++

    return instance.Scope.CloseWithContext(closeContext)
}

func TestRegister_ActionClosesTheScopeOnce(t *testing.T) {
    serviceContainer := container.NewContainer(container.ContainerConfig{})
    scope := &closeCountingScope{Scope: serviceContainer.NewScope()}

    command := &testCommand{
        nameValue:        "hello",
        descriptionValue: "hello command",
        flagsValue:       output.DebugFlags(),
        runCallback: func(runtimeInstance containercontract.Runtime, commandContext *clicontract.CommandContext) error {
            return nil
        },
    }

    _, runErr := runRegisteredCommandWithRuntime(
        &testRuntime{
            contextValue:   context.Background(),
            scopeValue:     scope,
            containerValue: serviceContainer,
        },
        command,
        []string{"--format=json"},
    )
    if nil != runErr {
        t.Fatalf("unexpected run error: %v", runErr)
    }

    if 1 != scope.closeCalls {
        t.Fatalf("expected the action to close the scope once, got %d", scope.closeCalls)
    }
}

func TestRegister_ActionReportsAFailingScopeClose(t *testing.T) {
    closeErr := errors.New("scope close failed")

    command := &testCommand{
        nameValue:        "hello",
        descriptionValue: "hello command",
        flagsValue:       output.DebugFlags(),
        runCallback: func(runtimeInstance containercontract.Runtime, commandContext *clicontract.CommandContext) error {
            return nil
        },
    }

    _, runErr := runRegisteredCommandWithRuntime(
        newScopeCloseFailingRuntime(closeErr),
        command,
        []string{"--format=json"},
    )
    if nil == runErr {
        t.Fatalf("expected the scope close failure to surface")
    }

    if false == strings.Contains(runErr.Error(), "failed to shutdown cli") {
        t.Fatalf("expected the shutdown aggregate, got %q", runErr.Error())
    }

    exceptionErr, isException := runErr.(*exception.Error)
    if false == isException {
        t.Fatalf("expected a melody error, got %T", runErr)
    }

    failures := fmt.Sprintf("%v", exceptionErr.Context()["failures"])
    if false == strings.Contains(failures, "scope") {
        t.Fatalf("expected the failure to be filed under the scope, got %v", failures)
    }
    if false == strings.Contains(failures, "scope close failed") {
        t.Fatalf("expected the scope close message to be reported, got %v", failures)
    }
}

func TestAggregateCliErrors_DropsAnUnnamedFailure(t *testing.T) {
    runErr := errors.New("command failed")

    aggregatedErr := aggregateCliErrors(runErr, map[string]error{"": errors.New("unnamed close failure")})

    if runErr != aggregatedErr {
        t.Fatalf("expected the command error to be answered untouched, got %#v", aggregatedErr)
    }
}

func TestAggregateCliErrors_DropsANamedNilFailure(t *testing.T) {
    runErr := errors.New("command failed")

    aggregatedErr := aggregateCliErrors(runErr, map[string]error{"scope": nil})

    if runErr != aggregatedErr {
        t.Fatalf("expected the command error to be answered untouched, got %#v", aggregatedErr)
    }
}

func TestAggregateCliErrors_AnswersThePlainAggregateWhenTheCommandCarriesNoExitCode(t *testing.T) {
    runErr := errors.New("command failed")

    aggregatedErr := aggregateCliErrors(runErr, map[string]error{"scope": errors.New("scope close failed")})

    var exitError *exception.ExitError
    if true == errors.As(aggregatedErr, &exitError) {
        t.Fatalf("expected no exit error to be invented, got code %d", exitError.ExitCode())
    }

    exceptionErr, isException := aggregatedErr.(*exception.Error)
    if false == isException {
        t.Fatalf("expected a melody error, got %T", aggregatedErr)
    }

    if "cli command failed with shutdown errors" != exceptionErr.Error() {
        t.Fatalf("expected the aggregate message, got %q", exceptionErr.Error())
    }

    if false == errors.Is(aggregatedErr, runErr) {
        t.Fatalf("expected the command error to remain the cause of the aggregate")
    }
}

func TestRegister_ActionCallsRunWithRuntimeInstance(t *testing.T) {
    runtimeInstance := newTestRuntime(t)

    buffer := &bytes.Buffer{}
    rootCommand := NewRoot("app", "desc", RootConfig{Writer: buffer})

    expectedErr := errors.New("run error")

    var capturedRuntime containercontract.Runtime
    var capturedCommandContext *clicontract.CommandContext

    var commandInterface clicontract.Command

    commandImplementation := &testCommand{
        nameValue:        "hello",
        descriptionValue: "hello command",
        flagsValue:       nil,
        runCallback: func(runtimeInstance containercontract.Runtime, commandContext *clicontract.CommandContext) error {
            capturedRuntime = runtimeInstance
            capturedCommandContext = commandContext
            return expectedErr
        },
    }

    commandInterface = commandImplementation

    rootCommand.Register(commandInterface, runtimeInstance)

    commandInterface = nil

    registered := rootCommand.command.Commands[0]

    err := registered.Action(context.Background(), registered)
    if nil == err {
        t.Fatalf("expected error")
    }
    if expectedErr.Error() != err.Error() {
        t.Fatalf("expected %q, got %q", expectedErr.Error(), err.Error())
    }

    if runtimeInstance != capturedRuntime {
        t.Fatalf("expected runtime to be passed to Run")
    }
    if nil == capturedCommandContext {
        t.Fatalf("expected a command context to be passed to Run")
    }
    if buffer != capturedCommandContext.Writer {
        t.Fatalf("expected the context to carry the registered command's writer")
    }
}

func runRegisteredCommand(
    t *testing.T,
    arguments []string,
) string {
    t.Helper()

    runtimeInstance := newTestRuntime(t)

    buffer := &bytes.Buffer{}
    rootCommand := NewRoot("app", "desc", RootConfig{Writer: buffer, ErrorWriter: buffer})

    command := &testCommand{
        nameValue:        "hello",
        descriptionValue: "hello command",
        flagsValue:       output.DebugFlags(),
        runCallback: func(runtimeInstance containercontract.Runtime, commandContext *clicontract.CommandContext) error {
            _, _ = fmt.Fprint(commandContext.Writer, "{\"meta\":{}}\n")

            return nil
        },
    }

    rootCommand.Register(command, runtimeInstance)

    commandArguments := make([]string, 0, len(arguments)+2)
    commandArguments = append(commandArguments, "app", "hello")
    commandArguments = append(commandArguments, arguments...)

    runErr := rootCommand.Run(context.Background(), commandArguments)
    if nil != runErr {
        t.Fatalf("expected no error, got %v", runErr)
    }

    return buffer.String()
}

func TestRegister_ActionEmitsNothingButTheDocumentInJsonFormat(t *testing.T) {
    written := runRegisteredCommand(t, []string{"--format=json"})

    if "{\"meta\":{}}\n" != written {
        t.Fatalf("expected the rendered document alone, got %q", written)
    }
}

func runRegisteredStandardFlagsCommand(
    t *testing.T,
    arguments []string,
) string {
    t.Helper()

    runtimeInstance := newTestRuntime(t)

    buffer := &bytes.Buffer{}
    rootCommand := NewRoot("app", "desc", RootConfig{Writer: buffer, ErrorWriter: buffer})

    command := &testCommand{
        nameValue:        "hello",
        descriptionValue: "hello command",
        flagsValue:       output.StandardFlags(),
        runCallback: func(runtimeInstance containercontract.Runtime, commandContext *clicontract.CommandContext) error {
            _, _ = fmt.Fprint(commandContext.Writer, "{\"meta\":{}}\n")

            return nil
        },
    }

    rootCommand.Register(command, runtimeInstance)

    commandArguments := make([]string, 0, len(arguments)+2)
    commandArguments = append(commandArguments, "app", "hello")
    commandArguments = append(commandArguments, arguments...)

    runErr := rootCommand.Run(context.Background(), commandArguments)
    if nil != runErr {
        t.Fatalf("expected no error, got %v", runErr)
    }

    return buffer.String()
}

func TestRegister_ActionHonoursQuietForTheBanner(t *testing.T) {
    written := runRegisteredStandardFlagsCommand(t, nil)

    if "{\"meta\":{}}\n" != written {
        t.Fatalf("expected the command's own output alone under the quiet default, got %q", written)
    }

    written = runRegisteredStandardFlagsCommand(t, []string{"--quiet=false"})

    if false == strings.Contains(written, "[hello] [started]") || false == strings.Contains(written, "[hello] [finished]") {
        t.Fatalf("expected the banner back under --quiet=false, got %q", written)
    }
}

func TestRegister_ACommandsOwnOffsetFlagIsNeverRefusedByTheOutputRules(t *testing.T) {
    runtimeInstance := newTestRuntime(t)

    buffer := &bytes.Buffer{}
    rootCommand := NewRoot("app", "desc", RootConfig{Writer: buffer, ErrorWriter: buffer})

    readOffset := 0
    command := &testCommand{
        nameValue:        "shift",
        descriptionValue: "shift command",
        flagsValue: []clicontract.Flag{
            &clicontract.IntFlag{Name: output.OffsetFlagName},
        },
        runCallback: func(runtimeInstance containercontract.Runtime, commandContext *clicontract.CommandContext) error {
            readOffset = commandContext.Int(output.OffsetFlagName)

            return nil
        },
    }

    rootCommand.Register(command, runtimeInstance)

    runErr := rootCommand.Run(context.Background(), []string{"app", "shift", "--offset=-5"})
    if nil != runErr {
        t.Fatalf("expected the command's own negative offset to reach it, got %v", runErr)
    }

    if -5 != readOffset {
        t.Fatalf("expected the command to read -5, got %d", readOffset)
    }
}

func TestRegister_ActionEmitsTheBannerInTableFormat(t *testing.T) {
    written := runRegisteredCommand(t, []string{"--format=table"})

    if false == strings.Contains(written, "[hello] [started]") {
        t.Fatalf("expected the started banner, got %q", written)
    }
    if false == strings.Contains(written, "[hello] [finished]") {
        t.Fatalf("expected the finished banner, got %q", written)
    }
}

type closeCountingContainer struct {
    containercontract.Container
    closeCalls int
}

func (instance *closeCountingContainer) CloseWithContext(closeContext context.Context) error {
    instance.closeCalls++

    return instance.Container.CloseWithContext(closeContext)
}

func newCloseCountingRuntime() *testRuntime {
    serviceContainer := container.NewContainer(container.ContainerConfig{})
    scope := serviceContainer.NewScope()

    return &testRuntime{
        contextValue:   context.Background(),
        scopeValue:     scope,
        containerValue: &closeCountingContainer{Container: serviceContainer},
    }
}

type closeFailingScope struct {
    containercontract.Scope
    closeErr error
}

func (instance *closeFailingScope) CloseWithContext(closeContext context.Context) error {
    return instance.closeErr
}

func newScopeCloseFailingRuntime(closeErr error) *testRuntime {
    serviceContainer := container.NewContainer(container.ContainerConfig{})
    scope := serviceContainer.NewScope()

    return &testRuntime{
        contextValue:   context.Background(),
        scopeValue:     &closeFailingScope{Scope: scope, closeErr: closeErr},
        containerValue: serviceContainer,
    }
}

func runRegisteredCommandWithRuntime(
    runtimeInstance containercontract.Runtime,
    command clicontract.Command,
    arguments []string,
) (string, error) {
    written, errorWritten, runErr := runRegisteredCommandOnTwoStreams(runtimeInstance, command, arguments)

    return written + errorWritten, runErr
}

func runRegisteredCommandOnTwoStreams(
    runtimeInstance containercontract.Runtime,
    command clicontract.Command,
    arguments []string,
) (string, string, error) {
    outputBuffer := &bytes.Buffer{}
    errorBuffer := &bytes.Buffer{}
    rootCommand := NewRoot("app", "desc", RootConfig{Writer: outputBuffer, ErrorWriter: errorBuffer})

    rootCommand.Register(command, runtimeInstance)

    commandArguments := make([]string, 0, len(arguments)+2)
    commandArguments = append(commandArguments, "app", command.Name())
    commandArguments = append(commandArguments, arguments...)

    runErr := rootCommand.Run(context.Background(), commandArguments)

    return outputBuffer.String(), errorBuffer.String(), runErr
}

func newEnvelopeErrorCommand() *testCommand {
    return &testCommand{
        nameValue:        "hello",
        descriptionValue: "hello command",
        flagsValue:       output.DebugFlags(),
        runCallback: func(runtimeInstance containercontract.Runtime, commandContext *clicontract.CommandContext) error {
            option, normalizeOptionErr := output.NormalizeOptions(output.ParseOptionsFromCommand(commandContext))
            if nil != normalizeOptionErr {
                return normalizeOptionErr
            }

            envelope := output.NewEnvelope(
                output.NewMeta(
                    "hello",
                    output.MetaConfig{
                        Options:   option,
                        StartedAt: time.Now(),
                    },
                ),
            )

            envelope.SetError(
                "debug.notFound",
                "service not found",
                output.ErrorConfig{},
            )

            return output.Render(commandContext.Writer, envelope, option)
        },
    }
}

func TestRegister_ActionKeepsTheJsonDocumentAloneWhenTheEnvelopeCarriesAnError(t *testing.T) {
    written, errorWritten, runErr := runRegisteredCommandOnTwoStreams(
        newTestRuntime(t),
        newEnvelopeErrorCommand(),
        []string{"--format=json"},
    )

    var exitError *exception.ExitError
    if false == errors.As(runErr, &exitError) {
        t.Fatalf("expected an exit error, got %v", runErr)
    }

    document := map[string]any{}

    decodeErr := json.Unmarshal([]byte(written), &document)
    if nil != decodeErr {
        t.Fatalf("expected the stream to hold one json document, got %q (%v)", written, decodeErr)
    }

    if true == strings.Contains(written, "\x1b[") {
        t.Fatalf("expected no ansi escape in the json stream, got %q", written)
    }

    if false == strings.Contains(errorWritten, "[error] ") {
        t.Fatalf("expected the error line on the error stream, got %q", errorWritten)
    }
}

func TestRegister_ActionLeavesTheContainerToTheExitOwnerOnTheLinearFailurePath(t *testing.T) {
    runtimeInstance := newCloseCountingRuntime()

    written, _, runErr := runRegisteredCommandOnTwoStreams(
        runtimeInstance,
        newEnvelopeErrorCommand(),
        []string{"--format=json"},
    )

    var exitError *exception.ExitError
    if false == errors.As(runErr, &exitError) {
        t.Fatalf("expected an exit error, got %v", runErr)
    }

    reportedErr := exitError.ErrorValue()
    if nil == reportedErr {
        t.Fatalf("expected the exit error to carry an error value")
    }

    if true == reportedErr.AlreadyLogged() {
        t.Fatalf("the failure must stay loggable so the exit path writes it to the application log")
    }

    if 0 != runtimeInstance.containerValue.(*closeCountingContainer).closeCalls {
        t.Fatalf("expected the container to be left open for the exit owner, got %d close calls", runtimeInstance.containerValue.(*closeCountingContainer).closeCalls)
    }

    document := map[string]any{}
    if nil != json.Unmarshal([]byte(written), &document) {
        t.Fatalf("expected the stream to hold one json document, got %q", written)
    }
}

func TestRegister_ActionLeavesTheContainerOpenWhenTheCommandSucceeds(t *testing.T) {
    runtimeInstance := newCloseCountingRuntime()

    command := &testCommand{
        nameValue:        "hello",
        descriptionValue: "hello command",
        flagsValue:       output.DebugFlags(),
        runCallback: func(runtimeInstance containercontract.Runtime, commandContext *clicontract.CommandContext) error {
            return nil
        },
    }

    _, runErr := runRegisteredCommandWithRuntime(
        runtimeInstance,
        command,
        []string{"--format=json"},
    )
    if nil != runErr {
        t.Fatalf("expected no error for a succeeding command, got %v", runErr)
    }

    if 0 != runtimeInstance.containerValue.(*closeCountingContainer).closeCalls {
        t.Fatalf("expected the container to be left open for the application teardown, got %d close calls", runtimeInstance.containerValue.(*closeCountingContainer).closeCalls)
    }
}

func TestRegister_ActionPrintsTheFailedBannerAndRepanicsWhenTheCommandPanics(t *testing.T) {
    runtimeInstance := newTestRuntime(t)

    rootCommand := NewRoot("app", "desc", RootConfig{})

    buffer := &bytes.Buffer{}

    panicValue := errors.New("command exploded")

    command := &testCommand{
        nameValue:        "explode",
        descriptionValue: "explode command",
        flagsValue:       output.DebugFlags(),
        runCallback: func(runtimeInstance containercontract.Runtime, commandContext *clicontract.CommandContext) error {
            panic(panicValue)
        },
    }

    rootCommand.Register(command, runtimeInstance)

    registered := rootCommand.command.Commands[0]
    registered.Writer = buffer

    recovered := func() (recoveredValue any) {
        defer func() {
            recoveredValue = recover()
        }()

        _ = registered.Action(context.Background(), registered)

        return nil
    }()

    if panicValue != recovered {
        t.Fatalf("expected the original panic value to be re-raised, got %v", recovered)
    }

    written := buffer.String()
    if false == strings.Contains(written, "[failed]") {
        t.Fatalf("expected the finish banner to report [failed], got %q", written)
    }
    if true == strings.Contains(written, "[success]") {
        t.Fatalf("expected no [success] banner for a panicked command, got %q", written)
    }
}

func TestRegister_ActionLeavesTheContainerOpenOnThePanicPath(t *testing.T) {
    runtimeInstance := newTestRuntime(t)

    rootCommand := NewRoot("app", "desc", RootConfig{})

    command := &testCommand{
        nameValue:        "explode",
        descriptionValue: "explode command",
        flagsValue:       output.DebugFlags(),
        runCallback: func(runtimeInstance containercontract.Runtime, commandContext *clicontract.CommandContext) error {
            panic("boom")
        },
    }

    rootCommand.Register(command, runtimeInstance)

    registered := rootCommand.command.Commands[0]
    registered.Writer = &bytes.Buffer{}

    func() {
        defer func() {
            if nil == recover() {
                t.Fatalf("expected the action's panic to reach the test")
            }
        }()

        _ = registered.Action(context.Background(), registered)
    }()

    closedChecker, isChecker := runtimeInstance.containerValue.(interface{ IsClosed() bool })
    if false == isChecker {
        t.Fatalf("expected the container to expose IsClosed")
    }
    if true == closedChecker.IsClosed() {
        t.Fatalf("expected the container to stay open on the panic path")
    }
}

type closingService struct {
    closed   bool
    closeErr error
}

func (instance *closingService) Close() error {
    return instance.CloseWithContext(context.Background())
}

func (instance *closingService) CloseWithContext(_ context.Context) error {
    instance.closed = true

    return instance.closeErr
}

func TestRegister_ActionClosesTheScopeOfACommandThatPanics(t *testing.T) {
    for _, closeErr := range []error{nil, errors.New("flush refused")} {
        runtimeInstance := newTestRuntime(t)
        service := &closingService{closeErr: closeErr}
        if overrideErr := runtimeInstance.Scope().OverrideInstance("app.buffer", service, containercontract.OverrideOptions{ClosedWithScope: true}); nil != overrideErr {
            t.Fatal(overrideErr)
        }

        rootCommand := NewRoot("app", "desc", RootConfig{})
        rootCommand.Register(
            &testCommand{
                nameValue:        "explode",
                descriptionValue: "explode command",
                flagsValue:       output.DebugFlags(),
                runCallback: func(runtimeInstance containercontract.Runtime, commandContext *clicontract.CommandContext) error {
                    panic("boom")
                },
            },
            runtimeInstance,
        )

        registered := rootCommand.command.Commands[0]
        registered.Writer = &bytes.Buffer{}
        errorOutput := &bytes.Buffer{}
        registered.ErrWriter = errorOutput

        func() {
            defer func() {
                if recovered := recover(); "boom" != recovered {
                    t.Fatalf("expected the command's own panic, got %v", recovered)
                }
            }()

            _ = registered.Action(context.Background(), registered)
        }()

        if false == service.closed {
            t.Fatal("expected the scope closed")
        }

        if named := strings.Contains(errorOutput.String(), "failed to close"); named != (nil != closeErr) {
            t.Fatalf("expected a failed close alone named, got %q", errorOutput.String())
        }
    }
}

type stuckService struct {
    release chan struct{}
}

func (instance *stuckService) Close() error {
    return instance.CloseWithContext(context.Background())
}

func (instance *stuckService) CloseWithContext(_ context.Context) error {
    <-instance.release

    return nil
}

func TestCloseScopeOfPanickedCommand_ACloseThatNeverReturnsIsAbandoned(t *testing.T) {
    previous := panickedScopeCloseTimeout
    panickedScopeCloseTimeout = 50 * time.Millisecond
    defer func() { panickedScopeCloseTimeout = previous }()

    runtimeInstance := newTestRuntime(t)
    service := &stuckService{release: make(chan struct{})}
    t.Cleanup(func() { close(service.release) })
    if overrideErr := runtimeInstance.Scope().OverrideInstance("app.stuck", service, containercontract.OverrideOptions{ClosedWithScope: true}); nil != overrideErr {
        t.Fatal(overrideErr)
    }

    rootCommand := NewRoot("app", "desc", RootConfig{})
    errorOutput := &bytes.Buffer{}
    rootCommand.command.ErrWriter = errorOutput

    startedAt := time.Now()
    closeScopeOfPanickedCommand(rootCommand.command, runtimeInstance, true)

    if 5*time.Second < time.Since(startedAt) || false == strings.Contains(errorOutput.String(), "failed to close") {
        t.Fatalf("expected the close abandoned and named, got %q after %s", errorOutput.String(), time.Since(startedAt))
    }
}

type typedNilErrorCommandFailure struct {
    message string
}

func (instance *typedNilErrorCommandFailure) Error() string {
    return instance.message
}

func TestRegister_ActionReadsATypedNilCommandErrorAsSuccess(t *testing.T) {
    runtimeInstance := newTestRuntime(t)

    rootCommand := NewRoot("app", "desc", RootConfig{})

    buffer := &bytes.Buffer{}

    command := &testCommand{
        nameValue:        "typed-nil",
        descriptionValue: "typed nil command",
        flagsValue:       output.DebugFlags(),
        runCallback: func(runtimeInstance containercontract.Runtime, commandContext *clicontract.CommandContext) error {
            var failure *typedNilErrorCommandFailure

            return failure
        },
    }

    rootCommand.Register(command, runtimeInstance)

    registered := rootCommand.command.Commands[0]
    registered.Writer = buffer

    actionErr := registered.Action(context.Background(), registered)
    if nil != actionErr {
        t.Fatalf("expected the typed-nil error to read as success, got %v", actionErr)
    }

    written := buffer.String()
    if false == strings.Contains(written, "[success]") {
        t.Fatalf("expected the [success] banner, got %q", written)
    }
}

type failingCloseService struct {
}

func (instance *failingCloseService) CloseWithContext(closeContext context.Context) error {
    return errors.New("the backend connection refused to close")
}

func TestRegister_ActionDoesNotReportTheCloseFailureOfAContainerTheCommandAlreadyClosed(t *testing.T) {
    runtimeInstance := newTestRuntime(t)
    serviceContainer := runtimeInstance.containerValue

    container.MustRegister(
        runtimeInstance.containerValue,
        "test.failing-close",
        func(resolver containercontract.Resolver) (*failingCloseService, error) {
            return &failingCloseService{}, nil
        },
        container.RegisterOptions{},
    )

    rootCommand := NewRoot("app", "desc", RootConfig{})

    buffer := &bytes.Buffer{}

    command := &testCommand{
        nameValue:        "self-close",
        descriptionValue: "self close command",
        flagsValue:       output.DebugFlags(),
        runCallback: func(runtimeInstance containercontract.Runtime, commandContext *clicontract.CommandContext) error {
            _ = runtimeInstance.Scope().MustGet(runtimeInstance.Context(), "test.failing-close")

            closeErr := serviceContainer.CloseWithContext(context.Background())
            if nil == closeErr {
                t.Fatalf("expected the container close to fail through the registered service")
            }

            return nil
        },
    }

    rootCommand.Register(command, runtimeInstance)

    registered := rootCommand.command.Commands[0]
    registered.Writer = buffer

    actionErr := registered.Action(context.Background(), registered)
    if nil != actionErr {
        t.Fatalf("expected no shutdown failure for a container the command closed itself, got %v", actionErr)
    }
}

func TestRegister_ActionPrintsThePlainBannerUnderNoColor(t *testing.T) {
    written := runRegisteredCommand(t, []string{"--no-color"})

    if true == strings.Contains(written, "\x1b[") || true == strings.Contains(written, "\033[") {
        t.Fatalf("expected no ansi sequences under --no-color, got %q", written)
    }
    if false == strings.Contains(written, "[started]") || false == strings.Contains(written, "[finished]") {
        t.Fatalf("expected the plain banner text, got %q", written)
    }
}

func TestRegister_ActionKeepsTheColoredBannerByDefault(t *testing.T) {
    written := runRegisteredCommand(t, nil)

    if false == strings.Contains(written, "\x1b[42m") {
        t.Fatalf("expected the ansi background in the default banner, got %q", written)
    }
}

type chainedCliError struct {
    cause error
}

func (instance *chainedCliError) Error() string {
    return "chained"
}

func (instance *chainedCliError) Unwrap() error {
    return instance.cause
}

func TestAggregateCliErrors_ATypedNilExitLinkKeepsTheAggregateUnwrapped(t *testing.T) {
    var typedNilExitError *exception.ExitError
    var cause error = typedNilExitError

    runErr := &chainedCliError{cause: cause}

    aggregatedErr := aggregateCliErrors(
        runErr,
        map[string]error{"scope": errors.New("scope close failed")},
    )
    if nil == aggregatedErr {
        t.Fatalf("expected an aggregated error")
    }

    var exitError *exception.ExitError
    if true == errors.As(aggregatedErr, &exitError) && nil != exitError {
        t.Fatalf("expected no exit-coded wrapper around the aggregate, got code %d", exitError.ExitCode())
    }

    if false == strings.Contains(aggregatedErr.Error(), "cli command failed with shutdown errors") {
        t.Fatalf("expected the aggregate to be returned plainly, got %q", aggregatedErr.Error())
    }
}

func TestAggregateCliErrors_ARealExitLinkKeepsItsCode(t *testing.T) {
    runErr := exception.NewExitError(4, exception.NewError("command failed", nil, nil))

    aggregatedErr := aggregateCliErrors(
        runErr,
        map[string]error{"scope": errors.New("scope close failed")},
    )

    var exitError *exception.ExitError
    if false == errors.As(aggregatedErr, &exitError) || nil == exitError {
        t.Fatalf("expected the aggregate to carry an exit error, got %v", aggregatedErr)
    }

    if 4 != exitError.ExitCode() {
        t.Fatalf("expected the command's exit code to survive the aggregation, got %d", exitError.ExitCode())
    }

    if false == strings.Contains(exitError.Error(), "cli command failed with shutdown errors") {
        t.Fatalf("expected the exit error to carry the shutdown failures, got %q", exitError.Error())
    }
}

func TestRegister_ActionEscapesTheCommandErrorInTheStatusLine(t *testing.T) {
    runtimeInstance := newTestRuntime(t)

    command := &testCommand{
        nameValue:        "hello",
        descriptionValue: "hello command",
        flagsValue:       output.DebugFlags(),
        runCallback: func(callbackRuntime containercontract.Runtime, commandContext *clicontract.CommandContext) error {
            return errors.New("import failed for row \x1b[42m\x1b[2K\r====== [import:run] [finished] [success]")
        },
    }

    written, runErr := runRegisteredCommandWithRuntime(
        runtimeInstance,
        command,
        []string{"--format=table", "--no-color"},
    )
    if nil == runErr {
        t.Fatalf("expected the failing command to surface its error")
    }

    if true == strings.Contains(written, "\x1b") {
        t.Fatalf("expected no raw escape byte under --no-color, got %q", written)
    }
    if true == strings.Contains(written, "\r") {
        t.Fatalf("expected no raw carriage return under --no-color, got %q", written)
    }
    if false == strings.Contains(written, `\x1b[42m\x1b[2K\r======`) {
        t.Fatalf("expected the escaped spelling of the payload, got %q", written)
    }
}

func TestRegister_ActionEscapesTheCommandNameInTheStartedBanner(t *testing.T) {
    runtimeInstance := newTestRuntime(t)

    command := &testCommand{
        nameValue:        "hello\x1b[2J",
        descriptionValue: "hello command",
        flagsValue:       output.DebugFlags(),
        runCallback: func(callbackRuntime containercontract.Runtime, commandContext *clicontract.CommandContext) error {
            return nil
        },
    }

    written, runErr := runRegisteredCommandWithRuntime(
        runtimeInstance,
        command,
        []string{"--format=table", "--no-color"},
    )
    if nil != runErr {
        t.Fatalf("unexpected run error: %v", runErr)
    }

    if true == strings.Contains(written, "\x1b") {
        t.Fatalf("expected no raw escape byte under --no-color, got %q", written)
    }
    if false == strings.Contains(written, `hello\x1b[2J`) {
        t.Fatalf("expected the escaped command name spelling, got %q", written)
    }
}

func TestRegister_ActionColoursTheFailedVerdictAfterEscapingTheBanner(t *testing.T) {
    command := &testCommand{
        nameValue:        "bo\rom",
        descriptionValue: "boom command",
        flagsValue:       output.DebugFlags(),
        runCallback: func(runtimeInstance containercontract.Runtime, commandContext *clicontract.CommandContext) error {
            return errors.New("boom")
        },
    }

    written, runErr := runRegisteredCommandWithRuntime(newTestRuntime(t), command, nil)
    if nil == runErr {
        t.Fatal("expected the command's failure to be returned")
    }

    if false == strings.Contains(written, "[finished] \x1b[31m[failed]\x1b[97m [") {
        t.Fatalf("expected the verdict coloured with a raw escape sequence, got %q", written)
    }

    if true == strings.Contains(written, `\x1b[31m`) {
        t.Fatalf("the banner escaped its own colour sequence: %q", written)
    }

    if false == strings.Contains(written, `[bo\rom] [finished]`) || true == strings.Contains(written, "[bo\rom]") {
        t.Fatalf("expected the command name escaped on the finish line, got %q", written)
    }
}

func TestRegister_ActionPrintsTheErrorLineOnTheRedBackground(t *testing.T) {
    command := &testCommand{
        nameValue:        "boom",
        descriptionValue: "boom command",
        flagsValue:       output.DebugFlags(),
        runCallback: func(runtimeInstance containercontract.Runtime, commandContext *clicontract.CommandContext) error {
            return errors.New("boom")
        },
    }

    written, _ := runRegisteredCommandWithRuntime(newTestRuntime(t), command, nil)

    if false == strings.Contains(written, AnsiBackgroundRed+AnsiEraseLine+"\r"+AnsiWhite+"[error] boom"+AnsiReset) {
        t.Fatalf("expected the error line on the red background, got %q", written)
    }

    if 1 != strings.Count(written, AnsiBackgroundRed) {
        t.Fatalf("expected the red background on the error line alone, got %q", written)
    }
}

func TestRegister_ActionPrintsThePlainFailedVerdictUnderNoColor(t *testing.T) {
    command := &testCommand{
        nameValue:        "boom",
        descriptionValue: "boom command",
        flagsValue:       output.DebugFlags(),
        runCallback: func(runtimeInstance containercontract.Runtime, commandContext *clicontract.CommandContext) error {
            return errors.New("boom")
        },
    }

    written, _ := runRegisteredCommandWithRuntime(newTestRuntime(t), command, []string{"--no-color"})

    if false == strings.Contains(written, "[boom] [finished] [failed] [") || true == strings.Contains(written, "\x1b[") {
        t.Fatalf("expected the plain failed verdict and no escape sequence, got %q", written)
    }
}

func requireSpellingRefusal(t *testing.T, flags []clicontract.Flag, expectedMessage string, expectedSpelling string) {
    t.Helper()

    defer func() {
        recovered := recover()
        recoveredErr, isError := recovered.(error)
        if false == isError || false == strings.Contains(recoveredErr.Error(), expectedMessage) {
            t.Fatalf("expected the registration refused with %q, got %v", expectedMessage, recovered)
        }

        if "" != expectedSpelling && expectedSpelling != exception.LogContext(recoveredErr, exception.LogContextOptions{})["spelling"] {
            t.Fatalf("expected the refusal to name the spelling %q, got %v", expectedSpelling, exception.LogContext(recoveredErr, exception.LogContextOptions{}))
        }
    }()

    refuseRepeatedFlagSpellings(flags)
}

func TestRefuseRepeatedFlagSpellings_RefusesAnAliasThatRepeatsAnotherFlagsName(t *testing.T) {
    requireSpellingRefusal(t, []clicontract.Flag{
        &clicontract.StringFlag{Name: "alpha"},
        &clicontract.StringFlag{Name: "beta", Aliases: []string{"alpha"}},
    }, "cli flag spelling declared twice", "alpha")
}

func TestRefuseRepeatedFlagSpellings_RefusesTwoFlagsSharingAnAlias(t *testing.T) {
    requireSpellingRefusal(t, []clicontract.Flag{
        &clicontract.StringFlag{Name: "alpha", Aliases: []string{"a"}},
        &clicontract.BoolFlag{Name: "beta", Aliases: []string{"a"}},
    }, "cli flag spelling declared twice", "a")
}

func TestRefuseRepeatedFlagSpellings_RefusesASpellingOfTheEnginesHelpFlag(t *testing.T) {
    requireSpellingRefusal(t, []clicontract.Flag{
        &clicontract.StringFlag{Name: "host", Aliases: []string{"h"}},
    }, "cli flag spelling declared twice", "h")

    requireSpellingRefusal(t, []clicontract.Flag{
        &clicontract.BoolFlag{Name: "help"},
    }, "cli flag spelling declared twice", "help")
}

func TestRefuseRepeatedFlagSpellings_AcceptsAnEngineThatMountsNoHelpFlag(t *testing.T) {
    helpFlag := urfavecli.HelpFlag
    urfavecli.HelpFlag = nil
    t.Cleanup(func() {
        urfavecli.HelpFlag = helpFlag
    })

    refuseRepeatedFlagSpellings([]clicontract.Flag{&clicontract.StringFlag{Name: "host", Aliases: []string{"h"}}})
}

func TestRefuseRepeatedFlagSpellings_RefusesANilFlag(t *testing.T) {
    var typedNilFlag *clicontract.StringFlag

    testhelper.AssertPanicsWithError(t, func() {
        refuseRepeatedFlagSpellings([]clicontract.Flag{nil})
    }, "cli flag may not be nil")

    testhelper.AssertPanicsWithError(t, func() {
        refuseRepeatedFlagSpellings([]clicontract.Flag{typedNilFlag})
    }, "cli flag may not be nil")
}

func TestRefuseRepeatedFlagSpellings_RefusesAnEmptyAlias(t *testing.T) {
    requireSpellingRefusal(t, []clicontract.Flag{
        &clicontract.StringFlag{Name: "alpha", Aliases: []string{""}},
    }, "cli flag alias is empty", "")
}

func TestRegister_APositionalHelpReachesTheCommand(t *testing.T) {
    for _, positional := range []string{"h", "help"} {
        observedArguments := []string(nil)

        rootCommand := NewRoot("app", "desc", RootConfig{Writer: io.Discard, ErrorWriter: io.Discard})

        command := &testCommand{
            nameValue:        "hello",
            descriptionValue: "hello command",
            runCallback: func(runtimeInstance containercontract.Runtime, commandContext *clicontract.CommandContext) error {
                observedArguments = commandContext.Args().Slice()

                return nil
            },
        }

        rootCommand.Register(command, newTestRuntime(t))

        runErr := rootCommand.Run(context.Background(), []string{"app", "hello", positional})
        if nil != runErr {
            t.Fatalf("expected %q run, got %v", positional, runErr)
        }

        if 1 != len(observedArguments) || positional != observedArguments[0] {
            t.Fatalf("expected %q handed to the command, got %v", positional, observedArguments)
        }
    }
}

func TestRegister_AFailingCommandWritesItsErrorLineWhateverQuietSays(t *testing.T) {
    for _, quietArgument := range []string{"", "--quiet=true", "--quiet=false"} {
        buffer := &bytes.Buffer{}

        rootCommand := NewRoot("app", "desc", RootConfig{Writer: buffer, ErrorWriter: buffer})

        command := &testCommand{
            nameValue:        "hello",
            descriptionValue: "hello command",
            flagsValue:       output.StandardFlags(),
            runCallback: func(runtimeInstance containercontract.Runtime, commandContext *clicontract.CommandContext) error {
                return errors.New("the command failed")
            },
        }

        rootCommand.Register(command, newTestRuntime(t))

        arguments := []string{"app", "hello", "--no-color"}
        if "" != quietArgument {
            arguments = append(arguments, quietArgument)
        }

        _ = rootCommand.Run(context.Background(), arguments)

        if false == strings.Contains(buffer.String(), "[error] the command failed") {
            t.Fatalf("expected the error line with quiet argument %q, got %q", quietArgument, buffer.String())
        }
    }
}

func TestRegister_AFailingCommandWritesItsErrorLineOnTheErrorStream(t *testing.T) {
    for _, formatArgument := range []string{"", "--format=json"} {
        outputBuffer := &bytes.Buffer{}
        errorBuffer := &bytes.Buffer{}

        rootCommand := NewRoot("app", "desc", RootConfig{Writer: outputBuffer, ErrorWriter: errorBuffer})

        command := &testCommand{
            nameValue:        "hello",
            descriptionValue: "hello command",
            flagsValue:       output.StandardFlags(),
            runCallback: func(runtimeInstance containercontract.Runtime, commandContext *clicontract.CommandContext) error {
                return errors.New("the command failed")
            },
        }

        rootCommand.Register(command, newTestRuntime(t))

        arguments := []string{"app", "hello", "--no-color"}
        if "" != formatArgument {
            arguments = append(arguments, formatArgument)
        }

        _ = rootCommand.Run(context.Background(), arguments)

        if false == strings.Contains(errorBuffer.String(), "[error] the command failed") {
            t.Fatalf("expected the error line on the error stream with %q, got %q", formatArgument, errorBuffer.String())
        }

        if true == strings.Contains(outputBuffer.String(), "[error]") {
            t.Fatalf("expected no error line on the output stream with %q, got %q", formatArgument, outputBuffer.String())
        }
    }
}

func TestNewCommandContext_ExitCodedErrorLeavesRunInsteadOfExitingInside(t *testing.T) {
    exitedWith := -1
    originalExiter := urfavecli.OsExiter
    urfavecli.OsExiter = func(code int) { exitedWith = code }
    defer func() { urfavecli.OsExiter = originalExiter }()

    rootCommand := NewCommandContext("probe", "probe")
    rootCommand.Writer = &bytes.Buffer{}
    rootCommand.ErrWriter = &bytes.Buffer{}

    Register(
        rootCommand,
        &testCommand{
            nameValue:        "exit-coded",
            descriptionValue: "exit-coded",
            flagsValue:       nil,
            runCallback: func(runtimeInstance containercontract.Runtime, commandContext *clicontract.CommandContext) error {
                return exception.NewExitError(7, exception.NewError("command asked for an exit code", nil, nil))
            },
        },
        newTestRuntime(t),
    )

    runErr := rootCommand.Run(context.Background(), []string{"probe", "exit-coded"})

    if -1 != exitedWith {
        t.Fatalf("expected the engine not to exit the process from inside Run, got an exit with code %d", exitedWith)
    }

    var exitError *exception.ExitError
    if false == errors.As(runErr, &exitError) || 7 != exitError.ExitCode() {
        t.Fatalf("expected the exit-coded error to travel back out of Run with code 7, got %v", runErr)
    }
}

func TestNewCommandContext_SetsNameAndUsage(t *testing.T) {
    rootCommand := NewCommandContext("app", "desc")

    if "app" != rootCommand.Name || "desc" != rootCommand.Usage {
        t.Fatalf("expected name %q and usage %q, got %q and %q", "app", "desc", rootCommand.Name, rootCommand.Usage)
    }
}

func TestRegister_CopiesTheRootStreamsOntoTheCommand(t *testing.T) {
    outputBuffer := &bytes.Buffer{}
    errorBuffer := &bytes.Buffer{}

    rootCommand := NewCommandContext("app", "desc")
    rootCommand.Writer = outputBuffer
    rootCommand.ErrWriter = errorBuffer

    Register(
        rootCommand,
        &testCommand{
            nameValue:        "hello",
            descriptionValue: "hello",
            flagsValue:       output.StandardFlags(),
            runCallback: func(runtimeInstance containercontract.Runtime, commandContext *clicontract.CommandContext) error {
                _, _ = fmt.Fprint(commandContext.Writer, "document")

                return errors.New("refused")
            },
        },
        newTestRuntime(t),
    )

    registered := rootCommand.Commands[0]
    if outputBuffer != registered.Writer || errorBuffer != registered.ErrWriter {
        t.Fatalf("expected the root's streams on the registered command")
    }

    _ = rootCommand.Run(context.Background(), []string{"app", "hello"})

    if false == strings.Contains(outputBuffer.String(), "document") {
        t.Fatalf("expected the command's document on the root's output stream, got %q", outputBuffer.String())
    }
    if false == strings.Contains(errorBuffer.String(), "[error] refused") {
        t.Fatalf("expected the error line on the root's error stream, got %q", errorBuffer.String())
    }
}

func TestRegister_SkipsANilEntryTheCallerAppended(t *testing.T) {
    rootCommand := NewCommandContext("app", "desc")
    rootCommand.Commands = append(rootCommand.Commands, nil)

    Register(
        rootCommand,
        &testCommand{
            nameValue:        "hello",
            descriptionValue: "hello",
            runCallback: func(runtimeInstance containercontract.Runtime, commandContext *clicontract.CommandContext) error {
                return nil
            },
        },
        newTestRuntime(t),
    )

    if 2 != len(rootCommand.Commands) || "hello" != rootCommand.Commands[1].Name {
        t.Fatalf("expected the command appended after the nil entry, got %v", rootCommand.Commands)
    }
}

func TestRegister_RefusesARepeatedFlagSpelling(t *testing.T) {
    rootCommand := NewCommandContext("app", "desc")

    testhelper.AssertPanicsWithError(t, func() {
        Register(
            rootCommand,
            &testCommand{
                nameValue:        "hello",
                descriptionValue: "hello",
                flagsValue:       []clicontract.Flag{&clicontract.StringFlag{Name: "host", Aliases: []string{"h"}}},
                runCallback: func(runtimeInstance containercontract.Runtime, commandContext *clicontract.CommandContext) error {
                    return nil
                },
            },
            newTestRuntime(t),
        )
    }, "cli flag spelling declared twice")
}

func TestRegister_CopiesATypedNilRootStreamAsTheNilTheEngineDefaults(t *testing.T) {
    rootCommand := NewCommandContext("app", "desc")
    rootCommand.Writer = (*bytes.Buffer)(nil)
    rootCommand.ErrWriter = (*bytes.Buffer)(nil)

    Register(rootCommand, &testCommand{nameValue: "probe", descriptionValue: "probe"}, newTestRuntime(t))

    registered := rootCommand.Commands[0]
    if nil != registered.Writer || nil != registered.ErrWriter {
        t.Fatalf("expected the typed nil streams copied as nil, got %#v %#v", registered.Writer, registered.ErrWriter)
    }
}

func TestRegister_TheErrorLineCarriesTheCauseChain(t *testing.T) {
    errorBuffer := &bytes.Buffer{}

    rootCommand := NewCommandContext("app", "desc")
    rootCommand.Writer = &bytes.Buffer{}
    rootCommand.ErrWriter = errorBuffer

    Register(
        rootCommand,
        &testCommand{
            nameValue:        "hello",
            descriptionValue: "hello",
            flagsValue:       output.StandardFlags(),
            runCallback: func(runtimeInstance containercontract.Runtime, commandContext *clicontract.CommandContext) error {
                return exception.NewError("import failed", nil, exception.NewError("row 7 refused", nil, errors.New("duplicate key")))
            },
        },
        newTestRuntime(t),
    )

    _ = rootCommand.Run(context.Background(), []string{"app", "hello"})

    if false == strings.Contains(errorBuffer.String(), "[error] import failed: cause 1: row 7 refused: cause 2: duplicate key") {
        t.Fatalf("expected the cause chain on the error line, got %q", errorBuffer.String())
    }
}

func TestAggregateCliErrors_ACloseFailureOfASucceededCommandIsTheCauseAndKeepsItsExitCode(t *testing.T) {
    closeErr := errors.New("scope close failed")

    aggregatedErr := aggregateCliErrors(nil, map[string]error{"scope": closeErr})
    if false == exception.ChainIs(aggregatedErr, closeErr) {
        t.Fatalf("expected the close failure in the chain, got %v", aggregatedErr)
    }

    exitCloseErr := exception.NewExitError(7, exception.NewError("teardown refused", nil, nil))
    aggregatedErr = aggregateCliErrors(nil, map[string]error{"scope": exitCloseErr})

    var exitError *exception.ExitError
    if false == errors.As(aggregatedErr, &exitError) || 7 != exitError.ExitCode() {
        t.Fatalf("expected the close failure's exit code kept, got %v", aggregatedErr)
    }

    if false == strings.Contains(exitError.Error(), "failed to shutdown cli") {
        t.Fatalf("expected the shutdown message, got %q", exitError.Error())
    }
}

func TestRegister_AFailingCommandBoundsTheFirstLinkOfItsErrorLine(t *testing.T) {
    buffer := &bytes.Buffer{}

    rootCommand := NewRoot("app", "desc", RootConfig{Writer: buffer, ErrorWriter: buffer})

    longValue := strings.Repeat("v", 4096)
    command := &testCommand{
        nameValue:        "hello",
        descriptionValue: "hello command",
        flagsValue:       output.StandardFlags(),
        runCallback: func(runtimeInstance containercontract.Runtime, commandContext *clicontract.CommandContext) error {
            return errors.New("the command failed on " + longValue)
        },
    }

    rootCommand.Register(command, newTestRuntime(t))

    _ = rootCommand.Run(context.Background(), []string{"app", "hello", "--no-color"})

    if true == strings.Contains(buffer.String(), longValue) || 1024 < len(buffer.String()) {
        t.Fatalf("expected the error line's first link bounded, got %d bytes", len(buffer.String()))
    }

    if false == strings.Contains(buffer.String(), "[error] the command failed on vvv") {
        t.Fatalf("expected the error line kept, got %q", buffer.String())
    }
}
