package contract

import (
    "errors"
    "time"

    containercontract "github.com/precision-soft/melody/v4/container/contract"
)

type Middleware func(next Handler) Handler

/* RateLimitDecision is what a limiter answers for one charged call. */
type RateLimitDecision struct {
    /* Allowed already reflects the limiter's failure policy, so it is honoured even beside an error. */
    Allowed bool

    /* RetryAfter is how long until the key is admitted again: set on a denial the limiter can time, zero when the call was admitted or the limiter cannot say. */
    RetryAfter time.Duration

    /* Remaining is the budget left after this call, zero on a denial and beside an error. */
    Remaining int

    /* Limit is the budget of the window. */
    Limit int
}

/* AllowOptions is what one Allow declares beside its key; it has no field yet, so that one can be added after the tag where a parameter could not. */
type AllowOptions struct{}

/* ErrRefundUnitsBelowOne is the refusal of a RateLimiter.Refund asked for fewer than one unit. */
var ErrRefundUnitsBelowOne = errors.New("the refund units are below 1")

/* RateLimiter charges one call to a key and answers the decision. Both doors take the caller's runtime first and refuse a nil one. A store that could not answer returns an error carrying exception.MarkInfrastructureFailure beside the decision its failure policy gives; a denial beside such an error is answered 503 with Retry-After by the framework, never 429, and any other error beside a denial keeps 429. A limiter that makes no round trip need not read the runtime's context. Reset gives a key its whole budget back and Refund gives back units the caller charged and did not spend, both reporting a failure to do so. */
type RateLimiter interface {
    Allow(runtimeInstance containercontract.Runtime, key string, options AllowOptions) (RateLimitDecision, error)

    Reset(runtimeInstance containercontract.Runtime, key string) error

    /* Refund takes back up to units calls counted against the key in its current window, never below zero and never into another window: a key the limiter does not hold, or whose window has lapsed, is left as it is. A units below 1 is refused. */
    Refund(runtimeInstance containercontract.Runtime, key string, units int) error
}
