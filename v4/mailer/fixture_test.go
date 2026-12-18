package mailer

import (
    "context"
    "strings"
    "sync"

    "github.com/precision-soft/melody/v4/container"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/container/runtime"
    "github.com/precision-soft/melody/v4/logging"
    loggingcontract "github.com/precision-soft/melody/v4/logging/contract"
    mailercontract "github.com/precision-soft/melody/v4/mailer/contract"
)

func testRuntime() containercontract.Runtime {
    return testRuntimeWithContext(context.Background())
}

func testRuntimeWithContext(ctx context.Context) containercontract.Runtime {
    serviceContainer := container.NewContainer(container.ContainerConfig{})
    return runtime.NewRun(ctx, serviceContainer.NewScope())
}

type nilRuntime struct{}

func (instance *nilRuntime) Context() context.Context {
    return context.Background()
}

func (instance *nilRuntime) Scope() containercontract.Scope {
    return nil
}

func (instance *nilRuntime) Kind() containercontract.Kind {
    return containercontract.KindRun
}

type mailerRecordingLogger struct {
    mutex    sync.Mutex
    messages []string
    contexts []loggingcontract.Context
}

func (instance *mailerRecordingLogger) record(message string, context loggingcontract.Context) {
    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    instance.messages = append(instance.messages, message)
    instance.contexts = append(instance.contexts, context)
}

func (instance *mailerRecordingLogger) Log(level loggingcontract.Level, message string, context loggingcontract.Context) {
    instance.record(message, context)
}

func (instance *mailerRecordingLogger) Debug(message string, context loggingcontract.Context) {
    instance.record(message, context)
}

func (instance *mailerRecordingLogger) Info(message string, context loggingcontract.Context) {
    instance.record(message, context)
}

func (instance *mailerRecordingLogger) Warning(message string, context loggingcontract.Context) {
    instance.record(message, context)
}

func (instance *mailerRecordingLogger) Error(message string, context loggingcontract.Context) {
    instance.record(message, context)
}

func (instance *mailerRecordingLogger) Emergency(message string, context loggingcontract.Context) {
    instance.record(message, context)
}

func (instance *mailerRecordingLogger) Enabled(level loggingcontract.Level) bool {
    return true
}

func (instance *mailerRecordingLogger) CauseChainDepth() int {
    return 8
}

func (instance *mailerRecordingLogger) contextOfMessage(fragment string) (loggingcontract.Context, bool) {
    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    for index, message := range instance.messages {
        if true == strings.Contains(message, fragment) {
            return instance.contexts[index], true
        }
    }

    return nil, false
}

func testRuntimeWithRecordingLogger() (containercontract.Runtime, *mailerRecordingLogger) {
    serviceContainer := container.NewContainer(container.ContainerConfig{})
    scope := serviceContainer.NewScope()

    logger := &mailerRecordingLogger{}
    scope.MustOverrideProtectedInstance(logging.ServiceLogger, logger, container.OverrideOptions{})

    return runtime.NewRun(context.Background(), scope), logger
}

func sendErrorOf(receipt mailercontract.Receipt, sendErr error) error {
    return sendErr
}

func deliverableMessage(subject string) mailercontract.Message {
    return mailercontract.Message{
        From:    mailercontract.Address{Email: "sender@example.com"},
        To:      []mailercontract.Address{{Email: "recipient@example.com"}},
        Subject: subject,
    }
}

func undeliverableMessages() map[string]mailercontract.Message {
    withHeaders := func(headers map[string]string) mailercontract.Message {
        message := deliverableMessage("headers")
        message.Headers = headers

        return message
    }
    withAttachment := func(attachment mailercontract.Attachment) mailercontract.Message {
        message := deliverableMessage("attachment")
        message.Attachments = []mailercontract.Attachment{attachment}

        return message
    }

    return map[string]mailercontract.Message{
        "no sender":                       {To: []mailercontract.Address{{Email: "recipient@example.com"}}},
        "no recipient":                    {From: mailercontract.Address{Email: "sender@example.com"}},
        "reserved header":                 withHeaders(map[string]string{"Subject": "other"}),
        "header under two spellings":      withHeaders(map[string]string{"X-Tag": "a", "x-tag": "b"}),
        "invalid header name":             withHeaders(map[string]string{"X Tag": "a"}),
        "non-ascii references":            withHeaders(map[string]string{"References": "<é@example.com>"}),
        "inline content id with a space":  withAttachment(mailercontract.Attachment{ContentId: "a b", Content: []byte("x")}),
        "non-ascii attachment media type": withAttachment(mailercontract.Attachment{ContentType: "text/plain; name=é", Content: []byte("x")}),
    }
}
