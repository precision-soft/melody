package contract

import (
    "errors"
    "time"

    containercontract "github.com/precision-soft/melody/v4/container/contract"
)

/* Middleware wraps the next handler, called again on every request to build its chain. */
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

    /* Window names the window an admitted call was counted in, for the Refund of its units; empty when the call was not counted. */
    Window RateLimitWindow
}

/* RateLimitWindow is a limiter's opaque name of one window of one key, compared for equality only. */
type RateLimitWindow string

/* RefundOptions is what one Refund declares beside its key and units. Window is the RateLimitDecision.Window of the calls given back, required: a refund whose window is not the key's current one is left as it is, so it never reaches a newer window. */
type RefundOptions struct {
    Window RateLimitWindow
}

/* ErrRefundWindowMissing is the refusal of a RateLimiter.Refund that names no window. */
var ErrRefundWindowMissing = errors.New("the refund names no window")

/* AllowOptions is what one Allow declares beside its key; it has no field yet, so that one can be added after the tag where a parameter could not. */
type AllowOptions struct{}

/* ErrRefundUnitsBelowOne is the refusal of a RateLimiter.Refund asked for fewer than one unit. */
var ErrRefundUnitsBelowOne = errors.New("the refund units are below 1")

/* RateLimiter charges one call to a key and answers the decision; a store failure carries exception.MarkInfrastructureFailure, and a denial beside it is answered 503 with Retry-After, never 429. Reset gives a key its whole budget back, Refund the units the caller charged and did not spend. */
type RateLimiter interface {
    Allow(runtimeInstance containercontract.Runtime, key string, options AllowOptions) (RateLimitDecision, error)

    Reset(runtimeInstance containercontract.Runtime, key string) error

    /* Refund takes back up to units calls counted against the key in the window options.Window names, never below zero and never into another window: a key the limiter does not hold, or whose current window is not that one, is left as it is. A units below 1 and an empty window are refused. */
    Refund(runtimeInstance containercontract.Runtime, key string, units int, options RefundOptions) error
}
