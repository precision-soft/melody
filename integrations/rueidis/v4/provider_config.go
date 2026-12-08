package rueidis

import (
    loggingcontract "github.com/precision-soft/melody/v4/logging/contract"
)

/* ProviderConfig declares how the provider opens a client; its zero value is the default, a pinged client with no client-side cache, the default boot ping deadline and the default retry. */
type ProviderConfig struct {
    Client ClientConfig

    Retry RetryConfig

    /* Logger is the journal the connection retry reports in, the emergency logger when nil; see the README. */
    Logger loggingcontract.Logger
}

type resolvedProvider struct {
    client resolvedClient
    retry  resolvedRetry
}

func resolveProviderConfig(config ProviderConfig) (resolvedProvider, error) {
    client, clientErr := resolveClient(config.Client)
    if nil != clientErr {
        return resolvedProvider{}, clientErr
    }

    retry, retryErr := resolveRetry(config.Retry)
    if nil != retryErr {
        return resolvedProvider{}, retryErr
    }

    return resolvedProvider{
        client: client,
        retry:  retry,
    }, nil
}
