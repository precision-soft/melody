package outbox

import (
    "regexp"
    "time"

    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
)

/* Repository is the persistence the relay drives; every door refuses a nil runtime, a typed nil and one carrying no context. */
type Repository interface {
    /* ClaimDueMessages claims the due rows of options.Transport alone, an empty one claiming the rows that name none. */
    ClaimDueMessages(runtimeInstance containercontract.Runtime, limit int, visibility time.Duration, options ClaimOptions) ([]Pending, error)

    /* RecordDeliveryAttempt answers the post-increment count; claimed is false when the row is not held under claimToken. */
    RecordDeliveryAttempt(runtimeInstance containercontract.Runtime, id int64, claimToken string) (deliveryAttempts int, claimed bool, err error)

    /* MarkSent, Reschedule, RescheduleUncharged and MarkDead are fenced by claimToken and answer ErrClaimLost when the fence matched no row, which the relay reads as a row another instance holds. */
    MarkSent(runtimeInstance containercontract.Runtime, id int64, claimToken string) error

    Reschedule(runtimeInstance containercontract.Runtime, id int64, attempts int, availableAt time.Time, lastError string, claimToken string) error

    /* RescheduleUncharged hands a row back as never tried, its attempts unchanged and this claim's delivery attempt taken back; fenced by claimToken. */
    RescheduleUncharged(runtimeInstance containercontract.Runtime, id int64, availableAt time.Time, lastError string, claimToken string) error

    MarkDead(runtimeInstance containercontract.Runtime, id int64, attempts int, lastError string, claimToken string) error

    /* ReleaseClaims makes the ids still claimed under claimToken pending and available now, their counters unchanged; an empty claimToken and more ids than the maximum batch size are refused. */
    ReleaseClaims(runtimeInstance containercontract.Runtime, ids []int64, claimToken string) (released int, err error)

    /* RequeueDead returns dead rows to pending with both counters at zero, last_error kept. */
    RequeueDead(runtimeInstance containercontract.Runtime, options RequeueDeadOptions) (requeued int, err error)

    /* PruneSent deletes the rows sent before SentBefore, never one with no send time; a zero SentBefore is refused. */
    PruneSent(runtimeInstance containercontract.Runtime, options PruneSentOptions) (pruned int, err error)
}

/* DefaultMaintenanceBatchSize is the batch of a maintenance pass whose Limit is 0. */
const DefaultMaintenanceBatchSize = 1000

/* RequeueDeadOptions: nil or empty Ids selects every dead row in one pass up to the highest dead id at its start; with Ids, more than Limit (0: the maximum batch size) are refused. */
type RequeueDeadOptions struct {
    Ids []int64

    Limit int
}

/* PruneSentOptions: SentBefore may not be zero; one pass up to the highest such id at its start, Limit 0 meaning DefaultMaintenanceBatchSize. */
type PruneSentOptions struct {
    SentBefore time.Time

    Limit int
}

type EnqueueOptions struct {
    /* Headers reach the consumer as a messagebus.HeadersStamp, bounded by StoreConfig.Headers. */
    Headers map[string]string

    /* Transport names the relay whose RelayConfig.TransportName equals it; empty, the relay that names none. */
    Transport string
}

type ClaimOptions struct {
    /* Transport, empty, claims the rows that name none. */
    Transport string
}

var transportNamePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,63}$`)

func validateTransportName(name string, field string) error {
    if "" == name || true == transportNamePattern.MatchString(name) {
        return nil
    }

    return exception.NewError(
        "outbox transport name must be 1 to 64 characters of letters, digits, \".\", \"_\", \":\" and \"-\"",
        exceptioncontract.Context{"field": field, "value": name},
        nil,
    )
}
