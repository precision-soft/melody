package security

import (
    "testing"
    "time"

    "github.com/precision-soft/melody/v4/clock"
)

func TestHmacTokenSource_AUsedEnvelopeIsRefusedByAnInstanceWhoseClockIsBehind(t *testing.T) {
    for _, behind := range []time.Duration{0, 2 * time.Second, 20 * time.Second} {
        start := time.Date(2026, time.December, 27, 12, 0, 0, 0, time.UTC)
        guardClock := clock.NewFrozenClock(start)
        behindClock := clock.NewFrozenClock(start.Add(-behind))
        guard := NewInMemoryNonceGuard(InMemoryNonceGuardConfig{Clock: guardClock})
        first := NewHmacTokenSource(hmacTestSecrets(), hmacTestApplications(), HmacTokenSourceConfig{NonceGuard: guard, Clock: guardClock})
        second := NewHmacTokenSource(hmacTestSecrets(), hmacTestApplications(), HmacTokenSourceConfig{NonceGuard: guard, Clock: behindClock})
        signer := NewHmacEnvelopeSigner(hmacTestRuntime(), hmacTestSecrets(), "wms-service", HmacEnvelopeSignerConfig{Clock: guardClock})

        header, signErr := signer.Sign(newTestRuntime(), "GET", "/internal/ping", nil, SignOptions{})
        if nil != signErr {
            t.Fatal(signErr)
        }

        if token, _ := first.Resolve(testRuntime(), hmacRequest("GET", "/internal/ping", nil, signer.HeaderName(), header)); false == token.IsAuthenticated() {
            t.Fatal("expected the first use accepted")
        }

        for elapsed := 1; elapsed <= 90; elapsed++ {
            guardClock.Advance(time.Second)
            behindClock.Advance(time.Second)

            if token, _ := second.Resolve(testRuntime(), hmacRequest("GET", "/internal/ping", nil, signer.HeaderName(), header)); true == token.IsAuthenticated() {
                t.Fatalf("a used envelope was accepted again after %ds by a clock %s behind", elapsed, behind)
            }
        }
    }
}
