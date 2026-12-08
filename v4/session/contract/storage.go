package contract

import (
    "context"
    "time"

    containercontract "github.com/precision-soft/melody/v4/container/contract"

    "github.com/precision-soft/melody/v4/bound"
)

/* DeleteOptions.Retention is how long a storage that fences writes across instances keeps refusing a write-back of the id. */
type DeleteOptions struct {
    Rotated bool

    Retention bound.Duration

    /* ReplacedBy is the id a rotation hands the entry's place to; see .documentation/package/SESSION.md. */
    ReplacedBy string
}

/* AdmitOptions.Retention is how long a storage that fences writes across instances keeps refusing a write-back of an id the admission removed. */
type AdmitOptions struct {
    Limit bound.Count

    Retention bound.Duration
}

/* AdmitResult is what an admission removed; see .documentation/package/SESSION.md. */
type AdmitResult struct {
    EvictedCount int

    EvictedIds []string
}

/* Storage keeps sessions and is safe for concurrent use; see .documentation/package/SESSION.md. */
type Storage interface {
    Load(runtimeInstance containercontract.Runtime, sessionId string) (map[string]any, bool, error)

    /* Save keeps the account a stored entry was admitted under, and records an entry held under none, a lapsed one saved again included, under the account session.SavedAccount reads from its values. */
    Save(runtimeInstance containercontract.Runtime, sessionId string, data map[string]any, ttl bound.Duration) error

    /* Delete drops the entry and its place in its account's index. */
    Delete(runtimeInstance containercontract.Runtime, sessionId string, options DeleteOptions) error

    /* Touch moves the expiry of a live entry to now plus ttl when it is nearer than ttl minus interval, and answers whether it wrote; a missing or lapsed entry is answered false and never created, and an unlimited ttl has nothing to move. */
    Touch(runtimeInstance containercontract.Runtime, sessionId string, ttl bound.Duration, interval time.Duration) (bool, error)

    /* Shorten moves a live entry's expiry nearer, never further; see .documentation/package/SESSION.md. */
    Shorten(runtimeInstance containercontract.Runtime, sessionId string, ttl bound.Duration) (bool, error)

    /* Admit records the stored entry under the account and removes the account's oldest entries past options.Limit, answering how many it removed and the ids it can name, in one critical section per account; an empty account and an id the storage does not hold are refused. */
    Admit(runtimeInstance containercontract.Runtime, sessionId string, account string, options AdmitOptions) (AdmitResult, error)

    CloseWithContext(closeContext context.Context) error
}
