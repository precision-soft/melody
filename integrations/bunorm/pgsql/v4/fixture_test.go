package pgsql

import (
    "context"
    "database/sql"
    "database/sql/driver"
    "errors"
    "encoding/binary"
    "io"
    "net"
    "os"
    "reflect"
    "strings"
    "sync"
    "testing"
    "time"

    "github.com/precision-soft/melody/v4/bound"
    melodyconfig "github.com/precision-soft/melody/v4/config"
    "github.com/precision-soft/melody/v4/container"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/container/runtime"
    melodyruntime "github.com/precision-soft/melody/v4/container/runtime"
    "github.com/precision-soft/melody/v4/exception"
    lockcontract "github.com/precision-soft/melody/v4/lock/contract"
    "github.com/uptrace/bun"
    "github.com/uptrace/bun/dialect/pgdialect"
    "github.com/uptrace/bun/driver/pgdriver"
)

func testRuntime() containercontract.Runtime {
    return testRuntimeUnder(context.Background())
}

func testRuntimeUnder(ctx context.Context) containercontract.Runtime {
    return melodyruntime.NewRun(ctx, container.NewContainer(container.ContainerConfig{}).NewScope())
}

type neverConnectingConnector struct{}

func (instance neverConnectingConnector) Connect(context.Context) (driver.Conn, error) {
    return nil, errors.New("the test connector never connects")
}

func (instance neverConnectingConnector) Driver() driver.Driver {
    return neverOpeningDriver{}
}

type neverOpeningDriver struct{}

func (instance neverOpeningDriver) Open(string) (driver.Conn, error) {
    return nil, errors.New("the test driver never opens")
}

func newUndialedDatabase() *bun.DB {
    return bun.NewDB(sql.OpenDB(neverConnectingConnector{}), pgdialect.New())
}

type spyServiceRegistrar struct {
    names []string
}

func (instance *spyServiceRegistrar) Environment() string {
    return melodyconfig.EnvironmentDevelopment
}

func (instance *spyServiceRegistrar) RegisterService(serviceName string, provider any, options containercontract.RegisterOptions) {
    instance.names = append(instance.names, serviceName)
}

func (instance *spyServiceRegistrar) Register(serviceName string, provider any, options containercontract.RegisterOptions) error {
    instance.RegisterService(serviceName, provider, options)

    return nil
}

func (instance *spyServiceRegistrar) MustRegister(serviceName string, provider any, options containercontract.RegisterOptions) {
    instance.RegisterService(serviceName, provider, options)
}

type scopelessRuntime struct {
    containercontract.Runtime
}

type absentScope struct {
    containercontract.Scope
}

func (instance scopelessRuntime) Scope() containercontract.Scope {
    var scope *absentScope

    return scope
}

var singleAttemptRetry = RetryConfig{MaxAttempts: bound.Of(1)}

func expectErrorNamingField(t *testing.T, err error, field string) {
    t.Helper()

    if nil == err {
        t.Fatalf("expected a refusal naming %s, got none", field)
    }

    if field != exception.LogContext(err, exception.LogContextOptions{})["field"] {
        t.Fatalf("expected the refusal to name %s, got %v: %v", field, exception.LogContext(err, exception.LogContextOptions{}), err)
    }
}

func expectPanicNamingField(t *testing.T, field string, callback func()) {
    t.Helper()

    defer func() {
        t.Helper()

        recoveredErr, isError := recover().(error)
        if false == isError {
            t.Fatalf("expected a refusal naming %s, got no error panic", field)
        }

        expectErrorNamingField(t, recoveredErr, field)
    }()

    callback()
}

type releaseRecordingConnector struct {
    stallRelease bool
    acquireFails bool

    mutex              sync.Mutex
    connects           int
    closes             int
    releases           int
    releaseContextErr  error
    unlockAnswersFalse bool
}

func (instance *releaseRecordingConnector) Connect(context.Context) (driver.Conn, error) {
    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    instance.connects++

    return &releaseRecordingConnection{connector: instance}, nil
}

func (instance *releaseRecordingConnector) Driver() driver.Driver {
    return neverOpeningDriver{}
}

func (instance *releaseRecordingConnector) counts() (int, int, int) {
    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    return instance.connects, instance.closes, instance.releases
}

type releaseRecordingConnection struct {
    connector *releaseRecordingConnector
}

func (instance *releaseRecordingConnection) Prepare(string) (driver.Stmt, error) {
    return nil, errors.New("the release recording connection prepares nothing")
}

func (instance *releaseRecordingConnection) Close() error {
    instance.connector.mutex.Lock()
    defer instance.connector.mutex.Unlock()

    instance.connector.closes++

    return nil
}

func (instance *releaseRecordingConnection) Begin() (driver.Tx, error) {
    return nil, errors.New("the release recording connection opens no transaction")
}

func (instance *releaseRecordingConnection) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
    if true == strings.Contains(query, "version()") {
        return &singleValueRows{value: "8.0.36"}, nil
    }

    if true == instance.connector.acquireFails && true == strings.Contains(query, "pg_try_advisory_lock") {
        return nil, errors.New("the acquire's answer was lost")
    }

    if false == strings.Contains(query, "pg_advisory_unlock") {
        return &singleValueRows{value: true}, nil
    }

    instance.connector.mutex.Lock()
    instance.connector.releases++
    instance.connector.releaseContextErr = ctx.Err()
    stall := instance.connector.stallRelease
    released := false == instance.connector.unlockAnswersFalse
    instance.connector.mutex.Unlock()

    if nil != ctx.Err() {
        return nil, ctx.Err()
    }

    if true == stall {
        <-ctx.Done()

        return nil, ctx.Err()
    }

    return &singleValueRows{value: released}, nil
}

func (instance *releaseRecordingConnection) ExecContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
    return driver.RowsAffected(0), nil
}

type singleValueRows struct {
    value    driver.Value
    consumed bool
}

func (instance *singleValueRows) Columns() []string {
    return []string{"value"}
}

func (instance *singleValueRows) Close() error {
    return nil
}

func (instance *singleValueRows) Next(destination []driver.Value) error {
    if true == instance.consumed {
        return io.EOF
    }

    instance.consumed = true
    destination[0] = instance.value

    return nil
}

func newReleaseRecordingDatabase(t *testing.T, connector *releaseRecordingConnector) *bun.DB {
    t.Helper()

    database := bun.NewDB(sql.OpenDB(connector), pgdialect.New())
    t.Cleanup(func() {
        _ = database.Close()
    })

    return database
}

func (instance *spyServiceRegistrar) ReservePhaseService(serviceName string, kind containercontract.Kind) error {
    return nil
}

func (instance *spyServiceRegistrar) ReservePhaseServiceType(serviceName string, serviceType reflect.Type) error {
    return nil
}

func mustCreateLock(lock lockcontract.Lock, createErr error) lockcontract.Lock {
    if nil != createErr {
        panic(createErr)
    }

    return lock
}

func assertReturnsOnACyclicChain(t *testing.T, callback func()) {
    t.Helper()

    done := make(chan struct{})
    go func() {
        defer close(done)
        callback()
    }()

    select {
    case <-done:
    case <-time.After(5 * time.Second):
        t.Fatal("expected the call to return on an error chain that reaches itself")
    }
}

func newCyclicChainError() *cyclicChainError {
    first := &cyclicChainError{}
    first.next = &cyclicChainError{next: first}

    return first
}

func newLockRuntime() containercontract.Runtime {
    serviceContainer := container.NewContainer(container.ContainerConfig{})

    return runtime.NewRun(context.Background(), serviceContainer.NewScope())
}

func pgLockDatabase(t *testing.T) *bun.DB {
    t.Helper()

    dsn := os.Getenv("POSTGRES_DSN")
    if "" == dsn {
        t.Skip("POSTGRES_DSN not set; skipping pgsql lock integration test")
    }

    sqldb := sql.OpenDB(pgdriver.NewConnector(pgdriver.WithDSN(dsn)))
    t.Cleanup(func() {
        sqldb.Close()
    })

    return bun.NewDB(sqldb, pgdialect.New())
}

type cyclicChainError struct {
    next error
}

func (instance *cyclicChainError) Error() string {
    return "cyclic link"
}

func (instance *cyclicChainError) Unwrap() error {
    return instance.next
}

func listenAsAServerAtItsConnectionCap(t *testing.T, sqlState string, message string) string {
    t.Helper()

    listener, listenErr := net.Listen("tcp", "127.0.0.1:0")
    if nil != listenErr {
        t.Fatalf("listen: %v", listenErr)
    }
    t.Cleanup(func() { _ = listener.Close() })

    fields := []byte("SFATAL\x00VFATAL\x00C" + sqlState + "\x00M" + message + "\x00\x00")
    response := []byte{'E', 0, 0, 0, 0}
    binary.BigEndian.PutUint32(response[1:], uint32(4+len(fields)))
    response = append(response, fields...)

    go func() {
        for {
            accepted, acceptErr := listener.Accept()
            if nil != acceptErr {
                return
            }

            length := make([]byte, 4)
            if _, readErr := io.ReadFull(accepted, length); nil == readErr {
                _, _ = io.CopyN(io.Discard, accepted, int64(binary.BigEndian.Uint32(length))-4)
                _, _ = accepted.Write(response)
            }
            _ = accepted.Close()
        }
    }()

    return listener.Addr().String()
}
