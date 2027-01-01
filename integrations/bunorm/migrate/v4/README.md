# Melody Bun ORM migration commands (v4)

This module exposes Bun migrations as Melody v4 CLI commands ([`clicontract.Command`](../../../../v4/cli/contract/command.go)).

Import path: `github.com/precision-soft/melody/integrations/bunorm/migrate/v4`

It intentionally contains only:

- command construction and flag wiring (see [`Commands`](./register.go))
- Bun migrate execution per command

Your application is responsible for:

- registering a `*bunorm.ManagerRegistry` service and choosing the default manager (see the [bunorm README](../../v4/README.md))
- providing a `*migrate.Migrations` collection (your app-owned migrations package)
- choosing the migrations directory layout

## Install

```bash
go get github.com/precision-soft/melody/integrations/bunorm/migrate/v4@latest
```

## Usage

### 1) Define your migrations collection

```go
package migrations

import "github.com/uptrace/bun/migrate"

var Migrations = migrate.NewMigrations()
```

### 2) Register commands from a CliModule

Register the commands from a module that implements [`application/contract.CliModule`](../../../../v4/application/contract/cli_module.go):

```go
package main

import (
    "your/module/database/migrations"

    bunormmigrate "github.com/precision-soft/melody/integrations/bunorm/migrate/v4"
    melodybunorm "github.com/precision-soft/melody/integrations/bunorm/v4"
    applicationcontract "github.com/precision-soft/melody/v4/application/contract"
    kernelcontract "github.com/precision-soft/melody/v4/kernel/contract"
)

func (instance *YourModule) RegisterCliCommands(kernelInstance kernelcontract.Kernel, registrar applicationcontract.CliCommandRegistrar) {
    commands := bunormmigrate.Commands(
        migrations.Migrations,
        bunormmigrate.CommandConfig{
            CommandPrefix:              "db",
            ManagerFlagName:            "manager",
            ManagerRegistryServiceName: melodybunorm.ServiceManagerRegistry,
        },
    )

    for _, command := range commands {
        registrar.AddCliCommand(applicationcontract.CliCommandRegistration{Command: command})
    }
}
```

Or bundle it as a self-registering application module, so a single `RegisterModule` call contributes the commands instead of hand-writing `RegisterCliCommands`:

```go
app.RegisterModule(bunormmigrate.NewModule(bunormmigrate.ModuleConfig{
    Migrations: migrations.Migrations,
    Command:    bunormmigrate.CommandConfig{CommandPrefix: "db"},
}))
```

`NewModule` is available for the v1, v2, v3 and v4 bindings.

## Multiple database contexts

A binary with several databases declares one context per database and registers the module once; each context gets its own command family pinned to its manager in the shared registry:

```go
app.RegisterModule(bunormmigrate.NewModule(bunormmigrate.ModuleConfig{
    Contexts: []bunormmigrate.ContextConfig{
        {Name: "platform", Migrations: platformmigrations.Migrations},
        {Name: "payment", Migrations: paymentmigrations.Migrations},
    },
}))
```

This generates `db:platform:init|migrate|rollback|status|unlock|create` and the same family under `db:payment:*`. A context name is a lower-case ascii letter followed by lower-case ascii letters, digits, `_` or `-`; any other, a space, a colon or upper case among them, panics at registration naming it, since it is typed in the command names and is the default manager name. By convention a context's pinned manager name equals the context name (override with `Command.ManagerName`) and its prefix derives from the base prefix (`db:<name>`, override with `Command.CommandPrefix`); every context resolves against the one shared `*bunorm.ManagerRegistry`, so no `TypeRegistrationDisabled` juggling is needed. The pin only replaces the registry-default fallback — an explicit `--manager` flag still wins. `Contexts` composes with the legacy single-set `Migrations` field, which keeps its unprefixed commands. For hand-wired setups, `ContextCommands(contexts, baseConfig)` returns the same commands
without the module wrapper. A context left with a zero `ManagerRegistryServiceName`, `ManagerFlagName`, `UnlockTimeout` or `CreateTemplatePath` inherits it from the base config, then from the defaults, and a zero `CommandPrefix` derives `<base prefix>:<context name>`; it never inherits the base `ManagerName` pin, since a migration context must target its own database.

If you deliberately keep separate registries per context, set each context's `ManagerRegistryServiceName`; note that registering a second `*bunorm.ManagerRegistry` service needs `container.RegisterOptions{TypeRegistrationRelaxed: true}` (appended; by-type resolution then refuses the type as ambiguous) or `container.RegisterOptions{TypeRegistrationDisabled: true}` because the strict default refuses a duplicate service type.

## Command config

`Commands` and every command constructor accept a [`CommandConfig`](./option.go) value; a field left out takes its default, the three strings exported as `DefaultCommandPrefix`, `DefaultManagerFlagName` and `DefaultManagerRegistryServiceName`. The default registry name is `bunorm.ServiceManagerRegistry`, the constant a host registers its registry under.

- `CommandPrefix` (default `db`) controls the command namespace (`db:init`, `db:migrate`, …).
- `ManagerFlagName` (default `manager`) controls the manager-selection flag (`--manager`).
- `ManagerRegistryServiceName` (default `service.bunorm.manager_registry`) is the container service id of the `*bunorm.ManagerRegistry`. It selects which registry **instance** these commands resolve, not which implementation: they resolve the concrete `*bunorm.ManagerRegistry`, because `bunorm` publishes no registry contract for them to depend on instead. Point it at a second registry to give a context its own set of managers; there is no door here for substituting a registry of your own.
- `ManagerName` (default empty) pins the manager used when the `--manager` flag is absent; empty falls back to the registry default.
- `UnlockTimeout` (a `bound.Duration`, 5s when left out, at least 1ms, unlimited refused) bounds the release of the migration lock after `db:migrate` and `db:rollback`, and the write of the marker of a migration that ran but was not recorded. Both run detached from the command's context, so an interrupted run still frees the lock row and still leaves its marker, and the exit waits on it, which is why it cannot be unlimited. A value outside the rule panics at registration naming `CommandConfig.UnlockTimeout`; a migration context inherits the base config's value unless its own `Command` sets one.

- `CreateTemplatePath` (default empty) is the default of `db:create --template`, for a team that always writes its migrations from one template; empty writes bun's own template. A `--template` given on the run is the value. See "A template of your own".

## A template of your own

`db:create --template <file>` (`CreateTemplateFlagName`) renders the migration from a [`text/template`](https://pkg.go.dev/text/template) file, its path relative to the working directory, against `CreateTemplateData`:

- `Name`: the migration name as given;
- `Version`: the timestamp that prefixes the file name, `20060102150405` in UTC;
- `PackageName`: `migrations`, the package bun's own template declares.

The file is read, parsed with `missingkey=error`, executed and judged by `go/parser` as a whole source file before anything is written: a template that cannot be read, does not parse, names a field `CreateTemplateData` does not carry, or renders something that is not a Go source file (an empty rendering, one without a package clause, bare statements) is refused naming the file under `template`, and no file is left. bun writes the file under its own name and directory, and the command replaces it at once with the rendering under that name's version through an atomic write; if that write fails, bun's file is removed, so a failed run leaves no file. The rendered bytes are written as the template wrote them, so the template keeps its own indentation. Without the flag and without `CreateTemplatePath` the file is bun's template, byte for byte.

```go
package {{.PackageName}}

import (
    "context"

    "github.com/uptrace/bun"
)

/* {{.Name}}, version {{.Version}} */
func init() {
    Migrations.MustRegister(
        func(ctx context.Context, database *bun.DB) error {
            return nil
        },
        func(ctx context.Context, database *bun.DB) error {
            return nil
        },
    )
}
```

```bash
go run . db:create --template .dev/migration.go.tmpl add_invoice_index
```

## Table names

The two tables bun keeps, the applied migrations and the migration lock, are named by two `.env` keys the module declares, one pair for every command of the process, every migration context included:

| key                                      | parameter                                | default               |
|------------------------------------------|------------------------------------------|-----------------------|
| `MELODY_BUNORM_MIGRATE_MIGRATIONS_TABLE` | `melody.bunorm.migrate.migrations_table` | `bun_migrations`      |
| `MELODY_BUNORM_MIGRATE_LOCKS_TABLE`      | `melody.bunorm.migrate.locks_table`      | `bun_migration_locks` |

The defaults are bun's own names, not `melody_*`, on purpose: a renamed default would make `db:migrate` on an existing database see no history and replay every migration. The two keys are the door for an application that wants the prefix.

The keys are the one source of the names: `ModuleConfig.KeyDefaults{MigrationsTable, LocksTable}` sets only what a key reads when no `.env` file sets it, an empty field taking bun's name. A value that is not a plain identifier, `[A-Za-z_][A-Za-z0-9_]*` of at most 64 bytes, fails the boot with `a declared environment key is refused`, the error's context naming the key; `NewModule` refuses such a default, and two defaults naming one table, naming the field. Two keys naming one table, letter case aside, are refused at the command's run, before the database is opened. A host that builds the commands without the module declares the keys through `EnvironmentKeys(defaults)` from its own module; commands driven outside an application, with no configuration service, act on bun's names. Every message that names a table, the held lock, the failed release and a migration that ran but was not recorded, names the configured one.

`Commands` refuses a `nil` migration set rather than answering with no commands: the silence left a caller believing it had registered the family and finding out at invocation time, as "unknown command". `NewModule` gates its own optional set before calling, so a binary that registers only `Contexts` never reaches the refusal — and a `ModuleConfig` carrying neither `Migrations` nor `Contexts` is itself refused by name at registration.

## Commands

All commands accept the standard Melody output flags. Under `--format=json` a command accumulates its output and renders one machine-readable JSON envelope on a single line — the failure included — instead of the plain-text output; `--format=json-pretty` renders the same document indented for reading by hand, and `--verbose` and `--no-color` shape the plain-text output alone. The per-query lines a migration prints through `RunQueries` (or `Up` / `Down`) follow the same flags: the command hands its posture to the migrations through the context the migrator passes them, so **pass the context you are given** on to `RunQueries` itself: the skeleton `db:create` writes without `--template` is bun's default template, and it runs no query and prints its own line to standard output. The `RunnerOptions` it takes is the migration's own say: `RunnerOptions{}` prints as the command prints, a `Writer` replaces the command's, and `NoColor: true` prints plain under a colour posture, while nothing
turns colour on under `--no-color`. A migration that drops the context prints to standard output, and under `--format=json` those lines land in the middle of the document, so a migration that runs under the command passes its context on. `RunQueries` runs the queries in order, printing each under the direction and the migration's name, and stops at the first failure, naming the step. It takes that context, never a runtime, since its caller is a bun migration function, whose signature is bun's.

The JSON document therefore carries every block the command produces at any verbosity: `--verbose` never shapes it. Its keys are stable — `data.details`, `data.migrations.applied`, `data.migrations.pending`, `data.migrations.rolledBack`, `data.migrations.ranNotRecorded`, `data.migrations.rolledBackStillRecorded`, `data.migrations.rollbackGroup`, `data.database`, `data.files`, `data.messages` — and are not the headings the text blocks print. `data.migrations.rollbackGroup` lists the migrations of the group a failed `db:rollback` was walking. A block with no entry is absent from the document, never an empty `[]`, so a consumer reads a missing key as none. `data.database.database` is JSON `null` when the connection reports no current database, where the text block renders `<null>`. One consequence is worth knowing: a JSON run performs the database-identity query a text run only performs under `--verbose`.

The plain-text rendering escapes every control character visibly — the named C0 ones as `\n`, `\r`, `\t`, every other C0 one, DEL and the C1 block as `\xNN`, and the Unicode line and paragraph separators as `\uNNNN`, as are the bidirectional controls U+202A–202E and U+2066–2069 and the zero-width U+200B–200F — in every string the commands did not write themselves — the error text off the wire, the query names, the identity block the server answers and the migration names — and it does so before the table cells are measured, so the alignment counts the escaped spelling. A failed query prints its name and its error, never the statement, which may carry a secret into a CI or deploy log; a refusal by the server keeps its error number and SQLSTATE and withholds the server's message, which may quote the statement, on the output and in the error the run returns. A byte that is not valid UTF-8 is rendered as `\xNN` of that byte, so a raw C1 introducer off the wire is shown rather than passed
through or replaced by U+FFFD. The JSON rendering is the framework printer's, which spells the C1 block the encoder leaves raw as `\u00NN` escapes; a byte that is not valid UTF-8 reaches the document as U+FFFD, the encoder's documented answer.

The verbose `DATABASE` block is answered for MySQL and for PostgreSQL. Over a unix socket — the connection a local migration is most likely to take — PostgreSQL reports no server address, so the host reads `<local socket>`.

The five commands that reach the database, every one but `db:create`, run on the migration connection the registry's provider opens through `bunorm.Provider.OpenForMigration`, handed the run's runtime, so a run cancelled before it reaches the database refuses before the dial: the request pool carries driver deadlines sized for requests, and a DDL statement that legitimately runs past them is cut mid-statement. The manager label says so — `(dedicated migration connection)`.

The manager can be selected with `--<managerFlagName>`. Without the flag the `ManagerName` pin from the registration options is used, and only an empty pin falls back to the registry default — which is the point of pinning one manager per command set, so a multi-context binary cannot migrate the wrong database by omitting the flag.

With the default prefix (`db`):

- `db:init` — initializes the migrations tables.
- `db:migrate` — applies pending migrations. A migration whose `Up` or `Down` panics fails its command like a migration that answers an error: the panic is its error (`migration panicked`, the panic value in its context, an error-valued panic as its cause), the migrations applied before it are reported under `data.migrations.applied` and the lock is released; an `exception.Exit` keeps its panic and its exit code. A migration whose `Up` ran and whose mark in the migrations table failed is reported under `data.migrations.ranNotRecorded`, and the run writes a marker for it, a row `ranNotRecorded:<migrations table>:<name>` of the locks table beside bun's lock row; while a marker stands, the next `db:migrate` is refused before any `Up`, naming the migrations and the `--force` flag (`migrate.MigrateForceFlagName`), since running it again is what the report forbids. A mark that landed and only lost its answer is read back and reported as applied, with no marker. Check that its row is still
  missing and insert it in the migrations table, or roll its change back by hand, then run with `--force`, which deletes the markers and migrates. The marker is written detached from the command's context, under `UnlockTimeout`, so a stop that cancels the run between the `Up` and the mark still leaves it. A marker the failed run could not write, the connection having died with the mark, is said in a warning, and the next run does not refuse: no process can write it then.
- `db:rollback` — rolls back the last migration group. It is refused when the last applied group holds a migration this binary does not register, as after an older release was put back, since bun would undo an earlier group: roll back with the release that applied the group, or run with `--force`, which rolls the earlier group back and clears the markers. Two migration sets over one table meet the same refusal: give each its own database. With none of its own migrations applied it answers `no migrations to rollback`. It is also refused while a marker stands, naming the migrations and the remedy, until run with `--force`, which deletes the markers and rolls back. A rollback whose `Down` ran and whose un-mark in the migrations table failed is reported under `data.migrations.rolledBackStillRecorded`, with a warning not to roll it back again, an un-mark that landed and only lost its answer excepted, and the run writes a marker for it, `rolledBackStillRecorded:<migrations table>:<name>`,
  which `db:migrate` refuses on too: delete its row from the migrations table or apply its change again by hand, then run with `--force`. When the migrations table cannot be read after that failure either, the group is reported under `data.migrations.rolledBackPossiblyStillRecorded` with a warning not to roll back again before checking the table, and no marker is written.
- `db:status` — shows applied and pending migrations, the applied ones this binary does not register under `unregistered`, and the standing markers under `ranNotRecorded` and `rolledBackStillRecorded`, with the remedy in a warning.
- `db:unlock` — unlocks the migrations table. A refused migration lock reads as held only from bun's own row for this migrations table, never from a marker or another set's lock, and a locks table that cannot be read names `db:init` for a database whose tables were never created. It clears the lock whatever holds it, so it is run only once no migration is running against the database: a lock a live run holds, cleared, lets a second run apply the same set beside it. The failure of a run that could not release its lock names the table and this command.
- `db:create <migration-name>` — creates a Go migrations file; the name is one argument, a name given in several words refused.

`db:create`, `db:init`, `db:migrate`, `db:rollback` and `db:unlock` journal a report the writer lost after their result landed, the file written or the change made, and exit 0, since a re-run would create a second migration or act a second time; `db:status`, whose report is its result, fails on it.

Every command that reaches the database — `db:create` writes its file from the migrations collection alone and opens nothing — runs on the registry's DEDICATED migration connection — with the `mysql` and `pgsql` providers a pool with the driver's read and write deadlines lifted, so a DDL statement that legitimately runs for minutes is not cut mid-statement — and releases its hold on the way out through the registry's `CloseMigrationDatabase`. That connection recycles nothing by design, so leaving it memoized meant a migration run at the boot of a process that goes on to serve requests kept a deadline-less connection open for the life of that process. A provider whose migration door answers the very pool the registry holds for the name shares that pool, which belongs to the application: the release leaves it untouched.

`db:create` finishes bun's write ATOMICALLY. Bun creates the file with a single `os.WriteFile` straight onto the destination, so a crash, a full disk or a killed process partway through leaves a truncated Go file in the migrations directory — one that does not compile, under a timestamped name whose place in the sequence looks entirely legitimate. Taking the write away from bun is not possible, since the directory it writes into is unexported; what the command does instead is write the same content into a temporary neighbour named `.melody-migrate-*.tmp`, which fits one path component whatever the migration's name, fsync it, rename it over the destination and fsync the DIRECTORY, so a command that reports success has left a whole and durable file behind. A failure before the rename removes that temporary neighbour and nothing else; a crash before that point leaves bun's partial file — and no success report, which is the answer a failed create has always given. The rewrite keeps the
mode the destination carries — bun's 0644 as narrowed by the process umask — rather than stamping 0644 over it. When the rename landed and only the directory fsync failed, the command succeeds with a warning naming the file and that its entry may not survive a crash: a failure verdict would send the operator to run it again and create a second migration beside a whole first one. The name itself is held to `^[0-9a-z_-]+$` before it reaches bun, so a path separator or a parent reference never touches the filesystem.
