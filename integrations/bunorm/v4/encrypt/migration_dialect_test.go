package encrypt

import (
    "testing"

    "github.com/uptrace/bun/dialect"
)

func TestIsSupportedMigrationDialect_AdmitsMySqlAndPostgreSqlAlone(t *testing.T) {
    for name, supported := range map[dialect.Name]bool{dialect.MySQL: true, dialect.PG: true, dialect.SQLite: false, dialect.MSSQL: false, dialect.Invalid: false} {
        if supported != isSupportedMigrationDialect(name) {
            t.Fatalf("%s: expected supported %v", name, supported)
        }
    }
}

func TestRefuseUnsupportedMigrationDialect_LeavesANilDatabaseAlone(t *testing.T) {
    refuseUnsupportedMigrationDialect(nil, "unused", map[string]any{})
}
