package mysql

import (
    "context"
    "crypto/tls"
    "crypto/x509"
    "database/sql"
    "errors"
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
    "github.com/uptrace/bun/schema"
)

/* NewProvider resolves the configuration once and keeps it: a limit outside its rule panics naming the field, before any database is opened. */
func NewProvider(config ProviderConfig) *Provider {
    /* an explicit TLS session and the plaintext opt-out cannot both be meant */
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
        dialect:                    config.Dialect,
        insecure:                   config.Insecure,
        tlsConfig:                  config.TlsConfig,
        tlsConfigSkipsVerification: sessionSkipsVerification(config.TlsConfig),
        probeConnectors:            &bunorm.ProbeConnectors{},
    }
}

type Provider struct {
    pool                       resolvedPool
    timeout                    resolvedTimeout
    retry                      resolvedRetry
    postBuildHook              PostBuildHook
    dialect                    func(dialect schema.Dialect) schema.Dialect
    insecure                   bool
    tlsConfig                  *tls.Config
    tlsConfigSkipsVerification bool
    probeConnectors            *bunorm.ProbeConnectors
}

func (instance *Provider) wrappedDialect(dialect schema.Dialect) (schema.Dialect, error) {
    if nil == instance.dialect {
        return dialect, nil
    }

    wrapped := instance.dialect(dialect)
    if true == exception.IsNil(wrapped) {
        return nil, exception.NewError("the provider's dialect wrapper answered no dialect", map[string]any{"field": "ProviderConfig.Dialect"}, nil)
    }

    return wrapped, nil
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

    /* before the emergency logger fallback: a nil logger leaves bun's channel where it is */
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

    /* judged here so the refusal names this door, not Open */
    if _, loggerErr := logging.ResolveOptionalLogger(logger, "mysql provider", "mysql.Provider.OpenForMigration.logger"); nil != loggerErr {
        return nil, loggerErr
    }

    return instance.migrationProvider().Open(runtimeInstance, parameters, logger)
}

/* ProbeConnection dials one connection outside the pool over its connector; a refusal at the connection cap is bunorm.ErrProbeInconclusive. */
func (instance *Provider) ProbeConnection(ctx context.Context, database *bun.DB) error {
    probeErr := instance.probeConnectors.Probe(ctx, database)
    if true == isConnectionCapRefusal(probeErr) {
        return bunorm.MarkProbeInconclusive(probeErr)
    }

    return probeErr
}

/* the hook's re-wrap of the runtime panics on a nil scope */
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

        /* the ping budget's own DeadlineExceeded may be the database's */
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
            /* the logged mark keeps the exit handler from writing the outage again */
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

        /* the retry warnings carry the terminal records' shape */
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

            /* an unmarked cancellation would be filed at error upstream */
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

/* the driver's skip-verify and plaintext fallback would downgrade silently */
func (instance *Provider) connectionTlsConfig(host string) *tls.Config {
    /* a copy per open, so a hook or the driver changing it touches no other pool */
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

    /* a shutdown-cancelled lazy open pays no dial */
    if nil != ctx.Err() {
        return nil, exception.NewError(
            "database open cancelled before the attempt",
            nil,
            cancellationOf(ctx),
        )
    }

    /* ":port" dials the local system with the configured credentials */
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

    /* a nil result is plaintext, which only Insecure produces */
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

        /* the hook runs last, so the session it leaves is judged again */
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

    timeLocation, locationErr := timeLocationOf(driverConfig.Loc)
    if nil != locationErr {
        return nil, exception.NewError("mysql database open refused: the post-build hook set a Loc bun cannot load by its name; set one of time.LoadLocation, time.Local or time.UTC", parameters.SafeContext(), locationErr)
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

    /* bun's mysql dialect reads the server version with no context */
    pingErr := sqlDatabase.PingContext(pingContext)
    if nil != pingErr {
        _ = sqlDatabase.Close()

        return nil, exception.NewError(
            "database connection failed",
            instance.toConnectionContext(parameters, driverConfig.Addr),
            pingErr,
        )
    }

    if sessionErr := refuseSessionThatLosesData(pingContext, sqlDatabase); nil != sessionErr {
        _ = sqlDatabase.Close()

        message := "database connection failed"
        if true == exception.ChainIs(sessionErr, errSessionLosesData) {
            message = "mysql database session refused"
        }

        return nil, exception.NewError(
            message,
            instance.toConnectionContext(parameters, driverConfig.Addr),
            sessionErr,
        )
    }

    /* bun writes in the zone the driver reads a DATETIME back in, UTC unless the hook set another */
    dialect, dialectErr := instance.wrappedDialect(mysqldialect.New(mysqldialect.WithTimeLocation(timeLocation)))
    if nil != dialectErr {
        _ = sqlDatabase.Close()

        return nil, dialectErr
    }

    database := bun.NewDB(sqlDatabase, dialect)

    sqlDatabase.SetMaxIdleConns(instance.pool.idleConnectionCount())

    instance.probeConnectors.Remember(sqlDatabase, connector)

    return database, nil
}

/* timeLocationOf answers the name bun loads the driver's location by; a fixed zone named as a real one would load that one's rules, so the two are compared month by month */
func timeLocationOf(location *time.Location) (string, error) {
    if nil == location {
        return "UTC", nil
    }

    /* the process's own zone may come from a file no name reaches */
    if time.Local == location {
        return "Local", nil
    }

    loaded, loadErr := time.LoadLocation(location.String())
    if nil != loadErr {
        return "", loadErr
    }

    for month := time.Date(2000, time.January, 1, 0, 0, 0, 0, time.UTC); 2040 > month.Year(); month = month.AddDate(0, 1, 0) {
        _, offset := month.In(location).Zone()
        _, loadedOffset := month.In(loaded).Zone()
        if offset != loadedOffset {
            return "", exception.NewError("the location "+location.String()+" keeps another time than the zone of that name", nil, nil)
        }
    }

    return location.String(), nil
}

var errSessionLosesData = errors.New("the session loses data")

/* bun escapes with a backslash whatever the session says, and without autocommit the close of a connection undoes every write made outside a transaction */
func refuseSessionThatLosesData(ctx context.Context, database *sql.DB) error {
    var sqlMode string
    var autocommit int
    if scanErr := database.QueryRowContext(ctx, "SELECT @@SESSION.sql_mode, @@SESSION.autocommit").Scan(&sqlMode, &autocommit); nil != scanErr {
        return scanErr
    }

    for _, mode := range strings.Split(strings.ToUpper(sqlMode), ",") {
        if "NO_BACKSLASH_ESCAPES" == mode {
            return exception.NewError("the session's sql_mode holds NO_BACKSLASH_ESCAPES, under which every backslash is stored twice; set sql_mode without it in the post-build hook's Params", map[string]any{"sqlMode": sqlMode}, errSessionLosesData)
        }
    }

    if 0 == autocommit {
        return exception.NewError("the session has autocommit off, under which a write outside a transaction is lost; set autocommit to 1 in the post-build hook's Params", nil, errSessionLosesData)
    }

    return nil
}

func (instance *Provider) toConnectionContext(
    parameters bunorm.ConnectionParameters,
    dialedAddress string,
) exceptioncontract.Context {
    return map[string]any{
        "connection":    parameters.SafeContext(),
        "poolConfig":    instance.pool.context(),
        "timeoutConfig": instance.timeout.context(),
        /* the post-build hook may rewrite the address */
        "dialedAddress": dialedAddress,
    }
}

func (instance *Provider) computeBackoffDelay(attempt int) time.Duration {
    return instance.retry.backoff.Delay(attempt)
}

/* matched as a word, so "eof" inside geofences is not transient */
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

/* the server files its resource refusals under the generic 42000 and HY000 */
func isTransientServerErrorNumber(number uint16) bool {
    switch number {
    case 1040, 1053, 1159, 1203, 1226, 9001, 9002:
        return true
    }

    return false
}

/* the class a read/write splitter absorbs */
func unreachable(openErr error) *exception.Error {
    failure := exception.FromError(openErr)

    return exception.NewError(failure.Message(), failure.Context(), bunorm.MarkDatabaseUnreachable(failure.CauseErr()))
}

const transientErrorLinkLimit = 64

/* the server quotes operands, such as a database named "timeout" */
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

    /* the driver maps ErrInvalidConn to ErrBadConn only while it reads the greeting */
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
        /* the same aborted-connection error under its two platform spellings */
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

    /* the chain may reach itself; each pointer link is read once */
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

/* a certificate verdict is judged before the markers its text may quote */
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

/* a host carrying a colon is an IPv6 literal, bracketed unless it already is */
func dialAddressOf(host string, port string) string {
    if true == strings.Contains(host, ":") && false == strings.HasPrefix(host, "[") {
        return "[" + host + "]:" + port
    }

    return host + ":" + port
}

/* ParseDSN is the driver's one public door to its TLSConfig name resolution */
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

/* a VerifyPeerCertificate or VerifyConnection of its own is a custom verification */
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

/* errors.Is matches both the WithCancelCause cause and the cancellation class */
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
