package main

import (
    "context"
    "encoding/json"
    "errors"
    "fmt"
    "strings"
    "time"

    outbox "github.com/precision-soft/melody/integrations/outbox/v4"
    "github.com/precision-soft/melody/v4/bound"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/exception"
    melodymessagebus "github.com/precision-soft/melody/v4/messagebus"
    messagebuscontract "github.com/precision-soft/melody/v4/messagebus/contract"
    "github.com/uptrace/bun"
)

/* outboxTable is the section's own table: the third major's section keeps melody_outbox in the same database under the third major's schema */
const outboxTable = "melody_e2e_v4_outbox"

type orderMessage struct {
    Order string `json:"order"`
}

/* poisonMessage encodes and never decodes, so the relay has to dead-letter it rather than retry it */
type poisonMessage struct{}

type e2eCodec struct{}

func (instance *e2eCodec) Encode(message any) (string, []byte, error) {
    switch typed := message.(type) {
    case orderMessage:
        payload, marshalErr := json.Marshal(typed)

        return "order", payload, marshalErr
    case poisonMessage:
        return "poison", []byte("{}"), nil
    default:
        return "", nil, fmt.Errorf("e2e codec: unknown message type %T", message)
    }
}

func (instance *e2eCodec) Decode(typeName string, payload []byte) (any, error) {
    switch typeName {
    case "order":
        var order orderMessage
        if unmarshalErr := json.Unmarshal(payload, &order); nil != unmarshalErr {
            return nil, unmarshalErr
        }

        return order, nil
    case "poison":
        return nil, errors.New("poison: undecodable by design")
    default:
        return nil, fmt.Errorf("e2e codec: unknown type %q", typeName)
    }
}

/* recordingTransport records the message id of every send, and fails the first sends with the error it is given */
type recordingTransport struct {
    sent        []string
    failures    int
    failWith    error
}

func (instance *recordingTransport) Send(_ containercontract.Runtime, envelope messagebuscontract.Envelope) error {
    if 0 < instance.failures {
        instance.failures--

        return instance.failWith
    }

    if messageId, hasMessageId := melodymessagebus.MessageId(envelope); true == hasMessageId {
        instance.sent = append(instance.sent, messageId)
    }

    return nil
}

func (instance *recordingTransport) Receive(_ containercontract.Runtime) (messagebuscontract.Subscription, error) {
    return nil, errors.New("e2e transport: receive is not used")
}

func (instance *recordingTransport) Ack(_ containercontract.Runtime, _ messagebuscontract.Envelope) error {
    return nil
}

func (instance *recordingTransport) Nack(_ containercontract.Runtime, _ messagebuscontract.Envelope, _ messagebuscontract.NackOptions) error {
    return nil
}

func (instance *recordingTransport) CloseWithContext(_ context.Context) error {
    return nil
}

/* runOutboxCheck drives the v4 transactional outbox against a live postgres: rows enqueued, the relay publishing each under its stable id and dead-lettering the poison row, a refused send rescheduled past its backoff with the attempt charged, and an outage, a send marked as an infrastructure failure, rescheduled with no attempt charged */
func runOutboxCheck(dsn string) {
    ctx := context.Background()
    runtimeInstance := newRuntime()

    database := openPostgres(dsn)
    defer database.Close()

    codec := &e2eCodec{}
    /* the table an earlier build created keeps its claim index, which EnsureSchema refuses on other columns */
    if _, dropErr := database.ExecContext(ctx, "DROP TABLE IF EXISTS "+outboxTable); nil != dropErr {
        fail("v4 outbox: drop the table: %v", dropErr)
    }

    store := outbox.NewStore(database, codec, outbox.StoreConfig{TableName: outboxTable})
    if schemaErr := store.EnsureSchema(runtimeInstance); nil != schemaErr {
        fail("v4 outbox: ensure schema: %v", schemaErr)
    }
    if _, truncateErr := database.ExecContext(ctx, "DELETE FROM "+outboxTable); nil != truncateErr {
        fail("v4 outbox: empty the table: %v", truncateErr)
    }

    for _, message := range []any{orderMessage{Order: "SO-1"}, orderMessage{Order: "SO-2"}, poisonMessage{}} {
        if enqueueErr := store.Enqueue(runtimeInstance, database, message, outbox.EnqueueOptions{}); nil != enqueueErr {
            fail("v4 outbox: enqueue %T: %v", message, enqueueErr)
        }
    }
    pass("v4 outbox enqueued 2 orders and 1 poison row")

    transport := &recordingTransport{}
    relay := outbox.NewRelay(store, transport, codec, outbox.RelayConfig{BatchSize: bound.Of(10)})

    published, runErr := relay.RunOnce(newRuntime())
    if nil != runErr || 2 != published || 2 != len(transport.sent) {
        fail("v4 outbox: the relay published %d (%v), the transport received %v, wanted the 2 orders", published, runErr, transport.sent)
    }
    pass("v4 outbox relay published 2 rows under stable ids %v, the poison row not among them", transport.sent)

    if again, againErr := relay.RunOnce(newRuntime()); nil != againErr || 0 != again {
        fail("v4 outbox: a second run published %d (%v), wanted nothing due", again, againErr)
    }
    if 1 != countOutboxByStatus(ctx, database, "dead") || 2 != countOutboxByStatus(ctx, database, "sent") {
        fail("v4 outbox: the table holds sent=%d dead=%d, wanted 2 and the poison row", countOutboxByStatus(ctx, database, "sent"), countOutboxByStatus(ctx, database, "dead"))
    }
    pass("v4 outbox: the second run published nothing; sent=2 and the poison row dead-lettered (read out of band)")

    assertOutboxRetriesARefusedSendAfterItsBackoff(ctx, database, store, codec)
    assertOutboxChargesAnOutageNoAttempt(ctx, database, store, codec)
}

/* a send the transport refuses stays pending with the attempt charged and its error kept, due past the backoff: a run inside it finds nothing, the run after it publishes the row once */
func assertOutboxRetriesARefusedSendAfterItsBackoff(ctx context.Context, database *bun.DB, store *outbox.Store, codec *e2eCodec) {
    const initialBackoff = 2 * time.Second

    if enqueueErr := store.Enqueue(newRuntime(), database, orderMessage{Order: "SO-RETRY"}, outbox.EnqueueOptions{}); nil != enqueueErr {
        fail("v4 outbox: enqueue the retry probe: %v", enqueueErr)
    }

    transport := &recordingTransport{failures: 1, failWith: errors.New("e2e transport: refused once")}
    relay := outbox.NewRelay(store, transport, codec, outbox.RelayConfig{BatchSize: bound.Of(10), Backoff: bound.Backoff{Initial: bound.Of(initialBackoff)}})

    if refusedRun, refusedErr := relay.RunOnce(newRuntime()); nil != refusedErr || 0 != refusedRun {
        fail("v4 outbox: the run whose send was refused published %d (%v), wanted 0", refusedRun, refusedErr)
    }

    status, attempts, lastError, secondsUntilDue := readPendingOutboxRow(ctx, database)
    if "pending" != status || 1 != attempts || false == strings.Contains(lastError, "refused once") || 0.5 > secondsUntilDue || initialBackoff.Seconds()+1 < secondsUntilDue {
        fail("v4 outbox: the refused row reads %q, attempts %d, error %q, due in %.2fs; wanted pending, 1, the refusal, inside the %s backoff", status, attempts, lastError, secondsUntilDue, initialBackoff)
    }

    if earlyRun, earlyErr := relay.RunOnce(newRuntime()); nil != earlyErr || 0 != earlyRun {
        fail("v4 outbox: a run inside the backoff published %d (%v), wanted 0", earlyRun, earlyErr)
    }

    time.Sleep(initialBackoff + 500*time.Millisecond)

    if dueRun, dueErr := relay.RunOnce(newRuntime()); nil != dueErr || 1 != dueRun || 1 != len(transport.sent) {
        fail("v4 outbox: the run after the backoff published %d (%v, sent %v), wanted the row once", dueRun, dueErr, transport.sent)
    }
    pass("v4 outbox: a refused send stayed pending with attempts 1 and its error, due %.1fs later; nothing went out inside the backoff and the row went once after it (read out of band)", secondsUntilDue)
}

/* a send marked as an infrastructure failure is an outage, not a refusal of the message: the row is rescheduled after the outage backoff with no attempt charged, so a broker down for hours does not walk its rows to the dead letter */
func assertOutboxChargesAnOutageNoAttempt(ctx context.Context, database *bun.DB, store *outbox.Store, codec *e2eCodec) {
    if enqueueErr := store.Enqueue(newRuntime(), database, orderMessage{Order: "SO-OUTAGE"}, outbox.EnqueueOptions{}); nil != enqueueErr {
        fail("v4 outbox: enqueue the outage probe: %v", enqueueErr)
    }

    transport := &recordingTransport{failures: 1, failWith: exception.MarkInfrastructureFailure(errors.New("e2e transport: broker unreachable"))}
    relay := outbox.NewRelay(store, transport, codec, outbox.RelayConfig{BatchSize: bound.Of(10), UnavailableBackoff: bound.Backoff{Initial: bound.Of(2 * time.Second)}})

    if outageRun, outageErr := relay.RunOnce(newRuntime()); 0 != outageRun {
        fail("v4 outbox: the run that met the outage published %d (%v), wanted 0", outageRun, outageErr)
    }

    status, attempts, _, secondsUntilDue := readPendingOutboxRow(ctx, database)
    if "pending" != status || 0 != attempts || 0.5 > secondsUntilDue || 3 < secondsUntilDue {
        fail("v4 outbox: the row the outage met reads %q, attempts %d, due in %.2fs; wanted pending, no attempt charged, due after the outage backoff", status, attempts, secondsUntilDue)
    }
    pass("v4 outbox: a send marked as an infrastructure failure left the row pending with no attempt charged, due %.1fs later (read out of band)", secondsUntilDue)

    time.Sleep(2500 * time.Millisecond)

    if dueRun, dueErr := relay.RunOnce(newRuntime()); nil != dueErr || 1 != dueRun {
        fail("v4 outbox: the run after the outage published %d (%v), wanted the row once", dueRun, dueErr)
    }
    pass("v4 outbox: the run after the outage backoff published the row")
}

/* readPendingOutboxRow reads the one row neither sent nor dead, as the store holds it */
func readPendingOutboxRow(ctx context.Context, database *bun.DB) (string, int, string, float64) {
    status := ""
    attempts := 0
    lastError := ""
    secondsUntilDue := 0.0

    row := database.QueryRowContext(ctx, "SELECT status, attempts, COALESCE(last_error, ''), EXTRACT(EPOCH FROM (available_at - NOW() AT TIME ZONE 'UTC')) FROM "+outboxTable+" WHERE status NOT IN ('dead', 'sent')")
    if scanErr := row.Scan(&status, &attempts, &lastError, &secondsUntilDue); nil != scanErr {
        fail("v4 outbox: read the pending row out of band: %v", scanErr)
    }

    return status, attempts, lastError, secondsUntilDue
}

func countOutboxByStatus(ctx context.Context, database *bun.DB, status string) int {
    count := 0
    if scanErr := database.QueryRowContext(ctx, "SELECT COUNT(*) FROM "+outboxTable+" WHERE status = ?", status).Scan(&count); nil != scanErr {
        fail("v4 outbox: count %s: %v", status, scanErr)
    }

    return count
}
