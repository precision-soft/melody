package mysql

import (
    "context"
    "crypto/tls"
    "crypto/x509"
    "database/sql"
    "fmt"
    "net"
    "net/url"
    "strings"
    "time"

    driver "github.com/go-sql-driver/mysql"
    "github.com/precision-soft/melody/integrations/bunorm/v4"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/container/runtime"
    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
    "github.com/precision-soft/melody/v4/logging"
    loggingcontract "github.com/precision-soft/melody/v4/logging/contract"
    "github.com/uptrace/bun"
    "github.com/uptrace/bun/dialect/mysqldialect"
)

/* NewProvider resolves the configuration once and keeps it: a limit outside its rule panics naming the field, before any database is opened. */
func NewProvider(config ProviderConfig) *Provider {
    /* an explicit TLS session and a plaintext opt-out cannot both be meant, so neither is read over the other */
    if true == config.Insecure && nil != config.TlsConfig {
        exception.Panic(exception.NewError(
            "bunorm provider: Insecure and TlsConfig are both set; drop Insecure to dial the TLS session, or TlsConfig to dial plaintext",
            map[string]any{"fields": []string{"ProviderConfig.Insecure", "ProviderConfig.TlsConfig"}},
            nil,
        ))
    }

    resolved, resolveErr := resolveProviderConfig(config)
    if nil != resolveErr {
        exception.Panic(exception.FromError(resolveErr))
    }

    return &Provider{
        pool:                       resolved.pool,
        timeout:                    resolved.timeout,
        retry:                      resolved.retry,
        postBuildHook:              config.PostBuildHook,
        insecure:                   config.Insecure,
        tlsConfig:                  config.TlsConfig,
        tlsConfigSkipsVerification: sessionSkipsVerification(config.TlsConfig),
    }
}

type Provider struct {
    pool                       resolvedPool
    timeout                    resolvedTimeout
    retry                      resolvedRetry
    postBuildHook              PostBuildHook
    insecure                   bool
    tlsConfig                  *tls.Config
    tlsConfigSkipsVerification bool
}

/* Open opens under the runtime's context, a nil runtime or one carrying no context refused; a nil logger reads as the emergency logger and a typed nil is refused naming the argument. */
func (instance *Provider) Open(runtimeInstance containercontract.Runtime, parameters bunorm.ConnectionParameters, logger loggingcontract.Logger) (*bun.DB, error) {
    if runtimeErr := containercontract.RefuseNilRuntime(runtimeInstance, "mysql.Provider.Open"); nil != runtimeErr {
        return nil, runtimeErr
    }

    if scopeErr := instance.refuseARuntimeWithoutAScope(runtimeInstance, "mysql.Provider.Open"); nil != scopeErr {
        return nil, scopeErr
    }

    resolvedLogger, loggerErr := logging.ResolveOptionalLogger(logger, "mysql provider", "mysql.Provider.Open.logger")
    if nil != loggerErr {
        return nil, loggerErr
    }

    ctx := runtimeInstance.Context()

    /* routed before the emergency logger fallback: a nil logger leaves bun's channel where it is, and a cancelled context routes nothing since the open refuses it */
    if nil == ctx.Err() {
        bunorm.RouteDiagnostics(logger)
    }

    return instance.openWithRetry(runtimeInstance, parameters, resolvedLogger)
}

/* OpenForMigration opens the same database with ReadTimeout and WriteTimeout lifted, so a long DDL statement is not cut mid-statement; the connect timeout stays armed and no connection is recycled mid-run. */
func (instance *Provider) OpenForMigration(runtimeInstance containercontract.Runtime, parameters bunorm.ConnectionParameters, logger loggingcontract.Logger) (*bun.DB, error) {
    if refuseErr := containercontract.RefuseNilRuntime(runtimeInstance, "mysql.Provider.OpenForMigration"); nil != refuseErr {
        return nil, refuseErr
    }

    if scopeErr := instance.refuseARuntimeWithoutAScope(runtimeInstance, "mysql.Provider.OpenForMigration"); nil != scopeErr {
        return nil, scopeErr
    }

    /* judged here, so a typed nil is refused under this door's name rather than the Open it delegates to */
    if _, loggerErr := logging.ResolveOptionalLogger(logger, "mysql provider", "mysql.Provider.OpenForMigration.logger"); nil != loggerErr {
        return nil, loggerErr
    }

    return instance.migrationProvider().Open(runtimeInstance, parameters, logger)
}

/* refuseARuntimeWithoutAScope refuses, when a post-build hook is configured, a runtime whose scope is nil: the hook is handed the runtime re-wrapped over its own context, and the re-wrap panics on a nil scope */
func (instance *Provider) refuseARuntimeWithoutAScope(runtimeInstance containercontract.Runtime, door string) error {
    if nil == instance.postBuildHook || false == exception.IsNil(runtimeInstance.Scope()) {
        return nil
    }

    return exception.NewError(
        "the runtime carries no scope to hand the post-build hook",
        exceptioncontract.Context{"argument": "runtimeInstance", "door": door, "field": "ProviderConfig.PostBuildHook"},
        nil,
    )
}

/* migrationProvider derives the provider OpenForMigration dials with: the same hook, retry policy and transport settings, over the migration pool and the lifted deadlines. */
func (instance *Provider) migrationProvider() *Provider {
    derived := *instance
    derived.pool = migrationPool()
    derived.timeout = instance.timeout.lifted()

    return &derived
}

func (instance *Provider) openWithRetry(runtimeInstance containercontract.Runtime, parameters bunorm.ConnectionParameters, logger loggingcontract.Logger) (*bun.DB, error) {
    ctx := runtimeInstance.Context()
    attempt := 0
    maxAttempts := instance.retry.maxAttempts

    for {
        attempt = attempt + 1

        database, openErr := instance.open(runtimeInstance, parameters, logger)
        if nil == openErr {
            if 1 < attempt {
                logger.Info(
                    "database connection successful after retry",
                    map[string]any{
                        "attempt": attempt,
                    },
                )
            }

            return database, nil
        }

        /* the ping budget's own DeadlineExceeded may be the database, so a cancellation is read off the context alone */
        if nil != ctx.Err() {
            cancelledErr := exception.FromError(openErr)
            logger.Warning(
                "database open cancelled by the caller's context",
                exception.LogContext(
                    cancelledErr,
                    exception.LogContextOptions{Extra: map[string]any{"attempt": attempt}},
                ),
            )

            return nil, exception.MarkLogged(cancelledErr)
        }

        if false == instance.isTransientError(openErr) {
            /* the error carries the logged mark, so the exit handler does not write the outage again */
            terminalErr := exception.FromError(openErr)
            logger.Error(
                "database connection failed with non-transient error",
                exception.LogContext(
                    terminalErr,
                    exception.LogContextOptions{Extra: map[string]any{"attempt": attempt}},
                ),
            )

            return nil, exception.MarkLogged(terminalErr)
        }

        if attempt >= maxAttempts {
            terminalErr := unreachable(openErr)
            logger.Error(
                "database connection failed after max retry attempts",
                exception.LogContext(
                    terminalErr,
                    exception.LogContextOptions{Extra: map[string]any{"attempt": attempt, "maxAttempts": maxAttempts}},
                ),
            )

            return nil, exception.MarkLogged(terminalErr)
        }

        delay := instance.computeBackoffDelay(attempt)

        /* the retry warnings carry the terminal records' shape: LogContext lifts the failure's own context, the address dialled, the pool sizing and the deadlines, and its cause chain */
        retryErr := exception.FromError(openErr)

        logger.Warning(
            "database connection failed and retrying",
            exception.LogContext(
                retryErr,
                exception.LogContextOptions{
                    Extra: map[string]any{
                        "attempt":     attempt,
                        "maxAttempts": maxAttempts,
                        "retryIn":     delay.String(),
                    },
                },
            ),
        )

        /* a shutdown signal mid-retry must not sleep through the remaining budget */
        delayTimer := time.NewTimer(delay)
        select {
        case <-ctx.Done():
            delayTimer.Stop()

            /* marked here, since an unmarked cancellation travelling up is filed at error by whichever writer meets it */
            cancelledErr := exception.NewError(
                "database connection retry cancelled by the caller's context",
                lastOpenFailureContext(openErr, attempt),
                cancellationOf(ctx),
            )

            logger.Warning(
                "database connection retry cancelled by the caller's context",
                exception.LogContext(cancelledErr, exception.LogContextOptions{}),
            )

            return nil, exception.MarkLogged(cancelledErr)
        case <-delayTimer.C:
        }
    }
}

/* the default verifies the certificate against the system roots: the driver's skip-verify and plaintext fallback would downgrade silently */
func (instance *Provider) connectionTlsConfig(host string) *tls.Config {
    /* a copy per open, so a post-build hook changing it, or the driver filling its server name, touches no other pool */
    if nil != instance.tlsConfig {
        return instance.tlsConfig.Clone()
    }

    if true == instance.insecure {
        return nil
    }

    return &tls.Config{
        ServerName: tlsServerNameOf(host),
        MinVersion: tls.VersionTLS12,
    }
}

func (instance *Provider) open(runtimeInstance containercontract.Runtime, parameters bunorm.ConnectionParameters, logger loggingcontract.Logger) (*bun.DB, error) {
    ctx := runtimeInstance.Context()

    /* an already-cancelled context is refused before the attempt: so a shutdown-cancelled lazy open pays no dial against a database nothing waits for. */
    if nil != ctx.Err() {
        return nil, exception.NewError(
            "database open cancelled before the attempt",
            nil,
            cancellationOf(ctx),
        )
    }

    /* the address ":port" dials the local system, so an unset host would connect to whatever listens there with the configured credentials */
    if "" == parameters.Host {
        return nil, exception.NewError("mysql database open refused: the host is empty", parameters.SafeContext(), nil)
    }

    if hostErr := bunorm.ValidateHost(parameters.Host); nil != hostErr {
        return nil, exception.NewError("mysql database open refused: the host carries a colon and is not an IPv6 literal", parameters.SafeContext(), hostErr)
    }

    if portErr := bunorm.ValidatePort(parameters.Port); nil != portErr {
        return nil, exception.NewError("mysql database open refused: the port is not a decimal port from 1 to 65535", parameters.SafeContext(), portErr)
    }

    address := dialAddressOf(parameters.Host, portOrDefault(parameters.Port))

    driverConfig := driver.NewConfig()
    driverConfig.User = parameters.User
    driverConfig.Passwd = parameters.Password
    driverConfig.Net = "tcp"
    driverConfig.Addr = address
    driverConfig.DBName = parameters.Database
    driverConfig.ParseTime = true
    driverConfig.Timeout = instance.timeout.connectTimeout
    driverConfig.ReadTimeout = driverDuration(instance.timeout.readTimeout)
    driverConfig.WriteTimeout = driverDuration(instance.timeout.writeTimeout)

    /* a nil result leaves the connection plaintext, which only Insecure produces; the default and TlsConfig both set a config, so the driver never falls back to an unencrypted session by omission */
    driverConfig.TLS = instance.connectionTlsConfig(parameters.Host)

    if nil != instance.postBuildHook {
        hookContext, hookCancel := context.WithTimeout(ctx, instance.timeout.connectTimeout)
        defer hookCancel()

        hookErr := instance.postBuildHook(runtime.WithContext(runtimeInstance, hookContext), driverConfig)
        if nil != hookErr {
            return nil, exception.NewError(
                "mysql database connector configuration failed",
                parameters.SafeContext(),
                hookErr,
            )
        }

        /* the hook is handed the configuration last, so the session it leaves is judged again, as the driver resolves it: plaintext is Insecure's alone */
        session, plaintextFallback, resolved := resolvedTlsSession(driverConfig)
        if false == instance.insecure && true == resolved && (nil == session || true == plaintextFallback) {
            return nil, exception.NewError(
                "mysql database open refused: the post-build hook left the connection without a TLS session or with a plaintext fallback; set ProviderConfig.Insecure for a plaintext connection",
                parameters.SafeContext(),
                ErrPostBuildHookDroppedTls,
            )
        }

        if false == instance.insecure && false == instance.tlsConfigSkipsVerification && true == sessionSkipsVerification(session) {
            return nil, exception.NewError(
                "mysql database open refused: the post-build hook left a TLS session that checks no certificate; verify in VerifyPeerCertificate or VerifyConnection, or set ProviderConfig.Insecure",
                parameters.SafeContext(),
                ErrPostBuildHookDroppedTls,
            )
        }
    }

    connector, connectorErr := driver.NewConnector(driverConfig)
    if nil != connectorErr {
        return nil, exception.NewError(
            "database connector creation failed",
            parameters.SafeContext(),
            connectorErr,
        )
    }

    sqlDatabase := sql.OpenDB(connector)

    sqlDatabase.SetMaxOpenConns(instance.pool.openConnectionCount())
    sqlDatabase.SetMaxIdleConns(instance.pool.bootstrapIdleConnectionCount())
    sqlDatabase.SetConnMaxLifetime(driverDuration(instance.pool.connectionMaxLifetime))
    sqlDatabase.SetConnMaxIdleTime(driverDuration(instance.pool.connectionMaxIdleTime))

    pingContext, pingCancel := context.WithTimeout(ctx, instance.timeout.connectTimeout)
    defer pingCancel()

    /* pinged before bun gets the pool: bun's mysql dialect reads the server version with no context, so a peer that never greets would hold the dial past the connect timeout */
    pingErr := sqlDatabase.PingContext(pingContext)
    if nil != pingErr {
        _ = sqlDatabase.Close()

        return nil, exception.NewError(
            "database connection failed",
            instance.toConnectionContext(parameters, driverConfig.Addr),
            pingErr,
        )
    }

    database := bun.NewDB(sqlDatabase, mysqldialect.New())

    sqlDatabase.SetMaxIdleConns(instance.pool.idleConnectionCount())

    return database, nil
}

/* toConnectionContext is the diagnostic context of a failed connection, the pgsql sibling's shape: the operator reading the record sees the pool sizing and the deadlines that governed the attempt, not only the address that refused. */
func (instance *Provider) toConnectionContext(
    parameters bunorm.ConnectionParameters,
    dialedAddress string,
) exceptioncontract.Context {
    return map[string]any{
        "connection":    parameters.SafeContext(),
        "poolConfig":    instance.pool.context(),
        "timeoutConfig": instance.timeout.context(),
        /* the post-build hook may rewrite the address, so the endpoint dialled is named apart from the configured one */
        "dialedAddress": dialedAddress,
    }
}

func (instance *Provider) computeBackoffDelay(attempt int) time.Duration {
    return instance.retry.backoff.Delay(attempt)
}

/* containsTransientMarker matches a marker as a word, bounded by any character that is not a letter, a digit or an underscore, so "eof" inside an identifier such as geofences does not read a permanent failure as transient. */
func containsTransientMarker(message string, marker string) bool {
    searchStart := 0

    for {
        offset := strings.Index(message[searchStart:], marker)
        if 0 > offset {
            return false
        }

        matchStart := searchStart + offset
        matchEnd := matchStart + len(marker)

        if false == isWordCharacterAt(message, matchStart-1) && false == isWordCharacterAt(message, matchEnd) {
            return true
        }

        searchStart = matchStart + 1
    }
}

func isWordCharacterAt(value string, index int) bool {
    if 0 > index || len(value) <= index {
        return false
    }

    character := value[index]

    return ('a' <= character && 'z' >= character) ||
        ('A' <= character && 'Z' >= character) ||
        ('0' <= character && '9' >= character) ||
        '_' == character
}

/* the number is read rather than the SQLSTATE, since the server files its resource refusals under the generic 42000 and HY000 */
func isTransientServerErrorNumber(number uint16) bool {
    switch number {
    case 1040, 1053, 1159, 1203, 1226, 9001, 9002:
        return true
    }

    return false
}

/* filed under bunorm.ErrDatabaseUnreachable, the class a read/write splitter absorbs, the driver failure kept as its cause */
func unreachable(openErr error) *exception.Error {
    failure := exception.FromError(openErr)

    return exception.NewError(failure.Message(), failure.Context(), bunorm.DatabaseUnreachable(failure.CauseErr()))
}

const transientErrorLinkLimit = 64

/* classified on the server's identity before any message is read, since the server quotes operands such as a database named "timeout" */
func (instance *Provider) isTransientError(inputErr error) bool {
    if nil == inputErr {
        return false
    }

    var serverErr *driver.MySQLError
    if true == exception.ChainAs(inputErr, &serverErr) {
        return isTransientServerErrorNumber(serverErr.Number)
    }

    if true == isTlsRefusal(inputErr) {
        return false
    }

    /* the driver answers a connection dropped during the authentication exchange with ErrInvalidConn, which it maps to ErrBadConn only while it reads the greeting */
    if true == exception.ChainIs(inputErr, driver.ErrInvalidConn) {
        return true
    }

    var dnsErr *net.DNSError
    if true == exception.ChainAs(inputErr, &dnsErr) {
        return true
    }

    var netErr net.Error
    if true == exception.ChainAs(inputErr, &netErr) {
        if true == netErr.Timeout() {
            return true
        }
    }

    transientMarkers := []string{
        "connection refused",
        "i/o timeout",
        "timeout",
        "temporary failure",
        "no such host",
        "server closed the connection",
        "connection closed",
        "use of closed network connection",
        /* the same aborted-connection error under the two spellings its platforms give it */
        "software caused connection abort",
        "established connection was aborted",
        "bad connection",
        "too many connections",
        "network is unreachable",
        "host is down",
        "broken pipe",
        "connection reset",
        "eof",
        "server shutdown in progress",
    }

    /* an open failure can come from the application, a hook or a verifier, and its chain may reach itself; each pointer link is read once */
    for _, link := range exception.BuildCauseChain(inputErr, transientErrorLinkLimit) {
        message := strings.ToLower(link)

        for _, marker := range transientMarkers {
            if true == containsTransientMarker(message, marker) {
                return true
            }
        }
    }

    return false
}

/* isTlsRefusal answers a certificate verdict, which no retry changes, ahead of the markers its text may quote, such as a host named timeout */
func isTlsRefusal(inputErr error) bool {
    var verificationErr *tls.CertificateVerificationError
    var hostnameErr x509.HostnameError
    var authorityErr x509.UnknownAuthorityError
    var invalidErr x509.CertificateInvalidError

    return true == exception.ChainAs(inputErr, &verificationErr) ||
        true == exception.ChainAs(inputErr, &hostnameErr) ||
        true == exception.ChainAs(inputErr, &authorityErr) ||
        true == exception.ChainAs(inputErr, &invalidErr)
}

var _ bunorm.Provider = (*Provider)(nil)

const defaultPort = "3306"

func portOrDefault(port string) string {
    if "" == port {
        return defaultPort
    }

    return port
}

/* dialAddressOf joins the host and the port the way a dialer reads them: a host carrying a colon is an IPv6 literal and is bracketed unless it already is, and a host name or an IPv4 literal is joined as it is. */
func dialAddressOf(host string, port string) string {
    if true == strings.Contains(host, ":") && false == strings.HasPrefix(host, "[") {
        return "[" + host + "]:" + port
    }

    return host + ":" + port
}

/* resolved through ParseDSN, the driver's one public door to NewConnector's resolution of a TLSConfig name */
func resolvedTlsSession(driverConfig *driver.Config) (*tls.Config, bool, bool) {
    if nil != driverConfig.TLS || "" == driverConfig.TLSConfig {
        return driverConfig.TLS, driverConfig.AllowFallbackToPlaintext, true
    }

    probe, parseErr := driver.ParseDSN("/?tls=" + url.QueryEscape(driverConfig.TLSConfig))
    if nil != parseErr {
        return nil, driverConfig.AllowFallbackToPlaintext, false
    }

    return probe.TLS, true == driverConfig.AllowFallbackToPlaintext || true == probe.AllowFallbackToPlaintext, true
}

/* sessionSkipsVerification answers whether a TLS session checks no certificate: InsecureSkipVerify with neither a VerifyPeerCertificate nor a VerifyConnection of its own, the shape of a custom verification */
func sessionSkipsVerification(session *tls.Config) bool {
    return nil != session && true == session.InsecureSkipVerify && nil == session.VerifyPeerCertificate && nil == session.VerifyConnection
}

/* no certificate carries an IPv6 literal's brackets or zone, so a name keeping them can never verify */
func tlsServerNameOf(host string) string {
    name := strings.TrimSuffix(strings.TrimPrefix(host, "["), "]")
    if zone := strings.IndexByte(name, '%'); -1 != zone {
        name = name[:zone]
    }

    return name
}

/* lastOpenFailureContext lifts the failed open's context under its own names, its message and cause chain prefixed with lastOpen, so a record of the cancellation that followed carries the cancellation as its cause */
func lastOpenFailureContext(openErr error, attempt int) map[string]any {
    lifted := exception.LogContext(exception.FromError(openErr), exception.LogContextOptions{})

    failureContext := make(map[string]any, len(lifted)+1)
    for key, value := range lifted {
        if renamed, isRenamed := lastOpenFailureKeys[key]; true == isRenamed {
            failureContext[renamed] = value

            continue
        }

        failureContext[key] = value
    }

    failureContext["attempt"] = attempt

    return failureContext
}

var lastOpenFailureKeys = map[string]string{
    "error":             "lastOpenError",
    "cause":             "lastOpenCause",
    "causeChain":        "lastOpenCauseChain",
    "causeContextChain": "lastOpenCauseContextChain",
}

/* cancellationOf answers the context's cause with its error under it, so errors.Is matches both the cause set through WithCancelCause and the cancellation class the classification upstream reads */
func cancellationOf(ctx context.Context) error {
    ctxErr := ctx.Err()
    cause := context.Cause(ctx)
    if nil == cause || ctxErr == cause {
        return ctxErr
    }

    return fmt.Errorf("%w (%w)", cause, ctxErr)
}

/* ValidateConnectionParameters names, before any open, the parameters this provider will never open with: a port that is not a decimal port from 1 to 65535; NewManagerRegistry asks it for every definition, so the refusal surfaces at construction. */
func (instance *Provider) ValidateConnectionParameters(parameters bunorm.ConnectionParameters) error {
    return bunorm.ValidatePort(parameters.Port)
}

var _ bunorm.ConnectionParametersValidator = (*Provider)(nil)
var _ bunorm.ConnectionFailureClassifier = (*Provider)(nil)
