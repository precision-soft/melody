package rueidis

import (
    "crypto/tls"
    "time"

    "github.com/precision-soft/melody/v4/bound"
    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
    "github.com/redis/rueidis"
)

/* ClientConfig is the client the provider builds; its zero value is the default, a client named nothing on database 0, verified by a boot ping, with no client-side cache. */
type ClientConfig struct {
    ClientName string

    SelectDatabase int

    /* TlsConfig is the TLS session of every connection; nil dials in clear, named once per address off this machine under PlaintextAddressBootWarningName. */
    TlsConfig *tls.Config

    /* DialTimeout bounds the dial of every connection: 5s by default, at least 1ms, unlimited refused, so the library's own dial default never governs a dial. */
    DialTimeout bound.Duration

    /* ConnectionWriteTimeout is the per-connection write deadline and the cadence of the library's background pings: 5s by default, at least 1ms, unlimited refused, since the library has no unbounded form. */
    ConnectionWriteTimeout bound.Duration

    /* BootPingTimeout bounds the ping that verifies the store answers before Open returns, within the caller's context: 3s by default, at least 1ms, unlimited refused, since an unbounded ping against a store that never answers would hold the open for as long as the caller's context allows. */
    BootPingTimeout bound.Duration

    /* BootPingDisabled skips the ping that verifies the store answers before Open returns; a dead address still refuses at client creation. */
    BootPingDisabled bool

    /* LazyDial moves the dial from Open to the connection's first ClientWithRuntime, the retry schedule and the boot ping included: Open still refuses an empty address, and NewProvider has judged this configuration, but what only the store answers, an unreachable address, a wrong credential, a refused database or TLS session, is learned at the first command; a process that sends no command dials nothing. */
    LazyDial bool

    /* ClientSideCacheEnabled turns the library's client-side cache on, which needs RESP3. */
    ClientSideCacheEnabled bool

    /* ClientSideCacheBytes is the client-side cache's budget for each connection: 128 MiB by default, at least 1, unlimited refused, and refused when the cache is not enabled. */
    ClientSideCacheBytes bound.Count
}

var clientDialTimeoutRule = bound.Rule[time.Duration]{
    Name:    "ClientConfig.DialTimeout",
    Default: 5 * time.Second,
    Minimum: bound.TimeoutMinimum,
}

var clientConnectionWriteTimeoutRule = bound.Rule[time.Duration]{
    Name:    "ClientConfig.ConnectionWriteTimeout",
    Default: 5 * time.Second,
    Minimum: bound.TimeoutMinimum,
}

var clientBootPingTimeoutRule = bound.Rule[time.Duration]{
    Name:    "ClientConfig.BootPingTimeout",
    Default: 3 * time.Second,
    Minimum: bound.TimeoutMinimum,
}

var clientSideCacheBytesRule = bound.Rule[int]{
    Name:    "ClientConfig.ClientSideCacheBytes",
    Default: rueidis.DefaultCacheBytes,
    Minimum: 1,
}

type resolvedClient struct {
    clientName             string
    selectDatabase         int
    tlsConfig              *tls.Config
    dialTimeout            time.Duration
    connectionWriteTimeout time.Duration
    bootPingTimeout        time.Duration
    bootPingDisabled       bool
    lazyDial               bool
    clientSideCacheEnabled bool
    clientSideCacheBytes   int
}

func resolveClient(config ClientConfig) (resolvedClient, error) {
    dialTimeout, dialTimeoutErr := bound.Resolve(config.DialTimeout, clientDialTimeoutRule)
    if nil != dialTimeoutErr {
        return resolvedClient{}, dialTimeoutErr
    }

    connectionWriteTimeout, connectionWriteTimeoutErr := bound.Resolve(config.ConnectionWriteTimeout, clientConnectionWriteTimeoutRule)
    if nil != connectionWriteTimeoutErr {
        return resolvedClient{}, connectionWriteTimeoutErr
    }

    bootPingTimeout, bootPingTimeoutErr := bound.Resolve(config.BootPingTimeout, clientBootPingTimeoutRule)
    if nil != bootPingTimeoutErr {
        return resolvedClient{}, bootPingTimeoutErr
    }

    if false == config.ClientSideCacheEnabled && false == config.ClientSideCacheBytes.IsAbsent() {
        return resolvedClient{}, exception.NewError(
            "the client-side cache budget is set while the client-side cache is not enabled",
            exceptioncontract.Context{
                "field":     "ClientConfig.ClientSideCacheBytes",
                "enabledBy": "ClientConfig.ClientSideCacheEnabled",
            },
            nil,
        )
    }

    clientSideCacheBytes, clientSideCacheBytesErr := bound.Resolve(config.ClientSideCacheBytes, clientSideCacheBytesRule)
    if nil != clientSideCacheBytesErr {
        return resolvedClient{}, clientSideCacheBytesErr
    }

    /* cloned so a caller mutating its config after the provider was built changes no client it opens */
    tlsConfig := config.TlsConfig
    if nil != tlsConfig {
        tlsConfig = tlsConfig.Clone()
    }

    return resolvedClient{
        clientName:             config.ClientName,
        selectDatabase:         config.SelectDatabase,
        tlsConfig:              tlsConfig,
        dialTimeout:            dialTimeout.Value,
        connectionWriteTimeout: connectionWriteTimeout.Value,
        bootPingTimeout:        bootPingTimeout.Value,
        bootPingDisabled:       config.BootPingDisabled,
        lazyDial:               config.LazyDial,
        clientSideCacheEnabled: config.ClientSideCacheEnabled,
        clientSideCacheBytes:   clientSideCacheBytes.Value,
    }, nil
}
