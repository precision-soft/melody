package audit

import (
    "context"
    "database/sql"
    "database/sql/driver"
    "strings"
    "sync"
    "testing"

    "github.com/precision-soft/melody/integrations/bunorm/v4/encrypt"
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

func (instance *fakeStorage) Save(ctx context.Context, table string, entries []Entry) error {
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

func (instance *recordingStorage) Save(ctx context.Context, table string, entries []Entry) error {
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
}

type widget struct {
    Id       int64  `bun:"id,pk"`
    Name     string `bun:"name"`
    Quantity int    `bun:"quantity"`
}
