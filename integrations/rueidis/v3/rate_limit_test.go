package rueidis

import (
    "context"
    "errors"
    "fmt"
    "os"
    "strings"
    "testing"
    "time"

    "github.com/precision-soft/melody/v3/container"
    "github.com/precision-soft/melody/v3/exception"
    loggingcontract "github.com/precision-soft/melody/v3/logging/contract"
    "github.com/precision-soft/melody/v3/runtime"
    runtimecontract "github.com/precision-soft/melody/v3/runtime/contract"
    "github.com/redis/rueidis"
)

func rateLimiterTestClient(t *testing.T) rueidis.Client {
    t.Helper()

    address := os.Getenv("REDIS_ADDRESS")
    if "" == address {
        t.Skip("REDIS_ADDRESS not set; skipping redis rate limiter integration test")
    }

    client, clientErr := rueidis.NewClient(rueidis.ClientOption{InitAddress: []string{address}})
    if nil != clientErr {
        t.Fatalf("could not connect to redis: %v", clientErr)
    }

    t.Cleanup(client.Close)

    return client
}

func rateLimiterTestRuntime() runtimecontract.Runtime {
    serviceContainer := container.NewContainer()
    return runtime.New(context.Background(), serviceContainer.NewScope(), serviceContainer)
}

func closedTestClient(t *testing.T) rueidis.Client {
    t.Helper()

    address := os.Getenv("REDIS_ADDRESS")
    if "" == address {
        t.Skip("REDIS_ADDRESS not set; skipping redis rate limiter integration test")
    }

    client, clientErr := rueidis.NewClient(rueidis.ClientOption{InitAddress: []string{address}})
    if nil != clientErr {
        t.Fatalf("could not connect to redis: %v", clientErr)
    }

    client.Close()

    return client
}

func TestRateLimiter_SharedLimitAcrossInstances(t *testing.T) {
    client := rateLimiterTestClient(t)

    key := "shared:" + t.Name()

    first := NewRateLimiter(client, 3, time.Minute, WithRateLimiterKeyPrefix("melody:test:rate_limit:"))
    second := NewRateLimiter(client, 3, time.Minute, WithRateLimiterKeyPrefix("melody:test:rate_limit:"))
    defer first.Reset(key)

    if false == first.Allow(key) || false == second.Allow(key) || false == first.Allow(key) {
        t.Fatalf("expected the first three requests to be allowed")
    }

    if true == second.Allow(key) {
        t.Fatalf("expected the fourth request to be denied across instances")
    }
}

func TestRateLimiter_ResetClearsTheWindow(t *testing.T) {
    client := rateLimiterTestClient(t)

    key := "reset:" + t.Name()

    limiter := NewRateLimiter(client, 1, time.Minute, WithRateLimiterKeyPrefix("melody:test:rate_limit:"))
    defer limiter.Reset(key)

    if false == limiter.Allow(key) {
        t.Fatalf("expected the first request to be allowed")
    }

    if true == limiter.Allow(key) {
        t.Fatalf("expected the second request to be denied")
    }

    limiter.Reset(key)

    if false == limiter.Allow(key) {
        t.Fatalf("expected the request after reset to be allowed")
    }
}

func TestRateLimiter_WindowExpires(t *testing.T) {
    client := rateLimiterTestClient(t)

    key := "expiry:" + t.Name()

    limiter := NewRateLimiter(client, 1, 150*time.Millisecond, WithRateLimiterKeyPrefix("melody:test:rate_limit:"))
    defer limiter.Reset(key)

    if false == limiter.Allow(key) {
        t.Fatalf("expected the first request to be allowed")
    }

    if true == limiter.Allow(key) {
        t.Fatalf("expected the second request to be denied inside the window")
    }

    time.Sleep(250 * time.Millisecond)

    if false == limiter.Allow(key) {
        t.Fatalf("expected a request in the next window to be allowed")
    }
}

func TestRateLimiter_AllowWithRuntimeSharesTheCounter(t *testing.T) {
    client := rateLimiterTestClient(t)
    runtimeInstance := rateLimiterTestRuntime()

    key := "runtime:" + t.Name()

    limiter := NewRateLimiter(client, 1, time.Minute, WithRateLimiterKeyPrefix("melody:test:rate_limit:"))
    defer limiter.Reset(key)

    allowed, allowErr := limiter.AllowWithRuntime(runtimeInstance, key)
    if nil != allowErr || false == allowed {
        t.Fatalf("expected the first request to be allowed: %v %v", allowed, allowErr)
    }

    if true == limiter.Allow(key) {
        t.Fatalf("expected the plain path to see the same counter")
    }
}

func TestRateLimiter_AllowWithRuntimeAppliesCallTimeout(t *testing.T) {
    client := rateLimiterTestClient(t)
    runtimeInstance := rateLimiterTestRuntime()

    key := "timeout:" + t.Name()

    limiter := NewRateLimiter(
        client,
        100,
        time.Minute,
        WithRateLimiterKeyPrefix("melody:test:rate_limit:"),
        WithRateLimiterCallTimeout(time.Nanosecond),
    )
    defer limiter.Reset(key)

    allowed, allowErr := limiter.AllowWithRuntime(runtimeInstance, key)
    if nil == allowErr {
        t.Fatalf("expected the 1ns call timeout to bound AllowWithRuntime and surface a deadline error")
    }

    if true == allowed {
        t.Fatalf("expected the fail-closed default to deny when the call timeout is exceeded")
    }
}

func TestRateLimiter_FailClosedDeniesOnStoreFailure(t *testing.T) {
    client := closedTestClient(t)

    var observed error
    limiter := NewRateLimiter(client, 100, time.Minute, WithRateLimiterOnError(func(err error) {
        observed = err
    }))

    if true == limiter.Allow("failure:closed") {
        t.Fatalf("expected the fail-closed default to deny on a store failure")
    }

    if nil == observed {
        t.Fatalf("expected the store failure to reach the error observer")
    }
}

func TestRateLimiter_FailOpenAllowsOnStoreFailure(t *testing.T) {
    client := closedTestClient(t)

    limiter := NewRateLimiter(client, 100, time.Minute, WithRateLimiterFailureMode(FailureModeOpen))

    if false == limiter.Allow("failure:open") {
        t.Fatalf("expected fail-open to allow on a store failure")
    }
}

func TestRateLimiter_AllowWithRuntimeReportsStoreFailure(t *testing.T) {
    client := closedTestClient(t)
    runtimeInstance := rateLimiterTestRuntime()

    limiter := NewRateLimiter(client, 100, time.Minute)

    allowed, allowErr := limiter.AllowWithRuntime(runtimeInstance, "failure:runtime")
    if nil == allowErr {
        t.Fatalf("expected the store failure to be returned")
    }

    if true == allowed {
        t.Fatalf("expected the fail-closed default to deny alongside the returned error")
    }
}

func TestRateLimiter_NonPositiveCallTimeoutFallsBackToTheDefault(t *testing.T) {
    cases := map[string]time.Duration{
        "zero":     0,
        "negative": -1 * time.Second,
    }

    for name, timeout := range cases {
        t.Run(name, func(t *testing.T) {
            instance := &RateLimiter{callTimeout: defaultRateLimiterCallTimeout}

            WithRateLimiterCallTimeout(timeout)(instance)

            if defaultRateLimiterCallTimeout != instance.callTimeout {
                t.Fatalf("expected a %v call timeout to fall back to the default, got %v", timeout, instance.callTimeout)
            }
        })
    }
}

func TestRateLimiter_PositiveCallTimeoutIsKept(t *testing.T) {
    instance := &RateLimiter{callTimeout: defaultRateLimiterCallTimeout}

    WithRateLimiterCallTimeout(750 * time.Millisecond)(instance)

    if 750*time.Millisecond != instance.callTimeout {
        t.Fatalf("expected a positive call timeout to be kept, got %v", instance.callTimeout)
    }
}

func TestRateLimiter_ReArmsTheWindowOnAKeyThatLostItsExpiry(t *testing.T) {
    client := rateLimiterTestClient(t)

    key := "persisted:" + t.Name()
    fullKey := defaultRateLimiterPrefix + key

    limiter := NewRateLimiter(client, 5, time.Minute)

    t.Cleanup(func() {
        _ = client.Do(context.Background(), client.B().Del().Key(fullKey).Build()).Error()
    })

    if deleteErr := client.Do(context.Background(), client.B().Del().Key(fullKey).Build()).Error(); nil != deleteErr {
        t.Fatalf("could not clear the key: %v", deleteErr)
    }

    limiter.Allow(key)

    if persistErr := client.Do(context.Background(), client.B().Persist().Key(fullKey).Build()).Error(); nil != persistErr {
        t.Fatalf("could not strip the expiry: %v", persistErr)
    }

    limiter.Allow(key)

    remaining, remainingErr := client.Do(context.Background(), client.B().Pttl().Key(fullKey).Build()).AsInt64()
    if nil != remainingErr {
        t.Fatalf("could not read the remaining ttl: %v", remainingErr)
    }

    if 0 >= remaining {
        t.Fatalf("expected the window to be re-armed on a key carrying no expiry, got a ttl of %d", remaining)
    }
}

func TestRateLimiter_TheCallersCancellationIsNotAStoreFailureAndTakesTheFailureModeVerdict(t *testing.T) {
    client := rateLimiterTestClient(t)

    limiter := NewRateLimiter(client, 5, time.Minute)

    cancelledContext, cancel := context.WithCancel(context.Background())
    cancel()

    allowed, allowErr := limiter.allow(cancelledContext, cancelledContext, "cancel-classification")
    if nil == allowErr {
        t.Fatal("expected the cancelled call to fail")
    }

    if false == strings.Contains(allowErr.Error(), "cancelled by the caller") {
        t.Fatalf("expected the cancellation named apart from a store failure, got %q", allowErr.Error())
    }

    if true == allowed {
        t.Fatal("expected the default limiter to refuse a cancelled call, as it refuses a store failure")
    }

    openLimiter := NewRateLimiter(client, 5, time.Minute, WithRateLimiterFailureMode(FailureModeOpen))

    openAllowed, openErr := openLimiter.allow(cancelledContext, cancelledContext, "cancel-classification")
    if nil == openErr || false == openAllowed {
        t.Fatalf("expected a limiter that fails open to admit a cancelled call and still report it, got allowed %v error %v", openAllowed, openErr)
    }
}

func TestRateLimiter_WithoutAnObserverTheFailureIsRecordedAndMarked(t *testing.T) {
    for _, testCase := range []struct {
        name    string
        cause   error
        level   loggingcontract.Level
        message string
    }{
        {
            name:    "a store outage",
            cause:   errors.New("connection refused"),
            level:   loggingcontract.LevelError,
            message: "rate limiter store failure",
        },
        {
            name:    "the caller's own cancellation is not an outage",
            cause:   context.Canceled,
            level:   loggingcontract.LevelWarning,
            message: "rate limiter call cancelled",
        },
        {
            name:    "the caller's own deadline is not an outage",
            cause:   errCallerDeadline,
            level:   loggingcontract.LevelWarning,
            message: "rate limiter call ended by the caller's deadline",
        },
    } {
        t.Run(testCase.name, func(t *testing.T) {
            limiter := &RateLimiter{}
            logger := &capturingLogger{}

            failure := exception.NewError("redis rate limiter store failure", map[string]any{"key": "actor"}, testCase.cause)

            reported := limiter.reportError(logger, failure)

            if 1 != len(logger.records) {
                t.Fatalf("expected exactly one record, got %d: %v", len(logger.records), logger.records)
            }

            if testCase.message != logger.records[0].message {
                t.Fatalf("message = %q, want %q", logger.records[0].message, testCase.message)
            }

            if testCase.level != logger.records[0].level {
                t.Fatalf("level = %v, want %v", logger.records[0].level, testCase.level)
            }

            if false == exception.IsAlreadyLogged(reported) {
                t.Fatal("the failure must come back marked, or the http sites file it a second time")
            }
        })
    }
}

func TestRateLimiter_AGivenObserverReplacesTheRecordAndLeavesTheErrorUnmarked(t *testing.T) {
    observed := make([]error, 0)
    logger := &capturingLogger{}

    limiter := &RateLimiter{}
    WithRateLimiterOnError(func(err error) {
        observed = append(observed, err)
    })(limiter)

    failure := exception.NewError("redis rate limiter store failure", map[string]any{"key": "actor"}, errors.New("connection refused"))

    reported := limiter.reportError(logger, failure)

    if 1 != len(observed) {
        t.Fatalf("the observer must receive the failure, got %d", len(observed))
    }

    if 0 != len(logger.records) {
        t.Fatalf("a given observer replaces the record rather than adding to it, got %v", logger.records)
    }

    if true == exception.IsAlreadyLogged(reported) {
        t.Fatal("a failure handed to the application's own observer must not be marked as journalled")
    }
}

func TestRateLimiter_RecordsAFailureWithoutACallLoggerInTheLoggerItWasBuiltWith(t *testing.T) {
    client := closedTestClient(t)
    configured := &capturingLogger{}

    limiter := NewRateLimiter(client, 100, time.Minute, WithRateLimiterLogger(configured))
    limiter.Reset("account:user-2")

    if 1 != len(configured.records) || "rate limiter store failure" != configured.records[0].message {
        t.Fatalf("expected the failed reset recorded once in the configured logger, got %v", configured.records)
    }

    requestLogger := &capturingLogger{}
    failure := exception.NewError("redis rate limiter store failure", map[string]any{"key": "actor"}, errors.New("connection refused"))
    _ = limiter.reportError(requestLogger, failure)

    if 1 != len(requestLogger.records) || 1 != len(configured.records) {
        t.Fatalf("expected the call's own logger to take the record, got %v beside %v", requestLogger.records, configured.records)
    }
}

func TestRateLimiter_ReadsATypedNilLoggerAsAbsent(t *testing.T) {
    failure := exception.NewError("redis rate limiter store failure", map[string]any{"key": "actor"}, errors.New("connection refused"))

    configured := &capturingLogger{}
    limiter := &RateLimiter{logger: configured}
    _ = limiter.reportError((*capturingLogger)(nil), failure)

    if 1 != len(configured.records) {
        t.Fatalf("expected a typed-nil call logger to fall to the configured one, got %v", configured.records)
    }

    limiter = &RateLimiter{logger: (*capturingLogger)(nil)}
    if reported := limiter.reportError(nil, failure); false == exception.IsAlreadyLogged(reported) {
        t.Fatal("expected a typed-nil configured logger to fall to the emergency logger and mark the failure")
    }
}

func TestRateLimiter_TheCallersDeadlineIsNotAStoreFailure(t *testing.T) {
    client := rateLimiterTestClient(t)

    limiter := NewRateLimiter(client, 5, time.Minute)

    expiredParent, cancelParent := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
    defer cancelParent()

    callContext, cancelCall := context.WithTimeout(expiredParent, time.Minute)
    defer cancelCall()

    _, allowErr := limiter.allow(expiredParent, callContext, "deadline-classification")
    if nil == allowErr || false == strings.Contains(allowErr.Error(), "caller's deadline") {
        t.Fatalf("expected the caller's deadline named apart from a store failure, got %v", allowErr)
    }

    if false == errors.Is(allowErr, context.DeadlineExceeded) {
        t.Fatalf("expected the deadline to stay reachable through errors.Is, got %v", allowErr)
    }
}

func TestRateLimiter_ReportErrorReturnsOnACyclicChain(t *testing.T) {
    first := &rateLimiterCyclicError{}
    first.next = &rateLimiterCyclicError{next: first}

    limiter := &RateLimiter{}

    done := make(chan struct{})
    go func() {
        defer close(done)

        if nil == limiter.reportError(nil, first) {
            t.Error("expected the failure back")
        }
    }()

    select {
    case <-done:
    case <-time.After(5 * time.Second):
        t.Fatal("expected the call to return on an error chain that reaches itself")
    }
}

type rateLimiterCyclicError struct {
    next error
}

func (instance *rateLimiterCyclicError) Error() string {
    return "cyclic link"
}

func (instance *rateLimiterCyclicError) Unwrap() error {
    return instance.next
}

func TestRateLimiter_AnAttemptIsNotFailedByTheCancelledDialOfAnother(t *testing.T) {
    prefix := fmt.Sprintf("melody:test:%s:%d:", t.Name(), time.Now().UnixNano())

    writesOverRefusedDials(t, func(client rueidis.Client, index int) error {
        _, allowErr := NewRateLimiter(client, 100, time.Minute, WithRateLimiterKeyPrefix(prefix)).AllowWithRuntime(rateLimiterTestRuntime(), fmt.Sprintf("%d", index))

        return allowErr
    })
}

func TestRateLimiter_AResetIsNotLostToTheCancelledDialOfAnother(t *testing.T) {
    prefix := fmt.Sprintf("melody:test:%s:%d:", t.Name(), time.Now().UnixNano())
    plain, _ := refusedDialsClient(t)

    writesOverRefusedDials(t, func(client rueidis.Client, index int) error {
        key := fmt.Sprintf("%d", index)
        spent := NewRateLimiter(plain, 1, time.Minute, WithRateLimiterKeyPrefix(prefix))
        if _, allowErr := spent.AllowWithRuntime(rateLimiterTestRuntime(), key); nil != allowErr {
            return allowErr
        }

        NewRateLimiter(client, 1, time.Minute, WithRateLimiterKeyPrefix(prefix)).Reset(key)

        allowed, allowErr := spent.AllowWithRuntime(rateLimiterTestRuntime(), key)
        if nil == allowErr && false == allowed {
            return errors.New("the budget outlived the reset")
        }

        return allowErr
    })
}
