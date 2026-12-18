# E2E harness

The live end-to-end checks: the Go harness in this directory (and the fourth major's library sections in `v4lib`) and one shell script of stack checks per major. Everything runs inside the dev container against the compose stack; bring the backends up first with `./dc up:all`. The gate runs them under `.dev/validate/all.sh --e2e`.

## run.sh

Runs the Go harness, then `v4lib`, over the same backends.

- Each section is gated on its backend variable; `common.sh` sets every default, so the default run exercises everything. Clear a variable to skip what it gates: `REDIS_ADDRESS=` (the redis-backed sections, EXAMPLE OVER HTTP and SERVER-SENT EVENTS among them), `MINIO_ENDPOINT=` (object storage), `EXAMPLE_BASE_URL=` (every section driving the supervised example), `MYSQL_DSN=` (the out-of-band re-read of the ciphertext; the enrollment row is then left behind, announced), `PROMETHEUS_URL=` (the scrape half of the metric deltas). `EXAMPLE_V4_BASE_URL=` fails the v4 checks naming the key.
- `MELODY_E2E_MAJORS` picks the majors whose example application sections run (all four by default, `'1 3'` narrows, empty opts out); `E2E_SLOW=1` adds the probes that hold a connection past a server timeout.
- The example http sections drive the `.example` application the dev container serves on `:8080`, over the loopback on purpose: `127.0.0.1` is outside the example's trusted proxy list, which proves a spoofed `X-Forwarded-For` cannot mint a fresh rate limit budget.
- The sections sharing that application follow three rules: no section writes to the nomenclature before EXAMPLE OVER HTTP (it asserts the exact call at which the budget runs out), and a section after it that writes resets the budget first; a section on the shared `liveExampleClient` neither logs in nor carries a cookie jar (one that must authenticate opens its own client); none touches `/outbox/*`, whose sent-count delta a stack check asserts. METRICS runs last, since it asserts exact request-count deltas. The rules are repeated in `examplehttp.go`.
- The per-major EXAMPLE APPLICATION sections build each listed major's `.example` into its own workspace under `/tmp`, boot it on its own port (18081, 18082, 18083, 18094) and assert the surface all majors share: a public route, a login flow through a cookie jar, the protected route before and after login, logout, encoded path-traversal containment, a 404, three command-line invocations and a single-SIGINT shutdown.

## stack-v1.sh to stack-v4.sh

The stack checks of one major each, its own cached unit in `all.sh`: what only shows when the example application runs as separate processes against the same backends, which the in-process harness cannot reach. Each script prints the major it drives in its opening banner.

- v1 and v2: the cron runner, the bunorm/migrate family over the example's own migration set, `example:db:reset`, the debug commands and the cli/output envelope.
- v3: the exclusive command across two instances, the process role, cron templates and runner, lazy resolution, the outbox relay, the async message bus, bulk encryption, signal shutdown, wiring and openapi generation, parameter secrets, the optional env key, boot configuration, the login failure line, the db family, schema drift, cache clear, exchange rates and the postgres reading archive. Most reach a module or a command only the v3 example declares, so the script stays pinned to v3.
- v4: the same families on the supervised v4 example (`dev-v4`) and its command binary, plus the static range server, the boot refusals of committed secrets, the shutdown budget, the trace flushed on teardown, and the read of a session file the v3 `FileStorage` wrote.

Every script declares the number of checks a complete run executes, and `finish_checks` compares it with the number that ran, so a deleted or added check block fails the run until the count moves in the same change.

## Adding a check

Source `common.sh` (never execute it) and:

1. `check_section_start "MY CHECK" "${TAG_VALIDATE}" "e2e"`;
2. `run_in_dev_capture "$(e2e_example_directory 3)" "go run . my:command"`, naming the major the check drives, then read `RUN_IN_DEV_OUTPUT_STRING` and `RUN_IN_DEV_STATUS_INTEGER` (never call it inside `$(...)`, the subshell drops both);
3. assert with `check_pass` / `check_fail`; every check needs a reachable fail branch;
4. `check_section_end "MY CHECK" "${TAG_VALIDATE}" "e2e"`, which reports the status the section's own checks earned (never a hardcoded `success`);
5. keep `finish_checks` last and raise the expected count.

## The example's .env.local

The v3 process-role check (`stack-v3.sh`) and the fourth major's stack band (`stack-v4.sh`, many times per run: the process-role, optional env key and exchange rates sections) write the example's `.env.local`, which belongs to the developer:

- it first settles what a killed run left, then moves the developer's file aside as `.env.local.e2e-backup`, and refuses to run when a backup already sits beside a `.env.local` (keep the one you want, remove the other);
- the file it writes opens with the marker line `# written by the e2e process-role check`, and the restore, on the EXIT trap and before each rewrite, removes only a file whose first line is that marker, then moves the backup back;
- `stack-v4.sh` waits, after every write and every restore, for the supervised example's rebuild and its `/health`, bounded.

## common.sh

- The backend defaults are the single source for every script, addressing the compose services by name from inside the dev container (prometheus on the in-network 9090, not the host's 9091). The clear-to-skip contract applies to `run.sh`; the stack scripts require every backend.
- Every major's mysql database, and the postgres ones of v1, v3 and v4, are created idempotently on each run, because `.dev/docker/mysql/init.sql` creates them only on a fresh volume. Each example keeps its schema in a database of its own, since bun matches an applied migration by name. Clearing `MYSQL_DSN` or `POSTGRES_DSN` opts out.
- `MYSQL_DSN` names v3's database; the Go harness swaps the database for the major it drives (`exampleMysqlDsn` in `example.go`).
- `e2e_mysql_scalar` and `e2e_pgsql_scalar` read one value straight from the database rather than through the application; an unreachable server prints nothing, which callers read as a mismatch.
- A run refreshes the hold file that pauses the v3 journal rotation, and holds the v4 journal's rotation lock from start to end (one holder process in the dev service, released by the EXIT trap), so no rotation moves the lines a section counts.
