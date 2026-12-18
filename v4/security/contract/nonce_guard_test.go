package contract

import (
    "testing"
    "time"

    "github.com/precision-soft/melody/v4/bound"
    "github.com/precision-soft/melody/v4/exception"
)

func TestResolveNonceTtl_RefusesAnAbsentAnUnlimitedAndAShortTtlNamingIt(t *testing.T) {
    for name, ttl := range map[string]bound.Duration{
        "absent":    {},
        "unlimited": bound.UnlimitedDuration(),
        "short":     bound.Of(bound.TimeoutMinimum - time.Nanosecond),
    } {
        _, err := ResolveNonceTtl(ttl)
        if nil == err || NonceTtlRule().Name != exception.LogContext(err, exception.LogContextOptions{})["field"] {
            t.Fatalf("%s: expected the ttl refused naming %s, got %v", name, NonceTtlRule().Name, err)
        }
    }
}

func TestResolveNonceTtl_AnswersTheMinimum(t *testing.T) {
    ttl, err := ResolveNonceTtl(bound.Of(bound.TimeoutMinimum))
    if nil != err || bound.TimeoutMinimum != ttl {
        t.Fatalf("expected the minimum admitted, got %s and %v", ttl, err)
    }
}
