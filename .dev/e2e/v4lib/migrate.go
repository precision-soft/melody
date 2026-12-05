package main

import (
    "context"
    "io"

    migrate "github.com/precision-soft/melody/integrations/bunorm/migrate/v4"
    bunmigrate "github.com/uptrace/bun/migrate"
)

/* runMigrateCheck drives the v4 migrate runner against a live postgres: an up migration creates and seeds a table, a read back proves it landed, and the down migration drops it; then the command families of a multi-database binary, one per context */
func runMigrateCheck(dsn string) {
    ctx := context.Background()

    database := openPostgres(dsn)
    defer database.Close()

    const table = "melody_e2e_v4_migrate"
    quiet := migrate.RunnerOptions{Writer: io.Discard}

    up := []migrate.Query{
        {Name: "drop-if-exists", Sql: "DROP TABLE IF EXISTS " + table},
        {Name: "create-table", Sql: "CREATE TABLE " + table + " (id BIGINT PRIMARY KEY, label TEXT NOT NULL)"},
        {Name: "seed-row", Sql: "INSERT INTO " + table + " (id, label) VALUES (1, 'migrated')"},
    }
    if upErr := migrate.Up(ctx, database, "e2e_create_"+table, up, quiet); nil != upErr {
        fail("v4 migrate: up: %v", upErr)
    }

    var label string
    if scanErr := database.QueryRowContext(ctx, "SELECT label FROM "+table+" WHERE id = 1").Scan(&label); nil != scanErr || "migrated" != label {
        fail("v4 migrate: the seeded row read back %q (%v), wanted 'migrated'", label, scanErr)
    }
    pass("v4 migrate up created and seeded %q on live postgres", table)

    down := []migrate.Query{{Name: "drop-table", Sql: "DROP TABLE " + table}}
    if downErr := migrate.Down(ctx, database, "e2e_drop_"+table, down, quiet); nil != downErr {
        fail("v4 migrate: down: %v", downErr)
    }

    var stillExists bool
    if existsErr := database.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM information_schema.tables WHERE table_name = '"+table+"')").Scan(&stillExists); nil != existsErr || true == stillExists {
        fail("v4 migrate: after the down migration the table exists=%v (%v)", stillExists, existsErr)
    }
    pass("v4 migrate down rolled the schema back (table dropped)")

    runMigrateContextCheck()
}

/* runMigrateContextCheck: a multi-database binary gets one command family per context, each under a prefix of its own, and a base prefix carries into every family */
func runMigrateContextCheck() {
    contexts := []migrate.ContextConfig{
        {Name: "crm", Migrations: bunmigrate.NewMigrations()},
        {Name: "billing", Migrations: bunmigrate.NewMigrations(), Command: migrate.CommandConfig{ManagerName: "billing-replica"}},
    }

    names := map[string]bool{}
    commands := migrate.RegisterContextCommands(contexts, migrate.CommandConfig{})
    for _, command := range commands {
        if true == names[command.Name()] {
            fail("v4 migrate contexts: command %q was registered twice across contexts", command.Name())
        }

        names[command.Name()] = true
    }

    for _, wanted := range []string{"db:crm:migrate", "db:crm:rollback", "db:crm:status", "db:billing:migrate", "db:billing:rollback", "db:billing:status"} {
        if false == names[wanted] {
            fail("v4 migrate contexts: command %q was not registered", wanted)
        }
    }
    pass("v4 migrate registered one distinct command family per context (%d commands)", len(commands))

    prefixedNames := map[string]bool{}
    for _, command := range migrate.RegisterContextCommands(contexts, migrate.CommandConfig{CommandPrefix: "schema"}) {
        prefixedNames[command.Name()] = true
    }
    if false == prefixedNames["schema:crm:migrate"] || false == prefixedNames["schema:billing:migrate"] {
        fail("v4 migrate contexts: the base command prefix did not carry into the per-context families")
    }
    pass("v4 migrate honoured the base command prefix across contexts (schema:<context>:migrate)")
}
