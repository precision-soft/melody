package outbox

import (
    "bytes"
    "context"
    "database/sql"
    "database/sql/driver"
    "errors"
    "fmt"
    "io"
    "os"
    "strings"
    "sync"
    "testing"
    "time"

    melodycli "github.com/precision-soft/melody/v4/cli"
    clicontract "github.com/precision-soft/melody/v4/cli/contract"
    "github.com/precision-soft/melody/v4/clock"
    clockcontract "github.com/precision-soft/melody/v4/clock/contract"
    "github.com/precision-soft/melody/v4/config"
    configcontract "github.com/precision-soft/melody/v4/config/contract"
    "github.com/precision-soft/melody/v4/container"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/container/runtime"
    "github.com/precision-soft/melody/v4/exception"
    lockcontract "github.com/precision-soft/melody/v4/lock/contract"
    "github.com/precision-soft/melody/v4/messagebus"
    messagebuscontract "github.com/precision-soft/melody/v4/messagebus/contract"
    bun "github.com/uptrace/bun"
    "github.com/uptrace/bun/dialect"
    "github.com/uptrace/bun/dialect/mysqldialect"
    "github.com/uptrace/bun/dialect/pgdialect"
    "github.com/uptrace/bun/driver/pgdriver"
    "github.com/uptrace/bun/schema"
)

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

func mustCreateLock(lock lockcontract.Lock, createErr error) lockcontract.Lock {
    if nil != createErr {
        panic(createErr)
    }

    return lock
}

func outboxTestRuntime(ctx context.Context) containercontract.Runtime {
    return runtime.NewRun(ctx, container.NewContainer(container.ContainerConfig{}).NewScope())
}

type namespaceEnvironmentSource struct {
    namespace string
}

func (instance *namespaceEnvironmentSource) Load(ctx context.Context) (map[string]string, error) {
    return map[string]string{config.NamespaceKey: instance.namespace}, nil
}

func runtimeWithNamespace(t *testing.T, namespace string) containercontract.Runtime {
    t.Helper()

    serviceContainer := container.NewContainer(container.ContainerConfig{})
    serviceContainer.MustRegister(
        config.ServiceConfig,
        func(resolver containercontract.Resolver) (configcontract.Configuration, error) {
            environment, environmentErr := config.NewEnvironment(context.Background(), &namespaceEnvironmentSource{namespace: namespace})
            if nil != environmentErr {
                return nil, environmentErr
            }

            return config.NewConfiguration(environment, t.TempDir(), config.ConfigurationConfig{})
        },
        container.RegisterOptions{},
    )

    return runtime.NewRun(context.Background(), serviceContainer.NewScope())
}

type recordingConnector struct {
    mutex             sync.Mutex
    statements        []string
    claimIndexMissing bool
    claimIndexStale   bool
    /* createIndexFails fails every CREATE INDEX; concurrentCreation then has another instance's index in place */
    createIndexFails   bool
    concurrentCreation bool
    /* insertError fails every INSERT with the database's text; tableColumns answers the column read, none for a table that does not exist */
    insertError  string
    tableColumns []string
}

func (instance *recordingConnector) Connect(context.Context) (driver.Conn, error) {
    return &recordingConnection{connector: instance}, nil
}

func (instance *recordingConnector) Driver() driver.Driver {
    return recordingDriver{}
}

func (instance *recordingConnector) executed() []string {
    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    return append([]string(nil), instance.statements...)
}

type recordingDriver struct{}

func (instance recordingDriver) Open(string) (driver.Conn, error) {
    return nil, driver.ErrSkip
}

type recordingConnection struct {
    connector *recordingConnector
}

func (instance *recordingConnection) Prepare(string) (driver.Stmt, error) {
    return nil, driver.ErrSkip
}

func (instance *recordingConnection) Close() error {
    return nil
}

func (instance *recordingConnection) Begin() (driver.Tx, error) {
    return recordingTransaction{}, nil
}

type recordingTransaction struct{}

func (instance recordingTransaction) Commit() error {
    return nil
}

func (instance recordingTransaction) Rollback() error {
    return nil
}

func (instance *recordingConnection) ExecContext(_ context.Context, query string, _ []driver.NamedValue) (driver.Result, error) {
    instance.connector.mutex.Lock()
    defer instance.connector.mutex.Unlock()

    instance.connector.statements = append(instance.connector.statements, query)

    if true == instance.connector.createIndexFails && true == strings.Contains(query, "CREATE INDEX") {
        instance.connector.claimIndexMissing = false == instance.connector.concurrentCreation

        return nil, errors.New("the claim index already exists")
    }

    if true == strings.Contains(query, "CREATE INDEX") {
        instance.connector.claimIndexMissing = false
    }

    if "" != instance.connector.insertError && true == strings.HasPrefix(query, "INSERT") {
        return nil, errors.New(instance.connector.insertError)
    }

    return driver.RowsAffected(0), nil
}

func (instance *recordingConnection) QueryContext(_ context.Context, query string, _ []driver.NamedValue) (driver.Rows, error) {
    instance.connector.mutex.Lock()
    defer instance.connector.mutex.Unlock()

    if true == strings.Contains(query, "information_schema.columns") {
        return &columnRows{values: append([]string(nil), instance.connector.tableColumns...)}, nil
    }

    /* an INSERT with RETURNING, which PostgreSQL runs, is a query */
    if "" != instance.connector.insertError && true == strings.HasPrefix(query, "INSERT") {
        return nil, errors.New(instance.connector.insertError)
    }

    if true == strings.Contains(query, "indisvalid") {
        return &versionRows{value: "true"}, nil
    }

    if true == strings.Contains(query, "information_schema.STATISTICS") || true == strings.Contains(query, "pg_indexes") {
        columns := claimIndexColumnList
        if true == instance.connector.claimIndexMissing {
            columns = ""
        } else if true == instance.connector.claimIndexStale {
            columns = "transport, status, available_at"
        }

        return &versionRows{value: columns}, nil
    }

    return &versionRows{value: "8.0.36"}, nil
}

type versionRows struct {
    value string
    read  bool
}

func (instance *versionRows) Columns() []string {
    return []string{"value"}
}

func (instance *versionRows) Close() error {
    return nil
}

func (instance *versionRows) Next(destination []driver.Value) error {
    if true == instance.read {
        return io.EOF
    }

    instance.read = true
    destination[0] = instance.value

    return nil
}

type columnRows struct {
    values []string
}

func (instance *columnRows) Columns() []string {
    return []string{"column_name"}
}

func (instance *columnRows) Close() error {
    return nil
}

func (instance *columnRows) Next(destination []driver.Value) error {
    if 0 == len(instance.values) {
        return io.EOF
    }

    destination[0] = instance.values[0]
    instance.values = instance.values[1:]

    return nil
}

func recordingDatabase(t *testing.T, dialectName string) (*bun.DB, *recordingConnector) {
    t.Helper()

    connector := &recordingConnector{}
    sqldb := sql.OpenDB(connector)
    t.Cleanup(func() {
        sqldb.Close()
    })

    var databaseDialect schema.Dialect = pgdialect.New()
    if "mysql" == dialectName {
        databaseDialect = mysqldialect.New()
    }

    return bun.NewDB(sqldb, databaseDialect), connector
}

type maintenanceRepositoryDouble struct {
    fakeRepository
    mutex        sync.Mutex
    requeueCalls []RequeueDeadOptions
    requeued     int
    pruneCalls   []PruneSentOptions
    pruned       int
    during       func()
}

func (instance *maintenanceRepositoryDouble) RequeueDead(runtimeInstance containercontract.Runtime, options RequeueDeadOptions) (int, error) {
    instance.mutex.Lock()
    instance.requeueCalls = append(instance.requeueCalls, options)
    instance.mutex.Unlock()

    return instance.answer(runtimeInstance, instance.requeued)
}

func (instance *maintenanceRepositoryDouble) PruneSent(runtimeInstance containercontract.Runtime, options PruneSentOptions) (int, error) {
    instance.mutex.Lock()
    instance.pruneCalls = append(instance.pruneCalls, options)
    instance.mutex.Unlock()

    return instance.answer(runtimeInstance, instance.pruned)
}

func (instance *maintenanceRepositoryDouble) answer(runtimeInstance containercontract.Runtime, count int) (int, error) {
    if nil != instance.during {
        instance.during()
    }

    if contextErr := runtimeInstance.Context().Err(); nil != contextErr {
        return count, exception.NewError("outbox maintenance pass interrupted", nil, contextErr)
    }

    return count, nil
}

type failingMaintenanceRepository struct {
    maintenanceRepositoryDouble
}

func (instance *failingMaintenanceRepository) RequeueDead(runtimeInstance containercontract.Runtime, options RequeueDeadOptions) (int, error) {
    requeued, _ := instance.maintenanceRepositoryDouble.RequeueDead(runtimeInstance, options)

    return requeued, errors.New("the store is down")
}

func (instance *failingMaintenanceRepository) PruneSent(runtimeInstance containercontract.Runtime, options PruneSentOptions) (int, error) {
    pruned, _ := instance.maintenanceRepositoryDouble.PruneSent(runtimeInstance, options)

    return pruned, errors.New("the store is down")
}

func runMaintenanceCommand(t *testing.T, runtimeInstance containercontract.Runtime, repository Repository, command clicontract.Command, arguments []string) (string, error) {
    t.Helper()

    if nil != repository {
        runtimeInstance.Scope().MustOverrideProtectedInstance(ServiceStore, repository, containercontract.OverrideOptions{})
    }

    output := &bytes.Buffer{}
    dispatchErr := melodycli.DispatchCommand(runtimeInstance, command, append([]string{command.Name()}, arguments...), melodycli.DispatchOptions{Writer: output})

    return output.String(), dispatchErr
}

type capturingCommand struct {
    clicontract.Command
    runtimeInstance containercontract.Runtime
    capturedErr     error
}

func (instance *capturingCommand) Run(
    dispatchedRuntime containercontract.Runtime,
    commandContext *clicontract.CommandContext,
) error {
    instance.capturedErr = instance.Command.Run(instance.runtimeInstance, commandContext)

    return nil
}

func enqueueOutboxRows(t *testing.T, store *Store, count int) {
    t.Helper()

    ctx := context.Background()
    for index := 0; index < count; index++ {
        if enqueueErr := store.Enqueue(outboxTestRuntime(ctx), store.database, "payload", EnqueueOptions{}); nil != enqueueErr {
            t.Fatalf("enqueue: %v", enqueueErr)
        }
    }
}

type fakeRepository struct {
    due              []Pending
    calls            []repoCall
    claimLimits      []int
    claimOptions     []ClaimOptions
    claimDelay       time.Duration
    markDeadErr      error
    rescheduleErr    error
    rescheduleErrFor map[int64]error
    releasedTokens   []string
    releases         []releaseCall
    releaseErr       error
}

func (instance *fakeRepository) ClaimDueMessages(_ containercontract.Runtime, options ClaimOptions) ([]Pending, error) {
    limit, _ := options.Limit.Value()
    instance.claimLimits = append(instance.claimLimits, limit)
    instance.claimOptions = append(instance.claimOptions, options)

    if 0 < instance.claimDelay {
        time.Sleep(instance.claimDelay)
    }

    return instance.due, nil
}

func (instance *fakeRepository) RecordDeliveryAttempt(_ containercontract.Runtime, id int64, _ string, _ RecordDeliveryAttemptOptions) (RecordDeliveryAttemptResult, error) {
    for index := range instance.due {
        if id == instance.due[index].Id {
            instance.due[index].DeliveryAttempts++

            return RecordDeliveryAttemptResult{DeliveryAttempts: instance.due[index].DeliveryAttempts, Claimed: true}, nil
        }
    }

    return RecordDeliveryAttemptResult{}, nil
}

func (instance *fakeRepository) MarkSent(_ containercontract.Runtime, id int64, _ string, _ MarkSentOptions) error {
    instance.calls = append(instance.calls, repoCall{kind: "sent", id: id})

    return nil
}

func (instance *fakeRepository) Reschedule(_ containercontract.Runtime, id int64, _ string, options RescheduleOptions) error {
    if true == options.Uncharged {
        return instance.rescheduleUncharged(id, options.AvailableAt, options.LastError)
    }

    instance.calls = append(instance.calls, repoCall{kind: "reschedule", id: id, attempts: options.Attempts, lastError: options.LastError, availableAt: options.AvailableAt})

    if rowErr, found := instance.rescheduleErrFor[id]; true == found {
        return rowErr
    }

    return instance.rescheduleErr
}

func (instance *fakeRepository) rescheduleUncharged(id int64, availableAt time.Time, lastError string) error {
    instance.calls = append(instance.calls, repoCall{kind: "uncharged", id: id, lastError: lastError, availableAt: availableAt})

    for index := range instance.due {
        if id == instance.due[index].Id {
            instance.due[index].DeliveryAttempts--
        }
    }

    return instance.rescheduleErr
}

func (instance *fakeRepository) MarkDead(_ containercontract.Runtime, id int64, _ string, options MarkDeadOptions) error {
    instance.calls = append(instance.calls, repoCall{kind: "dead", id: id, attempts: options.Attempts, lastError: options.LastError})

    return instance.markDeadErr
}

func (instance *fakeRepository) ReleaseClaims(runtimeInstance containercontract.Runtime, ids []int64, claimToken string, _ ReleaseClaimsOptions) (int, error) {
    instance.releasedTokens = append(instance.releasedTokens, claimToken)

    deadline, hasDeadline := runtimeInstance.Context().Deadline()
    instance.releases = append(instance.releases, releaseCall{
        ids:             append([]int64(nil), ids...),
        runtimeInstance: runtimeInstance,
        contextErr:      runtimeInstance.Context().Err(),
        deadline:        deadline,
        hasDeadline:     hasDeadline,
    })

    return 0, instance.releaseErr
}

func (instance *fakeRepository) RequeueDead(_ containercontract.Runtime, _ RequeueDeadOptions) (int, error) {
    return 0, nil
}

func (instance *fakeRepository) PruneSent(_ containercontract.Runtime, _ PruneSentOptions) (int, error) {
    return 0, nil
}

type fakeTransport struct {
    sent           []any
    envelopes      []messagebuscontract.Envelope
    fail           bool
    unavailable    bool
    unavailableFor map[any]bool
    failFor        map[any]bool
    panicMarked    bool
    panicFor       map[any]bool
    closingFor     map[any]bool
}

func (instance *fakeTransport) Send(_ containercontract.Runtime, envelope messagebuscontract.Envelope) error {
    if true == instance.panicMarked {
        panic(exception.MarkInfrastructureFailure(errors.New("send panicked")))
    }

    if true == instance.panicFor[envelope.Message()] {
        panic("send panicked unmarked")
    }

    if true == instance.closingFor[envelope.Message()] {
        return fmt.Errorf("the fake transport is closing: %w", messagebus.ErrTransportClosing)
    }

    if true == instance.unavailable || true == instance.unavailableFor[envelope.Message()] {
        return exception.MarkInfrastructureFailure(errors.New("broker unreachable"))
    }

    if true == instance.fail || true == instance.failFor[envelope.Message()] {
        return errors.New("send failed")
    }

    instance.sent = append(instance.sent, envelope.Message())
    instance.envelopes = append(instance.envelopes, envelope)

    return nil
}

func (instance *fakeTransport) Receive(_ containercontract.Runtime) (messagebuscontract.Subscription, error) {
    return nil, nil
}

func (instance *fakeTransport) Ack(_ containercontract.Runtime, _ messagebuscontract.Envelope) error {
    return nil
}

func (instance *fakeTransport) Nack(_ containercontract.Runtime, _ messagebuscontract.Envelope, _ messagebuscontract.NackOptions) error {
    return nil
}

func (instance *fakeTransport) CloseWithContext(closeContext context.Context) error {
    return nil
}

func liveSchemaDialects() []liveSchemaDialect {
    return []liveSchemaDialect{
        {
            name: "mysql",
            database: func(t *testing.T) *bun.DB {
                dsn := os.Getenv("MYSQL_DSN")
                if "" == dsn {
                    t.Skip("MYSQL_DSN not set; skipping the live mysql schema test")
                }

                sqldb, openErr := sql.Open("mysql", dsn)
                if nil != openErr {
                    t.Fatalf("open mysql: %v", openErr)
                }

                t.Cleanup(func() {
                    sqldb.Close()
                })

                return bun.NewDB(sqldb, mysqldialect.New())
            },
            columnsQuery:  "SELECT column_name, data_type, is_nullable, COALESCE(character_maximum_length, 0) FROM information_schema.columns WHERE table_schema = DATABASE() AND table_name = ? ORDER BY ordinal_position",
            indexQuery:    "SELECT GROUP_CONCAT(column_name ORDER BY seq_in_index SEPARATOR ', ') FROM information_schema.statistics WHERE table_schema = DATABASE() AND table_name = ? AND index_name = ?",
            expectedIndex: "transport, status, id, available_at",
            dropStatement: "DROP TABLE IF EXISTS `%s`",
        },
        {
            name: "pgsql",
            database: func(t *testing.T) *bun.DB {
                dsn := os.Getenv("POSTGRES_DSN")
                if "" == dsn {
                    t.Skip("POSTGRES_DSN not set; skipping the live postgresql schema test")
                }

                sqldb := sql.OpenDB(pgdriver.NewConnector(pgdriver.WithDSN(dsn)))
                t.Cleanup(func() {
                    sqldb.Close()
                })

                return bun.NewDB(sqldb, pgdialect.New())
            },
            columnsQuery:  "SELECT column_name, data_type, is_nullable, COALESCE(character_maximum_length, 0) FROM information_schema.columns WHERE table_schema = current_schema() AND table_name = $1 ORDER BY ordinal_position",
            indexQuery:    "SELECT substring(indexdef from '\\((.*)\\)') FROM pg_indexes WHERE schemaname = current_schema() AND tablename = $1 AND indexname = $2",
            expectedIndex: "transport, status, id, available_at",
            dropStatement: "DROP TABLE IF EXISTS \"%s\"",
        },
    }
}

func newModuleTestRelay() *Relay {
    return NewRelay(&fakeRepository{}, &fakeTransport{}, &stringCodec{}, RelayConfig{})
}

func outboxTestStore(t *testing.T) *Store {
    t.Helper()

    return outboxTestStoreWith(t, StoreConfig{})
}

func pruneTestRuntime(ctx context.Context, now time.Time) containercontract.Runtime {
    serviceContainer := container.NewContainer(container.ContainerConfig{})
    container.MustRegister[clockcontract.Clock](
        serviceContainer,
        clock.ServiceClock,
        func(resolver containercontract.Resolver) (clockcontract.Clock, error) {
            return clock.NewFrozenClock(now), nil
        },
        container.RegisterOptions{},
    )

    return runtime.NewRun(ctx, serviceContainer.NewScope())
}

func relayTestRuntime() containercontract.Runtime {
    serviceContainer := container.NewContainer(container.ContainerConfig{})

    return runtime.NewRun(context.Background(), serviceContainer.NewScope())
}

type stringCodec struct {
    failDecode bool
}

func (instance *stringCodec) Encode(message any) (string, []byte, error) {
    return "string", []byte(message.(string)), nil
}

func (instance *stringCodec) Decode(_ string, payload []byte) (any, error) {
    if true == instance.failDecode {
        return nil, errors.New("undecodable")
    }

    return string(payload), nil
}

type repoCall struct {
    kind        string
    id          int64
    attempts    int
    lastError   string
    availableAt time.Time
}

type releaseCall struct {
    ids             []int64
    runtimeInstance containercontract.Runtime
    contextErr      error
    deadline        time.Time
    hasDeadline     bool
}

type liveSchemaDialect struct {
    name          string
    database      func(t *testing.T) *bun.DB
    columnsQuery  string
    indexQuery    string
    expectedIndex string
    dropStatement string
}

func outboxTestStoreWith(t *testing.T, config StoreConfig) *Store {
    t.Helper()

    if "" == config.TableName {
        config.TableName = outboxTestTableName
    }

    dsn := os.Getenv("POSTGRES_DSN")
    if "" == dsn {
        t.Skip("POSTGRES_DSN not set; skipping outbox store integration test")
    }

    sqldb := sql.OpenDB(pgdriver.NewConnector(pgdriver.WithDSN(dsn)))
    t.Cleanup(func() {
        sqldb.Close()
    })

    database := bun.NewDB(sqldb, pgdialect.New())

    store := NewStore(database, &stringCodec{}, config)

    ctx := context.Background()

    /* a table an earlier build of this suite left may lack this major's columns */
    if _, dropErr := database.NewDropTable().ModelTableExpr(bareTableExpression, bun.Ident(store.TableName())).IfExists().Exec(ctx); nil != dropErr {
        t.Fatalf("drop table: %v", dropErr)
    }

    if schemaErr := store.EnsureSchema(outboxTestRuntime(ctx)); nil != schemaErr {
        t.Fatalf("ensure schema: %v", schemaErr)
    }

    if _, deleteErr := database.NewDelete().Model((*Message)(nil)).ModelTableExpr(aliasedTableExpression, bun.Ident(store.TableName())).Where("1 = 1").Exec(ctx); nil != deleteErr {
        t.Fatalf("clear table: %v", deleteErr)
    }

    return store
}

type foreignDialect struct {
    *pgdialect.Dialect
}

func (instance foreignDialect) Name() dialect.Name {
    return dialect.SQLite
}
