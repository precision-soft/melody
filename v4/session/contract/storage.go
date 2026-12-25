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

/* ShortenOptions.RecordedTtl is the ttl Shorten stores at session.SessionKeyTtl in the same write, so a load under a lowered maximum shortens an entry once; absent leaves the stored ttl as it is. */
type ShortenOptions struct {
    RecordedTtl bound.Duration

    /* StoredTtl is the ttl Shorten stores at session.SessionKeyStoredTtl in the same write; absent leaves it as it is. */
    StoredTtl bound.Duration
}

/* TouchOptions.WrittenAt is the instant Touch stores at session.SessionKeyWrittenAt, beside its ttl at session.SessionKeyStoredTtl, in the write that moves the expiry; zero stores neither. */
type TouchOptions struct {
    WrittenAt time.Time

    /* Interval is how much nearer than ttl the expiry must be before Touch moves it; absent or zero moves it at every touch that would move it, and a negative or unlimited one is refused. */
    Interval bound.Duration
}

type LoadOptions struct{}

/* LoadResult.Found is false, with no values, for a missing or lapsed entry. */
type LoadResult struct {
    Values map[string]any

    Found bool
}

type SaveOptions struct{}

/* AdmitResult is what an admission removed; see .documentation/package/SESSION.md. */
type AdmitResult struct {
    EvictedCount int

    EvictedIds []string
}

/* Storage keeps sessions and is safe for concurrent use; see .documentation/package/SESSION.md. */
type Storage interface {
    Load(runtimeInstance containercontract.Runtime, sessionId string, options LoadOptions) (LoadResult, error)

    /* Save keeps the account a stored entry was admitted under, and records an entry held under none, a lapsed one saved again included, under the account session.SavedAccount reads from its values. */
    Save(runtimeInstance containercontract.Runtime, sessionId string, data map[string]any, ttl bound.Duration, options SaveOptions) error

    /* Delete drops the entry and its place in its account's index. A storage that fences writes across instances refuses a rotation of an id already gone while its fence stands, with the cause Save answers. */
    Delete(runtimeInstance containercontract.Runtime, sessionId string, options DeleteOptions) error

    /* Touch moves the expiry of a live entry to now plus ttl when it is nearer than ttl minus options.Interval, storing session.TouchedValues in the same write, and answers whether it wrote; a missing or lapsed entry is answered false and never created, and an unlimited ttl has nothing to move. */
    Touch(runtimeInstance containercontract.Runtime, sessionId string, ttl bound.Duration, options TouchOptions) (bool, error)

    /* Shorten moves a live entry's expiry nearer, never further, and stores session.ShortenedValues in the same write, answering whether it wrote; see .documentation/package/SESSION.md. */
    Shorten(runtimeInstance containercontract.Runtime, sessionId string, ttl bound.Duration, options ShortenOptions) (bool, error)

    /* Admit records the stored entry under the account and removes the account's oldest entries past options.Limit. */
    Admit(runtimeInstance containercontract.Runtime, sessionId string, account string, options AdmitOptions) (AdmitResult, error)

    CloseWithContext(closeContext context.Context) error
}
