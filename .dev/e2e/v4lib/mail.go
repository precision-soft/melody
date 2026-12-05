package main

import (
    "encoding/json"
    "fmt"
    "io"
    "net/http"
    "strings"
    "time"

    "github.com/precision-soft/melody/v4/bound"
    melodymailer "github.com/precision-soft/melody/v4/mailer"
    mailercontract "github.com/precision-soft/melody/v4/mailer/contract"
)

/* runMailCheck drives the v4 smtp transport against mailpit, a relay that offers no STARTTLS: the fourth major refuses to send in clear unless the transport declares it may, so the first send is refused and nothing arrives, and the declared one lands under the per-step session deadline, carrying the message id the receipt answered */
func runMailCheck(smtpAddress string, mailpitApiUrl string) {
    refusedSubject := fmt.Sprintf("melody-e2e-v4-refused-%d", time.Now().UnixNano())

    strictTransport := melodymailer.NewSmtpTransport(smtpAddress, melodymailer.SmtpConfig{Timeout: bound.Of(5 * time.Second)})
    if receipt, sendErr := strictTransport.Send(newRuntime(), mailMessage(refusedSubject)); nil == sendErr || "" != receipt.MessageId {
        fail("v4 mail: a relay without STARTTLS took the message in clear without AllowPlaintext (receipt %+v, %v)", receipt, sendErr)
    }

    subject := fmt.Sprintf("melody-e2e-v4-%d", time.Now().UnixNano())
    transport := melodymailer.NewSmtpTransport(smtpAddress, melodymailer.SmtpConfig{AllowPlaintext: true, Timeout: bound.Of(5 * time.Second)})

    receipt, sendErr := sendWithRetry(transport, mailMessage(subject))
    if nil != sendErr || "" == receipt.MessageId {
        fail("v4 mail: the send declared plaintext failed or answered no message id (receipt %+v, %v)", receipt, sendErr)
    }
    pass("v4 mail: sent through the smtp transport to %s in clear only once declared, receipt %s", smtpAddress, receipt.MessageId)

    messageId, lastPollErr := waitForMailpitMessage(mailpitApiUrl, subject)
    if "" == messageId {
        fail("v4 mail: mailpit never received %q at %s (last poll error: %v)", subject, mailpitApiUrl, lastPollErr)
    }
    if strings.Trim(receipt.MessageId, "<>") != strings.Trim(messageId, "<>") {
        fail("v4 mail: mailpit holds the message under id %q, the receipt answered %q", messageId, receipt.MessageId)
    }

    refusedId, _ := mailpitMessageId(mailpitApiUrl, refusedSubject)
    if "" != refusedId {
        fail("v4 mail: the message the transport refused reached mailpit anyway (%s)", refusedId)
    }
    pass("v4 mail: mailpit received the declared message under the receipt's id, and nothing of the refused one")
}

func mailMessage(subject string) mailercontract.Message {
    return mailercontract.Message{
        From:    mailercontract.Address{Email: "shop@example.com", Name: "Melody Shop"},
        To:      []mailercontract.Address{{Email: "ada@example.com"}},
        Subject: subject,
        Text:    "Hello from the melody v4 e2e harness",
        Html:    "<h1>Hello</h1><p>from the melody v4 e2e harness</p>",
    }
}

/* sendWithRetry absorbs the short window where mailpit's container started but does not listen yet */
func sendWithRetry(transport mailercontract.Transport, message mailercontract.Message) (mailercontract.Receipt, error) {
    var receipt mailercontract.Receipt
    var sendErr error

    for attempt := 0; attempt < 5; attempt++ {
        if 0 < attempt {
            time.Sleep(time.Second)
        }

        receipt, sendErr = transport.Send(newRuntime(), message)
        if nil == sendErr {
            return receipt, nil
        }
    }

    return receipt, sendErr
}

func waitForMailpitMessage(mailpitApiUrl string, subject string) (string, error) {
    deadline := time.Now().Add(10 * time.Second)

    var lastPollErr error
    for time.Now().Before(deadline) {
        messageId, pollErr := mailpitMessageId(mailpitApiUrl, subject)
        if "" != messageId {
            return messageId, nil
        }
        if nil != pollErr {
            lastPollErr = pollErr
        }

        time.Sleep(250 * time.Millisecond)
    }

    return "", lastPollErr
}

/* mailpitHttpClient bounds each poll, so a mailpit that accepts and stalls cannot hang the run */
var mailpitHttpClient = &http.Client{Timeout: 5 * time.Second}

/* mailpitMessageId answers the Message-ID of the message carrying the subject, empty when none does */
func mailpitMessageId(mailpitApiUrl string, subject string) (string, error) {
    response, getErr := mailpitHttpClient.Get(strings.TrimRight(mailpitApiUrl, "/") + "/api/v1/messages")
    if nil != getErr {
        return "", getErr
    }
    defer response.Body.Close()

    if http.StatusOK != response.StatusCode {
        return "", fmt.Errorf("mailpit api responded with status %d", response.StatusCode)
    }

    body, readErr := io.ReadAll(response.Body)
    if nil != readErr {
        return "", readErr
    }

    var payload struct {
        Messages []struct {
            Subject   string `json:"Subject"`
            MessageId string `json:"MessageID"`
        } `json:"messages"`
    }
    if unmarshalErr := json.Unmarshal(body, &payload); nil != unmarshalErr {
        return "", unmarshalErr
    }

    for _, mailpitMessage := range payload.Messages {
        if subject == mailpitMessage.Subject {
            return mailpitMessage.MessageId, nil
        }
    }

    return "", nil
}
