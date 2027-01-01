package audit

import (
    "context"
    "database/sql"
    "database/sql/driver"
    "errors"
    "strings"
    "sync"
    "testing"

    "github.com/precision-soft/melody/integrations/bunorm/v4/encrypt"
    "github.com/precision-soft/melody/v4/container"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/container/runtime"
    loggingcontract "github.com/precision-soft/melody/v4/logging/contract"
    "github.com/uptrace/bun"
    "github.com/uptrace/bun/dialect/mysqldialect"
)

type account struct {
    Id          int64                                `bun:"id,pk"`
    Email       string                               `bun:"email"`
    ApiKey      string                               `bun:"api_key" audit:"redact"`
    Password    encrypt.EncryptedString              `bun:"password"`
    LookupEmail encrypt.EncryptedDeterministicString `bun:"lookup_email"`
}

type capturingLogger struct {
    mutex    sync.Mutex
    messages []string
    contexts []loggingcontract.Context
}

func (instance *capturingLogger) Log(level loggingcontract.Level, message string, context loggingcontract.Context) {
}

func (instance *capturingLogger) Debug(message string, context loggingcontract.Context) {}

func (instance *capturingLogger) Info(message string, context loggingcontract.Context) {}

func (instance *capturingLogger) Warning(message string, context loggingcontract.Context) {}

func (instance *capturingLogger) Error(message string, context loggingcontract.Context) {
    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    instance.messages = append(instance.messages, message)
    instance.contexts = append(instance.contexts, context)
}

func (instance *capturingLogger) Emergency(message string, context loggingcontract.Context) {}

func (instance *capturingLogger) Enabled(level loggingcontract.Level) bool {
    return true
}

func (instance *capturingLogger) CauseChainDepth() int {
    return 8
}

func (instance *capturingLogger) count() int {
    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    return len(instance.messages)
}

type countingInsertQueryHook struct {
    queries int
}

func (instance *countingInsertQueryHook) BeforeQuery(ctx context.Context, _ *bun.QueryEvent) context.Context {
    return ctx
}

func (instance *countingInsertQueryHook) AfterQuery(_ context.Context, event *bun.QueryEvent) {
    if true == strings.HasPrefix(event.Query, "INSERT") {
        instance.queries++
    }
}

type fakeLogger struct {
    mutex         sync.Mutex
    errorMessages []string
    errorContexts []loggingcontract.Context
}

func (instance *fakeLogger) Log(level loggingcontract.Level, message string, context loggingcontract.Context) {
}

func (instance *fakeLogger) Debug(message string, context loggingcontract.Context)   {}
func (instance *fakeLogger) Info(message string, context loggingcontract.Context)    {}
func (instance *fakeLogger) Warning(message string, context loggingcontract.Context) {}
func (instance *fakeLogger) Error(message string, context loggingcontract.Context) {
    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    instance.errorMessages = append(instance.errorMessages, message)
    instance.errorContexts = append(instance.errorContexts, context)
}

func (instance *fakeLogger) Emergency(message string, context loggingcontract.Context) {}

func (instance *fakeLogger) Enabled(level loggingcontract.Level) bool {
    return true
}

func (instance *fakeLogger) CauseChainDepth() int {
    return 8
}

type fakeStorage struct {
    saves    []capturedSave
    failWith error
}

func (instance *fakeStorage) Save(runtimeInstance containercontract.Runtime, table string, entries []Entry, options SaveOptions) error {
    if nil != instance.failWith {
        return instance.failWith
    }

    instance.saves = append(instance.saves, capturedSave{table: table, entries: entries})

    return nil
}

func installDefaultAsyncStorageLogger(t *testing.T) *capturingLogger {
    t.Helper()

    logger := &capturingLogger{}
    previous := defaultAuditLogger
    defaultAuditLogger = func() loggingcontract.Logger { return logger }
    t.Cleanup(func() {
        defaultAuditLogger = previous
    })

    return logger
}

func newRecordingStorage() *recordingStorage {
    return &recordingStorage{
        entered: make(chan struct{}),
        release: make(chan struct{}),
    }
}

func newTestDatabase() *bun.DB {
    return bun.NewDB(sql.OpenDB(fakeConnector{}), mysqldialect.New())
}

type parityAccount struct {
    Id     int64  `bun:"id,pk"`
    Email  string `bun:"email"`
    Secret string `bun:"secret"`
}

type product struct {
    Id    int64  `bun:"id,pk"`
    Name  string `bun:"name"`
    Price int    `bun:"price"`
}

type recordingStorage struct {
    mutex   sync.Mutex
    saved   []Entry
    entered chan struct{}
    release chan struct{}
    blocked bool
}

func (instance *recordingStorage) Save(runtimeInstance containercontract.Runtime, table string, entries []Entry, options SaveOptions) error {
    if false == instance.blocked {
        instance.blocked = true
        close(instance.entered)
        <-instance.release
    }

    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    instance.saved = append(instance.saved, entries...)

    return nil
}

func (instance *recordingStorage) count() int {
    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    return len(instance.saved)
}

type scriptedConnector struct {
    database *scriptedDatabase
}

func (instance *scriptedConnector) Connect(context.Context) (driver.Conn, error) {
    return &scriptedConnection{database: instance.database}, nil
}

func (instance *scriptedConnector) Driver() driver.Driver {
    return scriptedDriver{}
}

type scriptedDatabase struct {
    row        *auditedAccount
    rowColumns []string
    rowValues  []driver.Value
    statements []string
    commitErr  error
    execErr    func(query string) error
    begins     int
    commits    int
    insertId   int64
}

type widget struct {
    Id       int64  `bun:"id,pk"`
    Name     string `bun:"name"`
    Quantity int    `bun:"quantity"`
}

func auditTestContainer() containercontract.Container {
    return container.NewContainer(container.ContainerConfig{})
}

func auditTestRuntime(ctx context.Context) containercontract.Runtime {
    return runtime.NewRun(ctx, container.NewContainer(container.ContainerConfig{}).NewScope())
}

type capturedSave struct {
    table   string
    entries []Entry
}

type fakeConnector struct{}

func (instance fakeConnector) Connect(context.Context) (driver.Conn, error) {
    return nil, errors.New("fake connector never connects")
}

func (instance fakeConnector) Driver() driver.Driver {
    return fakeDriver{}
}

type auditedAccount struct {
    bun.BaseModel `bun:"table:audited_account"`

    Id      int64  `bun:"id,pk"`
    Name    string `bun:"name"`
    Email   string `bun:"email"`
    Balance int64  `bun:"balance"`
}

type scriptedDriver struct{}

func (instance scriptedDriver) Open(string) (driver.Conn, error) {
    return nil, errors.New("scripted driver opens only through its connector")
}

type scriptedConnection struct {
    database *scriptedDatabase
}

func (instance *scriptedConnection) Prepare(string) (driver.Stmt, error) {
    return nil, errors.New("scripted connection prepares no statements")
}

func (instance *scriptedConnection) Close() error {
    return nil
}

func (instance *scriptedConnection) Begin() (driver.Tx, error) {
    return instance.BeginTx(context.Background(), driver.TxOptions{})
}

func (instance *scriptedConnection) BeginTx(context.Context, driver.TxOptions) (driver.Tx, error) {
    instance.database.begins++

    return scriptedTransaction{database: instance.database}, nil
}

func (instance *scriptedConnection) QueryContext(_ context.Context, query string, _ []driver.NamedValue) (driver.Rows, error) {
    if true == strings.Contains(query, "version()") {
        return &scriptedRows{columns: []string{"version"}, values: [][]driver.Value{{"8.0.0"}}}, nil
    }

    instance.database.statements = append(instance.database.statements, query)

    if nil != instance.database.rowColumns {
        return &scriptedRows{columns: instance.database.rowColumns, values: [][]driver.Value{instance.database.rowValues}}, nil
    }

    if nil == instance.database.row {
        return &scriptedRows{columns: auditedAccountColumnList}, nil
    }

    row := instance.database.row

    return &scriptedRows{
        columns: auditedAccountColumnList,
        values:  [][]driver.Value{{row.Id, row.Name, row.Email, row.Balance}},
    }, nil
}

func (instance *scriptedConnection) ExecContext(_ context.Context, query string, _ []driver.NamedValue) (driver.Result, error) {
    instance.database.statements = append(instance.database.statements, query)

    if nil != instance.database.execErr {
        if execErr := instance.database.execErr(query); nil != execErr {
            return nil, execErr
        }
    }

    if true == strings.HasPrefix(strings.ToUpper(strings.TrimSpace(query)), "DELETE") {
        affected := int64(0)
        if nil != instance.database.row {
            affected = 1
        }

        instance.database.row = nil

        return scriptedResult{affected: affected}, nil
    }

    return scriptedResult{affected: 1, insertId: instance.database.insertId}, nil
}
