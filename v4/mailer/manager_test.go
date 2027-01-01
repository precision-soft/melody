package mailer

import (
    "context"
    "errors"
    "fmt"
    "strings"
    "testing"

    "github.com/precision-soft/melody/v4/container"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/container/runtime"
    "github.com/precision-soft/melody/v4/exception"
    "github.com/precision-soft/melody/v4/internal"
    "github.com/precision-soft/melody/v4/logging"
    mailercontract "github.com/precision-soft/melody/v4/mailer/contract"
)

func TestManager_SendValidatesAndDelegates(t *testing.T) {
    transport := NewInMemoryTransport()
    manager := NewManager(transport, ManagerConfig{})
    runtimeInstance := testRuntime()

    _, missingRecipients := manager.Send(runtimeInstance, mailercontract.Message{
        From:    mailercontract.Address{Email: "shop@example.com"},
        Subject: "x",
    })
    if nil == missingRecipients {
        t.Fatalf("expected an error for a message without recipients")
    }

    _, sendErr := manager.Send(runtimeInstance, mailercontract.Message{
        From:    mailercontract.Address{Email: "shop@example.com"},
        To:      []mailercontract.Address{{Email: "ada@example.com"}},
        Subject: "Hello",
        Text:    "Body",
    })
    if nil != sendErr {
        t.Fatalf("send: %v", sendErr)
    }

    sent := transport.Sent()
    if 1 != len(sent) || "Hello" != sent[0].Subject {
        t.Fatalf("expected one recorded message, got %d", len(sent))
    }
}

func TestManager_RejectsMalformedAddress(t *testing.T) {
    transport := NewInMemoryTransport()
    manager := NewManager(transport, ManagerConfig{})

    _, sendErr := manager.Send(testRuntime(), mailercontract.Message{
        From: mailercontract.Address{Email: "shop@example.com"},
        To:   []mailercontract.Address{{Email: "ada@example.com>, attacker@evil.com"}},
        Text: "body",
    })
    if nil == sendErr {
        t.Fatalf("expected a malformed recipient address to be rejected")
    }

    if 0 != len(transport.Sent()) {
        t.Fatalf("expected nothing to be delivered when validation fails")
    }
}

func TestManager_RejectsAnEmailThatIsNotABareAddrSpec(t *testing.T) {
    for _, email := range []string{"Bob <bob@example.com>", "<bob@example.com>", " bob@example.com ", "bob@example.com (Bob)"} {
        transport := NewInMemoryTransport()
        manager := NewManager(transport, ManagerConfig{})

        _, sendErr := manager.Send(testRuntime(), mailercontract.Message{
            From: mailercontract.Address{Email: "shop@example.com"},
            To:   []mailercontract.Address{{Email: email}},
            Text: "body",
        })
        if nil == sendErr {
            t.Fatalf("%q: expected an email that is not a bare addr-spec to be refused", email)
        }

        if 0 != len(transport.Sent()) {
            t.Fatalf("%q: expected nothing delivered when validation fails", email)
        }
    }
}

func TestManager_AcceptsAQuotedLocalPart(t *testing.T) {
    transport := NewInMemoryTransport()
    manager := NewManager(transport, ManagerConfig{})

    _, sendErr := manager.Send(testRuntime(), mailercontract.Message{
        From: mailercontract.Address{Email: "shop@example.com"},
        To:   []mailercontract.Address{{Email: "\"bob smith\"@example.com"}},
        Text: "body",
    })
    if nil != sendErr {
        t.Fatalf("expected a quoted local part accepted, got %v", sendErr)
    }
}

func TestManager_RejectsRecipientsWithOnlyEmptyEmails(t *testing.T) {
    transport := NewInMemoryTransport()
    manager := NewManager(transport, ManagerConfig{})

    _, sendErr := manager.Send(testRuntime(), mailercontract.Message{
        From: mailercontract.Address{Email: "shop@example.com"},
        To:   []mailercontract.Address{{Name: "No Address"}},
        Text: "body",
    })
    if nil == sendErr {
        t.Fatalf("expected a message whose only recipient has an empty email to be rejected")
    }

    if 0 != len(transport.Sent()) {
        t.Fatalf("expected nothing to be delivered when there is no deliverable recipient")
    }
}

type receiptTransport struct {
    receipt mailercontract.Receipt
    sendErr error
}

func (instance *receiptTransport) Send(runtimeInstance containercontract.Runtime, message mailercontract.Message) (mailercontract.Receipt, error) {
    return instance.receipt, instance.sendErr
}

func TestManager_AnswersItsTransportsReceiptAndTheZeroOneBesideAnError(t *testing.T) {
    message := mailercontract.Message{From: mailercontract.Address{Email: "shop@example.com"}, To: []mailercontract.Address{{Email: "ada@example.com"}}}

    receipt, sendErr := NewManager(&receiptTransport{receipt: mailercontract.Receipt{MessageId: "<id@x>"}}, ManagerConfig{}).Send(testRuntime(), message)
    if nil != sendErr || "<id@x>" != receipt.MessageId {
        t.Fatalf("expected the transport's receipt, got %+v %v", receipt, sendErr)
    }

    receipt, sendErr = NewManager(&receiptTransport{receipt: mailercontract.Receipt{MessageId: "<half@x>"}, sendErr: errors.New("relay down")}, ManagerConfig{}).Send(testRuntime(), message)
    if nil == sendErr || "" != receipt.MessageId {
        t.Fatalf("expected the zero receipt beside the error, got %+v %v", receipt, sendErr)
    }
}

func TestInMemoryAndLogTransports_AnswerTheZeroReceipt(t *testing.T) {
    message := mailercontract.Message{From: mailercontract.Address{Email: "shop@example.com"}, To: []mailercontract.Address{{Email: "ada@example.com"}}}

    for name, transport := range map[string]mailercontract.Transport{
        "in memory": NewInMemoryTransport(),
        "log":       NewLogTransport(LogTransportConfig{Logger: logging.NewNopLogger()}),
    } {
        receipt, sendErr := transport.Send(testRuntime(), message)
        if nil != sendErr || (mailercontract.Receipt{}) != receipt {
            t.Fatalf("%s: expected the zero receipt, got %+v %v", name, receipt, sendErr)
        }
    }
}

func TestManager_SendRefusesANilRuntimeNamingTheDoor(t *testing.T) {
    _, sendErr := NewManager(NewInMemoryTransport(), ManagerConfig{}).Send(nil, mailercontract.Message{
        From: mailercontract.Address{Email: "shop@example.com"},
        To:   []mailercontract.Address{{Email: "ada@example.com"}},
    })
    if nil == sendErr || "mailer.Manager.Send" != exception.LogContext(sendErr, exception.LogContextOptions{})["door"] {
        t.Fatalf("expected a nil runtime refused naming the door, got %v", sendErr)
    }
}

func TestManager_AnAddressRefusalAndAHeaderRefusalNameTheirValueCut(t *testing.T) {
    longLocalPart := strings.Repeat("a", 4096)

    for _, email := range []string{longLocalPart + "@@example.com", "Ada <" + longLocalPart + "@example.com>"} {
        validationErr := validateAddresses(mailercontract.Message{To: []mailercontract.Address{{Email: email}}})

        var refusal *exception.Error
        if false == errors.As(validationErr, &refusal) {
            t.Fatalf("expected the address refused, got %v", validationErr)
        }

        if internal.BoundDiagnosticText(email) != refusal.Context()["email"] {
            t.Fatalf("expected the address named cut, got %d bytes", len(fmt.Sprint(refusal.Context()["email"])))
        }
    }

    longName := "X-" + strings.Repeat("h", 4096)
    _, renderErr := RenderMessage(mailercontract.Message{
        From:    mailercontract.Address{Email: "shop@example.com"},
        To:      []mailercontract.Address{{Email: "ada@example.com"}},
        Subject: "Hello",
        Text:    "body",
        Headers: map[string]string{longName: "one", strings.ToLower(longName): "two"},
    })

    var headerRefusal *exception.Error
    if false == errors.As(renderErr, &headerRefusal) {
        t.Fatalf("expected the two spellings refused, got %v", renderErr)
    }

    for _, contextKey := range []string{"header", "otherSpelling"} {
        named, isText := headerRefusal.Context()[contextKey].(string)
        if false == isText || internal.DiagnosticTextMaxLength+64 < len(named) {
            t.Fatalf("expected %s named cut, got %d bytes", contextKey, len(named))
        }
    }
}

func TestManager_RejectsANonAsciiAddressBeforeTheTransport(t *testing.T) {
    transport := NewInMemoryTransport()
    manager := NewManager(transport, ManagerConfig{})

    _, sendErr := manager.Send(testRuntime(), mailercontract.Message{
        From: mailercontract.Address{Email: "shop@example.com"},
        To:   []mailercontract.Address{{Email: "jörg@müller.de"}},
        Text: "body",
    })
    if nil == sendErr || false == strings.Contains(sendErr.Error(), "outside printable ascii") {
        t.Fatalf("expected the non-ascii address refused naming printable ascii, got %v", sendErr)
    }

    if 0 != len(transport.Sent()) {
        t.Fatalf("expected nothing delivered, got %d", len(transport.Sent()))
    }
}

type typedNilSendError struct{}

func (instance *typedNilSendError) Error() string { return "typed nil" }

type typedNilTransport struct{}

func (instance typedNilTransport) Send(containercontract.Runtime, mailercontract.Message) (mailercontract.Receipt, error) {
    var failure *typedNilSendError

    return mailercontract.Receipt{}, failure
}

func TestManager_ATypedNilSendErrorIsAMailSent(t *testing.T) {
    runtimeInstance := runtime.NewRun(context.Background(), container.NewContainer(container.ContainerConfig{}).NewScope())
    message := mailercontract.Message{From: mailercontract.Address{Email: "a@example.com"}, To: []mailercontract.Address{{Email: "b@example.com"}}, Subject: "s", Text: "t"}

    if _, sendErr := NewManager(typedNilTransport{}, ManagerConfig{}).Send(runtimeInstance, message); nil != sendErr {
        t.Fatalf("expected no error, got %v", sendErr)
    }
}
