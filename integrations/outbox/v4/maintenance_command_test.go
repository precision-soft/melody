package outbox

import (
    "bytes"
    "context"
    "errors"
    "io"
    "testing"

    clicontract "github.com/precision-soft/melody/v4/cli/contract"
    "github.com/precision-soft/melody/v4/exception"
)

func TestCommandWriter_ACommandWithoutAWriterWritesNowhere(t *testing.T) {
    if io.Discard != commandWriter(&clicontract.CommandContext{}) {
        t.Fatalf("expected a nil writer to fall back to io.Discard")
    }

    var buffer bytes.Buffer
    if &buffer != commandWriter(&clicontract.CommandContext{Writer: &buffer}) {
        t.Fatalf("expected the command's writer answered")
    }
}

func TestReportPass_TellsAnInterruptedPassFromAPlainOne(t *testing.T) {
    cancelledContext, cancel := context.WithCancel(context.Background())
    cancel()

    for _, testCase := range []struct {
        name        string
        runContext  context.Context
        passErr     error
        output      string
        interrupted bool
    }{
        {name: "a clean pass", runContext: context.Background(), passErr: nil, output: "pruned 3 rows\n"},
        {name: "a failed pass", runContext: context.Background(), passErr: errors.New("database unreachable"), output: "pruned 3 rows\n"},
        {name: "a pass the run's cancellation ended", runContext: cancelledContext, passErr: context.Canceled, output: "interrupted: pruned 3 rows\n", interrupted: true},
        {name: "a cancelled run whose pass failed of itself", runContext: cancelledContext, passErr: errors.New("database unreachable"), output: "pruned 3 rows\n"},
        {name: "a cancellation the run did not see", runContext: context.Background(), passErr: context.Canceled, output: "pruned 3 rows\n"},
    } {
        var buffer bytes.Buffer
        reportErr := reportPass(&clicontract.CommandContext{Writer: &buffer}, testCase.runContext, "pruned %d rows", 3, testCase.passErr, "the pass was interrupted")

        if testCase.output != buffer.String() {
            t.Fatalf("%s: expected %q, got %q", testCase.name, testCase.output, buffer.String())
        }

        if true == testCase.interrupted {
            if nil == reportErr || "the pass was interrupted" != reportErr.Error() || 3 != exception.LogContext(reportErr, exception.LogContextOptions{})["count"] {
                t.Fatalf("%s: expected the interruption failing the command with its count, got %v", testCase.name, reportErr)
            }

            continue
        }

        if testCase.passErr != reportErr {
            t.Fatalf("%s: expected the pass's own error answered, got %v", testCase.name, reportErr)
        }
    }
}
