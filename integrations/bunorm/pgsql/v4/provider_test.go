package pgsql

import (
    "context"
    "crypto/tls"
    "crypto/x509"
    "database/sql"
    "errors"
    "fmt"
    "io"
    "math"
    "net"
    "os"
    "strings"
    "sync/atomic"
    "testing"
    "time"

    "github.com/precision-soft/melody/integrations/bunorm/v4"
    "github.com/precision-soft/melody/v4/bound"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/exception"
    "github.com/precision-soft/melody/v4/logging"
    loggingcontract "github.com/precision-soft/melody/v4/logging/contract"
    "github.com/uptrace/bun"
    "github.com/uptrace/bun/dialect/pgdialect"
    "github.com/uptrace/bun/driver/pgdriver"
    "github.com/uptrace/bun/schema"
)

func newTestParameters(host string, port string, database string, user string, password string) bunorm.ConnectionParameters {
    return bunorm.ConnectionParameters{
        Host:     host,
        Port:     port,
        Database: database,
        User:     user,
        Password: password,
    }
}

var bunDiagnosticsPinRan bool

func TestOpen_ASingleAttemptOpenRoutesBunDiagnosticsIntoTheJournal(t *testing.T) {
    if true == bunDiagnosticsPinRan {
        t.Skip("the process-wide routing once was consumed by an earlier run in this binary; the pin proves on the first run")
    }
    bunDiagnosticsPinRan = true

    logger := &capturingProviderLogger{}

    provider := NewProvider(ProviderConfig{
        Timeout: TimeoutConfig{ConnectTimeout: bound.Of(200 * time.Millisecond), ReadTimeout: bound.Of(time.Second), WriteTimeout: bound.Of(time.Second)},
        Retry:   singleAttemptRetry,
    })

    _, openErr := provider.Open(
        testRuntimeUnder(context.Background()),
        newTestParameters("203.0.113.1", "5432", "melody", "melody", "melody"),
        logger,
    )
    if nil == openErr {
        t.Fatal("expected the open against an unreachable host to fail")
    }

    _ = schema.SafeQuery("SELECT 1", []any{42})

    routed := false
    for _, record := range logger.entries {
        if "bun diagnostic" == record.message && strings.Contains(fmt.Sprintf("%v", record.context["line"]), "placeholders") {
            routed = true
        }
    }

    if false == routed {
        t.Fatal("the single-attempt open did not route bun's diagnostics into the journal")
    }
}

func TestOpen_AnEmptyPortDialsTheDefaultAndAnUnlimitedReadDeadlineReachesTheConnectorAsNone(t *testing.T) {
    var seen *pgdriver.Config

    provider := NewProvider(ProviderConfig{
        Timeout: TimeoutConfig{ReadTimeout: bound.UnlimitedDuration()},
        PostBuildHook: func(runtimeInstance containercontract.Runtime, connector *pgdriver.Connector) error {
            seen = connector.Config()

            return errors.New("stop before the connection")
        },
        Retry: singleAttemptRetry,
    })

    _, openErr := provider.Open(testRuntimeUnder(context.Background()), newTestParameters("203.0.113.1", "", "melody", "melody", "melody"), &capturingProviderLogger{})
    if nil == openErr || nil == seen {
        t.Fatalf("expected the hook to see the connector and end the open, got %v", openErr)
    }

    if "203.0.113.1:5432" != seen.Addr || 0 != seen.ReadTimeout || 30*time.Second != seen.WriteTimeout {
        t.Fatalf("expected the default port, no read deadline and the default write one, got %q %v/%v", seen.Addr, seen.ReadTimeout, seen.WriteTimeout)
    }
}

func TestOpen_TheConnectorReceivesEveryDeadlineTheTimeoutConfigNames(t *testing.T) {
    var seen *pgdriver.Config

    provider := NewProvider(ProviderConfig{
        Timeout: TimeoutConfig{ConnectTimeout: bound.Of(7 * time.Second), ReadTimeout: bound.Of(11 * time.Second), WriteTimeout: bound.Of(13 * time.Second)},
        PostBuildHook: func(runtimeInstance containercontract.Runtime, connector *pgdriver.Connector) error {
            seen = connector.Config()

            return errors.New("stop before the connection")
        },
        Retry: singleAttemptRetry,
    })

    _, openErr := provider.Open(
        testRuntimeUnder(context.Background()),
        newTestParameters("203.0.113.1", "5432", "melody", "melody", "melody"),
        &capturingProviderLogger{},
    )
    if nil == openErr {
        t.Fatal("expected the hook's refusal to end the open")
    }

    if nil == seen {
        t.Fatal("expected the post-build hook to see the connector")
    }

    if 7*time.Second != seen.DialTimeout || 11*time.Second != seen.ReadTimeout || 13*time.Second != seen.WriteTimeout {
        t.Fatalf("expected the dial, read and write deadlines 7s/11s/13s on the connector, got %v/%v/%v", seen.DialTimeout, seen.ReadTimeout, seen.WriteTimeout)
    }
}

func TestNewProvider_TheZeroConfigurationResolvesToTheDefaults(t *testing.T) {
    provider := NewProvider(ProviderConfig{})

    if 50 != provider.pool.openConnectionCount() || 5*time.Second != provider.timeout.connectTimeout || 3 != provider.retry.maxAttempts {
        t.Fatalf("expected the default pool, deadlines and retry, got %+v / %+v / %+v", provider.pool, provider.timeout, provider.retry)
    }

    if nil != provider.postBuildHook || false != provider.insecure || nil != provider.tlsConfig {
        t.Fatalf("expected no hook and the verifying default")
    }
}

func TestNewProvider_KeepsTheConfiguredValues(t *testing.T) {
    hook := func(runtimeInstance containercontract.Runtime, connector *pgdriver.Connector) error {
        return nil
    }

    provider := NewProvider(ProviderConfig{
        Insecure:      true,
        Pool:          PoolConfig{MaxOpenConnections: bound.Of(10), MaxIdleConnections: bound.Of(2)},
        Timeout:       TimeoutConfig{ConnectTimeout: bound.Of(time.Second), ReadTimeout: bound.Of(2 * time.Second)},
        Retry:         RetryConfig{MaxAttempts: bound.Of(4), Backoff: bound.Backoff{Factor: 3.0}},
        PostBuildHook: hook,
    })

    if 10 != provider.pool.openConnectionCount() || 2 != provider.pool.idleConnectionCount() {
        t.Fatalf("expected the configured pool, got %+v", provider.pool)
    }

    if time.Second != provider.timeout.connectTimeout || 2*time.Second != driverDuration(provider.timeout.readTimeout) {
        t.Fatalf("expected the configured deadlines, got %+v", provider.timeout)
    }

    if 4 != provider.retry.maxAttempts || 3.0 != provider.retry.backoff.Factor {
        t.Fatalf("expected the configured retry, got %+v", provider.retry)
    }

    if nil == provider.postBuildHook || false == provider.insecure {
        t.Fatalf("expected the hook and the insecure opt-out kept")
    }
}

func TestNewProvider_PanicsNamingAFieldOutsideItsRule(t *testing.T) {
    expectPanicNamingField(t, "TimeoutConfig.ConnectTimeout", func() {
        NewProvider(ProviderConfig{Timeout: TimeoutConfig{ConnectTimeout: bound.UnlimitedDuration()}})
    })

    expectPanicNamingField(t, "RetryConfig.Backoff.Factor", func() {
        NewProvider(ProviderConfig{Retry: RetryConfig{Backoff: bound.Backoff{Factor: math.NaN()}}})
    })
}

func TestMigrationProvider_KeepsHookRetryAndTransportOverTheMigrationShape(t *testing.T) {
    hookCalled := false
    explicitTlsConfig := &tls.Config{ServerName: "pinned.example.com"}

    provider := NewProvider(ProviderConfig{
        TlsConfig: explicitTlsConfig,
        PostBuildHook: func(runtimeInstance containercontract.Runtime, connector *pgdriver.Connector) error {
            hookCalled = true
            return nil
        },
        Retry:   RetryConfig{MaxAttempts: bound.Of(5), Backoff: bound.Backoff{Initial: bound.Of(time.Second), Max: bound.Of(10 * time.Second)}},
        Timeout: TimeoutConfig{ConnectTimeout: bound.Of(7 * time.Second), ReadTimeout: bound.Of(30 * time.Second), WriteTimeout: bound.Of(30 * time.Second)},
    })

    derived := provider.migrationProvider()

    if explicitTlsConfig != derived.tlsConfig || provider.insecure != derived.insecure {
        t.Fatalf("expected the transport settings to travel whole")
    }

    if provider.retry != derived.retry {
        t.Fatalf("expected the retry policy to travel whole, got %+v", derived.retry)
    }

    if nil == derived.postBuildHook {
        t.Fatalf("expected the post build hook to travel whole")
    }
    _ = derived.postBuildHook(testRuntime(), pgdriver.NewConnector())
    if false == hookCalled {
        t.Fatalf("expected the derived provider to carry the same hook")
    }

    if 7*time.Second != derived.timeout.connectTimeout || 0 != driverDuration(derived.timeout.readTimeout) || 0 != driverDuration(derived.timeout.writeTimeout) {
        t.Fatalf("expected the connect timeout kept and the deadlines lifted, got %+v", derived.timeout)
    }

    if 2 != derived.pool.openConnectionCount() || 0 != driverDuration(derived.pool.connectionMaxLifetime) {
        t.Fatalf("expected the migration pool, got %+v", derived.pool)
    }

    if 30*time.Second != driverDuration(provider.timeout.readTimeout) || 2 == provider.pool.openConnectionCount() {
        t.Fatalf("expected the derivation to leave the provider it derives from untouched")
    }
}

type postBuildHookContextKey struct{}

func TestProvider_ThePostBuildHookRunsUnderTheOpenersRuntime(t *testing.T) {
    hookErr := errors.New("hook stops the open")
    openerRuntime := testRuntimeUnder(context.WithValue(context.Background(), postBuildHookContextKey{}, "opener"))

    var seenRuntime containercontract.Runtime
    provider := NewProvider(ProviderConfig{
        Insecure: true,
        PostBuildHook: func(runtimeInstance containercontract.Runtime, connector *pgdriver.Connector) error {
            seenRuntime = runtimeInstance

            return hookErr
        },
        Retry: singleAttemptRetry,
    })

    if _, openErr := provider.Open(openerRuntime, newTestParameters("db.internal", "5432", "melody", "melody_user", "melody_password"), nil); false == errors.Is(openErr, hookErr) {
        t.Fatalf("expected the hook's refusal to end the open, got %v", openErr)
    }

    if nil == seenRuntime {
        t.Fatal("expected the hook to run")
    }

    if openerRuntime.Scope() != seenRuntime.Scope() {
        t.Fatal("expected the hook handed the opener's scope")
    }

    if openerRuntime.Kind() != seenRuntime.Kind() {
        t.Fatalf("expected the hook handed the opener's kind %v, got %v", openerRuntime.Kind(), seenRuntime.Kind())
    }

    if "opener" != seenRuntime.Context().Value(postBuildHookContextKey{}) {
        t.Fatal("expected the hook's context derived from the opener's")
    }

    if nil == seenRuntime.Context().Err() {
        t.Fatal("expected the hook's runtime done once the open returned")
    }
}

func TestProvider_ARuntimeWithoutAScopeIsRefusedBeforeThePostBuildHookNamingTheArgument(t *testing.T) {
    hookRan := false
    provider := NewProvider(ProviderConfig{
        Insecure: true,
        PostBuildHook: func(runtimeInstance containercontract.Runtime, connector *pgdriver.Connector) error {
            hookRan = true

            return nil
        },
        Retry: singleAttemptRetry,
    })

    runtimeInstance := scopelessRuntime{Runtime: testRuntime()}
    parameters := newTestParameters("db.internal", "5432", "melody", "melody_user", "melody_password")

    for door, open := range map[string]func() (*bun.DB, error){
        "pgsql.Provider.Open":             func() (*bun.DB, error) { return provider.Open(runtimeInstance, parameters, nil) },
        "pgsql.Provider.OpenForMigration": func() (*bun.DB, error) { return provider.OpenForMigration(runtimeInstance, parameters, nil) },
    } {
        _, openErr := open()
        if nil == openErr {
            t.Fatalf("%s: expected a runtime without a scope to be refused", door)
        }

        context := exception.LogContext(openErr, exception.LogContextOptions{})
        if "runtimeInstance" != context["argument"] || door != context["door"] || "ProviderConfig.PostBuildHook" != context["field"] {
            t.Fatalf("%s: expected the refusal to name the argument, the door and the hook's field, got %v: %v", door, context, openErr)
        }
    }

    if true == hookRan {
        t.Fatal("expected the hook not to run under a runtime without a scope")
    }
}

func TestProvider_ThePostBuildHooksContextEndsAtTheConnectTimeout(t *testing.T) {
    hookErr := errors.New("hook stops the open")
    connectTimeout := 3 * time.Second

    var seenDeadline time.Time
    var hasDeadline bool
    provider := NewProvider(ProviderConfig{
        Insecure: true,
        Timeout:  TimeoutConfig{ConnectTimeout: bound.Of(connectTimeout)},
        PostBuildHook: func(runtimeInstance containercontract.Runtime, connector *pgdriver.Connector) error {
            seenDeadline, hasDeadline = runtimeInstance.Context().Deadline()

            return hookErr
        },
        Retry: singleAttemptRetry,
    })

    started := time.Now()
    if _, openErr := provider.Open(testRuntime(), newTestParameters("db.internal", "5432", "melody", "melody_user", "melody_password"), nil); false == errors.Is(openErr, hookErr) {
        t.Fatalf("expected the hook's refusal to end the open, got %v", openErr)
    }

    if false == hasDeadline {
        t.Fatal("expected the hook's runtime to carry the connect timeout's deadline")
    }

    if seenDeadline.Before(started) || seenDeadline.After(time.Now().Add(connectTimeout)) {
        t.Fatalf("expected the deadline within the connect timeout, got %v from %v", seenDeadline.Sub(started), started)
    }
}

func TestProviderOpenBuildsConnectorAndAbortsOnPostBuildHookError(t *testing.T) {
    hookErr := errors.New("hook rejected the connector")

    var seenConnector *pgdriver.Connector
    provider := NewProvider(ProviderConfig{
        Insecure: true,
        PostBuildHook: func(runtimeInstance containercontract.Runtime, connector *pgdriver.Connector) error {
            seenConnector = connector

            return hookErr
        },
        Retry: singleAttemptRetry,
    })

    database, openErr := provider.Open(
        testRuntime(),
        newTestParameters("db.internal", "5432", "melody", "melody_user", "melody_password"),
        nil,
    )
    if nil != database {
        _ = database.Close()
        t.Fatalf("expected no database handle when the post-build hook fails")
    }

    if false == errors.Is(openErr, hookErr) {
        t.Fatalf("expected the hook error to be wrapped, got: %v", openErr)
    }

    if nil == seenConnector {
        t.Fatalf("expected the post-build hook to receive the connector")
    }

    connectorConfig := seenConnector.Config()
    if "db.internal:5432" != connectorConfig.Addr {
        t.Fatalf("expected the resolved address db.internal:5432, got %q", connectorConfig.Addr)
    }
    if "melody" != connectorConfig.Database {
        t.Fatalf("expected the resolved database melody, got %q", connectorConfig.Database)
    }
    if "melody_user" != connectorConfig.User {
        t.Fatalf("expected the resolved user melody_user, got %q", connectorConfig.User)
    }
    if "melody_password" != connectorConfig.Password {
        t.Fatalf("expected the resolved password to be passed to the driver, got %q", connectorConfig.Password)
    }
}

func TestProviderOpenWithRetryAndNilLoggerDoesNotPanic(t *testing.T) {
    provider := NewProvider(ProviderConfig{
        Insecure: true,
        Timeout:  TimeoutConfig{ConnectTimeout: bound.Of(100 * time.Millisecond)},
        Retry:    RetryConfig{MaxAttempts: bound.Of(2), Backoff: bound.Backoff{Initial: bound.Of(time.Millisecond), Max: bound.Of(5 * time.Millisecond)}},
    })

    database, openErr := provider.Open(
        testRuntime(),
        newTestParameters("127.0.0.1", "1", "melody_unreachable", "melody", "melody"),
        nil,
    )
    if nil != database {
        _ = database.Close()
        t.Fatalf("expected no database handle for an unreachable host")
    }

    if nil == openErr {
        t.Fatalf("expected a connection error for an unreachable host")
    }
}

func TestProviderOpenWithAnAbsentConnectTimeoutConnects(t *testing.T) {
    host := os.Getenv("PGSQL_HOST")
    if "" == host {
        t.Skip("PGSQL_HOST not set; skipping pgsql provider integration test")
    }

    provider := NewProvider(ProviderConfig{
        Insecure: true,
        Timeout:  TimeoutConfig{},
        Retry:    singleAttemptRetry,
    })

    database, openErr := provider.Open(
        testRuntime(),
        newTestParameters(
            host,
            os.Getenv("PGSQL_PORT"),
            os.Getenv("PGSQL_DATABASE"),
            os.Getenv("PGSQL_USER"),
            os.Getenv("PGSQL_PASSWORD"),
        ),
        nil,
    )
    if nil != openErr {
        t.Fatalf("expected open to succeed with a zero ConnectTimeout resolved to the default connect deadline against a reachable database, got: %v", openErr)
    }
    defer database.Close()
}

type stubTimeoutError struct {
    message string
}

func (instance *stubTimeoutError) Error() string {
    return instance.message
}

func (instance *stubTimeoutError) Timeout() bool {
    return true
}

func (instance *stubTimeoutError) Temporary() bool {
    return false
}

type stubTemporaryError struct {
    message string
}

func (instance *stubTemporaryError) Error() string {
    return instance.message
}

func (instance *stubTemporaryError) Timeout() bool {
    return false
}

func (instance *stubTemporaryError) Temporary() bool {
    return true
}

type wrappedError struct {
    message string
    cause   error
}

func (instance *wrappedError) Error() string {
    return instance.message
}

func (instance *wrappedError) Unwrap() error {
    return instance.cause
}

var _ net.Error = (*stubTimeoutError)(nil)

var _ net.Error = (*stubTemporaryError)(nil)

func TestComputeBackoffDelayGrowsExponentiallyAndClampsAtTheMaxBackoff(t *testing.T) {
    provider := NewProvider(ProviderConfig{
        Retry: RetryConfig{MaxAttempts: bound.Of(3), Backoff: bound.Backoff{Initial: bound.Of(100 * time.Millisecond), Max: bound.Of(250 * time.Millisecond)}},
    })

    if 100*time.Millisecond != provider.computeBackoffDelay(1) {
        t.Fatalf("expected the first attempt to use the initial delay, got %s", provider.computeBackoffDelay(1))
    }

    if 200*time.Millisecond != provider.computeBackoffDelay(2) {
        t.Fatalf("expected the second attempt to double the initial delay, got %s", provider.computeBackoffDelay(2))
    }

    if 250*time.Millisecond != provider.computeBackoffDelay(3) {
        t.Fatalf("expected the third attempt to clamp at the max delay, got %s", provider.computeBackoffDelay(3))
    }
}

func TestComputeBackoffDelayAbsentValuesTakeTheDefaults(t *testing.T) {
    provider := NewProvider(ProviderConfig{
        Retry: RetryConfig{},
    })

    if 500*time.Millisecond != provider.computeBackoffDelay(1) {
        t.Fatalf("expected the default initial delay of 500ms, got %s", provider.computeBackoffDelay(1))
    }

    if 1*time.Second != provider.computeBackoffDelay(2) {
        t.Fatalf("expected the default multiplier of 2.0, got %s", provider.computeBackoffDelay(2))
    }

    if 5*time.Second != provider.computeBackoffDelay(10) {
        t.Fatalf("expected the default max delay clamp of 5s, got %s", provider.computeBackoffDelay(10))
    }
}

func TestIsTransientErrorClassification(t *testing.T) {
    provider := NewProvider(ProviderConfig{Retry: singleAttemptRetry})

    testCases := []struct {
        name      string
        inputErr  error
        transient bool
    }{
        {
            name:      "nil error is not transient",
            inputErr:  nil,
            transient: false,
        },
        {
            name:      "dns error is transient",
            inputErr:  &net.DNSError{Err: "server misbehaving", Name: "db.internal"},
            transient: true,
        },
        {
            name:      "net timeout error is transient",
            inputErr:  &stubTimeoutError{message: "operation stalled"},
            transient: true,
        },
        {
            name:      "net error with only the deprecated temporary flag is not transient",
            inputErr:  &stubTemporaryError{message: "resource momentarily busy"},
            transient: false,
        },
        {
            name:      "connection abort marker is transient",
            inputErr:  errors.New("write tcp 10.0.0.1:5432: software caused connection abort"),
            transient: true,
        },
        {
            name:      "windows connection abort marker is transient",
            inputErr:  errors.New("write tcp 10.0.0.1:5432: An established connection was aborted by the software in your host machine."),
            transient: true,
        },
        {
            name:      "connection refused marker is transient",
            inputErr:  errors.New("dial tcp 127.0.0.1:5432: connect: connection refused"),
            transient: true,
        },
        {
            name:      "too many connections marker is transient",
            inputErr:  errors.New("FATAL: too many connections for role"),
            transient: true,
        },
        {
            name:      "broken pipe marker is transient",
            inputErr:  errors.New("write: broken pipe"),
            transient: true,
        },
        {
            name:      "syntax error is not transient",
            inputErr:  errors.New("ERROR: syntax error at or near \"select\" (SQLSTATE=42601)"),
            transient: false,
        },
        {
            name:      "authentication failure is not transient",
            inputErr:  errors.New("FATAL: password authentication failed for user"),
            transient: false,
        },
        {
            name:      "database starting up is transient",
            inputErr:  errors.New("FATAL: the database system is starting up (SQLSTATE=57P03)"),
            transient: true,
        },
        {
            name:      "a certificate refusal quoting a marker word is not transient",
            inputErr:  fmt.Errorf("tls handshake: %w", x509.HostnameError{Certificate: &x509.Certificate{DNSNames: []string{"timeout.internal"}}, Host: "db.example"}),
            transient: false,
        },
        {
            name:      "database in recovery is transient",
            inputErr:  errors.New("FATAL: the database system is in recovery mode (SQLSTATE=57P03)"),
            transient: true,
        },
    }

    for _, testCase := range testCases {
        t.Run(testCase.name, func(t *testing.T) {
            if testCase.transient != provider.isTransientError(testCase.inputErr) {
                t.Fatalf("expected isTransientError=%v for %v", testCase.transient, testCase.inputErr)
            }
        })
    }
}

func TestIsTransientErrorTraversesWrappedErrors(t *testing.T) {
    provider := NewProvider(ProviderConfig{Retry: singleAttemptRetry})

    inputErr := &wrappedError{
        message: "database connection failed",
        cause: &wrappedError{
            message: "dial tcp: connect: network is unreachable",
            cause:   nil,
        },
    }

    if false == provider.isTransientError(inputErr) {
        t.Fatalf("expected the wrapped transient cause to be detected")
    }

    opaqueErr := &wrappedError{
        message: "database connection failed",
        cause: &wrappedError{
            message: "permission denied for schema",
            cause:   nil,
        },
    }

    if true == provider.isTransientError(opaqueErr) {
        t.Fatalf("expected the wrapped non-transient cause to stay non-transient")
    }
}

func TestProviderOpenForMigrationCancelsTheRetrySleep(t *testing.T) {
    provider := NewProvider(ProviderConfig{
        Insecure: true,
        Timeout:  TimeoutConfig{ConnectTimeout: bound.Of(50 * time.Millisecond)},
        Retry:    RetryConfig{MaxAttempts: bound.Of(5), Backoff: bound.Backoff{Initial: bound.Of(2 * time.Second), Max: bound.Of(2 * time.Second), Factor: 1.0}},
    })

    ctx, cancel := context.WithCancel(context.Background())
    go func() {
        time.Sleep(100 * time.Millisecond)
        cancel()
    }()

    start := time.Now()
    database, openErr := provider.OpenForMigration(
        testRuntimeUnder(ctx),
        newTestParameters("127.0.0.1", "1", "melody_unreachable", "melody", "melody"),
        nil,
    )
    elapsed := time.Since(start)

    if nil != database {
        _ = database.Close()
        t.Fatal("expected no database from a cancelled migration open")
    }

    if nil == openErr {
        t.Fatal("expected the cancelled migration open to fail")
    }

    if false == errors.Is(openErr, context.Canceled) {
        t.Fatalf("expected the cancellation to be the cause, got %v", openErr)
    }

    if elapsed > time.Second {
        t.Fatalf("expected the cancellation to cut the retry sleep, took %v", elapsed)
    }

    var melodyErr *exception.Error
    if false == errors.As(openErr, &melodyErr) {
        t.Fatalf("expected a melody error carrying the failed attempt, got %T", openErr)
    }

    errorContext := melodyErr.Context()

    if _, hasAttempt := errorContext["attempt"]; false == hasAttempt {
        t.Fatalf("expected the attempt in the record, got %v", errorContext)
    }

    if _, hasConnection := errorContext["connection"]; false == hasConnection {
        t.Fatalf("expected the failed attempt's own connection diagnostics beside the cancellation, got %v", errorContext)
    }
}

func TestProviderOpenCancelsTheRetrySleep(t *testing.T) {
    provider := NewProvider(ProviderConfig{
        Insecure: true,
        Timeout:  TimeoutConfig{ConnectTimeout: bound.Of(50 * time.Millisecond)},
        Retry:    RetryConfig{MaxAttempts: bound.Of(5), Backoff: bound.Backoff{Initial: bound.Of(2 * time.Second), Max: bound.Of(2 * time.Second), Factor: 1.0}},
    })

    ctx, cancel := context.WithCancel(context.Background())
    go func() {
        time.Sleep(100 * time.Millisecond)
        cancel()
    }()

    start := time.Now()
    database, openErr := provider.Open(
        testRuntimeUnder(ctx),
        newTestParameters("127.0.0.1", "1", "melody_unreachable", "melody", "melody"),
        nil,
    )
    elapsed := time.Since(start)

    if nil != database {
        _ = database.Close()
        t.Fatal("expected no database from a cancelled open")
    }

    if nil == openErr {
        t.Fatal("expected the cancelled open to fail")
    }

    if false == errors.Is(openErr, context.Canceled) {
        t.Fatalf("expected the cancellation to be the cause, got %v", openErr)
    }

    if elapsed > time.Second {
        t.Fatalf("expected the cancellation to cut the retry sleep, took %v", elapsed)
    }

    var melodyErr *exception.Error
    if false == errors.As(openErr, &melodyErr) {
        t.Fatalf("expected a melody error carrying the failed attempt, got %T", openErr)
    }

    errorContext := melodyErr.Context()

    if _, hasAttempt := errorContext["attempt"]; false == hasAttempt {
        t.Fatalf("expected the attempt in the record, got %v", errorContext)
    }

    if _, hasConnection := errorContext["connection"]; false == hasConnection {
        t.Fatalf("expected the failed attempt's own connection diagnostics beside the cancellation, got %v", errorContext)
    }
}

func TestProviderDefaultReadDeadlineAllowsAnElevenSecondQuery(t *testing.T) {
    host := os.Getenv("PGSQL_HOST")
    if "" == host {
        t.Skip("PGSQL_HOST not set; skipping pgsql provider integration test")
    }

    provider := NewProvider(ProviderConfig{Insecure: true, Retry: singleAttemptRetry})

    database, openErr := provider.Open(
        testRuntime(),
        newTestParameters(
            host,
            os.Getenv("PGSQL_PORT"),
            os.Getenv("PGSQL_DATABASE"),
            os.Getenv("PGSQL_USER"),
            os.Getenv("PGSQL_PASSWORD"),
        ),
        nil,
    )
    if nil != openErr {
        t.Fatalf("open: %v", openErr)
    }
    defer database.Close()

    if _, queryErr := database.ExecContext(context.Background(), "SELECT pg_sleep(11)"); nil != queryErr {
        t.Fatalf("expected the default read deadline to allow a legitimately long query, got %v", queryErr)
    }
}

func TestOpen_ACancellationMidDialReachesTheAttemptInFlight(t *testing.T) {
    provider := NewProvider(ProviderConfig{
        Timeout: TimeoutConfig{ConnectTimeout: bound.Of(10 * time.Second), ReadTimeout: bound.Of(10 * time.Second), WriteTimeout: bound.Of(10 * time.Second)},
        Retry:   singleAttemptRetry,
    })

    midFlightContext, cancel := context.WithCancel(context.Background())
    go func() {
        time.Sleep(200 * time.Millisecond)
        cancel()
    }()
    defer cancel()

    started := time.Now()
    _, openErr := provider.Open(
        testRuntimeUnder(midFlightContext),
        newTestParameters("203.0.113.1", "5432", "melody", "melody", "melody"),
        nil,
    )
    elapsed := time.Since(started)

    if nil == openErr {
        t.Fatal("expected the cancelled open to fail")
    }

    if 2*time.Second < elapsed {
        t.Fatalf("expected the mid-dial cancellation to reach the attempt, waited %v", elapsed)
    }
}

type capturedProviderRecord struct {
    level   loggingcontract.Level
    message string
    context loggingcontract.Context
}

type capturingProviderLogger struct {
    entries []capturedProviderRecord
}

func (instance *capturingProviderLogger) Log(level loggingcontract.Level, message string, context loggingcontract.Context) {
    instance.entries = append(instance.entries, capturedProviderRecord{level: level, message: message, context: context})
}

func (instance *capturingProviderLogger) Debug(message string, context loggingcontract.Context) {
    instance.Log(loggingcontract.LevelDebug, message, context)
}

func (instance *capturingProviderLogger) Info(message string, context loggingcontract.Context) {
    instance.Log(loggingcontract.LevelInfo, message, context)
}

func (instance *capturingProviderLogger) Warning(message string, context loggingcontract.Context) {
    instance.Log(loggingcontract.LevelWarning, message, context)
}

func (instance *capturingProviderLogger) Error(message string, context loggingcontract.Context) {
    instance.Log(loggingcontract.LevelError, message, context)
}

func (instance *capturingProviderLogger) Emergency(message string, context loggingcontract.Context) {
    instance.Log(loggingcontract.LevelEmergency, message, context)
}

func (instance *capturingProviderLogger) Enabled(level loggingcontract.Level) bool {
    return true
}

func (instance *capturingProviderLogger) CauseChainDepth() int {
    return 8
}

var _ loggingcontract.Logger = (*capturingProviderLogger)(nil)

func TestOpenWithRetry_ACancelledOpenIsAWarningRatherThanANonTransientOutage(t *testing.T) {
    logger := &capturingProviderLogger{}

    provider := NewProvider(ProviderConfig{
        Timeout: TimeoutConfig{ConnectTimeout: bound.Of(10 * time.Second), ReadTimeout: bound.Of(10 * time.Second), WriteTimeout: bound.Of(10 * time.Second)},
        Retry:   RetryConfig{},
    })

    cancelledContext, cancel := context.WithCancel(context.Background())
    cancel()

    _, openErr := provider.Open(
        testRuntimeUnder(cancelledContext),
        newTestParameters("203.0.113.1", "5432", "melody", "melody", "melody"),
        logger,
    )
    if nil == openErr {
        t.Fatal("expected the cancelled open to fail")
    }

    if false == errors.Is(openErr, context.Canceled) {
        t.Fatalf("expected the cancellation to stay the cause, got %v", openErr)
    }

    if false == exception.IsAlreadyLogged(openErr) {
        t.Fatal("expected the recorded cancellation to carry the already-logged mark")
    }

    if 1 != len(logger.entries) {
        t.Fatalf("expected exactly one record for the cancelled open, got %d: %v", len(logger.entries), logger.entries)
    }

    record := logger.entries[0]

    if loggingcontract.LevelWarning != record.level {
        t.Fatalf("expected the cancellation at warning, got %v", record.level)
    }

    if "database open cancelled by the caller's context" != record.message {
        t.Fatalf("expected the cancellation named as itself, got %q", record.message)
    }
}

func TestOpenWithRetry_ACancellationDuringTheBackoffIsRecordedAndMarked(t *testing.T) {
    logger := &capturingProviderLogger{}

    provider := NewProvider(ProviderConfig{
        Timeout: TimeoutConfig{ConnectTimeout: bound.Of(50 * time.Millisecond)},
        Retry:   RetryConfig{MaxAttempts: bound.Of(5), Backoff: bound.Backoff{Initial: bound.Of(2 * time.Second), Max: bound.Of(2 * time.Second), Factor: 1.0}},
    })

    ctx, cancel := context.WithCancel(context.Background())
    go func() {
        time.Sleep(100 * time.Millisecond)
        cancel()
    }()

    _, openErr := provider.Open(
        testRuntimeUnder(ctx),
        newTestParameters("127.0.0.1", "1", "melody_unreachable", "melody", "melody"),
        logger,
    )
    if nil == openErr {
        t.Fatal("expected the cancelled retry to fail")
    }

    if false == exception.IsAlreadyLogged(openErr) {
        t.Fatal("expected the recorded cancellation to carry the already-logged mark")
    }

    cancellationRecords := 0
    for _, entry := range logger.entries {
        if "database connection retry cancelled by the caller's context" == entry.message {
            cancellationRecords++

            if loggingcontract.LevelWarning != entry.level {
                t.Fatalf("expected the cancelled retry at warning, got %v", entry.level)
            }
        }
    }

    if 1 != cancellationRecords {
        t.Fatalf("expected exactly one record for the cancelled retry, got %d: %v", cancellationRecords, logger.entries)
    }
}

func TestOpenWithRetry_TheRetryWarningCarriesTheDiagnosticShapeTheTerminalRecordCarries(t *testing.T) {
    logger := &capturingProviderLogger{}

    provider := NewProvider(ProviderConfig{
        Timeout: TimeoutConfig{ConnectTimeout: bound.Of(time.Second), ReadTimeout: bound.Of(time.Second), WriteTimeout: bound.Of(time.Second)},
        Retry:   RetryConfig{MaxAttempts: bound.Of(2), Backoff: bound.Backoff{Initial: bound.Of(time.Millisecond), Max: bound.Of(2 * time.Millisecond)}},
    })

    _, openErr := provider.Open(
        testRuntimeUnder(context.Background()),
        newTestParameters("127.0.0.1", "1", "melody", "melody", "melody"),
        logger,
    )
    if nil == openErr {
        t.Fatal("expected the open against a refused port to fail")
    }

    retryRecordIndex := -1
    for index := range logger.entries {
        if "database connection failed and retrying" == logger.entries[index].message {
            retryRecordIndex = index

            break
        }
    }

    if -1 == retryRecordIndex {
        t.Fatalf("expected a retry warning, got %v", logger.entries)
    }

    retryContext := logger.entries[retryRecordIndex].context

    if _, exists := retryContext["connection"]; false == exists {
        t.Fatalf("expected the retry warning to name the connection the terminal record names, got %v", retryContext)
    }

    if _, exists := retryContext["timeoutConfig"]; false == exists {
        t.Fatalf("expected the retry warning to carry the deadlines that governed the attempt, got %v", retryContext)
    }

    if _, exists := retryContext["attempt"]; false == exists {
        t.Fatalf("expected the retry warning to keep its own attempt counter, got %v", retryContext)
    }

    if _, exists := retryContext["retryIn"]; false == exists {
        t.Fatalf("expected the retry warning to keep the delay it announces, got %v", retryContext)
    }
}

func TestIsTransientError_AMarkerInsideAnIdentifierIsNotAMarker(t *testing.T) {
    provider := &Provider{}

    for _, permanentMessage := range []string{
        "Error 1146 (42S02): Table 'app.geofences' doesn't exist",
        "Error 1054 (42S22): Unknown column 'session_timeout' in 'field list'",
    } {
        if true == provider.isTransientError(errors.New(permanentMessage)) {
            t.Fatalf("a permanent failure must not be retried: %q", permanentMessage)
        }
    }
}

func TestIsTransientError_TheMarkersThemselvesStillMatch(t *testing.T) {
    provider := &Provider{}

    for _, transientMessage := range []string{
        "unexpected EOF",
        "read tcp 10.0.0.1:5432: i/o timeout",
        "dial tcp 10.0.0.1:5432: connect: connection refused",
        "invalid connection: bad connection",
        "commands out of sync; read timeout",
    } {
        if false == provider.isTransientError(errors.New(transientMessage)) {
            t.Fatalf("a transient failure must still be retried: %q", transientMessage)
        }
    }
}

func openObservingTheTlsPosture(t *testing.T, config ProviderConfig) *tls.Config {
    t.Helper()

    stopBeforeDial := errors.New("stop before the dial")

    var seenTlsConfig *tls.Config
    config.PostBuildHook = func(runtimeInstance containercontract.Runtime, connector *pgdriver.Connector) error {
        seenTlsConfig = connector.Config().TLSConfig

        return stopBeforeDial
    }
    config.Retry = singleAttemptRetry

    provider := NewProvider(config)

    _, openErr := provider.Open(testRuntime(), newTestParameters("db.internal", "5432", "melody", "melody_user", "melody_password"), nil)
    if false == errors.Is(openErr, stopBeforeDial) {
        t.Fatalf("expected the hook to stop the attempt before the dial, got %v", openErr)
    }

    return seenTlsConfig
}

func TestProviderOpen_TheDefaultPostureReachesTheDriverAsAVerifyingConfig(t *testing.T) {
    tlsConfig := openObservingTheTlsPosture(t, ProviderConfig{})

    if nil == tlsConfig {
        t.Fatal("the default must reach the driver as a verifying config, not as plaintext")
    }

    if "db.internal" != tlsConfig.ServerName {
        t.Fatalf("expected the configured host as the name to verify against, got %q", tlsConfig.ServerName)
    }

    if tls.VersionTLS12 != tlsConfig.MinVersion {
        t.Fatalf("expected TLS 1.2 as the floor, got %d", tlsConfig.MinVersion)
    }

    if true == tlsConfig.InsecureSkipVerify {
        t.Fatal("the default must VERIFY the server certificate; an unverified session is the driver's own convenience spelling and is refused deliberately")
    }
}

func TestProviderOpen_TheInsecureOptOutReachesTheDriverAsPlaintext(t *testing.T) {
    if nil != openObservingTheTlsPosture(t, ProviderConfig{Insecure: true}) {
        t.Fatal("WithInsecure is the one plaintext path and must leave the driver without a TLS configuration")
    }
}

func TestProviderOpen_AnExplicitTlsConfigReachesTheDriverAsACopyPerOpen(t *testing.T) {
    pinnedTlsConfig := &tls.Config{ServerName: "pinned.example.com", MinVersion: tls.VersionTLS13}

    observed := openObservingTheTlsPosture(t, ProviderConfig{TlsConfig: pinnedTlsConfig})
    if nil == observed || pinnedTlsConfig == observed || "pinned.example.com" != observed.ServerName || tls.VersionTLS13 != observed.MinVersion {
        t.Fatalf("expected a copy of the explicit TLS configuration with its fields, got %+v", observed)
    }
}

func TestProviderOpen_AVerifyingTlsConfigWithoutAServerNameIsGivenTheHostOnItsCopy(t *testing.T) {
    rootsOnly := &tls.Config{MinVersion: tls.VersionTLS12}

    observed := openObservingTheTlsPosture(t, ProviderConfig{TlsConfig: rootsOnly})
    if nil == observed || "db.internal" != observed.ServerName || "" != rootsOnly.ServerName {
        t.Fatalf("expected the host as the copy's server name and the given configuration untouched, got %+v / %q", observed, rootsOnly.ServerName)
    }

    skipping := &tls.Config{InsecureSkipVerify: true, VerifyConnection: func(tls.ConnectionState) error { return nil }}
    if observed := openObservingTheTlsPosture(t, ProviderConfig{TlsConfig: skipping}); nil == observed || "" != observed.ServerName {
        t.Fatalf("expected a session verifying on its own left without a server name, got %+v", observed)
    }
}

func TestToConnectionContextCarriesThePoolAndTimeoutConfiguration(t *testing.T) {
    provider := NewProvider(ProviderConfig{Pool: PoolConfig{MaxOpenConnections: bound.UnlimitedCount()}})

    connectionContext := provider.toConnectionContext(
        newTestParameters("host", "5432", "database", "user", "password"),
        "rewritten-host:5433",
    )

    for _, key := range []string{"connection", "poolConfig", "timeoutConfig", "dialedAddress"} {
        if _, exists := connectionContext[key]; false == exists {
            t.Fatalf("expected the connection context to carry %q, got %v", key, connectionContext)
        }
    }

    if "unlimited" != connectionContext["poolConfig"].(map[string]any)["maxOpenConnections"] || "5s" != connectionContext["timeoutConfig"].(map[string]any)["connectTimeout"] {
        t.Fatalf("expected the resolved limits named as the record reads them, got %v", connectionContext)
    }

    if _, carriesPassword := connectionContext["connection"].(map[string]any)["password"]; true == carriesPassword {
        t.Fatalf("expected the connection context without the password, got %v", connectionContext["connection"])
    }

    if "rewritten-host:5433" != connectionContext["dialedAddress"] {
        t.Fatalf("expected the dialled endpoint, got %v", connectionContext["dialedAddress"])
    }
}

func TestPortOrDefault_AnEmptyPortDialsTheDriversDefault(t *testing.T) {
    if "5432" != portOrDefault("") || "6000" != portOrDefault("6000") {
        t.Fatalf("expected the empty port read as 5432 and a set one kept, got %q / %q", portOrDefault(""), portOrDefault("6000"))
    }
}

func TestProviderOpenWithNilLoggerWritesTheTerminalRecordToStandardError(t *testing.T) {
    logging.CloseEmergencyLogger(context.Background())

    readEnd, writeEnd, pipeErr := os.Pipe()
    if nil != pipeErr {
        t.Fatalf("stderr pipe: %v", pipeErr)
    }

    originalStderr := os.Stderr
    os.Stderr = writeEnd
    defer func() {
        os.Stderr = originalStderr
        logging.CloseEmergencyLogger(context.Background())
    }()

    provider := NewProvider(ProviderConfig{
        Timeout: TimeoutConfig{ConnectTimeout: bound.Of(100 * time.Millisecond), ReadTimeout: bound.Of(100 * time.Millisecond), WriteTimeout: bound.Of(100 * time.Millisecond)},
        Retry:   RetryConfig{MaxAttempts: bound.Of(1), Backoff: bound.Backoff{Initial: bound.Of(time.Millisecond), Max: bound.Of(5 * time.Millisecond)}},
    })

    database, openErr := provider.Open(
        testRuntime(),
        newTestParameters("127.0.0.1", "1", "melody_unreachable", "melody", "melody"),
        nil,
    )

    os.Stderr = originalStderr
    _ = writeEnd.Close()
    captured, readErr := io.ReadAll(readEnd)
    _ = readEnd.Close()
    if nil != readErr {
        t.Fatalf("read captured stderr: %v", readErr)
    }

    if nil != database {
        _ = database.Close()
        t.Fatalf("expected no database handle for an unreachable host")
    }

    if nil == openErr {
        t.Fatalf("expected a connection error for an unreachable host")
    }

    if false == exception.IsAlreadyLogged(openErr) {
        t.Fatalf("the terminal error must carry the logged mark")
    }

    if false == strings.Contains(string(captured), "database connection failed") {
        t.Fatalf("the terminal record must reach standard error when the logger is nil, got: %q", string(captured))
    }
}

func TestComputeBackoffDelayAnswersAConstantMultiplierInBoundedTime(t *testing.T) {
    provider := NewProvider(ProviderConfig{
        Retry: RetryConfig{Backoff: bound.Backoff{Initial: bound.Of(10 * time.Millisecond), Max: bound.Of(5 * time.Second), Factor: 1.0}},
    })

    answered := make(chan time.Duration, 1)
    go func() {
        answered <- provider.computeBackoffDelay(4000000000)
    }()

    select {
    case delay := <-answered:
        if 10*time.Millisecond != delay {
            t.Fatalf("expected a constant backoff to stay at the initial delay, got %s", delay)
        }
    case <-time.After(250 * time.Millisecond):
        t.Fatal("the constant backoff did not answer in bounded time: the growth is being walked one attempt at a time")
    }
}

func TestComputeBackoffDelayReadsAZeroAttemptAsTheFirst(t *testing.T) {
    provider := NewProvider(ProviderConfig{
        Retry: RetryConfig{MaxAttempts: bound.Of(3), Backoff: bound.Backoff{Initial: bound.Of(100 * time.Millisecond), Max: bound.Of(250 * time.Millisecond)}},
    })

    if 100*time.Millisecond != provider.computeBackoffDelay(0) {
        t.Fatalf("expected a zero attempt to read as the first, got %s", provider.computeBackoffDelay(0))
    }
}

func TestProviderOpen_RefusesAnEmptyDatabaseUserOrHostBeforeBuildingTheConnector(t *testing.T) {
    provider := NewProvider(ProviderConfig{
        Insecure: true,
        PostBuildHook: func(runtimeInstance containercontract.Runtime, connector *pgdriver.Connector) error {
            t.Fatal("the connector was built for a refused parameter set")

            return nil
        },
        Retry: singleAttemptRetry,
    })

    testCases := []struct {
        name       string
        parameters bunorm.ConnectionParameters
        expected   string
    }{
        {name: "empty database", parameters: newTestParameters("db.internal", "5432", "", "melody_user", "melody_password"), expected: "the database name is empty"},
        {name: "empty user", parameters: newTestParameters("db.internal", "5432", "melody", "", "melody_password"), expected: "the user is empty"},
        {name: "empty host", parameters: newTestParameters("", "5432", "melody", "melody_user", "melody_password"), expected: "the host is empty"},
    }

    for _, testCase := range testCases {
        t.Run(testCase.name, func(t *testing.T) {
            database, openErr := provider.Open(testRuntime(), testCase.parameters, nil)
            if nil != database {
                _ = database.Close()
                t.Fatal("expected no database handle for a refused parameter set")
            }

            if nil == openErr || false == strings.Contains(openErr.Error(), testCase.expected) {
                t.Fatalf("expected the refusal to name the field (%q), got %v", testCase.expected, openErr)
            }
        })
    }
}

func TestDialAddressOf_BracketsABareIpv6Literal(t *testing.T) {
    caseList := []struct {
        host     string
        expected string
    }{
        {"::1", "[::1]:5432"},
        {"2001:db8::5", "[2001:db8::5]:5432"},
        {"fe80::1%eth0", "[fe80::1%eth0]:5432"},
        {"[::1]", "[::1]:5432"},
        {"localhost", "localhost:5432"},
        {"10.0.0.1", "10.0.0.1:5432"},
        {"", ":5432"},
    }

    for _, testCase := range caseList {
        if actual := dialAddressOf(testCase.host, "5432"); testCase.expected != actual {
            t.Errorf("dialAddressOf(%q) = %q, wanted %q", testCase.host, actual, testCase.expected)
        }
    }
}

func TestOpen_AnOutageIsFiledAsUnreachableAndARefusalIsNot(t *testing.T) {
    unreachable := newTestParameters("127.0.0.1", "1", "melody_unreachable", "melody", "melody")

    singleAttempt := NewProvider(ProviderConfig{Insecure: true, Timeout: TimeoutConfig{ConnectTimeout: bound.Of(100 * time.Millisecond)}, Retry: singleAttemptRetry})
    database, openErr := singleAttempt.Open(testRuntime(), unreachable, nil)
    if nil != database {
        _ = database.Close()
        t.Fatal("expected no database handle for a closed port")
    }

    if false == errors.Is(openErr, bunorm.ErrDatabaseUnreachable) {
        t.Fatalf("expected the single-attempt open of a closed port filed as unreachable, got %v", openErr)
    }

    var netErr net.Error
    if false == errors.As(openErr, &netErr) {
        t.Fatalf("expected the driver failure reachable under the class, got %v", openErr)
    }

    retrying := NewProvider(ProviderConfig{Insecure: true, Timeout: TimeoutConfig{ConnectTimeout: bound.Of(100 * time.Millisecond)}, Retry: RetryConfig{MaxAttempts: bound.Of(2), Backoff: bound.Backoff{Initial: bound.Of(time.Millisecond), Max: bound.Of(time.Millisecond), Factor: 1}}})
    database, openErr = retrying.Open(testRuntime(), unreachable, nil)
    if nil != database {
        _ = database.Close()
        t.Fatal("expected no database handle for a closed port")
    }

    if false == errors.Is(openErr, bunorm.ErrDatabaseUnreachable) {
        t.Fatalf("expected the exhausted retry budget filed as unreachable, got %v", openErr)
    }

    if false == exception.IsAlreadyLogged(openErr) {
        t.Fatalf("expected the terminal record's mark kept on the unreachable failure, got %v", openErr)
    }

    database, openErr = singleAttempt.Open(testRuntime(), newTestParameters("", "5432", "melody", "melody", "melody"), nil)
    if nil != database {
        _ = database.Close()
        t.Fatal("expected no database handle for an empty host")
    }

    if nil == openErr || true == errors.Is(openErr, bunorm.ErrDatabaseUnreachable) {
        t.Fatalf("expected a refusal by name NOT filed as unreachable, got %v", openErr)
    }
}

type serverRefusal struct {
    sqlState string
    message  string
}

func (instance *serverRefusal) Error() string {
    return instance.message
}

func (instance *serverRefusal) Field(field byte) string {
    if 'C' == field {
        return instance.sqlState
    }

    return ""
}

func TestIsTransientError_AServerRefusalWithAnIdentityIsTerminalWhateverItsMessageSays(t *testing.T) {
    provider := NewProvider(ProviderConfig{Retry: singleAttemptRetry})

    refusals := []*serverRefusal{
        {sqlState: "3D000", message: `FATAL: database "timeout" does not exist (SQLSTATE=3D000)`},
        {sqlState: "28P01", message: `FATAL: password authentication failed for user "eof" (SQLSTATE=28P01)`},
        {sqlState: "42501", message: `ERROR: permission denied for database "connection refused" (SQLSTATE=42501)`},
    }

    for _, refusal := range refusals {
        wrapped := exception.NewError("database connection failed", nil, refusal)

        if true == provider.isTransientError(wrapped) {
            t.Fatalf("expected the server refusal %s to be terminal whatever its message says, got transient for %q", refusal.sqlState, refusal.message)
        }
    }
}

func TestIsTransientError_AServerOutageWithAnIdentityIsTransient(t *testing.T) {
    provider := NewProvider(ProviderConfig{Retry: singleAttemptRetry})

    outages := []*serverRefusal{
        {sqlState: "53300", message: `FATAL: too many connections for role "melody" (SQLSTATE=53300)`},
        {sqlState: "57P03", message: `FATAL: the database system is starting up (SQLSTATE=57P03)`},
        {sqlState: "08006", message: `FATAL: connection failure (SQLSTATE=08006)`},
    }

    for _, outage := range outages {
        if false == provider.isTransientError(exception.NewError("database connection failed", nil, outage)) {
            t.Fatalf("expected the server outage %s to be transient, got terminal for %q", outage.sqlState, outage.message)
        }
    }
}

func TestOpen_ACallersExpiredDeadlineIsNotAnUnreachableDatabase(t *testing.T) {
    expired, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
    defer cancel()

    _, openErr := NewProvider(ProviderConfig{Retry: singleAttemptRetry}).Open(testRuntimeUnder(expired), newTestParameters("203.0.113.1", "5432", "melody", "melody", "melody"), nil)
    if nil == openErr {
        t.Fatal("expected the open under an expired deadline to be refused")
    }

    if true == errors.Is(openErr, bunorm.ErrDatabaseUnreachable) {
        t.Fatalf("expected the caller's expired budget NOT filed as an unreachable database, got %v", openErr)
    }

    if false == errors.Is(openErr, context.DeadlineExceeded) {
        t.Fatalf("expected the caller's deadline kept as the cause, got %v", openErr)
    }
}

func TestOpenWithRetry_ACallersExpiredDeadlineIsACleanStopWithoutARetry(t *testing.T) {
    logger := &capturingProviderLogger{}

    expired, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
    defer cancel()

    _, openErr := NewProvider(ProviderConfig{Retry: RetryConfig{}}).Open(testRuntimeUnder(expired), newTestParameters("203.0.113.1", "5432", "melody", "melody", "melody"), logger)
    if nil == openErr || false == errors.Is(openErr, context.DeadlineExceeded) {
        t.Fatalf("expected the caller's deadline kept as the cause, got %v", openErr)
    }

    if 1 != len(logger.entries) || "database open cancelled by the caller's context" != logger.entries[0].message {
        t.Fatalf("expected one clean-stop warning and no retry, got %+v", logger.entries)
    }
}

func TestOpen_ALiveServerRefusalSpelledAroundAMarkerIsNotFiledAsUnreachable(t *testing.T) {
    host := os.Getenv("PGSQL_HOST")
    if "" == host {
        t.Skip("PGSQL_HOST not set; skipping pgsql provider integration test")
    }

    provider := NewProvider(ProviderConfig{Insecure: true, Timeout: TimeoutConfig{ConnectTimeout: bound.Of(5 * time.Second)}, Retry: singleAttemptRetry})

    for _, parameters := range []bunorm.ConnectionParameters{
        newTestParameters(host, os.Getenv("PGSQL_PORT"), "timeout", os.Getenv("PGSQL_USER"), os.Getenv("PGSQL_PASSWORD")),
        newTestParameters(host, os.Getenv("PGSQL_PORT"), os.Getenv("PGSQL_DATABASE"), "eof", "eof"),
    } {
        database, openErr := provider.Open(testRuntime(), parameters, nil)
        if nil != database {
            _ = database.Close()
            t.Fatalf("expected the refusal for %s/%s", parameters.Database, parameters.User)
        }

        if "" == sqlStateOf(openErr) {
            t.Fatalf("expected the server's own refusal, got %v", openErr)
        }

        if true == errors.Is(openErr, bunorm.ErrDatabaseUnreachable) {
            t.Fatalf("expected the refusal for %s/%s handed back by name, got it filed as unreachable: %v", parameters.Database, parameters.User, openErr)
        }
    }
}

func TestOpenWithRetry_AnAbsentAttemptBudgetTakesTheDefaultBudget(t *testing.T) {
    logger := &capturingProviderLogger{}

    provider := NewProvider(ProviderConfig{
        Timeout: TimeoutConfig{ConnectTimeout: bound.Of(time.Second), ReadTimeout: bound.Of(time.Second), WriteTimeout: bound.Of(time.Second)},
        Retry:   RetryConfig{Backoff: bound.Backoff{Initial: bound.Of(time.Millisecond), Max: bound.Of(2 * time.Millisecond)}},
    })

    if _, openErr := provider.Open(testRuntimeUnder(context.Background()), newTestParameters("127.0.0.1", "1", "melody", "melody", "melody"), logger); nil == openErr {
        t.Fatal("expected the open against a refused port to fail")
    }

    for _, entry := range logger.entries {
        if "database connection failed after max retry attempts" == entry.message {
            if 3 != entry.context["maxAttempts"] || 3 != entry.context["attempt"] {
                t.Fatalf("expected the default budget of %d attempts spent, got %v", 3, entry.context)
            }

            return
        }
    }

    t.Fatalf("expected the terminal record of a spent budget, got %v", logger.entries)
}

func TestTlsServerNameOf_DropsTheBracketsAndTheZoneOfAnIpv6Literal(t *testing.T) {
    for host, expected := range map[string]string{
        "fe80::1%eth0":     "fe80::1",
        "[::1]":            "::1",
        "[fe80::1%25eth0]": "fe80::1",
        "db.example.com":   "db.example.com",
        "10.0.0.7":         "10.0.0.7",
        "2001:db8::7":      "2001:db8::7",
    } {
        if serverName := tlsServerNameOf(host); expected != serverName {
            t.Fatalf("host %q: expected the name %q verified, got %q", host, expected, serverName)
        }
    }
}

func TestOpen_AnOpenHandedNoLoggerLeavesBunDiagnosticsWhereTheLastRoutingPutThem(t *testing.T) {
    t.Cleanup(bunorm.ResetDiagnostics)

    journal := &capturingProviderLogger{}
    bunorm.RouteDiagnostics(journal)

    provider := NewProvider(ProviderConfig{
        Timeout: TimeoutConfig{ConnectTimeout: bound.Of(200 * time.Millisecond), ReadTimeout: bound.Of(time.Second), WriteTimeout: bound.Of(time.Second)},
        Retry:   singleAttemptRetry,
    })

    _, openErr := provider.Open(
        testRuntimeUnder(context.Background()),
        newTestParameters("203.0.113.1", "5432", "melody", "melody", "melody"),
        nil,
    )
    if nil == openErr {
        t.Fatal("expected the open against an unreachable host to fail")
    }

    _ = schema.SafeQuery("SELECT 1", []any{42})

    routed := false
    for _, record := range journal.entries {
        if "bun diagnostic" == record.message && strings.Contains(fmt.Sprintf("%v", record.context["line"]), "placeholders") {
            routed = true
        }
    }

    if false == routed {
        t.Fatal("an open handed no logger moved bun's diagnostics away from the journal the last routing put them in")
    }
}

func TestOpen_AnAlreadyCancelledOpenLeavesBunDiagnosticsWhereTheLastRoutingPutThem(t *testing.T) {
    t.Cleanup(bunorm.ResetDiagnostics)

    journal := &capturingProviderLogger{}
    bunorm.RouteDiagnostics(journal)

    handed := &capturingProviderLogger{}
    cancelledContext, cancel := context.WithCancel(context.Background())
    cancel()

    _, openErr := NewProvider(ProviderConfig{Retry: singleAttemptRetry}).Open(
        testRuntimeUnder(cancelledContext),
        newTestParameters("203.0.113.1", "5432", "melody", "melody", "melody"),
        handed,
    )
    if nil == openErr {
        t.Fatal("expected the open under a cancelled context to be refused")
    }

    _ = schema.SafeQuery("SELECT 1", []any{42})

    for _, record := range handed.entries {
        if "bun diagnostic" == record.message {
            t.Fatalf("a refused open took bun's diagnostics onto the logger it was handed: %+v", record)
        }
    }

    routed := false
    for _, record := range journal.entries {
        if "bun diagnostic" == record.message && strings.Contains(fmt.Sprintf("%v", record.context["line"]), "placeholders") {
            routed = true
        }
    }

    if false == routed {
        t.Fatal("a refused open moved bun's diagnostics away from the journal the last routing put them in")
    }
}

func TestOpenWithRetry_ASingleAttemptDialsOnceAndFilesTheOutageAsUnreachable(t *testing.T) {
    var dials atomic.Int64
    logger := &capturingProviderLogger{}

    provider := NewProvider(ProviderConfig{
        Insecure: true,
        Timeout:  TimeoutConfig{ConnectTimeout: bound.Of(time.Second)},
        Retry:    RetryConfig{MaxAttempts: bound.Of(1)},
        PostBuildHook: func(runtimeInstance containercontract.Runtime, connector *pgdriver.Connector) error {
            connector.Config().Dialer = func(ctx context.Context, network string, address string) (net.Conn, error) {
                dials.Add(1)

                return (&net.Dialer{}).DialContext(ctx, network, address)
            }

            return nil
        },
    })

    _, openErr := provider.Open(testRuntimeUnder(context.Background()), newTestParameters("127.0.0.1", "1", "melody", "melody", "melody"), logger)
    if false == errors.Is(openErr, bunorm.ErrDatabaseUnreachable) {
        t.Fatalf("expected the refused port filed as unreachable, got %v", openErr)
    }

    if 1 != dials.Load() {
        t.Fatalf("expected a single attempt to dial once, got %d dials", dials.Load())
    }

    for _, entry := range logger.entries {
        if "database connection failed after max retry attempts" == entry.message {
            if 1 != entry.context["maxAttempts"] || 1 != entry.context["attempt"] {
                t.Fatalf("expected one attempt of a budget of one, got %v", entry.context)
            }

            return
        }
    }

    t.Fatalf("expected the terminal record of the single attempt, got %v", logger.entries)
}

func TestProvider_OpenReturnsOnACyclicChainFromAPostBuildHook(t *testing.T) {
    provider := NewProvider(ProviderConfig{
        PostBuildHook: func(_ containercontract.Runtime, _ *pgdriver.Connector) error {
            return newCyclicChainError()
        },
        Retry: RetryConfig{MaxAttempts: bound.Of(1)},
    })

    assertReturnsOnACyclicChain(t, func() {
        if _, openErr := provider.Open(testRuntime(), newTestParameters("unused", "5432", "db", "user", "password"), nil); nil == openErr {
            t.Error("expected the hook's refusal")
        }
    })
}

func TestNewProvider_RefusesInsecureBesideTlsConfig(t *testing.T) {
    func() {
        defer func() {
            recovered := recover()
            if nil == recovered || false == strings.Contains(fmt.Sprint(recovered), "Insecure and TlsConfig") {
                t.Fatalf("expected Insecure beside TlsConfig refused naming both, got %v", recovered)
            }
        }()

        _ = NewProvider(ProviderConfig{Insecure: true, TlsConfig: &tls.Config{}})
    }()

    _ = NewProvider(ProviderConfig{Insecure: true})
    _ = NewProvider(ProviderConfig{TlsConfig: &tls.Config{}})
}

type nilContextRuntime struct {
    containercontract.Runtime
}

func (instance nilContextRuntime) Context() context.Context {
    return nil
}

func TestProvider_BothDoorsRefuseARuntimeThatCarriesNoContext(t *testing.T) {
    t.Cleanup(bunorm.ResetDiagnostics)

    provider := NewProvider(ProviderConfig{Insecure: true, Retry: singleAttemptRetry})

    var typedNil *nilRuntimeImplementation

    doors := map[string]func(runtimeInstance containercontract.Runtime, logger *capturingProviderLogger) (*bun.DB, error){
        "Open": func(runtimeInstance containercontract.Runtime, logger *capturingProviderLogger) (*bun.DB, error) {
            return provider.Open(runtimeInstance, newTestParameters("127.0.0.1", "1", "melody", "melody", "melody"), logger)
        },
        "OpenForMigration": func(runtimeInstance containercontract.Runtime, logger *capturingProviderLogger) (*bun.DB, error) {
            return provider.OpenForMigration(runtimeInstance, newTestParameters("127.0.0.1", "1", "melody", "melody", "melody"), logger)
        },
    }

    runtimes := map[string]containercontract.Runtime{
        "nil":        nil,
        "typed nil":  typedNil,
        "no context": nilContextRuntime{Runtime: testRuntime()},
    }

    for doorName, door := range doors {
        for runtimeName, runtimeInstance := range runtimes {
            bunorm.ResetDiagnostics()

            logger := &capturingProviderLogger{}
            database, openErr := door(runtimeInstance, logger)
            if nil != database {
                t.Fatalf("%s under %s: expected no database", doorName, runtimeName)
            }

            if nil == openErr || false == strings.Contains(openErr.Error(), "the runtime is nil or carries no context") {
                t.Fatalf("%s under %s: expected the runtime refusal, got %v", doorName, runtimeName, openErr)
            }

            _ = schema.SafeQuery("SELECT 1", []any{42})

            if 0 != len(logger.entries) {
                t.Fatalf("%s under %s: expected nothing routed nor journaled, got %v", doorName, runtimeName, logger.entries)
            }
        }
    }
}

type nilRuntimeImplementation struct {
    containercontract.Runtime
}

func TestOpenForMigration_TheConnectorReceivesTheConnectTimeoutAndTheLiftedDeadlines(t *testing.T) {
    var seen *pgdriver.Config

    provider := NewProvider(ProviderConfig{
        Timeout: TimeoutConfig{ConnectTimeout: bound.Of(7 * time.Second), ReadTimeout: bound.Of(11 * time.Second), WriteTimeout: bound.Of(13 * time.Second)},
        PostBuildHook: func(runtimeInstance containercontract.Runtime, connector *pgdriver.Connector) error {
            seen = connector.Config()

            return errors.New("stop before the connection")
        },
        Retry: singleAttemptRetry,
    })

    if _, openErr := provider.OpenForMigration(testRuntime(), newTestParameters("203.0.113.1", "5432", "melody", "melody", "melody"), &capturingProviderLogger{}); nil == openErr {
        t.Fatal("expected the hook's refusal to end the open")
    }

    if nil == seen || 7*time.Second != seen.DialTimeout || 0 != seen.ReadTimeout || 0 != seen.WriteTimeout {
        t.Fatalf("expected the 7s dial timeout and no read or write deadline on the migration connector, got %+v", seen)
    }
}

func TestOpen_ADoneContextIsRefusedBeforeTheHookRuns(t *testing.T) {
    hookCalls := 0

    provider := NewProvider(ProviderConfig{
        PostBuildHook: func(runtimeInstance containercontract.Runtime, connector *pgdriver.Connector) error {
            hookCalls++

            return nil
        },
        Retry: singleAttemptRetry,
    })

    doneContext, cancel := context.WithCancel(context.Background())
    cancel()

    _, openErr := provider.Open(testRuntimeUnder(doneContext), newTestParameters("203.0.113.1", "5432", "melody", "melody", "melody"), &capturingProviderLogger{})
    if nil == openErr || false == strings.Contains(openErr.Error(), "database open cancelled before the attempt") || false == errors.Is(openErr, context.Canceled) {
        t.Fatalf("expected the refusal before the attempt carrying the cancellation, got %v", openErr)
    }

    if 0 != hookCalls {
        t.Fatalf("expected the hook never run, got %d calls", hookCalls)
    }
}

func TestOpen_TheCancellationRefusalsCarryTheCallersCause(t *testing.T) {
    callerCause := errors.New("the client hung up")

    doneContext, cancelDone := context.WithCancelCause(context.Background())
    cancelDone(callerCause)

    _, refusedErr := NewProvider(ProviderConfig{Retry: singleAttemptRetry}).Open(testRuntimeUnder(doneContext), newTestParameters("203.0.113.1", "5432", "melody", "melody", "melody"), &capturingProviderLogger{})
    if false == errors.Is(refusedErr, callerCause) || false == errors.Is(refusedErr, context.Canceled) {
        t.Fatalf("expected the refusal before the attempt to carry the cause and the cancellation, got %v", refusedErr)
    }

    provider := NewProvider(ProviderConfig{
        Timeout: TimeoutConfig{ConnectTimeout: bound.Of(50 * time.Millisecond)},
        Retry:   RetryConfig{MaxAttempts: bound.Of(5), Backoff: bound.Backoff{Initial: bound.Of(2 * time.Second), Max: bound.Of(2 * time.Second), Factor: 1.0}},
    })

    backoffContext, cancelBackoff := context.WithCancelCause(context.Background())
    go func() {
        time.Sleep(100 * time.Millisecond)
        cancelBackoff(callerCause)
    }()

    _, backoffErr := provider.Open(testRuntimeUnder(backoffContext), newTestParameters("127.0.0.1", "1", "melody_unreachable", "melody", "melody"), &capturingProviderLogger{})
    if false == strings.Contains(fmt.Sprintf("%v", backoffErr), "retry cancelled") || false == errors.Is(backoffErr, callerCause) || false == errors.Is(backoffErr, context.Canceled) {
        t.Fatalf("expected the backoff refusal to carry the cause and the cancellation, got %v", backoffErr)
    }
}

func TestProvider_OpenForMigrationNamesItselfWhenHandedNoRuntime(t *testing.T) {
    _, openErr := NewProvider(ProviderConfig{}).OpenForMigration(nil, bunorm.ConnectionParameters{}, nil)
    if "pgsql.Provider.OpenForMigration" != exception.LogContext(openErr, exception.LogContextOptions{})["door"] {
        t.Fatalf("expected the refusal to name the migration door, got %v", openErr)
    }
}

func TestOptionalDependencies_NilIsTheDefaultAndATypedNilIsRefused(t *testing.T) {
    provider := NewProvider(ProviderConfig{Retry: RetryConfig{MaxAttempts: bound.Of(1)}})
    parameters := newTestParameters("127.0.0.1", "1", "melody_unreachable", "melody", "melody")

    captureStandardErrorOf(t, func() {
        database, openErr := provider.Open(testRuntime(), parameters, nil)
        if nil != database {
            _ = database.Close()
        }

        var refusal *exception.Error
        if true == errors.As(openErr, &refusal) && "pgsql provider logger is a typed nil" == refusal.Message() {
            t.Fatalf("expected an absent logger to reach the dial, got %v", openErr)
        }
    })

    database, openErr := provider.Open(testRuntime(), parameters, (*capturingProviderLogger)(nil))
    if nil != database {
        _ = database.Close()
        t.Fatalf("expected no database for a typed-nil logger")
    }

    var refusal *exception.Error
    if false == errors.As(openErr, &refusal) || "pgsql provider logger is a typed nil" != refusal.Message() || "pgsql.Provider.Open.logger" != refusal.Context()["field"] {
        t.Fatalf("expected the typed-nil refusal naming pgsql.Provider.Open.logger, got %v", openErr)
    }

    migrationDatabase, migrationErr := provider.OpenForMigration(testRuntime(), parameters, (*capturingProviderLogger)(nil))
    if nil != migrationDatabase {
        _ = migrationDatabase.Close()
        t.Fatalf("expected no migration database for a typed-nil logger")
    }

    if false == errors.As(migrationErr, &refusal) || "pgsql.Provider.OpenForMigration.logger" != refusal.Context()["field"] {
        t.Fatalf("expected the typed-nil refusal naming pgsql.Provider.OpenForMigration.logger, got %v", migrationErr)
    }
}

func captureStandardErrorOf(t *testing.T, action func()) {
    t.Helper()

    readEnd, writeEnd, pipeErr := os.Pipe()
    if nil != pipeErr {
        t.Fatalf("pipe: %v", pipeErr)
    }

    savedStandardError := os.Stderr
    logging.CloseEmergencyLogger(context.Background())
    os.Stderr = writeEnd
    _ = logging.EmergencyLogger()
    os.Stderr = savedStandardError

    action()

    logging.CloseEmergencyLogger(context.Background())
    _ = writeEnd.Close()
    _, _ = io.ReadAll(readEnd)
    _ = readEnd.Close()
}

func TestProviderOpen_TheDatabaseCarriesThePgdialectItself(t *testing.T) {
    host := os.Getenv("PGSQL_HOST")
    if "" == host {
        t.Skip("PGSQL_HOST not set; skipping pgsql provider integration test")
    }

    database, openErr := NewProvider(ProviderConfig{Insecure: true, Retry: singleAttemptRetry}).Open(
        testRuntime(),
        newTestParameters(host, os.Getenv("PGSQL_PORT"), os.Getenv("PGSQL_DATABASE"), os.Getenv("PGSQL_USER"), os.Getenv("PGSQL_PASSWORD")),
        nil,
    )
    if nil != openErr {
        t.Fatalf("open: %v", openErr)
    }
    defer database.Close()

    if _, isPgdialect := database.Dialect().(*pgdialect.Dialect); false == isPgdialect {
        t.Fatalf("expected the *pgdialect.Dialect a userland assertion reads, got %T", database.Dialect())
    }

    if "public" != database.Dialect().DefaultSchema() {
        t.Fatalf("expected the default schema public, got %q", database.Dialect().DefaultSchema())
    }
}

func TestProvider_ValidateConnectionParametersRefusesAnEmptyUserAndAnInvalidPort(t *testing.T) {
    provider := NewProvider(ProviderConfig{Insecure: true})

    if validateErr := provider.ValidateConnectionParameters(bunorm.ConnectionParameters{Host: "postgres", Database: "melody", Port: "5432"}); nil == validateErr || "ConnectionParameters.User" != exception.LogContext(validateErr, exception.LogContextOptions{})["field"] {
        t.Fatalf("expected the empty user refused naming the field, got %v", validateErr)
    }

    if validateErr := provider.ValidateConnectionParameters(bunorm.ConnectionParameters{Host: "postgres", Database: "melody", User: "melody", Port: "pg"}); false == errors.Is(validateErr, bunorm.ErrConnectionPortIsInvalid) {
        t.Fatalf("expected the port refused, got %v", validateErr)
    }

    if validateErr := provider.ValidateConnectionParameters(bunorm.ConnectionParameters{Host: "postgres", Database: "melody", User: "melody"}); nil != validateErr {
        t.Fatalf("expected the parameters admitted, got %v", validateErr)
    }

    if _, registryErr := bunorm.NewManagerRegistry([]bunorm.ProviderDefinition{bunorm.ProviderDefinition{Name: "primary", Provider: provider, Parameters: bunorm.ConnectionParameters{Host: "postgres", Database: "melody"}}}, bunorm.ManagerRegistryConfig{Logger: logging.NewNopLogger()}); false == errors.Is(registryErr, bunorm.ErrConnectionParametersRefused) {
        t.Fatalf("expected the registry to refuse the empty user at construction, got %v", registryErr)
    }
}

func TestProviderOpen_RefusesAHostCarryingAPortWithoutFilingItUnreachable(t *testing.T) {
    _, openErr := NewProvider(ProviderConfig{Insecure: true, Retry: singleAttemptRetry}).Open(testRuntime(), newTestParameters("postgres:5432", "", "melody", "melody", ""), nil)
    if false == errors.Is(openErr, bunorm.ErrConnectionHostIsInvalid) || true == errors.Is(openErr, bunorm.ErrDatabaseUnreachable) {
        t.Fatalf("expected the host refused as a configuration error, got %v", openErr)
    }
}

func TestProviderOpen_RefusesANonNumericPortWithoutFilingItUnreachable(t *testing.T) {
    _, openErr := NewProvider(ProviderConfig{Insecure: true, Retry: singleAttemptRetry}).Open(testRuntime(), newTestParameters("postgres", "pg", "melody", "melody", ""), nil)
    if false == errors.Is(openErr, bunorm.ErrConnectionPortIsInvalid) || true == errors.Is(openErr, bunorm.ErrDatabaseUnreachable) {
        t.Fatalf("expected the port refused as a configuration error, got %v", openErr)
    }
}

type liveUnitOfWorkRow struct {
    bun.BaseModel `bun:"table:melody_bunorm_unit_of_work_pgsql"`

    Id   int64  `bun:"id,pk,autoincrement"`
    Name string `bun:"name"`
}

func TestRunInTransaction_ARepositoryThroughExecutorCompletesOnAPoolOfOne(t *testing.T) {
    host := os.Getenv("PGSQL_HOST")
    if "" == host {
        t.Skip("PGSQL_HOST not set; skipping the live unit of work")
    }

    database, openErr := NewProvider(ProviderConfig{Insecure: true, Retry: singleAttemptRetry}).Open(
        testRuntime(),
        newTestParameters(host, os.Getenv("PGSQL_PORT"), os.Getenv("PGSQL_DATABASE"), os.Getenv("PGSQL_USER"), os.Getenv("PGSQL_PASSWORD")),
        nil,
    )
    if nil != openErr {
        t.Fatalf("open: %v", openErr)
    }

    database.SetMaxOpenConns(1)
    t.Cleanup(func() {
        _, _ = database.NewDropTable().Model((*liveUnitOfWorkRow)(nil)).IfExists().Exec(context.Background())
        _ = database.Close()
    })

    if _, createErr := database.NewCreateTable().Model((*liveUnitOfWorkRow)(nil)).IfNotExists().Exec(context.Background()); nil != createErr {
        t.Fatalf("create: %v", createErr)
    }

    ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
    defer cancel()

    insert := func(runtimeInstance containercontract.Runtime, name string) error {
        _, insertErr := bunorm.Executor(runtimeInstance, database).NewInsert().Model(&liveUnitOfWorkRow{Name: name}).Exec(runtimeInstance.Context())

        return insertErr
    }

    count := func(name string) int {
        counted, countErr := database.NewSelect().Model((*liveUnitOfWorkRow)(nil)).Where("name = ?", name).Count(ctx)
        if nil != countErr {
            t.Fatalf("count: %v", countErr)
        }

        return counted
    }

    runErr := bunorm.RunInTransaction(testRuntimeUnder(ctx), database, bunorm.TransactionOptions{}, func(transactionRuntime containercontract.Runtime) error {
        if insertErr := insert(transactionRuntime, "committed"); nil != insertErr {
            return insertErr
        }

        return bunorm.RunInTransaction(transactionRuntime, database, bunorm.TransactionOptions{}, func(nestedRuntime containercontract.Runtime) error {
            return insert(nestedRuntime, "committed")
        })
    })
    if nil != runErr || 2 != count("committed") {
        t.Fatalf("expected both rows committed on one connection, got %d (%v)", count("committed"), runErr)
    }

    unitErr := errors.New("the unit refused")
    failedErr := bunorm.RunInTransaction(testRuntimeUnder(ctx), database, bunorm.TransactionOptions{}, func(transactionRuntime containercontract.Runtime) error {
        if insertErr := insert(transactionRuntime, "failed"); nil != insertErr {
            return insertErr
        }

        return unitErr
    })
    if unitErr != failedErr || 0 != count("failed") {
        t.Fatalf("expected a failed unit to leave no row, got %d (%v)", count("failed"), failedErr)
    }
}

func TestProvider_APostBuildHookThatDropsTheTlsSessionIsRefusedUnlessInsecure(t *testing.T) {
    for _, currentCase := range []struct {
        name      string
        insecure  bool
        tlsConfig *tls.Config
        hook      func(connector *pgdriver.Connector)
        refused   bool
    }{
        {"no session without Insecure", false, nil, func(connector *pgdriver.Connector) { connector.Config().TLSConfig = nil }, true},
        {"no session with Insecure", true, nil, func(connector *pgdriver.Connector) { connector.Config().TLSConfig = nil }, false},
        {"the session kept", false, nil, func(connector *pgdriver.Connector) {}, false},
        {"the hook skips the certificate check", false, nil, func(connector *pgdriver.Connector) { connector.Config().TLSConfig.InsecureSkipVerify = true }, true},
        {
            "the hook skips the check and verifies on its own",
            false,
            nil,
            func(connector *pgdriver.Connector) {
                connector.Config().TLSConfig.InsecureSkipVerify = true
                connector.Config().TLSConfig.VerifyPeerCertificate = func(rawCerts [][]byte, verifiedChains [][]*x509.Certificate) error { return nil }
            },
            false,
        },
        {"a TlsConfig of the application's own that skips the check", false, &tls.Config{InsecureSkipVerify: true}, func(connector *pgdriver.Connector) {}, false},
    } {
        hook := currentCase.hook
        provider := NewProvider(ProviderConfig{
            Insecure:  currentCase.insecure,
            TlsConfig: currentCase.tlsConfig,
            PostBuildHook: func(runtimeInstance containercontract.Runtime, connector *pgdriver.Connector) error {
                hook(connector)

                return nil
            },
            Retry:   singleAttemptRetry,
            Timeout: TimeoutConfig{ConnectTimeout: bound.Of(time.Millisecond)},
        })

        _, openErr := provider.Open(testRuntimeUnder(context.Background()), newTestParameters("203.0.113.1", "5432", "melody", "melody", "melody"), &capturingProviderLogger{})
        if currentCase.refused != errors.Is(openErr, ErrPostBuildHookDroppedTls) {
            t.Fatalf("%s: expected the refusal %v, got %v", currentCase.name, currentCase.refused, openErr)
        }
    }
}

func TestOpenWithRetry_ACancellationAHookAnswersFromItsOwnContextIsTheHooksFailureNotTheCallers(t *testing.T) {
    logger := &capturingProviderLogger{}

    provider := NewProvider(ProviderConfig{
        PostBuildHook: func(runtimeInstance containercontract.Runtime, configuration *pgdriver.Connector) error {
            ownContext, cancelOwn := context.WithCancel(context.Background())
            cancelOwn()

            return fmt.Errorf("the hook's own lookup: %w", ownContext.Err())
        },
        Retry: RetryConfig{MaxAttempts: bound.Of(3)},
    })

    _, openErr := provider.Open(testRuntime(), newTestParameters("203.0.113.1", "5432", "melody", "melody", "melody"), logger)
    if nil == openErr {
        t.Fatal("expected the hook's failure to fail the open")
    }

    if 1 != len(logger.entries) || loggingcontract.LevelError != logger.entries[0].level || "database connection failed with non-transient error" != logger.entries[0].message {
        t.Fatalf("expected one terminal record at error for the hook's failure, got %v", logger.entries)
    }
}

func TestOpenWithRetry_ACancellationDuringTheBackoffRecordsTheCancellationAsItsCause(t *testing.T) {
    logger := &capturingProviderLogger{}

    provider := NewProvider(ProviderConfig{
        Timeout: TimeoutConfig{ConnectTimeout: bound.Of(50 * time.Millisecond)},
        Retry:   RetryConfig{MaxAttempts: bound.Of(5), Backoff: bound.Backoff{Initial: bound.Of(2 * time.Second), Max: bound.Of(2 * time.Second), Factor: 1.0}},
    })

    callerCause := errors.New("the client hung up")
    ctx, cancel := context.WithCancelCause(context.Background())
    go func() {
        time.Sleep(100 * time.Millisecond)
        cancel(callerCause)
    }()

    _, _ = provider.Open(testRuntimeUnder(ctx), newTestParameters("127.0.0.1", "1", "melody_unreachable", "melody", "melody"), logger)

    for _, entry := range logger.entries {
        if "database connection retry cancelled by the caller's context" != entry.message {
            continue
        }

        if false == strings.Contains(fmt.Sprint(entry.context["cause"]), callerCause.Error()) {
            t.Fatalf("expected the record's cause to be the cancellation, got %v", entry.context["cause"])
        }

        if nil == entry.context["lastOpenError"] || nil == entry.context["lastOpenCause"] {
            t.Fatalf("expected the failed open kept under its own names, got %v", entry.context)
        }

        return
    }

    t.Fatalf("expected a record of the cancelled retry, got %v", logger.entries)
}

func probeDatabaseAt(t *testing.T, provider *Provider, address string) *bun.DB {
    t.Helper()

    connector := pgdriver.NewConnector(pgdriver.WithAddr(address), pgdriver.WithUser("melody"), pgdriver.WithTLSConfig(nil))

    sqlDatabase := sql.OpenDB(connector)
    t.Cleanup(func() { _ = sqlDatabase.Close() })

    provider.probeConnectors.Remember(sqlDatabase, connector)

    return bun.NewDB(sqlDatabase, pgdialect.New())
}

func TestProvider_ProbeConnection_AServerThatAcceptsAndNeverAnswersIsCutAtTheContextsBound(t *testing.T) {
    listener, listenErr := net.Listen("tcp", "127.0.0.1:0")
    if nil != listenErr {
        t.Fatalf("listen: %v", listenErr)
    }

    accepted := make(chan net.Conn, 4)
    go func() {
        for {
            connection, acceptErr := listener.Accept()
            if nil != acceptErr {
                return
            }
            accepted <- connection
        }
    }()

    defer func() {
        _ = listener.Close()
        close(accepted)
        for connection := range accepted {
            _ = connection.Close()
        }
    }()

    provider := NewProvider(ProviderConfig{Insecure: true})
    database := probeDatabaseAt(t, provider, listener.Addr().String())

    probeContext, cancelProbe := context.WithTimeout(context.Background(), 100*time.Millisecond)
    defer cancelProbe()

    startedAt := time.Now()
    if probeErr := provider.ProbeConnection(probeContext, database); nil == probeErr {
        t.Fatalf("expected a server that never answers to fail its probe")
    }

    if elapsed := time.Since(startedAt); 2*time.Second < elapsed {
        t.Fatalf("expected the probe cut at its context's bound, it took %s", elapsed)
    }
}

func TestProvider_ProbeConnection_AServerAtItsConnectionCapIsInconclusive(t *testing.T) {
    provider := NewProvider(ProviderConfig{Insecure: true})
    database := probeDatabaseAt(t, provider, listenAsAServerAtItsConnectionCap(t, "53300", "sorry, too many clients already"))

    probeErr := provider.ProbeConnection(context.Background(), database)
    if false == errors.Is(probeErr, bunorm.ErrProbeInconclusive) || "53300" != sqlStateOf(probeErr) {
        t.Fatalf("expected the refusal filed under bunorm.ErrProbeInconclusive with the driver error kept, got %v", probeErr)
    }
}

func TestProvider_ProbeConnection_AnotherRefusalOfTheServerStaysAProbeFailure(t *testing.T) {
    provider := NewProvider(ProviderConfig{Insecure: true})
    database := probeDatabaseAt(t, provider, listenAsAServerAtItsConnectionCap(t, "57P03", "the database system is starting up"))

    probeErr := provider.ProbeConnection(context.Background(), database)
    if nil == probeErr || true == errors.Is(probeErr, bunorm.ErrProbeInconclusive) {
        t.Fatalf("expected a server that cannot take connections yet to fail the probe, got %v", probeErr)
    }
}

func TestProvider_ProbeConnection_AClosedPortFailsTheProbe(t *testing.T) {
    listener, listenErr := net.Listen("tcp", "127.0.0.1:0")
    if nil != listenErr {
        t.Fatalf("listen: %v", listenErr)
    }
    address := listener.Addr().String()
    _ = listener.Close()

    provider := NewProvider(ProviderConfig{Insecure: true})
    database := probeDatabaseAt(t, provider, address)

    probeContext, cancelProbe := context.WithTimeout(context.Background(), time.Second)
    defer cancelProbe()

    if probeErr := provider.ProbeConnection(probeContext, database); nil == probeErr {
        t.Fatalf("expected a closed port to fail its probe")
    }
}

func TestProvider_ProbeConnection_APoolTheProviderDidNotOpenIsRefused(t *testing.T) {
    sqlDatabase := sql.OpenDB(pgdriver.NewConnector(pgdriver.WithAddr("127.0.0.1:1")))
    defer sqlDatabase.Close()

    probeErr := NewProvider(ProviderConfig{Insecure: true}).ProbeConnection(context.Background(), bun.NewDB(sqlDatabase, pgdialect.New()))
    if false == errors.Is(probeErr, bunorm.ErrProbeConnectorNotFound) {
        t.Fatalf("expected ErrProbeConnectorNotFound, got %v", probeErr)
    }
}

func TestProvider_ProbeConnection_ARoleAtItsConnectionLimitIsInconclusiveWhileItsPoolServesOnPgSql(t *testing.T) {
    host := os.Getenv("PGSQL_HOST")
    if "" == host {
        t.Skip("PGSQL_HOST not set; skipping the pgsql probe test")
    }

    provider := NewProvider(ProviderConfig{Insecure: true})
    administration, openErr := provider.Open(testRuntime(), newTestParameters(host, os.Getenv("PGSQL_PORT"), os.Getenv("PGSQL_DATABASE"), os.Getenv("PGSQL_USER"), os.Getenv("PGSQL_PASSWORD")), logging.NewNopLogger())
    if nil != openErr {
        t.Fatalf("open: %v", openErr)
    }
    defer administration.Close()

    role := fmt.Sprintf("melody_probe_cap_%d", time.Now().UnixNano())
    if _, createErr := administration.ExecContext(context.Background(), "CREATE ROLE "+role+" LOGIN PASSWORD 'probe' CONNECTION LIMIT 1"); nil != createErr {
        t.Fatalf("create role: %v", createErr)
    }
    defer administration.ExecContext(context.Background(), "DROP ROLE IF EXISTS "+role)

    database, roleOpenErr := provider.Open(testRuntime(), newTestParameters(host, os.Getenv("PGSQL_PORT"), os.Getenv("PGSQL_DATABASE"), role, "probe"), logging.NewNopLogger())
    if nil != roleOpenErr {
        t.Fatalf("open as the capped role: %v", roleOpenErr)
    }
    defer database.Close()

    database.SetMaxOpenConns(1)
    held, heldErr := database.Conn(context.Background())
    if nil != heldErr {
        t.Fatalf("conn: %v", heldErr)
    }
    defer held.Close()

    probeContext, cancelProbe := context.WithTimeout(context.Background(), 2*time.Second)
    defer cancelProbe()

    if probeErr := provider.ProbeConnection(probeContext, database); false == errors.Is(probeErr, bunorm.ErrProbeInconclusive) || "53300" != sqlStateOf(probeErr) {
        t.Fatalf("expected the role's connection limit answered as an inconclusive probe, got %v", probeErr)
    }

    if _, queryErr := held.ExecContext(context.Background(), "SELECT 1"); nil != queryErr {
        t.Fatalf("expected the pool's connection to serve at the cap, got %v", queryErr)
    }
}

func TestProvider_ProbeConnection_AnOpenPoolIsProbedOutsideItsSaturatedConnectionsOnPgSql(t *testing.T) {
    host := os.Getenv("PGSQL_HOST")
    if "" == host {
        t.Skip("PGSQL_HOST not set; skipping the pgsql probe test")
    }

    provider := NewProvider(ProviderConfig{Insecure: true})
    database, openErr := provider.Open(testRuntime(), newTestParameters(host, os.Getenv("PGSQL_PORT"), os.Getenv("PGSQL_DATABASE"), os.Getenv("PGSQL_USER"), os.Getenv("PGSQL_PASSWORD")), logging.NewNopLogger())
    if nil != openErr {
        t.Fatalf("open: %v", openErr)
    }
    defer database.Close()

    database.SetMaxOpenConns(1)
    held, heldErr := database.Conn(context.Background())
    if nil != heldErr {
        t.Fatalf("conn: %v", heldErr)
    }
    defer held.Close()

    probeContext, cancelProbe := context.WithTimeout(context.Background(), 2*time.Second)
    defer cancelProbe()

    if probeErr := provider.ProbeConnection(probeContext, database); nil != probeErr {
        t.Fatalf("expected the probe answered over a connection of its own, got %v", probeErr)
    }
}
