package repository

import (
    "context"
    "database/sql"
    "database/sql/driver"
    "errors"
    "io"
    "strings"
    "sync"
    "testing"
    "time"

    melodybunorm "github.com/precision-soft/melody/integrations/bunorm/v4"
    melodycontainer "github.com/precision-soft/melody/v4/container"
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
    melodyruntime "github.com/precision-soft/melody/v4/container/runtime"
    "github.com/precision-soft/melody/v4/.example/persistence"
    "github.com/uptrace/bun"
    "github.com/uptrace/bun/dialect"
    "github.com/uptrace/bun/dialect/feature"
    "github.com/uptrace/bun/schema"
)

type renderingDialect struct {
    schema.BaseDialect

    tables *schema.Tables
}

func newRenderingDialect() *renderingDialect {
    instance := &renderingDialect{}
    instance.tables = schema.NewTables(instance)

    return instance
}

func (instance *renderingDialect) Init(database *sql.DB) {
}

func (instance *renderingDialect) Name() dialect.Name {
    return dialect.SQLite
}

func (instance *renderingDialect) Features() feature.Feature {
    return 0
}

func (instance *renderingDialect) Tables() *schema.Tables {
    return instance.tables
}

func (instance *renderingDialect) OnTable(table *schema.Table) {
}

func (instance *renderingDialect) IdentQuote() byte {
    return '`'
}

func (instance *renderingDialect) AppendSequence(payload []byte, table *schema.Table, field *schema.Field) []byte {
    return payload
}

func (instance *renderingDialect) DefaultVarcharLen() int {
    return 0
}

func (instance *renderingDialect) DefaultSchema() string {
    return "main"
}

func newRenderingDatabase() *bun.DB {
    return bun.NewDB(nil, newRenderingDialect())
}

type queryRecorder struct {
    mutex     sync.Mutex
    queries   []string
    queryHook func(query string) ([]string, [][]driver.Value, error)
    rowsAffected func(query string) int64
    execErr func(query string) error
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

func (instance *queryRecorder) firstMatching(matcher func(query string) bool) string {
    for _, query := range instance.recordedQueries() {
        if true == matcher(query) {
            return query
        }
    }

    return ""
}

func (instance *queryRecorder) countMatching(matcher func(query string) bool) int {
    count := 0
    for _, query := range instance.recordedQueries() {
        if true == matcher(query) {
            count = count + 1
        }
    }

    return count
}

func countingRows(total int64) func(query string) ([]string, [][]driver.Value, error) {
    return func(query string) ([]string, [][]driver.Value, error) {
        if true == strings.Contains(query, "count(*)") {
            return []string{"count"}, [][]driver.Value{{total}}, nil
        }

        return []string{}, nil, nil
    }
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
    instance.recorder.record("BEGIN")

    return &fakeTransaction{recorder: instance.recorder}, nil
}

type fakeTransaction struct {
    recorder *queryRecorder
}

func (instance *fakeTransaction) Commit() error {
    instance.recorder.record("COMMIT")

    return nil
}

func (instance *fakeTransaction) Rollback() error {
    instance.recorder.record("ROLLBACK")

    return nil
}

func (instance *fakeConnection) ExecContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
    instance.recorder.record(query)

    if nil != instance.recorder.execErr {
        if statementErr := instance.recorder.execErr(query); nil != statementErr {
            return nil, statementErr
        }
    }

    affected := int64(1)
    if nil != instance.recorder.rowsAffected {
        affected = instance.recorder.rowsAffected(query)
    }

    return &fakeResult{affected: affected}, nil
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

type fakeResult struct {
    affected int64
}

func (instance *fakeResult) LastInsertId() (int64, error) {
    return 1, nil
}

func (instance *fakeResult) RowsAffected() (int64, error) {
    return instance.affected, nil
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
    return nil
}

func newFakeBunDatabase() (*bun.DB, *queryRecorder) {
    recorder := &queryRecorder{}
    sqlDatabase := sql.OpenDB(&fakeConnector{recorder: recorder})

    return bun.NewDB(sqlDatabase, newRenderingDialect()), recorder
}

var (
    _ schema.Dialect        = (*renderingDialect)(nil)
    _ driver.Conn           = (*fakeConnection)(nil)
    _ driver.ExecerContext  = (*fakeConnection)(nil)
    _ driver.QueryerContext = (*fakeConnection)(nil)
    _ driver.Connector      = (*fakeConnector)(nil)
    _ driver.Tx             = (*fakeTransaction)(nil)
)

const concurrentRounds = 500

func everySessionLive(sessionId string) (bool, error) {
    return true, nil
}

func exampleTestRuntime() melodycontainercontract.Runtime {
    return melodyruntime.NewRun(context.Background(), melodycontainer.NewContainer(melodycontainer.ContainerConfig{}).NewScope())
}

/* a statement a write sends to the plain handle inside its own unit waits on a pool of one for a second connection and ends in the deadline */
func newPoolOfOneBunDatabase() (*bun.DB, *queryRecorder) {
    database, recorder := newFakeBunDatabase()
    database.DB.SetMaxOpenConns(1)

    return database, recorder
}

const poolOfOneDeadline = 3 * time.Second

const poolOfOneActor = "probe-actor"

func actorRuntimeWithDeadline(t *testing.T) melodycontainercontract.Runtime {
    /* the seed passwords are hashed before the deadline starts, so it measures a wait on the pool and not bcrypt under the race detector */
    seedPasswordHashList()

    ctx, cancel := context.WithTimeout(persistence.WithActor(context.Background(), poolOfOneActor), poolOfOneDeadline)
    t.Cleanup(cancel)

    return melodyruntime.NewRun(ctx, melodycontainer.NewContainer(melodycontainer.ContainerConfig{}).NewScope())
}

func isAuditInsert(query string) bool {
    return true == strings.HasPrefix(query, "INSERT INTO") && true == strings.Contains(query, "audit")
}

func assertAuditInsertsNameTheActor(t *testing.T, recorder *queryRecorder, expectedCount int) {
    t.Helper()

    auditCount := 0
    for _, query := range recorder.recordedQueries() {
        if false == isAuditInsert(query) {
            continue
        }

        auditCount++
        if false == strings.Contains(query, "'"+poolOfOneActor+"'") {
            t.Fatalf("expected the audit entry to name %s, got %q", poolOfOneActor, query)
        }
    }

    if expectedCount != auditCount {
        t.Fatalf("expected %d audit entries, got %d: %q", expectedCount, auditCount, recorder.recordedQueries())
    }
}

func runAloneAndJoined(t *testing.T, prepare func(recorder *queryRecorder), write func(database *bun.DB, runtimeInstance melodycontainercontract.Runtime) error, check func(t *testing.T, recorder *queryRecorder)) {
    t.Run("alone", func(t *testing.T) {
        database, recorder := newPoolOfOneBunDatabase()
        prepare(recorder)

        if writeErr := write(database, actorRuntimeWithDeadline(t)); nil != writeErr {
            t.Fatalf("expected the write to complete on a pool of one, got %v (%q)", writeErr, recorder.recordedQueries())
        }

        queries := recorder.recordedQueries()
        if 0 == len(queries) || "BEGIN" != queries[0] || "COMMIT" != queries[len(queries)-1] {
            t.Fatalf("expected every statement between BEGIN and COMMIT, got %q", queries)
        }

        check(t, recorder)
    })

    t.Run("under an outer unit rolled back", func(t *testing.T) {
        database, recorder := newPoolOfOneBunDatabase()
        prepare(recorder)
        outerRefusal := errors.New("the outer unit refuses")

        unitErr := melodybunorm.RunInTransaction(actorRuntimeWithDeadline(t), database, melodybunorm.TransactionOptions{}, func(transactionRuntime melodycontainercontract.Runtime) error {
            if writeErr := write(database, transactionRuntime); nil != writeErr {
                return writeErr
            }

            return outerRefusal
        })
        if false == errors.Is(unitErr, outerRefusal) {
            t.Fatalf("expected the write to complete inside the outer unit and the unit to answer its refusal, got %v (%q)", unitErr, recorder.recordedQueries())
        }

        queries := recorder.recordedQueries()
        if 1 != countEqual(queries, "BEGIN") || 0 != countEqual(queries, "COMMIT") || "ROLLBACK" != queries[len(queries)-1] {
            t.Fatalf("expected every statement inside the outer unit and its rollback, got %q", queries)
        }

        check(t, recorder)
    })
}
