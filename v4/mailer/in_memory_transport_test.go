package mailer

import (
    "sync"
    "testing"

    mailercontract "github.com/precision-soft/melody/v4/mailer/contract"
)

func TestInMemoryTransport_KeepsWhatItWasSentInOrder(t *testing.T) {
    transport := NewInMemoryTransport()

    if 0 != len(transport.Sent()) {
        t.Fatalf("expected a fresh transport to have sent nothing, got %v", transport.Sent())
    }

    if _, sendErr := transport.Send(testRuntime(), deliverableMessage("first")); nil != sendErr {
        t.Fatalf("unexpected send error: %v", sendErr)
    }

    if _, sendErr := transport.Send(testRuntime(), deliverableMessage("second")); nil != sendErr {
        t.Fatalf("unexpected send error: %v", sendErr)
    }

    sent := transport.Sent()
    if 2 != len(sent) || "first" != sent[0].Subject || "second" != sent[1].Subject {
        t.Fatalf("expected both messages in the order they were sent, got %v", sent)
    }
}

func TestInMemoryTransport_SentHandsOutACopy(t *testing.T) {
    transport := NewInMemoryTransport()
    _, _ = transport.Send(testRuntime(), deliverableMessage("first"))

    read := transport.Sent()
    read[0].Subject = "rewritten"

    if "first" != transport.Sent()[0].Subject {
        t.Fatalf("expected the transport to keep its own copy, got %q", transport.Sent()[0].Subject)
    }

    _, _ = transport.Send(testRuntime(), deliverableMessage("second"))

    if 1 != len(read) {
        t.Fatalf("expected the earlier read to stay the length it was, got %v", read)
    }
}

func TestInMemoryTransport_IsSafeUnderConcurrentSendAndRead(t *testing.T) {
    transport := NewInMemoryTransport()

    var waitGroup sync.WaitGroup
    for index := 0; index < 8; index++ {
        waitGroup.Add(2)

        go func() {
            defer waitGroup.Done()

            _, _ = transport.Send(testRuntime(), deliverableMessage("concurrent"))
        }()

        go func() {
            defer waitGroup.Done()

            _ = transport.Sent()
        }()
    }

    waitGroup.Wait()

    if 8 != len(transport.Sent()) {
        t.Fatalf("expected every concurrent send to be recorded, got %d", len(transport.Sent()))
    }
}

func TestInMemoryTransport_RefusesANilRuntimeAndSharesNoSliceMapOrContentWithTheSenderOrTheReader(t *testing.T) {
    transport := NewInMemoryTransport()

    if _, sendErr := transport.Send(nil, deliverableMessage("refused")); nil == sendErr || 0 != len(transport.Sent()) {
        t.Fatalf("expected a nil runtime refused and nothing recorded, got %v", sendErr)
    }

    message := mailercontract.Message{
        From:        mailercontract.Address{Email: "sender@example.com"},
        To:          []mailercontract.Address{{Email: "ada@example.com"}},
        Headers:     map[string]string{"X-Campaign": "welcome"},
        Attachments: []mailercontract.Attachment{{Filename: "a.txt", Content: []byte("content")}},
    }
    if _, sendErr := transport.Send(testRuntime(), message); nil != sendErr {
        t.Fatalf("send: %v", sendErr)
    }

    message.To[0].Email = "sender@rewrote.it"
    message.Headers["X-Campaign"] = "sender"
    message.Attachments[0].Content[0] = 'S'

    read := transport.Sent()
    read[0].To[0].Email = "reader@rewrote.it"
    read[0].Headers["X-Campaign"] = "reader"
    read[0].Attachments[0].Content[1] = 'R'

    kept := transport.Sent()[0]
    if "ada@example.com" != kept.To[0].Email || "welcome" != kept.Headers["X-Campaign"] || "content" != string(kept.Attachments[0].Content) {
        t.Fatalf("expected the recorded message untouched by the sender and the reader, got %+v", kept)
    }
}

func TestInMemoryTransport_RefusesAMessageTheSmtpTransportCouldNotRenderAndKeepsNothing(t *testing.T) {
    for name, message := range undeliverableMessages() {
        transport := NewInMemoryTransport()
        if _, sendErr := transport.Send(testRuntime(), message); nil == sendErr {
            t.Fatalf("%s: expected the message refused, as the smtp transport refuses it", name)
        }
        if 0 != len(transport.Sent()) {
            t.Fatalf("%s: expected a refused message not kept, got %v", name, transport.Sent())
        }
    }
}
