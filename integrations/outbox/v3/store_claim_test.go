package outbox

import (
    "context"
    "database/sql"
    "database/sql/driver"
    "errors"
    "io"
    "os"
    "slices"
    "strings"
    "testing"
    "time"

    "github.com/uptrace/bun"
    "github.com/uptrace/bun/dialect"
    "github.com/uptrace/bun/dialect/pgdialect"
    "github.com/uptrace/bun/driver/pgdriver"
)

type namedDialect struct {
    *pgdialect.Dialect
    name dialect.Name
}

func (instance namedDialect) Name() dialect.Name {
    return instance.name
}

func TestClaimStatement_WritesTheForcedIndexOnMysqlAlone(t *testing.T) {
    for name, isForced := range map[dialect.Name]bool{dialect.MySQL: true, dialect.PG: false} {
        sqldb := sql.OpenDB(pgdriver.NewConnector(pgdriver.WithAddr("127.0.0.1:1")))
        t.Cleanup(func() { _ = sqldb.Close() })
        database := bun.NewDB(sqldb, namedDialect{Dialect: pgdialect.New(), name: name})

        statement := claimStatement(database, []int64{1, 2}, time.Now(), "token", "PRIMARY").String()

        if isForced != strings.Contains(statement, `FORCE INDEX ("PRIMARY") SET`) || false == strings.Contains(statement, "id IN (1, 2)") {
            t.Fatalf("%s: expected the primary key forced: %v, got %s", name, isForced, statement)
        }
    }
}

type claimMysql struct {
    index   string
    updates []string
    refusal error
}

func (instance *claimMysql) Connect(context.Context) (driver.Conn, error) { return instance, nil }

func (instance *claimMysql) Driver() driver.Driver { return nil }

func (instance *claimMysql) Prepare(string) (driver.Stmt, error) { return nil, errors.New("unused") }

func (instance *claimMysql) Close() error { return nil }

func (instance *claimMysql) Begin() (driver.Tx, error) { return instance, nil }

func (instance *claimMysql) Commit() error { return nil }

func (instance *claimMysql) Rollback() error { return nil }

func (instance *claimMysql) QueryContext(_ context.Context, query string, _ []driver.NamedValue) (driver.Rows, error) {
    if true == strings.Contains(query, "information_schema") {
        return &oneRow{columns: []string{"INDEX_NAME"}, values: []driver.Value{instance.index}, isRead: "" == instance.index}, nil
    }

    return &oneRow{columns: []string{"id", "type_name"}, values: []driver.Value{int64(7), "string"}}, nil
}

func (instance *claimMysql) ExecContext(_ context.Context, query string, _ []driver.NamedValue) (driver.Result, error) {
    instance.updates = append(instance.updates, query)
    if nil != instance.refusal && true == strings.Contains(query, "FORCE INDEX") {
        return nil, instance.refusal
    }

    return driver.RowsAffected(1), nil
}

type oneRow struct {
    columns []string
    values  []driver.Value
    isRead  bool
}

func (instance *oneRow) Columns() []string { return instance.columns }

func (instance *oneRow) Close() error { return nil }

func (instance *oneRow) Next(destination []driver.Value) error {
    if true == instance.isRead {
        return io.EOF
    }

    instance.isRead = true
    copy(destination, instance.values)

    return nil
}

func TestStore_AClaimForcesTheIndexLedByTheId(t *testing.T) {
    refusal := errors.New("Error 1176 (42000): Key 'by_id' doesn't exist in table 'm'")
    for name, testCase := range map[string]struct {
        index   string
        refusal error
        forced  []bool
        claimed int
    }{
        "the primary key":      {index: "PRIMARY", forced: []bool{true}, claimed: 1},
        "an index of its own":  {index: "by_id", forced: []bool{true}, claimed: 1},
        "no index":             {forced: []bool{false}, claimed: 1},
        "an index not visible": {index: "by_id", refusal: refusal, forced: []bool{true, false}, claimed: 1},
        "another failure":      {index: "PRIMARY", refusal: errors.New("Error 1205 (HY000): Lock wait timeout exceeded"), forced: []bool{true}},
    } {
        server := &claimMysql{index: testCase.index, refusal: testCase.refusal}
        sqldb := sql.OpenDB(server)
        t.Cleanup(func() { _ = sqldb.Close() })
        store := NewStore(bun.NewDB(sqldb, namedDialect{Dialect: pgdialect.New(), name: dialect.MySQL}), &stringCodec{})

        claimed, claimErr := store.ClaimDueMessages(context.Background(), 10, time.Hour)

        forced := make([]bool, 0, len(server.updates))
        for _, update := range server.updates {
            forced = append(forced, strings.Contains(update, `FORCE INDEX ("`+testCase.index+`")`))
        }
        if testCase.claimed != len(claimed) || (0 == testCase.claimed) != (nil != claimErr) || false == slices.Equal(testCase.forced, forced) {
            t.Fatalf("%s: expected %d claimed and the index forced %v, got %d, %q and %v", name, testCase.claimed, testCase.forced, len(claimed), server.updates, claimErr)
        }
    }
}

type claimedIdsHook struct {
    largest int
}

func (instance *claimedIdsHook) BeforeQuery(ctx context.Context, event *bun.QueryEvent) context.Context {
    return ctx
}

func (instance *claimedIdsHook) AfterQuery(ctx context.Context, event *bun.QueryEvent) {
    _, list, hasList := strings.Cut(event.Query, "id IN (")
    if false == hasList {
        return
    }

    list, _, _ = strings.Cut(list, ")")
    instance.largest = max(instance.largest, 1+strings.Count(list, ","))
}

func TestStore_AClaimNamesNoMoreIdsInOneStatementThanItsBound(t *testing.T) {
    if "" == os.Getenv("POSTGRES_DSN") {
        t.Skip("POSTGRES_DSN not set; skipping outbox store integration test")
    }

    store := outboxTestStore(t)
    hook := &claimedIdsHook{}
    store.database.AddQueryHook(hook)

    due := time.Now().Add(-time.Hour)
    total := maximumStatementIds + 1
    for inserted := 0; inserted < total; {
        rows := make([]Message, min(total-inserted, 4000))
        for index := range rows {
            rows[index] = Message{TypeName: "string", Payload: []byte("p"), Status: StatusPending, AvailableAt: due, CreatedAt: due}
        }
        if _, insertErr := store.database.NewInsert().Model(&rows).ExcludeColumn("id").Exec(context.Background()); nil != insertErr {
            t.Fatalf("insert: %v", insertErr)
        }
        inserted += len(rows)
    }

    claimed, claimErr := store.ClaimDueMessages(context.Background(), total, time.Hour)
    if nil != claimErr || total != len(claimed) || maximumStatementIds != hook.largest {
        t.Fatalf("expected %d rows in statements of %d ids, got %d rows, %d ids and %v", total, maximumStatementIds, len(claimed), hook.largest, claimErr)
    }
}
