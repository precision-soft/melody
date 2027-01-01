# Changelog

All notable changes to `precision-soft/melody/integrations/bunorm/migrate/v4` will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

## [v4.0.0-rc.2] - 2027-01-06 - Second Release Candidate of the Fourth Major

The second release candidate of this integration's fourth major, built against `github.com/precision-soft/melody/v4` `v4.0.0-rc.2`. Its API stays frozen: until `v4.0.0` a change to it is a defect repair or a listed freeze exception.

### Fixed

- **Behavioural change** — `command_rollback.go`, `command_status.go`: `db:rollback` is refused, naming them, when the last applied group holds migrations this binary does not register, until run with `--force`; from an older release it undid the group before and answered success. `db:status` lists them under `unregistered`.
- `command_rollback.go`: a rollback whose row deletion landed and only its answer was lost no longer names the migration below it, whose `Down` never ran, as rolled back but still recorded. The operator was told to delete that row, after which `db:migrate` ran its `Up` a second time.
- `command_migrate.go`: a migration whose row landed and only its answer was lost is reported as applied, with no marker; the command asked for the row to be inserted by hand, and a second row outlives a rollback, whose next run executes the `Down` again.

## [v4.0.0-rc.1] - 2026-12-15 - First Release Candidate of the Fourth Major

The first release candidate of this integration's fourth major, built against `github.com/precision-soft/melody/v4` `v4.0.0-rc.1`. Its API is frozen from this release: until `v4.0.0` a change to it is a defect repair.

### Added

- `output.go`: `OutputWarningCode`, `migrate.warning`, and `OutputFailedCode`, `migrate.failed`, the codes a command's JSON envelope carries its warnings and a failed run's error under.
- `command_create.go`, `option.go`: `db:create --template <file>` (`CreateTemplateFlagName`) renders the migration from a `text/template` against `CreateTemplateData`, refused before any write when it does not parse, render, or render a whole Go source file, and a failed final write leaving no file; `CommandConfig.CreateTemplatePath` is the flag's default.
- **Behavioural change** — `command_migrate.go`, `option.go`: a `db:migrate` whose last migration ran but was not recorded writes a marker row, `ranNotRecorded:<migrations table>:<name>`, in the locks table, and while a marker stands the next `db:migrate` is refused before any `Up`, naming the migrations and the flag; `--force` (`MigrateForceFlagName`) deletes the markers and migrates. The marker is written detached from the command's context, under `CommandConfig.UnlockTimeout`, so a stop cancelling the run between the `Up` and the mark still leaves it; a marker that cannot be written is said in a warning.
- This major includes every change of the third major up to v3.2.0; that history is in the third major's changelog.
- `option.go`: `CommandConfig.UnlockTimeout`, the budget of the migration lock's release after a run and of a ran-but-not-recorded marker's write, 5s when left out as the constant was, at least 1ms, unlimited refused, a value outside the rule panicking at registration naming the field; a migration context inherits the base config's value unless its own `Command` sets one.
- `option.go`: `DefaultManagerRegistryServiceName`, `DefaultManagerFlagName` and `DefaultCommandPrefix`, the defaults a `CommandConfig` field takes when left out.
- `parameter.go`, `module.go`: the keys `MELODY_BUNORM_MIGRATE_MIGRATIONS_TABLE` and `MELODY_BUNORM_MIGRATE_LOCKS_TABLE` name the two tables bun keeps, `bun_migrations` and `bun_migration_locks` when unset, one pair for every command of the process; the module declares them, `ModuleConfig.KeyDefaults` their defaults, `EnvironmentKeys(defaults)` for a host that builds the commands without it; a value that is not a plain identifier of at most 64 bytes fails the boot, the error's context naming the key, two keys naming one table are refused at the run before the database is opened, and every message that names a table names the configured one.
- `module.go`: the module's name is the exported constant `ModuleName`, so an application names it as a constant.

### Changed

- **Behavioural change** — `base_command.go`: a migration whose `Up` or `Down` panics fails its command with `migration panicked` (the panic value in the context, an error-valued panic as the cause) instead of ending the process: bun answers its walked group, so the migrations applied before the panic are reported under `data.migrations.applied`, and the lock is released; an `exception.Exit` keeps its panic and its code.
- **Behavioural change** — `context.go`: `ContextConfig.Name` is refused at registration unless it is a lower-case ascii letter followed by lower-case ascii letters, digits, `_` or `-`, since it is typed in `db:<name>:*` and is the default manager name.
- **Behavioural change** — `control_character.go`: the plain-text rendering also escapes the bidirectional controls U+202A–202E and U+2066–2069 and the zero-width U+200B–200F as `\uNNNN`, so a server's text cannot reorder what the terminal shows.
- `command_create.go`: **Behavioural change**: `db:create` refuses a migration name given in several arguments, `db:create add invoice index`, where it kept the first word and dropped the rest; the readme names the five commands that reach the database, `db:create` opening none.
- **Breaking** — `command_create.go`: `NewCreateGoCommand` is renamed `NewCreateCommand`, after the `*CreateCommand` it returns, as every other constructor of the family is named after its type.
- **Breaking** — `go.mod`: the module requires go 1.26, its go directive raised from `1.25.0` to `1.26.0`, the floor the whole fourth major declares; a consumer builds it with Go 1.26 or later.
- `db:create` finishes its file through the framework's `atomicfile.Write`, its directory-sync warning reading `atomicfile.ErrDirectorySync`, and the typed-nil checks read `exception.IsNil`; the behaviour is unchanged.
- `parameter.go`: a parameter is read through `Parameter.Text`, the framework's `Parameter.String` being removed.
- **Behavioural change** — `command_rollback.go`, `command_status.go`, `command_migrate.go`, `option.go`: `db:rollback` is refused while a migration of an earlier run stands as ran but not recorded, naming it and the remedy, until run with `--force`, which clears the marker; a rollback whose Down ran and whose un-mark failed writes a `rolledBackStillRecorded:<migrations table>:<name>` marker with a warning, which `db:migrate` refuses on too; `db:status` lists the standing markers. See `UPGRADE.md`.
- **Behavioural change** — `migrate.go`: a failed query prints its name and its error, never the statement, which may carry a secret into a deploy log; `RunQueries` answers an `exception.Error` naming the migration, the direction, the step and the query, the driver failure its cause. See `UPGRADE.md`.
- **Behavioural change** — `command_init.go`, `command_migrate.go`, `command_rollback.go`, `command_unlock.go`, `output.go`: a report the writer lost after the change landed is journaled and the run exits 0, as `db:create` does, where the run failed and invited a repeat; `db:status` keeps the refusal. See `UPGRADE.md`.
- `base_command.go`, `command_create.go`, `database_identity.go`, `migrate.go`, `output.go`: the refusals are `exception.NewError`, the database is named `database`, and the error document reads the cause chain to `exception.DefaultCauseChainDepth`.
- **Breaking** — `migrate.go`, `option.go`, `context.go`, `module.go`, `README.md`: `RunnerOption` is `RunnerOptions`, the struct `RunQueries`, `Up` and `Down` take per call, and `Options`, the struct the command constructors, `RegisterCommands` and `RegisterContextCommands` take, is `CommandConfig`; `ContextConfig.Options` and `ModuleConfig.Options` are `Command`; the unlock budget's refusal names `CommandConfig.UnlockTimeout`. No field and no behaviour changed.
- **Breaking** — `option.go`: `DefaultManagerRegistryServiceName` is `service.bunorm.manager_registry`, where it was `service.database.manager.registry`, the container's one service-name grammar; a registry registered under the old name is named through `ManagerRegistryServiceName` or moved to the new one.
- **Breaking** with the framework: the fourth major's runtime is read from `v4/container/contract` and built through `v4/container/runtime`, a runtime resolving through its scope only; `runtime.New` and `Runtime.Container()` are gone. See the framework's `UPGRADE.md`.
- `base_command.go`, `command_create.go`: the migration commands resolve the manager registry under their run's context, the fourth major's resolver form.
- **Behavioural change** — `base_command.go`: the migration commands hand their run's runtime to the registry's `MigrationDatabase`, so a cancelled run refuses before the dial; every run is on the provider's migration connection, labelled `(dedicated migration connection)`, and releases its hold through `CloseMigrationDatabase`, which leaves a pool the registry shares by identity open.
- **Breaking** — `migrate.go`: `RunQueries`, `Up` and `Down` take a `RunnerOptions` last; `RunQueriesWithOption`, `UpWithOption` and `DownWithOption` are removed.
- **Breaking** — `migrate.go`, `command_migrate.go`, `command_rollback.go`: `DefaultRunnerOption` and `SetDefaultRunnerOption` are removed with the process-wide fallback they fed, which the migrate and rollback commands installed for the length of their run; the context the migrator hands every migration is the one channel from a command to its migrations, and a migration that drops it prints to standard output.
- **Breaking** — `option.go`: `DefaultOptions()` is removed; `CommandConfig{}` takes every default at `RegisterCommands` and at every command constructor, where a constructor called directly kept its empty strings.
- **Behavioural change** — `migrate.go`: `RunnerOptions{}` prints as the running command prints, a nil `Writer` the command's writer, `NoColor` false the command's colour, where a zero option handed to the `WithOption` doors forced colour under `--no-color`; `NoColor: true` still prints plain.

- `output.go`: the log records are built through `exception.LogContext(err, exception.LogContextOptions{...})`, the fourth major's form, which takes the extra context in a struct; nothing of this module's own surface changes.
- **Breaking** — `migrate.go`: `Query.SQL` is renamed `Query.Sql`; nothing else changes.
- **Breaking** — `command_init.go`: `InitCommand` and `NewInitCommand` are renamed `InitializeCommand` and `NewInitializeCommand`; the command keeps its name.
- **Breaking** — `parameter.go`, `option.go`: the environment key constants are `MigrationsTableKey` and `LocksTableKey` (were `KeyMigrationsTable`, `KeyLocksTable`), and `CommandConfig.ManagerRegistryServiceName`, where it was `ManagerRegistryServiceId`, and `DefaultManagerRegistryServiceName` name the registry's service, the default defined from `bunorm.ServiceManagerRegistry`, its value `service.bunorm.manager_registry`; the `MELODY_BUNORM_MIGRATE_*` keys do not change. See the core `UPGRADE.md`.
- **Breaking** — `register.go`: `Commands(migrations, config)` and `ContextCommands(contexts, config)` build and answer the command families, where they were `RegisterCommands` and `RegisterContextCommands`, names that registered nothing; the sibling in `encrypt` is `Commands`. See the core `UPGRADE.md`.
- **Breaking** — `module.go`: `Module.RegisterCliCommands(kernelInstance, registrar)` adds the migrate commands through the `applicationcontract.CliCommandRegistrar` it is handed and answers nothing, following the fourth major's `CliModule`; a hand-wired hook adds each command of `Commands` or `ContextCommands`.

### Fixed

- `command_create.go`: a `db:create` without `--template` whose final rewrite fails before its rename removes bun's file, as the template branch did, so a re-run creates one migration, not a second.
- `command_rollback.go`: a rollback whose un-mark failed and whose migrations table cannot be read afterwards reports the group under `rolledBackPossiblyStillRecorded` with a warning not to roll back again before checking the table, where it reported nothing and the next `db:rollback` ran the same `Down` again.
- `context.go`: a migration context inherits `CommandConfig.CreateTemplatePath` from the base config handed to `RegisterContextCommands` unless it sets its own, as it inherits `UnlockTimeout`, where its `db:<name>:create` wrote bun's template.
- `base_command.go`: every command constructor, `NewInitializeCommand`, `NewMigrateCommand`, `NewRollbackCommand`, `NewStatusCommand`, `NewUnlockCommand` and `NewCreateCommand`, refuses a nil migration set with a panic at construction, as `RegisterCommands` does, where the command failed only at its invocation.
- `README.md`: the stable JSON keys list `data.migrations.rolledBackStillRecorded` and `data.migrations.rollbackGroup`, and say a block with no entry is absent rather than `[]`.
- `migrate.go`: a migration statement the server refuses is reported by `RunQueries`, `Up` and `Down` with its error number and SQLSTATE and without the server's message, `the server's message is withheld: it may quote the statement` in its place, on the output, in the returned error and so in the journal and the JSON output, a PostgreSQL error read through its `SQLState()` or its fields, a MySQL one through the `Error <number> (<SQLSTATE>):` its text opens with, where the server's message, which may quote the statement and a credential in it, was printed and returned; any other failure is reported as it is.
- `command_migrate.go`: a refused migration lock reads as held only from bun's row for its own migrations table, where a marker or another set's lock row named the unlock command; a locks table that cannot be read names `db:init`.
- `output.go`: the name column of a migrations listing follows the longest name, counted in runes, bounded by `Options.TableMaxWidth`, a longer name wrapping onto continuation rows, where every name was cut at 46 characters and two names sharing their first 46 printed alike.
- `output.go`: the DETAILS and DATABASE blocks follow the same rule, the value column fitting the longest value, bounded by `Options.TableMaxWidth`, a longer value wrapping onto rows under an empty key, where a migration name was cut at 46 characters and a host, a user or a version at 15.
- output: a migration's error whose `Unwrap` chain reaches itself no longer holds the command that renders it.

### Security

- `go.mod`: `golang.org/x/sys` is raised from `v0.41.0` to `v0.44.0`, the version that fixes GO-2026-5024, with the framework's requirement, and `github.com/joho/godotenv`, which the module's build needs with the workspace off, is listed.

### Documentation

- `README.md`: what a migration context inherits from the base config, and that it never inherits the base manager pin; the GoDoc keeps one short line. The readme also states how `RunQueries` runs and stops, and the GoDoc of `RunQueries`, `RunnerOptions` and the register doors keeps one short line.

[Unreleased]: https://github.com/precision-soft/melody/compare/integrations/bunorm/migrate/v4.0.0-rc.2...HEAD

[v4.0.0-rc.2]: https://github.com/precision-soft/melody/compare/integrations/bunorm/migrate/v4.0.0-rc.1...integrations/bunorm/migrate/v4.0.0-rc.2

[v4.0.0-rc.1]: https://github.com/precision-soft/melody/releases/tag/integrations/bunorm/migrate/v4.0.0-rc.1
