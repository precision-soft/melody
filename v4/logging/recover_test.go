package logging

import (
    "bytes"
    "context"
    "errors"
    "fmt"
    "io"
    nethttp "net/http"
    "os"
    "os/exec"
    "strings"
    "testing"
    "time"

    "github.com/precision-soft/melody/v4/bound"
    "github.com/precision-soft/melody/v4/exception"
    loggingcontract "github.com/precision-soft/melody/v4/logging/contract"
)

const logOnRecoverExitProbeMarker = "MELODY_LOG_ON_RECOVER_EXIT_PROBE"

func TestLogOnRecover_DoesNothingWhenNoPanic(t *testing.T) {
    logger := &captureLogger{}

    func() {
        defer LogOnRecover(logger, RecoverOptions{})
    }()

    if 0 != logger.calls {
        t.Fatalf("expected no log calls")
    }
}

func TestLogOnRecover_LogsExceptionError(t *testing.T) {
    logger := &captureLogger{}

    func() {
        defer LogOnRecover(logger, RecoverOptions{})

        exception.Panic(exception.NewError("boom", map[string]any{"a": "b"}, nil))
    }()

    if 1 != logger.calls {
        t.Fatalf("expected one log call")
    }

    if loggingcontract.LevelError != logger.lastLevel {
        t.Fatalf("unexpected level")
    }

    if "boom" != logger.lastMessage {
        t.Fatalf("unexpected message")
    }

    if "b" != logger.lastContext["a"] {
        t.Fatalf("unexpected context")
    }
}

func TestLogOnRecover_SkipsAlreadyLoggedException(t *testing.T) {
    logger := &captureLogger{}

    func() {
        defer LogOnRecover(logger, RecoverOptions{})

        err := exception.NewError("boom", nil, nil)
        err.MarkAsLogged()

        exception.Panic(err)
    }()

    if 0 != logger.calls {
        t.Fatalf("expected no log calls")
    }
}

func TestLogOnRecover_PanicAgainRePanicsAndMarksLogged(t *testing.T) {
    logger := &captureLogger{}

    defer func() {
        recoveredValue := recover()
        if nil == recoveredValue {
            t.Fatalf("expected panic")
        }

        err, ok := recoveredValue.(*exception.Error)
        if false == ok {
            t.Fatalf("expected *exception.Error")
        }

        if false == err.AlreadyLogged() {
            t.Fatalf("expected error to be marked as logged")
        }
    }()

    func() {
        defer LogOnRecover(logger, RecoverOptions{PanicAgain: true})

        exception.Panic(exception.NewError("boom", nil, nil))
    }()
}

func TestLogOnRecover_DoesNotTerminateTheProcessOnAnExitError(t *testing.T) {
    if "1" == os.Getenv(logOnRecoverExitProbeMarker) {
        logger := &captureLogger{}

        func() {
            defer func() {
                _, _ = os.Stdout.WriteString("deferred-below-ran\n")
            }()

            defer LogOnRecover(logger, RecoverOptions{})

            exception.Exit(
                exception.NewExitError(9, exception.NewError("boom", nil, nil)),
            )
        }()

        if 1 != logger.calls {
            _, _ = os.Stdout.WriteString("expected-one-log-call\n")

            return
        }

        _, _ = os.Stdout.WriteString("survived\n")

        return
    }

    command := exec.Command(
        os.Args[0],
        "-test.run=^TestLogOnRecover_DoesNotTerminateTheProcessOnAnExitError$",
    )
    command.Env = append(os.Environ(), logOnRecoverExitProbeMarker+"=1")

    output, runErr := command.CombinedOutput()
    if nil != runErr {
        t.Fatalf("expected the child to finish normally, got %v with output %q", runErr, string(output))
    }

    if false == strings.Contains(string(output), "survived") {
        t.Fatalf("expected LogOnRecover to log and return, got %q", string(output))
    }

    if false == strings.Contains(string(output), "deferred-below-ran") {
        t.Fatalf("expected the defers registered below LogOnRecover to still run, got %q", string(output))
    }
}

func TestLogOnRecover_ZeroValueExitErrorLogsTheAnomaly(t *testing.T) {
    logger := &captureLogger{}

    func() {
        defer LogOnRecover(logger, RecoverOptions{})

        panic(&exception.ExitError{})
    }()

    if 1 != logger.calls {
        t.Fatalf("expected one record for the anomaly, got %d", logger.calls)
    }

    if false == strings.Contains(logger.lastMessage, "exit requested with no error value") {
        t.Fatalf("expected the anomaly to be named, got %q", logger.lastMessage)
    }
}

func TestLogOnRecover_TypedNilPanicValuesAreLoggedAsPanics(t *testing.T) {
    for _, panicValue := range []any{(*exception.Error)(nil), (*exception.ExitError)(nil)} {
        logger := &captureLogger{}

        func() {
            defer LogOnRecover(logger, RecoverOptions{})

            panic(panicValue)
        }()

        if 1 != logger.calls {
            t.Fatalf("expected one record for %T, got %d", panicValue, logger.calls)
        }

        if "panic" != logger.lastMessage {
            t.Fatalf("expected the plain panic record for %T, got %q", panicValue, logger.lastMessage)
        }
    }
}

func TestLogOnRecover_MarksLoggedWithoutPanicAgain(t *testing.T) {
    err := exception.NewError("boom", nil, nil)

    func() {
        defer LogOnRecover(&captureLogger{}, RecoverOptions{})

        exception.Panic(err)
    }()

    if false == err.AlreadyLogged() {
        t.Fatalf("expected the logged error to be marked")
    }
}

func TestLogOnRecover_ForeignPanicCarriesThePanicStack(t *testing.T) {
    logger := &captureLogger{}

    func() {
        defer LogOnRecover(logger, RecoverOptions{})

        panic(errors.New("boom"))
    }()

    stackValue, hasStack := logger.lastContext["panicStack"]
    if false == hasStack {
        t.Fatalf("expected the panic stack in the record, got %v", logger.lastContext)
    }

    stackText, isString := stackValue.(string)
    if false == isString || false == strings.Contains(stackText, "TestLogOnRecover_ForeignPanicCarriesThePanicStack") {
        t.Fatalf("expected the stack to name the panic site")
    }
}

func TestLogOnRecover_PanicAgainCarriesTheExitErrorOnward(t *testing.T) {
    logger := &captureLogger{}

    defer func() {
        recoveredValue := recover()
        if nil == recoveredValue {
            t.Fatalf("expected the exit error to travel on")
        }

        exitError, isExitError := recoveredValue.(*exception.ExitError)
        if false == isExitError {
            t.Fatalf("expected *exception.ExitError, got %T", recoveredValue)
        }

        if 9 != exitError.ExitCode() {
            t.Fatalf("expected the exit code to survive, got %d", exitError.ExitCode())
        }

        if 1 != logger.calls {
            t.Fatalf("expected the exit error to be logged once, got %d", logger.calls)
        }
    }()

    func() {
        defer LogOnRecover(logger, RecoverOptions{PanicAgain: true})

        exception.Exit(
            exception.NewExitError(9, exception.NewError("boom", nil, nil)),
        )
    }()
}

func TestEchoExitToStderr_WritesOneLineForNonZeroExit(t *testing.T) {
    readEnd, writeEnd, pipeErr := os.Pipe()
    if nil != pipeErr {
        t.Fatalf("unexpected pipe error: %v", pipeErr)
    }

    originalStderr := os.Stderr
    os.Stderr = writeEnd
    defer func() {
        os.Stderr = originalStderr
    }()

    echoExitToStderr(exception.NewError("http server error", nil, nil), 1, 8)

    _ = writeEnd.Close()
    os.Stderr = originalStderr

    output, readErr := io.ReadAll(readEnd)
    if nil != readErr {
        t.Fatalf("unexpected read error: %v", readErr)
    }

    if false == strings.Contains(string(output), "melody: exiting with code 1") || false == strings.Contains(string(output), "http server error") {
        t.Fatalf("expected the exit echo line on stderr, got %q", string(output))
    }
}

func TestEchoExitToStderr_StaysSilentForZeroExit(t *testing.T) {
    readEnd, writeEnd, pipeErr := os.Pipe()
    if nil != pipeErr {
        t.Fatalf("unexpected pipe error: %v", pipeErr)
    }

    originalStderr := os.Stderr
    os.Stderr = writeEnd
    defer func() {
        os.Stderr = originalStderr
    }()

    echoExitToStderr(exception.NewError("clean exit", nil, nil), 0, 8)

    _ = writeEnd.Close()
    os.Stderr = originalStderr

    output, readErr := io.ReadAll(readEnd)
    if nil != readErr {
        t.Fatalf("unexpected read error: %v", readErr)
    }

    if "" != string(output) {
        t.Fatalf("expected no stderr echo for a zero exit code, got %q", string(output))
    }
}

func TestResolveRecoveredExit_ZeroValueExitErrorIsNotHonoredAsAnExit(t *testing.T) {
    err, exitCode, needsLogging := resolveRecoveredExit(&exception.ExitError{}, 1)

    if nil == err {
        t.Fatalf("expected a substitute error for an exit error carrying an out-of-range code")
    }

    if false == strings.Contains(err.Error(), "exit error carries an out-of-range exit code") {
        t.Fatalf("expected the substitute error to name the anomaly, got %q", err.Error())
    }

    if 1 != exitCode {
        t.Fatalf("expected the caller's exit code instead of the zero value's own 0, got %d", exitCode)
    }

    if false == needsLogging {
        t.Fatalf("expected the anomaly to be logged")
    }
}

func TestResolveRecoveredExit_OutOfRangeExitErrorCarriesItsErrorValueAsTheCause(t *testing.T) {
    err, exitCode, needsLogging := resolveRecoveredExit(&exception.ExitError{}, 3)

    if 3 != exitCode {
        t.Fatalf("expected the caller's exit code, got %d", exitCode)
    }

    if nil == err || false == needsLogging {
        t.Fatalf("expected a substitute error pending logging")
    }

    if nil != err.Unwrap() {
        t.Fatalf("expected no cause for a wrapper carrying no error value, got %v", err.Unwrap())
    }
}

func TestResolveRecoveredExit_ExitErrorKeepsItsCodeAndLogsOnce(t *testing.T) {
    carried := exception.NewError("carried", nil, nil)

    err, exitCode, needsLogging := resolveRecoveredExit(exception.NewExitError(7, carried), 1)

    if carried != err {
        t.Fatalf("expected the carried error back")
    }

    if 7 != exitCode {
        t.Fatalf("expected the exit error's own code, got %d", exitCode)
    }

    if false == needsLogging {
        t.Fatalf("expected an unlogged exit error to need logging")
    }

    carried.MarkAsLogged()

    _, _, needsLoggingAgain := resolveRecoveredExit(exception.NewExitError(7, carried), 1)
    if true == needsLoggingAgain {
        t.Fatalf("expected an already-logged exit error not to be logged again")
    }
}

func TestResolveRecoveredExit_AlreadyLoggedErrorIsNotLoggedAgain(t *testing.T) {
    loggedErr := exception.NewError("already reported", nil, nil)
    loggedErr.MarkAsLogged()

    err, exitCode, needsLogging := resolveRecoveredExit(loggedErr, 3)

    if loggedErr != err {
        t.Fatalf("expected the same error back")
    }

    if 3 != exitCode {
        t.Fatalf("expected the caller's exit code, got %d", exitCode)
    }

    if true == needsLogging {
        t.Fatalf("expected no second logging")
    }
}

func TestResolveRecoveredExit_UnloggedErrorNeedsLogging(t *testing.T) {
    plainErr := exception.NewError("fresh", nil, nil)

    err, exitCode, needsLogging := resolveRecoveredExit(plainErr, 4)

    if plainErr != err || 4 != exitCode || false == needsLogging {
        t.Fatalf("expected the fresh error back with the caller's code and a pending log")
    }
}

func TestResolveRecoveredExit_WrapsAForeignErrorAndAPlainValue(t *testing.T) {
    foreignErr, _, foreignNeedsLogging := resolveRecoveredExit(io.ErrUnexpectedEOF, 5)
    if nil == foreignErr || false == strings.Contains(foreignErr.Error(), io.ErrUnexpectedEOF.Error()) || false == foreignNeedsLogging {
        t.Fatalf("expected the foreign error to be wrapped and logged, got %v", foreignErr)
    }

    valueErr, _, valueNeedsLogging := resolveRecoveredExit("boom", 5)
    if nil == valueErr || false == strings.Contains(valueErr.Error(), "panic") || false == valueNeedsLogging {
        t.Fatalf("expected the plain value to become a panic error, got %v", valueErr)
    }
}

func TestResolveRecoveredExit_TypedNilValuesNormalizeAsPanics(t *testing.T) {
    for _, recoveredValue := range []any{(*exception.Error)(nil), (*exception.ExitError)(nil)} {
        err, exitCode, needsLogging := resolveRecoveredExit(recoveredValue, 7)

        if nil == err || "panic" != err.Message() {
            t.Fatalf("expected the plain panic record for %T, got %v", recoveredValue, err)
        }

        if 7 != exitCode {
            t.Fatalf("expected the caller's exit code for %T, got %d", recoveredValue, exitCode)
        }

        if false == needsLogging {
            t.Fatalf("expected the anomaly to be logged for %T", recoveredValue)
        }
    }
}

type recoveredMessagePanicsError struct{}

func (instance recoveredMessagePanicsError) Error() string {
    panic("Error() panics")
}

func TestResolveRecoveredExit_AnErrorWhoseMessagePanicsIsStillResolved(t *testing.T) {
    err, exitCode, needsLogging := resolveRecoveredExit(recoveredMessagePanicsError{}, 5)

    if nil == err || false == strings.Contains(err.Message(), "error message panicked") {
        t.Fatalf("expected the recovered rendering as the message, got %v", err)
    }

    if 5 != exitCode || false == needsLogging {
        t.Fatalf("expected the caller's exit code and a record, got %d %v", exitCode, needsLogging)
    }
}

func TestLogOnRecover_AnErrorWhoseMessagePanicsIsStillRecorded(t *testing.T) {
    logger := &captureLogger{}

    func() {
        defer LogOnRecover(logger, RecoverOptions{})

        panic(recoveredMessagePanicsError{})
    }()

    if 1 != logger.calls || false == strings.Contains(logger.lastMessage, "error message panicked") {
        t.Fatalf("expected one record carrying the recovered rendering, got %d %q", logger.calls, logger.lastMessage)
    }
}

func TestResolveRecoveredExit_ForeignErrorCarriesThePanicStack(t *testing.T) {
    err, _, _ := resolveRecoveredExit(errors.New("boom"), 5)

    if nil == err {
        t.Fatalf("expected an error")
    }

    stackValue, hasStack := err.Context()["panicStack"]
    if false == hasStack {
        t.Fatalf("expected the panic stack in the context")
    }

    if stackText, isString := stackValue.(string); false == isString || "" == stackText {
        t.Fatalf("expected a non-empty stack text")
    }
}

const exitHandlerShieldProbeMarker = "MELODY_EXIT_HANDLER_SHIELD_PROBE"

type panickingProbeLogger struct{}

func (instance *panickingProbeLogger) Log(level loggingcontract.Level, message string, context loggingcontract.Context) {
    panic("logger died while writing the record")
}

func (instance *panickingProbeLogger) Debug(message string, context loggingcontract.Context) {
    instance.Log(loggingcontract.LevelDebug, message, context)
}

func (instance *panickingProbeLogger) Info(message string, context loggingcontract.Context) {
    instance.Log(loggingcontract.LevelInfo, message, context)
}

func (instance *panickingProbeLogger) Warning(message string, context loggingcontract.Context) {
    instance.Log(loggingcontract.LevelWarning, message, context)
}

func (instance *panickingProbeLogger) Error(message string, context loggingcontract.Context) {
    instance.Log(loggingcontract.LevelError, message, context)
}

func (instance *panickingProbeLogger) Emergency(message string, context loggingcontract.Context) {
    instance.Log(loggingcontract.LevelEmergency, message, context)
}

func (instance *panickingProbeLogger) Enabled(level loggingcontract.Level) bool {
    return true
}

func (instance *panickingProbeLogger) CauseChainDepth() int {
    return 8
}

func TestLogOnRecoverAndExit_ShieldsTheHookAndTheRecord(t *testing.T) {
    if "hook" == os.Getenv(exitHandlerShieldProbeMarker) {
        LogOnRecoverAndExit(
            &captureLogger{},
            exception.NewExitError(9, exception.NewError("boom", nil, nil)),
            1,
            ExitOptions{
                BeforeExit: func(_ context.Context) {
                    panic("teardown died")
                },
            },
        )

        return
    }

    if "logger" == os.Getenv(exitHandlerShieldProbeMarker) {
        LogOnRecoverAndExit(
            &panickingProbeLogger{},
            exception.NewExitError(9, exception.NewError("boom", nil, nil)),
            1,
            ExitOptions{},
        )

        return
    }

    for _, probeMode := range []string{"hook", "logger"} {
        command := exec.Command(
            os.Args[0],
            "-test.run=^TestLogOnRecoverAndExit_ShieldsTheHookAndTheRecord$",
        )
        command.Env = append(os.Environ(), exitHandlerShieldProbeMarker+"="+probeMode)

        output, runErr := command.CombinedOutput()

        var exitErr *exec.ExitError
        if false == errors.As(runErr, &exitErr) {
            t.Fatalf("[%s] expected the child to exit non-zero, got %v with output %q", probeMode, runErr, string(output))
        }

        if 9 != exitErr.ExitCode() {
            t.Fatalf("[%s] expected the deliberate exit code 9 to survive the panic, got %d with output %q", probeMode, exitErr.ExitCode(), string(output))
        }

        if false == strings.Contains(string(output), "melody: exiting with code 9") {
            t.Fatalf("[%s] expected the stderr echo to survive the panic, got %q", probeMode, string(output))
        }

        if false == strings.Contains(string(output), "melody: panic while") {
            t.Fatalf("[%s] expected the shielded step to report its own panic, got %q", probeMode, string(output))
        }
    }
}

const exitHandlerBudgetProbeMarker = "MELODY_EXIT_HANDLER_BUDGET_PROBE"

func TestLogOnRecoverAndExit_AnAbsentBudgetDoesNotDisarmTheShield(t *testing.T) {
    blockForever := func(_ context.Context) {
        select {}
    }

    if "declared-none" == os.Getenv(exitHandlerBudgetProbeMarker) {
        exitStepBudget = 200 * time.Millisecond

        LogOnRecoverAndExit(
            &captureLogger{},
            exception.NewExitError(9, exception.NewError("boom", nil, nil)),
            1,
            ExitOptions{
                BeforeExit: blockForever,
            },
        )

        return
    }

    if "declared-positive" == os.Getenv(exitHandlerBudgetProbeMarker) {
        exitStepBudget = 30 * time.Second

        LogOnRecoverAndExit(
            &captureLogger{},
            exception.NewExitError(9, exception.NewError("boom", nil, nil)),
            1,
            ExitOptions{
                BeforeExit:       blockForever,
                BeforeExitBudget: bound.Of(200 * time.Millisecond),
            },
        )

        return
    }

    probeModes := []struct {
        mode           string
        expectedFigure string
    }{
        {mode: "declared-none", expectedFigure: "did not return within 200ms"},
        {mode: "declared-positive", expectedFigure: "did not return within 200ms"},
    }

    for _, probeMode := range probeModes {
        probeContext, cancelProbe := context.WithTimeout(context.Background(), 20*time.Second)

        command := exec.CommandContext(
            probeContext,
            os.Args[0],
            "-test.run=^TestLogOnRecoverAndExit_AnAbsentBudgetDoesNotDisarmTheShield$",
        )
        command.Env = append(os.Environ(), exitHandlerBudgetProbeMarker+"="+probeMode.mode)

        output, runErr := command.CombinedOutput()

        probeDeadlinePassed := errors.Is(probeContext.Err(), context.DeadlineExceeded)
        cancelProbe()

        if true == probeDeadlinePassed {
            t.Fatalf("[%s] the child never exited: a blocked before-exit hook left os.Exit unreachable, output %q", probeMode.mode, string(output))
        }

        var exitErr *exec.ExitError
        if false == errors.As(runErr, &exitErr) {
            t.Fatalf("[%s] expected the child to exit non-zero, got %v with output %q", probeMode.mode, runErr, string(output))
        }

        if 9 != exitErr.ExitCode() {
            t.Fatalf("[%s] expected the deliberate exit code 9 to be reached past the blocked hook, got %d with output %q", probeMode.mode, exitErr.ExitCode(), string(output))
        }

        if false == strings.Contains(string(output), probeMode.expectedFigure) {
            t.Fatalf("[%s] expected the abandonment to name %q, got %q", probeMode.mode, probeMode.expectedFigure, string(output))
        }
    }
}

const logOnRecoverAndExitProbeMarker = "MELODY_LOG_ON_RECOVER_AND_EXIT_PROBE"

func TestLogOnRecoverAndExit_TakesTheExitCodeOfTheRecoveredValue(t *testing.T) {
    if "1" == os.Getenv(logOnRecoverAndExitProbeMarker) {
        LogOnRecoverAndExit(
            &captureLogger{},
            exception.NewExitError(9, exception.NewError("boom", nil, nil)),
            1,
            ExitOptions{},
        )

        return
    }

    command := exec.Command(
        os.Args[0],
        "-test.run=^TestLogOnRecoverAndExit_TakesTheExitCodeOfTheRecoveredValue$",
    )
    command.Env = append(os.Environ(), logOnRecoverAndExitProbeMarker+"=1")

    output, runErr := command.CombinedOutput()

    var exitErr *exec.ExitError
    if false == errors.As(runErr, &exitErr) {
        t.Fatalf("expected the child to exit non-zero, got %v with output %q", runErr, string(output))
    }

    if 9 != exitErr.ExitCode() {
        t.Fatalf("expected the carried exit code 9, got %d with output %q", exitErr.ExitCode(), string(output))
    }

    if false == strings.Contains(string(output), "melody: exiting with code 9") {
        t.Fatalf("expected the stderr echo, got %q", string(output))
    }
}

func TestLogOnRecoverAndExit_WithoutAPanic_DoesNothing(t *testing.T) {
    logger := &captureLogger{}

    hookRan := false

    LogOnRecoverAndExit(
        logger,
        nil,
        1,
        ExitOptions{
            BeforeExit: func(_ context.Context) {
                hookRan = true
            },
        },
    )

    if 0 != logger.calls {
        t.Fatalf("expected no record without a panic, got %d", logger.calls)
    }

    if true == hookRan {
        t.Fatalf("expected the before-exit hook not to run without a panic")
    }
}

func TestLogOnRecover_AlreadyLoggedException_RePanicsWithoutASecondRecord(t *testing.T) {
    logger := &captureLogger{}

    alreadyLogged := exception.NewError("boom", nil, nil)
    alreadyLogged.MarkAsLogged()

    defer func() {
        recoveredValue := recover()

        if alreadyLogged != recoveredValue {
            t.Fatalf("expected the same error to be re-panicked, got %#v", recoveredValue)
        }

        if 0 != logger.calls {
            t.Fatalf("expected no second record for an already-logged error, got %d", logger.calls)
        }
    }()

    func() {
        defer LogOnRecover(logger, RecoverOptions{PanicAgain: true})

        panic(alreadyLogged)
    }()
}

func TestLogOnRecover_PanicAgainHandsTheAbortSentinelOnUnchangedAndUnrecorded(t *testing.T) {
    logger := &captureLogger{}

    defer func() {
        recoveredValue := recover()

        if nethttp.ErrAbortHandler != recoveredValue {
            t.Fatalf("expected net/http's abort sentinel itself, matched by identity, got %#v", recoveredValue)
        }

        if 0 != logger.calls {
            t.Fatalf("expected no record for an aborted handler, got %d", logger.calls)
        }
    }()

    func() {
        defer LogOnRecover(logger, RecoverOptions{PanicAgain: true})

        panic(nethttp.ErrAbortHandler)
    }()
}

func TestLogOnRecover_TypedNilForeignError_IsLoggedAsAPanicValue(t *testing.T) {
    logger := &captureLogger{}

    func() {
        defer LogOnRecover(logger, RecoverOptions{})

        panic(error((*typedNilProbeError)(nil)))
    }()

    if 1 != logger.calls {
        t.Fatalf("expected one record, got %d", logger.calls)
    }

    if "panic" != logger.lastMessage {
        t.Fatalf("expected the plain panic record, got %q", logger.lastMessage)
    }

    if nil == logger.lastContext["panicStack"] {
        t.Fatalf("expected the panic stack to travel with the record")
    }
}

func TestResolveRecoveredExit_TypedNilForeignError_NormalizesAsAPanicValue(t *testing.T) {
    err, exitCode, needsLogging := resolveRecoveredExit(error((*typedNilProbeError)(nil)), 4)

    if nil == err || "panic" != err.Message() {
        t.Fatalf("expected the plain panic record, got %v", err)
    }

    if 4 != exitCode {
        t.Fatalf("expected the caller's exit code, got %d", exitCode)
    }

    if false == needsLogging {
        t.Fatalf("expected the anomaly to still need logging")
    }
}

func TestLogOnRecover_PlainValuePanic_CarriesTheValueAndTheStack(t *testing.T) {
    logger := &captureLogger{}

    func() {
        defer LogOnRecover(logger, RecoverOptions{})

        panic("a plain string")
    }()

    if 1 != logger.calls {
        t.Fatalf("expected one record, got %d", logger.calls)
    }

    if "a plain string" != logger.lastContext["value"] {
        t.Fatalf("expected the panic value in the context, got %v", logger.lastContext["value"])
    }

    if nil == logger.lastContext["panicStack"] {
        t.Fatalf("expected the panic stack to travel with the record")
    }
}

func TestLogOnRecover_AlreadyLoggedHttpException_ProducesNoSecondRecord(t *testing.T) {
    httpException := exception.NewHttpException(500, "already reported")

    _ = exception.MarkLogged(httpException)

    logger := &captureLogger{}

    func() {
        defer LogOnRecover(logger, RecoverOptions{})

        panic(httpException)
    }()

    if 0 != logger.calls {
        t.Fatalf("expected the mark to suppress the record, got %d record(s): %q", logger.calls, logger.lastMessage)
    }
}

func TestLogOnRecover_AlreadyLoggedHttpException_RePanicsTheMarkedValueUnchanged(t *testing.T) {
    httpException := exception.NewHttpException(500, "already reported")

    _ = exception.MarkLogged(httpException)

    logger := &captureLogger{}

    var rePanicked any

    func() {
        defer func() {
            rePanicked = recover()
        }()

        defer LogOnRecover(logger, RecoverOptions{PanicAgain: true})

        panic(httpException)
    }()

    if 0 != logger.calls {
        t.Fatalf("expected no record, got %d", logger.calls)
    }

    rePanickedHttpException, isHttpException := rePanicked.(*exception.HttpException)
    if false == isHttpException {
        t.Fatalf("expected the http exception to be re-panicked unchanged, got %T", rePanicked)
    }

    if httpException != rePanickedHttpException {
        t.Fatalf("expected the very value that carries the mark, got a different instance")
    }

    if false == rePanickedHttpException.AlreadyLogged() {
        t.Fatalf("expected the re-panicked value to still carry the mark")
    }
}

func TestResolveRecoveredExit_AlreadyLoggedHttpExceptionIsNotLoggedAgain(t *testing.T) {
    httpException := exception.NewHttpException(500, "already reported")

    _ = exception.MarkLogged(httpException)

    err, exitCode, needsLogging := resolveRecoveredExit(httpException, 9)

    if true == needsLogging {
        t.Fatalf("expected the mark to spare the record at the exit boundary")
    }

    if 9 != exitCode {
        t.Fatalf("expected the caller's exit code, got %d", exitCode)
    }

    if nil == err {
        t.Fatalf("expected an error for the stderr echo even when the record is spared")
    }
}

func TestLogOnRecover_UnmarkedHttpException_IsStillLogged(t *testing.T) {
    httpException := exception.NewHttpException(500, "never reported")

    logger := &captureLogger{}

    func() {
        defer LogOnRecover(logger, RecoverOptions{})

        panic(httpException)
    }()

    if 1 != logger.calls {
        t.Fatalf("expected one record for an unmarked http exception, got %d", logger.calls)
    }
}

func TestLogOnRecoverAndExit_RefusesAnOutOfRangeExitCode(t *testing.T) {
    for _, outOfRangeCode := range []int{0, -1, 256} {
        func() {
            defer func() {
                recoveredValue := recover()
                if nil == recoveredValue {
                    t.Fatalf("expected the out-of-range exit code %d to be refused", outOfRangeCode)
                }

                recoveredErr, isError := recoveredValue.(error)
                if false == isError || false == strings.Contains(recoveredErr.Error(), "exit code out of range") {
                    t.Fatalf("expected the refusal to name the rule for code %d, got %v", outOfRangeCode, recoveredValue)
                }
            }()

            LogOnRecoverAndExit(&captureLogger{}, nil, outOfRangeCode, ExitOptions{})
        }()
    }
}

func TestLogOnRecoverAndExit_AcceptsTheRangeBoundsOnTheHealthyPass(t *testing.T) {
    for _, validCode := range []int{1, 255} {
        LogOnRecoverAndExit(&captureLogger{}, nil, validCode, ExitOptions{})
    }
}

const zeroValueExitErrorProbeMarker = "MELODY_ZERO_VALUE_EXIT_ERROR_PROBE"

func TestLogOnRecoverAndExit_ZeroValueExitErrorExitsWithTheCallersCode(t *testing.T) {
    if "1" == os.Getenv(zeroValueExitErrorProbeMarker) {
        LogOnRecoverAndExit(
            &captureLogger{},
            &exception.ExitError{},
            1,
            ExitOptions{},
        )

        return
    }

    command := exec.Command(
        os.Args[0],
        "-test.run=^TestLogOnRecoverAndExit_ZeroValueExitErrorExitsWithTheCallersCode$",
    )
    command.Env = append(os.Environ(), zeroValueExitErrorProbeMarker+"=1")

    output, runErr := command.CombinedOutput()

    var exitErr *exec.ExitError
    if false == errors.As(runErr, &exitErr) {
        t.Fatalf("expected the child to exit non-zero instead of reporting success, got %v with output %q", runErr, string(output))
    }

    if 1 != exitErr.ExitCode() {
        t.Fatalf("expected the caller's exit code 1 instead of the zero value's own 0, got %d with output %q", exitErr.ExitCode(), string(output))
    }

    if false == strings.Contains(string(output), "melody: exiting with code 1") {
        t.Fatalf("expected the stderr echo for the normalized exit, got %q", string(output))
    }
}

func TestRunExitStepShielded_AbandonsAStepThatDoesNotReturn(t *testing.T) {
    originalBudget := exitStepBudget
    exitStepBudget = 30 * time.Millisecond
    defer func() {
        exitStepBudget = originalBudget
    }()

    readEnd, writeEnd, pipeErr := os.Pipe()
    if nil != pipeErr {
        t.Fatalf("unexpected pipe error: %v", pipeErr)
    }

    originalStderr := os.Stderr
    os.Stderr = writeEnd
    defer func() {
        os.Stderr = originalStderr
    }()

    helperDone := make(chan struct{})

    go func() {
        defer close(helperDone)

        runExitStepShielded("running the probe teardown", func(_ context.Context) {
            select {}
        })
    }()

    select {
    case <-helperDone:

    case <-time.After(2 * time.Second):
        os.Stderr = originalStderr
        t.Fatalf("expected the shielded step to be abandoned within the budget; the exit handler would hang")
    }

    _ = writeEnd.Close()
    os.Stderr = originalStderr

    output, readErr := io.ReadAll(readEnd)
    if nil != readErr {
        t.Fatalf("unexpected read error: %v", readErr)
    }

    if false == strings.Contains(string(output), "running the probe teardown did not return within") {
        t.Fatalf("expected the abandonment line on stderr, got %q", string(output))
    }
}

func TestRunExitStepShielded_ReportsNothingForAStepThatReturns(t *testing.T) {
    readEnd, writeEnd, pipeErr := os.Pipe()
    if nil != pipeErr {
        t.Fatalf("unexpected pipe error: %v", pipeErr)
    }

    originalStderr := os.Stderr
    os.Stderr = writeEnd
    defer func() {
        os.Stderr = originalStderr
    }()

    stepRan := false
    runExitStepShielded("running the probe teardown", func(_ context.Context) {
        stepRan = true
    })

    _ = writeEnd.Close()
    os.Stderr = originalStderr

    output, readErr := io.ReadAll(readEnd)
    if nil != readErr {
        t.Fatalf("unexpected read error: %v", readErr)
    }

    if false == stepRan {
        t.Fatalf("expected the step to run")
    }

    if "" != string(output) {
        t.Fatalf("expected no stderr line for a step that returned, got %q", string(output))
    }
}

func TestWriteExitCertificate_WritesAnEmergencyRecordWithTheExitCode(t *testing.T) {
    capture := &captureLogger{}

    err := exception.NewError("fatal failure", nil, nil)
    _ = exception.MarkLogged(err)

    writeExitCertificate(capture, err, 3)

    if 1 != capture.calls {
        t.Fatalf("expected one record, got %d", capture.calls)
    }

    if loggingcontract.LevelEmergency != capture.lastLevel {
        t.Fatalf("expected the certificate at emergency level, got %s", capture.lastLevel)
    }

    if "process exiting after unrecovered error" != capture.lastMessage {
        t.Fatalf("unexpected certificate message %q", capture.lastMessage)
    }

    if 3 != capture.lastContext["exitCode"] {
        t.Fatalf("expected the exit code on the certificate, got %v", capture.lastContext["exitCode"])
    }

    if "fatal failure" != capture.lastContext["error"] {
        t.Fatalf("expected the error on the certificate, got %v", capture.lastContext["error"])
    }
}

func TestWriteExitCertificate_PassesAnEmergencyOnlyThreshold(t *testing.T) {
    buffer := &bytes.Buffer{}
    logger := NewJsonLogger(buffer, JsonLoggerConfig{MinLevel: loggingcontract.LevelEmergency})

    writeExitCertificate(logger, exception.NewError("fatal failure", nil, nil), 1)

    if false == strings.Contains(buffer.String(), "process exiting after unrecovered error") {
        t.Fatalf("expected the certificate to pass the emergency threshold, got %q", buffer.String())
    }
}

const exitCertificateProbeMarker = "MELODY_EXIT_CERTIFICATE_PROBE"

func TestLogOnRecoverAndExit_WritesTheCertificateForAnAlreadyLoggedError(t *testing.T) {
    if "1" == os.Getenv(exitCertificateProbeMarker) {
        err := exception.NewError("boom", nil, nil)
        LogError(EmergencyLogger(), err)
        err.MarkAsLogged()

        LogOnRecoverAndExit(EmergencyLogger(), err, 7, ExitOptions{})

        return
    }

    command := exec.Command(
        os.Args[0],
        "-test.run=^TestLogOnRecoverAndExit_WritesTheCertificateForAnAlreadyLoggedError$",
    )
    command.Env = append(os.Environ(), exitCertificateProbeMarker+"=1")

    output, runErr := command.CombinedOutput()

    var exitErr *exec.ExitError
    if false == errors.As(runErr, &exitErr) {
        t.Fatalf("expected the child to exit non-zero, got %v with output %q", runErr, string(output))
    }

    if 7 != exitErr.ExitCode() {
        t.Fatalf("expected exit code 7, got %d with output %q", exitErr.ExitCode(), string(output))
    }

    if false == strings.Contains(string(output), "process exiting after unrecovered error") {
        t.Fatalf("expected the exit certificate for an already-logged error, got %q", string(output))
    }
}

func TestResolveRecoveredExitShielded_ResolvesAValueWhoseUnwrapPanicsUnderItsOwnMessage(t *testing.T) {
    err, resolvedExitCode, needsLogging := resolveRecoveredExitShielded(&panickingResolveError{}, 3)

    if nil == err {
        t.Fatal("expected a record for the value")
    }

    if 3 != resolvedExitCode {
        t.Fatalf("expected the caller's exit code, got %d", resolvedExitCode)
    }

    if false == needsLogging {
        t.Fatal("expected the record to be logged")
    }

    if "a value whose Unwrap panics" != err.Error() {
        t.Fatalf("expected the record to carry the value's own message, got %q", err.Error())
    }

    if _, isProbe := err.CauseErr().(*panickingResolveError); false == isProbe {
        t.Fatalf("expected the value itself as the cause, got %T", err.CauseErr())
    }
}

type panickingResolveError struct{}

func (instance *panickingResolveError) Error() string {
    return "a value whose Unwrap panics"
}

func (instance *panickingResolveError) Unwrap() error {
    var m map[string]string
    m["boom"] = "boom"

    return nil
}

func TestRunShieldedStep_AnswersWhetherTheStepFinished(t *testing.T) {
    if false == RunShieldedStep("a step that returns", ShieldedStepOptions{}, func(_ context.Context) {}) {
        t.Fatalf("expected a returning step to report completion")
    }

    originalBudget := exitStepBudget
    exitStepBudget = 30 * time.Millisecond
    defer func() {
        exitStepBudget = originalBudget
    }()

    release := make(chan struct{})
    defer close(release)

    if true == RunShieldedStep(
        "a step that hangs",
        ShieldedStepOptions{},
        func(_ context.Context) {
            <-release
        },
    ) {
        t.Fatalf("expected a hanging step to be abandoned and reported as unfinished")
    }
}

func TestRunShieldedStep_AnswersFalseForAStepThatPanicked(t *testing.T) {
    if true == RunShieldedStep(
        "a step that panics",
        ShieldedStepOptions{},
        func(_ context.Context) {
            panic("the step exploded")
        },
    ) {
        t.Fatalf("expected a panicking step to be reported as unfinished")
    }
}

const exitEchoStalledProbeMarker = "MELODY_EXIT_ECHO_STALLED_PROBE"

func TestLogOnRecoverAndExit_AStalledStderrDoesNotHoldTheExit(t *testing.T) {
    if "1" == os.Getenv(exitEchoStalledProbeMarker) {
        exitStepBudget = 200 * time.Millisecond

        go func() {
            _, _ = os.Stderr.Write(make([]byte, 1<<20))
        }()
        time.Sleep(200 * time.Millisecond)

        LogOnRecoverAndExit(
            &captureLogger{},
            exception.NewError("the process is dying", nil, nil),
            7,
            ExitOptions{},
        )

        return
    }

    readEnd, writeEnd, pipeErr := os.Pipe()
    if nil != pipeErr {
        t.Fatalf("unexpected pipe error: %v", pipeErr)
    }
    defer func() {
        _ = readEnd.Close()
    }()

    command := exec.Command(
        os.Args[0],
        "-test.run=^TestLogOnRecoverAndExit_AStalledStderrDoesNotHoldTheExit$",
    )
    command.Env = append(os.Environ(), exitEchoStalledProbeMarker+"=1")
    command.Stderr = writeEnd

    if startErr := command.Start(); nil != startErr {
        t.Fatalf("unexpected start error: %v", startErr)
    }

    _ = writeEnd.Close()

    waited := make(chan error, 1)
    go func() {
        waited <- command.Wait()
    }()

    select {
    case runErr := <-waited:
        var exitErr *exec.ExitError
        if false == errors.As(runErr, &exitErr) {
            t.Fatalf("expected the child to exit non-zero, got %v", runErr)
        }

        if 7 != exitErr.ExitCode() {
            t.Fatalf("expected the resolved exit code 7, got %d", exitErr.ExitCode())
        }

    case <-time.After(20 * time.Second):
        _ = command.Process.Kill()

        t.Fatalf("the process never took its exit: the stderr echo held it")
    }
}

func TestRunShieldedStep_AbandonsOnTheBudgetItWasGiven(t *testing.T) {
    originalBudget := exitStepBudget
    exitStepBudget = 10 * time.Second
    defer func() {
        exitStepBudget = originalBudget
    }()

    hangingStep := make(chan struct{})
    defer close(hangingStep)

    answered := make(chan bool, 1)

    go func() {
        answered <- RunShieldedStep(
            "a step that hangs",
            ShieldedStepOptions{Budget: bound.Of(30 * time.Millisecond)},
            func(_ context.Context) {
                <-hangingStep
            },
        )
    }()

    select {
    case completed := <-answered:
        if true == completed {
            t.Fatalf("expected the abandoned step to answer false")
        }

    case <-time.After(2 * time.Second):
        t.Fatalf("expected the declared budget of 30ms to abandon the step, not the package budget of 10s")
    }
}

func TestRunShieldedStep_AnAbsentBudgetIsThePackageBudget(t *testing.T) {
    originalBudget := exitStepBudget
    exitStepBudget = 400 * time.Millisecond
    defer func() {
        exitStepBudget = originalBudget
    }()

    var stepDeadline time.Time
    var hasDeadline bool

    started := time.Now()

    RunShieldedStep("a step that reads its deadline", ShieldedStepOptions{}, func(stepContext context.Context) {
        stepDeadline, hasDeadline = stepContext.Deadline()
    })

    granted := stepDeadline.Sub(started)
    if false == hasDeadline || 300*time.Millisecond <= granted {
        t.Fatalf("expected a deadline at half the package budget of 400ms, got %v (deadline %v)", granted, hasDeadline)
    }
}

func TestRunShieldedStep_AnUnlimitedBudgetWaitsWithoutADeadline(t *testing.T) {
    originalBudget := exitStepBudget
    exitStepBudget = 30 * time.Millisecond
    defer func() {
        exitStepBudget = originalBudget
    }()

    if false == RunShieldedStep(
        "a step that outlives the package budget",
        ShieldedStepOptions{Budget: bound.UnlimitedDuration()},
        func(_ context.Context) {
            time.Sleep(300 * time.Millisecond)
        },
    ) {
        t.Fatal("expected an unlimited budget to install no deadline and wait the step out")
    }
}

func TestRunShieldedStep_ARefusedBudgetIsEchoedAndRunsUnderThePackageBudget(t *testing.T) {
    originalBudget := exitStepBudget
    exitStepBudget = 30 * time.Millisecond
    defer func() {
        exitStepBudget = originalBudget
    }()

    for _, budget := range []bound.Duration{bound.Of(time.Duration(0)), bound.Of(-1 * time.Second), bound.Of(time.Microsecond)} {
        originalStderr := os.Stderr

        reader, writer, pipeErr := os.Pipe()
        if nil != pipeErr {
            t.Fatalf("pipe: %v", pipeErr)
        }

        os.Stderr = writer

        completed := RunShieldedStep(
            "a step that outlives the package budget",
            ShieldedStepOptions{Budget: budget},
            func(_ context.Context) {
                time.Sleep(300 * time.Millisecond)
            },
        )

        writer.Close()
        os.Stderr = originalStderr

        echoed, readErr := io.ReadAll(reader)
        if nil != readErr {
            t.Fatalf("read: %v", readErr)
        }

        if true == completed {
            t.Fatalf("expected the refused budget %v to run the step under the package budget and abandon it", budget)
        }

        if false == strings.Contains(string(echoed), "ShieldedStepOptions.Budget") || false == strings.Contains(string(echoed), "runs under 30ms") {
            t.Fatalf("expected the refusal echoed naming the field and the budget applied, got %q", string(echoed))
        }
    }
}

func TestRunShieldedStep_ARefusedBudgetOnAStalledStderrStillRunsTheStep(t *testing.T) {
    originalBudget := exitStepBudget
    exitStepBudget = 30 * time.Millisecond
    originalStderr := os.Stderr
    defer func() {
        exitStepBudget = originalBudget
        os.Stderr = originalStderr
    }()

    reader, writer, pipeErr := os.Pipe()
    if nil != pipeErr {
        t.Fatalf("pipe: %v", pipeErr)
    }
    defer reader.Close()
    defer writer.Close()

    filled := make(chan struct{})
    go func() {
        defer close(filled)
        _, _ = writer.Write(make([]byte, 1<<20))
    }()
    select {
    case <-filled:
    case <-time.After(200 * time.Millisecond):
    }

    os.Stderr = writer

    stepRan := false
    returned := make(chan bool, 1)
    go func() {
        returned <- RunShieldedStep("a step behind a stalled stderr", ShieldedStepOptions{Budget: bound.Of(time.Duration(0))}, func(_ context.Context) {
            stepRan = true
        })
    }()

    select {
    case completed := <-returned:
        if false == completed || false == stepRan {
            t.Fatalf("expected the step to run to its end, completed %v ran %v", completed, stepRan)
        }
    case <-time.After(2 * time.Second):
        t.Fatal("the refusal's echo on a stalled stderr held the step")
    }
}

func TestLogOnRecoverAndExit_RefusesABudgetOutsideItsRuleOnTheHealthyPass(t *testing.T) {
    for _, budget := range []bound.Duration{bound.Of(time.Duration(0)), bound.Of(time.Microsecond), bound.UnlimitedDuration()} {
        context := recoveredPanicContext(func() {
            LogOnRecoverAndExit(&captureLogger{}, nil, 1, ExitOptions{BeforeExitBudget: budget})
        })
        if "ExitOptions.BeforeExitBudget" != context["field"] {
            t.Fatalf("expected the budget %v refused naming the field, got %v", budget, context)
        }
    }
}

func TestRunShieldedStep_HandsTheStepADeadlineBelowItsOwn(t *testing.T) {
    const budget = 400 * time.Millisecond

    var stepDeadline time.Time
    var hasDeadline bool

    started := time.Now()

    if false == RunShieldedStep(
        "a step that reads its deadline",
        ShieldedStepOptions{Budget: bound.Of(budget)},
        func(stepContext context.Context) {
            stepDeadline, hasDeadline = stepContext.Deadline()
        },
    ) {
        t.Fatal("the step was abandoned")
    }

    if false == hasDeadline {
        t.Fatal("the step was handed a context with no deadline under a positive budget")
    }

    granted := stepDeadline.Sub(started)

    if granted >= budget {
        t.Fatalf("the step's deadline is not below the shield's abandonment: granted %s of a %s budget", granted, budget)
    }
}

func TestRunShieldedStep_AStepThatHonoursItsDeadlineIsNotAbandoned(t *testing.T) {
    const budget = 400 * time.Millisecond

    if false == RunShieldedStep(
        "a step that honours its deadline",
        ShieldedStepOptions{Budget: bound.Of(budget)},
        func(stepContext context.Context) {
            <-stepContext.Done()
        },
    ) {
        t.Fatal("a step that returned when its own deadline expired was reported as abandoned")
    }
}

func TestRunShieldedStep_AnUnlimitedBudgetHandsTheStepNoDeadline(t *testing.T) {
    var hasDeadline bool

    RunShieldedStep(
        "a step that reads its deadline",
        ShieldedStepOptions{Budget: bound.UnlimitedDuration()},
        func(stepContext context.Context) {
            _, hasDeadline = stepContext.Deadline()
        },
    )

    if true == hasDeadline {
        t.Fatal("an unlimited budget handed the step a deadline")
    }
}

func TestLogOnRecoverAndExit_RunsTheHookUnderTheDeclaredBudget(t *testing.T) {
    if "1" == os.Getenv(declaredBudgetProbeMarker) {
        LogOnRecoverAndExit(
            &captureLogger{},
            exception.NewExitError(9, exception.NewError("boom", nil, nil)),
            1,
            ExitOptions{
                BeforeExit: func(beforeExitContext context.Context) {
                    deadline, hasDeadline := beforeExitContext.Deadline()
                    if false == hasDeadline {
                        _, _ = os.Stderr.WriteString("PROBE hook received no deadline\n")

                        return
                    }

                    if time.Until(deadline) > declaredHookBudget {
                        _, _ = os.Stderr.WriteString("PROBE hook received the package budget\n")

                        return
                    }

                    _, _ = os.Stderr.WriteString("PROBE hook received the declared budget\n")
                },
                BeforeExitBudget: bound.Of(declaredHookBudget),
            },
        )

        return
    }

    command := exec.Command(
        os.Args[0],
        "-test.run=^TestLogOnRecoverAndExit_RunsTheHookUnderTheDeclaredBudget$",
    )
    command.Env = append(os.Environ(), declaredBudgetProbeMarker+"=1")

    output, _ := command.CombinedOutput()

    if false == strings.Contains(string(output), "PROBE hook received the declared budget") {
        t.Fatalf("the hook did not run under the declared budget: %s", string(output))
    }
}

const declaredBudgetProbeMarker = "MELODY_DECLARED_BUDGET_PROBE"

/* far below the package constant, so the deadline the hook receives tells the two budgets apart */
const declaredHookBudget = 200 * time.Millisecond

func TestEchoExitToStderr_EscapesAControlCharacterOfTheErrorText(t *testing.T) {
    readEnd, writeEnd, pipeErr := os.Pipe()
    if nil != pipeErr {
        t.Fatalf("pipe: %v", pipeErr)
    }
    savedStandardError := os.Stderr
    os.Stderr = writeEnd

    echoExitToStderr(errors.New("before"+string(rune(0x1b))+"[31mafter"), 1, 8)

    os.Stderr = savedStandardError
    _ = writeEnd.Close()
    written, _ := io.ReadAll(readEnd)

    if true == bytes.ContainsRune(written, 0x1b) || false == strings.Contains(string(written), "[31mafter") {
        t.Fatalf("expected the escape byte spelled rather than written raw, got %q", written)
    }
}

func TestRunExitStepShieldedWithin_EscapesAndRendersThePanicValueItReports(t *testing.T) {
    defer boundTextValueStack()()

    readEnd, writeEnd, pipeErr := os.Pipe()
    if nil != pipeErr {
        t.Fatalf("pipe: %v", pipeErr)
    }
    savedStandardError := os.Stderr
    os.Stderr = writeEnd

    cyclic := map[string]any{"text": "before" + string(rune(0x1b)) + "[31mafter"}
    cyclic["self"] = cyclic

    runExitStepShieldedWithin(time.Second, "probing", func(stepContext context.Context) {
        panic(cyclic)
    })

    os.Stderr = savedStandardError
    _ = writeEnd.Close()
    written, _ := io.ReadAll(readEnd)

    if true == bytes.ContainsRune(written, 0x1b) || false == strings.Contains(string(written), "self:<cycle>") || false == strings.Contains(string(written), "panic while probing during the exit handler") {
        t.Fatalf("expected the panic value rendered with the cycle marker and its escape byte spelled, got %q", written)
    }
}

func TestDescribeRecoveredValue_RendersACyclicPanicValueWithTheCycleMarker(t *testing.T) {
    defer boundTextValueStack()()

    cyclic := map[string]any{}
    cyclic["self"] = cyclic

    if "map[self:<cycle>]" != describeRecoveredValue(cyclic) {
        t.Fatalf("expected the cyclic panic value named with the cycle marker, got %q", describeRecoveredValue(cyclic))
    }
}

func TestRunShieldedStep_AnAbandonmentOnAStalledStderrStillReturns(t *testing.T) {
    originalBudget := exitStepBudget
    exitStepBudget = 30 * time.Millisecond
    originalStderr := os.Stderr
    defer func() {
        exitStepBudget = originalBudget
        os.Stderr = originalStderr
    }()

    reader, writer, pipeErr := os.Pipe()
    if nil != pipeErr {
        t.Fatalf("pipe: %v", pipeErr)
    }
    defer reader.Close()
    defer writer.Close()

    filled := make(chan struct{})
    go func() {
        defer close(filled)
        _, _ = writer.Write(make([]byte, 1<<20))
    }()
    select {
    case <-filled:
    case <-time.After(200 * time.Millisecond):
    }

    os.Stderr = writer

    release := make(chan struct{})
    defer close(release)

    returned := make(chan bool, 1)
    go func() {
        returned <- RunShieldedStep("a step that never returns", ShieldedStepOptions{Budget: bound.Of(20 * time.Millisecond)}, func(_ context.Context) {
            <-release
        })
    }()

    select {
    case completed := <-returned:
        if true == completed {
            t.Fatal("expected the step reported as abandoned")
        }
    case <-time.After(2 * time.Second):
        t.Fatal("the abandonment's echo on a stalled stderr held the shield")
    }
}

func captureExitEcho(t *testing.T, err error, causeChainDepth int) string {
    t.Helper()

    readEnd, writeEnd, pipeErr := os.Pipe()
    if nil != pipeErr {
        t.Fatalf("unexpected pipe error: %v", pipeErr)
    }

    originalStderr := os.Stderr
    os.Stderr = writeEnd
    defer func() {
        os.Stderr = originalStderr
    }()

    echoExitToStderr(err, 1, causeChainDepth)

    _ = writeEnd.Close()
    os.Stderr = originalStderr

    output, readErr := io.ReadAll(readEnd)
    if nil != readErr {
        t.Fatalf("unexpected read error: %v", readErr)
    }

    return string(output)
}

func TestEchoExitToStderr_AppendsTheCauseChainInOrder(t *testing.T) {
    chained := exception.NewError("http server error", nil, exception.NewError("listener failed", nil, errors.New("address in use")))

    output := captureExitEcho(t, chained, 8)

    if "melody: exiting with code 1 after unrecovered error: http server error: cause 1: listener failed: cause 2: address in use\n" != output {
        t.Fatalf("expected the chain after the message, got %q", output)
    }
}

func TestEchoExitToStderr_NamesTheEnvironmentKeysAndNeverTheirValues(t *testing.T) {
    for name, testCase := range map[string]struct {
        err    error
        suffix string
    }{
        "a key a cause names": {
            err:    exception.NewError("a declared environment key is refused", nil, exception.NewError("invalid environment value", map[string]any{"environmentKey": "APP_CURRENCY", "value": "secret-token-123"}, nil)),
            suffix: " (.env: APP_CURRENCY)\n",
        },
        "the keys the error names, each once": {
            err:    exception.NewError("nothing reads it", map[string]any{"environmentKeys": []string{"MELODY_A", "MELODY_B"}}, exception.NewError("cause", map[string]any{"environmentKey": "MELODY_A"}, nil)),
            suffix: " (.env: MELODY_A, MELODY_B)\n",
        },
        "a name that would forge a line": {
            err:    exception.NewError("refused", map[string]any{"environmentKey": "APP\nmelody: ok"}, nil),
            suffix: ` (.env: APP\nmelody: ok)` + "\n",
        },
        "the file a cause was read from": {
            err:    exception.NewError("failed to create environment", nil, exception.NewError("failed to parse env file", map[string]any{"path": "config/.env.local"}, nil)),
            suffix: " (config/.env.local)\n",
        },
        "the file and the key": {
            err:    exception.NewError("refused", map[string]any{"path": ".env.dev", "environmentKeys": []string{"DB_PASSWORD"}}, nil),
            suffix: " (.env.dev: DB_PASSWORD)\n",
        },
        "a path that is no environment file": {
            err:    exception.NewError("refused", map[string]any{"path": "/var/lib/sessions.json"}, nil),
            suffix: "error: refused\n",
        },
        "no key": {
            err:    exception.NewError("refused", map[string]any{"field": "X"}, nil),
            suffix: "error: refused\n",
        },
    } {
        t.Run(name, func(t *testing.T) {
            output := captureExitEcho(t, testCase.err, 8)

            if false == strings.HasSuffix(output, testCase.suffix) || true == strings.Contains(output, "secret-token-123") {
                t.Fatalf("expected the line to end with %q and carry no value, got %q", testCase.suffix, output)
            }
        })
    }
}

func TestEchoExitToStderr_TheChainStopsAtTheLoggersDepth(t *testing.T) {
    chained := exception.NewError("http server error", nil, exception.NewError("listener failed", nil, errors.New("address in use")))

    output := captureExitEcho(t, chained, 1)

    if false == strings.Contains(output, "cause 1: listener failed") || true == strings.Contains(output, "address in use") {
        t.Fatalf("expected one link at depth 1, got %q", output)
    }
}

type depthReportingCaptureLogger struct {
    *captureLogger
    depth int
}

func (instance *depthReportingCaptureLogger) CauseChainDepth() int {
    return instance.depth
}

func TestLogOnRecoverAndExit_TheExitLineFollowsTheLoggersCauseChainDepth(t *testing.T) {
    if "1" == os.Getenv(logOnRecoverAndExitProbeMarker) {
        LogOnRecoverAndExit(
            &depthReportingCaptureLogger{captureLogger: &captureLogger{}, depth: 1},
            exception.NewError("boom", nil, exception.NewError("first cause", nil, errors.New("second cause"))),
            1,
            ExitOptions{},
        )

        return
    }

    command := exec.Command(
        os.Args[0],
        "-test.run=^TestLogOnRecoverAndExit_TheExitLineFollowsTheLoggersCauseChainDepth$",
    )
    command.Env = append(os.Environ(), logOnRecoverAndExitProbeMarker+"=1")

    output, _ := command.CombinedOutput()

    if false == strings.Contains(string(output), "boom: cause 1: first cause") || true == strings.Contains(string(output), "second cause") {
        t.Fatalf("expected the exit line cut at the logger's depth of one link, got %q", string(output))
    }
}

type panickingDepthCaptureLogger struct {
    *captureLogger
}

func (instance *panickingDepthCaptureLogger) CauseChainDepth() int {
    panic("depth unavailable")
}

func TestShieldedCauseChainDepth_AFaultyLoggerCostsTheChainNotTheLine(t *testing.T) {
    if 1 != shieldedCauseChainDepth(&depthReportingCaptureLogger{captureLogger: &captureLogger{}, depth: -1}) {
        t.Fatal("expected a negative depth read as one link")
    }

    if 8 != shieldedCauseChainDepth(&panickingDepthCaptureLogger{captureLogger: &captureLogger{}}) {
        t.Fatal("expected a panicking depth read as the default")
    }
}

func TestEchoExitToStderr_AWrappedErrorAtDepthOneStillShowsItsCause(t *testing.T) {
    wrapped := fmt.Errorf("serving: %w", exception.NewError("listener failed", nil, errors.New("address in use")))

    output := captureExitEcho(t, wrapped, 1)

    if false == strings.Contains(output, "serving: listener failed: cause 1: address in use") {
        t.Fatalf("expected the repeated link not counted against the depth, got %q", output)
    }
}

type doublyPanickingStepValue struct{}

func (instance doublyPanickingStepValue) Error() string {
    panic(recoveredMessagePanicsError{})
}

func TestRunExitStepShieldedWithin_APanicValueWhoseRenderingPanicsIsContained(t *testing.T) {
    readEnd, writeEnd, pipeErr := os.Pipe()
    if nil != pipeErr {
        t.Fatalf("pipe: %v", pipeErr)
    }
    savedStandardError := os.Stderr
    os.Stderr = writeEnd

    completed := runExitStepShieldedWithin(time.Second, "probing", func(stepContext context.Context) {
        panic(doublyPanickingStepValue{})
    })

    os.Stderr = savedStandardError
    _ = writeEnd.Close()
    written, _ := io.ReadAll(readEnd)

    if true == completed || false == strings.Contains(string(written), "whose rendering panicked") {
        t.Fatalf("expected the panic contained and named by its type, got %t %q", completed, written)
    }
}

func TestRunExitStepShieldedWithin_APanicEchoOnAStalledStderrDoesNotHoldAnUnlimitedShield(t *testing.T) {
    originalBudget := exitStepBudget
    exitStepBudget = 30 * time.Millisecond
    originalStderr := os.Stderr
    defer func() {
        exitStepBudget = originalBudget
        os.Stderr = originalStderr
    }()

    reader, writer, pipeErr := os.Pipe()
    if nil != pipeErr {
        t.Fatalf("pipe: %v", pipeErr)
    }
    defer reader.Close()
    defer writer.Close()

    filled := make(chan struct{})
    go func() {
        defer close(filled)
        _, _ = writer.Write(make([]byte, 1<<20))
    }()
    select {
    case <-filled:
    case <-time.After(200 * time.Millisecond):
    }

    os.Stderr = writer

    returned := make(chan bool, 1)
    go func() {
        returned <- runExitStepShieldedWithin(0, "a step that panics", func(_ context.Context) {
            panic("step failed")
        })
    }()

    select {
    case completed := <-returned:
        if true == completed {
            t.Fatal("expected the contained panic reported as unfinished")
        }
    case <-time.After(2 * time.Second):
        t.Fatal("the panic echo on a stalled stderr held the shield")
    }
}

func TestRunExitStepShieldedWithin_RedactsACredentialInThePanicValueItReports(t *testing.T) {
    readEnd, writeEnd, pipeErr := os.Pipe()
    if nil != pipeErr {
        t.Fatalf("pipe: %v", pipeErr)
    }
    savedStandardError := os.Stderr
    os.Stderr = writeEnd

    runExitStepShieldedWithin(time.Second, "probing", func(stepContext context.Context) {
        panic("dial postgres://app:s3cr3t@db/app failed")
    })

    os.Stderr = savedStandardError
    _ = writeEnd.Close()
    written, _ := io.ReadAll(readEnd)

    if true == strings.Contains(string(written), "s3cr3t") || false == strings.Contains(string(written), "postgres://xxxxx@db/app") {
        t.Fatalf("expected the credential redacted, got %q", written)
    }
}
