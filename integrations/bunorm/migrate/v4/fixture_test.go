package migrate

import (
    "bytes"
    "context"
    "database/sql"
    "database/sql/driver"
    "errors"
    "io"
    "strings"
    "sync"
    "testing"
    "time"

    "github.com/precision-soft/melody/integrations/bunorm/v4"
    melodycli "github.com/precision-soft/melody/v4/cli"
    clicontract "github.com/precision-soft/melody/v4/cli/contract"
    "github.com/precision-soft/melody/v4/cli/output"
    "github.com/precision-soft/melody/v4/container"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/container/runtime"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
    "github.com/precision-soft/melody/v4/logging"
    loggingcontract "github.com/precision-soft/melody/v4/logging/contract"
    "github.com/uptrace/bun"
    "github.com/uptrace/bun/dialect"
    "github.com/uptrace/bun/dialect/feature"
    "github.com/uptrace/bun/migrate"
    "github.com/uptrace/bun/schema"
)

type fakeDatabaseProvider struct {
    database *bun.DB
}

func (instance *fakeDatabaseProvider) Open(runtimeInstance containercontract.Runtime, parameters bunorm.ConnectionParameters, logger loggingcontract.Logger) (*bun.DB, error) {
    return instance.database, nil
}

func (instance *fakeDatabaseProvider) OpenForMigration(runtimeInstance containercontract.Runtime, parameters bunorm.ConnectionParameters, logger loggingcontract.Logger) (*bun.DB, error) {
    return instance.database, nil
}

func newRuntimeWithDatabase(t *testing.T, database *bun.DB) containercontract.Runtime {
    t.Helper()

    return newRuntimeWithDatabaseAndJournal(t, database, nil)
}

func newRuntimeWithDatabaseAndJournal(t *testing.T, database *bun.DB, journal loggingcontract.Logger) containercontract.Runtime {
    t.Helper()

    registry, registryErr := bunorm.NewManagerRegistry(
        []bunorm.ProviderDefinition{
            bunorm.ProviderDefinition{Name: "primary", Provider: &fakeDatabaseProvider{database: database}, Parameters: testConnectionParameters, IsDefault: true},
        },
        bunorm.ManagerRegistryConfig{Logger: logging.NewNopLogger()},
    )
    if nil != registryErr {
        t.Fatalf("failed to build manager registry: %s", registryErr.Error())
    }

    serviceContainer := container.NewContainer(container.ContainerConfig{})
    container.MustRegister[*bunorm.ManagerRegistry](
        serviceContainer,
        DefaultManagerRegistryServiceId,
        func(resolver containercontract.Resolver) (*bunorm.ManagerRegistry, error) {
            return registry, nil
        },
        container.RegisterOptions{},
    )
    if nil != journal {
        container.MustRegister[loggingcontract.Logger](
            serviceContainer,
            logging.ServiceLogger,
            func(resolver containercontract.Resolver) (loggingcontract.Logger, error) {
                return journal, nil
            },
            container.RegisterOptions{},
        )
    }

    runtimeInstance := runtime.NewRun(context.Background(), serviceContainer.NewScope())

    /* opened first, so the migration door answering the same pool shares it by identity */
    if nil != database {
        if _, managerErr := registry.Manager(runtimeInstance, "primary"); nil != managerErr {
            t.Fatalf("failed to open the manager: %s", managerErr.Error())
        }
    }

    return runtimeInstance
}

func runMigrationCommand(
    t *testing.T,
    runtimeInstance containercontract.Runtime,
    command clicontract.Command,
    arguments ...string,
) (string, error) {
    t.Helper()

    buffer := &bytes.Buffer{}

    runErr := runMigrationCommandTo(t, buffer, runtimeInstance, command, arguments...)

    return buffer.String(), runErr
}

func runMigrationCommandTo(
    t *testing.T,
    writer io.Writer,
    runtimeInstance containercontract.Runtime,
    command clicontract.Command,
    arguments ...string,
) error {
    t.Helper()

    capturing := &capturingCommand{Command: command, runtimeInstance: runtimeInstance}

    if parseErr := melodycli.DispatchCommand(
        context.Background(),
        capturing,
        runtimeInstance,
        append([]string{command.Name()}, arguments...),
        writer,
        melodycli.DispatchOptions{},
    ); nil != parseErr {
        t.Fatalf("failed to parse command arguments: %s", parseErr.Error())
    }

    return capturing.capturedErr
}

func newSingleMigrationSet(name string, comment string, upCalls *int, downCalls *int) *migrate.Migrations {
    migrations := migrate.NewMigrations()

    migrations.Add(migrate.Migration{
        Name:    name,
        Comment: comment,
        Up: func(ctx context.Context, migrator *migrate.Migrator, migration *migrate.Migration) error {
            if nil != upCalls {
                *upCalls = *upCalls + 1
            }

            return nil
        },
        Down: func(ctx context.Context, migrator *migrate.Migrator, migration *migrate.Migration) error {
            if nil != downCalls {
                *downCalls = *downCalls + 1
            }

            return nil
        },
    })

    return migrations
}

func appliedMigrationRowsHook(appliedNames ...string) func(query string) ([]string, [][]driver.Value, error) {
    return func(query string) ([]string, [][]driver.Value, error) {
        if true == strings.HasPrefix(query, "SELECT") && true == mentionsMigrationsTable(query) {
            rows := make([][]driver.Value, 0, len(appliedNames))
            for index, appliedName := range appliedNames {
                rows = append(rows, []driver.Value{int64(index + 1), appliedName, int64(1), time.Now().UTC()})
            }

            return []string{"id", "name", "group_id", "migrated_at"}, rows, nil
        }

        return []string{}, nil, nil
    }
}

func lockCountHook(heldLocks int64) func(query string) ([]string, [][]driver.Value, error) {
    return func(query string) ([]string, [][]driver.Value, error) {
        if true == strings.HasPrefix(query, "SELECT count(*)") && true == strings.Contains(query, "bun_migration_locks") {
            return []string{"count"}, [][]driver.Value{{heldLocks}}, nil
        }

        return []string{}, nil, nil
    }
}

func mentionsMigrationsTable(query string) bool {
    return strings.Contains(query, "bun_migrations") && false == strings.Contains(query, "bun_migration_locks")
}

func isLockInsert(query string) bool {
    return strings.HasPrefix(query, "INSERT") && strings.Contains(query, "bun_migration_locks")
}

func isUnlockDelete(query string) bool {
    return strings.HasPrefix(query, "DELETE") && strings.Contains(query, "bun_migration_locks")
}

func unlockDeadlineRecorder(recorder *queryRecorder) *time.Duration {
    remaining := new(time.Duration)
    recorder.execContextHook = func(ctx context.Context, query string) {
        if true == isUnlockDelete(query) {
            if deadline, hasDeadline := ctx.Deadline(); true == hasDeadline {
                *remaining = time.Until(deadline)
            }
        }
    }

    return remaining
}

func isMigrationStatusSelect(query string) bool {
    return strings.HasPrefix(query, "SELECT") && mentionsMigrationsTable(query)
}

var testConnectionParameters = bunorm.ConnectionParameters{Host: "127.0.0.1", Database: "melody"}

var resolvedDefaultOptions = CommandConfig{
    ManagerRegistryServiceId: DefaultManagerRegistryServiceId,
    ManagerFlagName:          DefaultManagerFlagName,
    CommandPrefix:            DefaultCommandPrefix,
}

type queryRecorder struct {
    mutex     sync.Mutex
    queries   []string
    execHook  func(query string) error
    queryHook func(query string) ([]string, [][]driver.Value, error)
    execContextHook func(ctx context.Context, query string)
}

func (instance *queryRecorder) record(query string) {
    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    instance.queries = append(instance.queries, query)
}

func (instance *queryRecorder) recordedQueries() []string {
    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    queries := make([]string, len(instance.queries))
    copy(queries, instance.queries)

    return queries
}

func (instance *queryRecorder) firstIndexMatching(matcher func(query string) bool) int {
    for index, query := range instance.recordedQueries() {
        if true == matcher(query) {
            return index
        }
    }

    return -1
}

type fakeConnection struct {
    recorder *queryRecorder
}

func (instance *fakeConnection) Prepare(query string) (driver.Stmt, error) {
    return nil, errors.New("prepared statements are not supported by the fake driver")
}

func (instance *fakeConnection) Close() error {
    return nil
}

func (instance *fakeConnection) Begin() (driver.Tx, error) {
    return nil, errors.New("transactions are not supported by the fake driver")
}

func (instance *fakeConnection) ExecContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
    instance.recorder.record(query)

    if nil != instance.recorder.execContextHook {
        instance.recorder.execContextHook(ctx, query)
    }

    if nil != instance.recorder.execHook {
        if hookErr := instance.recorder.execHook(query); nil != hookErr {
            return nil, hookErr
        }
    }

    return &fakeResult{}, nil
}

func (instance *fakeConnection) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
    instance.recorder.record(query)

    if nil != instance.recorder.queryHook {
        columns, rows, hookErr := instance.recorder.queryHook(query)
        if nil != hookErr {
            return nil, hookErr
        }

        return &fakeRows{columns: columns, rows: rows}, nil
    }

    return &fakeRows{columns: []string{}, rows: nil}, nil
}

type fakeResult struct{}

func (instance *fakeResult) LastInsertId() (int64, error) {
    return 1, nil
}

func (instance *fakeResult) RowsAffected() (int64, error) {
    return 1, nil
}

type fakeRows struct {
    columns []string
    rows    [][]driver.Value
    cursor  int
}

func (instance *fakeRows) Columns() []string {
    return instance.columns
}

func (instance *fakeRows) Close() error {
    return nil
}

func (instance *fakeRows) Next(destination []driver.Value) error {
    if instance.cursor >= len(instance.rows) {
        return io.EOF
    }

    copy(destination, instance.rows[instance.cursor])
    instance.cursor = instance.cursor + 1

    return nil
}

type fakeConnector struct {
    recorder *queryRecorder
}

func (instance *fakeConnector) Connect(ctx context.Context) (driver.Conn, error) {
    return &fakeConnection{recorder: instance.recorder}, nil
}

func (instance *fakeConnector) Driver() driver.Driver {
    return &fakeSqlDriver{}
}

type fakeSqlDriver struct{}

func (instance *fakeSqlDriver) Open(name string) (driver.Conn, error) {
    return nil, errors.New("open by dsn is not supported by the fake driver")
}

type fakeDialect struct {
    schema.BaseDialect

    tables *schema.Tables
}

func newFakeDialect() *fakeDialect {
    instance := &fakeDialect{}
    instance.tables = schema.NewTables(instance)

    return instance
}

func (instance *fakeDialect) Init(db *sql.DB) {
}

func (instance *fakeDialect) Name() dialect.Name {
    return dialect.SQLite
}

func (instance *fakeDialect) Features() feature.Feature {
    return 0
}

func (instance *fakeDialect) Tables() *schema.Tables {
    return instance.tables
}

func (instance *fakeDialect) OnTable(table *schema.Table) {
}

func (instance *fakeDialect) IdentQuote() byte {
    return '"'
}

func (instance *fakeDialect) AppendSequence(b []byte, t *schema.Table, f *schema.Field) []byte {
    return b
}

func (instance *fakeDialect) DefaultVarcharLen() int {
    return 0
}

func (instance *fakeDialect) DefaultSchema() string {
    return "main"
}

func newFakeBunDatabase() (*bun.DB, *queryRecorder) {
    recorder := &queryRecorder{}
    sqlDatabase := sql.OpenDB(&fakeConnector{recorder: recorder})

    return bun.NewDB(sqlDatabase, newFakeDialect()), recorder
}

var (
    _ driver.Conn           = (*fakeConnection)(nil)
    _ driver.ExecerContext  = (*fakeConnection)(nil)
    _ driver.QueryerContext = (*fakeConnection)(nil)
    _ driver.Connector      = (*fakeConnector)(nil)
    _ schema.Dialect        = (*fakeDialect)(nil)
)

type probeCommand struct {
    nameValue   string
    flagsValue  []clicontract.Flag
    runCallback func(runtimeInstance containercontract.Runtime, commandContext *clicontract.CommandContext) error
}

var _ clicontract.Command = (*probeCommand)(nil)

func (instance *probeCommand) Name() string {
    return instance.nameValue
}

func (instance *probeCommand) Description() string {
    return instance.nameValue
}

func (instance *probeCommand) Flags() []clicontract.Flag {
    return instance.flagsValue
}

func (instance *probeCommand) Run(
    runtimeInstance containercontract.Runtime,
    commandContext *clicontract.CommandContext,
) error {
    return instance.runCallback(runtimeInstance, commandContext)
}

func dispatchProbeCommand(
    command *probeCommand,
    runtimeInstance containercontract.Runtime,
    arguments []string,
) error {
    return melodycli.DispatchCommand(context.Background(), command, runtimeInstance, arguments, io.Discard, melodycli.DispatchOptions{})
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

type failingOnWriter struct {
    marker string
    buffer bytes.Buffer
}

func (instance *failingOnWriter) Write(payload []byte) (int, error) {
    if true == strings.Contains(string(payload), instance.marker) {
        return 0, errors.New("write: broken pipe")
    }

    return instance.buffer.Write(payload)
}

type journalRecorder struct {
    loggingcontract.Logger
    warnings []string
    paths    []string
}

func (instance *journalRecorder) Warning(message string, context loggingcontract.Context) {
    instance.warnings = append(instance.warnings, message)

    path, _ := context["path"].(string)
    instance.paths = append(instance.paths, path)
}

func lockRefusalContextOf(t *testing.T, refusal error) exceptioncontract.Context {
    t.Helper()

    contextual, isContextual := refusal.(interface {
        Context() exceptioncontract.Context
    })
    if false == isContextual {
        t.Fatalf("the lock refusal carries no context: %v", refusal)
    }

    return contextual.Context()
}

func newBufferedOutput(noColor bool) (*commandOutput, *bytes.Buffer) {
    buffer := &bytes.Buffer{}
    option := output.Options{}
    option.NoColor = noColor

    return newCommandOutput(buffer, nil, option), buffer
}

type recordingMigrationUnlocker struct {
    called            bool
    errorAtCall       error
    deadlineAtCall    time.Time
    hasDeadlineAtCall bool
    unlockError       error
}

func (instance *recordingMigrationUnlocker) Unlock(ctx context.Context) error {
    instance.called = true
    instance.errorAtCall = ctx.Err()
    instance.deadlineAtCall, instance.hasDeadlineAtCall = ctx.Deadline()

    return instance.unlockError
}
