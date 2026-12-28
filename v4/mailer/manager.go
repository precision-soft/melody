package mailer

import (
    "net/mail"

    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/exception"
    "github.com/precision-soft/melody/v4/internal"
    mailercontract "github.com/precision-soft/melody/v4/mailer/contract"
)

/* ManagerConfig is what a mailer manager is built with beyond its transport; it holds no field yet, every one it gains defaulting at its zero value. */
type ManagerConfig struct{}

func NewManager(transport mailercontract.Transport, config ManagerConfig) *Manager {
    if true == exception.IsNil(transport) {
        exception.Panic(exception.NewError("mailer transport is nil", nil, nil))
    }

    return &Manager{
        transport: transport,
    }
}

type Manager struct {
    transport mailercontract.Transport
}

func (instance *Manager) Send(runtimeInstance containercontract.Runtime, message mailercontract.Message) (mailercontract.Receipt, error) {
    if refuseErr := containercontract.RefuseNilRuntime(runtimeInstance, "mailer.Manager.Send"); nil != refuseErr {
        return mailercontract.Receipt{}, refuseErr
    }

    if "" == message.From.Email {
        return mailercontract.Receipt{}, exception.NewError("mailer message has no sender", nil, nil)
    }

    if false == hasDeliverableRecipient(message) {
        return mailercontract.Receipt{}, exception.NewError("mailer message has no recipients", nil, nil)
    }

    if validationErr := validateAddresses(message); nil != validationErr {
        return mailercontract.Receipt{}, validationErr
    }

    receipt, sendErr := instance.transport.Send(runtimeInstance, message)
    if false == exception.IsNil(sendErr) {
        return mailercontract.Receipt{}, sendErr
    }

    return receipt, nil
}

func hasDeliverableRecipient(message mailercontract.Message) bool {
    recipients := append([]mailercontract.Address{}, message.To...)
    recipients = append(recipients, message.Cc...)
    recipients = append(recipients, message.Bcc...)

    for _, address := range recipients {
        if "" != address.Email {
            return true
        }
    }

    return false
}

func validateAddresses(message mailercontract.Message) error {
    all := []mailercontract.Address{message.From, message.ReplyTo}
    all = append(all, message.To...)
    all = append(all, message.Cc...)
    all = append(all, message.Bcc...)

    for _, address := range all {
        if "" == address.Email {
            continue
        }

        /* the mailer negotiates no SMTPUTF8 and writes an address unencoded, so a non-ascii local part or an internationalized domain would travel as raw 8-bit bytes */
        for index := 0; index < len(address.Email); index++ {
            if 0x7E < address.Email[index] {
                return exception.NewError(
                    "mailer message address contains a character outside printable ascii; write an internationalized domain in its punycode form",
                    map[string]any{"email": internal.BoundDiagnosticText(address.Email)},
                    nil,
                )
            }
        }

        parsed, parseErr := mail.ParseAddress(address.Email)
        if nil != parseErr {
            return exception.NewError(
                "mailer message has an invalid address",
                map[string]any{"email": internal.BoundDiagnosticText(address.Email)},
                parseErr,
            )
        }

        /* Email is written bare by the renderer and the SMTP envelope, so the parser's wider grammar is refused; a display name belongs in Name */
        /* the parser unquotes a quoted local part, so the input is compared re-quoted as well */
        if "" != parsed.Name || (parsed.Address != address.Email && (&mail.Address{Address: parsed.Address}).String() != "<"+address.Email+">") {
            return exception.NewError(
                "mailer message address is not a bare addr-spec; put a display name in Name",
                map[string]any{"email": internal.BoundDiagnosticText(address.Email)},
                nil,
            )
        }
    }

    return nil
}

var _ mailercontract.Mailer = (*Manager)(nil)
