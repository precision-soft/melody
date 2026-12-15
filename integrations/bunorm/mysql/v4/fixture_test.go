package mysql

import (
    "context"
    "database/sql"
    "database/sql/driver"
    "errors"
    "encoding/binary"
    "io"
    "net"
    "strings"
    "sync"
    "testing"
    "time"

    "github.com/precision-soft/melody/v4/bound"
    "github.com/precision-soft/melody/v4/container"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    melodyruntime "github.com/precision-soft/melody/v4/container/runtime"
    "github.com/precision-soft/melody/v4/exception"
    lockcontract "github.com/precision-soft/melody/v4/lock/contract"
    "github.com/uptrace/bun"
    "github.com/uptrace/bun/dialect/mysqldialect"
)

func testRuntime() containercontract.Runtime {
    return testRuntimeUnder(context.Background())
}

func testRuntimeUnder(ctx context.Context) containercontract.Runtime {
    return melodyruntime.NewRun(ctx, container.NewContainer(container.ContainerConfig{}).NewScope())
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

type neverOpeningDriver struct{}

func (instance neverOpeningDriver) Open(string) (driver.Conn, error) {
    return nil, errors.New("the test driver never opens")
}

type releaseRecordingConnector struct {
    stallRelease bool

    mutex             sync.Mutex
    connects          int
    closes            int
    releases          int
    releaseContextErr error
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

    if true == strings.Contains(query, "RELEASE_LOCK") {
        if releaseErr := instance.recordRelease(ctx); nil != releaseErr {
            return nil, releaseErr
        }
    }

    return &singleValueRows{value: int64(1)}, nil
}

func (instance *releaseRecordingConnection) ExecContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
    if releaseErr := instance.recordRelease(ctx); nil != releaseErr {
        return nil, releaseErr
    }

    return driver.RowsAffected(0), nil
}

func (instance *releaseRecordingConnection) recordRelease(ctx context.Context) error {
    instance.connector.mutex.Lock()
    instance.connector.releases++
    instance.connector.releaseContextErr = ctx.Err()
    stall := instance.connector.stallRelease
    instance.connector.mutex.Unlock()

    if nil != ctx.Err() {
        return ctx.Err()
    }

    if true == stall {
        <-ctx.Done()

        return ctx.Err()
    }

    return nil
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

    database := bun.NewDB(sql.OpenDB(connector), mysqldialect.New())
    t.Cleanup(func() {
        _ = database.Close()
    })

    return database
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
    return newLockRuntimeWithContext(context.Background())
}

func newMysqlDatabase() *bun.DB {
    return bun.NewDB(sql.OpenDB(fakeConnector{}), mysqldialect.New())
}

func newLockRuntimeWithContext(ctx context.Context) containercontract.Runtime {
    serviceContainer := container.NewContainer(container.ContainerConfig{})
    return melodyruntime.NewRun(ctx, serviceContainer.NewScope())
}

type fakeConnector struct{}

func (instance fakeConnector) Connect(context.Context) (driver.Conn, error) {
    return nil, errors.New("fake connector never connects")
}

func (instance fakeConnector) Driver() driver.Driver {
    return fakeDriver{}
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

func listenAsAServerAtItsConnectionCap(t *testing.T, number uint16, message string) string {
    t.Helper()

    listener, listenErr := net.Listen("tcp", "127.0.0.1:0")
    if nil != listenErr {
        t.Fatalf("listen: %v", listenErr)
    }
    t.Cleanup(func() { _ = listener.Close() })

    payload := []byte{0xff, 0, 0}
    binary.LittleEndian.PutUint16(payload[1:], number)
    payload = append(payload, []byte("#08004"+message)...)
    packet := append([]byte{byte(len(payload)), byte(len(payload) >> 8), byte(len(payload) >> 16), 0}, payload...)

    go func() {
        for {
            accepted, acceptErr := listener.Accept()
            if nil != acceptErr {
                return
            }

            _, _ = accepted.Write(packet)
            _ = accepted.Close()
        }
    }()

    return listener.Addr().String()
}
