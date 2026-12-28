package outbox

import (
    "context"
    "database/sql"
    "database/sql/driver"
    "errors"
    "io"
    "os"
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

func TestClaimStatement_ForcesThePrimaryKeyOnMysqlAlone(t *testing.T) {
    for name, isForced := range map[dialect.Name]bool{dialect.MySQL: true, dialect.PG: false} {
        sqldb := sql.OpenDB(pgdriver.NewConnector(pgdriver.WithAddr("127.0.0.1:1")))
        t.Cleanup(func() { _ = sqldb.Close() })
        database := bun.NewDB(sqldb, namedDialect{Dialect: pgdialect.New(), name: name})

        statement := claimStatement(database, []int64{1, 2}, time.Now(), "token", true).String()

        if isForced != strings.Contains(statement, `FORCE INDEX ("PRIMARY") SET`) || false == strings.Contains(statement, "id IN (1, 2)") {
            t.Fatalf("%s: expected the primary key forced: %v, got %s", name, isForced, statement)
        }
    }
}

/* keylessMysql answers one due row and refuses a forced index as mysql does over a table with no primary key */
type keylessMysql struct {
    updates []string
    refusal error
}

func (instance *keylessMysql) Connect(context.Context) (driver.Conn, error) { return instance, nil }

func (instance *keylessMysql) Driver() driver.Driver { return nil }

func (instance *keylessMysql) Prepare(string) (driver.Stmt, error) { return nil, errors.New("unused") }

func (instance *keylessMysql) Close() error { return nil }

func (instance *keylessMysql) Begin() (driver.Tx, error) { return instance, nil }

func (instance *keylessMysql) Commit() error { return nil }

func (instance *keylessMysql) Rollback() error { return nil }

func (instance *keylessMysql) QueryContext(context.Context, string, []driver.NamedValue) (driver.Rows, error) {
    return &oneDueRow{}, nil
}

func (instance *keylessMysql) ExecContext(_ context.Context, query string, _ []driver.NamedValue) (driver.Result, error) {
    instance.updates = append(instance.updates, query)
    if true == strings.Contains(query, "FORCE INDEX") {
        return nil, instance.refusal
    }

    return driver.RowsAffected(1), nil
}

type oneDueRow struct {
    isRead bool
}

func (instance *oneDueRow) Columns() []string { return []string{"id", "type_name"} }

func (instance *oneDueRow) Close() error { return nil }

func (instance *oneDueRow) Next(destination []driver.Value) error {
    if true == instance.isRead {
        return io.EOF
    }

    instance.isRead = true
    destination[0], destination[1] = int64(7), "string"

    return nil
}

func TestStore_ATableWithNoPrimaryKeyIsClaimedWithoutTheForcedIndex(t *testing.T) {
    for name, testCase := range map[string]struct {
        refusal error
        updates int
        claimed int
    }{
        "no primary key":  {refusal: errors.New("Error 1176 (42000): Key 'PRIMARY' doesn't exist in table 'm'"), updates: 2, claimed: 1},
        "another failure": {refusal: errors.New("Error 1205 (HY000): Lock wait timeout exceeded"), updates: 1},
    } {
        server := &keylessMysql{refusal: testCase.refusal}
        sqldb := sql.OpenDB(server)
        t.Cleanup(func() { _ = sqldb.Close() })
        store := NewStore(bun.NewDB(sqldb, namedDialect{Dialect: pgdialect.New(), name: dialect.MySQL}), &stringCodec{})

        claimed, claimErr := store.ClaimDueMessages(context.Background(), 10, time.Hour)
        if testCase.claimed != len(claimed) || (0 == testCase.claimed) != (nil != claimErr) || testCase.updates != len(server.updates) {
            t.Fatalf("%s: expected %d claimed in %d updates, got %d, %q and %v", name, testCase.claimed, testCase.updates, len(claimed), server.updates, claimErr)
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
