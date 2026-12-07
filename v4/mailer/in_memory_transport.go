package mailer

import (
    "maps"
    "slices"
    "sync"

    containercontract "github.com/precision-soft/melody/v4/container/contract"
    mailercontract "github.com/precision-soft/melody/v4/mailer/contract"
)

func NewInMemoryTransport() *InMemoryTransport {
    return &InMemoryTransport{}
}

type InMemoryTransport struct {
    mutex sync.Mutex
    sent  []mailercontract.Message
}

/* Send records a copy of the message and answers the zero receipt: it builds no wire message, so it gives the message no identifier. A nil runtime is refused, as by every other transport. */
func (instance *InMemoryTransport) Send(runtimeInstance containercontract.Runtime, message mailercontract.Message) (mailercontract.Receipt, error) {
    if refuseErr := containercontract.RefuseNilRuntime(runtimeInstance, "mailer.InMemoryTransport.Send"); nil != refuseErr {
        return mailercontract.Receipt{}, refuseErr
    }

    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    instance.sent = append(instance.sent, copyMessage(message))

    return mailercontract.Receipt{}, nil
}

/* Sent answers copies of the recorded messages, so neither the sender nor the reader changes what the other sees. */
func (instance *InMemoryTransport) Sent() []mailercontract.Message {
    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    sent := make([]mailercontract.Message, 0, len(instance.sent))
    for _, message := range instance.sent {
        sent = append(sent, copyMessage(message))
    }

    return sent
}

func copyMessage(message mailercontract.Message) mailercontract.Message {
    message.To = slices.Clone(message.To)
    message.Cc = slices.Clone(message.Cc)
    message.Bcc = slices.Clone(message.Bcc)
    message.Headers = maps.Clone(message.Headers)

    if nil != message.Attachments {
        attachments := make([]mailercontract.Attachment, len(message.Attachments))
        for index, attachment := range message.Attachments {
            attachment.Content = slices.Clone(attachment.Content)
            attachments[index] = attachment
        }
        message.Attachments = attachments
    }

    return message
}

var _ mailercontract.Transport = (*InMemoryTransport)(nil)
