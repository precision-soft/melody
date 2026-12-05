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

    /* ReplacedBy is the id a rotation hands the entry's place to: a storage with a cap reserves the place for it in the same critical section that removes the entry, so its save is never refused as full; the reservation counts against the cap and lapses with the removed entry's expiry, or after Retention for an entry without one. A delete of an id that holds a reservation and no entry hands the place on to ReplacedBy, keeping its lapse, or frees it when ReplacedBy is empty. */
    ReplacedBy string
}

/* AdmitOptions.Retention is how long a storage that fences writes across instances keeps refusing a write-back of an id the admission removed. */
type AdmitOptions struct {
    Limit bound.Count

    Retention bound.Duration
}

/* AdmitResult.EvictedCount is every entry the admission removed, the named ones included, and the manager journals from it alone; EvictedIds names the removed entries a storage holding clear ids can name; a storage keeping only a digest of each id answers none and fences its own removals for AdmitOptions.Retention. */
type AdmitResult struct {
    EvictedCount int

    EvictedIds []string
}

/* Storage keeps sessions and is safe for concurrent use: the manager serialises Save and Delete per id only, and Load runs unlocked. Every operation but CloseWithContext takes the runtime it runs under first and refuses, in order, a nil runtime, a typed nil or one carrying no context, a closed storage, a bad id or ttl (ResolveTtl), then a done context, before the store is touched; a closed storage carries session.ErrStorageClosed, an empty id session.ErrSessionIdRequired and an Admit of an id the storage does not hold session.ErrAdmittedSessionNotStored, each matched by errors.Is. An operation the store could not answer returns an error marked with exception.MarkInfrastructureFailure, answered 503; every other error is a refusal, answered 500. */
type Storage interface {
    Load(runtimeInstance containercontract.Runtime, sessionId string) (map[string]any, bool, error)

    /* Save keeps the account a stored entry was admitted under, and records an entry held under none, a lapsed one saved again included, under the account session.SavedAccount reads from its values. */
    Save(runtimeInstance containercontract.Runtime, sessionId string, data map[string]any, ttl bound.Duration) error

    /* Delete drops the entry and its place in its account's index. */
    Delete(runtimeInstance containercontract.Runtime, sessionId string, options DeleteOptions) error

    /* Touch moves the expiry of a live entry to now plus ttl when it is nearer than ttl minus interval, and answers whether it wrote; a missing or lapsed entry is answered false and never created, and an unlimited ttl has nothing to move. */
    Touch(runtimeInstance containercontract.Runtime, sessionId string, ttl bound.Duration, interval time.Duration) (bool, error)

    /* Shorten moves the expiry of a live entry to now plus ttl when that is nearer than its expiry, an entry with no expiry included, and answers whether it wrote; it never lengthens an expiry and never rewrites the values, a missing or lapsed entry is answered false and never created, and an unlimited ttl has nothing to shorten. */
    Shorten(runtimeInstance containercontract.Runtime, sessionId string, ttl bound.Duration) (bool, error)

    /* Admit records the stored entry under the account and removes the account's oldest entries past options.Limit, answering how many it removed and the ids it can name, in one critical section per account; an empty account and an id the storage does not hold are refused. */
    Admit(runtimeInstance containercontract.Runtime, sessionId string, account string, options AdmitOptions) (AdmitResult, error)

    CloseWithContext(closeContext context.Context) error
}
