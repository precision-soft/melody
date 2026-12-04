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
}

/* AdmitOptions.Retention is how long a storage that fences writes across instances keeps refusing a write-back of an id the admission removed. */
type AdmitOptions struct {
    Limit bound.Count

    Retention bound.Duration
}

/* Storage keeps sessions and is safe for concurrent use: the manager serialises Save and Delete per id only, and Load runs unlocked. Every operation but CloseWithContext takes the runtime it runs under first and refuses, in order, a nil runtime, a typed nil or one carrying no context, a closed storage, a bad id or ttl (ResolveTtl), then a done context, before the store is touched. */
type Storage interface {
    Load(runtimeInstance containercontract.Runtime, sessionId string) (map[string]any, bool, error)

    /* Save keeps the account a stored entry was admitted under. */
    Save(runtimeInstance containercontract.Runtime, sessionId string, data map[string]any, ttl bound.Duration) error

    /* Delete drops the entry and its place in its account's index. */
    Delete(runtimeInstance containercontract.Runtime, sessionId string, options DeleteOptions) error

    /* Touch moves the expiry of a live entry to now plus ttl when it is nearer than ttl minus interval, and answers whether it wrote; a missing or lapsed entry is answered false and never created, and an unlimited ttl has nothing to move. */
    Touch(runtimeInstance containercontract.Runtime, sessionId string, ttl bound.Duration, interval time.Duration) (bool, error)

    /* Admit records the stored entry under the account and removes the account's oldest entries past options.Limit, answering their ids, in one critical section per account; an empty account and an id the storage does not hold are refused. */
    Admit(runtimeInstance containercontract.Runtime, sessionId string, account string, options AdmitOptions) ([]string, error)

    CloseWithContext(closeContext context.Context) error
}
