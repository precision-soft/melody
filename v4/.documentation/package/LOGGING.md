# LOGGING

The [`logging`](../../logging) package provides Melody’s structured logging primitives and integration helpers for container/runtime access.

## Scope

- Package: [`logging/`](../../logging)
- Subpackage: [`logging/contract/`](../../logging/contract)

## Subpackages

- [`logging/contract`](../../logging/contract) Public contracts for logging (`Logger`, `Level`, `Context`, `LevelLabels`, `LoggingConfiguration`).

## Responsibilities

- Define the `logging/contract.Logger` interface and the `logging/contract.Level` levels.
- Provide standard logger implementations through their constructors — `NewJsonLogger`, `NewDefaultLogger`, `NewNopLogger` — each returning `logging/contract.Logger`; the concrete types are unexported.
- Allow application-level customization of log-level output labels via `LoggingConfiguration` and `ConfigModule`.
- Provide request/process-scoped logger decoration via `NewRequestLogger`.
- Provide panic/exit recovery helpers that log Melody exceptions (`LogOnRecover`, `LogOnRecoverAndExit`).
- Provide container/runtime helpers for resolving a logger from Melody’s DI container/runtime.

## Configuration

The log-level label output is customizable at application level via [`LoggingConfiguration`](../../logging/contract/config.go).

By default all levels use their string names (`"debug"`, `"info"`, `"warning"`, `"error"`, `"emergency"`). To override, register a `LoggingConfiguration` from a [`ConfigModule`](../../application/contract/config_module.go):

```go
func (instance *appModule) RegisterConfigurations(registrar applicationcontract.ConfigRegistrar) {
    registrar.RegisterConfiguration(
        loggingcontract.LoggingConfigurationName,
        logging.NewLoggingConfiguration(loggingcontract.LevelLabels{
            loggingcontract.LevelDebug:     loggingcontract.LevelLabelFromInt(100),
            loggingcontract.LevelInfo:      loggingcontract.LevelLabelFromInt(200),
            loggingcontract.LevelWarning:   loggingcontract.LevelLabelFromInt(300),
            loggingcontract.LevelError:     loggingcontract.LevelLabelFromInt(400),
            loggingcontract.LevelEmergency: loggingcontract.LevelLabelFromInt(500),
        }),
    )
}
```

Any level absent from the map falls back to its `Level` string value.

## Container and runtime integration

The package defines the logger service id:

- [`ServiceLogger`](../../logging/service_resolver.go) (`"service.logger"`)

Resolution helpers:

- [`LoggerMustFromResolver`](../../logging/service_resolver.go)
- [`LoggerFromResolver`](../../logging/service_resolver.go)
- [`LoggerMustFromRuntime`](../../logging/service_resolver.go)
- [`LoggerFromRuntime`](../../logging/service_resolver.go)

## Rotation

The file journal rotates itself, in every process that writes it: the http process, a worker and a console command each open the journal through [`logging.NewReopenableFileWriter`](../../logging/reopenable_file_writer.go), and the policy is [`ReopenableFileWriterConfig.Rotation`](../../logging/reopenable_file_writer.go), a [`RotationConfig`](../../logging/rotation.go) the container fills from four keys ([CONFIG.md](CONFIG.md#journal-rotation)). It is on by default: 100 MiB per generation, five generations kept, no age, no compression.

- **The policy.** Before the write that would pass `MaxBytes`, or once the current generation is `MaxAge` old, the journal is renamed to `<path>.1`, every older generation shifts up one (`.1` to `.2`, and so on), the one past `MaxGenerations` is deleted, with any a larger `MaxGenerations` kept before, and a fresh file is opened at the [journal modes](CONFIG.md#journal-modes). A record is judged before it is written, so it is never split across two generations; a record larger than `MaxBytes` goes alone into a fresh generation, and an empty generation never rotates: a generation idle past `MaxAge` counts its age from its first record. `MaxBytes` is at least 1 MiB (`MinimumRotationMaxBytes`), `MaxAge` at least a minute, `MaxGenerations` at least 1; `bound.UnlimitedCount()` on `MaxBytes` rotates by size never, on `MaxGenerations` deletes no generation. A value outside its rule is refused by `NewReopenableFileWriter` naming `RotationConfig.<field>`, and a typed-nil `Clock` as
  `rotation clock is a typed nil`.
- **Several processes, one journal.** Every writer rotates under an advisory lock (`flock`) on `<path>.lock`, the file `RotationLockSuffix` names, and judges again under it on the file as it is: a writer that finds the path already renamed by another follows it and does not rotate a second time, so N processes reaching the threshold together rotate once. A writer that did not rotate compares its descriptor with the path at most once a second and reopens the fresh file; until then it appends to `<path>.1`, so every record is in exactly one generation. The size is counted by each writer and read again from the file at that check and under the lock, so with several busy writers a generation passes `MaxBytes` by at most what the others wrote in that second. A writer that finds the lock held, by another writer's rotation or compression or by an operator, writes on into the current generation and tries again a second later, so a write never waits for the lock and holding `<path>.lock`
  (`flock <path>.lock <command>`) postpones every rotation for as long as it is held. The lock file holds the start of the current generation, the origin `MaxAge` is measured from, written by the writer that rotates before it renames the journal and put back when the rotation fails, a rotation whose origin cannot be written not running, which any writer of the journal may do where setting a file's times needs its owner; it survives a restart. An origin later than the clock, written under a clock that ran ahead, is kept, and until its date the age counts from the first record the running process wrote, so processes that each live less than `MaxAge` rotate by `MaxBytes` alone, and not at all where it is unlimited. The lock file is not to be removed, renamed or matched by another tool's glob: a writer granted the lock on a file the path no longer names takes it again, but a removal during a rotation lets a second one run beside it. `flock` is local: on NFS it is emulated by a byte-range lock the server may not share between hosts, and a filesystem without it fails every rotation, reported once, so a journal on such a mount is rotated by an external tool, with `MaxBytes` unlimited. A lock held for over a minute is reported once on stderr; while it is held the
  generation grows past `MaxBytes`, and an idle generation keeps its age origin. A generation set aside during a rotation is named `<path>.<n>.dropping` until the rotation succeeds; a failed rotation renames every generation back, a slot a failed rename left occupied keeping its generation and the one set aside staying under that name, and the next successful rotation removes every such file. Outside unix an open journal cannot be renamed, so the rotation is off there (`logging.RotationSupported`): `MaxBytes` and `MELODY_LOG_ROTATE_MAX_BYTES` default to unlimited, a `MaxBytes` or `MaxAge` set outside unix is refused by `NewReopenableFileWriter` naming the field, and the journal is rotated by an external tool.
- **Generations and compression.** `Compress` gzips every generation from `<path>.2` up (`<path>.2.gz`, the suffix `RotationCompressedSuffix`), in the background, under the lock and off the write path; `<path>.1` stays plain, logrotate's `delaycompress`, since a writer that has not followed the rotation may still append to it. A generation written to within the last two seconds waits for the next rotation. `CloseWithContext` waits for a compression in progress. One kept generation leaves compression nothing to gzip, so `Compress` beside `MaxGenerations` 1 (`MELODY_LOG_ROTATE_COMPRESS` beside `MELODY_LOG_ROTATE_MAX_GENERATIONS=1`) is refused while the rotation is on, naming `RotationConfig.Compress`.
- **A failure.** A rotation that fails — a rename refused, a full disk — keeps every record in the current file and every kept generation where it was, is retried at most once a second and is reported once on stderr until a rotation succeeds; a failure to follow the path and one to write the start of the generation are reported once each the same way. The process never stops logging for it. A crash between the shift and the last rename leaves `<path>.1` missing until the next rotation, which costs one kept generation and no record.
- **Coexistence with logrotate.** The `SIGHUP` reopen stays armed (see [Footguns & caveats](#footguns--caveats)). A deployment that rotates the journal with logrotate sets `MELODY_LOG_ROTATE_MAX_BYTES=unlimited`, and leaves `MELODY_LOG_ROTATE_MAX_AGE` unset: with neither bounded the writer is the plain reopening writer, takes no lock and creates no `<path>.lock`. Both rotating one file is not supported: logrotate's rename and the writer's shift would number the same generations twice.

## Usage

The example below demonstrates a typical Melody flow:

- resolve the logger through a run runtime;
- create a process-scoped logger;
- override the protected logger service inside a request scope.

```go
package main

import (
    "context"

    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/logging"
    "github.com/precision-soft/melody/v4/container/runtime"
)

func runWithScopedLogger(
    ctx context.Context,
    serviceContainer containercontract.Container,
) {
    scope := serviceContainer.NewScope()
    defer func() {
        scopeCloseErr := scope.CloseWithContext(context.Background())
        if nil != scopeCloseErr {
            logging.EmergencyLogger().Error("failed to close scope", map[string]any{"error": scopeCloseErr.Error()})
        }
    }()

    runtimeInstance := runtime.NewRun(
        ctx,
        scope,
    )

    baseLogger := logging.LoggerMustFromRuntime(runtimeInstance)

    processId := logging.GenerateProcessId()
    loggerWithProcessId := logging.NewProcessLogger(
        baseLogger,
        processId,
        "processId",
    )

    scope.MustOverrideProtectedInstance(
        logging.ServiceLogger,
        loggerWithProcessId,
        containercontract.OverrideOptions{},
    )

    resolvedLogger := logging.LoggerMustFromRuntime(
        runtimeInstance,
    )
    _ = resolvedLogger
}
```

## Redaction and escaping

A credential the framework or an integration writes into a record, an error context, a diagnostic line or a printed configuration is redacted, and a control character in text of unknown origin is escaped, with no door that writes either raw. This is the one exemption from the rule that every protective default carries a door: a door that puts a credential in clear into the journal, or lets a forged line into it, turns the journal into the leak or the forgery the protection exists against, and a journal outlives the process and travels to places the application's own access control does not reach. The redactions it covers:

- the user information of a url or a go sql driver dsn, and the value of a `key=value` pair whose key holds the word password in any case (`password=`, `sslpassword=`, `PGPASSWORD=`, `DB_PASSWORD=`), quoted values read through their escapes, in every text of a record the json and text loggers write, at any depth, a value of a defined string type and the strings of a map, slice, array, struct or pointer of any shape included, a struct, a pointer and a map of another key walked as the encoder writes them, field tags and marshalers included (a value that renders its own json, reached through a plain map or slice, is written as it renders itself), and past the depth floor a container is the depth marker;
- the access log's query values and `Referer`, and the http client's userinfo and query values in every message and error context it writes ([HTTPCLIENT](HTTPCLIENT.md));
- the query values of a refused HMAC envelope, journaled by name only ([SECURITY](SECURITY.md));
- the broker dsn of the amqp integration in its records and error causes, and the `fmt` rendering of a configuration that carries a secret: the collector headers of the opentelemetry integration, the keys of the s3 one;
- the encrypted column types of the bunorm integration in every `fmt`, `slog` and JSON rendering;
- the control characters of every text line the default logger, the recovery helpers and the commands' failure lines write, escaped to their visible form by one routine.

Two reveals are legitimate and are doors of their own, outside the journal: `debug:parameters --reveal` prints a secret parameter's value in clear, in the development environment only ([DEBUG](DEBUG.md)), and `audit.RegistryConfig.EncryptedColumnsUnmasked` records an encrypted column's plaintext in the audit trail of a registry that asks for it (the bunorm audit README). A record the application writes itself is the application's to redact: an error context has no secret declaration the way a parameter has.

## Footguns & caveats

- `LogOnRecover` **never terminates the process.** It recovers the panic in flight, logs it once — an error already marked as logged is not logged again — and, when `RecoverOptions.PanicAgain` is set, panics again: with the recovered value when it already is an `*exception.Error` or an `*exception.ExitError`, or a foreign error that already carries the logged mark, and with the exception built around it otherwise, so the mark that prevents a second record travels with what goes back up. A recovered `exception.ExitError` is logged like any other error and re-raised as the wrapper it was, not as the error it carries, so the exit code it holds survives for whoever owns the process boundary; one carrying no error value is logged as the anomaly it is. A foreign error or a plain value is wrapped together with the stack of the panic still in flight, under the `panicStack` context key. One value is the exception: with `PanicAgain`, `net/http.ErrAbortHandler` goes back up unchanged and
  unrecorded, since net/http and the kernel match it by identity and it aborts a response rather than reporting a failure. This is the helper a `defer` in a library-like position wants: installed with `defer`, it sits above every
  defer registered before it — the container teardown, the scope closes, the shutdown hooks — and an `os.Exit` from there would skip all of them. With `PanicAgain` left out it swallows the panic, which is a decision to make deliberately. See [`recover.go`](../../logging/recover.go).
- `LogOnRecoverAndExit` is the helper named for taking the exit, and the one to use only where the process boundary is yours. It takes the recovered value as an argument rather than calling `recover()` itself, logs it, and calls `os.Exit(...)` — with the code carried by `exception.ExitError` when the panic was one and that code sits in `[1, 255]`, with the `exitCode` it was given otherwise — an `ExitError` carrying 0, its zero value, included. The `exitCode` argument must sit in `[1, 255]`: anything else — zero included — is refused with a panic at the door, on every call, because `os.Exit` keeps only the low 8 bits and a code the boundary betrays would report success from a dying process. Its `ExitOptions.BeforeExit` hook runs between the record and the exit — the one place a teardown can sit without either being skipped by `os.Exit` or closing the very logger the final record needs. It writes **two** records, not one, unless the error is already marked logged, when the certificate
  alone is written: the detailed one at the error's own level, which a configured threshold can silently discard, and an exit certificate at **emergency** level that no threshold can drop — the record that says the process is exiting and why, with the error carried in its context because the record's subject is the exit. Each step — the record, the certificate and the hook — runs under its own recover and its own budget: the record and the certificate under the package's 10 seconds, the hook under `ExitOptions.BeforeExitBudget`, the same 10 seconds when it is left out; a budget below 1ms or unlimited is refused with a panic at the door, on every call, like the exit code, so a misconfigured one is caught on the first healthy pass. A panic in any of them costs one stderr line naming the step, and a step that overruns its budget is abandoned with a line of its own, never the exit code. Before a non-zero exit the helper echoes one line to stderr, which ends with the names of the `.env` keys the refusal carries (` (.env: APP_CURRENCY)`), never a value (`melody: exiting with code %d after
  unrecovered error: <message>: cause 1: <link>: cause 2: …`), up to the logger's `CauseChainDepth` causes (a depth below 1 or a panicking one reads as one link and 8), each escaped to one line and then cut at 512 bytes, a link the text before it ends with — the shape a `%w` wrapper repeats — left out and not counted, so a failing process is never completely silent on the standard streams even when the configured logger writes to a file; a zero exit code adds nothing. See [`recover.go`](../../logging/recover.go).
- `LogError` anchors the record on the error it is given: a top-level `*exception.Error` contributes its own level, message and context enriched with its cause chain, the chain holding as many links as the logger's `CauseChainDepth()` answers — the JSON and default loggers their configured `CauseChainDepth`, 8 when left out, the request and process loggers their base's, a nil logger 8 — while any other error — wrappers included — is logged at error level under its full message, with the context of the nearest `ContextProvider` and the cause chain walked from its own wrap links to the same depth, a reported depth below 1 reading as one link. That walk opens both `Unwrap() error` and `Unwrap() []error`, so a **top-level** joined error contributes every branch to the record. The already-logged mark is read at the depth `exception.MarkLogged` writes it — the nearest `AlreadyLogged` implementer — so marking a wrapping http exception suppresses the record here. See
  [`logger.go`](../../logging/logger.go). A nil or typed-nil error writes no record, and a nil logger falls back to the standard library's `log` package, its default logger writing the level, the message and the context as one text line.
- `NewRequestLogger` will not modify context if `requestId` is empty; it returns the base logger unchanged. The merged context carries the **real** request id under the context key unconditionally — a different non-empty **string** already sitting under the key is preserved beside it under the key suffixed `Claimed` (a value of another type is dropped), so client-derived data cannot forge the record's correlation. The decorator forwards `Closed()` to the base it wraps and deliberately does not forward `CloseWithContext` — it lives in a request scope and does not own the shared writer. See [`request_logger.go`](../../logging/request_logger.go).
- **A logger answers its threshold and its cause chain depth.** [`loggingcontract.Logger`](../../logging/contract/logger.go) carries `Enabled(level Level) bool`, whether a record at that level would survive the logger's threshold, and `CauseChainDepth() int`, how many links of an error's cause chain `LogError` writes through it. `Enabled` exists for the callers that *build* what they log — the event dispatcher assembles a context map per dispatch and resolves a listener's name through reflection per listener per dispatch, all of it discarded unread by a journal at error level. `jsonLogger` answers against its own threshold (and reports nothing enabled once closed), `defaultLogger` has no threshold and answers true, `nopLogger` reports nothing enabled and the default depth 8, and `requestLogger` forwards both questions to the base it decorates, since the decorator is what every handler and listener holds. A decorator that embeds `loggingcontract.Logger` carries both methods through the
  embedding. Use `Enabled` only where the answer saves work that is otherwise thrown away; a record whose arguments already exist costs nothing to hand over.
- **A logger that can be closed should also answer `Closed() bool`.** The container's teardown closes the logger service through its `CloseWithContext(context.Context) error` — a logger carrying `Close() error` without it is refused at its creation with `container.ErrCloseDoorRequired` — and a process that dies after that teardown still owes its last record: the exit path asks the container's logger `Closed()` and, on true, writes the record through a file logger of its own on the configured destination instead (see [`application.go`](../../application/application.go)). A logger that implements `CloseWithContext` without `Closed` gives no such answer, so the exit path hands the final record to a logger that has stopped writing, and the record is lost. `jsonLogger` implements both, and `requestLogger` forwards `Closed()` to the base it decorates.
- Context keys should be camelCase. This is relied on across Melody (for example `processId`, `requestId`).
- **An empty `MELODY_LOG_PATH` journals to the console: standard output for the http process, standard error for a command.** A command's standard output carries what the command prints, so a document it prints and a caller redirects to a file (`melody:openapi:generate > openapi.json`) holds no log line.
- **The file journal reopens on `SIGHUP`, which is what an external rename-based rotation needs; the journal also rotates itself by default ([Rotation](#rotation)), and a deployment that keeps logrotate sets `MELODY_LOG_ROTATE_MAX_BYTES=unlimited`.** The default configuration logs to a file (`MELODY_LOG_PATH` defaults to `%kernel.logs_directory%/%kernel.environment%.log`), and the container opens it through [`logging.NewReopenableFileWriter`](../../logging/reopenable_file_writer.go) at the [journal modes](CONFIG.md#journal-modes), `0640` under `0750` directories by default, armed on `SIGHUP` in every process, the console commands included, so a long-running worker rotates as the http process does and no process whose journal is open takes `SIGHUP`'s default disposition of terminating — stop one with `SIGTERM` or `SIGINT`: a logrotate in its default rename-and-create mode moves the journal out from under the descriptor — writes into a renamed or deleted-but-open inode keep succeeding,
  so nothing errors while the fresh file stays empty — and the conventional `postrotate` `SIGHUP` now makes the writer open the path again and point every later record at the fresh file. A reopen that fails keeps the current descriptor writing and says so once on stderr. `copytruncate` remains a valid alternative where no signal can be delivered: the descriptor is opened with `O_APPEND`, whose per-write offset makes truncation-in-place safe, at the price of the small copy window that mode always carries. The stable majors keep the single-descriptor shape and the `copytruncate` prescription; the reopen door is this major's. The writer belongs to the logger, so the container's teardown closes it through the logger's `CloseWithContext`, and the writer's own `CloseWithContext` disarms the signal watcher before surrendering the descriptor.
- [`NewJsonLogger`](../../logging/json_logger.go) serializes writes through an internal mutex so concurrent calls produce cleanly-separated JSON lines on the underlying writer, stamped in UTC with the nanosecond field written to its full width, so the stamps sort as text into the order they were written. The stamp is taken **inside** that mutex, which is what makes the order of the stamps the order of the writes: taken above the lock it said when the record was formed, and the work sitting between the stamp and the write put records on the file in an order the stamps did not describe. The fixed width is the other half of the same guarantee — `RFC3339Nano` trims trailing zeros, so a record landing on a whole second rendered shorter and sorted ahead of every fractional record of that same second. What runs under the lock is assembly of already-encoded values and the write itself; the normalization of the caller's context **and its encoding** both stay outside it, because both run the
  caller's own code — a `MarshalJSON`, a `String` — which is unbounded work this logger does not own and which may itself log through this very logger. Errors in the context — top-level or nested inside the map and slice shapes the framework produces — render as their messages, except an error that also implements `json.Marshaler`, which is handed to the encoder for a structural rendering (`validation.ValidationErrors` opts in, so the log says what the response body says); a record whose context cannot be marshaled falls back to a line that keeps the context as rendered text beside the marshal error. A record whose level is not one of the five known ones is weighed at error priority — the unknown level is the case that least deserves silence — with the raw level as its label. `CloseWithContext` leaves the process console open, recognized by identity (`os.Stdout`/`os.Stderr` themselves) — a file the application opened on a console-looking path is really closed; `Closed()` answers
  lock-free, so the process-boundary exit handler is never queued behind a stalled write. The level-label map is copied at construction, so a reference the caller keeps cannot race the lock-free label reads. A failed write — a full disk, a read-only mount, a vanished volume — is echoed once for the life of the logger on stderr, written there directly rather than through `EmergencyLogger`, which is itself a JSON logger and would re-enter the write that just failed; the echo is skipped when the logger's own output already is stderr. Once, because a logger writing into a full disk fails on every record it is handed.

## Userland API

### Contracts (`logging/contract`)

Implemented in:

- [`./logging/contract/logger.go`](../../logging/contract/logger.go)
- [`./logging/contract/level.go`](../../logging/contract/level.go)
- [`./logging/contract/config.go`](../../logging/contract/config.go)

#### Types

- **Logger**
- **Level**
- **Context**
- **LevelLabel** — wraps a label value (string or int); use `LevelLabelFromString` / `LevelLabelFromInt` to construct
- **LevelLabels** — maps each `Level` to a `LevelLabel`
- **LoggingConfiguration** — holds the application-level logging module configuration

#### Levels

- `LevelDebug`, `LevelInfo`, `LevelWarning`, `LevelError`, `LevelEmergency`

#### Level labels

- [`LevelLabelFromString(s string)`](../../logging/contract/level.go) — constructs a `LevelLabel` from a string value
- [`LevelLabelFromInt(i int)`](../../logging/contract/level.go) — constructs a `LevelLabel` from an int value
- [`(LevelLabel).String()`](../../logging/contract/level.go) — returns the label as a string
- [`DefaultLevelLabels()`](../../logging/contract/level.go) — returns the default `LevelLabels` map (`"debug"`, `"info"`, etc.)
- [`(LevelLabels).LabelFor(level)`](../../logging/contract/level.go) — returns the label string for a level, falling back to the `Level` string value

#### Logging configuration

- [`const LoggingConfigurationName`](../../logging/contract/config.go) — registry key (`"logging"`)
- [`LoggingConfigurationFromModules(moduleConfigurations map[string]any)`](../../logging/logging_config.go) — what turns the `ConfigModule` registration described above into the logger's labels. A nil map answers the defaults, and a registration under the right name holding the wrong type panics rather than falling back

### Implementations and helpers (`logging`)

#### Constructors

- [`NewJsonLogger(output io.Writer, config JsonLoggerConfig)`](../../logging/json_logger.go) — the output is required; [`JsonLoggerConfig`](../../logging/json_logger.go) holds `MinLevel`, info when left out and an unknown level refused, `Labels`, the default labels when nil, `Clock`, the process clock when nil and a typed nil refused, `CauseChainDepth`, the links of an error's cause chain `LogError` writes, 8 when left out, at least 1, unlimited refused, and `ContextNormalizationDepth`, how deep a record's context is walked before the depth marker, 10000 when left out, from 1 to 10000; a field outside its rule is refused with a panic naming it
- [`NewReopenableFileWriter(path string, config ReopenableFileWriterConfig) (*ReopenableFileWriter, error)`](../../logging/reopenable_file_writer.go) — [`ReopenableFileWriterConfig`](../../logging/reopenable_file_writer.go) holds `FileMode`, the permission the file is created with, [`DefaultLogFileMode`](../../logging/reopenable_file_writer.go) (`0640`) when left out, and `DirectoryMode`, the permission every missing directory of the path is created with, [`DefaultLogDirectoryMode`](../../logging/reopenable_file_writer.go) (`0750`) when left out; a mode with a bit outside `0777`, a file mode without the owner's read and write or a directory mode without the owner's read, write and search is refused naming the field and the value in octal, and `Rotation`, the [`RotationConfig`](../../logging/rotation.go) with `MaxBytes` ([`DefaultRotationMaxBytes`](../../logging/rotation.go), 100 MiB, at least [`MinimumRotationMaxBytes`](../../logging/rotation.go)), `MaxAge` (none, at least
  [`MinimumRotationMaxAge`](../../logging/rotation.go)), `MaxGenerations` ([`DefaultRotationMaxGenerations`](../../logging/rotation.go), 5), `Compress` and `Clock`, judged by [`RotationMaxBytesRule()`](../../logging/rotation.go), [`RotationMaxAgeRule()`](../../logging/rotation.go) and [`RotationMaxGenerationsRule()`](../../logging/rotation.go), the lock beside the journal named by [`RotationLockSuffix`](../../logging/rotation.go) and a compressed generation by [`RotationCompressedSuffix`](../../logging/rotation.go) (see [Rotation](#rotation)). The writer creates the missing directories itself, on the first open and on every reopen, refusing with `failed to create the log directory` (`path`, `directory`); both modes are creation modes, the umask narrowing them and an existing file or directory keeping its own. It is the journal writer rename-based rotation needs, closed by `CloseWithContext`, its one close door, so it is not an `io.Closer`:
  [`Reopen()`](../../logging/reopenable_file_writer.go) opens the path fresh and swaps the descriptor, [`ArmReopenOnSignal(signals []os.Signal)`](../../logging/reopenable_file_writer.go) does it on each delivered signal — `SIGHUP` is the conventional choice, and the container arms exactly that — and [`CloseWithContext(closeContext)`](../../logging/reopenable_file_writer.go) disarms the watcher before surrendering the descriptor, stops waiting for a watcher stuck in a reopen when the context ends, answering its error while the close finishes in the background, and refuses a nil context naming `door` `ReopenableFileWriter.CloseWithContext`; the JSON logger closes a writer through its `CloseWithContext` first and through `io.Closer` only when it has no such door. A failed signal reopen is reported on standard error, since the writer is usually the journal, and the descriptor in use keeps writing, `ErrRotatedDescriptorNotClosed` announced apart; arming twice is refused, since two watchers
  would race each other's reopen.
- [`NewDefaultLogger(config DefaultLoggerConfig)`](../../logging/default_logger.go) — [`DefaultLoggerConfig`](../../logging/default_logger.go) holds `Labels`, the default labels when nil, and `CauseChainDepth`, as the JSON logger's
- [`NewNopLogger()`](../../logging/nop_logger.go)
- [`NewRequestLogger(logger loggingcontract.Logger, requestId string, contextKey string)`](../../logging/request_logger.go) — the http path's correlation rule: the real id wins the context key, and a different non-empty string claim survives beside it under the key suffixed `Claimed`
- [`NewProcessLogger(logger loggingcontract.Logger, processId string, contextKey string)`](../../logging/request_logger.go) — the console path's correlation rule, for a trusted caller: the generated id wins the context key, and a caller's own value — any type — is preserved verbatim under the key suffixed `Provided`
- [`NewStandardErrorLogger(logger loggingcontract.Logger, message string) *log.Logger`](../../logging/standard_logger.go) — the adapter net/http's `Server.ErrorLog` wants: one record per write, so a multi-line message — the `http: panic serving` line and the stack under it — is one record, at error for the `http: panic serving` line net/http writes when it recovers a handler panic outside the kernel — a defect that closed the connection, which a journal with an error threshold must show — and at warning for every other line, the line carried in the context under `line`, the message left as the one groupable string a query can key on. A nil logger, typed or untyped, is inert and an empty line writes nothing
- [`NewLoggingConfiguration(labels loggingcontract.LevelLabels)`](../../logging/logging_config.go)

#### Utilities

- [`GenerateProcessId()`](../../logging/process_id.go)
- [`ResolveOptionalLogger(logger loggingcontract.Logger, component string, field string) (loggingcontract.Logger, error)`](../../logging/optional_logger.go) — the reading of an optional logger, the [optional dependency](./CONTAINER.md#optional-dependencies) rule: the handed one, the emergency logger when nil, reached on every record so a component built before `CloseEmergencyLogger` still writes after it, and a typed nil refused as `<component> logger is a typed nil` naming `field`
- [`IsValidLevel(value loggingcontract.Level)`](../../logging/logger.go)
- [`LogError(logger loggingcontract.Logger, err error)`](../../logging/logger.go)

#### Recovery

- [`LogOnRecover(logger loggingcontract.Logger, options RecoverOptions)`](../../logging/recover.go) — deferred itself, `defer logging.LogOnRecover(logger, logging.RecoverOptions{})`, since `recover` answers only in the deferred frame; [`RecoverOptions`](../../logging/recover.go) holds `PanicAgain`, which re-panics what was recovered once it is logged, the panic ending there when left out
- [`LogOnRecoverAndExit(logger loggingcontract.Logger, recovered any, exitCode int, options ExitOptions)`](../../logging/recover.go) — the exit handler; [`ExitOptions`](../../logging/recover.go) holds the `BeforeExit` teardown hook, nil for none, and `BeforeExitBudget`, the budget it runs under, 10s when left out, at least 1ms, unlimited refused since this path must reach `os.Exit`. The panic path and the clean return release the same brokers, pools and tracer providers, so a budget honoured on one and ignored on the other would leave every command that exits non-zero closing under a figure its operator had already replaced
- [`RunShieldedStep(stepName string, options ShieldedStepOptions, step func(stepContext context.Context)) bool`](../../logging/recover.go) — the exit handler's own shield, offered to the one other caller that stands between a process and its end: it contains a panic inside the step and bounds how long the step may take, answering whether it finished. An abandoned step keeps running on its goroutine, so nothing it writes may be read by a caller that was told it did not finish
- [`ShieldedStepOptions`](../../logging/recover.go) — `Budget`, the budget the step runs under, for the process shutting down cleanly, whose services carry close budgets this package cannot see; 10s when left out, because this package cannot read the configuration — the logger it builds is what the configuration is loaded through — and at least 1ms. The step is handed a context carrying a deadline of HALF that budget, and the shield abandons it at the whole of it: a step told to finish at the very instant the shield gives up returns after the timer has already fired, so it is abandoned every time and what it was writing reaches nobody. An unlimited budget installs no deadline at all, on the context or on the shield, and the step is waited out. A budget outside its rule is not panicked, since the shield exists so that nothing on the exit path panics: the refusal is echoed on stderr naming the field and the step runs under 10s

#### Emergency logger

- [`EmergencyLogger()`](../../logging/emergency_logger.go)
- [`CloseEmergencyLogger(closeContext context.Context) error`](../../logging/emergency_logger.go) — lets the emergency logger go and waits for a write still in flight at most as long as `closeContext` (nil waits unbounded), answering `ErrJsonLoggerCloseWaitExpired` when it ends first; the application close passes its own close context

#### Container/runtime access

- [`const ServiceLogger`](../../logging/service_resolver.go)
- [`LoggerMustFromRuntime(runtimeInstance containercontract.Runtime)`](../../logging/service_resolver.go)
- [`LoggerFromRuntime(runtimeInstance containercontract.Runtime) loggingcontract.Logger`](../../logging/service_resolver.go) — never nil: a logger that cannot be resolved, a typed nil included, is reported through the emergency logger and answered as the emergency logger, so no line is dropped
- [`LoggerMustFromResolver(ctx context.Context, resolver containercontract.Resolver)`](../../logging/service_resolver.go)
- [`LoggerFromResolver(ctx context.Context, resolver containercontract.Resolver) (loggingcontract.Logger, error)`](../../logging/service_resolver.go)
