# WIRING

The [`wiring`](../../wiring) package renders container service registrations from the source at build time. It walks the constructors of the packages you declare with `go/parser`, resolves each constructor's dependencies — services from the container by type, scalars from the configuration parameter they are bound to — and writes an ordinary Go file that registers them all. Go cannot enumerate a package's types at run time, and a package no one imports is not in the binary at all, so the scan Symfony performs when it compiles its container is done here at build time; the generated file being ordinary source means an unfilled dependency is a compile error rather than a boot-time surprise.

## Scope

The wiring generator is responsible for:

- declaring which packages to scan and how scalar constructor arguments are filled ([`BindSet`](../../wiring/bind_set.go)),
- discovering every `NewX` constructor under those packages, `New` alone or followed by an upper-case letter, so `NewsFeed` and `NewestOrder` are not constructors, and describing what it returns and needs ([`Scan`](../../wiring/scanner.go)),
- rendering type-correct registration source that a normal build compiles ([`Generate`](../../wiring/generator.go)),
- exposing the generation as the in-application command [`melody:wiring:generate`](../../wiring/generate_command.go).

## Subpackages

None. The package exposes `BindSet`/`PackageBinding`, the `Generate`/`Scan` entry points and the `GenerateCommand`.

## How it works

A constructor is any exported `func NewX(...) (T, error)` or `func NewX(...) T` with a named return type. For each one, every argument that is **not** a scalar is resolved from the container by type (`container.FromResolverByType`); every scalar argument (a string, a number, a bool, a `time.Duration`) is filled from the configuration parameter it is **bound** to. A `context.Context` argument receives the context of the resolution that builds the service, `resolver.Runtime().Context()`, and a `containercontract.Runtime` argument that resolution's runtime, `resolver.Runtime()`; both are matched by import path, and a pointer to a context is refused.

A bind maps an argument name to a parameter name, declared in one of three scopes, in order of precedence:

1. on the constructor itself, with a `//melody:bind argumentName=parameter.name` directive;
2. on the scanned package, with `PackageBinding.Name(argumentName, parameterName)`;
3. across every scanned package, with `BindSet.Name(argumentName, parameterName)`.

`//melody:ignore` skips a constructor entirely, and accepts a trailing reason — `//melody:ignore kept as a test double`. `//melody:service SomeConstant` additionally registers the service under the name the package already exports (referencing the constant, not copying its value), so the name-based lookups a package exposes keep resolving once its registration moves to the generator. `//melody:service` names exactly one Go identifier: a selector, a second name or anything else is refused naming its line, since it would be rendered verbatim or dropped. A directive is written with no blank after the slashes, as a compiler directive is: `// melody:ignore` is refused naming its line, since read as prose it would fail open. A directive is a line comment: one written as a block comment, `melody:scoped` between `/*` and `*/`, the project's comment style, is refused naming the line and the line comment expected, attached or detached, since read as prose it would fail open — a scoped service
registered as a singleton, an ignored constructor registered. A directive belongs in the doc comment directly above its constructor: one a blank line detaches, one written anywhere else in the file, or one on a function the scan does not take as a constructor, in a main package too (a method, an unexported function, a name not `New` or `New` followed by an upper-case letter), is refused naming its line, since the scan reads the doc comment of a constructor alone. A second `//melody:service` on one constructor, or a second bind of one argument, is refused too, where the later one replaced the first. A directory holding its own `go.mod` is another module and is not scanned. The output path is related to the scanned directories through their symlinks, so an `--out` that reaches one through a link is refused as inside it.

`//melody:scoped` marks a constructor as request-lifetime: it is emitted into a second generated function, `<function>Scoped(registrar containercontract.ScopedRegistrar)`, through `MustRegisterScoped` / `MustRegisterScopedType`. Two functions rather than one, because the two registrars arrive at two different module hooks and neither satisfies the other — call the first from `RegisterServices` and the second from `RegisterScopedServices` (see [APPLICATION](APPLICATION.md) and [CONTAINER](CONTAINER.md)). The scoped function is emitted only when a constructor carries the directive, so a project that declares nothing scoped regenerates the file it already had.

Generation **fails** when a scalar argument no bind covers, and — when run through the command, which executes inside the booted application — when a bind points at a parameter the running configuration does not declare. A constructor the generator cannot wire (generic, variadic, returning more than a value and an error, returning only an `error`, `any` or a bare scalar) is reported with its location and reason rather than dropped silently, as is every declared bind — and every declared exclude — that matched nothing. `--strict` turns those losses into a single failure carrying all of them.

Generation also fails, at the site, on what would otherwise fail open: an unknown `//melody:` directive (every directive fails open when it is dropped — a mistyped `scoped` demotes a request-lifetime service to a never-closed singleton), a malformed or empty `//melody:bind` assignment and an empty `//melody:service` (the override beside the constructor would silently fall back to a broader bind, and the service would register by type alone, so every lookup by its name constant fails at boot), a malformed exclude pattern (`path.Match`'s error would be read as "matches nothing"), an empty half on a package binding (an empty directory would scan the whole project tree as one package), a constructor not declared `//melody:scoped` that takes a value of one request (`httpcontract.Request`, `RequestContext`, `Response`, `sessioncontract.Session`, `securitycontract.Token`, `containercontract.Scope`) or that takes the resolution's context or runtime and returns a struct of the scanned packages
keeping a `context.Context`, a `context.CancelFunc` or a `containercontract.Runtime` in a field (a process service is built by whichever request resolves it first and would keep that request's context past it; the field is read one level deep, on a struct the scanned packages declare, so a constructor returning an interface is not judged), and two constructors that would register the same container key — two `New*` returning one type, or two naming one service constant — which the generated file would otherwise turn into a boot panic naming only the type. The collision check reads the type, not a name constant's value, so a type registration and a named one that spell the same service name still meet at boot.

## The command

`melody:wiring:generate` is **not** auto-registered; wire it in the composition root against a `BindSet`, so it checks binds against the parameters the running configuration actually declares:

```go
app.RegisterCliCommand(wiring.NewGenerateCommand(config.NewWiringBindSet(), wiring.GenerateConfig{}))
```

The target — the package, the registration function, the scoped function and the build tags — is the `GenerateConfig` the command is built with, declared once beside the bind set and handed to the bootstrap program too, so the two write the same file; `--package`, `--function`, `--scoped-function` and `--tags` are not flags. [`Generate`](../../wiring/generator.go) owns the target's defaults and checks, so the command and a bootstrap program write the same file from the same config: `PackageName` [`DefaultGeneratePackageName`](../../wiring/generator.go) (`config`) when empty, `FunctionName` `RegisterGeneratedServices` when empty, `ScopedFunctionName` the registration function's name with `Scoped` appended when empty (emitted only when a constructor carries `//melody:scoped`). A constructor is kept out of the wiring by `//melody:ignore <reason>` on it; there is no exclude pattern.

Flags: `--out <path>` (write to a file relative to the project directory, with the report lines on the command's writer beside the `wiring written to` line; prints the source alone to stdout when empty, and the report lines then go to the application's journal one record per line — the lines that state a fact of a scan that worked as information (the counts of what was registered, the vendor trees stepped over), every line naming lost coverage (a skipped constructor, an unmatched bind, a file the build constraints left out, bind targets unchecked) as a warning, so a journal read at the usual production threshold keeps them; the reach of the global binds, and an unmatched directive bind, name each constructor by its import path, and the reach is a warning too, since a global bind reaches every constructor declaring an argument of that name and the line is where an operator learns how many that is, but it is ONE record for the whole report rather than one per bind — its message names how
many binds reached and its context carries a line apiece — so a clean generation raises
exactly one warning however many binds it resolved, and none at all without them; to stderr, the console journal of a command and the emergency journal alike, since stdout is the source; a logger the application substituted for the container's cannot be read, so an application journaling to stdout through its own logger keeps the report out of the source by giving `--out`), `--quiet` (default `true`: the run banner is not written around the printed source; `--quiet=false` brings it back), `--no-color`, `--strict`, `--report-vendor` (name the vendor directories the scan stepped over), `--report-excluded` (name the build-excluded files that hold a constructor candidate). The committed generated file is what the application registers, so it is regenerated whenever a scanned constructor changes and kept under version control.

A file the build excludes contributes nothing to the binary the wiring is generated for, so the scan skips it — the unsatisfied half of a tag pair, a foreign `GOOS` suffix, a `//go:build ignore` script. `GenerateConfig.BuildTags` tells the scan which tags the binary carries, so a constructor gated on one of them is scanned instead of dropped with its service silently missing; each is a plain tag identifier, trimmed, an empty one dropped, and a constraint expression — a negation, a space-separated pair, a comma-joined list — is refused by `Generate`, naming the field and the index, rather than quietly matching no file. The generated source is then specific to that tag set and must be built with the same tags, since it names constructors an untagged build does not have. `--report-excluded` names the excluded files that do hold a constructor candidate, so a service missing from the output traces back to the tag it needs; a file named with a leading `_` or `.`, which the go tool ignores whatever the tags, is neither scanned nor reported; `--strict` does not fail on them, because the scan cannot know which
target the file was written for.

## Usage

Declare the bind set — which packages to scan and how their scalar arguments are filled:

```go
func NewWiringBindSet() *wiring.BindSet {
    bindSet := wiring.NewBindSet()

    bindSet.Package("github.com/acme/app/repository", "repository")

    bindSet.Package("github.com/acme/app/service", "service")

    bindSet.Package("github.com/acme/app/reporting", "reporting").
        Name("catalogTitle", "app.catalog_title").
        Name("maxItemsPerPage", "app.max_items_per_page")

    return bindSet
}
```

Every constructor argument that is a service needs no bind — it is resolved by type. Only the scalars that cannot come from the container are named. Regenerate after adding a constructor:

```
go run . melody:wiring:generate --out generated/wiring_gen.go
```

and delegate to the generated function from `RegisterServices`:

```go
func (instance *Module) RegisterServices(registrar applicationcontract.ServiceRegistrar) {
    generated.RegisterGeneratedServices(registrar)
}
```

## Footguns & caveats

- The scan is directory-relative to the **project directory** the running application reports (`kernel.project_directory`), the same directory `--out` writes into; the declared directories are plain paths joined onto it.
- The scanned directories must not include the package the generated file is written into, or the generated file would import its own package — the command refuses an `--out` inside a scanned directory for exactly this reason, reading the containment on path components (a directory named `..hidden` inside the scanned one is inside it) and refusing an output path it cannot relate to a scanned directory rather than reading the failed relation as outside.
- A generated provider reads the configuration through `config.ConfigFromResolver` and each scalar through `Get` and the error-answering accessor (`Text`, `Bool`, `Int`, `Float`, `Duration`), so a parameter missing from the running configuration, or holding another type, is the provider's error naming the parameter and the argument, never a panic inside the provider.
- A constructor whose scalar argument narrows the accessor's widest type (a `uint8`, a `byte`) is range-guarded in the generated provider, so an out-of-range parameter is an error naming the parameter rather than a silent wrap.
- The generated file opens with the `// Code generated ... DO NOT EDIT.` marker Go tooling recognizes; edit the constructors and regenerate, never the generated file. The command replaces only a file opening with that marker (or an absent or empty one) — a mistyped `--out` pointing at a hand-written file is refused — and the write lands through a temp file and a rename, so an interrupted run leaves the previous file intact.
- A symlink standing where a declared directory should be is resolved before the walk; a symlinked **sub**directory stays out of the scan, exactly as the go tool leaves it out of a build.
- The scan evaluates build constraints for the **host** platform (`go/build`'s defaults for `GOOS`, `GOARCH` and cgo, with `GenerateConfig.BuildTags` layered on), so a constructor in a `service_darwin.go` is scanned on a mac and skipped on linux. Generate on the platform the binary targets, or keep constructors out of platform-suffixed files.
- A process service is one instance for every request (see [CONTAINER](CONTAINER.md), "Services are stateless by default"); the generator refuses the two shapes of request state it can read in a constructor's signature and its returned struct, and every other shape stays the author's to keep out.
- `Generate` called as a library with an empty `GenerateRequest.DeclaredParameters` cannot check the bind targets; it says so through `GenerateReport.BindTargetsUnchecked` instead of assuming every target exists. The command always hands over the running configuration.

## Userland API

### Constructors and helpers (`wiring`)

- [`NewBindSet() *BindSet`](../../wiring/bind_set.go)
- [`BindSet.Package(importPath, directory string) *PackageBinding`](../../wiring/bind_set.go)
- [`BindSet.Name(argumentName, parameterName string) *BindSet`](../../wiring/bind_set.go) — an argument name bound twice on the set is refused by panic naming both parameters, where the second replaced the first
- [`PackageBinding.Name(argumentName, parameterName string) *PackageBinding`](../../wiring/bind_set.go) — the same, per package
- [`NewGenerateCommand(bindSet *BindSet, config GenerateConfig) *GenerateCommand`](../../wiring/generate_command.go) — the target declared once in Go: [`GenerateConfig{PackageName, FunctionName, ScopedFunctionName, BuildTags}`](../../wiring/generator.go), the package `config` when it names none, defaulted and checked by `Generate`; the bootstrap program hands the same config to `GenerateRequest.Config`
- [`const GenerateCommandName`](../../wiring/generate_command.go) (`melody:wiring:generate`) — the name the generate command registers under
- [`Generate(request *GenerateRequest) (string, *GenerateReport, error)`](../../wiring/generator.go)
- [`Scan(request ScanRequest) (*ScanResult, error)`](../../wiring/scanner.go) — `ScanRequest` names `ProjectDirectory`, `PackageBinding` and `BuildTags`, mirroring `GenerateRequest`; the scan reads the files a build carrying the tags would compile, nil tags reading as none, and a nil binding is refused by name

### Directives

- `//melody:bind argumentName=parameter.name` — bind a scalar argument to a parameter, on the constructor.
- `//melody:service SomeExportedConstant` — also register the service under the exported name constant.
- `//melody:ignore` — skip the constructor.
- `//melody:scoped` — register the service for one scope rather than for the process, in the generated scoped function.
- `//melody:keeps-context` — the door of the kept-context refusal, for a process service that derives a context of its own from the resolution's at construction (a worker owning its cancel); refused on a scoped constructor and on one that keeps nothing, where it would admit nothing.
