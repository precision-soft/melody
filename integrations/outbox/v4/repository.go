package outbox

import (
    "regexp"
    "time"

    "github.com/precision-soft/melody/v4/bound"

    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
)

/* Repository is the persistence the relay drives; every door refuses a nil runtime, a typed nil and one carrying no context. */
type Repository interface {
    /* ClaimDueMessages claims up to options.Limit due rows of options.Transport alone, an empty one claiming the rows that name none, hiding them for options.Visibility. */
    ClaimDueMessages(runtimeInstance containercontract.Runtime, options ClaimOptions) ([]Pending, error)

    /* RecordDeliveryAttempt answers the post-increment count; Claimed is false when the row is not held under claimToken. */
    RecordDeliveryAttempt(runtimeInstance containercontract.Runtime, id int64, claimToken string, options RecordDeliveryAttemptOptions) (RecordDeliveryAttemptResult, error)

    /* MarkSent, Reschedule and MarkDead are fenced by claimToken and answer ErrClaimLost when the fence matched no row, which the relay reads as a row another instance holds. */
    MarkSent(runtimeInstance containercontract.Runtime, id int64, claimToken string, options MarkSentOptions) error

    Reschedule(runtimeInstance containercontract.Runtime, id int64, claimToken string, options RescheduleOptions) error

    MarkDead(runtimeInstance containercontract.Runtime, id int64, claimToken string, options MarkDeadOptions) error

    /* ReleaseClaims makes the ids still claimed under claimToken pending and available now, their counters unchanged; an empty claimToken and more ids than the maximum batch size are refused. */
    ReleaseClaims(runtimeInstance containercontract.Runtime, ids []int64, claimToken string, options ReleaseClaimsOptions) (released int, err error)

    /* RequeueDead returns dead rows to pending with both counters at zero, last_error kept. */
    RequeueDead(runtimeInstance containercontract.Runtime, options RequeueDeadOptions) (requeued int, err error)

    /* PruneSent deletes the rows sent before SentBefore, never one with no send time; a zero SentBefore is refused. */
    PruneSent(runtimeInstance containercontract.Runtime, options PruneSentOptions) (pruned int, err error)
}

/* DefaultMaintenanceBatchSize is the batch of a maintenance pass whose Limit is left out or 0. */
const DefaultMaintenanceBatchSize = 1000

/* RequeueDeadOptions: nil or empty Ids selects every dead row in one pass up to the highest dead id at its start; with Ids, more than Limit (left out or 0: the maximum batch size) are refused. */
type RequeueDeadOptions struct {
    Ids []int64

    /* Limit is the batch of one pass, DefaultMaintenanceBatchSize when left out or 0, at most 100000; unlimited and a negative value are refused. */
    Limit bound.Count
}

/* PruneSentOptions: SentBefore may not be zero; one pass up to the highest such id at its start. */
type PruneSentOptions struct {
    SentBefore time.Time

    /* Limit is the batch of one pass, DefaultMaintenanceBatchSize when left out or 0, at most 100000; unlimited and a negative value are refused. */
    Limit bound.Count
}

type EnqueueOptions struct {
    /* Headers reach the consumer as a messagebus.HeadersStamp, bounded by StoreConfig.Headers. */
    Headers map[string]string

    /* Transport names the relay whose RelayConfig.TransportName equals it; empty, the relay that names none. */
    Transport string
}

/* DefaultClaimLimit is the rows one claim takes when ClaimOptions.Limit is left out, and RelayConfig.BatchSize's default. */
const DefaultClaimLimit = 100

/* DefaultClaimVisibility is how long a claim hides its rows when ClaimOptions.Visibility is left out, and RelayConfig.VisibilityTimeout's default. */
const DefaultClaimVisibility = 5 * time.Minute

type ClaimOptions struct {
    /* Transport, empty, claims the rows that name none. */
    Transport string

    /* Limit is the most rows one claim takes: DefaultClaimLimit when left out, at least 1, at most 100000, unlimited refused. */
    Limit bound.Count

    /* Visibility is how long the claimed rows stay hidden from another claim: DefaultClaimVisibility when left out, at least 1ms, unlimited refused. */
    Visibility bound.Duration
}

/* RecordDeliveryAttemptOptions is what one RecordDeliveryAttempt is asked beside the row and its fence; empty today. */
type RecordDeliveryAttemptOptions struct{}

/* RecordDeliveryAttemptResult is the row's delivery count after the increment, zero with Claimed false when the row is not held under the claim token. */
type RecordDeliveryAttemptResult struct {
    DeliveryAttempts int
    Claimed          bool
}

/* MarkSentOptions is what one MarkSent is asked beside the row and its fence; empty today. */
type MarkSentOptions struct{}

/* RescheduleOptions is how a claimed row goes back to pending. */
type RescheduleOptions struct {
    /* Attempts is the row's failed sends after this one, written as is; left 0 when Uncharged, refused otherwise. */
    Attempts int

    /* AvailableAt is when the row is due again. */
    AvailableAt time.Time

    LastError string

    /* Uncharged hands the row back as never tried: its attempts unchanged and this claim's delivery attempt taken back. */
    Uncharged bool
}

/* MarkDeadOptions is what a dead-lettered row records. */
type MarkDeadOptions struct {
    Attempts int

    LastError string
}

/* ReleaseClaimsOptions is what one ReleaseClaims is asked beside the rows and their fence; empty today. */
type ReleaseClaimsOptions struct{}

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
