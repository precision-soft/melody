# Cron generator — Melody v4 binding

Melody v4 binding for the [`precision-soft/melody/integrations/cron`](..) crontab generator. See the [umbrella README](../README.md) for the full design, configuration parameters, cascade rules, per-command overrides, custom heartbeat command, [template customization](../README.md#customizing-the-template) (plug your own `Template` for Kubernetes / Supervisor / ...) and footguns.

## Install

```bash
go get github.com/precision-soft/melody/integrations/cron/v4@latest
```

## Import paths

```go
import (
    melodyapplicationcontract "github.com/precision-soft/melody/v4/application/contract"
    melodyclicontract "github.com/precision-soft/melody/v4/cli/contract"
    melodycron "github.com/precision-soft/melody/integrations/cron/v4"
    melodykernelcontract "github.com/precision-soft/melody/v4/kernel/contract"
)
```

## Quick wiring

See the [umbrella README](../README.md#configuration-parameters) for the full wiring walk-through (`cron.Configuration` registry, parameter cascade, per-command overrides). The same examples apply with the import paths above, except three things: on this major the module declares the keys that feed the parameters (see [Keys](#keys)), and `RegisterDefaultParameters` and `WithDefaultParameters` do not exist; the module is the one door that builds the generator, `NewGenerateCommand` and `cron.EnvironmentKeys` being unexported and `GenerateCommand.RegisterTemplate` and the `Commands(configuration)` helper removed, since a generator built by hand would run with keys nobody declared; and the template contract carries the ownership line and the user column (see [Templates](#templates)).

One `RegisterModule` call contributes the crontab-generation command and declares the module's keys; `ModuleConfig.Configuration` is a factory evaluated at command-registration time, when the kernel exists:

```go
app.RegisterModule(melodycron.NewModule(melodycron.ModuleConfig{
    Configuration: func(kernelInstance melodykernelcontract.Kernel) *melodycron.Configuration {
        return configuration
    },
    KeyDefaults: melodycron.KeyDefaults{User: "www-data"},
}))
```

## Running on several replicas

The in-process runner (`melody:cron:run`) runs each tick of an entry on one replica. Before it runs a due entry it acquires a marker named `<KeyPrefix><command name>:<digest>:<unix minute>`, the digest covering the command name, the schedule and the arguments, and keeps it past the run for the hold, so a replica evaluating that minute later lists the entry under `skipped` in the minute's document, an empty list when nothing was skipped. A minute of skips only is as silent as an idle one unless `--report-idle` is passed. It is at most one attempt per tick: a tick whose winner failed, timed out or crashed is spent and is not retried elsewhere.

Three wirings: nothing, and an application that registers `service.lock.locker` is deduplicated through it, the locker looked up once per `Run` in the run's scope, and again at each tick while that lookup fails; `RunnerConfig.TickDedup.Locker` names one; `RunnerConfig.TickDedup.Disabled` turns the dedup off. With neither a named nor a registered locker the runner deduplicates nothing, its `cron runner drives the scheduled entries` record lists every entry `"tickDedup": "off"` with no `tickDedupHold`, and `Run` writes one warning, its code `cron.tickDedup.noLocker` (`BootWarningNameTickDedupNoLocker`); over a locker that does not answer `lockcontract.SharedLeaseLocker` `Run` writes one warning, its code `cron.tickDedup.lockerNotSharedLease` (`BootWarningNameTickDedupLockerNotSharedLease`), naming the locker's type (`locker`), the type a lazy locker resolved to (`resolvedLocker`), the window and where the locker came from; a locker that cannot be asked, its resolution or its answer
failing, makes `Run` write `cron.tickDedup.lockerAskFailed` (`BootWarningNameTickDedupLockerAskFailed`) naming the cause
instead, and the first tick whose claim reaches the
locker asks it once more and follows the `lockerNotSharedLease` rule. Under `--once` every invocation is a `Run` and writes its warning, so a runner a system cron launches each minute writes it each minute. The module declares the three codes through `DeclareRunnerBootWarnings`, so `MELODY_BOOT_WARNINGS_IGNORED` may list them; an application that registers `NewRunnerCommand` without the module calls `DeclareRunnerBootWarnings(registrar)` from its own `BootWarningModule`, or a listed code is refused as one nobody writes.

| Door                                                                      | Default                                                                                                              |
|---------------------------------------------------------------------------|----------------------------------------------------------------------------------------------------------------------|
| `RunnerConfig.TickDedup.Disabled`                                         | `false`, on                                                                                                          |
| `EntryConfig.TickDedup.Disabled`                                          | `false`: the entry follows the runner; `true` runs it on every replica, the door for a job per-replica by nature     |
| `RunnerConfig.TickDedup.Locker`                                           | the registered `service.lock.locker`; a typed nil refused                                                            |
| `RunnerConfig.TickDedup.KeyPrefix`                                        | `<namespace>:cron:tick:`, `melody:cron:tick:` under the default namespace; whitespace or a control character refused |
| `RunnerConfig.TickDedup.Window`, `EntryConfig.TickDedup.Window`           | 5m, the entry's the runner's when left out; at least 1s, unlimited refused                                           |
| `RunnerConfig.TickDedup.FailureMode`, `EntryConfig.TickDedup.FailureMode` | `cron.TickDedupFailureSkip`; `cron.TickDedupFailureRun` runs through an outage                                       |
| `RunnerConfig.TickDedup.CallTimeout`                                      | 5s per acquire and per release; at least 1ms, unlimited refused                                                      |

Every value is Go-side only; the runner has no env key.

The hold is `Window` for an entry with a wildcard minute or hour, and `Window` plus `RunnerConfig.ClockJumpResetThreshold` for one that pins a minute and an hour, since such an entry is also evaluated in catch-up up to the threshold late. Size `Window` above the worst clock skew plus wake latency between two replicas; the live markers per entry are the ticks inside one hold, five for an every-minute entry at the default. The runner releases each won marker once its hold has elapsed, and nothing at shutdown or after `--once`, so a rolling deploy does not reopen the ticks it won.

The locker: a lease locker, the rueidis one, keeps the marker past its writer; on the rueidis locker the key reads `<namespace>:lock:<namespace>:cron:tick:…`, the lock prefix and the tick prefix both carrying the namespace, which is redundant and harmless. A session locker, the mysql and pgsql ones, pins one connection per held tick and loses the marker with its process, so a replica stopped inside the hold reopens the ticks it won. An in-memory locker deduplicates nothing across processes. Only the rueidis locker answers `lockcontract.SharedLeaseLocker`, and the lazy locker forwards what the locker it resolves answers; over any other `Run` writes `cron.tickDedup.lockerNotSharedLease` once, which `MELODY_BOOT_WARNINGS_IGNORED=cron.tickDedup.lockerNotSharedLease` leaves out where a session locker is the choice; a locker of the application's own whose leases every replica reaches answers `LeasesAcrossReplicas`, and a wrapper around a locker, for metrics, tracing or a key prefix, forwards
what the wrapped one answers, or it reads as not a shared lease.

An outage: an acquire that errors, a `CallTimeout`, a panic of the locker, a `CreateLock` refusal or a registered locker that cannot be resolved leaves the tick not run under `TickDedupFailureSkip`, reported as that run's failure under `ErrTickDedupUnavailable`, so `--once` exits non-zero; `TickDedupFailureRun` runs it with one warning naming the key. An acquire the shutdown ended is a cancellation, not a failure.

Clock steps: a replica re-runs a tick it won itself exactly as a single host would, the vixie re-run after a backward step included; a tick another replica holds is skipped. A rolling deploy that changes an entry's schedule or arguments changes that entry's key until the deploy ends.

Overlap is a separate concern: `lock.NewExclusiveCommand` serialises overlapping runs of one command. Used together, the runner wins the tick and the wrapper takes its own run-long lock inside the run; a tick won while the previous run still holds the wrapper's lock is skipped by the wrapper and is spent. The generated crontab and CronJob manifests are not covered: several hosts carrying one manifest need the external scheduler's own single-run mechanism, or the runner.

## Keys

The module declares ten `.env` keys through the framework's [module keys](../../../v4/.documentation/package/CONFIG.md#module-keys): each key feeds its parameter through `%env(KEY)%`, the `.env` line wins, then the `ModuleConfig.KeyDefaults` field, then the module's default, and a key with a rule is judged at boot in every mode the module is registered in, refused naming the key and the `cron.KeyDefaults.<Field>`. A cli flag still wins over the parameter at generation.

| Key                              | Parameter                        | Module default                                           | Rule                   |
|----------------------------------|----------------------------------|----------------------------------------------------------|------------------------|
| `MELODY_CRON_USER`               | `melody.cron.user`               | `""`                                                     | —                      |
| `MELODY_CRON_LOGS_DIRECTORY`     | `melody.cron.logs_directory`     | `%kernel.logs_directory%/cron`                           | —                      |
| `MELODY_CRON_BINARY`             | `melody.cron.binary`             | `""` (the running executable)                            | —                      |
| `MELODY_CRON_DESTINATION_FILE`   | `melody.cron.destination_file`   | `%kernel.project_directory%/generated_conf/cron/crontab` | —                      |
| `MELODY_CRON_HEARTBEAT_PATH`     | `melody.cron.heartbeat.path`     | `""`                                                     | —                      |
| `MELODY_CRON_HEARTBEAT_ENABLED`  | `melody.cron.heartbeat.enabled`  | `""` (off)                                               | a boolean              |
| `MELODY_CRON_TEMPLATE`           | `melody.cron.template`           | `crontab`                                                | —                      |
| `MELODY_CRON_K8S_IMAGE`          | `melody.cron.k8s.image`          | `""`                                                     | —                      |
| `MELODY_CRON_K8S_NAMESPACE`      | `melody.cron.k8s.namespace`      | `""`                                                     | an RFC 1123 label      |
| `MELODY_CRON_K8S_RESTART_POLICY` | `melody.cron.k8s.restart_policy` | `""` (`OnFailure`)                                       | `OnFailure` or `Never` |

A parameter the application still registers as `melody.cron.heartbeat_path`, the third major's spelling, is refused the same way naming `melody.cron.heartbeat.path`. A parameter the application still registers as `melody.cron.logs_dir`, the third major's name, refuses the boot when the module registers its commands, after the resolve, in every process shape, with `the parameter melody.cron.logs_dir is retired: rename it to melody.cron.logs_directory`; a value still naming `%kernel.logs_dir%` is refused first by the resolve as an undefined parameter, so that migration takes two boots. The refusal carries no value and has no door.

An empty `.env` line takes the default on the three keys with a rule and is the empty value on the seven free-text ones: `MELODY_CRON_DESTINATION_FILE=` and `MELODY_CRON_LOGS_DIRECTORY=` leave the generator with no destination and no logs directory, so a run without `--out` is refused and a run without `--logs-directory` refuses an entry that redirects its output.

The generator creates the logs directory, once the entries are known and before anything is rendered, since under system cron a shell whose `>>` cannot create its file aborts the command. With a template that runs every entry as a user (`crontab`), a generator running as root refuses, before it creates or writes anything, a logs directory the entries' users could not use: a missing one, which root would create as its own under `GeneratorConfig.DirectoryMode` narrowed by the umask, for a user that writes its log file, or the heartbeat's touch, directly in it and could not write it under that mode (a `--heartbeat-command` writes no heartbeat file, so it is judged for none); an existing one that user cannot write and enter, or, for a user logging in a subdirectory, cannot enter. The refusal, `ErrLogsDirectoryNotWritable` in its chain, names the directory and the users in its message and the commands in its context; create the directory beforehand with an owner or a mode they can write, or
give those entries log file names in directories of their own, which the generator creates and hands to their users as before; `GeneratorConfig.LogsDirectoryCheckDisabled` skips the
judgement on a host it misjudges. Not judged: a user the host does not know (a build host generating for others), uid 0 under any name, a user whose groups cannot be read, a directory carrying a POSIX access control list (its mode bits do not tell), and a direct writer whose log file exists already and is writable for it, the shape a `logrotate` `create` line leaves. An existing log subdirectory is judged the same way, through the descriptor that opened it: refused when another account owns it and the entry's user may not write it, not judged when it carries an access control list, and skipped with the rest under `GeneratorConfig.LogsDirectoryCheckDisabled`.

A parameter of these names registered by hand is refused at boot.

The `Configuration` factory reads the kernel when the schedule depends on it (resolved parameters, the manager registry, schedules referencing container services); a factory answering nil is refused at registration naming `ModuleConfig.Configuration`, and with no factory the module registers no command, `Runner.Commands` or `Templates` without one refused:

```go
app.RegisterModule(melodycron.NewModule(melodycron.ModuleConfig{
    Configuration: func(kernelInstance melodykernelcontract.Kernel) *melodycron.Configuration {
        return melodycron.NewConfiguration().Schedule(/* … reads kernelInstance.Config() … */)
    },
}))
```

`ModuleConfig.Runner` adds the in-process `melody:cron:run` scheduler beside the generator; its `Commands` are the registered commands the configuration schedules by name, a nil or typed-nil one refused with `ErrNilRunnerCommand` naming its place. The runner's journal line and documents write the value of an argument whose flag name matches a default secret name pattern (`--db-password=…`, `--api-token …`, a camelCase `--accessKey=…` split at its word boundaries as the configuration splits a key) as `<redacted>`, and the user information of a url in any argument, whatever flag carries it or none, from its scheme to the argument's last `@` (`amqp://<redacted>@rabbit:5672/`), the command still receiving it whole; `RunnerConfig.ArgumentsUnredacted` is the Go-only door. A secret under a flag name no pattern matches and outside a url (`-p secret`) is not recognised. A refused crontab or manifest token is named by its position and length, never quoted, and a refusal of an entry's `Command`
names its program and its word count, never the script. A report the writer refuses is the `--once` run's error and, in the loop, a warning in the journal; a small forward clock jump evaluates each skipped minute for the fixed-time entries and the current minute once for both classes, so each minute is one document. An entry that names no `Timeout` has its context cancelled after the runner's, one hour unless `RunnerConfig.Timeout` names another; an entry that should run with no deadline writes `bound.UnlimitedDuration()`:

```go
app.RegisterModule(melodycron.NewModule(melodycron.ModuleConfig{
    Configuration: func(kernelInstance melodykernelcontract.Kernel) *melodycron.Configuration {
        return melodycron.NewConfiguration().
            Schedule("app:report:nightly", melodycron.EntryConfig{
                Schedule: &melodycron.Schedule{Minute: "0", Hour: "2"},
                Timeout:  bound.Of(30 * time.Minute),
            })
    },
    Runner: melodycron.RunnerConfig{
        Commands: []melodyclicontract.Command{reportCommand},
    },
}))
```

`RunnerConfig` also carries `Dialect`, `OutputCaptureLimit` (64 KiB), `ClockJumpResetThreshold` (3h, at least 2m, whole minutes), `ShutdownTimeout` (5m) and `ScopeCloseTimeout` (`container.DefaultScopeTeardownTimeout`, 3s, at least 1ms, unlimited refused: the wait on the close of a run's container scope, a close still running at it reported as the run's scope close failure so it never holds the shutdown); each is its default when left out, and a value below its minimum or an unlimited one where the field refuses it panics at boot naming the field. The command names (`cron.GenerateCommandName`, `cron.RunnerCommandName`), the flag names (`cron.OutputFlagName` … `cron.TimezoneFlagName`), the envelope codes (`cron.NothingScheduledWarningCode`, `cron.RunFailedErrorCode`, `cron.GenerateFailedErrorCode`, …) and the instance flags of the framework (`cli.MaxInstancesFlagName`, `cli.InstanceIndexFlagName`) are exported constants. A generator running as root refuses a missing logs root it would
create with a mode (`GeneratorConfig.DirectoryMode` narrowed by the umask) an entry's user logging in a subdirectory could not enter.

`RunnerConfig.Dialect` selects how the in-process runner combines a schedule's day-of-month and day-of-week fields, the zero value being the crontab dialect; two restricted day fields always combine with or. The crontab dialect follows vixie crond, where a star-based day field, plain or stepped, is unrestricted and the day fields combine with and; the kubernetes dialect follows the robfig scheduler behind the k8s template, where only the plain and unit-stepped wildcard, alone or in a list, are unrestricted, a wildcard stepped above one combines with or, and day of week is bounded at 6. Name the scheduler the generated manifests target.

The runner runs the due commands concurrently, so an entry outliving its interval overlaps itself unless wrapped in `lock.NewExclusiveCommand`. A command whose context was cancelled, by its deadline or by the shutdown, is given `EntryConfig.ShutdownTimeout`, `RunnerConfig.ShutdownTimeout` (5m) for an entry that names none, to unwind; past it the runner stops waiting, closes the run's container scope under it and counts the abandoned command as a failure, a window only a command that ignores its cancelled context reaches. An entry's limit outside its rule is refused naming the field and the entry's command name, at `NewRunnerCommand` and, for `Instances`, by the generator too. `ModuleConfig.Configuration` answering nil is refused at registration as a wiring error; left out, the module registers no commands, and `Runner.Commands` or `Templates` without it are refused at registration. `ModuleConfig.Runner` without `Commands` adds no `melody:cron:run` and the rest of it is not read; with
them,
an entry naming a command absent from the list, or a value outside its rule, panics at boot. A `TickDedup.FailureMode` outside the two constants is refused with `ErrUnknownTickDedupFailureMode`. A custom dialect that ends in a shell command line quotes every token through `ShellQuoteIfNeeded` or `JoinShellTokens`: a token is unchanged without a shell metacharacter, single-quoted with an embedded quote escaped when it has one, and `''` when empty, since a raw space splits an argument and `;` or `|` is read by the shell.

`Configuration.InTimezone(name)` names the IANA zone, `Europe/Bucharest` for instance, under which the in-process runner evaluates every schedule, the process zone when unset; the runner's `--timezone` flag overrides either for the invocation that passes it. A name the standard library cannot load is refused with `ErrUnknownTimezone`, the configured one by a panic where the runner is built. The generated manifests are run by an external scheduler that owns its zone, so the generator emits nothing for it.

`RunnerConfig.ClockJumpResetThreshold` bounds the runner's wall-clock reconciliation, the vixie crond algorithm: a forward jump below it catches the fixed-time entries up minute by minute, a backward one evaluates the wildcard entries only, and a jump of at least the threshold in either direction re-anchors the minute chain on the current minute without catch-up. Its minimum is 2m, since at one minute every ordinary tick would re-anchor, counted in whole minutes, the unit the algorithm counts in; unlimited is refused, since a chain that never re-anchors catches up every minute of any jump.

## Doors

Every door is Go-side; the generator's flags choose where it writes, never whether a protection runs.

| Door                                                       | Default                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                     |
|------------------------------------------------------------|-------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------|
| `EntryConfig.LogDisabled`                                  | `false`: the entry's output is appended to its log file under the logs directory; `true` renders no redirection, leaving the output to cron's mail                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                          |
| `EntryConfig.LogFileName`                                  | `<command name>.log`, the `:` and `/` of the name written `-`; a relative path, a subdirectory created from the logs directory one component at a time, never following a link, and handed to the entry's user through its descriptor, a component that is a link refused with `ErrLogDirectoryReplaced`, and an entry of another user logging in a directory the run handed to the first, or, under root, in an existing directory another account owns that the entry's user may not write, through its group's bits when the user is a member and the others' bits when not, refused with `ErrLogsDirectoryNotWritable`; a directory carrying an access control list is not judged, and `GeneratorConfig.LogsDirectoryCheckDisabled` skips the judgement |
| `EntryConfig.LogFileNameRaw`                               | `false`; `true` keeps the `:` of the command name in the default file name                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                  |
| `EntryConfig.Instances`                                    | 1, at least 1, unlimited refused; more than 1 is expanded by the generated manifests and refused by the in-process runner                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                   |
| `EntryConfig.User`                                         | the generator's `--user`; the in-process runner refuses an entry naming one, since it runs every entry as the process user, unless `RunnerConfig.EntryUserIgnored` is `true`                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                |
| `GeneratorConfig.DirectoryMode` (`ModuleConfig.Generator`) | `cron.DefaultGeneratorDirectoryMode`, `0755`, for every directory the generator creates: the destination's parents, the logs directory and a log file's subdirectory; permission bits only, the owner's read, write and search required, refused at registration naming `ModuleConfig.Generator.DirectoryMode`; a creation mode, narrowed by the umask, an existing directory keeping its own                                                                                                                                                                                                                                                                                                                                                               |
| `GeneratorConfig.LogsDirectoryCheckDisabled`               | `false`; `true` skips the judgement of the logs directory a root-run generator makes, for a host whose mode bits misjudge the entries' users: network accounts, or a directory the deployment hands over after the run                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                      |
| the crontab's mode                                         | `0644` for a crontab the generator creates or empties, an existing file keeping its own; no door: cron refuses a crontab in `/etc/cron.d` writable beyond its owner, and the entries' users read it                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                         |
| `--prune`                                                  | off; on, it empties the destinations of dir(`--out`) that carry this application's ownership line and this run no longer writes, and removes a generator's temporary file left there once it is five minutes old; a destination an earlier prune emptied is left as it is and not reported, a destination this run wrote is never swept whatever path spells it, a link included, a file it may not open is another's and skipped, and a dir(`--out`) that does not exist, every destination absolute or none, has nothing to prune                                                                                                                                                                                                                         |
| `lock.NewExclusiveCommand`                                 | none; wrapping a command serialises its overlapping runs                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                    |

Three refusals have no door, by design. A `LogFileName` that escapes the logs directory is refused with `ErrDestinationEscape`: the logs directory is the one root the generator creates and hands to the entries' users, and a log elsewhere is a path the operator owns, named by `--logs-directory` or by the entry's command. A day-field pair busybox crond would run on another schedule is refused under the user-less dialect with `ErrBusyboxDivergentDaySchedule`: that dialect is defined as the one busybox runs as written, and a host running vixie crond with user crontabs renders the pair through the `crontab` dialect. An entry whose `EntryConfig.Command` runs a shell script through `-c` (`sh`, `bash`, `dash`, `zsh`, `ash` or `ksh` by base name, whose options before its first operand hold `-c` or a short-flag cluster holding `c`, such as `-ec`, the shell reached directly or behind `env`, `nice`, `flock`, `timeout`, `nohup`, `ionice`, `stdbuf`, `chrt` or `setsid`, each read with its own
options, and `flock -c` or `--command` counting as a script itself; a wrapper not listed hides the shell behind it) and that sets `EntryConfig.Arguments` is refused with `ErrShellScriptArguments`, naming both fields and the entry's command name, by the generator and by `NewRunnerCommand`: the arguments, appended after the script as they are after any `Command`, would reach the shell as `$0`, `$1` and the rest and never the script, so the job would run without them; put them inside the `-c` script. Any other `Command`, `nice -n 10 /usr/local/bin/app report` for instance, is followed by the `Arguments`.

`EntryConfig.Arguments` are the entry's own command-line arguments, appended after the command name wherever the entry runs: the in-process runner hands them to the child command and the generator renders them into the manifest line, so a job declares its own output posture there, `--format=json` for instance. `EntryConfig.Command` instead replaces the binary and the command name, the arguments following it, and only the generated manifests run it: the crontab renders it as a shell line, the k8s template as the exec-form `command` array that replaces the image entrypoint, with no shell.

`NewModule` is available for the v1, v2, v3 and v4 bindings.

## Templates

On this major the capabilities are methods of the contract, so no template is probed:

```go
type Template interface {
    Name() string
    Render(entries []Entry, options RenderOptions) (string, error)
    OwnershipMarker(applicationName string) string
    RendersUserColumn() bool
}
```

`ModuleConfig.Templates` installs templates after the builtin dialects, selectable by `--template`; one named as a builtin replaces it, and a nil entry is refused naming `ModuleConfig.Templates[<index>]`. The generator hands every template the application's cli name in `RenderOptions.ApplicationName`, empty when the cli configuration carries none, and asks `OwnershipMarker(applicationName)` for the line `--prune` recognises among the first ten lines of a destination: the builtins answer `cron.CrontabOwnershipMarker + " for " + applicationName`, the bare prefix for an empty name, so a template embedding a builtin carries the application's line and its sweep works. A name carrying a control character, a line break above all, is refused with `ErrInvalidApplicationName` before anything renders, by the generator and by the builtins' `Render`, `cron.Render` included, since it would break the one-line marker into an active line; `ValidateApplicationName` is the same check for a custom
dialect's `Render`. A template answering a blank marker is written and never pruned; one answering a marker that does not end in ` for ` and the cli name is written and its sweep refused, naming the line. `RendersUserColumn` tells the generator, before rendering, whether a heartbeat line needs a user.

## Module dependencies

This module requires:

- `github.com/precision-soft/melody/v4` ≥ v4.0.0 (the minimum this module's [`go.mod`](./go.mod) requires)
- `golang.org/x/sys`, for the descriptor-relative directory creation and the access control list check of the logs directory

Everything else is stdlib — the flag-parsing engine reaches this binding through the framework's cli aliases, as an indirect requirement; no source of this module names it. The package surface is shared across the bindings — the ownership and user-column surface included (`CrontabOwnershipMarker`, `ErrBusyboxDivergentDaySchedule`; on this binding `OwnershipMarker` and `RendersUserColumn` are methods of `Template`) — apart from three things: this binding additionally ships the built-in `k8s` template (`K8sTemplate`, `TemplateNameK8s`, its `ParameterImage`/`ParameterNamespace`/`ParameterRestartPolicy` constants and its `ErrK8sImageMissing`/`ErrK8sInvalidRestartPolicy`/`ErrK8sInvalidName`/`ErrK8sDuplicateName`/`ErrK8sInvalidNamespace` errors) and the validators and shell quoting a custom crontab-like dialect renders through (`ValidateScheduleFields`, `ValidateUserField`, `ValidateApplicationName`, `JoinShellTokens`, `ShellQuoteIfNeeded`), while the `Commands(configuration)` helper the
third binding ships is
removed here; it alone gives the in-process runner a zone of its own (`Configuration.InTimezone`, `Configuration.TimezoneName`, the runner's `--timezone` flag and `ErrUnknownTimezone`), while the generated manifests stay the external scheduler's to place in time; the deprecated abbreviated validation aliases the earlier bindings keep (`ForbiddenChar`, `CrontabForbiddenChars`, `ValidateNoForbiddenChars`) are removed from this one. See [Package surface](../README.md#package-surface) in the umbrella README for the lists, then the [umbrella README](../README.md) for the design details.
