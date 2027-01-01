# Validation bands

The local gate and the bands it runs. Every band is a script in this directory; `all.sh`, `changelog.sh`, `citation.sh`, `parity.sh` and `mod.sh` print their usage with `-h`, `vulnmodule.sh` with `--help`. The bands that read the tree alone run on the host in seconds; the ones that need the Go toolchain run in the development container (`./dc up:all` first).

## all.sh

The gate. `.dev/validate/all.sh [--all | --staged | --live | --e2e | --vulncheck | --compatibility | --apidiff | --defaults] [--skip-live] [--fresh]`.

- `--all` (the default) runs the build-tag matrix over every module, the race lane, the harness lane, the documentary bands, the published bands (vulncheck, vulnmodule, compatibility, apidiff, defaults), the live integration suites and the live e2e run. `--skip-live` leaves the live suites and the e2e run out; `--fresh` ignores the unit cache.
- The files a generator writes are not committed, and the v3 and v4 examples compile only with their generated wiring, so every run writes them again before its lanes, inside the service the lanes run in.
- The race lane runs the race detector over the packages that hold goroutines outliving a call (the lazy service memo, the signal and smtp watchers, the logger's writer, the message bus, the cron runner, validation and openapi memos, session, http, internal, exception, bunorm's manager registry, bag). Several of their tests assert nothing without the detector.
- The harness lane compiles the e2e harness modules (`.dev/e2e`, `.dev/e2e/v4lib`), which sit outside `go.work` and build `GOWORK=off`, runs their unit tests and vets the type checker module. Nothing else compiles them. It also runs the tests of the type checker module, where `.dev/validate/typecheck/bands` plants defects in one copy of the repository and holds each of the four documentary bands to name every one of them and to read no less than a floor of its corpus.
- The live lane discovers every integration module rather than listing it, so a module added later joins on its own; the suites are gated on their backend variables. The gate has every backend up, so a test that skips there is a test that did not run: `live-suite.sh` counts the skips of each module and fails on one that `live-skip.baseline` does not list, a test name and its reason on one line. The example tests it names run through `named-test.sh`, and `.github/workflows/ci.yml` must name the same tests in the same order (`.dev/e2e/ci_mirror_test.go` holds the two lists against each other).
- The e2e lane brings the stack up (mailpit, prometheus, the load balancer and the otel collector join the backends, since sections scrape or export to them) and runs `.dev/e2e/run.sh` and one `stack-v*.sh` per major, each its own cached unit with its own check count.
- `--staged`: the four documentary bands always run, because the drift they report is between a staged file and an unstaged one; vulncheck runs when a `go.mod` or `go.sum` is staged; compatibility and apidiff when a go source, `go.mod` or `go.sum` outside the example applications and the dev harness is staged, or their own scripts, baselines, `CONTRACT.md` or the type checker; defaults on a v4-line go source, its inventory, baseline, not-doors list, the band or the type checker.
- Unit cache: `--all` skips a unit (a module of a lane, or a whole lane) whose inputs are unchanged since it last ran green, under `.temp/validate-cache/`. The four published lanes are recorded per module, keyed on what the measurement reads and on the module's own baseline rows; vulncheck and vulnmodule keys also carry the UTC day. A baseline row naming no discovered module is in every key of its lane, so the lane runs and refuses it.
- Stamp: a full green `--all` writes the tree hash of the worktree it validated to `.temp/validate-stamp`. The hash is taken at the start and checked again at the end; a run whose worktree moved finishes green and stamps nothing. `--skip-live` and the partial modes never stamp.

## pre-push hook

`.dev/git-hooks/pre-push` does not run the gate: git already holds the connection to the remote, and a long hook makes the server time out. It compares the stamp with the tree of every commit being pushed and refuses a commit whose tree the gate did not validate. A pushed sha the remote already holds (reachable from a remote-tracking ref of that remote) needs no stamp; a deletion sends nothing. The stamp's age is not judged: identity of content is the guarantee.

## Baselines

Every band with a baseline treats it as a set of claims, not a filter:

- one line per fact, fields separated by ` ~ `, trimmed (columns may be aligned), a `~` inside a field refused;
- a finding with no line fails the band, and a line that no longer matches fails it just as loudly, so the file cannot rot into a suppression list;
- no wildcards, and a mandatory reason (apidiff's `unclassified` rows excepted);
- blank lines and lines opening with `#` are skipped.

| file                      | read by            | format                                                                                                                         |
|---------------------------|--------------------|--------------------------------------------------------------------------------------------------------------------------------|
| `apidiff.baseline`        | `apidiff.sh`       | `module ~ class ~ object ~ change ~ disposition ~ reason`                                                                      |
| `changelog.baseline`      | `changelog.sh`     | `scope ~ dimension ~ key ~ reason`                                                                                             |
| `citation.baseline`       | `citation.sh`      | `major ~ dimension ~ key ~ reason`; a symbol key is `<document>:<qualifier.symbol>`                                            |
| `comment.baseline`        | `documentation.sh` | `path ~ count`, history clauses a v3 file may carry                                                                            |
| `comment-frozen.baseline` | `documentation.sh` | `path ~ count`, the same for v1, v2, their integrations and examples                                                           |
| `compatibility.baseline`  | `compatibility.sh` | `module ~ class ~ symbols ~ reason`                                                                                            |
| `defaults.baseline`       | `defaults.sh`      | `kind ~ key ~ reason`                                                                                                          |
| `defaults.not-doors`      | `defaults.sh`      | `<package path>.<Type>.<Field> ~ reason` or `env:<KEY> ~ reason`                                                               |
| `defaults.wide-fields`    | `defaults.sh`      | `<package path>.<Type>.<Field> ~ reason`, a wide field that turns nothing off; a field also in `defaults.not-doors` is refused |
| `documentation.baseline`  | `documentation.sh` | `major ~ document ~ symbol ~ reason`                                                                                           |
| `parity.baseline`         | `parity.sh`        | `pair ~ dimension ~ module ~ key ~ reason`                                                                                     |
| `vulncheck.baseline`      | `vulncheck.sh`     | `module ~ advisory ~ reason`                                                                                                   |
| `vulnmodule.baseline`     | `vulnmodule.sh`    | `module ~ advisory ~ dependency@version ~ reason`                                                                              |

The two comment baselines are ratchets: a file above its count fails, a file below it fails until the line is lowered, and a line for a file that carries none fails until it is deleted. Both are empty.

## apidiff.sh

The exported surface of every published module against the surface of its last tag. `apidiff.sh [--report]`, `--module DIR ...`, `--list` (no container), `--compare OLD NEW [--interfaces FILE]`.

- The publisher's question, beside the consumer's that compatibility asks: what moved in the API since the tag (a signature, a removed symbol, a constant's value, a method added to an interface a third party implements) and what was added.
- The old side is the module at its last tag, fetched from the module proxy; the new side is the worktree, loaded in a workspace built for that one module and the closure of the melody modules it requires, because under the full workspace a nested module's packages land on the same relative names and replace the compared module's own. A stranger package that still reaches the report is an error.
- The class is read from the heading a row sits under (`Incompatible changes:` / `Compatible changes:`); an unrecognised line is an error of the run. apidiff keeps one message per object and overwrites the first (`messageset.go`), so its `! second, different message` note is parsed and both messages are joined onto the row.
- The latest tag is read from git at run time, never stored. `get_latest_tag` maps the pre-release `-` to `~` before `sort -V`, so `v4.0.0-rc.N` ranks before `v4.0.0`, as semver does.
- A row whose object is a method of an interface on a v4-line module is judged against `v4/.documentation/CONTRACT.md`: an `application` interface admits no `keep` on any method change; a `framework` interface admits `added` (printed as a contract grown, MINOR, marked `**Breaking**`) and refuses `removed` and `changed`. Every v4-line module's interfaces must each have exactly one row in the list, checked before the tags are read, through `.dev/validate/typecheck/interfaces`.
- A door whose first parameter is a seam token (a `Token` of an `internal/...seam` package) is left out of the measured surface on both sides.
- Retries a module whose run carries a `changed from T to T` under the object's own name (apidiff's map iteration picks a contested correspondence), up to forty runs.
- Baseline dispositions: `keep` (ships on this major, has to say why), `cut` (leaves before the next tag), `unclassified` (measured, undecided; counted in the green report). The v1 and v2 modules are frozen, so any row there is a finding about the freeze.
- `--compare` checks a copied major against the one it was copied from; the new module path is rewritten to the old one in the change text.
- Needs the container (apidiff is installed on first use at a pinned version) and the network on a cold module cache.

## changelog.sh

The shape of every changelog block. `changelog.sh [--report]`. Reads the tree only.

- Dimensions: `duplicate` (the same `### <section>` twice in one `## ` block), `vocabulary` (a section outside the list), `order` (sections out of the declared order), `cross-major` (an entry common to v1 and v2 word for word filed under different sections, paired within a family: root against root, an integration against the same integration), `orphan` (a section outside any block, or an entry under no section), `cut-marker` (a `C→v4` marker outside v3's `[Unreleased]`; the marked entries are counted on every run), `build-version` (the `buildVersion` of a module with `version/version.go` against the newest released block).
- Section order: Breaking Changes > Added > Changed > Deprecated > Removed > Fixed > Security > Documentation. The vocabulary is the release auditor's (precision-soft/git-audit `standardSections`) narrowed to the eight the tree writes; a section added to one belongs in the other.
- Gated scopes: v1, v2, v1+v2 and v3.
- Not checked: which section an entry belongs under; that needs the code behind it.
- `cross-major` and `build-version` findings are never excused by a baseline row.
- Division of labour with git-audit: that tool judges released blocks against their GitHub releases (network, tags); this band judges the internal shape of any block, `[Unreleased]` included.

## citation.sh

What the documents of a major cite against what that major declares. `citation.sh [--major v2] [--report] [--samples]`. Reads the tree only.

- Dimensions: `symbol` (a citation qualified by a package this major declares, such as `cache.Item`), `linked` (a citation linking to a `.go` file must be declared in that file, judged per link anchor), `link` (every relative link target of every document resolves on disk; the file index spans the whole tree).
- Reaches the per-integration README and CHANGELOG files, which the documentation and parity bands never read. An upgrade guide and a changelog are also read against the previous major's tree.
- Not checked: a bare backticked token with no qualifier or link (it cannot be told from a header, an env key or a placeholder).
- `--samples` type-checks the fenced go blocks that are whole programs (a package clause and imports) and needs Go, so it is not in the gate: `./dc exec -T dev bash -lc '.dev/validate/citation.sh --samples'`.

## compatibility.sh

Every integration module built against the framework version its own `go.mod` pins, with the workspace off. `compatibility.sh [--report]`, `--module DIR ...`, `--list` (no container).

- The publishing check: every other Go lane builds under `go.work`, which substitutes the local modules, so none compiles an integration against the version a consumer's `go get` resolves.
- Classes: `ahead` (every diagnostic is an absence, `undefined: pkg.Name` or `x.Sel undefined`; the normal state of an unreleased branch, answered by raising the pin) and `contract` (a name that exists at the pin changed shape; a backwards-incompatible change). An unrecognised diagnostic is `contract`.
- `go build -gcflags=all=-e`, so no diagnostic hides behind the ten-error limit; `go build`, not vet or test, because a consumer compiles no test file. A failed module is type-checked again whole through `.dev/validate/typecheck`, since go build checks no importer of a failing package.
- Skipped, printed and counted: a module with a `replace` for a melody module, and a module pinning a major no tag has released yet.
- The baseline's symbols are the exact measured set; the pin is not a field.
- Needs the container and the network on a cold module cache.

## defaults.sh

`v4/.documentation/DEFAULTS.md` against the code. `defaults.sh [--draft]`.

- `.dev/validate/typecheck/guide` builds the application of every guide in `v4/.documentation/guide/` from its fenced blocks, each named by the line before it, over the application of `INSTALLATION.md`, in a temporary workspace over the repository's modules, and runs `go vet` and the guide's own tests. A `go` block that names no file and a guide `README.md` does not list are refused. A `diff` block is not compiled.
- `.dev/validate/typecheck/defaults` reads every v4-line module through go/types and enumerates every `bound.Rule` and `bound.BackoffRule` literal, boot-warning code, file mode, env key, and door candidate of a configuration struct (bools, own enumerations, `*Disabled` fields, bound limits, and the wide fields: functions, strings, string lists, `*tls.Config`, interfaces, written off in `defaults.wide-fields`).
- Refuses an enumerated default with no row and a row naming nothing; a row without its door, a `none` door without a reason; an `env:` door on a protection row whose reason does not say the key hardens it; a door candidate no row names and no `defaults.not-doors` line writes off; a limit whose default cell does not hold its rule's constant default; a repeated key and a malformed row.
- Not checked: slices, maps and other pointers as door candidates, the wide-fields reasons, a non-constant default, a backoff curve, a cell's prose past its figure.
- Failures print `kind ~ key ~ message`; a `defaults.baseline` line with the same kind and key holds one. `--draft` prints the unnamed items with a suggested door.
- Needs the container.

## documentation.sh

The per-major package documents against the code of every major. `documentation.sh`, `documentation.sh --undocumented [<filter>]`. Reads the tree only.

- For every exported symbol any major's document lists, every other major whose code declares it must document it too. v4 is checked against the documents of v1 to v3; its own documents demand nothing of them. A symbol one major alone implements is never reported, nor is a difference in prose.
- Reads `-` and `*` bullets, linked symbols wherever they stand in an integration readme, and every symbol inside a link text. The declaration index is built per major in one pass (functions, types, grouped consts and vars, methods), and a linked entry is looked up only in the package its file lives in.
- `--undocumented` reports, never gates, the exported symbols no document enrols, grouped under the covering document and flagged `mentioned` or `absent`.
- Also gates history clauses in comments through `comment.baseline` (v3) and `comment-frozen.baseline` (v1, v2).

## parity.sh

One major against another after the import path is rewritten. `parity.sh [--pair v1:v2] [--module integrations/cron] [--report]`. Reads the tree only.

- Dimensions: `file` (present on one side only), `text` (a change inside a file whose API did not move), `symbol` (the exported production surface), `test` (every test name and its file), `document` (the section titles of the per-major documents), `dependency` (the set of modules a `go.mod` requires, without versions).
- The rewrite runs forward, from the older major into the newer one's namespace, matching the longest declared module path one segment at a time; canonicalizing both sides would hide a wrong path.
- A positive control (nine rewrites with expected output; a pair with files and zero rewrites is refused) and a negative control (a planted unrewritten file that must be detected) run before any pair; a failed control gives no verdict.
- Only `v1:v2` is gated; a pair with no baseline is refused, and `--report` prints its findings without a verdict.

## vulncheck.sh

govulncheck over every Go module, gated on the reachable findings. `vulncheck.sh [--report]`, `--module DIR ...`, `--list` (no container).

- An advisory on a required module that no call path reaches is informational and not gated: integrations pin the oldest version that compiles.
- A module scans with the workspace off, against its own pins; a module the compatibility baseline lists scans through the workspace and says so.
- A standard-library row lives until the dev image moves, since the scan runs against the toolchain that builds.
- Needs the container (govulncheck installed on first use at a pinned version) and the network.

## vulnmodule.sh

The version of every module a Go module is built from, tests included, against the affected ranges of vuln.go.dev. `vulnmodule.sh [--report]`, `--module DIR ...`, `--list`, `--self-test`, `--help`.

- Covers the two blind spots of vulncheck: `go.work` lifts a version a module pins for its consumers, and govulncheck does not follow a symbol reached only from tests.
- For every module, workspace off, local modules no tag releases replaced through an alternate `go.mod` under `.temp/vulnmodule/` (the tree is never written), `go list -deps -test` for linux/amd64, darwin/arm64 and windows/amd64 with cgo on; hits are judged on the union, and a hit only some platforms build names them.
- Not compared: the main module, a module a local directory replaces, and the standard library (vulncheck's).
- Each database read is retried once, then the band fails closed.
- The modules are vulncheck's set plus `.dev/validate/typecheck`.
- `--self-test` runs the comparison over fixtures under `.temp/vulnmodule-self-test/`, with neither container nor network.
- Needs the container and the network.

## named-test.sh and mod.sh

- `named-test.sh <package> <test name> ...` runs the named tests of one package and fails unless each shows its own `--- PASS:` line: `go test -run` answers ok when the pattern matches nothing or the test skips. Run from the module root; the live lane and the ci live job call it.
- `mod.sh [--tidy | --download | --download-and-tidy]` runs `go mod` over every module.
