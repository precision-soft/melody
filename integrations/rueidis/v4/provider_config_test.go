package rueidis

import (
    "testing"
    "time"

    "github.com/precision-soft/melody/v4/bound"
)

func TestResolveProviderConfig_TheZeroConfigResolvesTheClientAndTheRetryDefaults(t *testing.T) {
    resolved, resolveErr := resolveProviderConfig(ProviderConfig{})
    if nil != resolveErr {
        t.Fatalf("expected the zero config admitted, got %v", resolveErr)
    }

    if 3 != resolved.retry.maxAttempts || 5*time.Second != resolved.client.dialTimeout {
        t.Fatalf("expected the default retry and client, got %+v / %+v", resolved.retry, resolved.client)
    }
}

func TestResolveProviderConfig_AnswersTheRefusalOfEachSectionNamingItsField(t *testing.T) {
    _, clientErr := resolveProviderConfig(ProviderConfig{Client: ClientConfig{DialTimeout: bound.UnlimitedDuration()}})
    expectErrorNamingField(t, clientErr, "ClientConfig.DialTimeout")

    _, retryErr := resolveProviderConfig(ProviderConfig{Retry: RetryConfig{MaxAttempts: bound.Of(0)}})
    expectErrorNamingField(t, retryErr, "RetryConfig.MaxAttempts")
}
