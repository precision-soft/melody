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

func TestAuditSchema_TheTimeIndexIsAddedOverTablesBuiltWithoutItOnPostgres(t *testing.T) {
    database := pgLockDatabase(t)
    ctx := context.Background()

    tables := "pg_audit_time_probe, pg_audit_time_probe_transaction"
    t.Cleanup(func() { _, _ = database.NewRaw("DROP TABLE IF EXISTS " + tables).Exec(context.Background()) })
    if _, dropErr := database.NewRaw("DROP TABLE IF EXISTS " + tables).Exec(ctx); nil != dropErr {
        t.Fatalf("drop: %v", dropErr)
    }

    /* the option is turned on over tables an earlier boot built without it, then booted again */
    for _, timeIndexed := range []bool{false, true, true} {
        registry := melodyaudit.NewRegistry(melodyaudit.RegistryConfig{DefaultTable: "pg_audit_time_probe", TransactionTable: "pg_audit_time_probe_transaction", TimeIndexed: timeIndexed})
        if schemaErr := registry.EnsureSchema(newLockRuntime(), database); nil != schemaErr {
            t.Fatalf("ensure schema: %v", schemaErr)
        }

        for table, columns := range map[string]string{"pg_audit_time_probe": "created_at,id", "pg_audit_time_probe_transaction": "created_at"} {
            var found string
            if scanErr := database.NewRaw("SELECT COALESCE(string_agg(a.attname, ',' ORDER BY k.position), '') FROM pg_index i JOIN pg_class c ON c.oid = i.indexrelid JOIN pg_class t ON t.oid = i.indrelid JOIN LATERAL unnest(i.indkey::int2[]) WITH ORDINALITY AS k(attnum, position) ON true JOIN pg_attribute a ON a.attrelid = t.oid AND a.attnum = k.attnum WHERE t.relname = ? AND c.relname = ?", table, melodyaudit.TimeIndexName(table)).Scan(ctx, &found); nil != scanErr {
                t.Fatalf("read the index of %s: %v", table, scanErr)
            }

            expected := ""
            if true == timeIndexed {
                expected = columns
            }
            if expected != found {
                t.Fatalf("%s: expected the time index over %q, got %q", table, expected, found)
            }
        }
    }
}
