package contract

import (
    "testing"
    "time"

    "github.com/precision-soft/melody/v4/bound"
    "github.com/precision-soft/melody/v4/exception"
)

func TestResolveTokenTtl_RefusesAnAbsentAndAShortTtlNamingIt(t *testing.T) {
    for name, ttl := range map[string]bound.Duration{
        "absent": {},
        "short":  bound.Of(bound.TtlMinimum - time.Nanosecond),
    } {
        _, err := ResolveTokenTtl(ttl)
        if nil == err || TokenTtlRule().Name != exception.LogContext(err, exception.LogContextOptions{})["field"] {
            t.Fatalf("%s: expected the ttl refused naming %s, got %v", name, TokenTtlRule().Name, err)
        }
    }
}

func TestResolveTokenTtl_AnswersZeroForUnlimitedAndTheMinimumAsIs(t *testing.T) {
    expiry, err := ResolveTokenTtl(bound.UnlimitedDuration())
    if nil != err || 0 != expiry {
        t.Fatalf("expected unlimited to answer no expiry, got %s and %v", expiry, err)
    }

    expiry, err = ResolveTokenTtl(bound.Of(bound.TtlMinimum))
    if nil != err || bound.TtlMinimum != expiry {
        t.Fatalf("expected the minimum admitted, got %s and %v", expiry, err)
    }
}
