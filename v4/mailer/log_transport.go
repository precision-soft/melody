package mailer

import (
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/container/runtime"
    "github.com/precision-soft/melody/v4/exception"
    "github.com/precision-soft/melody/v4/internal"
    "github.com/precision-soft/melody/v4/logging"
    loggingcontract "github.com/precision-soft/melody/v4/logging/contract"
    mailercontract "github.com/precision-soft/melody/v4/mailer/contract"
)

/* LogTransportConfig configures the log transport; the zero value is the framework's. */
type LogTransportConfig struct {
    /* Logger is the logger the messages are written to: the runtime's logger when left out, the emergency logger when the runtime has none either; a typed nil is refused naming the field. */
    Logger loggingcontract.Logger
}

/* NewLogTransport answers a transport that writes the recipients (To, Cc, Bcc), the subject, both bodies and each attachment's metadata to a logger instead of delivering the message, so a development app never sends real mail. A reset link or a one-time code lands in the journal in clear, so an application booting outside MELODY_ENV=dev after building one writes the boot warning mailer.logTransportOutsideDevelopment. The count behind it is process-wide: a transport built after the boot, in a provider resolved later, is not seen, and one another application in the process or a dropped probe built is. */
func NewLogTransport(config LogTransportConfig) *LogTransport {
    if nil != config.Logger {
        if _, loggerErr := logging.ResolveOptionalLogger(config.Logger, "mailer log transport", "LogTransportConfig.Logger"); nil != loggerErr {
            exception.Panic(exception.FromError(loggerErr))
        }
    }

    internal.RecordLogTransportBuilt()

    return &LogTransport{logger: config.Logger}
}

type LogTransport struct {
    logger loggingcontract.Logger
}

/* Send writes to the logger configured, else to the runtime's, else to the emergency logger, so a message is never dropped behind a successful send. It builds no wire message, so it answers the zero receipt. */
func (instance *LogTransport) Send(runtimeInstance containercontract.Runtime, message mailercontract.Message) (mailercontract.Receipt, error) {
    if refuseErr := containercontract.RefuseNilRuntime(runtimeInstance, "mailer.LogTransport.Send"); nil != refuseErr {
        return mailercontract.Receipt{}, refuseErr
    }

    logger := instance.logger
    if nil == logger {
        resolved, _ := runtime.FromRuntime[loggingcontract.Logger](runtimeInstance, logging.ServiceLogger)
        logger = resolved
    }

    if true == exception.IsNil(logger) {
        logger = logging.EmergencyLogger()
    }

    logger.Info(
        "mailer log transport captured a message",
        loggingcontract.Context{
            "to":          appendEmails(nil, message.To),
            "cc":          appendEmails(nil, message.Cc),
            "bcc":         appendEmails(nil, message.Bcc),
            "subject":     message.Subject,
            "text":        message.Text,
            "html":        message.Html,
            "attachments": describeAttachments(message.Attachments),
        },
    )

    return mailercontract.Receipt{}, nil
}

/* describeAttachments summarizes each attachment as metadata only, never its content, and answers nil for a message with no attachments. */
func describeAttachments(attachments []mailercontract.Attachment) []map[string]any {
    if 0 == len(attachments) {
        return nil
    }

    summaries := make([]map[string]any, 0, len(attachments))
    for _, attachment := range attachments {
        summaries = append(summaries, map[string]any{
            "filename":    attachment.Filename,
            "contentType": attachment.ContentType,
            "contentId":   attachment.ContentId,
            "inline":      "" != attachment.ContentId,
            "bytes":       len(attachment.Content),
        })
    }

    return summaries
}

var _ mailercontract.Transport = (*LogTransport)(nil)
