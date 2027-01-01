package outbox

import (
    "context"
    "database/sql"
    "os"
    "testing"
    "time"

    "github.com/go-sql-driver/mysql"
    "github.com/precision-soft/melody/v4/bound"
    "github.com/uptrace/bun"
    "github.com/uptrace/bun/dialect/mysqldialect"
)

func outboxMysqlTestStore(t *testing.T) *Store {
    t.Helper()

    return outboxMysqlTestStoreOn(t, outboxMysqlTestDatabase(t, ""), "melody_outbox_v4_mysql_test")
}

/* outboxMysqlTestDatabase opens the database of MYSQL_DSN, or the named one in its place */
func outboxMysqlTestDatabase(t *testing.T, databaseName string) *bun.DB {
    t.Helper()

    dsn := os.Getenv("MYSQL_DSN")
    if "" == dsn {
        t.Skip("MYSQL_DSN not set; skipping the mysql outbox store test")
    }

    driverConfig, parseErr := mysql.ParseDSN(dsn)
    if nil != parseErr {
        t.Fatalf("parse dsn: %v", parseErr)
    }
    driverConfig.ParseTime = true
    if "" != databaseName {
        driverConfig.DBName = databaseName
    }

    connector, connectorErr := mysql.NewConnector(driverConfig)
    if nil != connectorErr {
        t.Fatalf("connector: %v", connectorErr)
    }

    sqldb := sql.OpenDB(connector)
    t.Cleanup(func() { _ = sqldb.Close() })

    return bun.NewDB(sqldb, mysqldialect.New())
}

func outboxMysqlTestStoreOn(t *testing.T, database *bun.DB, tableName string) *Store {
    t.Helper()

    store := NewStore(database, &stringCodec{}, StoreConfig{TableName: tableName})

    ctx := context.Background()
    drop := func() {
        _, _ = database.NewDropTable().ModelTableExpr(bareTableExpression, bun.Ident(store.TableName())).IfExists().Exec(context.Background())
    }
    drop()
    t.Cleanup(drop)

    if schemaErr := store.EnsureSchema(outboxTestRuntime(ctx)); nil != schemaErr {
        t.Fatalf("ensure schema: %v", schemaErr)
    }

    return store
}

func TestStore_OnMysqlARowEnqueuedNowIsDueUnderAProcessZoneEastOfUtc(t *testing.T) {
    store := outboxMysqlTestStore(t)
    ctx := context.Background()

    savedLocal := time.Local
    time.Local = time.FixedZone("UTC+3", 3*3600)
    t.Cleanup(func() { time.Local = savedLocal })

    enqueueOutboxRows(t, store, 2)

    claimed, claimErr := store.ClaimDueMessages(outboxTestRuntime(ctx), ClaimOptions{Limit: bound.Of(10), Visibility: bound.Of(time.Minute)})
    if nil != claimErr || 2 != len(claimed) {
        t.Fatalf("expected both rows due at once, got %d %v", len(claimed), claimErr)
    }

    if rescheduleErr := store.Reschedule(outboxTestRuntime(ctx), claimed[0].Id, claimed[0].ClaimToken, RescheduleOptions{Attempts: claimed[0].Attempts, AvailableAt: time.Now(), LastError: "retry"}); nil != rescheduleErr {
        t.Fatalf("reschedule: %v", rescheduleErr)
    }

    again, againErr := store.ClaimDueMessages(outboxTestRuntime(ctx), ClaimOptions{Limit: bound.Of(10), Visibility: bound.Of(time.Minute)})
    if nil != againErr || 1 != len(again) || claimed[0].Id != again[0].Id {
        t.Fatalf("expected the row rescheduled to now due again, got %d %v", len(again), againErr)
    }
}
