package mailer

import (
    "context"
    "fmt"
    "io"
    "os"
    "strings"
    "testing"

    "github.com/precision-soft/melody/v4/container"
    "github.com/precision-soft/melody/v4/container/runtime"
    "github.com/precision-soft/melody/v4/exception"
    "github.com/precision-soft/melody/v4/internal"
    "github.com/precision-soft/melody/v4/logging"

    loggingcontract "github.com/precision-soft/melody/v4/logging/contract"
    mailercontract "github.com/precision-soft/melody/v4/mailer/contract"
)

type capturedLog struct {
    level   loggingcontract.Level
    message string
    context loggingcontract.Context
}

type capturingLogger struct {
    entries []capturedLog
}

func (instance *capturingLogger) Log(level loggingcontract.Level, message string, context loggingcontract.Context) {
    instance.entries = append(instance.entries, capturedLog{level: level, message: message, context: context})
}

func (instance *capturingLogger) Debug(message string, context loggingcontract.Context) {
    instance.Log(loggingcontract.LevelDebug, message, context)
}

func (instance *capturingLogger) Info(message string, context loggingcontract.Context) {
    instance.Log(loggingcontract.LevelInfo, message, context)
}

func (instance *capturingLogger) Warning(message string, context loggingcontract.Context) {
    instance.Log(loggingcontract.LevelWarning, message, context)
}

func (instance *capturingLogger) Error(message string, context loggingcontract.Context) {
    instance.Log(loggingcontract.LevelError, message, context)
}

func (instance *capturingLogger) Emergency(message string, context loggingcontract.Context) {
    instance.Log(loggingcontract.LevelEmergency, message, context)
}

func (instance *capturingLogger) Enabled(level loggingcontract.Level) bool {
    return true
}

func (instance *capturingLogger) CauseChainDepth() int {
    return 8
}

func TestLogTransportLogsRecipientsSubjectAndText(t *testing.T) {
    logger := &capturingLogger{}
    transport := NewLogTransport(LogTransportConfig{Logger: logger})

    _, sendErr := transport.Send(testRuntime(), mailercontract.Message{
        From:    mailercontract.Address{Email: "shop@example.com"},
        To:      []mailercontract.Address{{Email: "ada@example.com"}},
        Cc:      []mailercontract.Address{{Email: "ops@example.com"}},
        Subject: "Welcome",
        Text:    "hello there",
        Html:    "<p>hello there</p>",
    })
    if nil != sendErr {
        t.Fatalf("Send returned unexpected error: %v", sendErr)
    }

    if 1 != len(logger.entries) {
        t.Fatalf("expected exactly one log entry, got %d", len(logger.entries))
    }

    entry := logger.entries[0]
    if loggingcontract.LevelInfo != entry.level {
        t.Fatalf("expected the message to be logged at info level, got %v", entry.level)
    }

    if "Welcome" != entry.context["subject"] {
        t.Fatalf("expected subject in the log context, got %v", entry.context["subject"])
    }

    if "hello there" != entry.context["text"] {
        t.Fatalf("expected text body in the log context, got %v", entry.context["text"])
    }

    if "<p>hello there</p>" != entry.context["html"] {
        t.Fatalf("expected html body in the log context, got %v", entry.context["html"])
    }

    to, ok := entry.context["to"].([]string)
    if false == ok || 1 != len(to) || "ada@example.com" != to[0] {
        t.Fatalf("expected the To recipients in the log context, got %v", entry.context["to"])
    }

    cc, ok := entry.context["cc"].([]string)
    if false == ok || 1 != len(cc) || "ops@example.com" != cc[0] {
        t.Fatalf("expected the Cc recipients in the log context, got %v", entry.context["cc"])
    }
}

func TestLogTransportSummarizesAttachments(t *testing.T) {
    logger := &capturingLogger{}
    transport := NewLogTransport(LogTransportConfig{Logger: logger})

    _, sendErr := transport.Send(testRuntime(), mailercontract.Message{
        From:    mailercontract.Address{Email: "shop@example.com"},
        To:      []mailercontract.Address{{Email: "ada@example.com"}},
        Subject: "Welcome",
        Html:    "<p><img src=\"cid:logo\"></p>",
        Attachments: []mailercontract.Attachment{
            {
                Filename:    "logo.png",
                ContentType: "image/png",
                Content:     []byte{0x01, 0x02, 0x03, 0x04},
                ContentId:   "logo",
            },
        },
    })
    if nil != sendErr {
        t.Fatalf("Send returned unexpected error: %v", sendErr)
    }

    if 1 != len(logger.entries) {
        t.Fatalf("expected exactly one log entry, got %d", len(logger.entries))
    }

    attachments, ok := logger.entries[0].context["attachments"].([]map[string]any)
    if false == ok || 1 != len(attachments) {
        t.Fatalf("expected one attachment summary in the log context, got %v", logger.entries[0].context["attachments"])
    }

    summary := attachments[0]
    if "logo.png" != summary["filename"] {
        t.Fatalf("expected the attachment filename in the summary, got %v", summary["filename"])
    }

    if "image/png" != summary["contentType"] {
        t.Fatalf("expected the attachment content type in the summary, got %v", summary["contentType"])
    }

    if "logo" != summary["contentId"] {
        t.Fatalf("expected the attachment Content-ID in the summary, got %v", summary["contentId"])
    }

    if true != summary["inline"] {
        t.Fatalf("expected the attachment to be marked inline, got %v", summary["inline"])
    }

    if 4 != summary["bytes"] {
        t.Fatalf("expected the attachment byte size in the summary, got %v", summary["bytes"])
    }
}

func TestLogTransportOmitsAttachmentsWhenNone(t *testing.T) {
    logger := &capturingLogger{}
    transport := NewLogTransport(LogTransportConfig{Logger: logger})

    _, sendErr := transport.Send(testRuntime(), mailercontract.Message{
        From:    mailercontract.Address{Email: "shop@example.com"},
        To:      []mailercontract.Address{{Email: "ada@example.com"}},
        Subject: "Welcome",
        Text:    "hello there",
    })
    if nil != sendErr {
        t.Fatalf("Send returned unexpected error: %v", sendErr)
    }

    attachments, ok := logger.entries[0].context["attachments"].([]map[string]any)
    if false == ok || 0 != len(attachments) {
        t.Fatalf("expected no attachment summaries for an attachment-free message, got %v", logger.entries[0].context["attachments"])
    }
}

func TestLogTransport_WithoutAnyLoggerWritesToTheEmergencyLogger(t *testing.T) {
    transport := NewLogTransport(LogTransportConfig{})

    var sendErr error
    written := captureEmergencyLogger(t, func() {
        _, sendErr = transport.Send(testRuntime(), mailercontract.Message{
            From:    mailercontract.Address{Email: "shop@example.com"},
            To:      []mailercontract.Address{{Email: "ada@example.com"}},
            Subject: "Welcome",
        })
    })
    if nil != sendErr {
        t.Fatalf("expected the send to answer no error, got: %v", sendErr)
    }

    if false == strings.Contains(written, "mailer log transport captured a message") {
        t.Fatalf("expected the message written to the emergency logger, got %q", written)
    }
}

/* the emergency logger binds os.Stderr when it is created, so it is recreated over the pipe and closed again after */
func captureEmergencyLogger(t *testing.T, action func()) string {
    t.Helper()

    readEnd, writeEnd, pipeErr := os.Pipe()
    if nil != pipeErr {
        t.Fatalf("pipe: %v", pipeErr)
    }

    savedStandardError := os.Stderr
    logging.CloseEmergencyLogger(context.Background())
    os.Stderr = writeEnd
    _ = logging.EmergencyLogger()
    os.Stderr = savedStandardError

    action()

    logging.CloseEmergencyLogger(context.Background())
    _ = writeEnd.Close()

    written, readErr := io.ReadAll(readEnd)
    _ = readEnd.Close()
    if nil != readErr {
        t.Fatalf("read: %v", readErr)
    }

    return string(written)
}

func TestLogTransport_ALeftOutLoggerWritesToTheRuntimes(t *testing.T) {
    runtimeLogger := &capturingLogger{}
    serviceContainer := container.NewContainer(container.ContainerConfig{})
    scope := serviceContainer.NewScope()
    scope.MustOverrideProtectedInstance(logging.ServiceLogger, runtimeLogger, container.OverrideOptions{})
    runtimeInstance := runtime.NewRun(context.Background(), scope)

    _, sendErr := NewLogTransport(LogTransportConfig{}).Send(runtimeInstance, mailercontract.Message{
        From:    mailercontract.Address{Email: "shop@example.com"},
        To:      []mailercontract.Address{{Email: "ada@example.com"}},
        Subject: "Welcome",
        Text:    "hello there",
    })

    if nil != sendErr {
        t.Fatalf("expected the send to answer no error, got %v", sendErr)
    }

    if 1 != len(runtimeLogger.entries) {
        t.Fatalf("expected the runtime's logger to record the message, got %d entries", len(runtimeLogger.entries))
    }
}

func TestNewLogTransport_RefusesATypedNilLoggerNamingTheField(t *testing.T) {
    var absentLogger *capturingLogger

    defer func() {
        recovered := recover()
        if nil == recovered {
            t.Fatalf("expected a typed nil logger refused at construction")
        }

        if false == strings.Contains(fmt.Sprint(exception.LogContext(recovered.(error), exception.LogContextOptions{})), "LogTransportConfig.Logger") {
            t.Fatalf("expected the refusal to name LogTransportConfig.Logger, got %v", recovered)
        }
    }()

    NewLogTransport(LogTransportConfig{Logger: absentLogger})
}

func TestLogTransport_RefusesANilRuntimeNamingTheDoor(t *testing.T) {
    _, sendErr := NewLogTransport(LogTransportConfig{Logger: &capturingLogger{}}).Send(nil, mailercontract.Message{
        From: mailercontract.Address{Email: "shop@example.com"},
        To:   []mailercontract.Address{{Email: "ada@example.com"}},
    })
    if nil == sendErr || "mailer.LogTransport.Send" != exception.LogContext(sendErr, exception.LogContextOptions{})["door"] {
        t.Fatalf("expected a nil runtime refused naming the door, got %v", sendErr)
    }
}

func TestNewLogTransport_RecordsItselfForTheBootWarningOutsideDevelopment(t *testing.T) {
    before := internal.LogTransportsBuilt()

    _ = NewLogTransport(LogTransportConfig{})
    t.Cleanup(internal.ForgetLogTransportBuilt)

    if before+1 != internal.LogTransportsBuilt() {
        t.Fatalf("expected the log transport recorded, got %d after %d", internal.LogTransportsBuilt(), before)
    }
}

func TestLogTransport_RefusesAMessageTheSmtpTransportCouldNotRenderAndLogsNothing(t *testing.T) {
    for name, message := range undeliverableMessages() {
        logger := &capturingLogger{}
        if _, sendErr := NewLogTransport(LogTransportConfig{Logger: logger}).Send(testRuntime(), message); nil == sendErr {
            t.Fatalf("%s: expected the message refused, as the smtp transport refuses it", name)
        }
        if 0 != len(logger.entries) {
            t.Fatalf("%s: expected a refused message not logged, got %v", name, logger.entries)
        }
    }
}
