package output

import (
    "io"

    "github.com/precision-soft/melody/v4/exception"
)

func Render(
    writer io.Writer,
    envelope Envelope,
    options Options,
) error {
    printer, selectPrinterErr := SelectPrinter(options)
    if nil != selectPrinterErr {
        return selectPrinterErr
    }

    envelope.Error = printableError(envelope.Error, IsJsonFormat(options.Format))

    printErr := printer.Print(writer, envelope, options)
    reportedExitErr := envelopeExitError(envelope)

    if nil != printErr {
        /* the envelope's own failure survives a printing failure, which would otherwise replace the reason the command failed */
        if nil == reportedExitErr {
            return printErr
        }

        /* the exit path journals the outermost exit error's own value, so the print failure becomes that value and the envelope's failure its cause, under the envelope's exit code */
        return exception.NewExitError(
            reportedExitErr.ExitCode(),
            exception.NewError(
                "failed to print the command result that reports a failure",
                map[string]any{
                    "printError": printErr.Error(),
                },
                reportedExitErr.ErrorValue(),
            ),
        )
    }

    /* an untyped nil, since a nil *exception.ExitError in the error interface would read as a failure */
    if nil == reportedExitErr {
        return nil
    }

    return reportedExitErr
}

/* the rendered envelope is the command result, so an envelope reporting a failure leaves the process with a non-zero status, which a deployment gate such as `app debug:container app.repository.order || exit 1` relies on. It is returned unmarked so the exit path writes it to the application log. */
func envelopeExitError(envelope Envelope) *exception.ExitError {
    if nil == envelope.Error {
        return nil
    }

    context := map[string]any{
        "command":   envelope.Meta.Command,
        "errorCode": envelope.Error.Code,
    }

    for key, value := range envelope.Error.Details {
        if "" == key {
            continue
        }

        if "command" == key || "errorCode" == key {
            continue
        }

        context[key] = value
    }

    reportedErr := exception.NewError(
        envelope.Error.Message,
        context,
        nil,
    )

    return exception.NewExitError(1, reportedErr)
}
