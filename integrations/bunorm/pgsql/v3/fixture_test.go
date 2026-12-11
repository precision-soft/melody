package pgsql

import (
    "context"
    "database/sql"
    "database/sql/driver"
    "errors"
    "io"
    "strings"
    "sync"
    "testing"

    containercontract "github.com/precision-soft/melody/v3/container/contract"
    "github.com/uptrace/bun"
    "github.com/uptrace/bun/dialect/pgdialect"
)

/* the shared material of this package's tests. A connector that never connects is what lets the registration tests hand the locker a real *bun.DB without a server: the doors under test decide what to register, and none of them issues a query, so a handle that would fail on the first one is the honest double. */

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

/* spyServiceRegistrar records the names a registration door claims, which is the whole observable of both doors: what they register, and under which name. It satisfies the module's registrar contract as well as this package's narrower one, so one double serves both tests. */
type spyServiceRegistrar struct {
    names []string
}

func (instance *spyServiceRegistrar) RegisterService(serviceName string, provider any, options ...containercontract.RegisterOption) {
    instance.names = append(instance.names, serviceName)
}

func (instance *spyServiceRegistrar) Register(serviceName string, provider any, options ...containercontract.RegisterOption) error {
    instance.RegisterService(serviceName, provider, options...)

    return nil
}

func (instance *spyServiceRegistrar) MustRegister(serviceName string, provider any, options ...containercontract.RegisterOption) {
    instance.RegisterService(serviceName, provider, options...)
}

/* orphanRecordingConnector fails every pg_try_advisory_lock, as a round trip whose answer was lost, and records the unlock statements run after it and the sessions database/sql ends. */
type orphanRecordingConnector struct {
    unlockFails bool

    mutex            sync.Mutex
    closes           int
    unlockStatements []string
}

func (instance *orphanRecordingConnector) Connect(context.Context) (driver.Conn, error) {
    return &orphanRecordingConnection{connector: instance}, nil
}

func (instance *orphanRecordingConnector) Driver() driver.Driver {
    return neverOpeningDriver{}
}

func (instance *orphanRecordingConnector) recorded() (int, []string) {
    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    return instance.closes, append([]string(nil), instance.unlockStatements...)
}

func (instance *orphanRecordingConnector) recordUnlock(query string) bool {
    if false == strings.Contains(query, "pg_advisory_unlock") {
        return false
    }

    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    instance.unlockStatements = append(instance.unlockStatements, query)

    return true
}

type orphanRecordingConnection struct {
    connector *orphanRecordingConnector
}

func (instance *orphanRecordingConnection) Prepare(string) (driver.Stmt, error) {
    return nil, errors.New("the orphan recording connection prepares nothing")
}

func (instance *orphanRecordingConnection) Close() error {
    instance.connector.mutex.Lock()
    defer instance.connector.mutex.Unlock()

    instance.connector.closes++

    return nil
}

func (instance *orphanRecordingConnection) Begin() (driver.Tx, error) {
    return nil, errors.New("the orphan recording connection opens no transaction")
}

func (instance *orphanRecordingConnection) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
    if true == strings.Contains(query, "pg_try_advisory_lock") {
        return nil, errors.New("the acquire's answer was lost")
    }

    if true == instance.connector.recordUnlock(query) && true == instance.connector.unlockFails {
        return nil, errors.New("the unlock statement could not be run")
    }

    return &singleValueRows{value: false}, nil
}

func (instance *orphanRecordingConnection) ExecContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
    instance.connector.recordUnlock(query)

    return driver.RowsAffected(1), nil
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

func newOrphanRecordingDatabase(t *testing.T, connector *orphanRecordingConnector) *bun.DB {
    t.Helper()

    database := bun.NewDB(sql.OpenDB(connector), pgdialect.New())
    t.Cleanup(func() {
        _ = database.Close()
    })

    return database
}
