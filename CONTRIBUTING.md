# CONTRIBUTING

This document describes local development, testing, and contribution rules for Melody.

## Versioning and where to make changes

Melody ships as three parallel Go module lines, with a fourth as a release candidate (see the [`README.md`](./README.md#versions--project-status)):

- **v4** (`./v4/`) — release candidate `v4.0.0-rc.2`, its API frozen since 2026-12-15. Its breaking changes are recorded in [`v4/.documentation/UPGRADE.md`](./v4/.documentation/UPGRADE.md) and its `CHANGELOG.md` under `[v4.0.0-rc.1]`; until `v4.0.0`, planned for the end of January 2027, only defect repairs land, with the few additions the changelog marks as freeze exceptions.
- **v3** (`./v3/`) — stable, actively maintained. **New features go here up to v3.14.0, its last feature release;** after it v3 receives security fixes and patch-level defect fixes, and new features target v4 (planned for the end of January 2027).
- **v2** (`./v2/`) and **v1** (repository root) — maintenance mode.

Rules for contributions:

- **New features:** v3 only, up to v3.14.0; a feature proposed after it targets v4. Do not add features to v1 or v2.
- **Bug fixes:** apply to v3. **Back-port to v1 and v2 whenever the defect is observable there and the fix fits a patch release** — no new public symbols, no signature changes, nothing breaking (a `**Behavioural change**` that closes a defect is admitted at patch level; a `**Breaking**` one is not). A fix that needs new API surface stays on v3, and a capability gap is not a defect: behavior that is merely poorer on a frozen line does not qualify. v1 and v2 receive such patch-level fixes through the support dates in [`README.md`](./README.md#versions--project-status) — 2027-08-17 for v1, 2027-09-08 for v2.
- **Breaking changes:** instead of changing a v3 API in place, mark the old form with a `/* Deprecated: ... */` doc comment and keep it working; breaking changes accumulate toward v4 (planned for the end of January 2027).
- The versions are **intentionally duplicated** so each binds to one framework version. Do not try to consolidate or de-duplicate them — such pull requests will not be accepted.

When a change touches multiple version lines, keep each line's edit self-contained and update each line's `CHANGELOG.md`.

A change to a line's **example application** is filed nowhere. The examples keep no changelog: an example is not a project with a past, it has one state — the present one — so what describes it is its `README.md`, which is brought to the truth by the same change. What the framework's `CHANGELOG.md` records about a change to an example is only the part a consumer of the framework can see, which is usually nothing.

## Development setup

Prerequisites:

- Go 1.26 or later (this repository is a Go workspace of several modules; see [`go.work`](./go.work), which declares `go 1.26.0` — the root [`go.mod`](./go.mod) is the v1 framework module). Each line keeps its own `go` line: the v1 and v2 core modules declare `go 1.22` and the v3 core module `go 1.25.0`, their examples and integrations each keeping their own (`v3/.example` declares `go 1.26.0`), and every module of the fourth major — [`v4/`](./v4/), `v4/.example`, every `integrations/**/v4` module (`aws/s3/v4` and `bunorm/{migrate,mysql,pgsql}/v4` included), `integrations/cron/v4/.example` and the e2e harness's `.dev/e2e/v4lib` — `go 1.26.0`
- Docker (required for the verification gate: [`.dev/validate/all.sh`](./.dev/validate/all.sh) runs every check inside the development container, and the git hooks `./dc` installs invoke the staged checks on commit; on push the hook verifies that a green full run has stamped the exact worktree content being pushed — the gate cannot run inside the push window without the server timing the connection out, so a push without that proof is refused and the hook starts `.dev/validate/all.sh --all` in the background instead: push again when it reports green, run the gate yourself before pushing, or use `./dc push` — the one-gesture form that runs the gate in the foreground when the proof is missing and pushes automatically on green; a push made only of commits the remote already holds — a new branch name on a pushed commit — passes without the proof, since nothing the gate has not certified leaves the machine)

The quickest way into the development shell is the [`./dc`](./dc) wrapper, which also installs the repository git hooks by pointing `.git/hooks` at `.dev/git-hooks`; hooks of your own found in `.git/hooks` are moved to `.git/hooks.backup.<time>` and named in a warning, never deleted, and a `.git/hooks` link pointing elsewhere is replaced, its target left as it is:

```bash
./dc up:minimal   # core development shell
./dc up:all       # plus integration services (RabbitMQ, Redis, MySQL, LocalStack, PostgreSQL, Mailpit, Prometheus, the OTLP collector)
```

Inside the shell, the convenience functions described under [Development shell aliases](#development-shell-aliases) run the verification matrix for the module you are in. The whole-repository gate, [`.dev/validate/all.sh --all`](./.dev/validate/all.sh) (`--staged` for the staged files), runs on the host: it drives the containers itself through docker, which the development image does not carry.

### Overriding host ports

The committed [`.dev/docker/.env`](./.dev/docker/.env) carries the default host ports the compose file reads (the HTTP load balancer on `80`, the example app on `8180`, and the `up:all` services on `5673`/`15673` (RabbitMQ), `6380` (Redis), `3307` (MySQL), `4566` (LocalStack)); the compose file supplies its own defaults for the rest — `5433` (PostgreSQL), `1026`/`8026` (Mailpit), `9091` (Prometheus), `4317`/`4318` (the OTLP collector) — and the per-major `dev-v1`/`dev-v2`/`dev-v4` shells publish no host port, `dev-v4` serving through the load balancer. Each port is read in [`docker-compose.yml`](./.dev/docker/docker-compose.yml) as a `${VAR:-default}` lookup, so you can move any of them without editing the committed file: create an uncommitted `.dev/docker/.env.local` (gitignored, loaded after `.env` so it wins) and set only the ports you need to change. This is the supported way to run the melody dev stack alongside other local stacks that already use those ports.

```bash
# .dev/docker/.env.local  (gitignored, per-developer)
LOAD_BALANCER_HTTP_HOST_PORT=8095
DEV_HTTP_HOST_PORT=8185
RABBITMQ_HOST_PORT=5674
RABBITMQ_MANAGEMENT_HOST_PORT=15674
REDIS_HOST_PORT=6381
MYSQL_HOST_PORT=3308
LOCALSTACK_HOST_PORT=4567
```

## Build tags and verification matrix

Melody supports two independent embedding modes controlled by build tags:

- Environment embedding: `melody_env_embedded` (see [`./application/environment_embedded.go`](./application/environment_embedded.go))
- Static embedding: `melody_static_embedded` (see [`./application/static_embedded.go`](./application/static_embedded.go))

All changes must be tested and vetted under **all supported build-tag combinations**, for every workspace module the change touches — the enforced gate, [`.dev/validate/all.sh`](./.dev/validate/all.sh), runs the matrix for the framework majors (repository root, [`v2/`](./v2/), [`v3/`](./v3/), [`v4/`](./v4/)), their example applications, and every integration module; its `defaults` lane checks every default of the fourth major against [`v4/.documentation/DEFAULTS.md`](./v4/.documentation/DEFAULTS.md); its `vulncheck` lane runs govulncheck over every module and fails on a reachable advisory not filed with a reason in [`.dev/validate/vulncheck.baseline`](./.dev/validate/vulncheck.baseline); its `vulnmodule` lane, [`.dev/validate/vulnmodule.sh`](./.dev/validate/vulnmodule.sh), reads every module's build list, its tests included, with the workspace off and the unreleased local modules replaced by their directories, and fails on a built version inside an advisory's range not filed with a
reason in [`.dev/validate/vulnmodule.baseline`](./.dev/validate/vulnmodule.baseline) — the version a module pins for its consumers, which `go.work` lifts, and a symbol reached only from a test file, both of which govulncheck misses. It compares every `go.mod` of the tree, the type checker's own `.dev/validate/typecheck` included, reads a replace naming another module version under the replacement, and lists the build for linux/amd64, darwin/arm64 and windows/amd64, a hit only some of them build naming them. It fails closed: every read of `vuln.go.dev` is retried once, and with no network or the database down the lane fails rather than pass. A standard library symbol reached only from a test file is seen by neither lane, since the standard library is vulncheck's and govulncheck does not follow test files. `vulnmodule.sh --self-test` pins the lane's comparison of hits and baseline rows without a container. These two are the lanes that read a security advisory. The commands below show the
matrix for the v1 pair:

- the framework (repository root)
- the example application ([`.example/`](./.example/))

That matrix builds with the workspace active, which is a development answer rather than a publishing one: [`go.work`](./go.work) substitutes the local module for the dependency each integration's `go.mod` declares, so a green matrix says nothing about what `go get` resolves for a consumer. [`.dev/validate/compatibility.sh`](./.dev/validate/compatibility.sh) asks the other question — it builds every integration against the version it actually pins, with the workspace off — and it separates a module that merely names something a newer framework added, which the next release resolves by raising the pin, from one whose type no longer satisfies a contract that already existed, which is a breaking change no pin bump answers. [`.dev/validate/apidiff.sh`](./.dev/validate/apidiff.sh) asks the publisher's question next to it — what moved in the exported surface of each published module since its last tag, and what was added — and gates every difference on [
`.dev/validate/apidiff.baseline`](./.dev/validate/apidiff.baseline), where each row carries the decision a release has to make about it.

### Required commands

Default (no build tags):

```bash
go test ./...
go vet ./...

(
  cd .example
  go test ./...
  go vet ./...
)
```

`melody_env_embedded`:

```bash
go test -tags melody_env_embedded ./...
go vet -tags melody_env_embedded ./...

(
  cd .example
  go test -tags melody_env_embedded ./...
  go vet -tags melody_env_embedded ./...
)
```

`melody_static_embedded`:

```bash
go test -tags melody_static_embedded ./...
go vet -tags melody_static_embedded ./...

(
  cd .example
  go test -tags melody_static_embedded ./...
  go vet -tags melody_static_embedded ./...
)
```

`melody_env_embedded` + `melody_static_embedded`:

```bash
go test -tags "melody_env_embedded melody_static_embedded" ./...
go vet -tags "melody_env_embedded melody_static_embedded" ./...

(
  cd .example
  go test -tags "melody_env_embedded melody_static_embedded" ./...
  go vet -tags "melody_env_embedded melody_static_embedded" ./...
)
```

### Memory limits

Go has no hard per-process memory limit (`GOMEMLIMIT` only steers the garbage collector), so the dev stack sets limits of its own, each overridable in `.dev/docker/.env.local`:

- every `go test` binary in a `dev*` container runs under [`.dev/test-exec.sh`](./.dev/test-exec.sh), set through `GOFLAGS=-exec=…`, and is killed with `memory limit exceeded: <package>` above `MELODY_TEST_MEMORY_LIMIT` resident (default `6G`, `0` turns the watch off; a number without a `K`, `M`, `G` or `T` suffix is in bytes, and one between 1 and 1023 is refused, since it would read as no limit). This is the equivalent of PHP's `memory_limit`;
- each `dev*` container is capped at `DEV_MEMORY_LIMIT` (default `40g`), so a whole run that grows past it is killed inside the container before the host's desktop session;
- the `localstack` container is capped at `LOCALSTACK_MEMORY_LIMIT` (default `4g`, swap included), since its resident memory grows with the objects the live S3 tests leave behind.

A test that hits the limit is a defect, typically an unbounded recursion or an unmarked visited set. Raising the limit does not fix it.

## Development shell aliases

The repository includes a Docker-focused development shell profile at [`./.dev/docker/.profile`](./.dev/docker/.profile).

It defines convenience functions for the verification matrix:

- `gv` / `gt`: run `go vet` / `go test`
- `goa`: run `gv` then `gt`
- `gaee`, `gase`, `gaes`: run `goa` with `melody_env_embedded`, `melody_static_embedded`, or both
- `gall`: run the three embedded modes (env, static, both) — the default no-tag combination is `goa`, run separately

It also defines build helpers that produce executable binaries:

- `gbam`: build default + all embedded modes (see `go_build_all_embedded_modes()` in the same file)

## Development workflow

Before opening a pull request:

1. Run the full verification matrix (see [Build tags and verification matrix](#build-tags-and-verification-matrix)).
2. Keep changes scoped. Avoid drive-by refactors unless they are required for the change.
3. Update documentation when behavior, invariants, or public APIs change.
    - Package documentation lives under [`./.documentation/package/`](./.documentation/package/).
    - General documentation rules live in [`./.documentation/DOCUMENTATION.md`](./.documentation/DOCUMENTATION.md).

## Code style

### Melody code style (normative)

The repository enforces a strict, opinionated style. Contributions are expected to follow these rules.

#### Go style and structure

- Package/file/type names use **singular** form (no plural directories/types).
- Prefer **one major type per file**; avoid “god files”. If multiple types must coexist, group them by responsibility.
- In struct-heavy files, ordering must be **exported → unexported**, consistently.
- In Go methods with pointer receivers, the receiver variable name must be `instance`.
- Avoid defensive nil checks and implicit instantiations in framework-owned codepaths where a failure would indicate incorrect API usage.

#### Naming conventions

- Use **camelCase** consistently for identifiers.
- Avoid abbreviations (prefer descriptive names). The exception is the well-known Go convention `err` where it is the single obvious error in scope.
- Acronyms must follow camelCase rules (for example: `urlString`, `httpClient`, `jsonDecoder`, `userId`).
- For error variables: prefer meaningful names (for example: `dispatchErr`, `validationErr`) when multiple errors are in scope; use `err` only when it is the single obvious error.

#### Comparisons and boolean logic

- Apply **Yoda style** universally for comparisons (constant on the left side).
- Do not use the `!` negation operator in logic; express conditions explicitly instead.

#### Errors and messages

- Error messages must be **lowercase-only**.
- When fail-fast behavior is required, do not use raw `panic` directly; use the framework’s exception mechanism (see [`./exception/`](./exception/) and [`.documentation/package/EXCEPTION.md`](./.documentation/package/EXCEPTION.md); for example `exception.NewError` + `exception.Panic`).

#### Comments

- All comments must be in **English**.
- Use `/* ... */` for comments; do not use `//` (except for Go build/tool directives such as `//go:build` and `//go:embed`, the wiring markers `//melody:service`/`//melody:scoped`/`//melody:bind` of v3 and v4 — which the wiring scanner reads from line comments only — and a linter directive such as `//nolint`).
- A comment is the exception, not the norm. Where the code is clear, write none; where a comment stays, it states the constraint the code *currently* carries and cannot show for itself — not the history of a repair, and not what the code used to do. The long "why" belongs in `CHANGELOG.md` and in `.documentation/`.
- In a test, the test name is the explanation. A comment there earns its place only by saying something about the *test* that the test cannot show: that the guard it drives is shadowed by a sibling, that the branch is unreachable through the public API, that a probe is shaped a particular way on purpose, or an external fact the code is aligned to.
- Annotation markers (`@info`, `@important`, `@todo`) are not used.
- Deprecations use the Go-standard marker as a `/* ... */` block — a doc comment whose first paragraph begins with `Deprecated:` (for example `/* Deprecated: use NewThing instead. */`). This is machine-recognized by `go doc`, `gopls`, and `staticcheck`, and renders correctly on `pkg.go.dev`.

#### Function/method formatting

- If a function/method call is split across multiple lines, **each parameter must be on its own line**, and the closing parenthesis must be on a separate line.

## Reporting bugs

When submitting a bug report, include:

- The exact Melody version (tag/commit)
- Go version and OS
- Clear reproduction steps (minimal example if possible)
- The observed behavior and the expected behavior
- Relevant logs and stack traces (redact secrets)

If the issue is security-sensitive, do not file it publicly; follow [`SECURITY.md`](./SECURITY.md).

## Submitting pull requests

- Use a topic branch based on `main`.
- Keep the PR focused: one logical change-set per PR.
- Add or update tests for behavioural changes.
- If the change affects userland behavior, update the relevant documentation under [`./.documentation/`](./.documentation/) and, when applicable, the example app docs under [`./.example/`](./.example/).

## Security and support

- For security issues, follow [`SECURITY.md`](./SECURITY.md): report privately through GitHub's private vulnerability reporting with a minimal reproduction and impact assessment. Do not open a public issue.
- For non-security questions, use the standard issue tracker and include context (version, steps, logs).
