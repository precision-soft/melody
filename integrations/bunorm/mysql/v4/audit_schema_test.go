package mysql

import (
    "context"
    "database/sql"
    "os"
    "strings"
    "testing"
    "time"

    melodyaudit "github.com/precision-soft/melody/integrations/bunorm/v4/audit"
    "github.com/uptrace/bun"
    "github.com/uptrace/bun/dialect/mysqldialect"
)

func TestAuditSchema_OnMysqlAChangeSetAndTransactionExtrasPastSixtyFourKibibytesAreStoredWhole(t *testing.T) {
    dsn := os.Getenv("MYSQL_DSN")
    if "" == dsn {
        t.Skip("MYSQL_DSN not set; skipping the mysql audit schema test")
    }

    sqldb, openErr := sql.Open("mysql", dsn)
    if nil != openErr {
        t.Fatalf("open: %v", openErr)
    }
    defer sqldb.Close()

    database := bun.NewDB(sqldb, mysqldialect.New())
    ctx := context.Background()

    tables := "mysql_audit_wide_probe, mysql_audit_wide_probe_transaction"
    t.Cleanup(func() { _, _ = database.NewRaw("DROP TABLE IF EXISTS " + tables).Exec(context.Background()) })
    if _, dropErr := database.NewRaw("DROP TABLE IF EXISTS " + tables).Exec(ctx); nil != dropErr {
        t.Fatalf("drop: %v", dropErr)
    }

    registry := melodyaudit.NewRegistry(melodyaudit.RegistryConfig{DefaultTable: "mysql_audit_wide_probe", TransactionTable: "mysql_audit_wide_probe_transaction"})
    if schemaErr := registry.EnsureSchema(newLockRuntime(), database); nil != schemaErr {
        t.Fatalf("ensure schema: %v", schemaErr)
    }

    changes := `{"body":{"before":"` + strings.Repeat("a", 70000) + `","after":"b"}}`
    entry := &melodyaudit.Entry{Entity: "article", EntityId: "1", Operation: melodyaudit.OperationUpdate, Changes: changes, CreatedAt: time.Now()}
    if _, insertErr := database.NewInsert().Model(entry).ModelTableExpr("mysql_audit_wide_probe").Exec(ctx); nil != insertErr {
        t.Fatalf("expected a 70 KB change-set stored, got %v", insertErr)
    }

    var stored string
    if selectErr := database.NewRaw("SELECT changes FROM mysql_audit_wide_probe WHERE id = ?", entry.Id).Scan(ctx, &stored); nil != selectErr || changes != stored {
        t.Fatalf("expected the change-set stored whole, got %d bytes %v", len(stored), selectErr)
    }

    extras := `{"note":"` + strings.Repeat("e", 70000) + `"}`
    transaction := &melodyaudit.Transaction{Actor: "ada", Extras: extras, CreatedAt: time.Now()}
    if _, insertErr := database.NewInsert().Model(transaction).ModelTableExpr("mysql_audit_wide_probe_transaction").Exec(ctx); nil != insertErr {
        t.Fatalf("expected 70 KB of transaction extras stored, got %v", insertErr)
    }

    var storedExtras string
    if selectErr := database.NewRaw("SELECT extras FROM mysql_audit_wide_probe_transaction WHERE id = ?", transaction.Id).Scan(ctx, &storedExtras); nil != selectErr || extras != storedExtras {
        t.Fatalf("expected the extras stored whole, got %d bytes %v", len(storedExtras), selectErr)
    }
}
