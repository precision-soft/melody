package bunorm

import (
    "context"
    "database/sql"
    "database/sql/driver"
    "errors"
    "sync"
    "testing"
    "time"

    "github.com/precision-soft/melody/v4/container"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    melodyruntime "github.com/precision-soft/melody/v4/container/runtime"
    "github.com/precision-soft/melody/v4/exception"
    loggingcontract "github.com/precision-soft/melody/v4/logging/contract"
    "github.com/uptrace/bun"
    "github.com/uptrace/bun/dialect"
    "github.com/uptrace/bun/dialect/feature"
    "github.com/uptrace/bun/dialect/mysqldialect"
    "github.com/uptrace/bun/schema"
)

func testRuntime() containercontract.Runtime {
    return testRuntimeUnder(context.Background())
}

func testRuntimeUnder(ctx context.Context) containercontract.Runtime {
    return melodyruntime.NewRun(ctx, container.NewContainer(container.ContainerConfig{}).NewScope())
}

var testConnectionParameters = ConnectionParameters{Host: "127.0.0.1", Database: "melody"}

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

type capturingDiagnosticLogger struct {
    mutex   sync.Mutex
    records []capturedDiagnosticRecord
}

type capturedDiagnosticRecord struct {
    level   loggingcontract.Level
    message string
    context loggingcontract.Context
}

func (instance *capturingDiagnosticLogger) Log(level loggingcontract.Level, message string, context loggingcontract.Context) {
    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    instance.records = append(instance.records, capturedDiagnosticRecord{level: level, message: message, context: context})
}

func (instance *capturingDiagnosticLogger) Debug(message string, context loggingcontract.Context) {
    instance.Log(loggingcontract.LevelDebug, message, context)
}

func (instance *capturingDiagnosticLogger) Info(message string, context loggingcontract.Context) {
    instance.Log(loggingcontract.LevelInfo, message, context)
}

func (instance *capturingDiagnosticLogger) Warning(message string, context loggingcontract.Context) {
    instance.Log(loggingcontract.LevelWarning, message, context)
}

func (instance *capturingDiagnosticLogger) Error(message string, context loggingcontract.Context) {
    instance.Log(loggingcontract.LevelError, message, context)
}

func (instance *capturingDiagnosticLogger) Emergency(message string, context loggingcontract.Context) {
    instance.Log(loggingcontract.LevelEmergency, message, context)
}

func (instance *capturingDiagnosticLogger) Enabled(level loggingcontract.Level) bool {
    return true
}

func (instance *capturingDiagnosticLogger) CauseChainDepth() int {
    return 8
}

func (instance *capturingDiagnosticLogger) captured() []capturedDiagnosticRecord {
    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    return append([]capturedDiagnosticRecord{}, instance.records...)
}

type delayedDiagnosticProvider struct {
    entered chan struct{}
    resume  chan struct{}
}

func (instance *delayedDiagnosticProvider) Open(runtimeInstance containercontract.Runtime, parameters ConnectionParameters, logger loggingcontract.Logger) (*bun.DB, error) {
    RouteDiagnostics(logger)
    close(instance.entered)
    <-instance.resume
    RouteDiagnostics(logger)

    return nil, errors.New("delayed open refused")
}

func (instance *delayedDiagnosticProvider) OpenForMigration(runtimeInstance containercontract.Runtime, parameters ConnectionParameters, logger loggingcontract.Logger) (*bun.DB, error) {
    return instance.Open(runtimeInstance, parameters, logger)
}

type routingProvider struct{}

func (instance *routingProvider) Open(runtimeInstance containercontract.Runtime, parameters ConnectionParameters, logger loggingcontract.Logger) (*bun.DB, error) {
    RouteDiagnostics(logger)

    database, _ := newCloseRaceDatabase()

    return database, nil
}

func (instance *routingProvider) OpenForMigration(runtimeInstance containercontract.Runtime, parameters ConnectionParameters, logger loggingcontract.Logger) (*bun.DB, error) {
    return instance.Open(runtimeInstance, parameters, logger)
}

type errorOnlyLogger struct {
    capturingDiagnosticLogger
}

func (instance *errorOnlyLogger) Enabled(level loggingcontract.Level) bool {
    return loggingcontract.LevelError == level
}

type recordingTransactionJournal struct {
    mutex       sync.Mutex
    events      []string
    options     []driver.TxOptions
    beginErr    error
    commitErr   error
    rollbackErr error
}

func (instance *recordingTransactionJournal) record(event string) {
    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    instance.events = append(instance.events, event)
}

func (instance *recordingTransactionJournal) recorded() []string {
    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    return append([]string(nil), instance.events...)
}

type recordingTransactionConnector struct {
    journal *recordingTransactionJournal
}

func (instance *recordingTransactionConnector) Connect(context.Context) (driver.Conn, error) {
    return &recordingTransactionConnection{journal: instance.journal}, nil
}

func (instance *recordingTransactionConnector) Driver() driver.Driver {
    return recordingTransactionDriver{}
}

type recordingTransactionDriver struct{}

func (instance recordingTransactionDriver) Open(string) (driver.Conn, error) {
    return nil, errors.New("the recording driver opens only through its connector")
}

type recordingTransactionConnection struct {
    journal *recordingTransactionJournal
}

func (instance *recordingTransactionConnection) Prepare(string) (driver.Stmt, error) {
    return nil, errors.New("the recording connection prepares no statements")
}

func (instance *recordingTransactionConnection) Close() error {
    return nil
}

func (instance *recordingTransactionConnection) Begin() (driver.Tx, error) {
    return instance.BeginTx(context.Background(), driver.TxOptions{})
}

func (instance *recordingTransactionConnection) BeginTx(_ context.Context, options driver.TxOptions) (driver.Tx, error) {
    if nil != instance.journal.beginErr {
        return nil, instance.journal.beginErr
    }

    instance.journal.mutex.Lock()
    instance.journal.options = append(instance.journal.options, options)
    instance.journal.mutex.Unlock()

    instance.journal.record("begin")

    return &recordingTransaction{journal: instance.journal}, nil
}

func (instance *recordingTransactionConnection) QueryContext(_ context.Context, query string, _ []driver.NamedValue) (driver.Rows, error) {
    return nil, errors.New("the recording connection answers no query: " + query)
}

func (instance *recordingTransactionConnection) ExecContext(_ context.Context, query string, _ []driver.NamedValue) (driver.Result, error) {
    instance.journal.record("exec " + query)

    return driver.RowsAffected(1), nil
}

type recordingTransaction struct {
    journal *recordingTransactionJournal
}

func (instance *recordingTransaction) Commit() error {
    if nil != instance.journal.commitErr {
        instance.journal.record("commit refused")

        return instance.journal.commitErr
    }

    instance.journal.record("commit")

    return nil
}

func (instance *recordingTransaction) Rollback() error {
    instance.journal.record("rollback")

    return instance.journal.rollbackErr
}

func newRecordingTransactionDatabase() (*bun.DB, *recordingTransactionJournal) {
    journal := &recordingTransactionJournal{}

    return bun.NewDB(sql.OpenDB(&recordingTransactionConnector{journal: journal}), mysqldialect.New()), journal
}

type countingQueryHook struct {
    mutex   sync.Mutex
    queries []string
}

func (instance *countingQueryHook) BeforeQuery(ctx context.Context, event *bun.QueryEvent) context.Context {
    return ctx
}

func (instance *countingQueryHook) AfterQuery(_ context.Context, event *bun.QueryEvent) {
    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    instance.queries = append(instance.queries, event.Query)
}

func (instance *countingQueryHook) seen() []string {
    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    return append([]string(nil), instance.queries...)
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

type blockingCloseConnector struct {
    closeEntered chan struct{}
    releaseClose chan struct{}
    closeOnce    sync.Once
}

func (instance *blockingCloseConnector) Connect(ctx context.Context) (driver.Conn, error) {
    return nil, errors.New("connect is not supported by the blocking-close connector")
}

func (instance *blockingCloseConnector) Driver() driver.Driver {
    return &closeRaceDriver{}
}

func (instance *blockingCloseConnector) Close() error {
    instance.closeOnce.Do(
        func() {
            close(instance.closeEntered)
        },
    )

    <-instance.releaseClose

    return nil
}

type fakeLogger struct{}

func (instance *fakeLogger) Log(level loggingcontract.Level, message string, context loggingcontract.Context) {
}

func (instance *fakeLogger) Debug(message string, context loggingcontract.Context) {
}

func (instance *fakeLogger) Info(message string, context loggingcontract.Context) {
}

func (instance *fakeLogger) Warning(message string, context loggingcontract.Context) {
}

func (instance *fakeLogger) Error(message string, context loggingcontract.Context) {
}

func (instance *fakeLogger) Emergency(message string, context loggingcontract.Context) {
}

func (instance *fakeLogger) Enabled(level loggingcontract.Level) bool {
    return true
}

func (instance *fakeLogger) CauseChainDepth() int {
    return 8
}

type fakeProvider struct {
    openCount int
}

func (instance *fakeProvider) ProbeConnection(ctx context.Context, database *bun.DB) error {
    return database.PingContext(ctx)
}

func (instance *fakeProvider) Open(runtimeInstance containercontract.Runtime, parameters ConnectionParameters, logger loggingcontract.Logger) (*bun.DB, error) {
    instance.openCount = instance.openCount + 1

    /* a real stub database: the registry refuses a provider answering neither a database nor an error */
    database, _ := newCloseRaceDatabase()

    return database, nil
}

func (instance *fakeProvider) OpenForMigration(runtimeInstance containercontract.Runtime, parameters ConnectionParameters, logger loggingcontract.Logger) (*bun.DB, error) {
    return instance.Open(runtimeInstance, parameters, logger)
}

func newBlockingCloseDatabase() (*bun.DB, chan struct{}, chan struct{}) {
    closeEntered := make(chan struct{})
    releaseClose := make(chan struct{})

    connector := &blockingCloseConnector{closeEntered: closeEntered, releaseClose: releaseClose}

    return bun.NewDB(sql.OpenDB(connector), newCloseRaceDialect()), closeEntered, releaseClose
}

func newCloseRaceDatabase() (*bun.DB, chan struct{}) {
    closeSignal := make(chan struct{})
    connector := &closeRaceConnector{closeSignal: closeSignal}

    return bun.NewDB(sql.OpenDB(connector), newCloseRaceDialect()), closeSignal
}

func newCloseRaceDialect() *closeRaceDialect {
    instance := &closeRaceDialect{}
    instance.tables = schema.NewTables(instance)

    return instance
}

func newCyclicChainError() *cyclicChainError {
    first := &cyclicChainError{}
    first.next = &cyclicChainError{next: first}

    return first
}

func newFailClosingDatabase(closeErr error) *bun.DB {
    return bun.NewDB(sql.OpenDB(&failClosingConnector{closeErr: closeErr}), newCloseRaceDialect())
}

type sharedPoolProvider struct {
    database *bun.DB
}

func (instance *sharedPoolProvider) ProbeConnection(ctx context.Context, database *bun.DB) error {
    return database.PingContext(ctx)
}

func (instance *sharedPoolProvider) Open(runtimeInstance containercontract.Runtime, parameters ConnectionParameters, logger loggingcontract.Logger) (*bun.DB, error) {
    return instance.database, nil
}

func (instance *sharedPoolProvider) OpenForMigration(runtimeInstance containercontract.Runtime, parameters ConnectionParameters, logger loggingcontract.Logger) (*bun.DB, error) {
    return instance.database, nil
}

type sliceCarryingLogger struct {
    records []string
}

func (instance sliceCarryingLogger) Log(level loggingcontract.Level, message string, context loggingcontract.Context) {
}

func (instance sliceCarryingLogger) Debug(message string, context loggingcontract.Context)     {}
func (instance sliceCarryingLogger) Info(message string, context loggingcontract.Context)      {}
func (instance sliceCarryingLogger) Warning(message string, context loggingcontract.Context)   {}
func (instance sliceCarryingLogger) Error(message string, context loggingcontract.Context)     {}
func (instance sliceCarryingLogger) Emergency(message string, context loggingcontract.Context) {}

func (instance sliceCarryingLogger) Enabled(level loggingcontract.Level) bool {
    return true
}

func (instance sliceCarryingLogger) CauseChainDepth() int {
    return 8
}

type closeRaceDialect struct {
    schema.BaseDialect

    tables *schema.Tables
}

func (instance *closeRaceDialect) Init(database *sql.DB) {
}

func (instance *closeRaceDialect) Name() dialect.Name {
    return dialect.SQLite
}

func (instance *closeRaceDialect) Features() feature.Feature {
    return 0
}

func (instance *closeRaceDialect) Tables() *schema.Tables {
    return instance.tables
}

func (instance *closeRaceDialect) OnTable(table *schema.Table) {
}

func (instance *closeRaceDialect) IdentQuote() byte {
    return '"'
}

func (instance *closeRaceDialect) AppendSequence(b []byte, table *schema.Table, field *schema.Field) []byte {
    return b
}

func (instance *closeRaceDialect) DefaultVarcharLen() int {
    return 0
}

func (instance *closeRaceDialect) DefaultSchema() string {
    return "main"
}

type closeRaceConnector struct {
    closeSignal chan struct{}
    closeOnce   sync.Once
}

func (instance *closeRaceConnector) Connect(ctx context.Context) (driver.Conn, error) {
    return nil, errors.New("connect is not supported by the close-race connector")
}

func (instance *closeRaceConnector) Driver() driver.Driver {
    return &closeRaceDriver{}
}

func (instance *closeRaceConnector) Close() error {
    instance.closeOnce.Do(
        func() {
            close(instance.closeSignal)
        },
    )

    return nil
}

type closeRaceDriver struct{}

func (instance *closeRaceDriver) Open(name string) (driver.Conn, error) {
    return nil, errors.New("open by data source name is not supported by the close-race driver")
}

type failClosingConnector struct {
    closeErr error
}

func (instance *failClosingConnector) Connect(ctx context.Context) (driver.Conn, error) {
    return nil, errors.New("connect is not supported by the fail-closing connector")
}

func (instance *failClosingConnector) Driver() driver.Driver {
    return &closeRaceDriver{}
}

func (instance *failClosingConnector) Close() error {
    return instance.closeErr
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
