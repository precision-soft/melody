package mysql

import (
    "crypto/tls"
    "errors"
)

/* ErrPostBuildHookDroppedTls heads the refusal of an open whose PostBuildHook left the connection without a TLS session, with a plaintext fallback, or with a session that checks no certificate (InsecureSkipVerify with neither a VerifyPeerCertificate nor a VerifyConnection), while Insecure is not set: the hook runs last, so the session is judged again after it, at the open, not at boot. */
var ErrPostBuildHookDroppedTls = errors.New("the post-build hook dropped the tls session")

/* ProviderConfig declares how the provider opens a database; its zero value is the default, a verifying TLS session over the default pool, deadlines and retry. */
type ProviderConfig struct {
    Pool PoolConfig

    Timeout TimeoutConfig

    Retry RetryConfig

    /* PostBuildHook reaches the driver configuration the typed fields do not, handed the opener's runtime under the connect timeout, whose context ends when the open returns: resolve through its scope, never keep it; nil runs none, and a runtime whose scope is nil is refused naming this field. The TLS session is judged again after it, at the open: a hook that leaves none, or one checking no certificate, without Insecure fails the open with ErrPostBuildHookDroppedTls. */
    PostBuildHook PostBuildHook

    /* Insecure dials a plaintext connection where the default dials a verifying TLS session: the deliberate opt-out for a database reached over a trusted network or one that speaks no TLS. */
    Insecure bool

    /* TlsConfig is an explicit TLS session, to pin a server certificate or present a client one; set beside Insecure, NewProvider refuses both. */
    TlsConfig *tls.Config
}

type resolvedProvider struct {
    pool    resolvedPool
    timeout resolvedTimeout
    retry   resolvedRetry
}

func resolveProviderConfig(config ProviderConfig) (resolvedProvider, error) {
    pool, poolErr := resolvePool(config.Pool)
    if nil != poolErr {
        return resolvedProvider{}, poolErr
    }

    timeout, timeoutErr := resolveTimeout(config.Timeout)
    if nil != timeoutErr {
        return resolvedProvider{}, timeoutErr
    }

    retry, retryErr := resolveRetry(config.Retry)
    if nil != retryErr {
        return resolvedProvider{}, retryErr
    }

    return resolvedProvider{
        pool:    pool,
        timeout: timeout,
        retry:   retry,
    }, nil
}
