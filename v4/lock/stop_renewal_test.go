package lock

import (
    "context"
    "strings"
    "testing"
    "time"

    "github.com/precision-soft/melody/v4/bound"
    "github.com/precision-soft/melody/v4/exception"
)

func TestResolveStopRenewalLimit_AnAbsentLimitTakesTheDefault(t *testing.T) {
    limit, limitErr := resolveStopRenewalLimit("ExclusiveOptions.StopRenewalLimit", bound.Duration{}, time.Second, false)
    if nil != limitErr {
        t.Fatalf("unexpected error: %v", limitErr)
    }

    if true == limit.Unlimited || defaultStopRenewalLimit != limit.Value {
        t.Fatalf("expected the default %v, got %+v", defaultStopRenewalLimit, limit)
    }
}

func TestResolveStopRenewalLimit_AnAbsentLimitIsRaisedToALongerRefreshInterval(t *testing.T) {
    limit, limitErr := resolveStopRenewalLimit("ExclusiveOptions.StopRenewalLimit", bound.Duration{}, 2*time.Minute, false)
    if nil != limitErr {
        t.Fatalf("unexpected error: %v", limitErr)
    }

    if 2*time.Minute != limit.Value {
        t.Fatalf("expected the limit raised to the refresh interval, got %v", limit.Value)
    }
}

func TestResolveStopRenewalLimit_ASetLimitBelowTheRefreshIntervalIsRefusedNamingTheField(t *testing.T) {
    _, limitErr := resolveStopRenewalLimit("ExclusiveOptions.StopRenewalLimit", bound.Of(time.Second), time.Minute, false)
    if nil == limitErr {
        t.Fatalf("expected a limit below the refresh interval refused")
    }

    if "ExclusiveOptions.StopRenewalLimit" != exception.FromError(limitErr).Context()["field"] {
        t.Fatalf("expected the refusal to name the field, got %v", exception.FromError(limitErr).Context())
    }
}

func TestResolveStopRenewalLimit_AnUnlimitedLimitIsAdmitted(t *testing.T) {
    limit, limitErr := resolveStopRenewalLimit("ExclusiveOptions.StopRenewalLimit", bound.UnlimitedDuration(), time.Minute, false)
    if nil != limitErr || false == limit.Unlimited {
        t.Fatalf("expected an unlimited limit admitted, got %+v and %v", limit, limitErr)
    }
}

func TestStopRenewalWatch_ASessionModeWatchNeverExpires(t *testing.T) {
    stopContext, stop := context.WithCancel(context.Background())
    stop()

    watch := newStopRenewalWatch(stopContext, bound.Resolved[time.Duration]{Value: time.Millisecond}, true)
    defer watch.stop()

    if true == watch.passed() {
        t.Fatalf("expected a session-mode watch not to pass at the stop")
    }

    if nil != watch.expired() {
        t.Fatalf("expected a session-mode watch to arm no timer")
    }
}

func TestStopRenewalWatch_PassesOnceTheLimitHasRunOutAfterTheStop(t *testing.T) {
    stopContext, stop := context.WithCancel(context.Background())

    watch := newStopRenewalWatch(stopContext, bound.Resolved[time.Duration]{Value: 10 * time.Millisecond}, false)
    defer watch.stop()

    if true == watch.passed() || nil == watch.stopped() {
        t.Fatalf("expected an unstopped watch not armed and not passed")
    }

    stop()
    if true == watch.passed() {
        t.Fatalf("expected the watch armed, not passed, at the stop")
    }
    if nil != watch.stopped() {
        t.Fatalf("expected an armed watch to answer no stop signal")
    }

    time.Sleep(30 * time.Millisecond)
    if false == watch.passed() {
        t.Fatalf("expected the watch passed once its limit ran out")
    }
}

func TestResolveStopRenewalLimit_ALimitSetBesideASessionLockIsRefusedNamingTheField(t *testing.T) {
    for _, configured := range []bound.Duration{bound.Of(time.Minute), bound.UnlimitedDuration()} {
        _, limitErr := resolveStopRenewalLimit("ExclusiveOptions.StopRenewalLimit", configured, time.Second, true)
        if nil == limitErr || false == strings.Contains(limitErr.Error(), "applies to a lease ttl only") {
            t.Fatalf("expected the limit beside a session lock refused, got %v", limitErr)
        }

        if "ExclusiveOptions.StopRenewalLimit" != exception.FromError(limitErr).Context()["field"] {
            t.Fatalf("expected the refusal to name the field, got %v", exception.FromError(limitErr).Context())
        }
    }

    if _, limitErr := resolveStopRenewalLimit("ExclusiveOptions.StopRenewalLimit", bound.Duration{}, time.Second, true); nil != limitErr {
        t.Fatalf("expected a limit left out admitted beside a session lock, got %v", limitErr)
    }
}
