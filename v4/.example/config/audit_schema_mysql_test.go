package config

import (
    "context"
    "testing"

    melodyaudit "github.com/precision-soft/melody/integrations/bunorm/v4/audit"
)

func TestAuditSchema_EnsureSchemaIndexesTheTrailByRowAndByTransactionOnMySql(t *testing.T) {
    database := outboxSchemaTestDatabase(t)
    ctx := context.Background()
    t.Cleanup(func() { _, _ = database.NewRaw("DROP TABLE IF EXISTS audit_schema_probe, audit_schema_probe_transaction").Exec(context.Background()) })

    if _, dropErr := database.NewRaw("DROP TABLE IF EXISTS audit_schema_probe, audit_schema_probe_transaction").Exec(ctx); nil != dropErr {
        t.Fatalf("drop: %v", dropErr)
    }

    registry := melodyaudit.NewRegistry(melodyaudit.RegistryConfig{DefaultTable: "audit_schema_probe", TransactionTable: "audit_schema_probe_transaction"})
    for range 2 {
        if schemaErr := registry.EnsureSchema(outboxSchemaTestRuntime(ctx), database); nil != schemaErr {
            t.Fatalf("ensure schema: %v", schemaErr)
        }
    }

    indexed := map[string]string{}
    rows, queryErr := database.QueryContext(ctx, "SELECT index_name, GROUP_CONCAT(column_name ORDER BY seq_in_index) FROM information_schema.statistics WHERE table_schema = DATABASE() AND table_name = 'audit_schema_probe' AND index_name <> 'PRIMARY' GROUP BY index_name")
    if nil != queryErr {
        t.Fatalf("read the indexes: %v", queryErr)
    }
    defer rows.Close()

    for rows.Next() {
        var name, columns string
        if scanErr := rows.Scan(&name, &columns); nil != scanErr {
            t.Fatalf("scan: %v", scanErr)
        }
        indexed[name] = columns
    }

    if 2 != len(indexed) || "entity,entity_id" != indexed["audit_schema_probe_entity_idx"] || "transaction_id" != indexed["audit_schema_probe_transaction_idx"] {
        t.Fatalf("expected the trail indexed by row and by transaction once, got %v", indexed)
    }
}
