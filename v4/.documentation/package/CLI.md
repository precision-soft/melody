# CLI

The [`cli`](../../cli) package provides core primitives for Melody's command-line integration: command contracts, root command wiring, and shared output/styling helpers.

## Subpackages

- [`cli/contract`](../../cli/contract)\
  Public contracts for CLI commands and flag definitions.

- [`cli/output`](../../cli/output)\
  Output helpers (flags/options, printers, table rendering, and structured envelopes) used by commands.

> Looking for a crontab generator? The cron integration lives in its own module: see [`integrations/cron/`](../../../integrations/cron/) (use the [`v4`](../../../integrations/cron/v4/) binding).

## Responsibilities

- Define the `clicontract.Command` interface used by Melody to integrate userland commands.
- Provide `cli.NewCommandContext(...)` to create the root command, and `cli.NewRoot(...)` for a command tree that owns its command list.
- Provide `cli.Register(...)` and `Root.Register(...)` to register a command (including deterministic name validation and runtime-aware shutdown).
- Provide `cli.DispatchCommand(...)` for a caller that runs one command inside a process it owns.
- Expose shared ANSI styling constants for consistent CLI output.

## Exported API

### Contracts (`cli/contract`)

- [`clicontract.Command`](../../cli/contract/command.go)
- [`clicontract.CommandContext`](../../cli/contract/type.go) (alias)
- [`clicontract.Flag`](../../cli/contract/type.go) (alias)
- [`clicontract.StringFlag`](../../cli/contract/type.go) (alias)
- [`clicontract.StringSliceFlag`](../../cli/contract/type.go) (alias)
- [`clicontract.BoolFlag`](../../cli/contract/type.go) (alias)
- [`clicontract.IntFlag`](../../cli/contract/type.go) (alias)
- [`clicontract.DurationFlag`](../../cli/contract/type.go) (alias), read with `CommandContext.Duration(name)`; the engine parses the value with `time.ParseDuration`, untrimmed, and answers a value it cannot parse or its `Validator` refuses before the command runs, naming the flag

### Root command wiring (`cli`)

- [`cli.NewCommandContext(applicationName string, applicationDescription string) *clicontract.CommandContext`](../../cli/command.go)
- [`cli.Register(commandContext *clicontract.CommandContext, command clicontract.Command, runtimeInstance containercontract.Runtime)`](../../cli/command.go)
- [`cli.Root`](../../cli/root.go)
- [`cli.NewRoot(applicationName string, applicationDescription string, config cli.RootConfig) *cli.Root`](../../cli/root.go)
- [`cli.RootConfig{Version, Writer, ErrorWriter, ErrorCauseChainDepth}`](../../cli/root.go) — the zero value is an undeclared version, the process's standard streams and eight causes on an error line; a nil or typed-nil stream is the standard one; `ErrorCauseChainDepth` is at least 0 and never unlimited, a value outside the rule panicking `NewRoot` naming the field
- [`cli.MetadataErrorCauseChainDepth`](../../cli/root.go) — the root metadata key the resolved depth is kept under
- [`cli.Root.Register(command clicontract.Command, runtimeInstance containercontract.Runtime)`](../../cli/root.go)
- [`cli.Root.Run(ctx context.Context, arguments []string) error`](../../cli/root.go)
- [`cli.Root.CommandNames() []string`](../../cli/root.go)
- [`cli.DispatchCommand(runtimeInstance containercontract.Runtime, command clicontract.Command, arguments []string, options cli.DispatchOptions) error`](../../cli/dispatch.go) — runs under `runtimeInstance.Context()`
- [`cli.DispatchOptions{ApplicationVersion, Writer}`](../../cli/dispatch.go)
- [`cli.MaxInstancesFlagName`, `cli.InstanceIndexFlagName`](../../cli/instance_flag.go) — `max-instances` and `instance-index`, the flags a scheduler appends to the command line of a command it runs as several instances (the cron generator's `EntryConfig.Instances`), which the command declares to read its share

The application's version has one source, `ApplicationConfig.Version`, which the application hands to `RootConfig.Version` when it builds the tree it dispatches from. The root then shows `--version`, without the engine's `-v` alias, which melody keeps for the verbosity, printing `<name> version <version>`, `<unknown>` when no version is declared, the root's help naming it in a `VERSION:` block, and every command registered on the tree reads the version off the root through `output.ApplicationVersionOf`, which `output.ParseOptionsFromCommand` copies into `Option.ApplicationVersion` and `output.NewMeta` writes into the meta of every document, `""` when undeclared. A command run through `DispatchCommand` is the root of its own tree, so the version it reads is `DispatchOptions.ApplicationVersion`: a caller dispatching inside an application's command, as the cron runner does, hands on its own `output.ApplicationVersionOf(commandContext)`.

### The flag and context layer

The flag and context types are **type aliases of [`github.com/urfave/cli/v3`](https://github.com/urfave/cli)**: `CommandContext` is that library's `Command`, and a command reads its flags by name (`String`, `Bool`, `Int`, `StringSlice`, `IsSet`), its positional arguments through `Args().Slice()` and its output stream through the `Writer` field. A flag is one of the engine's own flag structs, so `Required`, `Aliases`, `Hidden`, a typed `Validator` and the engine's other fields are declared on it directly. The engine writes parse state into the flag instances it is handed, so `cli.Register`, `Root.Register` and `cli.DispatchCommand` hand it fresh instances of the flags a command's `Flags()` answers — the exported declaration copied, the parse state new — and a `Flags()` that answers the same instances on every call is dispatched as any other; a flag's `Destination` still receives the parsed value, the one pointer every dispatch writes into, so two dispatches in flight share it.

Because the types are aliases, urfave/cli v3's method set is part of melody v4's surface: a urfave major is a melody major. Melody owns the command contract, [`clicontract.Command`](../../cli/contract/command.go), and the output envelope, not the parser (see the [versioning policy](../UPGRADE.md#versioning-policy-for-breaking-changes)).

The four standard integer flags of `output.StandardFlags()` parse in base ten, and so do the framework's own command flags (`melody:messagebus:consume --limit` and `--concurrency`, the outbox relay's `--limit`, the bunorm encrypt command's `--batch`), through `output.DecimalIntegerConfig()`: `--limit=010` is ten, `--limit=08` is eight and `--limit=0x10` is refused. A command's own integer flag declares its own base through its `Config`, `output.DecimalIntegerConfig()` or another; left unset, the engine infers it from the literal.

A spelling a command declares twice — an alias repeating another flag's name, two flags sharing an alias — an empty alias and a nil flag are refused with a panic where the command is registered: the parser resolves a spelling to the first flag declaring it, so the second would be parsed as the first with nothing said. The engine's own help flag, `help` with its alias `h`, is on every command, so a flag spelled either way is refused the same. A flag that sets `ValidateDefaults` and whose declared default its own `Validator` refuses is refused there too, by name, where the engine would refuse every run without naming the flag. A flag that leaves `ValidateDefaults` false is not checked: the engine validates only the values it parses, so its validator may refuse the zero default of a flag a run leaves out or must give.

### ANSI styling (`cli`)

- [`cli.AnsiReset`](../../cli/style.go)
- [`cli.AnsiBold`](../../cli/style.go)
- [`cli.AnsiCyan`](../../cli/style.go)
- [`cli.AnsiGreen`](../../cli/style.go)
- [`cli.AnsiYellow`](../../cli/style.go)
- [`cli.AnsiRed`](../../cli/style.go)
- [`cli.AnsiBackgroundGreen`](../../cli/style.go)
- [`cli.AnsiBackgroundRed`](../../cli/style.go)
- [`cli.AnsiWhite`](../../cli/style.go)
- [`cli.AnsiEraseLine`](../../cli/style.go)

### Output helpers (`cli/output`)

This subpackage provides shared helpers that commands can use for consistent output formatting.

- Flag names (string constants):
    - [`FormatFlagName`, `NoColorFlagName`, `VerboseFlagName`, `VerbosityFlagName`, `QuietFlagName`, `OrderFlagName`, `LimitFlagName`, `OffsetFlagName`, `TableMaxWidthFlagName`](../../cli/output/flag.go)
    - [`output.MergeFlags(standard []clicontract.Flag, commandSpecific []clicontract.Flag) []clicontract.Flag`](../../cli/output/flag.go) — concatenates the two sets and, when the command-specific set is not empty, **panics on a duplicated flag name**, and on a nil flag — an empty set hands the standard set back unchecked: the parser resolves a name to the first declaration, so a command-specific flag reusing a standard name would be silently inert. Do not reuse the `*FlagName` names.

- Output format and ordering:
    - [`type Format`](../../cli/output/format.go) with constants [`FormatTable`, `FormatJson`, `FormatJsonPretty`](../../cli/output/format.go)
    - [`type SortOrder`](../../cli/output/format.go) with constants [`SortOrderAscending`, `SortOrderDescending`](../../cli/output/format.go)

- Flags and options:
    - [`output.StandardFlags()`](../../cli/output/standard_flag.go)
    - [`output.DebugFlags()`](../../cli/output/standard_flag.go)
    - [`output.ParseOptionsFromCommand(...)`](../../cli/output/option_parser.go)
    - [`output.NormalizeOptions(options output.Options) (output.Options, error)`](../../cli/output/option_parser.go) — reads an unknown format as `table` and an unknown order as `asc`, and refuses a `Limit`, an `Offset` or a `TableMaxWidth` its rule does not admit, naming the field
    - [`type Options`](../../cli/output/option.go) — the zero value is the default: a table in ascending order, no item limit, no offset and a table 120 characters wide. `Limit`, `Offset` and `TableMaxWidth` are [`bound.Count`](../../bound/limit.go) limits decided by [`OptionsLimitRule()`, `OptionsOffsetRule()` and `OptionsTableMaxWidthRule()`](../../cli/output/option.go): the limit left out is no limit, `bound.Of(0)` lists nothing and unlimited is admitted; the offset left out is 0, a value is at least 0 and unlimited is refused; the table width left out is 120, a value is at least 1 and unlimited lets the table be as wide as its content

- Printing and rendering:
    - [`output.Printer`](../../cli/output/printer.go) — the interface `SelectPrinter` answers with, exported so a caller can hold what it returns. **The set of formats is closed**: `table`, `json` and `json-pretty`, decided by [`isFormatSupported`](../../cli/output/format.go) and [`SelectPrinter`](../../cli/output/printer_selector.go), with no registration door. Implementing `Printer` in userland therefore gets a type that nothing dispatches to — `--format` refuses any value the two functions above do not know, before a command runs. This is deliberate for now, and it is the one exported interface of the framework that is not an extension point: the envelope, the flag set and the two renderings are the contract every melody command shares, and a fourth rendering chosen by an operator would make `--format=json` mean something different per application. A command that needs its own rendering writes it inside the command, from the envelope it already holds.
    - [`output.Render(...)`](../../cli/output/renderer.go) — prints the envelope and then returns an **exit-coded error** when the envelope carries an error, so a failing command leaves the process with a non-zero status and a shell gate such as `app debug:container app.missing || exit 1` holds. The error travels **unmarked**, so the exit path also writes it to the application log — the rendered report lives only on the output streams. A printing failure is returned with the envelope's own failure preserved as its cause, never in its place; a write the sink accepted only in part, with no error, is a printing failure too, remembered as `io.ErrShortWrite` — the sink is the application's, and a report it truncated must not end under a success banner.
    - [`output.SelectPrinter(option output.Options) (output.Printer, error)`](../../cli/output/printer_selector.go) — refuses a `TableMaxWidth` its rule does not admit, whatever the format

- List payloads:
    - [`output.NewListPayload(items []T, config output.ListPayloadConfig) output.ListPayload[T]`](../../cli/output/list_payload.go) — `Total`, `Limit` and `Offset`; the document carries the limit and the offset as given, `null` when left out
    - [`output.WindowItems(items []T, limit bound.Count, offset bound.Count) ([]T, error)`](../../cli/output/list_payload.go) — the shared `--limit`/`--offset` window over an already-ordered slice, so a command never bounds-checks the flags itself: a limit left out or unlimited runs to the end, `0` lists nothing, an offset past the end yields an empty window, and a negative limit or offset is refused naming the field. Report `Total` from the full slice and `Items` from the window.

- Table output:
    - [`output.NewTableBuilder() *output.TableBuilder`](../../cli/output/table_builder.go)
    - [`output.NewTablePrinter(config output.TablePrinterConfig) *output.TablePrinter`](../../cli/output/table_printer.go) — [`TablePrinterConfig.MaxWidth`](../../cli/output/table_printer.go) caps the table's width in characters: 120 when left out, at least 1, `bound.UnlimitedCount()` no cap, the printer `SelectPrinter` answers for an unlimited `TableMaxWidth`; a refused value is a panic naming `TablePrinterConfig.MaxWidth`

- Structured envelopes:
    - [`output.NewEnvelope(...)`](../../cli/output/envelope_factory.go)
    - [`output.NewMeta(command string, config output.MetaConfig) output.Meta`](../../cli/output/envelope_factory.go) — `Arguments`, `Option`, `StartedAt`, `Duration` and `Version`; an empty Melody or Go version is the running binary's, and the application's is the option's
    - [`output.NewWarning(code, message, details)`](../../cli/output/envelope_factory.go)
    - [`output.NewError(code string, message string, config output.ErrorConfig) *output.Error`](../../cli/output/envelope_factory.go) — `Details` and `Cause`
    - [`output.NewErrorCause(message, details)`](../../cli/output/envelope_factory.go)
    - [`output.NewListPayload[T](items, config)`](../../cli/output/list_payload.go)
    - [`output.Envelope`](../../cli/output/envelope.go)

- Application version:
    - [`output.ApplicationVersionOf(commandContext *clicontract.CommandContext) string`](../../cli/output/application_version.go)
    - [`output.MetadataApplicationVersion`, `output.UnknownApplicationVersion`](../../cli/output/application_version.go)

### Standard output flags

[`output.StandardFlags()`](../../cli/output/standard_flag.go) is the shared flag set for a command that renders an envelope. [`output.DebugFlags()`](../../cli/output/standard_flag.go) returns the same flags with `--quiet` defaulted to `false` instead of `true`; the flag set is otherwise identical.

| Flag            | Type   | Default (`StandardFlags`)                                                                                   |
|-----------------|--------|-------------------------------------------------------------------------------------------------------------|
| `--format`      | string | `table` (`table`, `json`, `json-pretty`)                                                                    |
| `--no-color`    | bool   | `false`                                                                                                     |
| `--verbose`     | bool   | `false`                                                                                                     |
| `--verbosity`   | int    | `0` (accepts `-v`/`-vv`/`-vvv` through the argument normalization of the application and `DispatchCommand`) |
| `--quiet`       | bool   | `true` (`false` under `DebugFlags`)                                                                         |
| `--order`       | string | `asc`                                                                                                       |
| `--limit`       | int    | left out: no limit; `0` lists nothing                                                                       |
| `--offset`      | int    | left out: `0`                                                                                               |
| `--table-width` | int    | `120`, at least `1`                                                                                         |

Note the flag is spelled `--table-width`, though its constant is `TableMaxWidthFlagName`.

The integer flags refuse a negative value at parsing, naming the flag, and `--table-width` refuses a value below 1. A flag left out leaves its `Options` field absent, so the field's rule decides the default: a limit given as `--limit=0` is the value zero, not "no limit". An `Option` assembled in code goes through the same rules in `NormalizeOptions`, which refuses what the flags would have refused.

Four behaviours are worth knowing before wiring a command against these, alongside the exit-code rule noted on `output.Render` above:

- **`--format=json` emits the envelope document and nothing else, on ONE line.** [`JsonPrinter`](../../cli/output/json_printer.go) encodes the `Envelope` compactly, terminated by a newline, and writes no headers, banners or trailing prose, so the output pipes straight into `jq` — and a long-running command that renders a document per unit of work is a stream a line reader can follow, handing each line to a parser whole. Use `--format=json-pretty` for the same document indented for reading by hand, or `| jq` where the pipeline already has it; the two formats differ in whitespace alone and every rule below holds for both. Selecting it also **implies `--no-color`**: [`NormalizeOptions`](../../cli/output/option_parser.go) forces `NoColor` on for the JSON format, because a single machine-readable document must not carry ANSI escapes — passing `--no-color=false` alongside `--format=json` does not put them back.
- **`--format` and `--order` reject an unrecognised value.** Both carry a flag `Validator`, so argument parsing fails with `unsupported output format "…", expected "table", "json" or "json-pretty"` (respectively `unsupported sort order "…", expected "asc" or "desc"`) instead of quietly using the default. [`NormalizeOptions`](../../cli/output/option_parser.go) *does* coerce an unsupported value to the default, but that is a defensive floor for an `Option` assembled in code, not the path a command-line argument takes.
- **`--quiet` suppresses the headers, never the warnings or the error.** The table printer renders the `WARNINGS` block and the envelope error (message, code, details, cause) under quiet as well — they are what the command said beside its result; only the warning *details* stay behind `--verbose`. The JSON document has always carried both. The run banner [`cli.Register`](../../cli/command.go) wraps around a registered command is decoration under the same contract: quiet suppresses it entirely, so a `StandardFlags` command's default invocation prints its own output alone and `--quiet=false` brings the frame back, while a `DebugFlags` command keeps its banner by default. The `[error]` line a failing command ends with, its message followed by up to `RootConfig.ErrorCauseChainDepth` causes (eight when left out; `ApplicationConfig.CliErrorCauseChainDepth` for an application) as `: cause 1: …: cause 2: …` (each escaped to one line and cut at 512 bytes, a link the text before it ends with
  left out), is not part of that frame: it is written whatever quiet says and in every format, since it is the failure's one answer on the terminal, and it goes to the error stream (the command's `ErrWriter`, standard error by default), so a command whose output is a document redirected to a file never ends it with the line. A command that declares no `--quiet` flag reads it as false and keeps the banner; `melody:openapi:generate` and `melody:wiring:generate`, whose output is a document, declare the flag themselves with the `StandardFlags` default, so the document printed to stdout is not wrapped in the frame. The banner reads `--format`, `--no-color` and `--quiet` by those names, from whichever flag the command declares under them, and nothing else: a command's own `--limit`, `--offset` or `--table-width` reaches it unjudged, the output rules applying only where the command calls `output.NormalizeOptions` or `output.WindowItems` itself.
- **The `-v`/`-vv`/`-vvv` normalization reads the command's flags.** It runs in the application's console entry and in `DispatchCommand`, so a root built by hand with `cli.NewCommandContext` and run on its own gets no rewrite. A standalone argv token of that exact shape becomes `--verbosity=N`, unless it stands as the value of the flag before it: a flag of the dispatched command (or of the root) that takes a value, written `--name` or `-name` without `=`, so `some:cmd --pattern -vv` hands `--pattern` the value `-vv`, as the library reads it, while `--dry-run -v`, a bool flag, and `--pattern=x -v` leave `-v` to the rewrite. Everything after the `--` terminator is left alone, unless the terminator itself stands as a flag's value. The rewrite is [`cli.NormalizeVerbosityArguments(arguments, flags)`](../../cli/verbosity.go), handed the command's flags: [`cli.DispatchCommand`](../../cli/dispatch.go) hands it the dispatched command's, and the application's console entry calls
  `Root.NormalizeVerbosityArguments(arguments)`, which reads the flags of the registered command the line names, the first argument after the program name that is no flag; a command an in-process runner dispatches with `-vv` reads level 2 as it does from a shell. A positional `help` or `h` is the command's own argument; `--help` prints the usage.

## Usage

```go
package main

import (
    "context"

    "github.com/precision-soft/melody/v4/cli"
    clicontract "github.com/precision-soft/melody/v4/cli/contract"
    "github.com/precision-soft/melody/v4/container"
    "github.com/precision-soft/melody/v4/exception"
    "github.com/precision-soft/melody/v4/container/runtime"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
)

type HelloCommand struct{}

func (instance *HelloCommand) Name() string {
    return "example:hello"
}

func (instance *HelloCommand) Description() string {
    return "prints a hello message"
}

func (instance *HelloCommand) Flags() []clicontract.Flag {
    return []clicontract.Flag{}
}

func (instance *HelloCommand) Run(runtimeInstance containercontract.Runtime, commandContext *clicontract.CommandContext) error {
    _, _ = commandContext.Writer.Write([]byte("hello\n"))

    return nil
}

func main() {
    ctx := context.Background()

    serviceContainer := container.NewContainer(container.ContainerConfig{})
    /* a container built by hand is closed by the hand that built it: there is no exit handler here to close it */
    defer func() {
        _ = serviceContainer.CloseWithContext(context.Background())
    }()

    scope := serviceContainer.NewScope()

    runtimeInstance := runtime.NewRun(
        ctx,
        scope,
    )

    rootCli := cli.NewCommandContext(
        "example",
        "example application",
    )

    cli.Register(rootCli, &HelloCommand{}, runtimeInstance)

    runErr := rootCli.Run(ctx, []string{"example", "example:hello"})
    if nil != runErr {
        exception.Panic(
            exception.NewError(
                "cli run failed",
                nil,
                runErr,
            ),
        )
    }
}
```

## Footguns & caveats

- A command writes the [boot warnings](SECURITY.md#boot-warnings) the application boot collected once, before it runs, into its configured journal, stderr when `MELODY_LOG_PATH` is empty. `MELODY_BOOT_WARNINGS_IGNORED`, the key an http process reads too, leaves listed codes out; see [CONFIG](CONFIG.md#boot-warnings-ignored).
- `cli.Register(...)` fails fast via the [`exception`](../../exception) package if the root, command, or runtime instance is nil.
- Command names are normalized using `strings.TrimSpace(...)`. Empty names and duplicates are rejected.
- `cli.NewCommandContext(...)` installs an inert exit handler on the engine: left at its default the engine ends the process itself, from inside `Run`, on any error a command returns — and Melody owns the exit, so the application's deferred `CloseWithContext` and its structured error record would never run. A caller may set `ExitErrHandler` back on the returned command; `cli.Root` keeps the inert handler with no door to remove it.
- `cli.Register(...)` copies the root's `Writer` and `ErrWriter` onto the command it registers, so a stream set on the root command afterwards does not reach it. A `cli.Root` holds its streams from `RootConfig`, fixed at `NewRoot`, and `Root.Register` stamps them on every command it registers. The engine defaults each command's stream separately, to the process's standard output, so a writer set on the tree alone would leave every command writing past it. A typed nil stream, on the root or in `RootConfig`, is copied as the nil the engine defaults.
- `cli.DispatchCommand(...)` adds none of what `Register` adds around a command — no banner, no scope close, no exit handling — and is for a caller that runs one command inside a process it owns, such as a scheduler. One engine behaviour travels with the runtime's context: a command dispatched under a runtime whose context **descends from another command's action** inherits that command's flag set, so an argument naming a flag only the outer command declares is accepted rather than refused. Dispatch under a runtime of the process's own context, which is what every caller inside Melody does, and the command is parsed against its own flags alone. `arguments[0]` is the name the command was invoked under, as for `Root.Run`; `DispatchOptions.Writer` receives the command's output and the parser's refusals, left out discarding them, and the command's error is answered as it is.
- A line is refused, by `Root.Run` and `DispatchCommand`, when an argument would hide the ones after it: an empty argument or a lone `-` with an argument that is not empty after it, and an argument such as `-5` with a flag after it. The engine reads such a line in part and reports nothing, so `replay "$NAME" --dry-run` with an empty `NAME` would run without `--dry-run`. Put the flags first, then `--`, then the argument: `replay --dry-run -- "$NAME"`. A flag's own value may be empty, `-` or negative.
- Registered command execution closes `runtimeInstance.Scope()` after `Run(...)` returns and may fold that close's failure into the command's result; on a panic it closes the scope too, within five seconds, before the panic goes on to the caller that recovers it; the container is deliberately left open on either outcome — the recover handler that owns the exit resolves the final record's logger through it and closes it between the record and `os.Exit`. On a panic the finish banner reports `[failed]` before the panic is re-raised unchanged.
