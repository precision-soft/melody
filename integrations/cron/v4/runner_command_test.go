package cron

import (
    "bytes"
    "context"
    "encoding/json"
    "errors"
    "fmt"
    "io"
    "math"
    "strings"
    "sync"
    "sync/atomic"
    "testing"
    "time"
    "unicode/utf8"

    "github.com/precision-soft/melody/v4/application"
    "github.com/precision-soft/melody/v4/bound"
    melodycli "github.com/precision-soft/melody/v4/cli"
    clicontract "github.com/precision-soft/melody/v4/cli/contract"
    "github.com/precision-soft/melody/v4/cli/output"
    "github.com/precision-soft/melody/v4/clock"
    "github.com/precision-soft/melody/v4/container"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/container/runtime"
    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
    "github.com/precision-soft/melody/v4/logging"
    loggingcontract "github.com/precision-soft/melody/v4/logging/contract"
)

type recordingCommand struct {
    commandName string
    runCount    int
    runErr      error
    resolveName string
}

func newRecordingCommand(name string) *recordingCommand {
    return &recordingCommand{commandName: name}
}

func (instance *recordingCommand) Name() string {
    return instance.commandName
}

func (instance *recordingCommand) Description() string {
    return "recording command"
}

func (instance *recordingCommand) Flags() []clicontract.Flag {
    return nil
}

func (instance *recordingCommand) Run(runtimeInstance containercontract.Runtime, commandContext *clicontract.CommandContext) error {
    instance.runCount++

    if "" != instance.resolveName {
        _ = runtimeInstance.Scope().MustGet(runtimeInstance.Context(), instance.resolveName)
    }

    return instance.runErr
}

func newRunnerTestRuntime(ctx context.Context) containercontract.Runtime {
    serviceContainer := container.NewContainer(container.ContainerConfig{})

    return runtime.NewRun(ctx, serviceContainer.NewScope())
}

type panickingCommand struct {
    commandName string
}

func (instance *panickingCommand) Name() string {
    return instance.commandName
}

func (instance *panickingCommand) Description() string {
    return "panicking command"
}

func (instance *panickingCommand) Flags() []clicontract.Flag {
    return nil
}

func (instance *panickingCommand) Run(runtimeInstance containercontract.Runtime, commandContext *clicontract.CommandContext) error {
    panic("scheduled command panicked on purpose")
}

const probeFlagNameBatchSize = "batch-size"

type flagDefaultProbeCommand struct {
    commandName       string
    observedBatchSize int
}

func (instance *flagDefaultProbeCommand) Name() string {
    return instance.commandName
}

func (instance *flagDefaultProbeCommand) Description() string {
    return "flag default probe command"
}

func (instance *flagDefaultProbeCommand) Flags() []clicontract.Flag {
    return []clicontract.Flag{
        &clicontract.IntFlag{
            Name:  probeFlagNameBatchSize,
            Value: 100,
        },
    }
}

func (instance *flagDefaultProbeCommand) Run(runtimeInstance containercontract.Runtime, commandContext *clicontract.CommandContext) error {
    instance.observedBatchSize = commandContext.Int(probeFlagNameBatchSize)

    return nil
}

type writerProbeCommand struct {
    commandName string
    runCount    int
}

func (instance *writerProbeCommand) Name() string {
    return instance.commandName
}

func (instance *writerProbeCommand) Description() string {
    return "writer probe command"
}

func (instance *writerProbeCommand) Flags() []clicontract.Flag {
    return nil
}

func (instance *writerProbeCommand) Run(runtimeInstance containercontract.Runtime, commandContext *clicontract.CommandContext) error {
    instance.runCount++

    _, writeErr := fmt.Fprintln(commandContext.Writer, "writer probe output")

    return writeErr
}

type argsProbeCommand struct {
    commandName        string
    runCount           int
    observedArgsLength int
}

func (instance *argsProbeCommand) Name() string {
    return instance.commandName
}

func (instance *argsProbeCommand) Description() string {
    return "args probe command"
}

func (instance *argsProbeCommand) Flags() []clicontract.Flag {
    return nil
}

func (instance *argsProbeCommand) Run(runtimeInstance containercontract.Runtime, commandContext *clicontract.CommandContext) error {
    instance.runCount++
    instance.observedArgsLength = len(commandContext.Args().Slice())

    return nil
}

type signalingCommand struct {
    commandName string
    ran         chan struct{}
}

func (instance *signalingCommand) Name() string {
    return instance.commandName
}

func (instance *signalingCommand) Description() string {
    return "signaling command"
}

func (instance *signalingCommand) Flags() []clicontract.Flag {
    return nil
}

func (instance *signalingCommand) Run(runtimeInstance containercontract.Runtime, commandContext *clicontract.CommandContext) error {
    select {
    case instance.ran <- struct{}{}:
    default:
    }

    return nil
}

type rendezvousCommand struct {
    commandName string
    arrived     chan struct{}
    peerArrived chan struct{}
}

func (instance *rendezvousCommand) Name() string {
    return instance.commandName
}

func (instance *rendezvousCommand) Description() string {
    return "rendezvous command"
}

func (instance *rendezvousCommand) Flags() []clicontract.Flag {
    return nil
}

func (instance *rendezvousCommand) Run(runtimeInstance containercontract.Runtime, commandContext *clicontract.CommandContext) error {
    close(instance.arrived)

    select {
    case <-instance.peerArrived:
        return nil
    case <-time.After(2 * time.Second):
        return errors.New("the peer command never ran concurrently")
    }
}

type blockingCommand struct {
    commandName    string
    started        chan struct{}
    completedCount atomic.Int32
    completionDelay time.Duration
}

func (instance *blockingCommand) Name() string {
    return instance.commandName
}

func (instance *blockingCommand) Description() string {
    return "blocking command"
}

func (instance *blockingCommand) Flags() []clicontract.Flag {
    return nil
}

func (instance *blockingCommand) Run(runtimeInstance containercontract.Runtime, commandContext *clicontract.CommandContext) error {
    select {
    case instance.started <- struct{}{}:
    default:
    }

    <-runtimeInstance.Context().Done()

    if 0 < instance.completionDelay {
        time.Sleep(instance.completionDelay)
    }

    instance.completedCount.Add(1)

    return nil
}

type failingCloseService struct {
    closeErr error
}

func (instance *failingCloseService) CloseWithContext(closeContext context.Context) error {
    return instance.closeErr
}

const failingCloseServiceName = "test.failing.close"

func newFailingChildScopeRuntime(t *testing.T, closeErr error) containercontract.Runtime {
    serviceContainer := container.NewContainer(container.ContainerConfig{})
    serviceContainer.MustRegisterScoped(
        failingCloseServiceName,
        func(resolver containercontract.Resolver) (*failingCloseService, error) {
            return &failingCloseService{closeErr: closeErr}, nil
        },
        container.RegisterOptions{},
    )

    return runtime.NewRun(context.Background(), serviceContainer.NewScope())
}

func TestRunnerCommand_RunDueInvokesOnlyMatchingCommands(t *testing.T) {
    topOfHour := newRecordingCommand("job:top")
    halfHour := newRecordingCommand("job:half")

    configuration := NewConfiguration().
        Schedule("job:top", EntryConfig{Schedule: &Schedule{Minute: "0"}}).
        Schedule("job:half", EntryConfig{Schedule: &Schedule{Minute: "30"}})

    runner := NewRunnerCommand(configuration, RunnerConfig{Commands: []clicontract.Command{topOfHour, halfHour}})

    at := time.Date(2026, time.July, 15, 9, 0, 0, 0, time.UTC)
    if runErr := runner.runDue(newRunnerTestRuntime(context.Background()), at); nil != runErr {
        t.Fatalf("unexpected error: %v", runErr)
    }

    if 1 != topOfHour.runCount {
        t.Fatalf("expected the top-of-hour command to run once, ran %d", topOfHour.runCount)
    }

    if 0 != halfHour.runCount {
        t.Fatalf("expected the half-hour command not to run at minute zero, ran %d", halfHour.runCount)
    }
}

func TestRunnerCommand_OnceFlagRunsDueCommandsAndExits(t *testing.T) {
    job := newRecordingCommand("job:top")

    configuration := NewConfiguration().
        Schedule("job:top", EntryConfig{Schedule: &Schedule{Minute: "0"}})

    runner := NewRunnerCommand(configuration, RunnerConfig{Commands: []clicontract.Command{job}})
    runner.now = func() time.Time {
        return time.Date(2026, time.July, 15, 9, 0, 0, 0, time.UTC)
    }

    cliCommand := newRunnerDispatch(runner, nil, nil)

    if runErr := cliCommand.Run(context.Background(), []string{runner.Name(), "--once"}); nil != runErr {
        t.Fatalf("unexpected error running --once: %v", runErr)
    }

    if 1 != job.runCount {
        t.Fatalf("expected --once to run the due command exactly once, ran %d", job.runCount)
    }
}

type versionRecordingCommand struct {
    observed string
}

func (instance *versionRecordingCommand) Name() string {
    return "job:version"
}

func (instance *versionRecordingCommand) Description() string {
    return "records the application version"
}

func (instance *versionRecordingCommand) Flags() []clicontract.Flag {
    return nil
}

func (instance *versionRecordingCommand) Run(runtimeInstance containercontract.Runtime, commandContext *clicontract.CommandContext) error {
    instance.observed = output.ParseOptionsFromCommand(commandContext).ApplicationVersion

    return nil
}

func TestRunnerCommand_AScheduledJobReadsTheApplicationVersionTheRunnerRunsUnder(t *testing.T) {
    job := &versionRecordingCommand{observed: "unset"}

    configuration := NewConfiguration().
        Schedule("job:version", EntryConfig{Schedule: &Schedule{Minute: "0"}})

    runner := NewRunnerCommand(configuration, RunnerConfig{Commands: []clicontract.Command{job}})
    runner.now = func() time.Time {
        return time.Date(2026, time.July, 15, 9, 0, 0, 0, time.UTC)
    }

    runErr := melodycli.DispatchCommand(
        context.Background(),
        runner,
        newRunnerTestRuntime(context.Background()),
        []string{runner.Name(), "--once"},
        io.Discard,
        melodycli.DispatchOptions{ApplicationVersion: "4.0.0-runner"},
    )
    if nil != runErr {
        t.Fatalf("unexpected error running --once: %v", runErr)
    }

    if "4.0.0-runner" != job.observed {
        t.Fatalf("expected the scheduled job to read the runner's application version, got %q", job.observed)
    }
}

func TestRunnerCommand_AggregatesFailuresWithoutStoppingOthers(t *testing.T) {
    failing := newRecordingCommand("job:failing")
    failing.runErr = errors.New("boom")
    healthy := newRecordingCommand("job:healthy")

    configuration := NewConfiguration().
        Schedule("job:failing", EntryConfig{Schedule: &Schedule{Minute: "0"}}).
        Schedule("job:healthy", EntryConfig{Schedule: &Schedule{Minute: "0"}})

    runner := NewRunnerCommand(configuration, RunnerConfig{Commands: []clicontract.Command{failing, healthy}})

    at := time.Date(2026, time.July, 15, 9, 0, 0, 0, time.UTC)
    runErr := runner.runDue(newRunnerTestRuntime(context.Background()), at)
    if nil == runErr {
        t.Fatal("expected an aggregate error when a scheduled command fails")
    }

    if 1 != healthy.runCount {
        t.Fatalf("expected the healthy command to still run, ran %d", healthy.runCount)
    }
}

func TestRunnerCommand_UnknownScheduledCommandPanicsAtConstruction(t *testing.T) {
    defer func() {
        if recovered := recover(); nil == recovered {
            t.Fatal("expected a panic when a scheduled command has no matching registered command")
        }
    }()

    configuration := NewConfiguration().
        Schedule("job:missing", EntryConfig{Schedule: &Schedule{Minute: "0"}})

    NewRunnerCommand(configuration, RunnerConfig{})
}

func TestRunnerCommand_InvalidSchedulePanicsAtConstruction(t *testing.T) {
    defer func() {
        if recovered := recover(); nil == recovered {
            t.Fatal("expected a panic when a scheduled command carries a malformed schedule")
        }
    }()

    job := newRecordingCommand("job:top")

    configuration := NewConfiguration().
        Schedule("job:top", EntryConfig{Schedule: &Schedule{Minute: "99"}})

    NewRunnerCommand(configuration, RunnerConfig{Commands: []clicontract.Command{job}})
}

func TestRunnerCommand_PanicInCommandIsContainedAndOthersStillRun(t *testing.T) {
    panicking := &panickingCommand{commandName: "job:panicking"}
    healthy := newRecordingCommand("job:healthy")

    configuration := NewConfiguration().
        Schedule("job:panicking", EntryConfig{Schedule: &Schedule{Minute: "0"}}).
        Schedule("job:healthy", EntryConfig{Schedule: &Schedule{Minute: "0"}})

    runner := NewRunnerCommand(configuration, RunnerConfig{Commands: []clicontract.Command{panicking, healthy}})

    at := time.Date(2026, time.July, 15, 9, 0, 0, 0, time.UTC)
    runErr := runner.runDue(newRunnerTestRuntime(context.Background()), at)
    if nil == runErr {
        t.Fatal("expected an aggregate error when a scheduled command panics")
    }

    if 1 != healthy.runCount {
        t.Fatalf("expected the healthy command to still run after another command panicked, ran %d", healthy.runCount)
    }

    aggregate, isExceptionError := runErr.(*exception.Error)
    if false == isExceptionError {
        t.Fatalf("expected an exception error from runDue, got %T", runErr)
    }

    if false == strings.Contains(fmt.Sprintf("%v", aggregate.Context()["commands"]), "job:panicking") {
        t.Fatalf("expected the panicking command to be aggregated as failed, got %v", aggregate.Context()["commands"])
    }
}

func TestRunnerCommand_CommandContextReadsDeclaredFlagDefaults(t *testing.T) {
    probe := &flagDefaultProbeCommand{commandName: "job:probe"}

    configuration := NewConfiguration().
        Schedule("job:probe", EntryConfig{Schedule: &Schedule{Minute: "0"}})

    runner := NewRunnerCommand(configuration, RunnerConfig{Commands: []clicontract.Command{probe}})

    at := time.Date(2026, time.July, 15, 9, 0, 0, 0, time.UTC)
    if runErr := runner.runDue(newRunnerTestRuntime(context.Background()), at); nil != runErr {
        t.Fatalf("unexpected error: %v", runErr)
    }

    if 100 != probe.observedBatchSize {
        t.Fatalf("expected the declared flag default 100, got %d", probe.observedBatchSize)
    }
}

func TestRunnerCommand_CommandContextWriterIsUsable(t *testing.T) {
    probe := &writerProbeCommand{commandName: "job:writer"}

    configuration := NewConfiguration().
        Schedule("job:writer", EntryConfig{Schedule: &Schedule{Minute: "0"}})

    runner := NewRunnerCommand(configuration, RunnerConfig{Commands: []clicontract.Command{probe}})

    at := time.Date(2026, time.July, 15, 9, 0, 0, 0, time.UTC)
    if runErr := runner.runDue(newRunnerTestRuntime(context.Background()), at); nil != runErr {
        t.Fatalf("unexpected error writing to the command context writer: %v", runErr)
    }

    if 1 != probe.runCount {
        t.Fatalf("expected the writer probe to run once, ran %d", probe.runCount)
    }
}

func TestRunnerCommand_CommandContextArgsIsUsable(t *testing.T) {
    probe := &argsProbeCommand{commandName: "job:args"}

    configuration := NewConfiguration().
        Schedule("job:args", EntryConfig{Schedule: &Schedule{Minute: "0"}})

    runner := NewRunnerCommand(configuration, RunnerConfig{Commands: []clicontract.Command{probe}})

    at := time.Date(2026, time.July, 15, 9, 0, 0, 0, time.UTC)
    if runErr := runner.runDue(newRunnerTestRuntime(context.Background()), at); nil != runErr {
        t.Fatalf("unexpected error reading the command context args: %v", runErr)
    }

    if 1 != probe.runCount {
        t.Fatalf("expected the args probe to run once, ran %d", probe.runCount)
    }

    if 0 != probe.observedArgsLength {
        t.Fatalf("expected no positional arguments, got %d", probe.observedArgsLength)
    }
}

func TestRunnerCommand_LoopEvaluatesTheTimerTargetedMinute(t *testing.T) {
    ran := make(chan struct{}, 1)
    job := &signalingCommand{commandName: "job:targeted", ran: ran}

    configuration := NewConfiguration().
        Schedule("job:targeted", EntryConfig{Schedule: &Schedule{Minute: "30"}})

    runner := NewRunnerCommand(configuration, RunnerConfig{Commands: []clicontract.Command{job}})

    targetedMinute := time.Date(2026, time.July, 15, 9, 30, 0, 0, time.UTC)

    var nowCallCount atomic.Int32
    runner.now = func() time.Time {
        if 2 >= nowCallCount.Add(1) {
            return targetedMinute.Add(-5 * time.Millisecond)
        }

        return targetedMinute.Add(-2 * time.Minute)
    }

    ctx, cancel := context.WithCancel(context.Background())
    defer cancel()

    finished := make(chan error, 1)
    go func() {
        finished <- runner.runLoop(newRunnerTestRuntime(ctx), runner.location, nil)
    }()

    select {
    case <-ran:
    case <-time.After(2 * time.Second):
        t.Fatal("expected the loop to evaluate the timer-targeted minute instead of the stepped-back wall clock")
    }

    cancel()

    select {
    case <-finished:
    case <-time.After(3 * time.Second):
        t.Fatal("runner loop ignored the cancelled context")
    }
}

func TestRunnerCommand_RunDueRunsDueEntriesConcurrently(t *testing.T) {
    firstArrived := make(chan struct{})
    secondArrived := make(chan struct{})

    first := &rendezvousCommand{commandName: "job:first", arrived: firstArrived, peerArrived: secondArrived}
    second := &rendezvousCommand{commandName: "job:second", arrived: secondArrived, peerArrived: firstArrived}

    configuration := NewConfiguration().
        Schedule("job:first", EntryConfig{Schedule: &Schedule{Minute: "0"}}).
        Schedule("job:second", EntryConfig{Schedule: &Schedule{Minute: "0"}})

    runner := NewRunnerCommand(configuration, RunnerConfig{Commands: []clicontract.Command{first, second}})

    at := time.Date(2026, time.July, 15, 9, 0, 0, 0, time.UTC)
    if runErr := runner.runDue(newRunnerTestRuntime(context.Background()), at); nil != runErr {
        t.Fatalf("expected both due commands to run concurrently and succeed, got %v", runErr)
    }
}

func TestRunnerCommand_LoopTicksWhileAJobIsStillRunning(t *testing.T) {
    started := make(chan struct{}, 16)
    job := &blockingCommand{commandName: "job:blocking", started: started}

    configuration := NewConfiguration().
        Schedule("job:blocking", EntryConfig{})

    runner := NewRunnerCommand(configuration, RunnerConfig{Commands: []clicontract.Command{job}})

    baseMinute := time.Date(2026, time.July, 15, 9, 29, 0, 0, time.UTC)

    var nowCallCount atomic.Int32
    runner.now = func() time.Time {
        callIndex := nowCallCount.Add(1)
        if 1 == callIndex {
            return baseMinute.Add(59*time.Second + 990*time.Millisecond)
        }

        return baseMinute.Add(time.Duration(callIndex-1) * time.Minute).Add(-5 * time.Millisecond)
    }

    ctx, cancel := context.WithCancel(context.Background())
    defer cancel()

    finished := make(chan error, 1)
    go func() {
        finished <- runner.runLoop(newRunnerTestRuntime(ctx), runner.location, nil)
    }()

    select {
    case <-started:
    case <-time.After(3 * time.Second):
        t.Fatal("expected the first job instance to start")
    }

    select {
    case <-started:
    case <-time.After(3 * time.Second):
        t.Fatal("expected the loop to tick and start a second job instance while the first was still running")
    }

    if 0 != job.completedCount.Load() {
        t.Fatalf("expected both job instances to still be running, %d completed", job.completedCount.Load())
    }

    cancel()

    select {
    case runErr := <-finished:
        if nil != runErr {
            t.Fatalf("expected a clean nil on cancellation, got %v", runErr)
        }
    case <-time.After(5 * time.Second):
        t.Fatal("runner loop ignored the cancelled context")
    }

    if 2 > job.completedCount.Load() {
        t.Fatalf("expected the loop to wait for the in-flight jobs, %d completed", job.completedCount.Load())
    }
}

func TestRunnerCommand_LoopWaitsForInFlightJobsOnCancellation(t *testing.T) {
    started := make(chan struct{}, 1)
    job := &blockingCommand{commandName: "job:blocking", started: started, completionDelay: 250 * time.Millisecond}

    configuration := NewConfiguration().
        Schedule("job:blocking", EntryConfig{})

    runner := NewRunnerCommand(configuration, RunnerConfig{Commands: []clicontract.Command{job}})

    baseMinute := time.Date(2026, time.July, 15, 9, 29, 0, 0, time.UTC)

    var nowCallCount atomic.Int32
    runner.now = func() time.Time {
        callIndex := nowCallCount.Add(1)
        if 1 == callIndex {
            return baseMinute.Add(59*time.Second + 990*time.Millisecond)
        }

        if 2 == callIndex {
            return baseMinute.Add(59*time.Second + 995*time.Millisecond)
        }

        return baseMinute.Add(time.Minute + 100*time.Millisecond)
    }

    ctx, cancel := context.WithCancel(context.Background())
    defer cancel()

    finished := make(chan error, 1)
    go func() {
        finished <- runner.runLoop(newRunnerTestRuntime(ctx), runner.location, nil)
    }()

    select {
    case <-started:
    case <-time.After(3 * time.Second):
        t.Fatal("expected the job to start")
    }

    cancel()

    select {
    case runErr := <-finished:
        if nil != runErr {
            t.Fatalf("expected a clean nil on cancellation, got %v", runErr)
        }
    case <-time.After(5 * time.Second):
        t.Fatal("runner loop ignored the cancelled context")
    }

    if 1 != job.completedCount.Load() {
        t.Fatalf("expected the loop to return only after the in-flight job completed, %d completed", job.completedCount.Load())
    }
}

func TestRunnerCommand_InvokeReportsChildScopeCloseError(t *testing.T) {
    job := newRecordingCommand("job:top")

    configuration := NewConfiguration().
        Schedule("job:top", EntryConfig{Schedule: &Schedule{Minute: "0"}})

    runner := NewRunnerCommand(configuration, RunnerConfig{Commands: []clicontract.Command{job}})

    scopeCloseErr := errors.New("scope close failed")
    job.resolveName = failingCloseServiceName
    runtimeInstance := newFailingChildScopeRuntime(t, scopeCloseErr)

    invokeErr := runner.invokeRun(runtimeInstance, runner.entries[0], logging.GenerateProcessId())
    if nil == invokeErr {
        t.Fatal("expected the child scope close error to surface from invoke")
    }

    if false == strings.Contains(fmt.Sprintf("%v", exception.LogContext(invokeErr, exception.LogContextOptions{})), scopeCloseErr.Error()) {
        t.Fatalf("expected the invoke error to carry the scope close error, got %v", exception.LogContext(invokeErr, exception.LogContextOptions{}))
    }

    if 1 != job.runCount {
        t.Fatalf("expected the command to run before the scope close error surfaced, ran %d", job.runCount)
    }
}

func TestRunnerCommand_CustomArgvEntryPanicsAtConstruction(t *testing.T) {
    defer func() {
        recovered := recover()
        if nil == recovered {
            t.Fatal("expected a panic for an entry with a custom argv")
        }

        recoveredErr, isError := recovered.(error)
        if false == isError {
            t.Fatalf("expected the panic value to be an error, got %T", recovered)
        }

        if false == errors.Is(recoveredErr, ErrUnsupportedRunnerEntry) {
            t.Fatalf("expected ErrUnsupportedRunnerEntry, got %v", recoveredErr)
        }
    }()

    job := newRecordingCommand("job:custom")

    configuration := NewConfiguration().
        Schedule("job:custom", EntryConfig{
            Schedule: &Schedule{Minute: "0"},
            Command:  []string{"/usr/local/bin/backup", "--fast"},
        })

    NewRunnerCommand(configuration, RunnerConfig{Commands: []clicontract.Command{job}})
}

func TestRunnerCommand_AShellScriptCommandFollowedByArgumentsIsRefusedNamingIt(t *testing.T) {
    defer func() {
        recovered := recover()
        if nil == recovered {
            t.Fatal("expected a panic for a shell -c command followed by arguments")
        }

        recoveredErr, isError := recovered.(error)
        if false == isError {
            t.Fatalf("expected the panic value to be an error, got %T", recovered)
        }

        if false == errors.Is(recoveredErr, ErrShellScriptArguments) {
            t.Fatalf("expected ErrShellScriptArguments, got %v", recoveredErr)
        }
    }()

    job := newRecordingCommand("job:script")

    configuration := NewConfiguration().
        Schedule("job:script", EntryConfig{
            Schedule:  &Schedule{Minute: "0"},
            Command:   []string{"sh", "-c", "/usr/local/bin/app job:script"},
            Arguments: []string{"--format=json"},
        })

    NewRunnerCommand(configuration, RunnerConfig{Commands: []clicontract.Command{job}})
}

func TestRunnerCommand_MultiInstanceEntryPanicsAtConstruction(t *testing.T) {
    defer func() {
        recovered := recover()
        if nil == recovered {
            t.Fatal("expected a panic for an entry with more than one instance")
        }

        recoveredErr, isError := recovered.(error)
        if false == isError {
            t.Fatalf("expected the panic value to be an error, got %T", recovered)
        }

        if false == errors.Is(recoveredErr, ErrUnsupportedRunnerEntry) {
            t.Fatalf("expected ErrUnsupportedRunnerEntry, got %v", recoveredErr)
        }
    }()

    job := newRecordingCommand("job:top")

    configuration := NewConfiguration().
        Schedule("job:top", EntryConfig{
            Schedule:  &Schedule{Minute: "0"},
            Instances: bound.Of(3),
        })

    NewRunnerCommand(configuration, RunnerConfig{Commands: []clicontract.Command{job}})
}

func TestRunnerCommand_UnknownDialectPanicsAtConstruction(t *testing.T) {
    defer func() {
        recovered := recover()
        if nil == recovered {
            t.Fatal("expected a panic for an unknown runner dialect")
        }

        recoveredErr, isError := recovered.(error)
        if false == isError {
            t.Fatalf("expected the panic value to be an error, got %T", recovered)
        }

        if false == errors.Is(recoveredErr, ErrUnknownRunnerDialect) {
            t.Fatalf("expected ErrUnknownRunnerDialect, got %v", recoveredErr)
        }
    }()

    job := newRecordingCommand("job:top")

    configuration := NewConfiguration().
        Schedule("job:top", EntryConfig{Schedule: &Schedule{Minute: "0"}})

    NewRunnerCommand(configuration, RunnerConfig{Dialect: RunnerDialect("solaris"), Commands: []clicontract.Command{job}})
}

func TestRunnerCommand_DialectReachesTheEntryMatchers(t *testing.T) {
    at := time.Date(2026, time.July, 20, 0, 0, 0, 0, time.UTC)
    if time.Monday != at.Weekday() {
        t.Fatalf("expected 2026-07-20 to be a Monday, got a %s", at.Weekday())
    }

    cases := []struct {
        name             string
        dialect          RunnerDialect
        expectedRunCount int
    }{
        {name: "zero-value default keeps the crontab and rule", dialect: "", expectedRunCount: 0},
        {name: "named crontab dialect keeps the and rule", dialect: RunnerDialectCrontab, expectedRunCount: 0},
        {name: "kubernetes dialect applies the or rule", dialect: RunnerDialectKubernetes, expectedRunCount: 1},
    }

    for _, testCase := range cases {
        t.Run(testCase.name, func(t *testing.T) {
            job := newRecordingCommand("job:odd-mondays")

            configuration := NewConfiguration().
                Schedule("job:odd-mondays", EntryConfig{
                    Schedule: &Schedule{Minute: "0", Hour: "0", DayOfMonth: "*/2", DayOfWeek: "1"},
                })

            runner := NewRunnerCommand(configuration, RunnerConfig{Dialect: testCase.dialect, Commands: []clicontract.Command{job}})

            if runErr := runner.runDue(newRunnerTestRuntime(context.Background()), at); nil != runErr {
                t.Fatalf("unexpected error: %v", runErr)
            }

            if testCase.expectedRunCount != job.runCount {
                t.Fatalf("expected the command to run %d times under the %q dialect, ran %d", testCase.expectedRunCount, testCase.dialect, job.runCount)
            }
        })
    }
}

func driveReconciledSpan(
    t *testing.T,
    spanStart time.Time,
    spanEnd time.Time,
    fixedTimeMatcher *scheduleMatcher,
    wildcardMatcher *scheduleMatcher,
) (int, int) {
    t.Helper()

    previousTarget := spanStart
    fixedTimeRunCount := 0
    wildcardRunCount := 0

    for current := spanStart.Add(time.Minute); false == current.After(spanEnd); current = current.Add(time.Minute) {
        evaluations, nextTarget, note := reconcileWallClock(previousTarget, current, runnerClockJumpResetThresholdRule.Default)
        if "" != note {
            t.Fatalf("unexpected reconciliation note at %v: %s", current, note)
        }

        previousTarget = nextTarget

        for _, evaluation := range evaluations {
            if true == evaluation.runFixedTime && true == fixedTimeMatcher.Matches(evaluation.at) {
                fixedTimeRunCount++
            }

            if true == evaluation.runWildcard && true == wildcardMatcher.Matches(evaluation.at) {
                wildcardRunCount++
            }
        }
    }

    return fixedTimeRunCount, wildcardRunCount
}

func newReconcileTestMatchers(t *testing.T) (*scheduleMatcher, *scheduleMatcher) {
    t.Helper()

    fixedTimeMatcher, fixedTimeErr := newScheduleMatcher(&Schedule{Minute: "30", Hour: "3"}, RunnerDialectCrontab)
    if nil != fixedTimeErr {
        t.Fatalf("unexpected fixed-time matcher error: %v", fixedTimeErr)
    }

    wildcardMatcher, wildcardErr := newScheduleMatcher(nil, RunnerDialectCrontab)
    if nil != wildcardErr {
        t.Fatalf("unexpected wildcard matcher error: %v", wildcardErr)
    }

    return fixedTimeMatcher, wildcardMatcher
}

func TestReconcileWallClock_OneMinuteAdvanceEvaluatesBothClasses(t *testing.T) {
    previousTarget := time.Date(2026, time.July, 15, 9, 29, 0, 0, time.UTC)
    current := time.Date(2026, time.July, 15, 9, 30, 0, 500_000_000, time.UTC)

    evaluations, nextTarget, note := reconcileWallClock(previousTarget, current, runnerClockJumpResetThresholdRule.Default)

    if "" != note {
        t.Fatalf("unexpected note: %s", note)
    }

    if 1 != len(evaluations) {
        t.Fatalf("expected one evaluation, got %d", len(evaluations))
    }

    if false == evaluations[0].runFixedTime || false == evaluations[0].runWildcard {
        t.Fatalf("expected both classes to run, got %+v", evaluations[0])
    }

    if 30 != evaluations[0].at.Minute() || 9 != evaluations[0].at.Hour() {
        t.Fatalf("expected the evaluation to render 09:30, got %v", evaluations[0].at)
    }

    if wallMinuteIndex(nextTarget) != wallMinuteIndex(current.Truncate(time.Minute)) {
        t.Fatalf("expected the chain to advance to the current minute, got %v", nextTarget)
    }
}

func TestReconcileWallClock_SmallForwardJumpCatchesUpFixedTimeMinutesOnce(t *testing.T) {
    previousTarget := time.Date(2026, time.July, 15, 9, 0, 0, 0, time.UTC)
    current := time.Date(2026, time.July, 15, 9, 11, 0, 0, time.UTC)

    evaluations, nextTarget, note := reconcileWallClock(previousTarget, current, runnerClockJumpResetThresholdRule.Default)

    if "" != note {
        t.Fatalf("unexpected note: %s", note)
    }

    wildcardMinutes := make([]int, 0)
    fixedTimeMinutes := make([]int, 0)

    for _, evaluation := range evaluations {
        if true == evaluation.runWildcard {
            wildcardMinutes = append(wildcardMinutes, evaluation.at.Minute())
        }

        if true == evaluation.runFixedTime {
            fixedTimeMinutes = append(fixedTimeMinutes, evaluation.at.Minute())
        }
    }

    if 1 != len(wildcardMinutes) || 11 != wildcardMinutes[0] {
        t.Fatalf("expected wildcard entries to resume at the current minute only, got %v", wildcardMinutes)
    }

    if 11 != len(fixedTimeMinutes) {
        t.Fatalf("expected fixed-time entries to catch up on each skipped minute plus the current one, got %v", fixedTimeMinutes)
    }

    for offset, minuteValue := range fixedTimeMinutes {
        if offset+1 != minuteValue {
            t.Fatalf("expected the fixed-time catch-up to walk minutes 1..11 in order, got %v", fixedTimeMinutes)
        }
    }

    if wallMinuteIndex(nextTarget) != wallMinuteIndex(current) {
        t.Fatalf("expected the chain to re-anchor at the current minute, got %v", nextTarget)
    }
}

func TestReconcileWallClock_BackwardJumpRunsWildcardOnlyAndKeepsTheAnchor(t *testing.T) {
    previousTarget := time.Date(2026, time.July, 15, 9, 30, 0, 0, time.UTC)

    for _, current := range []time.Time{
        time.Date(2026, time.July, 15, 9, 15, 0, 0, time.UTC),
        time.Date(2026, time.July, 15, 9, 30, 30, 0, time.UTC),
    } {
        evaluations, nextTarget, note := reconcileWallClock(previousTarget, current, runnerClockJumpResetThresholdRule.Default)

        if "" != note {
            t.Fatalf("unexpected note: %s", note)
        }

        if 1 != len(evaluations) {
            t.Fatalf("expected one evaluation, got %d", len(evaluations))
        }

        if true == evaluations[0].runFixedTime {
            t.Fatalf("expected fixed-time entries to stay suppressed on a backward jump, got %+v", evaluations[0])
        }

        if false == evaluations[0].runWildcard {
            t.Fatalf("expected wildcard entries to keep running on a backward jump, got %+v", evaluations[0])
        }

        if evaluations[0].at.Minute() != current.Minute() {
            t.Fatalf("expected the wildcard evaluation at the current minute, got %v", evaluations[0].at)
        }

        if false == nextTarget.Equal(previousTarget) {
            t.Fatalf("expected the anchor to stay in place, got %v", nextTarget)
        }
    }
}

func TestReconcileWallClock_LargeJumpReanchorsWithoutCatchUp(t *testing.T) {
    previousTarget := time.Date(2026, time.July, 15, 9, 0, 0, 0, time.UTC)

    for _, current := range []time.Time{
        time.Date(2026, time.July, 15, 12, 0, 0, 0, time.UTC),
        time.Date(2026, time.July, 15, 14, 30, 0, 0, time.UTC),
        time.Date(2026, time.July, 15, 6, 0, 0, 0, time.UTC),
        time.Date(2026, time.July, 15, 3, 30, 0, 0, time.UTC),
    } {
        evaluations, nextTarget, note := reconcileWallClock(previousTarget, current, runnerClockJumpResetThresholdRule.Default)

        if "" == note {
            t.Fatalf("expected a log note for the clock reset at %v", current)
        }

        if 1 != len(evaluations) {
            t.Fatalf("expected the reset to evaluate only the current minute, got %d evaluations", len(evaluations))
        }

        if false == evaluations[0].runFixedTime || false == evaluations[0].runWildcard {
            t.Fatalf("expected both classes to resume at the current minute, got %+v", evaluations[0])
        }

        if wallMinuteIndex(nextTarget) != wallMinuteIndex(current) {
            t.Fatalf("expected the chain to re-anchor at the current minute, got %v", nextTarget)
        }
    }
}

func TestReconcileWallClock_SpringForwardRunsAFixedTimeEntryExactlyOnce(t *testing.T) {
    bucharest, locationErr := time.LoadLocation("Europe/Bucharest")
    if nil != locationErr {
        t.Fatalf("unexpected location error: %v", locationErr)
    }

    fixedTimeMatcher, wildcardMatcher := newReconcileTestMatchers(t)

    spanStart := time.Date(2026, time.March, 29, 0, 0, 0, 0, bucharest)
    spanEnd := time.Date(2026, time.March, 30, 0, 0, 0, 0, bucharest)

    absoluteMinutes := int(spanEnd.Sub(spanStart) / time.Minute)
    if 1380 != absoluteMinutes {
        t.Fatalf("expected the spring-forward day to span 1380 absolute minutes, got %d", absoluteMinutes)
    }

    fixedTimeRunCount, wildcardRunCount := driveReconciledSpan(t, spanStart, spanEnd, fixedTimeMatcher, wildcardMatcher)

    if 1 != fixedTimeRunCount {
        t.Fatalf("expected the 30 3 * * * entry to run exactly once across the spring-forward day, ran %d", fixedTimeRunCount)
    }

    if absoluteMinutes != wildcardRunCount {
        t.Fatalf("expected the wildcard entry to run once per absolute minute (%d), ran %d", absoluteMinutes, wildcardRunCount)
    }
}

func TestReconcileWallClock_FallBackRunsAFixedTimeEntryExactlyOnce(t *testing.T) {
    bucharest, locationErr := time.LoadLocation("Europe/Bucharest")
    if nil != locationErr {
        t.Fatalf("unexpected location error: %v", locationErr)
    }

    fixedTimeMatcher, wildcardMatcher := newReconcileTestMatchers(t)

    spanStart := time.Date(2026, time.October, 25, 0, 0, 0, 0, bucharest)
    spanEnd := time.Date(2026, time.October, 26, 0, 0, 0, 0, bucharest)

    absoluteMinutes := int(spanEnd.Sub(spanStart) / time.Minute)
    if 1500 != absoluteMinutes {
        t.Fatalf("expected the fall-back day to span 1500 absolute minutes, got %d", absoluteMinutes)
    }

    fixedTimeRunCount, wildcardRunCount := driveReconciledSpan(t, spanStart, spanEnd, fixedTimeMatcher, wildcardMatcher)

    if 1 != fixedTimeRunCount {
        t.Fatalf("expected the 30 3 * * * entry to run exactly once across the fall-back day, ran %d", fixedTimeRunCount)
    }

    if absoluteMinutes != wildcardRunCount {
        t.Fatalf("expected the wildcard entry to run once per absolute minute (%d), ran %d", absoluteMinutes, wildcardRunCount)
    }
}

func TestReconcileWallClock_PlainDayRunsEveryMinuteExactlyOnce(t *testing.T) {
    bucharest, locationErr := time.LoadLocation("Europe/Bucharest")
    if nil != locationErr {
        t.Fatalf("unexpected location error: %v", locationErr)
    }

    fixedTimeMatcher, wildcardMatcher := newReconcileTestMatchers(t)

    spanStart := time.Date(2026, time.July, 15, 0, 0, 0, 0, bucharest)
    spanEnd := time.Date(2026, time.July, 16, 0, 0, 0, 0, bucharest)

    fixedTimeRunCount, wildcardRunCount := driveReconciledSpan(t, spanStart, spanEnd, fixedTimeMatcher, wildcardMatcher)

    if 1 != fixedTimeRunCount {
        t.Fatalf("expected the 30 3 * * * entry to run exactly once on a plain day, ran %d", fixedTimeRunCount)
    }

    if 1440 != wildcardRunCount {
        t.Fatalf("expected the wildcard entry to run 1440 times on a plain day, ran %d", wildcardRunCount)
    }
}

type exitCoderCommand struct {
    commandName string
}

func (instance *exitCoderCommand) Name() string {
    return instance.commandName
}

func (instance *exitCoderCommand) Description() string {
    return "exit coder command"
}

func (instance *exitCoderCommand) Flags() []clicontract.Flag {
    return nil
}

func (instance *exitCoderCommand) Run(runtimeInstance containercontract.Runtime, commandContext *clicontract.CommandContext) error {
    return exception.NewExitError(3, exception.NewError("the job failed with an exit code", nil, nil))
}

func TestRunnerCommand_ExitCoderErrorIsReturnedInsteadOfExitingTheScheduler(t *testing.T) {
    exiting := &exitCoderCommand{commandName: "job:exiting"}
    healthy := newRecordingCommand("job:healthy")

    configuration := NewConfiguration().
        Schedule("job:exiting", EntryConfig{Schedule: &Schedule{Minute: "0"}}).
        Schedule("job:healthy", EntryConfig{Schedule: &Schedule{Minute: "0"}})

    runner := NewRunnerCommand(configuration, RunnerConfig{Commands: []clicontract.Command{exiting, healthy}})

    at := time.Date(2026, time.July, 15, 9, 0, 0, 0, time.UTC)
    runErr := runner.runDue(newRunnerTestRuntime(context.Background()), at)
    if nil == runErr {
        t.Fatal("expected the exit-coded failure to surface as an aggregate error")
    }

    aggregate, isExceptionError := runErr.(*exception.Error)
    if false == isExceptionError {
        t.Fatalf("expected an exception error from runDue, got %T", runErr)
    }

    if false == strings.Contains(fmt.Sprintf("%v", aggregate.Context()["commands"]), "job:exiting") {
        t.Fatalf("expected the exit-coded command to be aggregated as failed, got %v", aggregate.Context()["commands"])
    }

    if 1 != healthy.runCount {
        t.Fatalf("expected the healthy command to still run, ran %d", healthy.runCount)
    }
}

func TestRunnerCommand_DuplicateCommandNamePanicsAtConstruction(t *testing.T) {
    defer func() {
        recovered := recover()
        if nil == recovered {
            t.Fatal("expected a panic for two runner commands sharing one name")
        }

        recoveredErr, isError := recovered.(error)
        if false == isError {
            t.Fatalf("expected the panic value to be an error, got %T", recovered)
        }

        if false == errors.Is(recoveredErr, ErrDuplicateRunnerCommand) {
            t.Fatalf("expected ErrDuplicateRunnerCommand, got %v", recoveredErr)
        }
    }()

    configuration := NewConfiguration().
        Schedule("job:top", EntryConfig{Schedule: &Schedule{Minute: "0"}})

    NewRunnerCommand(configuration, RunnerConfig{Commands: []clicontract.Command{newRecordingCommand("job:top"), newRecordingCommand("job:top")}})
}

func TestRunnerCommand_AnAdmittedUserEntryRunsAsTheProcessUser(t *testing.T) {
    job := newRecordingCommand("job:user")

    configuration := NewConfiguration().
        Schedule("job:user", EntryConfig{Schedule: &Schedule{Minute: "0"}, User: "app"})

    runner := NewRunnerCommand(configuration, RunnerConfig{Commands: []clicontract.Command{job}, EntryUserIgnored: true})

    at := time.Date(2026, time.July, 15, 9, 0, 0, 0, time.UTC)
    if runErr := runner.runDue(newRunnerTestRuntime(context.Background()), at); nil != runErr {
        t.Fatalf("unexpected error: %v", runErr)
    }

    if 1 != job.runCount {
        t.Fatalf("expected the user-carrying entry to run as the process user, ran %d", job.runCount)
    }
}

func TestRunnerCommand_LoopAnchorsAndArmsFromOneClockRead(t *testing.T) {
    ran := make(chan struct{}, 1)
    job := &signalingCommand{commandName: "job:boundary", ran: ran}

    configuration := NewConfiguration().
        Schedule("job:boundary", EntryConfig{Schedule: &Schedule{Minute: "30"}})

    runner := NewRunnerCommand(configuration, RunnerConfig{Commands: []clicontract.Command{job}})

    boundaryMinute := time.Date(2026, time.July, 15, 9, 30, 0, 0, time.UTC)

    var nowCallCount atomic.Int32
    runner.now = func() time.Time {
        if 1 == nowCallCount.Add(1) {
            return boundaryMinute.Add(-10 * time.Millisecond)
        }

        return boundaryMinute.Add(100 * time.Millisecond)
    }

    ctx, cancel := context.WithCancel(context.Background())
    defer cancel()

    finished := make(chan error, 1)
    go func() {
        finished <- runner.runLoop(newRunnerTestRuntime(ctx), runner.location, nil)
    }()

    select {
    case <-ran:
    case <-time.After(2 * time.Second):
        t.Fatal("expected the first wake to evaluate the boundary minute the anchor was derived from")
    }

    cancel()

    select {
    case <-finished:
    case <-time.After(3 * time.Second):
        t.Fatal("runner loop ignored the cancelled context")
    }
}

type countingCommand struct {
    commandName string
    runCount    atomic.Int32
    ran         chan struct{}
}

func (instance *countingCommand) Name() string {
    return instance.commandName
}

func (instance *countingCommand) Description() string {
    return "counting command"
}

func (instance *countingCommand) Flags() []clicontract.Flag {
    return nil
}

func (instance *countingCommand) Run(runtimeInstance containercontract.Runtime, commandContext *clicontract.CommandContext) error {
    instance.runCount.Add(1)

    select {
    case instance.ran <- struct{}{}:
    default:
    }

    return nil
}

func TestRunnerCommand_LoopDoesNotRedispatchTheMinuteItJustDispatched(t *testing.T) {
    ran := make(chan struct{}, 8)
    job := &countingCommand{commandName: "job:every-minute", ran: ran}

    configuration := NewConfiguration().
        Schedule("job:every-minute", EntryConfig{})

    runner := NewRunnerCommand(configuration, RunnerConfig{Commands: []clicontract.Command{job}})

    boundary := time.Date(2026, time.July, 15, 10, 0, 0, 0, time.UTC)

    var nowCallCount atomic.Int32
    runner.now = func() time.Time {
        switch nowCallCount.Add(1) {
        case 1:
            return boundary.Add(-100 * time.Millisecond)
        case 2:
            return boundary.Add(-110 * time.Millisecond)
        }

        return boundary.Add(50 * time.Millisecond)
    }

    ctx, cancel := context.WithCancel(context.Background())
    defer cancel()

    finished := make(chan error, 1)
    go func() {
        finished <- runner.runLoop(newRunnerTestRuntime(ctx), runner.location, nil)
    }()

    select {
    case <-ran:
    case <-time.After(3 * time.Second):
        t.Fatal("expected the wildcard entry to run for the armed minute")
    }

    select {
    case <-ran:
        t.Fatal("expected the re-armed wake at the already-dispatched minute to be skipped, not to run the entry a second time")
    case <-time.After(500 * time.Millisecond):
    }

    cancel()

    select {
    case <-finished:
    case <-time.After(3 * time.Second):
        t.Fatal("runner loop ignored the cancelled context")
    }

    if 1 != job.runCount.Load() {
        t.Fatalf("expected the wildcard entry to run exactly once for the repeated wall minute, ran %d", job.runCount.Load())
    }
}

func TestRunnerCommand_LoopSuppressesAFixedTimeEntryAcrossTheFallBackRepeat(t *testing.T) {
    bucharest, locationErr := time.LoadLocation("Europe/Bucharest")
    if nil != locationErr {
        t.Fatalf("unexpected location error: %v", locationErr)
    }

    fixedRan := make(chan struct{}, 16)
    fixedJob := &countingCommand{commandName: "job:fixed", ran: fixedRan}

    wildcardRan := make(chan struct{}, 16)
    wildcardJob := &countingCommand{commandName: "job:wildcard", ran: wildcardRan}

    configuration := NewConfiguration().
        Schedule("job:fixed", EntryConfig{Schedule: &Schedule{Minute: "30", Hour: "3"}}).
        Schedule("job:wildcard", EntryConfig{})

    runner := NewRunnerCommand(configuration, RunnerConfig{Commands: []clicontract.Command{fixedJob, wildcardJob}})

    firstPass := time.Date(2026, time.October, 25, 2, 30, 0, 0, bucharest).Add(time.Hour)
    if 3 != firstPass.Hour() || 30 != firstPass.Minute() {
        t.Fatalf("expected the first pass to render 03:30 EEST, got %v", firstPass)
    }
    wakes := []time.Time{
        firstPass.Add(-10 * time.Millisecond),
        firstPass.Add(30*time.Minute - 10*time.Millisecond),
        firstPass.Add(60*time.Minute - 10*time.Millisecond),
    }

    var nowCallCount atomic.Int32
    runner.now = func() time.Time {
        callIndex := int(nowCallCount.Add(1))
        if callIndex <= len(wakes) {
            return wakes[callIndex-1]
        }

        return firstPass.Add(60*time.Minute + 100*time.Millisecond)
    }

    ctx, cancel := context.WithCancel(context.Background())
    defer cancel()

    finished := make(chan error, 1)
    go func() {
        finished <- runner.runLoop(newRunnerTestRuntime(ctx), runner.location, nil)
    }()

    for wildcardWake := 0; wildcardWake < 3; wildcardWake++ {
        select {
        case <-wildcardRan:
        case <-time.After(3 * time.Second):
            t.Fatalf("expected the wildcard entry to follow wake %d", wildcardWake+1)
        }
    }

    cancel()

    select {
    case <-finished:
    case <-time.After(3 * time.Second):
        t.Fatal("runner loop ignored the cancelled context")
    }

    if 1 != fixedJob.runCount.Load() {
        t.Fatalf("expected the 03:30 fixed-time entry to run exactly once across the fall-back repeat, ran %d", fixedJob.runCount.Load())
    }

    if 3 != wildcardJob.runCount.Load() {
        t.Fatalf("expected the wildcard entry to run on every wake, ran %d", wildcardJob.runCount.Load())
    }
}

func TestRunnerCommand_LoopStopsOnContextCancellation(t *testing.T) {
    job := newRecordingCommand("job:top")

    configuration := NewConfiguration().
        Schedule("job:top", EntryConfig{Schedule: &Schedule{Minute: "0"}})

    runner := NewRunnerCommand(configuration, RunnerConfig{Commands: []clicontract.Command{job}})

    ctx, cancel := context.WithCancel(context.Background())
    cancel()

    finished := make(chan error, 1)
    go func() {
        finished <- runner.Run(newRunnerTestRuntime(ctx), parsedContextValues{}.parse())
    }()

    select {
    case runErr := <-finished:
        if nil != runErr {
            t.Fatalf("expected a clean nil on cancellation, got %v", runErr)
        }
    case <-time.After(3 * time.Second):
        t.Fatal("runner loop ignored the cancelled context")
    }
}

type contextWatchingCommand struct {
    commandName string
    started     chan struct{}
}

func newContextWatchingCommand(name string) *contextWatchingCommand {
    return &contextWatchingCommand{commandName: name, started: make(chan struct{}, 1)}
}

func (instance *contextWatchingCommand) Name() string {
    return instance.commandName
}

func (instance *contextWatchingCommand) Description() string {
    return "context watching command"
}

func (instance *contextWatchingCommand) Flags() []clicontract.Flag {
    return nil
}

func (instance *contextWatchingCommand) Run(runtimeInstance containercontract.Runtime, commandContext *clicontract.CommandContext) error {
    select {
    case instance.started <- struct{}{}:
    default:
    }

    <-runtimeInstance.Context().Done()

    return runtimeInstance.Context().Err()
}

type wedgedCommand struct {
    commandName string
    started     chan struct{}
    release     chan struct{}
    resolveName string
}

func newWedgedCommand(name string) *wedgedCommand {
    return &wedgedCommand{commandName: name, started: make(chan struct{}), release: make(chan struct{})}
}

func (instance *wedgedCommand) Name() string {
    return instance.commandName
}

func (instance *wedgedCommand) Description() string {
    return "wedged command"
}

func (instance *wedgedCommand) Flags() []clicontract.Flag {
    return nil
}

func (instance *wedgedCommand) Run(runtimeInstance containercontract.Runtime, commandContext *clicontract.CommandContext) error {
    if "" != instance.resolveName {
        _ = runtimeInstance.Scope().MustGet(runtimeInstance.Context(), instance.resolveName)
    }

    close(instance.started)

    <-instance.release

    return nil
}

type sleepingCommand struct {
    commandName string
    duration    time.Duration
    completed   atomic.Int64
}

func (instance *sleepingCommand) Name() string {
    return instance.commandName
}

func (instance *sleepingCommand) Description() string {
    return "sleeping command"
}

func (instance *sleepingCommand) Flags() []clicontract.Flag {
    return nil
}

func (instance *sleepingCommand) Run(runtimeInstance containercontract.Runtime, commandContext *clicontract.CommandContext) error {
    time.Sleep(instance.duration)

    instance.completed.Add(1)

    return nil
}

type closeCountingService struct {
    closed *atomic.Int64
}

func (instance *closeCountingService) CloseWithContext(closeContext context.Context) error {
    instance.closed.Add(1)

    return nil
}

const closeCountingServiceName = "test.close.counting"

func newCloseCountingRuntime(closed *atomic.Int64) containercontract.Runtime {
    serviceContainer := container.NewContainer(container.ContainerConfig{})
    serviceContainer.MustRegisterScoped(
        closeCountingServiceName,
        func(resolver containercontract.Resolver) (*closeCountingService, error) {
            return &closeCountingService{closed: closed}, nil
        },
        container.RegisterOptions{},
    )

    return runtime.NewRun(context.Background(), serviceContainer.NewScope())
}

func TestRunnerCommand_EntryTimeoutDefaultsAndOverrides(t *testing.T) {
    configuration := NewConfiguration().
        Schedule("job:default", EntryConfig{Schedule: &Schedule{Minute: "0"}}).
        Schedule("job:custom", EntryConfig{Schedule: &Schedule{Minute: "0"}, Timeout: bound.Of(90 * time.Second)}).
        Schedule("job:unbounded", EntryConfig{Schedule: &Schedule{Minute: "0"}, Timeout: bound.UnlimitedDuration()})

    runner := NewRunnerCommand(
        configuration,
        RunnerConfig{Commands: []clicontract.Command{newRecordingCommand("job:default"), newRecordingCommand("job:custom"), newRecordingCommand("job:unbounded")}},
    )

    expected := []time.Duration{time.Hour, 90 * time.Second, 0}
    for index, want := range expected {
        if want != runner.entries[index].timeout {
            t.Fatalf("entry %d: expected timeout %v, got %v", index, want, runner.entries[index].timeout)
        }
    }
}

func TestRunnerCommand_TimeoutCancelsACommandThatWatchesItsContext(t *testing.T) {
    job := newContextWatchingCommand("job:top")

    configuration := NewConfiguration().
        Schedule("job:top", EntryConfig{Schedule: &Schedule{Minute: "0"}, Timeout: bound.Of(50 * time.Millisecond)})

    runner := NewRunnerCommand(configuration, RunnerConfig{Commands: []clicontract.Command{job}, ShutdownTimeout: bound.Of(2 * time.Second)})

    at := time.Date(2026, time.July, 15, 9, 0, 0, 0, time.UTC)

    started := time.Now()
    invokeErr := runner.invokeRun(newRunnerTestRuntime(context.Background()), runner.entries[0], logging.GenerateProcessId())
    elapsed := time.Since(started)

    if nil == invokeErr {
        t.Fatal("expected the timed-out command to be reported")
    }

    if false == errors.Is(invokeErr, ErrCommandTimeout) {
        t.Fatalf("expected the failure to wrap ErrCommandTimeout, got %v", invokeErr)
    }

    if false == strings.Contains(invokeErr.Error(), "cancelled by its timeout") {
        t.Fatalf("expected the failure to name the timeout as the cause, got %v", invokeErr)
    }

    if elapsed > time.Second {
        t.Fatalf("expected the deadline to cut the command off promptly, took %v", elapsed)
    }

    select {
    case <-job.started:
    default:
        t.Fatal("expected the command to have run")
    }

    if runDueErr := runner.runDue(newRunnerTestRuntime(context.Background()), at); nil == runDueErr {
        t.Fatal("expected the aggregated dispatch to report the timed-out command")
    }
}

func TestRunnerCommand_WedgedCommandIsAbandonedAndItsScopeReleased(t *testing.T) {
    job := newWedgedCommand("job:top")
    defer close(job.release)

    configuration := NewConfiguration().
        Schedule("job:top", EntryConfig{Schedule: &Schedule{Minute: "0"}, Timeout: bound.Of(50 * time.Millisecond)})

    runner := NewRunnerCommand(configuration, RunnerConfig{Commands: []clicontract.Command{job}, ShutdownTimeout: bound.Of(50 * time.Millisecond)})

    var closedScopes atomic.Int64
    job.resolveName = closeCountingServiceName
    runtimeInstance := newCloseCountingRuntime(&closedScopes)

    completed := make(chan error, 1)
    go func() {
        completed <- invokeUnderAFreshRunId(runner, runtimeInstance, runner.entries[0])
    }()

    var invokeErr error
    select {
    case invokeErr = <-completed:
    case <-time.After(5 * time.Second):
        t.Fatal("invoke never returned: a command that ignores its context is not bounded by the deadline")
    }

    if nil == invokeErr {
        t.Fatal("expected the abandoned command to be reported")
    }

    if false == errors.Is(invokeErr, ErrCommandTimeout) {
        t.Fatalf("expected the failure to wrap ErrCommandTimeout, got %v", invokeErr)
    }

    if false == strings.Contains(invokeErr.Error(), "abandoned") {
        t.Fatalf("expected the failure to say the command was abandoned, got %v", invokeErr)
    }

    if 1 != closedScopes.Load() {
        t.Fatalf("expected the child scope to be released on the abandon path, closed %d", closedScopes.Load())
    }

    <-job.started
}

func TestRunnerCommand_UnlimitedTimeoutOptsOutOfTheDeadline(t *testing.T) {
    job := &sleepingCommand{commandName: "job:top", duration: 150 * time.Millisecond}

    configuration := NewConfiguration().
        Schedule("job:top", EntryConfig{Schedule: &Schedule{Minute: "0"}, Timeout: bound.UnlimitedDuration()})

    runner := NewRunnerCommand(configuration, RunnerConfig{Commands: []clicontract.Command{job}, ShutdownTimeout: bound.Of(time.Millisecond)})

    at := time.Date(2026, time.July, 15, 9, 0, 0, 0, time.UTC)
    if runErr := runner.runDue(newRunnerTestRuntime(context.Background()), at); nil != runErr {
        t.Fatalf("expected an opted-out entry to run to completion, got %v", runErr)
    }

    if 1 != job.completed.Load() {
        t.Fatalf("expected the command to complete once, completed %d", job.completed.Load())
    }
}

func TestRunnerCommand_CommandInsideItsTimeoutIsUntouched(t *testing.T) {
    job := &sleepingCommand{commandName: "job:top", duration: 10 * time.Millisecond}

    configuration := NewConfiguration().
        Schedule("job:top", EntryConfig{Schedule: &Schedule{Minute: "0"}, Timeout: bound.Of(5 * time.Second)})

    runner := NewRunnerCommand(configuration, RunnerConfig{Commands: []clicontract.Command{job}})

    at := time.Date(2026, time.July, 15, 9, 0, 0, 0, time.UTC)
    if runErr := runner.runDue(newRunnerTestRuntime(context.Background()), at); nil != runErr {
        t.Fatalf("unexpected error: %v", runErr)
    }

    if 1 != job.completed.Load() {
        t.Fatalf("expected the command to complete once, completed %d", job.completed.Load())
    }
}

func TestResolveEntryTimeout_AnAbsentTimeoutTakesTheRunnersAndAPresentOneBeatsIt(t *testing.T) {
    defaultRunner, defaultRunnerErr := resolveRunnerConfig(RunnerConfig{})
    if nil != defaultRunnerErr {
        t.Fatalf("unexpected error: %v", defaultRunnerErr)
    }

    if timeout, _ := resolveEntryTimeout("job:top", bound.Duration{}, defaultRunner); time.Hour != timeout {
        t.Fatalf("expected an entry naming no timeout to run under the one-hour default, got %v", timeout)
    }

    configuredRunner, configuredRunnerErr := resolveRunnerConfig(RunnerConfig{Timeout: bound.Of(10 * time.Minute)})
    if nil != configuredRunnerErr {
        t.Fatalf("unexpected error: %v", configuredRunnerErr)
    }

    if timeout, _ := resolveEntryTimeout("job:top", bound.Duration{}, configuredRunner); 10*time.Minute != timeout {
        t.Fatalf("expected an entry naming no timeout to run under the runner's, got %v", timeout)
    }

    if timeout, _ := resolveEntryTimeout("job:top", bound.Of(90*time.Minute), configuredRunner); 90*time.Minute != timeout {
        t.Fatalf("expected the entry's own timeout to beat the runner's, got %v", timeout)
    }

    if timeout, _ := resolveEntryTimeout("job:top", bound.UnlimitedDuration(), configuredRunner); 0 != timeout {
        t.Fatalf("expected an unlimited entry timeout to resolve to no deadline, got %v", timeout)
    }

    unlimitedRunner, unlimitedRunnerErr := resolveRunnerConfig(RunnerConfig{Timeout: bound.UnlimitedDuration()})
    if nil != unlimitedRunnerErr {
        t.Fatalf("unexpected error: %v", unlimitedRunnerErr)
    }

    if timeout, _ := resolveEntryTimeout("job:top", bound.Duration{}, unlimitedRunner); 0 != timeout {
        t.Fatalf("expected an entry under an unlimited runner timeout to run with no deadline, got %v", timeout)
    }
}

func TestShutdownTimeoutOf_TakesTheEntrysOwnWindowAndFallsBackToTheRunnersWindow(t *testing.T) {
    runner := NewRunnerCommand(nil, RunnerConfig{ShutdownTimeout: bound.Of(7 * time.Minute)})

    entryWithoutWindow := &scheduledRunEntry{}
    if 7*time.Minute != runner.shutdownTimeoutOf(entryWithoutWindow) {
        t.Fatalf("expected an entry naming no window to take the runner's, got %v", runner.shutdownTimeoutOf(entryWithoutWindow))
    }

    shutdownTimeout, shutdownTimeoutErr := resolveEntryShutdownTimeout("job:top", bound.Of(20*time.Minute))
    if nil != shutdownTimeoutErr {
        t.Fatalf("unexpected error: %v", shutdownTimeoutErr)
    }

    entryWithWindow := &scheduledRunEntry{shutdownTimeout: shutdownTimeout}
    if 20*time.Minute != runner.shutdownTimeoutOf(entryWithWindow) {
        t.Fatalf("expected the entry's own window to be used, got %v", runner.shutdownTimeoutOf(entryWithWindow))
    }

    if 5*time.Minute != NewRunnerCommand(nil, RunnerConfig{}).shutdownTimeoutOf(entryWithoutWindow) {
        t.Fatal("expected a runner naming no window to give five minutes")
    }
}

func TestRunnerCommand_AnEntrysGracefulWindowGovernsWhenItIsAbandoned(t *testing.T) {
    job := newWedgedCommand("job:top")
    defer close(job.release)

    configuration := NewConfiguration().
        Schedule("job:top", EntryConfig{
            Schedule:        &Schedule{Minute: "0"},
            Timeout:         bound.Of(50 * time.Millisecond),
            ShutdownTimeout: bound.Of(50 * time.Millisecond),
        })

    runner := NewRunnerCommand(configuration, RunnerConfig{Commands: []clicontract.Command{job}})

    var closedScopes atomic.Int64
    job.resolveName = closeCountingServiceName
    runtimeInstance := newCloseCountingRuntime(&closedScopes)

    completed := make(chan error, 1)
    go func() {
        completed <- invokeUnderAFreshRunId(runner, runtimeInstance, runner.entries[0])
    }()

    var invokeErr error
    select {
    case invokeErr = <-completed:
    case <-time.After(5 * time.Second):
        t.Fatal("invoke never returned: the entry's own graceful window did not govern the abandon, the runner default did")
    }

    if nil == invokeErr || false == errors.Is(invokeErr, ErrCommandTimeout) {
        t.Fatalf("expected the abandoned command to be reported as a timeout, got %v", invokeErr)
    }

    if 1 != closedScopes.Load() {
        t.Fatalf("expected the child scope to be released on the abandon path, closed %d", closedScopes.Load())
    }
}

func TestAbandonDelayOf_SaturatesInsteadOfWrappingNegative(t *testing.T) {
    saturated := abandonDelayOf(time.Hour, math.MaxInt64)
    if math.MaxInt64 != saturated {
        t.Fatalf("a graceful window written as the largest duration must saturate, got %d", saturated)
    }

    if 0 >= saturated {
        t.Fatalf("a non-positive delay arms a timer that fires at once, killing every run at t=0, got %d", saturated)
    }

    ordinary := abandonDelayOf(time.Minute, 30*time.Second)
    if 90*time.Second != ordinary {
        t.Fatalf("a sum that cannot overflow must be the plain sum, got %s", ordinary)
    }
}

func TestRunnerCommand_AnEntryWhoseWindowsCannotBeSummedStillRunsToCompletion(t *testing.T) {
    job := newRecordingCommand("job:top")

    configuration := NewConfiguration().
        Schedule("job:top", EntryConfig{
            Schedule:        &Schedule{Minute: "0"},
            Timeout:         bound.Of(time.Hour),
            ShutdownTimeout: bound.Of(time.Duration(math.MaxInt64)),
        })

    runner := NewRunnerCommand(configuration, RunnerConfig{Commands: []clicontract.Command{job}})

    completed := make(chan error, 1)
    go func() {
        completed <- invokeUnderAFreshRunId(runner, newRunnerTestRuntime(context.Background()), runner.entries[0])
    }()

    select {
    case invokeErr := <-completed:
        if nil != invokeErr {
            t.Fatalf("the run was cut short by an abandon that should never have been armed: %v", invokeErr)
        }
    case <-time.After(5 * time.Second):
        t.Fatal("invoke never returned")
    }

    if 1 != job.runCount {
        t.Fatalf("expected the command to have run once, ran %d", job.runCount)
    }
}

func TestRunnerCommand_TheAbandonErrorNamesTheWindowTheRunWasActuallyGiven(t *testing.T) {
    job := newWedgedCommand("job:top")
    defer close(job.release)

    configuration := NewConfiguration().
        Schedule("job:top", EntryConfig{
            Schedule:        &Schedule{Minute: "0"},
            Timeout:         bound.Of(20 * time.Millisecond),
            ShutdownTimeout: bound.Of(30 * time.Millisecond),
        })

    runner := NewRunnerCommand(configuration, RunnerConfig{Commands: []clicontract.Command{job}})

    completed := make(chan error, 1)
    go func() {
        completed <- invokeUnderAFreshRunId(runner, newRunnerTestRuntime(context.Background()), runner.entries[0])
    }()

    var invokeErr error
    select {
    case invokeErr = <-completed:
    case <-time.After(5 * time.Second):
        t.Fatal("invoke never returned")
    }

    reported, isReported := invokeErr.(*exception.Error)
    if false == isReported {
        t.Fatalf("expected an exception error, got %T", invokeErr)
    }

    shutdownTimeout := fmt.Sprintf("%v", reported.Context()["shutdownTimeout"])
    if (30 * time.Millisecond).String() != shutdownTimeout {
        t.Fatalf("the abandon must name the window this run was given, not the runner default; got %q", shutdownTimeout)
    }
}

func TestResolveAbandonedRun_ACommandThatAlreadyAnsweredReportsItsOwnOutcome(t *testing.T) {
    runner := &RunnerCommand{shutdownTimeout: runnerShutdownTimeoutRule.Default}
    entry := &scheduledRunEntry{commandName: "job:top", timeout: time.Minute}

    commandErr := errors.New("the command's own failure")
    completed := make(chan error, 1)
    completed <- commandErr

    resolved := runner.resolveAbandonedRun(
        newRunnerTestRuntime(context.Background()),
        entry,
        "test-run-id",
        context.Background(),
        completed,
        abandonedAfterDeadline,
    )

    if false == errors.Is(resolved, commandErr) {
        t.Fatalf("expected the command's own failure, got %v", resolved)
    }

    if true == errors.Is(resolved, ErrCommandTimeout) {
        t.Fatalf("a command that already answered must not be reported abandoned, got %v", resolved)
    }
}

func TestResolveAbandonedRun_ACommandStillRunningIsReportedAbandoned(t *testing.T) {
    runner := &RunnerCommand{shutdownTimeout: runnerShutdownTimeoutRule.Default}
    entry := &scheduledRunEntry{commandName: "job:top", timeout: time.Minute}

    resolved := runner.resolveAbandonedRun(
        newRunnerTestRuntime(context.Background()),
        entry,
        "test-run-id",
        context.Background(),
        make(chan error, 1),
        abandonedAfterDeadline,
    )

    if false == errors.Is(resolved, ErrCommandTimeout) {
        t.Fatalf("expected the abandon to be reported, got %v", resolved)
    }

    if false == strings.Contains(resolved.Error(), "abandoned") {
        t.Fatalf("expected the failure to say the command was abandoned, got %v", resolved)
    }
}

func TestResolveAbandonedRun_ADeadlineExceededAnswerCarriesBothFailures(t *testing.T) {
    runner := &RunnerCommand{shutdownTimeout: runnerShutdownTimeoutRule.Default}
    entry := &scheduledRunEntry{commandName: "job:top", timeout: time.Minute}

    lapsedContext, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
    defer cancel()

    commandErr := errors.New("the command's own failure")
    completed := make(chan error, 1)
    completed <- commandErr

    resolved := runner.resolveAbandonedRun(newRunnerTestRuntime(context.Background()), entry, "test-run-id", lapsedContext, completed, abandonedAfterDeadline)

    if false == errors.Is(resolved, commandErr) || false == errors.Is(resolved, ErrCommandTimeout) {
        t.Fatalf("expected both the timeout and the command's own failure, got %v", resolved)
    }

    if true == strings.Contains(resolved.Error(), "abandoned") {
        t.Fatalf("a command that answered is cancelled, not abandoned, got %v", resolved)
    }
}

type typedNilErrorCommand struct {
    commandName string
}

func (instance *typedNilErrorCommand) Name() string {
    return instance.commandName
}

func (instance *typedNilErrorCommand) Description() string {
    return "typed nil error command"
}

func (instance *typedNilErrorCommand) Flags() []clicontract.Flag {
    return nil
}

func (instance *typedNilErrorCommand) Run(runtimeInstance containercontract.Runtime, commandContext *clicontract.CommandContext) error {
    var failure *exception.Error

    return failure
}

func TestRunnerCommand_InvokeNormalizesATypedNilCommandError(t *testing.T) {
    job := &typedNilErrorCommand{commandName: "job:top"}

    configuration := NewConfiguration().
        Schedule("job:top", EntryConfig{Schedule: &Schedule{Minute: "0"}})

    runner := NewRunnerCommand(configuration, RunnerConfig{Commands: []clicontract.Command{job}})

    invokeErr := runner.invokeRun(newRunnerTestRuntime(context.Background()), runner.entries[0], logging.GenerateProcessId())
    if nil != invokeErr {
        t.Fatalf("expected the typed-nil command error to normalize to success, got %v", invokeErr)
    }
}

type capturingRunnerLogger struct {
    mutex   sync.Mutex
    entries []capturedRunnerRecord
}

type capturedRunnerRecord struct {
    message string
    context map[string]any
}

func (instance *capturingRunnerLogger) Log(level loggingcontract.Level, message string, context loggingcontract.Context) {
    instance.mutex.Lock()
    defer instance.mutex.Unlock()
    instance.entries = append(instance.entries, capturedRunnerRecord{message: message, context: context})
}

func (instance *capturingRunnerLogger) Debug(message string, context loggingcontract.Context) {
    instance.Log(loggingcontract.LevelDebug, message, context)
}

func (instance *capturingRunnerLogger) Info(message string, context loggingcontract.Context) {
    instance.Log(loggingcontract.LevelInfo, message, context)
}

func (instance *capturingRunnerLogger) Warning(message string, context loggingcontract.Context) {
    instance.Log(loggingcontract.LevelWarning, message, context)
}

func (instance *capturingRunnerLogger) Error(message string, context loggingcontract.Context) {
    instance.Log(loggingcontract.LevelError, message, context)
}

func (instance *capturingRunnerLogger) Emergency(message string, context loggingcontract.Context) {
    instance.Log(loggingcontract.LevelEmergency, message, context)
}

func (instance *capturingRunnerLogger) Enabled(level loggingcontract.Level) bool {
    return true
}

func (instance *capturingRunnerLogger) CauseChainDepth() int {
    return 8
}

func (instance *capturingRunnerLogger) recordByMessageProbe(message string) (capturedRunnerRecord, bool) {
    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    for _, entry := range instance.entries {
        if message == entry.message {
            return entry, true
        }
    }

    return capturedRunnerRecord{}, false
}

func (instance *capturingRunnerLogger) recordByContextValue(key string, value string) (capturedRunnerRecord, bool) {
    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    for _, entry := range instance.entries {
        if "cron runner command failed" != entry.message {
            continue
        }

        if value == entry.context[key] {
            return entry, true
        }
    }

    return capturedRunnerRecord{}, false
}

func TestRunnerCommand_DispatchFailureRecordCarriesTheExceptionContext(t *testing.T) {
    panickingJob := &panickingCommand{commandName: "job:panicking"}
    plainJob := &recordingCommand{commandName: "job:plain", runErr: errors.New("plain failure")}

    configuration := NewConfiguration().
        Schedule("job:panicking", EntryConfig{Schedule: &Schedule{Minute: "0"}}).
        Schedule("job:plain", EntryConfig{Schedule: &Schedule{Minute: "0"}})

    runner := NewRunnerCommand(configuration, RunnerConfig{Commands: []clicontract.Command{panickingJob, plainJob}})

    captured := &capturingRunnerLogger{}
    serviceContainer := container.NewContainer(container.ContainerConfig{})
    serviceContainer.MustRegister(
        logging.ServiceLogger,
        func(resolver containercontract.Resolver) (loggingcontract.Logger, error) {
            return captured, nil
        },
        container.RegisterOptions{},
    )
    runtimeInstance := runtime.NewRun(context.Background(), serviceContainer.NewScope())

    at := time.Date(2026, time.July, 15, 9, 0, 0, 0, time.UTC)
    if runErr := runner.runDue(runtimeInstance, at); nil == runErr {
        t.Fatal("expected the panicking job to fail the run")
    }

    panickingRecord, panickingFound := captured.recordByContextValue("commandName", "job:panicking")
    if false == panickingFound {
        t.Fatal("expected a failure record naming the panicking job")
    }

    if _, hasPanicValue := panickingRecord.context["panicValue"]; false == hasPanicValue {
        t.Fatalf("expected the record to carry the panic value from the failure's exception context, got keys %v", panickingRecord.context)
    }

    if _, plainFound := captured.recordByContextValue("commandName", "job:plain"); false == plainFound {
        t.Fatal("expected the plain failure's record to name its command through the dispatch site's own context")
    }
}

func TestRunnerCommand_OnceAggregateCarriesTheFailuresAsCause(t *testing.T) {
    sentinel := errors.New("job failure sentinel")
    job := &recordingCommand{commandName: "job:top", runErr: sentinel}

    configuration := NewConfiguration().
        Schedule("job:top", EntryConfig{Schedule: &Schedule{Minute: "0"}})

    runner := NewRunnerCommand(configuration, RunnerConfig{Commands: []clicontract.Command{job}})

    at := time.Date(2026, time.July, 15, 9, 0, 0, 0, time.UTC)
    runErr := runner.runDue(newRunnerTestRuntime(context.Background()), at)
    if nil == runErr {
        t.Fatal("expected the failing job to fail the run")
    }

    if false == errors.Is(runErr, sentinel) {
        t.Fatalf("expected the aggregate to carry the command's own failure as its cause, got %v", runErr)
    }
}

func TestRunnerCommand_DestinationFileEntryPanicsAtConstruction(t *testing.T) {
    defer func() {
        recovered := recover()
        if nil == recovered {
            t.Fatal("expected a panic for an entry routed to another crontab file")
        }

        recoveredErr, isError := recovered.(error)
        if false == isError {
            t.Fatalf("expected the panic value to be an error, got %T", recovered)
        }

        if false == errors.Is(recoveredErr, ErrUnsupportedRunnerEntry) {
            t.Fatalf("expected ErrUnsupportedRunnerEntry, got %v", recoveredErr)
        }
    }()

    job := newRecordingCommand("job:routed")

    configuration := NewConfiguration().
        Schedule("job:routed", EntryConfig{
            Schedule:        &Schedule{Minute: "0"},
            DestinationFile: "other.crontab",
        })

    NewRunnerCommand(configuration, RunnerConfig{Commands: []clicontract.Command{job}})
}

func TestRunnerCommand_AnEntryUserIsRefusedAtConstructionUnlessEntryUserIgnored(t *testing.T) {
    configuration := NewConfiguration().
        Schedule("job:as-user", EntryConfig{
            Schedule: &Schedule{Minute: "0"},
            User:     "www-data",
        })

    func() {
        defer func() {
            recoveredErr, isError := recover().(error)
            var exceptionErr *exception.Error
            if false == isError || false == errors.Is(recoveredErr, ErrUnsupportedRunnerEntry) || false == errors.As(recoveredErr, &exceptionErr) {
                t.Fatalf("expected ErrUnsupportedRunnerEntry, got %v", recoveredErr)
            }

            context := exceptionErr.Context()
            if "job:as-user" != context["commandName"] || "www-data" != context["user"] || "RunnerConfig.EntryUserIgnored" != context["door"] {
                t.Fatalf("expected the refusal to name the command, the user and the door, got %v", context)
            }
        }()

        NewRunnerCommand(configuration, RunnerConfig{Commands: []clicontract.Command{newRecordingCommand("job:as-user")}})
    }()

    if runner := NewRunnerCommand(configuration, RunnerConfig{Commands: []clicontract.Command{newRecordingCommand("job:as-user")}, EntryUserIgnored: true}); 1 != len(runner.entries) {
        t.Fatalf("expected the door to admit the entry, got %d entries", len(runner.entries))
    }
}

type identityProbeCommand struct {
    commandName     string
    observedRunId   string
    processResolved bool
}

func (instance *identityProbeCommand) Name() string {
    return instance.commandName
}

func (instance *identityProbeCommand) Description() string {
    return "identity probe command"
}

func (instance *identityProbeCommand) Flags() []clicontract.Flag {
    return nil
}

func (instance *identityProbeCommand) Run(runtimeInstance containercontract.Runtime, commandContext *clicontract.CommandContext) error {
    logging.LoggerFromRuntime(runtimeInstance).Info("job line", nil)

    processContext, processContextErr := application.ProcessContextFromRuntime(runtimeInstance)
    if nil == processContextErr && nil != processContext {
        instance.processResolved = true
        instance.observedRunId = processContext.ProcessId()
    }

    return nil
}

func TestRunnerCommand_InvokeInstallsThePerRunIdentity(t *testing.T) {
    job := &identityProbeCommand{commandName: "job:identity"}

    configuration := NewConfiguration().
        Schedule("job:identity", EntryConfig{Schedule: &Schedule{Minute: "0"}})

    runner := NewRunnerCommand(configuration, RunnerConfig{Commands: []clicontract.Command{job}})

    captured := &capturingRunnerLogger{}
    serviceContainer := container.NewContainer(container.ContainerConfig{})
    serviceContainer.MustRegister(
        logging.ServiceLogger,
        func(resolver containercontract.Resolver) (loggingcontract.Logger, error) {
            return captured, nil
        },
        container.RegisterOptions{},
    )

    parentScope := serviceContainer.NewScope()
    defer func() {
        _ = parentScope.CloseWithContext(context.Background())
    }()
    parentScope.MustOverrideProtectedInstance(
        logging.ServiceLogger,
        logging.NewProcessLogger(captured, "proc-1", "processId"),
        container.OverrideOptions{},
    )
    parentScope.MustOverrideProtectedInstance(
        application.ServiceProcessContext,
        application.NewProcessContext("proc-1", time.Now()),
        container.OverrideOptions{},
    )

    runtimeInstance := runtime.NewRun(context.Background(), parentScope)

    if invokeErr := runner.invokeRun(runtimeInstance, runner.entries[0], logging.GenerateProcessId()); nil != invokeErr {
        t.Fatalf("invoke: %v", invokeErr)
    }

    if false == job.processResolved {
        t.Fatal("expected the job to resolve a ProcessContext through the documented console door")
    }

    if "proc-1" == job.observedRunId || "" == job.observedRunId {
        t.Fatalf("expected a fresh per-run id, got %q", job.observedRunId)
    }

    record, found := captured.recordByMessageProbe("job line")
    if false == found {
        t.Fatal("expected the job's record to be captured")
    }

    if "proc-1" != record.context["processId"] {
        t.Fatalf("expected the job's record to keep the runner's processId, got %v", record.context["processId"])
    }

    if job.observedRunId != record.context["cronRunId"] {
        t.Fatalf("expected the job's record to carry the run's id, got %v", record.context["cronRunId"])
    }
}

func TestRunnerCommand_CarriesTheStandardFlags(t *testing.T) {
    runner := NewRunnerCommand(NewConfiguration(), RunnerConfig{})

    declared := map[string]bool{}
    for _, flag := range runner.Flags() {
        declared[flag.Names()[0]] = true
    }

    for _, standardFlag := range output.StandardFlags() {
        standardFlagName := standardFlag.Names()[0]
        if false == declared[standardFlagName] {
            t.Fatalf("expected the standard flag %q to be declared", standardFlagName)
        }
    }

    for _, ownFlag := range []string{OnceFlagName, ReportIdleFlagName} {
        if false == declared[ownFlag] {
            t.Fatalf("expected the runner's own flag %q to be declared", ownFlag)
        }
    }
}

func invokeUnderAFreshRunId(runner *RunnerCommand, runtimeInstance containercontract.Runtime, entry *scheduledRunEntry) error {
    return runner.invokeRun(runtimeInstance, entry, logging.GenerateProcessId())
}

func TestIsShutdownCancellation_OnlyTheParentsCancellationQualifies(t *testing.T) {
    cancelledContext, cancel := context.WithCancel(context.Background())
    cancel()
    cancelledRuntime := newRunnerTestRuntime(cancelledContext)
    liveRuntime := newRunnerTestRuntime(context.Background())

    if false == isShutdownCancellation(cancelledRuntime, context.Canceled) {
        t.Fatal("expected the parent's cancellation to classify as the shutdown reaching the run")
    }

    if true == isShutdownCancellation(liveRuntime, context.Canceled) {
        t.Fatal("expected a cancellation under a live runner to stay a failure")
    }

    if true == isShutdownCancellation(cancelledRuntime, context.DeadlineExceeded) {
        t.Fatal("expected the entry's own deadline to stay a failure under shutdown")
    }

    if true == isShutdownCancellation(cancelledRuntime, errors.Join(context.DeadlineExceeded, context.Canceled)) {
        t.Fatal("expected a deadline-cut run to stay a failure even when the shutdown's cancellation rides the same join")
    }

    if true == isShutdownCancellation(cancelledRuntime, errors.New("job broke")) {
        t.Fatal("expected an ordinary failure to stay one under shutdown")
    }
}

func TestRunnerCommand_APanickingJobKeepsItsCauseAndItsStack(t *testing.T) {
    rootCause := errors.New("dial tcp 10.0.0.7:5432: connect: connection refused")

    job := &idiomaticPanickingCommand{
        commandName: "job:panicking",
        panicValue: exception.NewError(
            "config parameter is not defined",
            exceptioncontract.Context{"parameterName": "app.report.recipient"},
            rootCause,
        ),
    }

    configuration := NewConfiguration().
        Schedule("job:panicking", EntryConfig{Schedule: &Schedule{Minute: "0"}})

    runner := NewRunnerCommand(configuration, RunnerConfig{Commands: []clicontract.Command{job}})

    captured := &capturingRunnerLogger{}
    serviceContainer := container.NewContainer(container.ContainerConfig{})
    serviceContainer.MustRegister(
        logging.ServiceLogger,
        func(resolver containercontract.Resolver) (loggingcontract.Logger, error) {
            return captured, nil
        },
        container.RegisterOptions{},
    )
    runtimeInstance := runtime.NewRun(context.Background(), serviceContainer.NewScope())

    at := time.Date(2026, time.July, 15, 9, 0, 0, 0, time.UTC)

    runErr := runner.runDue(runtimeInstance, at)
    if nil == runErr {
        t.Fatal("expected the panicking job to fail the run")
    }

    if false == errors.Is(runErr, rootCause) {
        t.Fatalf("expected the cause chain of the panicking error to survive, got %v", runErr)
    }

    record, found := captured.recordByContextValue("commandName", "job:panicking")
    if false == found {
        t.Fatal("expected a failure record naming the panicking job")
    }

    stack, hasStack := record.context["panicStack"]
    if false == hasStack {
        t.Fatalf("expected the record to carry the stack of the panicking job, got keys %v", record.context)
    }

    stackText, isString := stack.(string)
    if false == isString || false == strings.Contains(stackText, "runScheduledCommand") {
        t.Fatalf("expected the stack of the goroutine that raised the panic, got %v", stack)
    }
}

func TestRunnerCommand_ATypedNilPanicValueIsNotHandedOnAsACause(t *testing.T) {
    var typedNil *exception.Error

    job := &idiomaticPanickingCommand{commandName: "job:panicking", panicValue: typedNil}

    configuration := NewConfiguration().
        Schedule("job:panicking", EntryConfig{Schedule: &Schedule{Minute: "0"}})

    runner := NewRunnerCommand(configuration, RunnerConfig{Commands: []clicontract.Command{job}})

    captured := &capturingRunnerLogger{}
    serviceContainer := container.NewContainer(container.ContainerConfig{})
    serviceContainer.MustRegister(
        logging.ServiceLogger,
        func(resolver containercontract.Resolver) (loggingcontract.Logger, error) {
            return captured, nil
        },
        container.RegisterOptions{},
    )
    runtimeInstance := runtime.NewRun(context.Background(), serviceContainer.NewScope())

    at := time.Date(2026, time.July, 15, 9, 0, 0, 0, time.UTC)

    runErr := runner.runDue(runtimeInstance, at)
    if nil == runErr {
        t.Fatal("expected the panicking job to fail the run")
    }

    if _, found := captured.recordByContextValue("commandName", "job:panicking"); false == found {
        t.Fatal("expected the failure record to be written rather than lost to a second panic")
    }
}

type idiomaticPanickingCommand struct {
    commandName string
    panicValue  any
}

func (instance *idiomaticPanickingCommand) Name() string {
    return instance.commandName
}

func (instance *idiomaticPanickingCommand) Description() string {
    return "idiomatic panicking command"
}

func (instance *idiomaticPanickingCommand) Flags() []clicontract.Flag {
    return nil
}

func (instance *idiomaticPanickingCommand) Run(runtimeInstance containercontract.Runtime, commandContext *clicontract.CommandContext) error {
    panic(instance.panicValue)
}

func (instance *capturingRunnerLogger) outputRecordFor(commandName string) (capturedRunnerRecord, bool) {
    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    for _, entry := range instance.entries {
        if "cron: scheduled command output" != entry.message {
            continue
        }

        if commandName == entry.context["commandName"] {
            return entry, true
        }
    }

    return capturedRunnerRecord{}, false
}

type outputWritingProbeCommand struct {
    commandName    string
    observedFormat string
    output         string
}

func (instance *outputWritingProbeCommand) Name() string {
    return instance.commandName
}

func (instance *outputWritingProbeCommand) Description() string {
    return "a job that writes its own report and reads its own posture"
}

func (instance *outputWritingProbeCommand) Flags() []clicontract.Flag {
    return output.StandardFlags()
}

func (instance *outputWritingProbeCommand) Run(runtimeInstance containercontract.Runtime, commandContext *clicontract.CommandContext) error {
    option, normalizeOptionErr := output.NormalizeOptions(output.ParseOptionsFromCommand(commandContext))
    if nil != normalizeOptionErr {
        return normalizeOptionErr
    }

    instance.observedFormat = string(option.Format)

    _, writeErr := io.WriteString(commandContext.Writer, instance.output)

    return writeErr
}

func TestRunnerCommand_ScheduledJobOutputIsCapturedIntoTheJournal(t *testing.T) {
    job := &outputWritingProbeCommand{commandName: "job:reporting", output: "SYNCED 42 ROWS\n"}

    configuration := NewConfiguration().
        Schedule("job:reporting", EntryConfig{Schedule: &Schedule{Minute: "0"}})

    runner := NewRunnerCommand(configuration, RunnerConfig{Commands: []clicontract.Command{job}})

    captured := &capturingRunnerLogger{}
    serviceContainer := container.NewContainer(container.ContainerConfig{})
    serviceContainer.MustRegister(
        logging.ServiceLogger,
        func(resolver containercontract.Resolver) (loggingcontract.Logger, error) {
            return captured, nil
        },
        container.RegisterOptions{},
    )
    runtimeInstance := runtime.NewRun(context.Background(), serviceContainer.NewScope())

    at := time.Date(2026, time.July, 15, 9, 0, 0, 0, time.UTC)
    if runErr := runner.runDue(runtimeInstance, at); nil != runErr {
        t.Fatalf("expected no error, got %v", runErr)
    }

    record, found := captured.outputRecordFor("job:reporting")
    if false == found {
        t.Fatal("expected a record naming the job that wrote")
    }

    if "SYNCED 42 ROWS\n" != record.context["commandOutput"] {
        t.Fatalf("expected the job's own output in the record, got %#v", record.context["commandOutput"])
    }

    if runId, hasRunId := record.context["cronRunId"].(string); false == hasRunId || "" == runId {
        t.Fatalf("expected the record to name the run, got %#v", record.context["cronRunId"])
    }

    silent := &outputWritingProbeCommand{commandName: "job:silent", output: ""}
    silentConfiguration := NewConfiguration().
        Schedule("job:silent", EntryConfig{Schedule: &Schedule{Minute: "0"}})

    silentCaptured := &capturingRunnerLogger{}
    silentContainer := container.NewContainer(container.ContainerConfig{})
    silentContainer.MustRegister(
        logging.ServiceLogger,
        func(resolver containercontract.Resolver) (loggingcontract.Logger, error) {
            return silentCaptured, nil
        },
        container.RegisterOptions{},
    )

    if runErr := NewRunnerCommand(silentConfiguration, RunnerConfig{Commands: []clicontract.Command{silent}}).runDue(
        runtime.NewRun(context.Background(), silentContainer.NewScope()),
        at,
    ); nil != runErr {
        t.Fatalf("expected no error, got %v", runErr)
    }

    if _, silentFound := silentCaptured.outputRecordFor("job:silent"); true == silentFound {
        t.Fatal("expected a job that printed nothing to file no output record")
    }
}

func TestRunnerCommand_ScheduledJobOutputIsBoundedAndSaysWhatItCut(t *testing.T) {
    oversized := strings.Repeat("x", runnerOutputCaptureLimitRule.Default+512)
    job := &outputWritingProbeCommand{commandName: "job:verbose", output: oversized}

    configuration := NewConfiguration().
        Schedule("job:verbose", EntryConfig{Schedule: &Schedule{Minute: "0"}})

    captured := &capturingRunnerLogger{}
    serviceContainer := container.NewContainer(container.ContainerConfig{})
    serviceContainer.MustRegister(
        logging.ServiceLogger,
        func(resolver containercontract.Resolver) (loggingcontract.Logger, error) {
            return captured, nil
        },
        container.RegisterOptions{},
    )

    at := time.Date(2026, time.July, 15, 9, 0, 0, 0, time.UTC)

    if runErr := NewRunnerCommand(configuration, RunnerConfig{Commands: []clicontract.Command{job}}).runDue(
        runtime.NewRun(context.Background(), serviceContainer.NewScope()),
        at,
    ); nil != runErr {
        t.Fatalf("expected the write to be answered in full, got %v", runErr)
    }

    record, found := captured.outputRecordFor("job:verbose")
    if false == found {
        t.Fatal("expected a record naming the job that wrote")
    }

    recorded, isText := record.context["commandOutput"].(string)
    if false == isText || runnerOutputCaptureLimitRule.Default != len(recorded) {
        t.Fatalf("expected the record to carry exactly the budget, got %d bytes", len(recorded))
    }

    if 512 != record.context["commandOutputDroppedBytes"] {
        t.Fatalf("expected the dropped byte count, got %#v", record.context["commandOutputDroppedBytes"])
    }
}

func TestScheduledOutputCapture_ReportsTheFullLengthAndBoundsWhatItKeeps(t *testing.T) {
    capture := newScheduledOutputCapture(runnerOutputCaptureLimitRule.Default)

    firstChunk := strings.Repeat("a", runnerOutputCaptureLimitRule.Default-100)
    firstWritten, firstErr := capture.Write([]byte(firstChunk))
    if nil != firstErr || len(firstChunk) != firstWritten {
        t.Fatalf("expected the first write to be answered in full, got %d, %v", firstWritten, firstErr)
    }

    secondChunk := strings.Repeat("b", 612)
    secondWritten, secondErr := capture.Write([]byte(secondChunk))
    if nil != secondErr || len(secondChunk) != secondWritten {
        t.Fatalf("expected the overrunning write to be answered in full, got %d, %v", secondWritten, secondErr)
    }

    kept, dropped := capture.captured()
    if runnerOutputCaptureLimitRule.Default != len(kept) {
        t.Fatalf("expected the capture to stop at the budget, kept %d bytes", len(kept))
    }

    if 512 != dropped {
        t.Fatalf("expected the overrun to be counted, got %d", dropped)
    }

    thirdWritten, thirdErr := capture.Write([]byte("ccc"))
    if nil != thirdErr || 3 != thirdWritten {
        t.Fatalf("expected the write past the budget to be answered in full, got %d, %v", thirdWritten, thirdErr)
    }

    _, droppedAfterThird := capture.captured()
    if 515 != droppedAfterThird {
        t.Fatalf("expected the write past the budget to be counted, got %d", droppedAfterThird)
    }
}

func TestRunnerCommand_EntryArgumentsReachTheScheduledCommand(t *testing.T) {
    job := &outputWritingProbeCommand{commandName: "job:posture", output: "done\n"}

    entryArguments := []string{"--format=json"}

    configuration := NewConfiguration().
        Schedule("job:posture", EntryConfig{
            Schedule:  &Schedule{Minute: "0"},
            Arguments: entryArguments,
        })

    entryArguments[0] = "--format=table"

    runner := NewRunnerCommand(configuration, RunnerConfig{Commands: []clicontract.Command{job}})

    at := time.Date(2026, time.July, 15, 9, 0, 0, 0, time.UTC)
    if runErr := runner.runDue(newRunnerTestRuntime(context.Background()), at); nil != runErr {
        t.Fatalf("expected no error, got %v", runErr)
    }

    if string(output.FormatJson) != job.observedFormat {
        t.Fatalf("expected the entry's own posture to reach the child, got %q", job.observedFormat)
    }
}

func newCapturingRunnerRuntime(ctx context.Context) (containercontract.Runtime, *capturingRunnerLogger) {
    captured := &capturingRunnerLogger{}
    serviceContainer := container.NewContainer(container.ContainerConfig{})
    serviceContainer.MustRegister(
        logging.ServiceLogger,
        func(resolver containercontract.Resolver) (loggingcontract.Logger, error) {
            return captured, nil
        },
        container.RegisterOptions{},
    )

    return runtime.NewRun(ctx, serviceContainer.NewScope()), captured
}

func TestRunnerCommand_OnceRendersTheMachineDocument(t *testing.T) {
    job := newRecordingCommand("job:top")

    configuration := NewConfiguration().
        Schedule("job:top", EntryConfig{Schedule: &Schedule{Minute: "0"}})

    runner := NewRunnerCommand(configuration, RunnerConfig{Commands: []clicontract.Command{job}})
    runner.now = func() time.Time {
        return time.Date(2026, time.July, 15, 9, 0, 0, 0, time.UTC)
    }

    buffer := &bytes.Buffer{}

    cliCommand := newRunnerDispatch(runner, nil, buffer)

    if runErr := cliCommand.Run(context.Background(), []string{runner.Name(), "--once", "--format=json"}); nil != runErr {
        t.Fatalf("unexpected error running --once: %v", runErr)
    }

    if 0 == buffer.Len() {
        t.Fatal("expected --format=json to answer a document, got an empty stream")
    }

    document := struct {
        Meta struct {
            Command string `json:"command"`
        } `json:"meta"`
        Data struct {
            Configured int `json:"configured"`
            Ran        []struct {
                Command  string `json:"command"`
                Schedule string `json:"schedule"`
                RunId    string `json:"runId"`
                Failed   bool   `json:"failed"`
            } `json:"ran"`
        } `json:"data"`
    }{}
    if decodeErr := json.Unmarshal(buffer.Bytes(), &document); nil != decodeErr {
        t.Fatalf("expected one json document, got %q: %v", buffer.String(), decodeErr)
    }

    if runner.Name() != document.Meta.Command {
        t.Fatalf("expected the runner to name itself, got %q", document.Meta.Command)
    }

    if 1 != document.Data.Configured {
        t.Fatalf("expected the configured count, got %d", document.Data.Configured)
    }

    if 1 != len(document.Data.Ran) {
        t.Fatalf("expected the dispatched run in the document, got %v", document.Data.Ran)
    }

    if "job:top" != document.Data.Ran[0].Command {
        t.Fatalf("expected the dispatched command, got %q", document.Data.Ran[0].Command)
    }

    if "0 * * * *" != document.Data.Ran[0].Schedule {
        t.Fatalf("expected the schedule the entry runs under, got %q", document.Data.Ran[0].Schedule)
    }

    if "" == document.Data.Ran[0].RunId {
        t.Fatalf("expected the run id its own records carry, got %q", document.Data.Ran[0].RunId)
    }

    if true == document.Data.Ran[0].Failed {
        t.Fatalf("expected the healthy run to be reported as such, got %v", document.Data.Ran[0])
    }
}

func TestRunnerCommand_OnceRendersTheFailureInsideTheDocument(t *testing.T) {
    failing := newRecordingCommand("job:failing")
    failing.runErr = errors.New("boom")

    configuration := NewConfiguration().
        Schedule("job:failing", EntryConfig{Schedule: &Schedule{Minute: "0"}})

    runner := NewRunnerCommand(configuration, RunnerConfig{Commands: []clicontract.Command{failing}})
    runner.now = func() time.Time {
        return time.Date(2026, time.July, 15, 9, 0, 0, 0, time.UTC)
    }

    buffer := &bytes.Buffer{}
    runtimeInstance, _ := newCapturingRunnerRuntime(context.Background())

    cliCommand := newRunnerDispatch(runner, runtimeInstance, buffer)

    if runErr := cliCommand.Run(context.Background(), []string{runner.Name(), "--once", "--format=json"}); nil == runErr {
        t.Fatal("expected the failed job to fail the run")
    }

    document := struct {
        Data struct {
            Ran []struct {
                Command string `json:"command"`
                Failed  bool   `json:"failed"`
                Error   string `json:"error"`
            } `json:"ran"`
        } `json:"data"`
        Error *struct {
            Code    string              `json:"code"`
            Details map[string][]string `json:"details"`
        } `json:"error"`
    }{}
    if decodeErr := json.Unmarshal(buffer.Bytes(), &document); nil != decodeErr {
        t.Fatalf("expected one json document, got %q: %v", buffer.String(), decodeErr)
    }

    if nil == document.Error {
        t.Fatalf("expected the failure inside the envelope, got %q", buffer.String())
    }

    if "cron.runFailed" != document.Error.Code {
        t.Fatalf("expected the run-failed code, got %q", document.Error.Code)
    }

    if 1 != len(document.Error.Details["failed"]) || "job:failing" != document.Error.Details["failed"][0] {
        t.Fatalf("expected the failed command named in the details, got %v", document.Error.Details)
    }

    if 1 != len(document.Data.Ran) || false == document.Data.Ran[0].Failed {
        t.Fatalf("expected the run itself to be reported as failed, got %v", document.Data.Ran)
    }

    if false == strings.Contains(document.Data.Ran[0].Error, "boom") {
        t.Fatalf("expected the run to carry its own failure, got %q", document.Data.Ran[0].Error)
    }
}

func TestRunnerCommand_DeclaresWhatItDrives(t *testing.T) {
    job := newRecordingCommand("job:top")

    configuration := NewConfiguration().
        Schedule("job:top", EntryConfig{Schedule: &Schedule{Minute: "0"}})

    runner := NewRunnerCommand(configuration, RunnerConfig{Commands: []clicontract.Command{job}})

    runtimeInstance, captured := newCapturingRunnerRuntime(context.Background())

    runner.declareSchedule(runtimeInstance, runner.resolveTickDedupRun(runtimeInstance))

    record, found := captured.recordByMessageProbe("cron runner drives the scheduled entries")
    if false == found {
        t.Fatalf("expected the runner to declare what it drives, got %v", captured.entries)
    }

    if 1 != record.context["entries"] {
        t.Fatalf("expected the entry count, got %v", record.context["entries"])
    }

    scheduled, isList := record.context["scheduled"].([]map[string]any)
    if false == isList || 1 != len(scheduled) {
        t.Fatalf("expected the scheduled entries in the record, got %v", record.context["scheduled"])
    }

    if "job:top" != scheduled[0]["command"] {
        t.Fatalf("expected the command name, got %v", scheduled[0]["command"])
    }

    if "0 * * * *" != scheduled[0]["schedule"] {
        t.Fatalf("expected the schedule the entry runs under, got %v", scheduled[0]["schedule"])
    }
}

func TestRunnerCommand_DeclaresTickDedupOffWithoutAResolvedLocker(t *testing.T) {
    job := newRecordingCommand("job:top")
    configuration := NewConfiguration().
        Schedule("job:top", EntryConfig{Schedule: &Schedule{Minute: "0"}})

    for _, withLocker := range []bool{false, true} {
        runnerConfig := RunnerConfig{Commands: []clicontract.Command{job}}
        if true == withLocker {
            runnerConfig.TickDedup = TickDedupConfig{Locker: newSharedInMemoryLocker(clock.NewFrozenClock(tickDedupMinute))}
        }

        runner := NewRunnerCommand(configuration, runnerConfig)
        runtimeInstance, captured := newCapturingRunnerRuntime(context.Background())

        runner.declareSchedule(runtimeInstance, runner.resolveTickDedupRun(runtimeInstance))

        record, _ := captured.recordByMessageProbe("cron runner drives the scheduled entries")
        scheduled, _ := record.context["scheduled"].([]map[string]any)
        if 1 != len(scheduled) {
            t.Fatalf("expected one scheduled entry, got %v", record.context)
        }

        _, hasHold := scheduled[0]["tickDedupHold"]
        if true == withLocker && ("on" != scheduled[0]["tickDedup"] || false == hasHold) {
            t.Fatalf("expected tickDedup on with its hold under a locker, got %v", scheduled[0])
        }

        if false == withLocker && ("off" != scheduled[0]["tickDedup"] || true == hasHold) {
            t.Fatalf("expected tickDedup off and no hold without a locker, got %v", scheduled[0])
        }
    }
}

func TestRunnerCommand_DeclaresAnEmptyScheduleAsAWarning(t *testing.T) {
    runner := NewRunnerCommand(NewConfiguration(), RunnerConfig{})

    runtimeInstance, captured := newCapturingRunnerRuntime(context.Background())

    runner.declareSchedule(runtimeInstance, runner.resolveTickDedupRun(runtimeInstance))

    record, found := captured.recordByMessageProbe("cron runner drives no scheduled entries: nothing will ever be dispatched")
    if false == found {
        t.Fatalf("expected the empty schedule to be declared, got %v", captured.entries)
    }

    if 0 != record.context["entries"] {
        t.Fatalf("expected the zero count, got %v", record.context["entries"])
    }
}

func TestRunScheduledCommand_APanicKeepsItsCauseChain(t *testing.T) {
    dialErr := errors.New("dial tcp 10.0.0.9:5432: connect: connection refused")

    job := &panicValueCommand{
        commandName: "job:panicking",
        panicValue: exception.NewError(
            "the ledger client refused the handshake",
            exceptioncontract.Context{"ledger": "acme-prod", "endpoint": "10.0.0.9:5432"},
            dialErr,
        ),
    }

    configuration := NewConfiguration().
        Schedule("job:panicking", EntryConfig{Schedule: &Schedule{Minute: "0"}})

    runner := NewRunnerCommand(configuration, RunnerConfig{Commands: []clicontract.Command{job}})

    runtimeInstance, captured := newCapturingRunnerRuntime(context.Background())

    at := time.Date(2026, time.July, 15, 9, 0, 0, 0, time.UTC)
    if runErr := runner.runDue(runtimeInstance, at); nil == runErr {
        t.Fatal("expected the panicking job to fail the run")
    }

    record, found := captured.recordByMessageProbe("cron runner command failed")
    if false == found {
        t.Fatalf("expected the failure record, got %v", captured.entries)
    }

    if nil == record.context["cause"] {
        t.Fatalf("expected the panic's cause in the record, got %v", record.context)
    }

    if false == strings.Contains(fmt.Sprintf("%v", record.context["cause"]), "refused the handshake") {
        t.Fatalf("expected the cause to be the panic's own error, got %v", record.context["cause"])
    }

    causeChain, isChain := record.context["causeChain"].([]string)
    if false == isChain || 2 > len(causeChain) {
        t.Fatalf("expected the whole cause chain in the record, got %v", record.context["causeChain"])
    }

    if false == strings.Contains(strings.Join(causeChain, " | "), "connection refused") {
        t.Fatalf("expected the chain to reach what refused, got %v", causeChain)
    }

    causeContextChain, isContextChain := record.context["causeContextChain"].([]map[string]any)
    if false == isContextChain || 0 == len(causeContextChain) {
        t.Fatalf("expected the cause context chain in the record, got %v", record.context["causeContextChain"])
    }

    if "acme-prod" != causeContextChain[0]["ledger"] {
        t.Fatalf("expected the panic error's own context in the record, got %v", causeContextChain)
    }

    if "10.0.0.9:5432" != causeContextChain[0]["endpoint"] {
        t.Fatalf("expected the panic error's own context in the record, got %v", causeContextChain)
    }
}

type panicValueCommand struct {
    commandName string
    panicValue  any
}

func (instance *panicValueCommand) Name() string {
    return instance.commandName
}

func (instance *panicValueCommand) Description() string {
    return "panicking command with a chosen value"
}

func (instance *panicValueCommand) Flags() []clicontract.Flag {
    return nil
}

func (instance *panicValueCommand) Run(runtimeInstance containercontract.Runtime, commandContext *clicontract.CommandContext) error {
    panic(instance.panicValue)
}

func TestTimeoutError_CarriesTheCommandFailureDownOneChain(t *testing.T) {
    runner := &RunnerCommand{shutdownTimeout: runnerShutdownTimeoutRule.Default}
    entry := &scheduledRunEntry{commandName: "job:top", timeout: time.Minute}

    commandErr := exception.NewError(
        "the nightly sweep could not reach its ledger",
        exceptioncontract.Context{"ledger": "acme-prod"},
        errors.New("connection refused"),
    )

    timeoutErr := runner.timeoutError(entry, false, commandErr)

    if false == errors.Is(timeoutErr, ErrCommandTimeout) {
        t.Fatalf("expected the classification to stay reachable, got %v", timeoutErr)
    }

    if false == errors.Is(timeoutErr, commandErr) {
        t.Fatalf("expected the command's own failure to stay reachable, got %v", timeoutErr)
    }

    logContext := exception.LogContext(timeoutErr, exception.LogContextOptions{})

    causeChain, isChain := logContext["causeChain"].([]string)
    if false == isChain || 3 > len(causeChain) {
        t.Fatalf("expected the whole chain in the record, got %v", logContext["causeChain"])
    }

    if false == strings.Contains(strings.Join(causeChain, " | "), "connection refused") {
        t.Fatalf("expected the chain to reach what refused, got %v", causeChain)
    }
}

func TestTimeoutError_WithoutACommandFailureWrapsTheSentinelAlone(t *testing.T) {
    runner := &RunnerCommand{shutdownTimeout: runnerShutdownTimeoutRule.Default}
    entry := &scheduledRunEntry{commandName: "job:top", timeout: time.Minute}

    timeoutErr := runner.timeoutError(entry, true, nil)

    if ErrCommandTimeout != errors.Unwrap(timeoutErr) {
        t.Fatalf("expected the sentinel as the sole cause, got %v", errors.Unwrap(timeoutErr))
    }
}

func TestRunnerCommand_TheAbandonErrorsNameTheWindowUnderShutdownTimeout(t *testing.T) {
    runner := &RunnerCommand{shutdownTimeout: runnerShutdownTimeoutRule.Default}
    entry := &scheduledRunEntry{commandName: "job:top", timeout: time.Minute, shutdownTimeout: 30 * time.Millisecond}

    for name, abandonErr := range map[string]error{"timeout": runner.timeoutError(entry, true, nil), "shutdown": runner.shutdownAbandonError(entry)} {
        abandonContext := exception.FromError(abandonErr).Context()
        if (30*time.Millisecond).String() != abandonContext["shutdownTimeout"] {
            t.Fatalf("%s: expected the window under shutdownTimeout, got %v", name, abandonContext)
        }

        if _, exists := abandonContext["unwindGrace"]; true == exists {
            t.Fatalf("%s: expected no second key for the window, got %v", name, abandonContext)
        }
    }
}

func TestInvoke_ACommandFailureAndAScopeCloseFailureBothSurvive(t *testing.T) {
    job := newRecordingCommand("job:top")
    job.runErr = exception.NewError(
        "the nightly sweep could not reach its ledger",
        exceptioncontract.Context{"ledger": "acme-prod"},
        errors.New("connection refused"),
    )

    configuration := NewConfiguration().
        Schedule("job:top", EntryConfig{Schedule: &Schedule{Minute: "0"}})

    runner := NewRunnerCommand(configuration, RunnerConfig{Commands: []clicontract.Command{job}})

    scopeCloseErr := errors.New("scope close failed")
    job.resolveName = failingCloseServiceName
    runtimeInstance := newFailingChildScopeRuntime(t, scopeCloseErr)

    invokeErr := runner.invokeRun(runtimeInstance, runner.entries[0], logging.GenerateProcessId())
    if nil == invokeErr {
        t.Fatal("expected the run to fail")
    }

    if false == errors.Is(invokeErr, job.runErr) {
        t.Fatalf("expected the command's own failure to stay reachable, got %v", invokeErr)
    }

    logContext := exception.LogContext(invokeErr, exception.LogContextOptions{})

    causeChain, isChain := logContext["causeChain"].([]string)
    if false == isChain || 2 > len(causeChain) {
        t.Fatalf("expected the command's whole chain in the record, got %v", logContext["causeChain"])
    }

    if false == strings.Contains(strings.Join(causeChain, " | "), "connection refused") {
        t.Fatalf("expected the chain to reach what refused, got %v", causeChain)
    }

    if false == strings.Contains(fmt.Sprintf("%v", logContext["scopeCloseError"]), "child scope close failed") {
        t.Fatalf("expected the close failure beside it in the context, got %v", logContext["scopeCloseError"])
    }

    closeChain, isCloseChain := logContext["scopeCloseErrorCauseChain"].([]string)
    if false == isCloseChain || 0 == len(closeChain) {
        t.Fatalf("expected the close failure's own chain, got %v", logContext["scopeCloseErrorCauseChain"])
    }

    if false == strings.Contains(strings.Join(closeChain, " | "), "failed to close scope services") {
        t.Fatalf("expected the close failure's chain to reach the scope's refusal, got %v", closeChain)
    }

    if false == strings.Contains(fmt.Sprintf("%v", logContext), scopeCloseErr.Error()) {
        t.Fatalf("expected the record to carry the service's close failure, got %v", logContext)
    }
}

func TestRunLoop_IsSilentOnAMinuteThatDispatchedNothing(t *testing.T) {
    buffer, finished, cancel := driveOneIdleLoopMinute(t, false)
    defer cancel()

    <-finished

    if 0 != buffer.Len() {
        t.Fatalf("expected an idle minute to stay silent by default, got %q", buffer.String())
    }
}

func TestRunLoop_ReportsAnIdleMinuteWhenAsked(t *testing.T) {
    buffer, finished, cancel := driveOneIdleLoopMinute(t, true)
    defer cancel()

    <-finished

    if 0 == buffer.Len() {
        t.Fatalf("expected --report-idle to report the idle minute, got an empty stream")
    }

    document := struct {
        Data struct {
            Configured int              `json:"configured"`
            Ran        []map[string]any `json:"ran"`
        } `json:"data"`
    }{}
    if decodeErr := json.Unmarshal([]byte(strings.TrimSpace(buffer.String())), &document); nil != decodeErr {
        t.Fatalf("expected one json document per idle minute, got %q: %v", buffer.String(), decodeErr)
    }

    if 1 != document.Data.Configured {
        t.Fatalf("expected the configured count on an idle minute, got %d", document.Data.Configured)
    }

    if 0 != len(document.Data.Ran) {
        t.Fatalf("expected an idle minute to dispatch nothing, got %v", document.Data.Ran)
    }
}

func driveOneIdleLoopMinute(t *testing.T, reportIdle bool) (*bytes.Buffer, chan error, context.CancelFunc) {
    t.Helper()

    /* the entry is due at minute 30 and the loop crosses minute 10, so the minute dispatches nothing while the runner still drives one configured entry */
    configuration := NewConfiguration().
        Schedule("job:never", EntryConfig{Schedule: &Schedule{Minute: "30"}})

    runner := NewRunnerCommand(configuration, RunnerConfig{Commands: []clicontract.Command{newRecordingCommand("job:never")}})

    idleMinute := time.Date(2026, time.July, 15, 9, 10, 0, 0, time.UTC)

    var nowCallCount atomic.Int32
    runner.now = func() time.Time {
        if 2 >= nowCallCount.Add(1) {
            return idleMinute.Add(-5 * time.Millisecond)
        }

        return idleMinute
    }

    option, normalizeOptionErr := output.NormalizeOptions(output.Options{Format: output.FormatJson})
    if nil != normalizeOptionErr {
        t.Fatalf("expected the json option admitted, got %v", normalizeOptionErr)
    }

    buffer := &bytes.Buffer{}
    reporting := &runReporting{
        commandContext: parsedContextValues{WriterValue: buffer}.parse(),
        options:         option,
        reportIdle:     reportIdle,
    }

    ctx, cancel := context.WithCancel(context.Background())

    finished := make(chan error, 1)
    go func() {
        finished <- runner.runLoop(newRunnerTestRuntime(ctx), runner.location, reporting)
    }()

    /* the boundary is five milliseconds away; the wait is generous because what is asserted is what the loop wrote, not how fast it woke */
    time.Sleep(250 * time.Millisecond)
    cancel()

    return buffer, finished, cancel
}

func TestRunnerCommand_TheArgumentsFieldIsAListOnEveryRow(t *testing.T) {
    withArguments := &outputWritingProbeCommand{commandName: "job:with"}
    withoutArguments := newRecordingCommand("job:without")

    configuration := NewConfiguration().
        Schedule("job:with", EntryConfig{Schedule: &Schedule{Minute: "0"}, Arguments: []string{"--format=json"}}).
        Schedule("job:without", EntryConfig{Schedule: &Schedule{Minute: "0"}})

    runner := NewRunnerCommand(configuration, RunnerConfig{Commands: []clicontract.Command{withArguments, withoutArguments}})
    runner.now = func() time.Time {
        return time.Date(2026, time.July, 15, 9, 0, 0, 0, time.UTC)
    }

    buffer := &bytes.Buffer{}

    cliCommand := newRunnerDispatch(runner, nil, buffer)

    if runErr := cliCommand.Run(context.Background(), []string{runner.Name(), "--once", "--format=json"}); nil != runErr {
        t.Fatalf("unexpected error running --once: %v", runErr)
    }

    document := struct {
        Data struct {
            Ran []struct {
                Command   string    `json:"command"`
                Arguments *[]string `json:"arguments"`
            } `json:"ran"`
        } `json:"data"`
    }{}
    if decodeErr := json.Unmarshal(buffer.Bytes(), &document); nil != decodeErr {
        t.Fatalf("expected one json document, got %q: %v", buffer.String(), decodeErr)
    }

    if 2 != len(document.Data.Ran) {
        t.Fatalf("expected both dispatched runs in the document, got %v", document.Data.Ran)
    }

    for _, row := range document.Data.Ran {
        if nil == row.Arguments {
            t.Fatalf("%s: expected an array, got a json null in %q", row.Command, buffer.String())
        }
    }

    for _, row := range document.Data.Ran {
        if "job:with" == row.Command && 1 != len(*row.Arguments) {
            t.Fatalf("expected the declared argument to travel, got %v", *row.Arguments)
        }

        if "job:without" == row.Command && 0 != len(*row.Arguments) {
            t.Fatalf("expected an empty list for the entry declaring none, got %v", *row.Arguments)
        }
    }
}

func TestRunnerCommand_ReportRunOutcomeTakesTheClassificationItIsGiven(t *testing.T) {
    runner := NewRunnerCommand(NewConfiguration(), RunnerConfig{})
    entry := &scheduledRunEntry{commandName: "job:probe"}

    for _, testCase := range []struct {
        name            string
        cancelled       bool
        countsAsFailure bool
        message         string
    }{
        {
            name:            "a run classified as cancelled is a clean stop",
            cancelled:       true,
            countsAsFailure: false,
            message:         "cron: scheduled command cancelled by shutdown",
        },
        {
            name:            "a run classified as failed is counted",
            cancelled:       false,
            countsAsFailure: true,
            message:         "cron runner command failed",
        },
    } {
        t.Run(testCase.name, func(t *testing.T) {
            runtimeInstance, captured := newCapturingRunnerRuntime(context.Background())

            if nil != runtimeInstance.Context().Err() {
                t.Fatal("the runtime context must be live, or the two classifications cannot disagree")
            }

            countsAsFailure := runner.reportRunOutcome(runtimeInstance, entry, "run-probe", context.Canceled, testCase.cancelled)

            if testCase.countsAsFailure != countsAsFailure {
                t.Fatalf("counts towards the failure aggregate = %v, want %v", countsAsFailure, testCase.countsAsFailure)
            }

            if 1 != len(captured.entries) {
                t.Fatalf("expected exactly one record, got %d: %v", len(captured.entries), captured.entries)
            }

            if testCase.message != captured.entries[0].message {
                t.Fatalf("record = %q, want %q", captured.entries[0].message, testCase.message)
            }

            if "run-probe" != captured.entries[0].context["cronRunId"] {
                t.Fatalf("the record does not carry the run id: %v", captured.entries[0].context)
            }
        })
    }
}

func TestRunnerCommand_ReportRunOutcomeIsSilentForASuccessfulRun(t *testing.T) {
    runner := NewRunnerCommand(NewConfiguration(), RunnerConfig{})
    runtimeInstance, captured := newCapturingRunnerRuntime(context.Background())

    if true == runner.reportRunOutcome(runtimeInstance, &scheduledRunEntry{commandName: "job:probe"}, "run-probe", nil, false) {
        t.Fatal("a successful run must not count towards the failure aggregate")
    }

    if 0 != len(captured.entries) {
        t.Fatalf("a successful run must leave no record, got %v", captured.entries)
    }
}

func TestReconcileWallClockReportsTheCurrentMinuteAsRealLocalTime(t *testing.T) {
    zone := time.FixedZone("probe", 3*3600)
    previousTarget := time.Date(2026, time.August, 15, 3, 29, 0, 0, zone)
    current := time.Date(2026, time.August, 15, 3, 30, 7, 0, zone)

    evaluations, nextTarget, note := reconcileWallClock(previousTarget, current, runnerClockJumpResetThresholdRule.Default)
    if "" != note {
        t.Fatalf("unexpected note: %s", note)
    }

    if 1 != len(evaluations) {
        t.Fatalf("expected one evaluation, got %d", len(evaluations))
    }

    expected := "2026-08-15T03:30:00+03:00"
    if rendered := evaluations[0].at.Format(time.RFC3339); expected != rendered {
        t.Fatalf("expected the real local minute %q, got %q", expected, rendered)
    }

    if rendered := nextTarget.Format(time.RFC3339); expected != rendered {
        t.Fatalf("expected the chain anchor to stay real local time, got %q", rendered)
    }
}

func TestReconcileWallClock_CatchUpMinutesTheZoneHasAreRealLocalTime(t *testing.T) {
    zone := time.FixedZone("probe", 3*3600)
    previousTarget := time.Date(2026, time.August, 15, 3, 0, 0, 0, zone)
    current := time.Date(2026, time.August, 15, 3, 3, 2, 0, zone)

    evaluations, _, note := reconcileWallClock(previousTarget, current, runnerClockJumpResetThresholdRule.Default)
    if "" != note {
        t.Fatalf("unexpected note: %s", note)
    }

    expectedCurrent := "2026-08-15T03:03:00+03:00"
    expectedSkipped := []string{"2026-08-15T03:01:00+03:00", "2026-08-15T03:02:00+03:00"}

    skipped := []string{}
    fixedTimeAtCurrent := 0
    for _, evaluation := range evaluations {
        rendered := evaluation.at.Format(time.RFC3339)

        if rendered == expectedCurrent {
            if true == evaluation.runFixedTime {
                fixedTimeAtCurrent++
            }

            continue
        }

        if true == evaluation.runWildcard {
            t.Fatalf("a skipped minute must not run wildcard entries, got %q", rendered)
        }

        skipped = append(skipped, rendered)
    }

    if fmt.Sprintf("%v", expectedSkipped) != fmt.Sprintf("%v", skipped) {
        t.Fatalf("expected the skipped minutes as real local instants %v, got %v", expectedSkipped, skipped)
    }

    if 1 != fixedTimeAtCurrent {
        t.Fatalf("expected the current minute to run the fixed-time class exactly once as real local time, got %d", fixedTimeAtCurrent)
    }
}

func TestReconcileWallClockReportsTheRepeatedMinuteAsRealLocalTime(t *testing.T) {
    zone := time.FixedZone("probe", 3*3600)
    previousTarget := time.Date(2026, time.August, 15, 3, 30, 0, 0, zone)
    current := time.Date(2026, time.August, 15, 3, 30, 3, 0, zone)

    evaluations, nextTarget, note := reconcileWallClock(previousTarget, current, runnerClockJumpResetThresholdRule.Default)
    if "" != note {
        t.Fatalf("unexpected note: %s", note)
    }

    if 1 != len(evaluations) {
        t.Fatalf("expected one evaluation, got %d", len(evaluations))
    }

    if rendered := evaluations[0].at.Format(time.RFC3339); "2026-08-15T03:30:00+03:00" != rendered {
        t.Fatalf("expected the repeated minute as real local time, got %q", rendered)
    }

    if false == nextTarget.Equal(previousTarget) {
        t.Fatal("a repeated minute must leave the chain anchored")
    }
}

func TestDispatchDue_TheDocumentOrdersRunsByCommandName(t *testing.T) {
    first := newRecordingCommand("job:alpha")
    second := newRecordingCommand("job:beta")

    configuration := NewConfiguration().
        Schedule("job:beta", EntryConfig{Schedule: &Schedule{Minute: "0"}}).
        Schedule("job:alpha", EntryConfig{Schedule: &Schedule{Minute: "0"}})

    runner := NewRunnerCommand(configuration, RunnerConfig{Commands: []clicontract.Command{first, second}})

    at := time.Date(2026, time.July, 15, 9, 0, 0, 0, time.UTC)
    report, runErr := runner.dispatchDue(newRunnerTestRuntime(context.Background()), at, at.Location(), true, true)()
    if nil != runErr {
        t.Fatalf("unexpected error: %v", runErr)
    }

    if 2 != len(report.Ran) {
        t.Fatalf("expected both runs in the document, got %d", len(report.Ran))
    }

    if "job:alpha" != report.Ran[0].Command || "job:beta" != report.Ran[1].Command {
        t.Fatalf(
            "expected the rows ordered by command name whatever the completion order, got %q, %q",
            report.Ran[0].Command,
            report.Ran[1].Command,
        )
    }
}

func TestRunnerCommand_TheConfiguredZoneDecidesWhatIsDue(t *testing.T) {
    job := newRecordingCommand("job:evening")

    configuration := NewConfiguration().
        InTimezone("Asia/Tokyo").
        Schedule("job:evening", EntryConfig{Schedule: &Schedule{Minute: "0", Hour: "18"}})

    runner := NewRunnerCommand(configuration, RunnerConfig{Commands: []clicontract.Command{job}})
    runner.now = func() time.Time {
        return time.Date(2026, time.July, 15, 9, 0, 0, 0, time.UTC)
    }

    cliCommand := newRunnerDispatch(runner, nil, nil)

    if runErr := cliCommand.Run(context.Background(), []string{runner.Name(), "--once"}); nil != runErr {
        t.Fatalf("unexpected error running --once: %v", runErr)
    }

    if 1 != job.runCount {
        t.Fatalf("expected the eighteen-hundred entry to be due at 09:00 UTC under Asia/Tokyo, ran %d", job.runCount)
    }
}

func TestRunnerCommand_WithoutAZoneTheSameInstantIsNotDue(t *testing.T) {
    job := newRecordingCommand("job:evening")

    configuration := NewConfiguration().
        Schedule("job:evening", EntryConfig{Schedule: &Schedule{Minute: "0", Hour: "18"}})

    runner := NewRunnerCommand(configuration, RunnerConfig{Commands: []clicontract.Command{job}})
    runner.now = func() time.Time {
        return time.Date(2026, time.July, 15, 9, 0, 0, 0, time.UTC)
    }

    cliCommand := newRunnerDispatch(runner, nil, nil)

    if runErr := cliCommand.Run(context.Background(), []string{runner.Name(), "--once"}); nil != runErr {
        t.Fatalf("unexpected error running --once: %v", runErr)
    }

    if 0 != job.runCount {
        t.Fatalf("expected the eighteen-hundred entry not to be due at 09:00 UTC, ran %d", job.runCount)
    }
}

func TestRunnerCommand_TheTimezoneFlagWinsOverTheConfiguration(t *testing.T) {
    job := newRecordingCommand("job:evening")

    configuration := NewConfiguration().
        InTimezone("UTC").
        Schedule("job:evening", EntryConfig{Schedule: &Schedule{Minute: "0", Hour: "18"}})

    runner := NewRunnerCommand(configuration, RunnerConfig{Commands: []clicontract.Command{job}})
    runner.now = func() time.Time {
        return time.Date(2026, time.July, 15, 9, 0, 0, 0, time.UTC)
    }

    cliCommand := newRunnerDispatch(runner, nil, nil)

    if runErr := cliCommand.Run(context.Background(), []string{runner.Name(), "--once", "--timezone=Asia/Tokyo"}); nil != runErr {
        t.Fatalf("unexpected error running --once: %v", runErr)
    }

    if 1 != job.runCount {
        t.Fatalf("expected the flag to override the configured zone, ran %d", job.runCount)
    }
}

func TestRunnerCommand_ATimezoneFlagDoesNotOutliveItsInvocation(t *testing.T) {
    job := newRecordingCommand("job:evening")

    configuration := NewConfiguration().
        InTimezone("UTC").
        Schedule("job:evening", EntryConfig{Schedule: &Schedule{Minute: "0", Hour: "18"}})

    runner := NewRunnerCommand(configuration, RunnerConfig{Commands: []clicontract.Command{job}})
    runner.now = func() time.Time {
        return time.Date(2026, time.July, 15, 9, 0, 0, 0, time.UTC)
    }

    if runErr := newRunnerDispatch(runner, nil, nil).Run(context.Background(), []string{runner.Name(), "--once", "--timezone=Asia/Tokyo"}); nil != runErr {
        t.Fatalf("unexpected error running --once under the flag: %v", runErr)
    }

    if runErr := newRunnerDispatch(runner, nil, nil).Run(context.Background(), []string{runner.Name(), "--once"}); nil != runErr {
        t.Fatalf("unexpected error running --once without the flag: %v", runErr)
    }

    if 1 != job.runCount {
        t.Fatalf("expected only the flagged invocation to find the entry due, ran %d", job.runCount)
    }
}

func TestNewRunnerCommand_PanicsForAZoneItCannotLoad(t *testing.T) {
    configuration := NewConfiguration().
        InTimezone("Mars/Olympus_Mons").
        Schedule("job:top", EntryConfig{Schedule: &Schedule{Minute: "0"}})

    defer func() {
        recovered := recover()
        if nil == recovered {
            t.Fatal("expected a panic for a zone that cannot be loaded")
        }

        recoveredErr, isError := recovered.(error)
        if false == isError {
            t.Fatalf("expected the panic to carry an error, got %T", recovered)
        }

        if false == errors.Is(recoveredErr, ErrUnknownTimezone) {
            t.Fatalf("expected ErrUnknownTimezone, got %v", recoveredErr)
        }
    }()

    _ = NewRunnerCommand(configuration, RunnerConfig{Commands: []clicontract.Command{newRecordingCommand("job:top")}})
}

func TestRunnerCommand_RefusesATimezoneFlagItCannotLoad(t *testing.T) {
    job := newRecordingCommand("job:top")

    configuration := NewConfiguration().
        Schedule("job:top", EntryConfig{Schedule: &Schedule{Minute: "0"}})

    runner := NewRunnerCommand(configuration, RunnerConfig{Commands: []clicontract.Command{job}})
    runner.now = func() time.Time {
        return time.Date(2026, time.July, 15, 9, 0, 0, 0, time.UTC)
    }

    cliCommand := newRunnerDispatch(runner, nil, nil)

    runErr := cliCommand.Run(context.Background(), []string{runner.Name(), "--once", "--timezone=Mars/Olympus_Mons"})
    if false == errors.Is(runErr, ErrUnknownTimezone) {
        t.Fatalf("expected ErrUnknownTimezone, got %v", runErr)
    }

    if 0 != job.runCount {
        t.Fatalf("expected nothing to run under a zone that was refused, ran %d", job.runCount)
    }
}

type ignoringCommand struct {
    commandName string
    started     chan struct{}
    release     chan struct{}
    completed   atomic.Int64
}

func newIgnoringCommand(name string) *ignoringCommand {
    return &ignoringCommand{commandName: name, started: make(chan struct{}, 1), release: make(chan struct{})}
}

func (instance *ignoringCommand) Name() string {
    return instance.commandName
}

func (instance *ignoringCommand) Description() string {
    return "ignoring command"
}

func (instance *ignoringCommand) Flags() []clicontract.Flag {
    return nil
}

func (instance *ignoringCommand) Run(runtimeInstance containercontract.Runtime, commandContext *clicontract.CommandContext) error {
    select {
    case instance.started <- struct{}{}:
    default:
    }

    <-instance.release

    instance.completed.Add(1)

    return nil
}

func (instance *ignoringCommand) awaitStart(t *testing.T) {
    t.Helper()

    select {
    case <-instance.started:
    case <-time.After(3 * time.Second):
        t.Fatal("expected the job to start")
    }
}

func awaitWithin(t *testing.T, budget time.Duration, label string, run func()) {
    t.Helper()

    done := make(chan struct{})
    go func() {
        run()
        close(done)
    }()

    select {
    case <-done:
    case <-time.After(budget):
        t.Fatalf("%s did not return within %s", label, budget)
    }
}

func newLoggingRunnerTestRuntime(ctx context.Context, logger loggingcontract.Logger) containercontract.Runtime {
    serviceContainer := container.NewContainer(container.ContainerConfig{})
    serviceContainer.MustRegister(
        logging.ServiceLogger,
        func(resolver containercontract.Resolver) (loggingcontract.Logger, error) {
            return logger, nil
        },
        container.RegisterOptions{},
    )

    return runtime.NewRun(ctx, serviceContainer.NewScope())
}

func TestWallMinuteTime_AMinuteInsideTheSpringForwardGapStaysUtcMaterialized(t *testing.T) {
    bucharest, locationErr := time.LoadLocation("Europe/Bucharest")
    if nil != locationErr {
        t.Fatalf("could not load the location: %v", locationErr)
    }

    gapIndex := wallMinuteIndex(time.Date(2026, time.March, 29, 3, 30, 0, 0, time.UTC))

    materialized := wallMinuteTime(gapIndex, bucharest)
    if rendered := materialized.Format(time.RFC3339); "2026-03-29T03:30:00Z" != rendered {
        t.Fatalf("expected the gap minute utc-materialized with its own fields, got %q", rendered)
    }

    matcher, parseErr := newScheduleMatcher(&Schedule{Minute: "30", Hour: "3"}, RunnerDialectCrontab)
    if nil != parseErr {
        t.Fatalf("unexpected error: %v", parseErr)
    }

    if false == matcher.Matches(materialized) {
        t.Fatal("a fixed-time entry pinned inside the gap must still match the materialized minute")
    }
}

func TestWallMinuteTime_AMinuteTheZoneHasIsItsLocalInstant(t *testing.T) {
    bucharest, locationErr := time.LoadLocation("Europe/Bucharest")
    if nil != locationErr {
        t.Fatalf("could not load the location: %v", locationErr)
    }

    index := wallMinuteIndex(time.Date(2026, time.March, 29, 4, 1, 0, 0, bucharest))

    if rendered := wallMinuteTime(index, bucharest).Format(time.RFC3339); "2026-03-29T04:01:00+03:00" != rendered {
        t.Fatalf("expected the real local instant, got %q", rendered)
    }
}

func TestReconcileWallClock_ACatchUpAcrossTheSpringForwardKeepsOnlyTheGapUtc(t *testing.T) {
    bucharest, locationErr := time.LoadLocation("Europe/Bucharest")
    if nil != locationErr {
        t.Fatalf("could not load the location: %v", locationErr)
    }

    previousTarget := time.Date(2026, time.March, 29, 2, 59, 0, 0, bucharest)
    current := time.Date(2026, time.March, 29, 4, 2, 5, 0, bucharest)

    evaluations, _, note := reconcileWallClock(previousTarget, current, runnerClockJumpResetThresholdRule.Default)
    if "" != note {
        t.Fatalf("unexpected note: %s", note)
    }

    rendered := map[string]bool{}
    for _, evaluation := range evaluations {
        rendered[evaluation.at.Format(time.RFC3339)] = true
    }

    for _, expected := range []string{"2026-03-29T03:00:00Z", "2026-03-29T03:59:00Z", "2026-03-29T04:00:00+03:00", "2026-03-29T04:01:00+03:00", "2026-03-29T04:02:00+03:00"} {
        if false == rendered[expected] {
            t.Fatalf("expected %q among the evaluated minutes, got %v", expected, rendered)
        }
    }

    for _, unexpected := range []string{"2026-03-29T04:00:00Z", "2026-03-29T04:30:00+03:00"} {
        if true == rendered[unexpected] {
            t.Fatalf("did not expect %q among the evaluated minutes", unexpected)
        }
    }
}

func TestRunnerCommand_OnceReportsTheWallMinute(t *testing.T) {
    job := newRecordingCommand("job:top")

    configuration := NewConfiguration().
        Schedule("job:top", EntryConfig{Schedule: &Schedule{Minute: "0"}})

    runner := NewRunnerCommand(configuration, RunnerConfig{Commands: []clicontract.Command{job}})
    runner.now = func() time.Time {
        return time.Date(2026, time.July, 15, 9, 0, 37, 0, time.FixedZone("probe", 3*3600))
    }

    buffer := &bytes.Buffer{}
    cliCommand := newRunnerDispatch(runner, nil, buffer)

    if runErr := cliCommand.Run(context.Background(), []string{runner.Name(), "--once", "--format=json"}); nil != runErr {
        t.Fatalf("unexpected error running --once: %v", runErr)
    }

    document := struct {
        Data struct {
            At string `json:"at"`
        } `json:"data"`
    }{}
    if decodeErr := json.Unmarshal(buffer.Bytes(), &document); nil != decodeErr {
        t.Fatalf("expected one json document, got %q: %v", buffer.String(), decodeErr)
    }

    if "2026-07-15T09:00:00+03:00" != document.Data.At {
        t.Fatalf("expected --once to report the wall minute the loop reports, got %q", document.Data.At)
    }
}

func TestRunnerCommand_ShutdownAbandonsAJobThatIgnoresItsCancellation(t *testing.T) {
    job := newIgnoringCommand("job:ignoring")
    defer close(job.release)

    configuration := NewConfiguration().
        Schedule("job:ignoring", EntryConfig{})

    runner := NewRunnerCommand(configuration, RunnerConfig{Commands: []clicontract.Command{job}, ShutdownTimeout: bound.Of(50 * time.Millisecond)})

    baseMinute := time.Date(2026, time.July, 15, 9, 29, 0, 0, time.UTC)

    var nowCallCount atomic.Int32
    runner.now = func() time.Time {
        callIndex := nowCallCount.Add(1)
        if 1 == callIndex {
            return baseMinute.Add(59*time.Second + 990*time.Millisecond)
        }

        if 2 == callIndex {
            return baseMinute.Add(59*time.Second + 995*time.Millisecond)
        }

        return baseMinute.Add(time.Minute + 100*time.Millisecond)
    }

    captured := &capturingRunnerLogger{}
    ctx, cancel := context.WithCancel(context.Background())
    defer cancel()

    finished := make(chan error, 1)
    go func() {
        finished <- runner.runLoop(newLoggingRunnerTestRuntime(ctx, captured), runner.location, nil)
    }()

    job.awaitStart(t)
    cancel()

    awaitWithin(t, 2*time.Second, "the loop over a job ignoring the shutdown", func() { <-finished })

    if 0 != job.completed.Load() {
        t.Fatal("the job must still be running when the loop returns: it was abandoned, not finished")
    }

    record, found := captured.recordByMessageProbe("cron: scheduled command ignored the shutdown cancellation for the whole graceful window and is being abandoned; its container scope is closed under it while it may still be running")
    if false == found {
        t.Fatalf("expected the shutdown abandon to be announced, got %v", captured.entries)
    }

    if (50 * time.Millisecond).String() != fmt.Sprintf("%v", record.context["shutdownTimeout"]) {
        t.Fatalf("expected the warning to name the window, got %v", record.context)
    }
}

func TestRunnerCommand_ShutdownAbandonsAJobWhoseDeadlineIsOutOfReach(t *testing.T) {
    job := newIgnoringCommand("job:ignoring")
    defer close(job.release)

    configuration := NewConfiguration().
        Schedule("job:ignoring", EntryConfig{Schedule: &Schedule{Minute: "0"}, Timeout: bound.Of(time.Hour)})

    runner := NewRunnerCommand(configuration, RunnerConfig{Commands: []clicontract.Command{job}, ShutdownTimeout: bound.Of(50 * time.Millisecond)})

    ctx, cancel := context.WithCancel(context.Background())
    defer cancel()

    completed := make(chan error, 1)
    go func() {
        completed <- invokeUnderAFreshRunId(runner, newRunnerTestRuntime(ctx), runner.entries[0])
    }()

    job.awaitStart(t)
    cancel()

    var invokeErr error
    awaitWithin(t, 2*time.Second, "invoke over a job ignoring the shutdown", func() { invokeErr = <-completed })

    if false == errors.Is(invokeErr, ErrCommandTimeout) {
        t.Fatalf("expected the abandon to be classified with ErrCommandTimeout, got %v", invokeErr)
    }

    if true == errors.Is(invokeErr, context.Canceled) {
        t.Fatalf("an abandoned run must not read as a cancellation the command honoured, got %v", invokeErr)
    }

    if false == strings.Contains(invokeErr.Error(), "shutdown cancellation") {
        t.Fatalf("expected the failure to name the shutdown, got %v", invokeErr)
    }
}

func TestDispatchDue_AShutdownAbandonedRunIsFailedNotCancelled(t *testing.T) {
    job := newIgnoringCommand("job:ignoring")
    defer close(job.release)

    configuration := NewConfiguration().
        Schedule("job:ignoring", EntryConfig{Schedule: &Schedule{Minute: "0"}})

    runner := NewRunnerCommand(configuration, RunnerConfig{Commands: []clicontract.Command{job}, ShutdownTimeout: bound.Of(50 * time.Millisecond)})

    ctx, cancel := context.WithCancel(context.Background())
    defer cancel()

    at := time.Date(2026, time.July, 15, 9, 0, 0, 0, time.UTC)
    wait := runner.dispatchDue(newRunnerTestRuntime(ctx), at, at.Location(), true, true)

    job.awaitStart(t)
    cancel()

    var report dueReport
    var runErr error
    awaitWithin(t, 2*time.Second, "the --once wait over a job ignoring the shutdown", func() { report, runErr = wait() })

    if nil == runErr || false == errors.Is(runErr, ErrCommandTimeout) {
        t.Fatalf("expected the minute to aggregate the abandon as a failure, got %v", runErr)
    }

    if 1 != len(report.Ran) {
        t.Fatalf("expected one run in the document, got %v", report.Ran)
    }

    if false == report.Ran[0].Failed || true == report.Ran[0].Cancelled {
        t.Fatalf("an abandoned run is failed, not cancelled: got failed=%v cancelled=%v", report.Ran[0].Failed, report.Ran[0].Cancelled)
    }
}

func TestDispatchDue_ARunThatHonoursTheShutdownIsCancelledNotFailed(t *testing.T) {
    job := newContextWatchingCommand("job:watching")

    configuration := NewConfiguration().
        Schedule("job:watching", EntryConfig{Schedule: &Schedule{Minute: "0"}})

    runner := NewRunnerCommand(configuration, RunnerConfig{Commands: []clicontract.Command{job}})

    ctx, cancel := context.WithCancel(context.Background())
    defer cancel()

    at := time.Date(2026, time.July, 15, 9, 0, 0, 0, time.UTC)
    wait := runner.dispatchDue(newRunnerTestRuntime(ctx), at, at.Location(), true, true)

    awaitWithin(t, 2*time.Second, "the watching job to start", func() { <-job.started })
    cancel()

    var report dueReport
    awaitWithin(t, 2*time.Second, "the --once wait over a job honouring the shutdown", func() { report, _ = wait() })

    if 1 != len(report.Ran) {
        t.Fatalf("expected one run in the document, got %v", report.Ran)
    }

    if true == report.Ran[0].Failed || false == report.Ran[0].Cancelled {
        t.Fatalf("a run that honoured the shutdown is cancelled, not failed: got failed=%v cancelled=%v", report.Ran[0].Failed, report.Ran[0].Cancelled)
    }
}

func TestRunnerCommand_ShutdownWaitsForAJobThatUnwindsInsideTheGracefulWindow(t *testing.T) {
    job := newIgnoringCommand("job:ignoring")

    configuration := NewConfiguration().
        Schedule("job:ignoring", EntryConfig{Schedule: &Schedule{Minute: "0"}})

    runner := NewRunnerCommand(configuration, RunnerConfig{Commands: []clicontract.Command{job}, ShutdownTimeout: bound.Of(time.Second)})

    ctx, cancel := context.WithCancel(context.Background())
    defer cancel()

    completed := make(chan error, 1)
    go func() {
        completed <- invokeUnderAFreshRunId(runner, newRunnerTestRuntime(ctx), runner.entries[0])
    }()

    job.awaitStart(t)
    cancel()

    time.Sleep(100 * time.Millisecond)
    close(job.release)

    var invokeErr error
    awaitWithin(t, 3*time.Second, "invoke over a job unwinding inside the window", func() { invokeErr = <-completed })

    if nil != invokeErr {
        t.Fatalf("expected the job's own outcome, got %v", invokeErr)
    }

    if 1 != job.completed.Load() {
        t.Fatalf("expected the job to have completed once, got %d", job.completed.Load())
    }
}

func TestResolveAbandonedRun_AShutdownAbandonNamesTheShutdownAndIsNotACancellation(t *testing.T) {
    configuration := NewConfiguration().
        Schedule("job:top", EntryConfig{Schedule: &Schedule{Minute: "0"}})

    runner := NewRunnerCommand(configuration, RunnerConfig{Commands: []clicontract.Command{newRecordingCommand("job:top")}})
    entry := runner.entries[0]

    ctx, cancel := context.WithCancel(context.Background())
    cancel()

    runtimeInstance := newRunnerTestRuntime(ctx)

    resolved := runner.resolveAbandonedRun(runtimeInstance, entry, "test-run-id", ctx, make(chan error, 1), abandonedAfterShutdown)
    if nil == resolved {
        t.Fatal("expected the abandoned run to be reported")
    }

    if false == strings.Contains(resolved.Error(), "shutdown cancellation") {
        t.Fatalf("expected the failure to name the shutdown, got %v", resolved)
    }

    if false == errors.Is(resolved, ErrCommandTimeout) {
        t.Fatalf("expected the failure to carry the timeout classification, got %v", resolved)
    }

    if true == isShutdownCancellation(runtimeInstance, resolved) {
        t.Fatal("an abandoned run must not be classified as a shutdown cancellation the command honoured")
    }
}

type panicOnceLogger struct {
    capturingRunnerLogger
    panicked atomic.Bool
}

func (instance *panicOnceLogger) Log(level loggingcontract.Level, message string, context loggingcontract.Context) {
    if true == instance.panicked.CompareAndSwap(false, true) {
        panic("the application's logger panicked once")
    }

    instance.capturingRunnerLogger.Log(level, message, context)
}

func (instance *panicOnceLogger) Debug(message string, context loggingcontract.Context) {
    instance.Log(loggingcontract.LevelDebug, message, context)
}

func (instance *panicOnceLogger) Info(message string, context loggingcontract.Context) {
    instance.Log(loggingcontract.LevelInfo, message, context)
}

func (instance *panicOnceLogger) Warning(message string, context loggingcontract.Context) {
    instance.Log(loggingcontract.LevelWarning, message, context)
}

func (instance *panicOnceLogger) Error(message string, context loggingcontract.Context) {
    instance.Log(loggingcontract.LevelError, message, context)
}

func (instance *panicOnceLogger) Emergency(message string, context loggingcontract.Context) {
    instance.Log(loggingcontract.LevelEmergency, message, context)
}

func (instance *panicOnceLogger) Enabled(level loggingcontract.Level) bool {
    return true
}

func (instance *panicOnceLogger) CauseChainDepth() int {
    return 8
}

type panickingLogger struct{}

func (instance *panickingLogger) Log(level loggingcontract.Level, message string, context loggingcontract.Context) {
    panic("the application's logger panicked on " + message)
}

func (instance *panickingLogger) Debug(message string, context loggingcontract.Context) {
    instance.Log(loggingcontract.LevelDebug, message, context)
}

func (instance *panickingLogger) Info(message string, context loggingcontract.Context) {
    instance.Log(loggingcontract.LevelInfo, message, context)
}

func (instance *panickingLogger) Warning(message string, context loggingcontract.Context) {
    instance.Log(loggingcontract.LevelWarning, message, context)
}

func (instance *panickingLogger) Error(message string, context loggingcontract.Context) {
    instance.Log(loggingcontract.LevelError, message, context)
}

func (instance *panickingLogger) Emergency(message string, context loggingcontract.Context) {
    instance.Log(loggingcontract.LevelEmergency, message, context)
}

func (instance *panickingLogger) Enabled(level loggingcontract.Level) bool {
    return true
}

func (instance *panickingLogger) CauseChainDepth() int {
    return 8
}

type errorWithPanickingText struct{}

func (instance errorWithPanickingText) Error() string {
    panic("the application's error panicked rendering itself")
}

func dispatchOnePanicProbe(t *testing.T, runtimeInstance containercontract.Runtime, job clicontract.Command) (dueReport, error, *recordingCommand) {
    t.Helper()

    healthy := newRecordingCommand("job:healthy")

    configuration := NewConfiguration().
        Schedule(job.Name(), EntryConfig{Schedule: &Schedule{Minute: "0"}}).
        Schedule("job:healthy", EntryConfig{Schedule: &Schedule{Minute: "0"}})

    runner := NewRunnerCommand(configuration, RunnerConfig{Commands: []clicontract.Command{job, healthy}})

    at := time.Date(2026, time.July, 15, 9, 0, 0, 0, time.UTC)
    wait := runner.dispatchDue(runtimeInstance, at, at.Location(), true, true)

    var report dueReport
    var runErr error
    awaitWithin(t, 2*time.Second, "the minute's wait", func() { report, runErr = wait() })

    return report, runErr, healthy
}

func assertRunnerPanicFiled(t *testing.T, report dueReport, runErr error, healthy *recordingCommand, commandName string, panicText string) {
    t.Helper()

    if nil == runErr {
        t.Fatal("expected the minute to aggregate the contained panic as a failure")
    }

    aggregate, isExceptionError := runErr.(*exception.Error)
    if false == isExceptionError {
        t.Fatalf("expected an exception error, got %T", runErr)
    }

    if false == strings.Contains(fmt.Sprintf("%v", aggregate.Context()["commands"]), commandName) {
        t.Fatalf("expected %q among the failed commands, got %v", commandName, aggregate.Context()["commands"])
    }

    var filed *exception.Error
    found := false
    for _, run := range report.Ran {
        if run.Command != commandName {
            continue
        }

        found = true

        if false == run.Failed || true == run.Cancelled {
            t.Fatalf("expected the run filed as failed, got failed=%v cancelled=%v", run.Failed, run.Cancelled)
        }

        if "" == run.RunId {
            t.Fatal("expected the filed row to carry the run id")
        }

        if false == strings.Contains(run.Error, "runner panicked") {
            t.Fatalf("expected the row to name the contained panic, got %q", run.Error)
        }
    }

    if false == found {
        t.Fatalf("expected %q in the document, got %v", commandName, report.Ran)
    }

    if false == errors.As(errors.Unwrap(runErr), &filed) {
        t.Fatalf("expected the contained panic beneath the aggregate, got %v", runErr)
    }

    if false == strings.Contains(fmt.Sprintf("%v", filed.Context()["panicValue"]), panicText) {
        t.Fatalf("expected the panic value in the failure's context, got %v", filed.Context())
    }

    if 1 != healthy.runCount {
        t.Fatalf("expected the healthy command to still run, ran %d", healthy.runCount)
    }
}

func TestDispatchDue_APanicInTheLoggerIsFiledAsThatRunsFailure(t *testing.T) {
    failing := newRecordingCommand("job:one")
    failing.runErr = errors.New("job failed")

    report, runErr, healthy := dispatchOnePanicProbe(t, newLoggingRunnerTestRuntime(context.Background(), &panickingLogger{}), failing)

    assertRunnerPanicFiled(t, report, runErr, healthy, "job:one", "logger panicked")
}

func TestDispatchDue_AFailureWhoseTextPanicsKeepsTheCommandsErrorAndDoesNotHoldTheMinute(t *testing.T) {
    failing := newRecordingCommand("job:one")
    failing.runErr = errorWithPanickingText{}

    report, runErr, healthy := dispatchOnePanicProbe(t, newRunnerTestRuntime(context.Background()), failing)

    if false == errors.Is(runErr, errorWithPanickingText{}) {
        t.Fatal("expected the command's own error to stay the run's failure beneath the minute's aggregate")
    }

    found := false
    for _, run := range report.Ran {
        if "job:one" != run.Command {
            continue
        }

        found = true

        if false == run.Failed || false == strings.Contains(run.Error, "error text panicked") || false == strings.Contains(run.Error, "rendering itself") || true == strings.Contains(run.Error, "runner panicked") {
            t.Fatalf("expected the row to name the error's panic and not a runner panic, got failed=%v %q", run.Failed, run.Error)
        }
    }

    if false == found {
        t.Fatalf("expected the failing command in the document, got %v", report.Ran)
    }

    if 1 != healthy.runCount {
        t.Fatalf("expected the healthy command to still run, ran %d", healthy.runCount)
    }
}

func TestDispatchDue_ALoggerRegisteredUnderItsConcreteTypeFailsTheRunNotTheProcess(t *testing.T) {
    serviceContainer := container.NewContainer(container.ContainerConfig{})
    serviceContainer.MustRegister(
        logging.ServiceLogger,
        func(resolver containercontract.Resolver) (*capturingRunnerLogger, error) {
            return &capturingRunnerLogger{}, nil
        },
        container.RegisterOptions{},
    )
    runtimeInstance := runtime.NewRun(context.Background(), serviceContainer.NewScope())

    report, runErr, healthy := dispatchOnePanicProbe(t, runtimeInstance, newRecordingCommand("job:one"))

    if nil == runErr {
        t.Fatal("expected the refused override to be filed as a failure")
    }

    if 0 == len(report.Ran) {
        t.Fatal("expected the refused override's runs filed in the report")
    }

    for _, run := range report.Ran {
        if false == run.Failed {
            t.Fatalf("expected every run to be filed as failed under the refused override, got %v", report.Ran)
        }
    }

    if 0 != healthy.runCount {
        t.Fatalf("the healthy command cannot run either: its own override is refused the same way, ran %d", healthy.runCount)
    }
}

func TestScheduledOutputCapture_CutsOnARuneBoundary(t *testing.T) {
    capture := newScheduledOutputCapture(runnerOutputCaptureLimitRule.Default)

    filler := strings.Repeat("a", runnerOutputCaptureLimitRule.Default-1)
    if _, writeErr := capture.Write([]byte(filler)); nil != writeErr {
        t.Fatalf("unexpected error: %v", writeErr)
    }

    written, writeErr := capture.Write([]byte("é"))
    if nil != writeErr || 2 != written {
        t.Fatalf("expected the full length reported, got %d, %v", written, writeErr)
    }

    kept, dropped := capture.captured()
    if false == utf8.ValidString(kept) {
        t.Fatal("expected the kept output to be valid utf-8")
    }

    if runnerOutputCaptureLimitRule.Default-1 != len(kept) {
        t.Fatalf("expected the cut backed off to the rune start, kept %d bytes", len(kept))
    }

    if 2 != dropped {
        t.Fatalf("expected the whole split rune counted as dropped, got %d", dropped)
    }
}

func TestDispatchDue_AContainedPanicIsRecordedOnceTheLoggerWritesAgain(t *testing.T) {
    captured := &panicOnceLogger{}
    failing := newRecordingCommand("job:one")
    failing.runErr = errors.New("job failed")

    _, runErr, _ := dispatchOnePanicProbe(t, newLoggingRunnerTestRuntime(context.Background(), captured), failing)
    if nil == runErr {
        t.Fatal("expected the contained panic aggregated as a failure")
    }

    record, found := captured.recordByMessageProbe("cron runner command failed")
    if false == found {
        t.Fatalf("expected the contained panic recorded, got %v", captured.entries)
    }

    if false == strings.Contains(fmt.Sprintf("%v", record.context), "panicked once") {
        t.Fatalf("expected the record to carry the panic value, got %v", record.context)
    }
}

func TestDueRunSortsBefore_OrdersOneCommandsRunsByScheduleThenArguments(t *testing.T) {
    earlierSchedule := dueRun{Command: "report", Schedule: "*/5 * * * *"}
    laterSchedule := dueRun{Command: "report", Schedule: "0 * * * *"}
    if false == dueRunSortsBefore(earlierSchedule, laterSchedule) || true == dueRunSortsBefore(laterSchedule, earlierSchedule) {
        t.Fatalf("expected two runs of one command ordered by their schedule")
    }

    fewerArguments := dueRun{Command: "report", Schedule: "0 * * * *", Arguments: []string{"a"}}
    moreArguments := dueRun{Command: "report", Schedule: "0 * * * *", Arguments: []string{"b"}}
    if false == dueRunSortsBefore(fewerArguments, moreArguments) || true == dueRunSortsBefore(moreArguments, fewerArguments) {
        t.Fatalf("expected two runs of one command and schedule ordered by their arguments")
    }

    if false == dueRunSortsBefore(dueRun{Command: "alpha", Schedule: "9"}, dueRun{Command: "beta", Schedule: "0"}) {
        t.Fatalf("expected the command to order first")
    }
}

type concurrentRunCommand struct {
    commandName string
}

func (instance *concurrentRunCommand) Name() string {
    return instance.commandName
}

func (instance *concurrentRunCommand) Description() string {
    return "concurrent run command"
}

func (instance *concurrentRunCommand) Flags() []clicontract.Flag {
    return nil
}

func (instance *concurrentRunCommand) Run(runtimeInstance containercontract.Runtime, commandContext *clicontract.CommandContext) error {
    return nil
}

func TestDispatchDue_TwoEntriesOfOneCommandUnderTwoSchedulesRenderInOneOrder(t *testing.T) {
    for run := 0; run < 20; run = run + 1 {
        job := &concurrentRunCommand{commandName: "job:report"}

        configuration := NewConfiguration().
            Schedule("job:report", EntryConfig{Schedule: &Schedule{Minute: "0"}}).
            Schedule("job:report", EntryConfig{Schedule: &Schedule{Minute: "*"}})

        runner := NewRunnerCommand(configuration, RunnerConfig{Commands: []clicontract.Command{job}})

        at := time.Date(2026, time.July, 15, 9, 0, 0, 0, time.UTC)
        report, runErr := runner.dispatchDue(newRunnerTestRuntime(context.Background()), at, at.Location(), true, true)()
        if nil != runErr {
            t.Fatalf("unexpected error: %v", runErr)
        }

        if 2 != len(report.Ran) || false == strings.HasPrefix(report.Ran[0].Schedule, "*") || false == strings.HasPrefix(report.Ran[1].Schedule, "0") {
            t.Fatalf("run %d: expected the two runs of one command ordered by their schedule, got %+v", run, report.Ran)
        }
    }
}

type memoizedFlagsCommand struct {
    commandName string
    flags       []clicontract.Flag
}

func newMemoizedFlagsCommand(name string) *memoizedFlagsCommand {
    return &memoizedFlagsCommand{
        commandName: name,
        flags: []clicontract.Flag{
            &clicontract.IntFlag{Name: "batch-size", Value: 100},
        },
    }
}

func (instance *memoizedFlagsCommand) Name() string {
    return instance.commandName
}

func (instance *memoizedFlagsCommand) Description() string {
    return "memoized flags command"
}

func (instance *memoizedFlagsCommand) Flags() []clicontract.Flag {
    return instance.flags
}

func (instance *memoizedFlagsCommand) Run(runtimeInstance containercontract.Runtime, commandContext *clicontract.CommandContext) error {
    return nil
}

func TestRunnerCommand_SharedFlagInstancesAreAcceptedAtConstruction(t *testing.T) {
    configuration := NewConfiguration().
        Schedule("job:memoized", EntryConfig{Schedule: &Schedule{Minute: "0"}})

    runner := NewRunnerCommand(configuration, RunnerConfig{Commands: []clicontract.Command{newMemoizedFlagsCommand("job:memoized")}})
    if nil == runner {
        t.Fatalf("expected the runner built")
    }
}

func TestRunnerCommand_ANilFlagIsRefusedAtConstruction(t *testing.T) {
    for _, flags := range [][]clicontract.Flag{
        {&clicontract.StringFlag{Name: "real"}, nil},
        {&clicontract.StringFlag{Name: "real"}, (*clicontract.IntFlag)(nil)},
    } {
        command := &memoizedFlagsCommand{commandName: "job:nil-flag", flags: flags}
        configuration := NewConfiguration().
            Schedule("job:nil-flag", EntryConfig{Schedule: &Schedule{Minute: "0"}})

        func() {
            defer func() {
                recovered := recover()
                if nil == recovered {
                    t.Fatal("expected a panic for a command answering a nil flag")
                }

                recoveredErr, isError := recovered.(error)
                if false == isError {
                    t.Fatalf("expected the panic value to be an error, got %T", recovered)
                }

                if false == errors.Is(recoveredErr, ErrNilRunnerCommandFlag) {
                    t.Fatalf("expected ErrNilRunnerCommandFlag, got %v", recoveredErr)
                }
            }()

            NewRunnerCommand(configuration, RunnerConfig{Commands: []clicontract.Command{command}})
        }()
    }
}

type freshFlagsCommand struct {
    memoizedFlagsCommand
}

func (instance *freshFlagsCommand) Flags() []clicontract.Flag {
    return []clicontract.Flag{
        &clicontract.IntFlag{Name: "batch-size", Value: 100},
    }
}

func TestRunnerCommand_FreshFlagInstancesAreAcceptedAtConstruction(t *testing.T) {
    configuration := NewConfiguration().
        Schedule("job:fresh", EntryConfig{Schedule: &Schedule{Minute: "0"}})

    runner := NewRunnerCommand(configuration, RunnerConfig{Commands: []clicontract.Command{&freshFlagsCommand{memoizedFlagsCommand: memoizedFlagsCommand{commandName: "job:fresh"}}}})
    if nil == runner {
        t.Fatalf("expected the runner built")
    }
}

func TestLoadLocation_RefusalCarriesTheStandardLibrarysReason(t *testing.T) {
    _, loadErr := loadLocation("Not/AZone")
    if false == errors.Is(loadErr, ErrUnknownTimezone) {
        t.Fatalf("expected ErrUnknownTimezone, got %v", loadErr)
    }

    melodyErr, isMelodyErr := loadErr.(*exception.Error)
    if false == isMelodyErr {
        t.Fatalf("expected an exception error, got %v", loadErr)
    }

    loadReason, isString := melodyErr.Context()["loadError"].(string)
    if false == isString || "" == loadReason {
        t.Fatalf("expected the standard library's reason in the context, got %v", melodyErr.Context())
    }
}

type cyclicChainError struct {
    next error
}

func (instance *cyclicChainError) Error() string {
    return "cyclic link"
}

func (instance *cyclicChainError) Unwrap() error {
    return instance.next
}

func newCyclicChainError() *cyclicChainError {
    first := &cyclicChainError{}
    first.next = &cyclicChainError{next: first}

    return first
}

func assertReturnsOnACyclicChain(t *testing.T, callback func()) {
    t.Helper()

    done := make(chan struct{})
    go func() {
        defer close(done)
        callback()
    }()

    select {
    case <-done:
    case <-time.After(5 * time.Second):
        t.Fatal("expected the call to return on an error chain that reaches itself")
    }
}

func TestRunnerFailureDoors_ReturnOnACyclicChain(t *testing.T) {
    cancelledContext, cancel := context.WithCancel(context.Background())
    cancel()
    cancelledRuntime := newRunnerTestRuntime(cancelledContext)

    assertReturnsOnACyclicChain(t, func() {
        if true == isShutdownCancellation(cancelledRuntime, newCyclicChainError()) {
            t.Error("expected a chain without a cancellation to read as a failure")
        }

        if nil == withSiblingFailure(map[string]any{}, "close", newCyclicChainError()) {
            t.Error("expected the merged context")
        }

        if false == isShutdownCancellation(cancelledRuntime, errors.Join(context.Canceled, newCyclicChainError())) {
            t.Error("expected a cancellation on a cyclic chain to read as the shutdown")
        }
    })
}

func TestWithSiblingFailure_RendersEachLinkOfACyclicChainOnce(t *testing.T) {
    merged := withSiblingFailure(map[string]any{}, "close", newCyclicChainError())

    causeChain, isCauseChain := merged["closeCauseChain"].([]string)
    if false == isCauseChain || 2 != len(causeChain) {
        t.Fatalf("expected the two links of the cycle once each, got %v", merged["closeCauseChain"])
    }
}

func TestInvoke_AClosedRunScopeFailsTheRunBeforeTheCommand(t *testing.T) {
    job := newRecordingCommand("job:top")

    configuration := NewConfiguration().
        Schedule("job:top", EntryConfig{Schedule: &Schedule{Minute: "0"}})

    runner := NewRunnerCommand(configuration, RunnerConfig{Commands: []clicontract.Command{job}})

    serviceContainer := container.NewContainer(container.ContainerConfig{})
    closedScope := serviceContainer.NewScope()
    _ = closedScope.CloseWithContext(context.Background())

    invokeErr := runner.invokeRun(runtime.NewRun(context.Background(), closedScope), runner.entries[0], logging.GenerateProcessId())
    if false == errors.Is(invokeErr, container.ErrScopeClosed) || false == strings.Contains(invokeErr.Error(), "could not be opened") {
        t.Fatalf("expected the run refused on its closed scope, got %v", invokeErr)
    }

    if "job:top" != exception.LogContext(invokeErr, exception.LogContextOptions{})["commandName"] {
        t.Fatalf("expected the refusal to name the command, got %v", exception.LogContext(invokeErr, exception.LogContextOptions{}))
    }

    if 0 != job.runCount {
        t.Fatalf("expected the command not run, ran %d", job.runCount)
    }
}

type wedgedCloseService struct {
    release chan struct{}
}

func (instance *wedgedCloseService) CloseWithContext(closeContext context.Context) error {
    <-instance.release

    return nil
}

func TestRunnerCommand_InvokeStopsWaitingOnAChildScopeCloseThatIgnoresItsContext(t *testing.T) {
    job := newRecordingCommand("job:top")
    job.resolveName = failingCloseServiceName

    configuration := NewConfiguration().
        Schedule("job:top", EntryConfig{Schedule: &Schedule{Minute: "0"}})

    runner := NewRunnerCommand(configuration, RunnerConfig{Commands: []clicontract.Command{job}, ScopeCloseTimeout: bound.Of(50 * time.Millisecond)})

    release := make(chan struct{})
    defer close(release)

    serviceContainer := container.NewContainer(container.ContainerConfig{ScopeTeardownTimeout: bound.UnlimitedDuration()})
    serviceContainer.MustRegisterScoped(
        failingCloseServiceName,
        func(resolver containercontract.Resolver) (*wedgedCloseService, error) {
            return &wedgedCloseService{release: release}, nil
        },
        container.RegisterOptions{},
    )

    finished := make(chan error, 1)
    go func() {
        finished <- runner.invokeRun(runtime.NewRun(context.Background(), serviceContainer.NewScope()), runner.entries[0], logging.GenerateProcessId())
    }()

    select {
    case invokeErr := <-finished:
        if nil == invokeErr || false == strings.Contains(fmt.Sprintf("%v", exception.LogContext(invokeErr, exception.LogContextOptions{})), "did not return within its bound") {
            t.Fatalf("expected the abandoned close reported, got %v", invokeErr)
        }
    case <-time.After(5 * time.Second):
        t.Fatal("expected the run to stop waiting on the wedged scope close at its bound")
    }
}

func TestNewRunnerCommand_ResolvesTheScopeCloseTimeout(t *testing.T) {
    configuration := NewConfiguration().Schedule("job:top", EntryConfig{Schedule: &Schedule{Minute: "0"}})
    job := newRecordingCommand("job:top")

    if container.DefaultScopeTeardownTimeout != NewRunnerCommand(configuration, RunnerConfig{Commands: []clicontract.Command{job}}).scopeCloseTimeout {
        t.Fatal("expected the scope close timeout to default to the container's scope teardown timeout")
    }

    defer func() {
        recoveredErr, isError := recover().(error)
        if false == isError || runnerScopeCloseTimeoutRule.Name != exception.LogContext(recoveredErr, exception.LogContextOptions{})["field"] {
            t.Fatalf("expected an unlimited scope close timeout refused naming the field, got %v", recoveredErr)
        }
    }()

    NewRunnerCommand(configuration, RunnerConfig{Commands: []clicontract.Command{job}, ScopeCloseTimeout: bound.UnlimitedDuration()})
}

func TestRunnerCommand_ACancellationReadyWithTheTimerDispatchesNothing(t *testing.T) {
    ran := make(chan struct{}, 64)
    job := &signalingCommand{commandName: "job:every", ran: ran}

    configuration := NewConfiguration().Schedule("job:every", EntryConfig{})
    runner := NewRunnerCommand(configuration, RunnerConfig{Commands: []clicontract.Command{job}})

    boundary := time.Date(2026, time.July, 15, 9, 30, 0, 0, time.UTC)
    runner.now = func() time.Time {
        return boundary.Add(-time.Nanosecond)
    }

    for attempt := 0; attempt < 40; attempt++ {
        ctx, cancel := context.WithCancel(context.Background())
        cancel()

        finished := make(chan error, 1)
        go func() {
            finished <- runner.runLoop(newRunnerTestRuntime(ctx), runner.location, nil)
        }()

        select {
        case <-finished:
        case <-time.After(3 * time.Second):
            t.Fatal("runner loop ignored the cancelled context")
        }
    }

    if 0 != len(ran) {
        t.Fatalf("expected no minute dispatched under a cancelled context, %d ran", len(ran))
    }
}

type refusingWriter struct{}

func (instance refusingWriter) Write(_ []byte) (int, error) {
    return 0, errors.New("stdout closed")
}

func TestRunnerCommand_OnceAnswersAReportTheWriterRefused(t *testing.T) {
    job := newRecordingCommand("job:top")

    configuration := NewConfiguration().Schedule("job:top", EntryConfig{Schedule: &Schedule{Minute: "0"}})

    runner := NewRunnerCommand(configuration, RunnerConfig{Commands: []clicontract.Command{job}})
    runner.now = func() time.Time {
        return time.Date(2026, time.July, 15, 9, 0, 0, 0, time.UTC)
    }

    runErr := melodycli.DispatchCommand(context.Background(), runner, newRunnerTestRuntime(context.Background()), []string{runner.Name(), "--once"}, refusingWriter{}, melodycli.DispatchOptions{})
    if nil == runErr || false == strings.Contains(runErr.Error(), "stdout closed") {
        t.Fatalf("expected the refused text report answered, got %v", runErr)
    }

    if 1 != job.runCount {
        t.Fatalf("expected the due command run before the report, ran %d", job.runCount)
    }
}

func TestRunnerCommand_TheDocumentRedactsASecretFlagsValueAndTheDoorKeepsIt(t *testing.T) {
    arguments := []string{"--format=json", "--db-password=s3cret", "--api-token", "t0ken", "--verbose", "plain"}

    for _, unredacted := range []bool{false, true} {
        job := newRecordingCommand("job:top")

        configuration := NewConfiguration().
            Schedule("job:top", EntryConfig{Schedule: &Schedule{Minute: "0"}, Arguments: arguments})

        runner := NewRunnerCommand(configuration, RunnerConfig{Commands: []clicontract.Command{job}, ArgumentsUnredacted: unredacted})
        runner.now = func() time.Time {
            return time.Date(2026, time.July, 15, 9, 0, 0, 0, time.UTC)
        }

        buffer := &bytes.Buffer{}

        _ = newRunnerDispatch(runner, nil, buffer).Run(context.Background(), []string{runner.Name(), "--once", "--format=json"})

        document := buffer.String()
        if false == strings.Contains(document, "--db-password") {
            t.Fatalf("expected the document to name the entry's arguments, got %s", document)
        }
        if false == unredacted {
            if true == strings.Contains(document, "s3cret") || true == strings.Contains(document, "t0ken") {
                t.Fatalf("expected the secret flags' values redacted, got %s", document)
            }

            if false == strings.Contains(document, `"--db-password=\u003credacted\u003e"`) && false == strings.Contains(document, `"--db-password=<redacted>"`) {
                t.Fatalf("expected the flag kept with its value redacted, got %s", document)
            }

            if false == strings.Contains(document, `"plain"`) || false == strings.Contains(document, `"--format=json"`) {
                t.Fatalf("expected the other arguments whole, got %s", document)
            }

            continue
        }

        if false == strings.Contains(document, "s3cret") || false == strings.Contains(document, "t0ken") {
            t.Fatalf("expected ArgumentsUnredacted to keep the values, got %s", document)
        }
    }
}

func TestReportedArgumentsOf_RedactsTheUserInformationOfAUrlWhateverCarriesIt(t *testing.T) {
    reported := reportedArgumentsOf([]string{"--broker=amqp://user:s3cr%40t@rabbit:5672/", "--url", "https://user:p@ss/word@host/path", "postgres://u:p@db/app", "--limit=5", "https://host/plain"}, false)
    expected := []string{"--broker=amqp://<redacted>@rabbit:5672/", "--url", "https://<redacted>@host/path", "postgres://<redacted>@db/app", "--limit=5", "https://host/plain"}

    if fmt.Sprint(expected) != fmt.Sprint(reported) {
        t.Fatalf("expected %v, got %v", expected, reported)
    }
}

func TestReportedArgumentsOf_RedactsOnlyASecretFlagsValue(t *testing.T) {
    reported := reportedArgumentsOf([]string{"--token", "-Zq3x", "--limit=5", "-pass", "x", "--key=v", "--private-key=k", "--dsn=postgres://user:pass@host/db", "--monkey=1", "--dsn"}, false)
    expected := []string{"--token", RedactedArgumentValue, "--limit=5", "-pass", RedactedArgumentValue, "--key=" + RedactedArgumentValue, "--private-key=" + RedactedArgumentValue, "--dsn=" + RedactedArgumentValue, "--monkey=1", "--dsn"}

    if strings.Join(expected, " ") != strings.Join(reported, " ") {
        t.Fatalf("expected %v, got %v", expected, reported)
    }
}

func TestRunnerCommand_ANilOrTypedNilCommandIsRefusedNamingItsPlace(t *testing.T) {
    var typedNil *recordingCommand

    for name, commands := range map[string][]clicontract.Command{
        "nil":       {newRecordingCommand("job:top"), nil},
        "typed nil": {newRecordingCommand("job:top"), typedNil},
    } {
        t.Run(name, func(t *testing.T) {
            defer func() {
                recoveredErr, isError := recover().(error)
                if false == isError || false == errors.Is(recoveredErr, ErrNilRunnerCommand) {
                    t.Fatalf("expected ErrNilRunnerCommand, got %v", recoveredErr)
                }

                if false == strings.Contains(fmt.Sprintf("%v", exception.LogContext(recoveredErr, exception.LogContextOptions{})), "RunnerConfig.Commands[1]") {
                    t.Fatalf("expected the refusal to name the command's place, got %v", exception.LogContext(recoveredErr, exception.LogContextOptions{}))
                }
            }()

            NewRunnerCommand(NewConfiguration().Schedule("job:top", EntryConfig{Schedule: &Schedule{Minute: "0"}}), RunnerConfig{Commands: commands})
        })
    }
}

func TestReconcileWallClock_ASmallForwardJumpEvaluatesEveryMinuteOnce(t *testing.T) {
    previousTarget := time.Date(2026, time.July, 15, 9, 0, 0, 0, time.UTC)
    current := time.Date(2026, time.July, 15, 9, 4, 0, 0, time.UTC)

    evaluations, _, _ := reconcileWallClock(previousTarget, current, runnerClockJumpResetThresholdRule.Default)

    seen := map[int64]bool{}
    for _, evaluation := range evaluations {
        index := wallMinuteIndex(evaluation.at)
        if true == seen[index] {
            t.Fatalf("expected one evaluation, so one document, per minute, %s evaluated twice", evaluation.at.Format(time.RFC3339))
        }

        seen[index] = true
    }

    last := evaluations[len(evaluations)-1]
    if 4 != last.at.Minute() || false == last.runWildcard || false == last.runFixedTime {
        t.Fatalf("expected the current minute evaluated last for both classes, got %+v", last)
    }
}

func TestRunnerCommand_ARunnerDrivingNoEntryWarnsNothingScheduled(t *testing.T) {
    runner := NewRunnerCommand(NewConfiguration(), RunnerConfig{})
    runner.now = func() time.Time {
        return time.Date(2026, time.July, 15, 9, 0, 0, 0, time.UTC)
    }

    buffer := &bytes.Buffer{}

    if runErr := newRunnerDispatch(runner, nil, buffer).Run(context.Background(), []string{runner.Name(), "--once", "--format=json"}); nil != runErr {
        t.Fatalf("unexpected error running --once: %v", runErr)
    }

    if false == strings.Contains(buffer.String(), `"`+NothingScheduledWarningCode+`"`) {
        t.Fatalf("expected the %s warning in the document, got %s", NothingScheduledWarningCode, buffer.String())
    }
}
