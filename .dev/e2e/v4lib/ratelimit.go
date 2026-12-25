package main

import (
    "fmt"
    "time"

    melodyrueidis "github.com/precision-soft/melody/integrations/rueidis/v4"
    httpcontract "github.com/precision-soft/melody/v4/http/contract"
)

/* runRateLimitCheck drives the v4 redis fixed-window limiter against a live redis: the budget spent exactly once with the remaining count and the retry-after of the denial, a budget per key, Reset, a window that lapses, and a store outage answered by the failure mode, closed by default and open only when declared */
func runRateLimitCheck(address string) {
    runtimeInstance := newRuntime()

    connection := openRedisConnection(runtimeInstance, address, "rate limit")
    defer connection.CloseWithContext(runtimeInstance.Context())

    prefix := fmt.Sprintf("melody-e2e-v4:rate_limit:%d:", time.Now().UnixNano())
    limiter := melodyrueidis.NewRateLimiter(connection, "e2e", 3, time.Minute, melodyrueidis.RateLimiterConfig{KeyPrefix: prefix})

    for attempt := 1; attempt <= 3; attempt++ {
        decision, allowErr := limiter.Allow(runtimeInstance, "actor-1", httpcontract.AllowOptions{})
        if nil != allowErr || false == decision.Allowed || 3-attempt != decision.Remaining || 3 != decision.Limit {
            fail("v4 rate limit: call %d of 3 answered %+v (%v), wanted admitted with %d remaining of 3", attempt, decision, allowErr, 3-attempt)
        }
    }
    pass("v4 rate limiter admitted the full budget, counting the remaining calls down (3 of 3)")

    denied, deniedErr := limiter.Allow(runtimeInstance, "actor-1", httpcontract.AllowOptions{})
    if nil != deniedErr || true == denied.Allowed || 0 >= denied.RetryAfter || time.Minute < denied.RetryAfter {
        fail("v4 rate limit: the call past the budget answered %+v (%v), wanted a denial timed within the window", denied, deniedErr)
    }
    pass("v4 rate limiter denied the call past the budget, retry after %s", denied.RetryAfter.Round(time.Second))

    if other, otherErr := limiter.Allow(runtimeInstance, "actor-2", httpcontract.AllowOptions{}); nil != otherErr || false == other.Allowed {
        fail("v4 rate limit: a distinct key was denied on its first call (%+v, %v)", other, otherErr)
    }
    pass("v4 rate limiter budgets are per key")

    if resetErr := limiter.Reset(runtimeInstance, "actor-1"); nil != resetErr {
        fail("v4 rate limit: reset: %v", resetErr)
    }
    if afterReset, afterResetErr := limiter.Allow(runtimeInstance, "actor-1", httpcontract.AllowOptions{}); nil != afterResetErr || false == afterReset.Allowed {
        fail("v4 rate limit: the key was still denied after Reset (%+v, %v)", afterReset, afterResetErr)
    }
    pass("v4 rate limiter Reset restored the budget")

    windowLimiter := melodyrueidis.NewRateLimiter(connection, "e2e-window", 1, 300*time.Millisecond, melodyrueidis.RateLimiterConfig{KeyPrefix: prefix})
    first, _ := windowLimiter.Allow(runtimeInstance, "actor-window", httpcontract.AllowOptions{})
    second, _ := windowLimiter.Allow(runtimeInstance, "actor-window", httpcontract.AllowOptions{})
    time.Sleep(600 * time.Millisecond)
    third, _ := windowLimiter.Allow(runtimeInstance, "actor-window", httpcontract.AllowOptions{})
    if false == first.Allowed || true == second.Allowed || false == third.Allowed {
        fail("v4 rate limit: the window answered %v, %v, then %v after it lapsed, wanted admitted, denied, admitted", first.Allowed, second.Allowed, third.Allowed)
    }
    pass("v4 rate limiter window lapsed and restored the budget")

    /* a connection closed under the limiter is the outage: the decision is the failure mode's, answered beside the error */
    brokenConnection := openRedisConnection(runtimeInstance, address, "rate limit")
    if closeErr := brokenConnection.CloseWithContext(runtimeInstance.Context()); nil != closeErr {
        fail("v4 rate limit: close the connection to break: %v", closeErr)
    }

    closedLimiter := melodyrueidis.NewRateLimiter(brokenConnection, "e2e-closed", 10, time.Minute, melodyrueidis.RateLimiterConfig{KeyPrefix: prefix})
    closedDecision, closedErr := closedLimiter.Allow(runtimeInstance, "actor-closed", httpcontract.AllowOptions{})
    if true == closedDecision.Allowed || nil == closedErr {
        fail("v4 rate limit: an unreachable store answered %+v (%v) under the closed default, wanted a denial beside the error", closedDecision, closedErr)
    }
    pass("v4 rate limiter failed closed on an unreachable store and answered the failure")

    openLimiter := melodyrueidis.NewRateLimiter(brokenConnection, "e2e-open", 10, time.Minute, melodyrueidis.RateLimiterConfig{KeyPrefix: prefix, FailureMode: melodyrueidis.RateLimiterFailureOpen})
    openDecision, openErr := openLimiter.Allow(runtimeInstance, "actor-open", httpcontract.AllowOptions{})
    if false == openDecision.Allowed || nil == openErr {
        fail("v4 rate limit: an unreachable store answered %+v (%v) under the declared open mode, wanted an admission beside the error", openDecision, openErr)
    }
    pass("v4 rate limiter failed open on an unreachable store when declared, still answering the failure")
}
