package pgsql

import (
    "context"
    "sync"
    "testing"

    melodyaudit "github.com/precision-soft/melody/integrations/bunorm/v4/audit"
)

func TestAuditSchema_ReplicasBuildTheTrailAndItsIndexesOnceOnPostgres(t *testing.T) {
    database := pgLockDatabase(t)
    ctx := context.Background()

    tables := "pg_audit_probe, pg_audit_probe_transaction, pg_audit_mixed_case_probe"
    t.Cleanup(func() { _, _ = database.NewRaw("DROP TABLE IF EXISTS " + tables).Exec(context.Background()) })
    if _, dropErr := database.NewRaw("DROP TABLE IF EXISTS " + tables).Exec(ctx); nil != dropErr {
        t.Fatalf("drop: %v", dropErr)
    }

    registry := melodyaudit.NewRegistry(melodyaudit.RegistryConfig{DefaultTable: "pg_audit_probe", TransactionTable: "pg_audit_probe_transaction"})
    registry.Register("mixed", melodyaudit.EntityOptions{Table: "Pg_Audit_Mixed_Case_Probe"})

    var waitGroup sync.WaitGroup
    failures := make(chan error, 8)
    for range 8 {
        waitGroup.Add(1)
        go func() {
            defer waitGroup.Done()
            if schemaErr := registry.EnsureSchema(newLockRuntime(), database); nil != schemaErr {
                failures <- schemaErr
            }
        }()
    }
    waitGroup.Wait()
    close(failures)

    for schemaErr := range failures {
        t.Fatalf("expected replicas booting together to succeed, got %v", schemaErr)
    }

    if schemaErr := registry.EnsureSchema(newLockRuntime(), database); nil != schemaErr {
        t.Fatalf("ensure schema again: %v", schemaErr)
    }

    for _, table := range []string{"pg_audit_probe", "pg_audit_mixed_case_probe"} {
        entityIndex, transactionIndex := melodyaudit.IndexNames(table)
        names := []string{}
        if scanErr := database.NewRaw("SELECT indexname FROM pg_indexes WHERE schemaname = current_schema() AND tablename = ? AND indexname IN (?, ?) ORDER BY indexname", table, entityIndex, transactionIndex).Scan(ctx, &names); nil != scanErr {
            t.Fatalf("read the indexes of %s: %v", table, scanErr)
        }

        if 2 != len(names) {
            t.Fatalf("expected %s indexed by row and by transaction, got %v", table, names)
        }
    }
}
