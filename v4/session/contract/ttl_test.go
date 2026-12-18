package contract

import (
    "testing"
    "time"

    "github.com/precision-soft/melody/v4/bound"
    "github.com/precision-soft/melody/v4/exception"
)

func TestResolveTtl_RefusesAnAbsentTtl(t *testing.T) {
    expiry, err := ResolveTtl(bound.Duration{})
    if nil == err || "the session ttl is required" != err.Error() {
        t.Fatalf("expected an absent ttl to be refused, got the expiry %s and %v", expiry, err)
    }

    if "ttl" != exception.LogContext(err, exception.LogContextOptions{})["field"] {
        t.Fatalf("expected the refusal to name the ttl, got %v", exception.LogContext(err, exception.LogContextOptions{}))
    }
}

func TestResolveTtl_AnswersZeroForUnlimited(t *testing.T) {
    expiry, err := ResolveTtl(bound.UnlimitedDuration())
    if nil != err || 0 != expiry {
        t.Fatalf("expected unlimited to answer no expiry, got %s and %v", expiry, err)
    }
}

func TestResolveTtl_RefusesBelowTheMinimumAndAdmitsIt(t *testing.T) {
    expiry, err := ResolveTtl(bound.Of(time.Second - time.Nanosecond))
    if nil == err {
        t.Fatalf("expected a ttl under a second to be refused, got the expiry %s", expiry)
    }

    if "ttl" != exception.LogContext(err, exception.LogContextOptions{})["field"] {
        t.Fatalf("expected the refusal to name the ttl, got %v", exception.LogContext(err, exception.LogContextOptions{}))
    }

    admitted, admittedErr := ResolveTtl(bound.Of(time.Second))
    if nil != admittedErr || time.Second != admitted {
        t.Fatalf("expected the minimum ttl to be applied as it is, got %s and %v", admitted, admittedErr)
    }
}

func TestResolveTouchInterval_AnswersZeroForAnAbsentInterval(t *testing.T) {
    interval, err := ResolveTouchInterval(bound.Duration{})
    if nil != err || 0 != interval {
        t.Fatalf("expected an absent interval to answer zero, got %s and %v", interval, err)
    }
}

func TestResolveTouchInterval_AnswersASetInterval(t *testing.T) {
    interval, err := ResolveTouchInterval(bound.Of(30 * time.Minute))
    if nil != err || 30*time.Minute != interval {
        t.Fatalf("expected the set interval answered, got %s and %v", interval, err)
    }
}

func TestResolveTouchInterval_RefusesANegativeAndAnUnlimitedInterval(t *testing.T) {
    for _, interval := range []bound.Duration{bound.Of(-time.Second), bound.UnlimitedDuration()} {
        _, err := ResolveTouchInterval(interval)
        if nil == err || "TouchOptions.Interval" != exception.LogContext(err, exception.LogContextOptions{})["field"] {
            t.Fatalf("expected the interval %s refused naming the field, got %v", interval, err)
        }
    }
}
