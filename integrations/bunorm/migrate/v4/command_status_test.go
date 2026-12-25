package migrate

import (
    "database/sql/driver"
    "encoding/json"
    "strings"
    "testing"

    "github.com/uptrace/bun/migrate"
)

func TestStatusCommand_ListsAppliedAndPendingMigrations(t *testing.T) {
    database, recorder := newFakeBunDatabase()
    recorder.queryHook = appliedMigrationRowsHook("20240101000000")

    runtimeInstance := newRuntimeWithDatabase(t, database)

    migrations := migrate.NewMigrations()
    migrations.Add(migrate.Migration{Name: "20240101000000", Comment: "create_users"})
    migrations.Add(migrate.Migration{Name: "20240202000000", Comment: "create_orders"})

    command := NewStatusCommand(migrations, resolvedDefaultOptions)

    rendered, runErr := runMigrationCommand(t, runtimeInstance, command, "--no-color")
    if nil != runErr {
        t.Fatalf("unexpected error: %s", runErr.Error())
    }

    if false == strings.Contains(rendered, "| manager | <default>") {
        t.Fatalf("missing manager detail in %q", rendered)
    }

    if false == strings.Contains(rendered, "| applied | 1") {
        t.Fatalf("missing applied count in %q", rendered)
    }

    if false == strings.Contains(rendered, "| status  | 1 pending") {
        t.Fatalf("missing pending count in %q", rendered)
    }

    appliedBlockIndex := strings.Index(rendered, "APPLIED")
    pendingBlockIndex := strings.Index(rendered, "PENDING")

    if 0 > appliedBlockIndex || 0 > pendingBlockIndex {
        t.Fatalf("missing APPLIED/PENDING blocks in %q", rendered)
    }

    if false == strings.Contains(rendered[appliedBlockIndex:pendingBlockIndex], "20240101000000") {
        t.Fatalf("applied migration not listed in the APPLIED block: %q", rendered)
    }

    if false == strings.Contains(rendered[pendingBlockIndex:], "20240202000000") {
        t.Fatalf("pending migration not listed in the PENDING block: %q", rendered)
    }
}

func TestStatusCommand_NoMigrationsWarns(t *testing.T) {
    database, _ := newFakeBunDatabase()
    runtimeInstance := newRuntimeWithDatabase(t, database)

    command := NewStatusCommand(migrate.NewMigrations(), resolvedDefaultOptions)

    rendered, runErr := runMigrationCommand(t, runtimeInstance, command, "--no-color")
    if nil != runErr {
        t.Fatalf("unexpected error: %s", runErr.Error())
    }

    if false == strings.Contains(rendered, "WARNING: no migrations found") {
        t.Fatalf("missing warning in %q", rendered)
    }
}

func TestStatusCommand_JsonFormatRendersOneMachineReadableDocument(t *testing.T) {
    database, recorder := newFakeBunDatabase()
    recorder.queryHook = appliedMigrationRowsHook("20240101000000")

    runtimeInstance := newRuntimeWithDatabase(t, database)

    migrations := migrate.NewMigrations()
    migrations.Add(migrate.Migration{Name: "20240101000000", Comment: "create_users"})
    migrations.Add(migrate.Migration{Name: "20240202000000", Comment: "create_orders"})

    command := NewStatusCommand(migrations, resolvedDefaultOptions)

    rendered, runErr := runMigrationCommand(t, runtimeInstance, command, "--format=json", "--verbosity=1")
    if nil != runErr {
        t.Fatalf("unexpected error: %s", runErr.Error())
    }

    var document map[string]any
    if unmarshalErr := json.Unmarshal([]byte(rendered), &document); nil != unmarshalErr {
        t.Fatalf("the output is not one json document: %v; got %q", unmarshalErr, rendered)
    }

    meta, hasMeta := document["meta"].(map[string]any)
    if false == hasMeta {
        t.Fatalf("the document carries no meta, got %q", rendered)
    }

    if command.Name() != meta["command"] {
        t.Fatalf("meta.command = %v, want %q", meta["command"], command.Name())
    }

    if nil != document["error"] {
        t.Fatalf("expected no error in the document, got %v", document["error"])
    }
}

func TestStatusCommand_JsonFormatReportsTheFailureInTheDocument(t *testing.T) {
    runtimeInstance := newRuntimeWithDatabase(t, nil)

    command := NewStatusCommand(migrate.NewMigrations(), CommandConfig{ManagerName: "missing", CommandPrefix: "db"})

    rendered, runErr := runMigrationCommand(t, runtimeInstance, command, "--format=json")
    if nil == runErr {
        t.Fatal("expected the unknown manager to fail the run")
    }

    var document map[string]any
    if unmarshalErr := json.Unmarshal([]byte(rendered), &document); nil != unmarshalErr {
        t.Fatalf("the failing output is not one json document: %v; got %q", unmarshalErr, rendered)
    }

    if nil == document["error"] {
        t.Fatalf("expected the failure inside the document, got %q", rendered)
    }
}

func TestStatusCommand_ShowsTheStandingMarkers(t *testing.T) {
    database, recorder := newFakeBunDatabase()
    applied := appliedMigrationRowsHook("20240101000000")
    recorder.queryHook = func(query string) ([]string, [][]driver.Value, error) {
        if true == strings.HasPrefix(query, "SELECT") && true == strings.Contains(query, "ranNotRecorded:") {
            return []string{"table_name"}, [][]driver.Value{{"ranNotRecorded:bun_migrations:20240202000000"}, {"rolledBackStillRecorded:bun_migrations:20240101000000"}}, nil
        }

        return applied(query)
    }

    migrations := migrate.NewMigrations()
    migrations.Add(migrate.Migration{Name: "20240101000000", Comment: "create_users"})
    migrations.Add(migrate.Migration{Name: "20240202000000", Comment: "create_orders"})

    rendered, runErr := runMigrationCommand(t, newRuntimeWithDatabase(t, database), NewStatusCommand(migrations, resolvedDefaultOptions), "--no-color")
    if nil != runErr {
        t.Fatalf("unexpected error: %s", runErr.Error())
    }

    ranIndex := strings.Index(rendered, "RAN BUT NOT RECORDED")
    rolledBackIndex := strings.Index(rendered, "ROLLED BACK BUT STILL RECORDED")
    if 0 > ranIndex || 0 > rolledBackIndex || false == strings.Contains(rendered[ranIndex:rolledBackIndex], "20240202000000") || false == strings.Contains(rendered[rolledBackIndex:], "20240101000000") {
        t.Fatalf("expected both marker blocks naming their migrations, got %q", rendered)
    }

    if false == strings.Contains(rendered, "--"+MigrateForceFlagName) {
        t.Fatalf("expected the warning to name the flag that clears the markers, got %q", rendered)
    }
}
