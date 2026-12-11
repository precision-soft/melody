package contract

import (
    "testing"
    "time"

    "github.com/precision-soft/melody/v4/bound"
    "github.com/precision-soft/melody/v4/exception"
)

func TestResolveFailedAttemptWindow_RefusesAnAbsentAnUnlimitedAndAShortWindowNamingIt(t *testing.T) {
    for name, window := range map[string]bound.Duration{
        "absent":    {},
        "unlimited": bound.UnlimitedDuration(),
        "short":     bound.Of(bound.TtlMinimum - time.Nanosecond),
    } {
        _, err := ResolveFailedAttemptWindow(window)
        if nil == err || FailedAttemptWindowRule().Name != exception.LogContext(err, exception.LogContextOptions{})["field"] {
            t.Fatalf("%s: expected the window refused naming %s, got %v", name, FailedAttemptWindowRule().Name, err)
        }
    }
}

func TestResolveFailedAttemptWindow_AnswersTheMinimum(t *testing.T) {
    window, err := ResolveFailedAttemptWindow(bound.Of(bound.TtlMinimum))
    if nil != err || bound.TtlMinimum != window {
        t.Fatalf("expected the minimum admitted, got %s and %v", window, err)
    }
}
