package logging

import (
    "context"
    "fmt"
    nethttp "net/http"
    "os"
    "path"
    "runtime/debug"
    "slices"
    "strings"
    "time"

    "github.com/precision-soft/melody/v4/bound"
    "github.com/precision-soft/melody/v4/exception"
    "github.com/precision-soft/melody/v4/internal"
    "github.com/precision-soft/melody/v4/internal/textvalue"
    loggingcontract "github.com/precision-soft/melody/v4/logging/contract"
)

/* RecoverOptions is what one LogOnRecover declares; the zero value logs the panic and ends it there. */
type RecoverOptions struct {
    /* PanicAgain re-panics what was recovered once it is logged; left out, the panic ends here. */
    PanicAgain bool
}

/* LogOnRecover recovers the panic in flight and logs it, panicking again under PanicAgain; see .documentation/package/LOGGING.md. */
func LogOnRecover(
    logger loggingcontract.Logger,
    options RecoverOptions,
) {
    recoveredValue := recover()
    if nil == recoveredValue {
        return
    }

    /* net/http's abort sentinel is matched by identity up the stack and is no failure: with PanicAgain it goes back up unchanged and unrecorded, as net/http writes no record for it */
    if nethttp.ErrAbortHandler == recoveredValue && true == options.PanicAgain {
        panic(recoveredValue)
    }

    if exitError, isExitError := internal.RecoveredExitError(recoveredValue); true == isExitError {
        err := exitError.ErrorValue()
        if nil == err {
            err = exception.NewError(
                "exit requested with no error value",
                map[string]any{
                    "panicStack": string(debug.Stack()),
                },
                nil,
            )
        }

        if false == err.AlreadyLogged() {
            LogError(logger, err)
            err.MarkAsLogged()
        }

        if true == options.PanicAgain {
            /* the wrapper is re-panicked rather than the error it carries: the exit code lives on the wrapper */
            exception.Exit(exitError)
        }

        return
    }

    if true == isAlreadyLoggedValue(recoveredValue) {
        if true == options.PanicAgain {
            /* the recovered value is re-panicked unchanged, since the mark that suppressed this record lives on it */
            panic(recoveredValue)
        }

        return
    }

    var err *exception.Error

    switch value := recoveredValue.(type) {
    case *exception.Error:
        if nil == value {
            err = newRecoveredPanicError(value)
        } else {
            err = value
        }

    case *exception.ExitError:
        /* only the typed nil reaches this case: the non-nil wrapper returned above */
        err = newRecoveredPanicError(value)

    case error:
        if true == exception.IsNil(value) {
            err = newRecoveredPanicError(value)
        } else {
            err = exception.NewError(
                recoveredErrorMessage(value),
                map[string]any{
                    "panicStack": string(debug.Stack()),
                },
                value,
            )
        }

    default:
        err = newRecoveredPanicError(value)
    }

    LogError(logger, err)
    err.MarkAsLogged()

    if true == options.PanicAgain {
        exception.Panic(err)
    }
}

/* an Error() that dereferences a nil left by the first panic would raise a second past the exit code */
func recoveredErrorMessage(value error) (text string) {
    defer func() {
        recoveredValue := recover()
        if nil == recoveredValue {
            return
        }

        text = "error message panicked: " + describeRecoveredValue(recoveredValue)
    }()

    return value.Error()
}

/* describeRecoveredValue names a recovered panic value by its own Error or String, which run inside the defers reporting a failure. A value whose naming panics is named by its type, which calls none of its methods. */
func describeRecoveredValue(value any) (text string) {
    defer func() {
        if nil == recover() {
            return
        }

        text = fmt.Sprintf("a value of type %T whose rendering panicked", value)
    }()

    return textvalue.Render(value)
}

/* newRecoveredPanicError wraps a panic payload that carries no usable error with the stack of the panic still in flight, the one moment the origin of a runtime panic can be captured. */
func newRecoveredPanicError(value any) *exception.Error {
    return exception.NewError(
        "panic",
        map[string]any{
            "value":      value,
            "panicStack": string(debug.Stack()),
        },
        nil,
    )
}

/* ExitOptions configures the step LogOnRecoverAndExit runs between the exit record and os.Exit; the zero value runs no hook. */
type ExitOptions struct {
    /* BeforeExit runs between the exit record and os.Exit, the one place after the record and before the exit; nil for none. */
    BeforeExit func(beforeExitContext context.Context)

    /* BeforeExitBudget bounds BeforeExit, as the clean return bounds its teardown; 10s when left out, at least 1ms, unlimited refused since this path must still reach os.Exit. */
    BeforeExitBudget bound.Duration
}

/* LogOnRecoverAndExit logs the recovered value, runs the options' hook under their budget and exits with exitCode. */
func LogOnRecoverAndExit(
    logger loggingcontract.Logger,
    recovered any,
    exitCode int,
    options ExitOptions,
) {
    /* the code is checked as NewExitError checks it, since zero would make os.Exit report success; the check runs before the no-panic return, so a bad code is caught on the first healthy pass */
    if 1 > exitCode || 255 < exitCode {
        exception.Panic(
            exception.NewEmergency(
                "exit code out of range",
                map[string]any{
                    "exitCode": exitCode,
                },
                nil,
            ),
        )
    }

    beforeExitBudget, beforeExitBudgetErr := bound.Resolve(
        options.BeforeExitBudget,
        bound.Rule[time.Duration]{
            Name:    "ExitOptions.BeforeExitBudget",
            Default: exitStepBudget,
            Minimum: bound.TimeoutMinimum,
        },
    )
    if nil != beforeExitBudgetErr {
        exception.Panic(exception.FromError(beforeExitBudgetErr))
    }

    if nil == recovered {
        return
    }

    err, resolvedExitCode, needsLogging := resolveRecoveredExitShielded(recovered, exitCode)

    /* every step between the recovery and the exit runs under its own recover, so a second panic costs only its own step, never the exit code, the echo or os.Exit */
    if true == needsLogging {
        runExitStepShielded("logging the exit record", func(_ context.Context) {
            LogError(logger, err)
            err.MarkAsLogged()
        })
    }

    /* the detailed record may be dropped by a threshold, so the exit certificate is written always */
    runExitStepShielded("logging the exit certificate", func(_ context.Context) {
        writeExitCertificate(logger, err, resolvedExitCode)
    })

    if nil != options.BeforeExit {
        runExitStepShieldedWithin(beforeExitBudget.Value, "running the before-exit hook", options.BeforeExit)
    }

    /* outside the shield: the shield reports on stderr, the channel this step can block on */
    echoDone := make(chan struct{})
    causeChainDepth := shieldedCauseChainDepth(logger)

    go func() {
        defer close(echoDone)

        /* a panic here would replace the exit code the process is owed; the echo is best-effort and the record is already written */
        defer func() {
            _ = recover()
        }()

        echoExitToStderr(err, resolvedExitCode, causeChainDepth)
    }()

    select {
    case <-echoDone:

    case <-time.After(exitStepBudget):
    }

    os.Exit(resolvedExitCode)
}

/* a variable, since this package cannot read the configuration; tests replace it */
var exitStepBudget = 10 * time.Second

/* ShieldedStepOptions configures RunShieldedStep; the zero value is the framework's. */
type ShieldedStepOptions struct {
    /* Budget bounds the step, its context's deadline falling at half of it; 10s when left out, at least 1ms, unlimited waits the step out with no deadline, as a process shutting down cleanly may. */
    Budget bound.Duration
}

/* RunShieldedStep runs a step under the exit handler's shield and answers whether it ran to its end. */
func RunShieldedStep(stepName string, options ShieldedStepOptions, step func(stepContext context.Context)) bool {
    budget, budgetErr := bound.Resolve(
        options.Budget,
        bound.Rule[time.Duration]{
            Name:              "ShieldedStepOptions.Budget",
            Default:           exitStepBudget,
            Minimum:           bound.TimeoutMinimum,
            UnlimitedAdmitted: true,
        },
    )
    if nil != budgetErr {
        /* echoed beside the step, so a stderr nobody drains cannot hold it; the echo is waited for at most the package budget */
        echoDone := make(chan struct{})

        go func() {
            defer close(echoDone)

            _, _ = fmt.Fprintf(os.Stderr, "melody: %s refused ShieldedStepOptions.Budget (%s) and runs under %s\n", stepName, internal.EscapeDiagnosticText(internal.RedactUrlUserInfoInText(budgetErr.Error())), exitStepBudget)
        }()

        completed := runExitStepShielded(stepName, step)

        select {
        case <-echoDone:

        case <-time.After(exitStepBudget):
        }

        return completed
    }

    /* an unlimited budget reaches the shield as the non-positive budget it waits out */
    if true == budget.Unlimited {
        return runExitStepShieldedWithin(0, stepName, step)
    }

    return runExitStepShieldedWithin(budget.Value, stepName, step)
}

func runExitStepShielded(stepName string, step func(stepContext context.Context)) bool {
    return runExitStepShieldedWithin(exitStepBudget, stepName, step)
}

/* the timer is armed before the step starts, so a step held to the whole budget would always be abandoned */
func stepDeadlineWithin(budget time.Duration) time.Duration {
    return budget / 2
}

/* runExitStepShieldedWithin abandons a step past its budget, so a blocked close cannot hang a dying process. */
func runExitStepShieldedWithin(budget time.Duration, stepName string, step func(stepContext context.Context)) bool {
    /* the channel carries the outcome, so a recovered panic is not reported as a completed step; it is buffered so the send never parks once the budget abandoned the step */
    stepDone := make(chan exitStepOutcome, 1)

    /* a non-positive budget hands the step a context with no deadline, as the caller asked */
    stepContext := context.Background()

    if 0 < budget {
        deadlineContext, cancelStepContext := context.WithTimeout(stepContext, stepDeadlineWithin(budget))
        defer cancelStepContext()

        stepContext = deadlineContext
    }

    go func() {
        outcome := exitStepOutcome{}

        /* the recover lives on the step's own goroutine: a recover in the waiting parent could never catch a panic raised here */
        defer func() {
            outcome.recoveredValue = recover()

            stepDone <- outcome
        }()

        step(stepContext)

        outcome.completed = true
    }()

    /* a non-positive budget leaves this channel nil, whose receive blocks forever, so the step is waited out to its end */
    var budgetExpired <-chan time.Time
    if 0 < budget {
        budgetExpired = time.After(budget)
    }

    select {
    case outcome := <-stepDone:
        if nil != outcome.recoveredValue {
            echoExitStepLine(func() string {
                return fmt.Sprintf("melody: panic while %s during the exit handler: %s\n", stepName, internal.EscapeDiagnosticText(internal.RedactUrlUserInfoInText(describeRecoveredValue(outcome.recoveredValue))))
            })
        }

        return outcome.completed

    case <-budgetExpired:
        echoExitStepLine(func() string {
            return fmt.Sprintf("melody: %s did not return within %s during the exit handler; abandoning it\n", stepName, budget)
        })

        return false
    }
}

type exitStepOutcome struct {
    completed      bool
    recoveredValue any
}

/* echoExitStepLine renders and writes the line beside the wait, so a stderr nobody drains holds the exit for exitStepBudget at most */
func echoExitStepLine(line func() string) {
    echoDone := make(chan struct{})

    go func() {
        defer close(echoDone)

        _, _ = fmt.Fprint(os.Stderr, line())
    }()

    select {
    case <-echoDone:

    case <-time.After(exitStepBudget):
    }
}

func resolveRecoveredExitShielded(recovered any, exitCode int) (err *exception.Error, resolvedExitCode int, needsLogging bool) {
    defer func() {
        recoveredValue := recover()
        if nil == recoveredValue {
            return
        }

        err = exception.NewEmergency(
            "recovered panic value could not be resolved",
            map[string]any{
                "resolvePanic": describeRecoveredValue(recoveredValue),
            },
            nil,
        )
        resolvedExitCode = exitCode
        needsLogging = true
    }()

    return resolveRecoveredExit(recovered, exitCode)
}

func resolveRecoveredExit(
    recovered any,
    exitCode int,
) (*exception.Error, int, bool) {
    if exitError, isExitError := internal.RecoveredExitError(recovered); true == isExitError {
        ownExitCode := exitError.ExitCode()

        /* the zero value answers 0, which os.Exit reports as success */
        if 1 > ownExitCode || 255 < ownExitCode {
            var cause error
            if carried := exitError.ErrorValue(); nil != carried {
                cause = carried
            }

            err := exception.NewError(
                "exit error carries an out-of-range exit code",
                map[string]any{
                    "exitCode": ownExitCode,
                },
                cause,
            )

            return err, exitCode, true
        }

        err := exitError.ErrorValue()

        if nil == err {
            /* latent: the range guard above intercepts the zero value, the one producer of a nil error, but this branch keeps the reader from dereferencing nil */
            err = exception.NewError(
                "exit requested with no error value",
                nil,
                nil,
            )

            return err, ownExitCode, true
        }

        if true == err.AlreadyLogged() {
            return err, ownExitCode, false
        }

        return err, ownExitCode, true
    }

    alreadyLogged := isAlreadyLoggedValue(recovered)

    var err *exception.Error

    switch value := recovered.(type) {
    case *exception.Error:
        if nil == value {
            err = newRecoveredPanicError(value)
        } else {
            err = value
        }

    case *exception.ExitError:
        /* only the typed nil reaches this case: the non-nil wrapper returned above */
        err = newRecoveredPanicError(value)

    case error:
        if true == exception.IsNil(value) {
            err = newRecoveredPanicError(value)
        } else {
            err = exception.NewError(
                recoveredErrorMessage(value),
                map[string]any{
                    "panicStack": string(debug.Stack()),
                },
                value,
            )
        }

    default:
        err = newRecoveredPanicError(value)
    }

    return err, exitCode, false == alreadyLogged
}

/* writeExitCertificate writes the record that says the process is exiting and why, at emergency level, so it passes every threshold; the error travels in the context, since the record's subject is the exit. */
func writeExitCertificate(logger loggingcontract.Logger, err *exception.Error, exitCode int) {
    if true == exception.IsNil(logger) {
        return
    }

    logger.Emergency(
        "process exiting after unrecovered error",
        exception.LogContext(
            err,
            exception.LogContextOptions{
                Extra: map[string]any{
                    "exitCode": exitCode,
                },
            },
        ),
    )
}

/* isAlreadyLoggedValue answers whether a recovered payload carries the logged mark, read through exception.IsAlreadyLogged at the depth MarkLogged writes it; a payload that is not an error carries none. */
func isAlreadyLoggedValue(recovered any) bool {
    err, isError := recovered.(error)
    if false == isError {
        return false
    }

    return exception.IsAlreadyLogged(err)
}

/* shieldedCauseChainDepth asks the logger its depth under a recover, a panic reading as the default depth and a depth below 1 as one link, so a faulty logger costs the chain, never the exit line */
func shieldedCauseChainDepth(logger loggingcontract.Logger) (depth int) {
    defer func() {
        if nil != recover() {
            depth = causeChainDefaultDepth
        }
    }()

    depth = loggerCauseChainDepth(logger)
    if 1 > depth {
        depth = 1
    }

    return depth
}

/* echoExitToStderr writes one final line before a fatal exit so a non-zero exit is never completely silent on the standard streams, whatever destination the configured logger has; the cause chain follows the message, to the logger's depth, then the environment keys the refusal names. */
func echoExitToStderr(err error, exitCode int, causeChainDepth int) {
    if 0 == exitCode {
        return
    }

    message := "-"
    var causeChain []string
    environmentNames := ""
    if nil != err {
        /* a recovered value's Error() can be the dereference that made it panic, so it is rendered through LogContext, under a recover */
        errorContext := exception.LogContext(err, exception.LogContextOptions{CauseChainDepth: 2 * causeChainDepth})
        rendered, isRendered := errorContext["error"].(string)
        if true == isRendered && "" != rendered {
            message = rendered
        }

        causeChain, _ = errorContext["causeChain"].([]string)
        environmentNames = environmentSuffix(errorContext)
    }

    _, _ = fmt.Fprintf(os.Stderr, "melody: exiting with code %d after unrecovered error: %s%s\n", exitCode, internal.AppendCauseChain(internal.EscapeDiagnosticText(message), causeChain, causeChainDepth), environmentNames)
}

/* environmentSuffix names the .env file and the keys the error's own context or a cause's carries, so a mistyped line is found from the terminal; names only, since a value may be a credential. */
func environmentSuffix(errorContext map[string]any) string {
    causeContextChain, _ := errorContext["causeContextChain"].([]map[string]any)

    file := ""
    names := make([]string, 0, 1)
    for _, linkContext := range append([]map[string]any{errorContext}, causeContextChain...) {
        if name, isName := linkContext["path"].(string); true == isName && true == strings.HasPrefix(path.Base(name), ".env") {
            file = name
        }

        carried, _ := linkContext["environmentKeys"].([]string)
        if name, isName := linkContext["environmentKey"].(string); true == isName && "" != name {
            carried = append([]string{name}, carried...)
        }

        for _, name := range carried {
            if false == slices.Contains(names, name) {
                names = append(names, name)
            }
        }
    }

    if 0 == len(names) {
        if "" == file {
            return ""
        }

        return " (" + internal.BoundDiagnosticText(internal.EscapeDiagnosticText(file)) + ")"
    }

    if "" == file {
        file = ".env"
    }

    return " (" + internal.BoundDiagnosticText(internal.EscapeDiagnosticText(file+": "+strings.Join(names, ", "))) + ")"
}
