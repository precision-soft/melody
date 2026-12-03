#!/usr/bin/env bash

# Stack-level e2e checks of the first major: the wiring its example application carries over its own migration
# set, driven through the dev container against the compose stack. Each major has its own script
# (stack-v1.sh … stack-v4.sh), its own cached unit in all.sh and its own declared check count.
#
#   ./dc up:all            # bring the backends up first
#   .dev/e2e/stack-v1.sh   # every check
#
# Checks:
#   - V1 CRON RUNNER     the v1 example registers the cron module: melody:cron:run boots from the shared
#                        Configuration, reports its user-carrying entries and answers the json envelope
#   - V1 MIGRATIONS      the bunorm/migrate command family runs the same migration set the v1 providers
#                        apply at first resolution: init, status, a rollback/migrate round trip over the
#                        live tables, and the resolutions that reseed what the round trip emptied
#   - V1 DATABASE RESET  example:db:reset over both of this example's databases, the journal half asserted
#                        through db:journal:status because the harness has no postgres reader
#   - V1 DEBUG           the dev-registered debug commands answer from the v1 example, debug:parameters
#                        redacting the marked APP_API_TOKEN
#   - V1 ENVELOPE        the v1 example commands render through the cli/output envelope: one json document
#                        naming the command, the standard --limit, and the framework table
#
# The cron module registration and the cli/output rendering of the example's own commands are wiring this major
# carries over its own migration set, and each major's set is its own — the tables, the identifiers and the count
# differ, so one script per major is what states them. The coverage that generalizes across the majors lives in
# the run.sh harness.

set -euo pipefail
IFS=$'\n\t'

SCRIPT_DIRECTORY_STRING="$(cd -P "$(dirname "${BASH_SOURCE[0]}")" && pwd)"

. "${SCRIPT_DIRECTORY_STRING}/common.sh"

acquire_validation_lock

e2e_require_dev_service

# the number of checks a COMPLETE run executes, asserted by finish_checks at the end. No assertion can notice its
# own absence, so deleting or commenting out a check block would otherwise still end in a passing banner, with the
# run simply doing less. Adding or removing a check means changing this number in the same edit — the mismatch
# message prints both numbers, so the count to move to is in the failure itself. A run that took one of the
# degraded early-exit branches legitimately executes fewer checks; it is already red from the check_fail that
# branch raised
EXPECTED_CHECK_COUNT_INTEGER=31
readonly EXPECTED_CHECK_COUNT_INTEGER

info "stack checks drive the v1 example application: $(e2e_example_directory 1) (cron module, bunorm/migrate family, cli/output envelope, dev debug commands)"

# ---------------------------------------------------------------------------------------------------
# The V1 sections: the wiring only the v1 example carries today. They address the v1 example explicitly
# instead of reassigning EXAMPLE_DIRECTORY_STRING, so every invocation states which major it drives.
# ---------------------------------------------------------------------------------------------------

V1_EXAMPLE_DIRECTORY_STRING="$(e2e_example_directory 1)"

# ---------------------------------------------------------------------------------------------------
# V1 CRON IN-PROCESS RUNNER — the module-registered runner boots from the shared Configuration
# ---------------------------------------------------------------------------------------------------

check_section_start "V1 CRON IN-PROCESS RUNNER" "${TAG_VALIDATE}" "e2e"

# the same proof shape as the v3 section above: a clean exit alone would also pass with a runner that
# never parsed the Configuration, and the v1 schedule carries a user on two of its three entries, which
# the runner reports with a warning at every Run (written to var/log/dev.log). Whether an entry fires
# depends on the wall minute, so firing itself is not asserted here
run_in_dev_capture "${V1_EXAMPLE_DIRECTORY_STRING}" "BEFORE_COUNT=\$(grep -c 'cron runner ignores EntryConfig.User' var/log/dev.log 2>/dev/null || true); go run . melody:cron:run --once >/dev/null 2>&1; echo status=\$?; AFTER_COUNT=\$(grep -c 'cron runner ignores EntryConfig.User' var/log/dev.log 2>/dev/null || true); echo \"user_warning_before=\${BEFORE_COUNT:-0}\"; echo \"user_warning_after=\${AFTER_COUNT:-0}\""
V1_RUNNER_ONCE_STRING="${RUN_IN_DEV_OUTPUT_STRING}"

if grep -q 'status=0' <<<"${V1_RUNNER_ONCE_STRING}"; then
    check_pass "v1 melody:cron:run --once evaluated the schedule in-process and exited cleanly"
else
    check_fail "v1 melody:cron:run --once did not exit cleanly (${V1_RUNNER_ONCE_STRING:-<empty>})"
fi

V1_RUNNER_WARNING_BEFORE_INTEGER="$(printf '%s' "${V1_RUNNER_ONCE_STRING}" | grep -o 'user_warning_before=[0-9]*' | head -1 | cut -d= -f2 || true)"
V1_RUNNER_WARNING_AFTER_INTEGER="$(printf '%s' "${V1_RUNNER_ONCE_STRING}" | grep -o 'user_warning_after=[0-9]*' | head -1 | cut -d= -f2 || true)"

if [[ "${V1_RUNNER_WARNING_AFTER_INTEGER:-0}" -gt "${V1_RUNNER_WARNING_BEFORE_INTEGER:-0}" ]]; then
    check_pass "the v1 runner resolved the shared Configuration (it reported the user-carrying entries, ${V1_RUNNER_WARNING_BEFORE_INTEGER:-0} -> ${V1_RUNNER_WARNING_AFTER_INTEGER:-0})"
else
    check_fail "the v1 runner did not report a user-carrying entry (${V1_RUNNER_WARNING_BEFORE_INTEGER:-0} -> ${V1_RUNNER_WARNING_AFTER_INTEGER:-0}), so nothing proves it parsed the Configuration"
fi

# the entry count in the envelope is deterministic whatever the wall minute: configured counts entries,
# not dispatches, and the v1 example schedules exactly three commands
run_in_dev_capture "${V1_EXAMPLE_DIRECTORY_STRING}" "go run . melody:cron:run --once --format=json 2>/dev/null"
V1_RUNNER_JSON_STRING="$(printf '%s' "${RUN_IN_DEV_OUTPUT_STRING}" | tr -d ' \n\t')"

if grep -q '"configured":3' <<<"${V1_RUNNER_JSON_STRING}"; then
    check_pass "the v1 runner's json envelope counts the three configured entries"
else
    check_fail "the v1 runner's json envelope does not count the three configured entries: ${V1_RUNNER_JSON_STRING:-<empty>}"
fi

check_section_end "V1 CRON IN-PROCESS RUNNER" "${TAG_VALIDATE}" "e2e"

# ---------------------------------------------------------------------------------------------------
# V1 DATABASE MIGRATIONS — the db:* family runs the same set the providers apply at first resolution
# ---------------------------------------------------------------------------------------------------

check_section_start "V1 DATABASE MIGRATIONS" "${TAG_VALIDATE}" "e2e"

# THIS SECTION EMPTIES LIVE TABLES MID-FLIGHT: the rollback drops the five v1 catalog tables of the v1
# example's own melody_example_v1 database — the journal lives in its own postgres database and has a section
# of its own below. Every later step exists to put the state back — the second migrate restores the schema,
# and the two resolutions after it reseed the catalogue and the user directory — so the section must run to
# its end whatever the intermediate verdicts, which check_fail already guarantees. The dev-supervised v1
# application keeps working through it: its resolved repositories hold only the *bun.DB handle
run_in_dev_capture "${V1_EXAMPLE_DIRECTORY_STRING}" "go run . db:init >/dev/null 2>&1; echo status=\$?"
if grep -q 'status=0' <<<"${RUN_IN_DEV_OUTPUT_STRING}"; then
    check_pass "v1 db:init is idempotent over the existing bookkeeping tables"
else
    check_fail "v1 db:init failed (${RUN_IN_DEV_OUTPUT_STRING:-<empty>})"
fi

run_in_dev_capture "${V1_EXAMPLE_DIRECTORY_STRING}" "go run . db:migrate >/dev/null 2>&1; echo status=\$?"
if grep -q 'status=0' <<<"${RUN_IN_DEV_OUTPUT_STRING}"; then
    check_pass "v1 db:migrate answers success over the set the providers already applied"
else
    check_fail "v1 db:migrate failed (${RUN_IN_DEV_OUTPUT_STRING:-<empty>})"
fi

run_in_dev_capture "${V1_EXAMPLE_DIRECTORY_STRING}" "go run . db:status 2>/dev/null | sed 's/\x1b\[[0-9;]*m//g'"
V1_STATUS_OUTPUT_STRING="${RUN_IN_DEV_OUTPUT_STRING}"

if grep -q '0 pending' <<<"${V1_STATUS_OUTPUT_STRING}" && grep -q '20260907000001' <<<"${V1_STATUS_OUTPUT_STRING}"; then
    check_pass "v1 db:status reports the applied set by name with nothing pending"
else
    check_fail "v1 db:status does not report the applied set (${V1_STATUS_OUTPUT_STRING:-<empty>})"
fi

run_in_dev_capture "${V1_EXAMPLE_DIRECTORY_STRING}" "go run . db:rollback 2>/dev/null | sed 's/\x1b\[[0-9;]*m//g'"
if grep -qi 'rolled back' <<<"${RUN_IN_DEV_OUTPUT_STRING}"; then
    check_pass "v1 db:rollback reverted the last group (the five live catalog tables are dropped until the next step)"
else
    check_fail "v1 db:rollback did not report the reverted group (${RUN_IN_DEV_OUTPUT_STRING:-<empty>})"
fi

run_in_dev_capture "${V1_EXAMPLE_DIRECTORY_STRING}" "go run . db:migrate 2>/dev/null | sed 's/\x1b\[[0-9;]*m//g'"
if grep -q 'applied 1 migration' <<<"${RUN_IN_DEV_OUTPUT_STRING}"; then
    check_pass "v1 db:migrate re-applied the catalog schema the rollback reverted"
else
    check_fail "v1 db:migrate did not re-apply the reverted group (${RUN_IN_DEV_OUTPUT_STRING:-<empty>})"
fi

# the session index the sign-in doors keep each account under its cap with is part of the one schema step:
# read out of band, with the key that cascades an account's delete, since a table the migration declared
# but MySQL refused (a foreign key over another collation) would surface only as a 500 at the next sign-in
V1_SESSION_INDEX_STRING="$(e2e_mysql_scalar "melody_example_v1" "SELECT COUNT(*) FROM information_schema.referential_constraints WHERE constraint_schema = 'melody_example_v1' AND table_name = 'melody_example_v1_user_session' AND referenced_table_name = 'melody_example_v1_user' AND delete_rule = 'CASCADE'")"
if [[ "1" = "${V1_SESSION_INDEX_STRING}" ]]; then
    check_pass "the v1 session index is back with the schema, its rows cascading with their account (read out of band)"
else
    check_fail "the v1 session index or its cascading key is missing after the migrate (${V1_SESSION_INDEX_STRING:-<no answer>})"
fi

# a fresh process resolves the product provider, which runs the same migration set programmatically and
# then reseeds the empty catalogue — the first-request tolerance the migration switch had to preserve,
# and the step that restores three of the four seeded tables
run_in_dev_capture "${V1_EXAMPLE_DIRECTORY_STRING}" "go run . product:list 2>/dev/null | sed 's/\x1b\[[0-9;]*m//g'"
if grep -q 'prod-1' <<<"${RUN_IN_DEV_OUTPUT_STRING}"; then
    check_pass "a fresh v1 resolution migrated and reseeded the emptied catalogue (prod-1 is back)"
else
    check_fail "the fresh v1 resolution did not restore the catalogue (${RUN_IN_DEV_OUTPUT_STRING:-<empty>})"
fi

# the user table has no command of its own; resolving the user repository by name through debug:container
# is the one deterministic door that reseeds it, which the login flow of the dev-supervised app needs;
# the seeded rows are read back out of band, because a resolution that succeeds without reseeding
# exits 0 all the same and the failure would surface only as login failures in the next run
run_in_dev_capture "${V1_EXAMPLE_DIRECTORY_STRING}" "go run . debug:container service.example.user.repository >/dev/null 2>&1; echo status=\$?"
V1_USER_ROW_COUNT_STRING="$(e2e_mysql_scalar "melody_example_v1" "SELECT COUNT(*) FROM melody_example_v1_user")"
if grep -q 'status=0' <<<"${RUN_IN_DEV_OUTPUT_STRING}" && [[ "${V1_USER_ROW_COUNT_STRING}" =~ ^[1-9][0-9]*$ ]]; then
    check_pass "resolving the v1 user repository reseeded the user directory (rows read out of band)"
else
    check_fail "the v1 user repository resolution did not restore the directory (status ${RUN_IN_DEV_OUTPUT_STRING:-<empty>}, rows ${V1_USER_ROW_COUNT_STRING:-<no answer>})"
fi

check_section_end "V1 DATABASE MIGRATIONS" "${TAG_VALIDATE}" "e2e"

# ---------------------------------------------------------------------------------------------------
# V1 JOURNAL DATABASE MIGRATIONS — the db:journal:* context family runs the journal set on postgres
# ---------------------------------------------------------------------------------------------------

check_section_start "V1 JOURNAL DATABASE MIGRATIONS" "${TAG_VALIDATE}" "e2e"

# the journal is the v1 example's second live database: one process, the catalogue on mysql and the journal
# on postgres, each with its own migration set and its own command family. The rollback here drops the live
# journal table of melody_example_v1 on postgres — this major's own database, not the shared development
# one; the migrate after it puts the schema back, and the journal is append-only with no seeds, so an empty
# journal IS the restored state.
run_in_dev_capture "${V1_EXAMPLE_DIRECTORY_STRING}" "go run . db:journal:init >/dev/null 2>&1; echo status=\$?"
if grep -q 'status=0' <<<"${RUN_IN_DEV_OUTPUT_STRING}"; then
    check_pass "v1 db:journal:init is idempotent over the journal database's bookkeeping tables"
else
    check_fail "v1 db:journal:init failed (${RUN_IN_DEV_OUTPUT_STRING:-<empty>})"
fi

run_in_dev_capture "${V1_EXAMPLE_DIRECTORY_STRING}" "go run . db:journal:migrate >/dev/null 2>&1; echo status=\$?"
if grep -q 'status=0' <<<"${RUN_IN_DEV_OUTPUT_STRING}"; then
    check_pass "v1 db:journal:migrate answers success over the set the journal provider already applied"
else
    check_fail "v1 db:journal:migrate failed (${RUN_IN_DEV_OUTPUT_STRING:-<empty>})"
fi

run_in_dev_capture "${V1_EXAMPLE_DIRECTORY_STRING}" "go run . db:journal:status 2>/dev/null | sed 's/\x1b\[[0-9;]*m//g'"
V1_JOURNAL_STATUS_OUTPUT_STRING="${RUN_IN_DEV_OUTPUT_STRING}"

if grep -q '0 pending' <<<"${V1_JOURNAL_STATUS_OUTPUT_STRING}" && grep -q '20260907000002' <<<"${V1_JOURNAL_STATUS_OUTPUT_STRING}"; then
    check_pass "v1 db:journal:status reports the applied journal set by name with nothing pending"
else
    check_fail "v1 db:journal:status does not report the applied journal set (${V1_JOURNAL_STATUS_OUTPUT_STRING:-<empty>})"
fi

run_in_dev_capture "${V1_EXAMPLE_DIRECTORY_STRING}" "go run . db:journal:rollback 2>/dev/null | sed 's/\x1b\[[0-9;]*m//g'"
if grep -qi 'rolled back' <<<"${RUN_IN_DEV_OUTPUT_STRING}"; then
    check_pass "v1 db:journal:rollback reverted the journal group (the live journal table is dropped until the next step)"
else
    check_fail "v1 db:journal:rollback did not report the reverted group (${RUN_IN_DEV_OUTPUT_STRING:-<empty>})"
fi

run_in_dev_capture "${V1_EXAMPLE_DIRECTORY_STRING}" "go run . db:journal:migrate 2>/dev/null | sed 's/\x1b\[[0-9;]*m//g'"
if grep -q 'applied 1 migration' <<<"${RUN_IN_DEV_OUTPUT_STRING}"; then
    check_pass "v1 db:journal:migrate re-applied the journal migration the rollback reverted"
else
    check_fail "v1 db:journal:migrate did not re-apply the reverted group (${RUN_IN_DEV_OUTPUT_STRING:-<empty>})"
fi

# the restored table must actually answer: catalog:journal reads it through the same lazy handle a live
# write dials, so a success here proves the postgres connection and the recreated schema end to end
run_in_dev_capture "${V1_EXAMPLE_DIRECTORY_STRING}" "go run . catalog:journal --format=json 2>/dev/null"
V1_JOURNAL_RESTORED_JSON_STRING="$(printf '%s' "${RUN_IN_DEV_OUTPUT_STRING}" | tr -d ' \n\t')"
if grep -q '"command":"catalog:journal"' <<<"${V1_JOURNAL_RESTORED_JSON_STRING}"; then
    check_pass "v1 catalog:journal reads the restored journal table over postgres"
else
    check_fail "v1 catalog:journal did not answer over the restored journal table (${V1_JOURNAL_RESTORED_JSON_STRING:-<empty>})"
fi

check_section_end "V1 JOURNAL DATABASE MIGRATIONS" "${TAG_VALIDATE}" "e2e"

# ---------------------------------------------------------------------------------------------------
# V1 DATABASE RESET — example:db:reset restores both of this example's databases
# ---------------------------------------------------------------------------------------------------

check_section_start "V1 DATABASE RESET" "${TAG_VALIDATE}" "e2e"

# THIS SECTION DESTROYS LIVE DATA, on both of the v1 example's databases: the catalog on mysql and the
# journal on postgres. It leaves them in the state a fresh volume holds, which is what the sections after
# it expect. The journal half is asserted through the application rather than out of band, the harness
# having no postgres reader: db:journal:status naming the set with nothing pending, over a bookkeeping the
# reset has just dropped and recreated, is the statement that the second set was applied again.

run_in_dev_capture "${V1_EXAMPLE_DIRECTORY_STRING}" "go run . example:db:reset 2>&1 | sed 's/\x1b\[[0-9;]*m//g'"
if grep -q 'nothing was touched' <<<"${RUN_IN_DEV_OUTPUT_STRING}" \
    && grep -q 'melody_example_v1_catalog_journal' <<<"${RUN_IN_DEV_OUTPUT_STRING}"; then
    check_pass "v1 example:db:reset without --force names both sets and drops nothing"
else
    check_fail "the v1 reset refusal did not hold (${RUN_IN_DEV_OUTPUT_STRING:-<empty>})"
fi

# the run reports each step as it completes and names the database it ran on — host, port and schema — for
# the catalogue and for the journal alike, and clears the cache between the two: the half of "the state a
# fresh volume holds" the databases cannot carry
run_in_dev_capture "${V1_EXAMPLE_DIRECTORY_STRING}" "go run . example:db:reset --force 2>&1 | sed 's/\x1b\[[0-9;]*m//g'"
V1_BOOKKEEPING_COUNT_STRING="$(e2e_mysql_scalar "melody_example_v1" "SELECT COUNT(*) FROM bun_migrations")"
V1_SEEDED_USER_COUNT_STRING="$(e2e_mysql_scalar "melody_example_v1" "SELECT COUNT(*) FROM melody_example_v1_user")"
if grep -q 'catalogue reset: the schema was dropped and recreated on mysql:3306/melody_example_v1' <<<"${RUN_IN_DEV_OUTPUT_STRING}" \
    && grep -q 'journal reset: the journal table was dropped and recreated on postgres:5432/melody_example_v1' <<<"${RUN_IN_DEV_OUTPUT_STRING}" \
    && grep -q 'cache cleared: the shared cache' <<<"${RUN_IN_DEV_OUTPUT_STRING}" \
    && [[ "1" = "${V1_BOOKKEEPING_COUNT_STRING}" ]] \
    && [[ "${V1_SEEDED_USER_COUNT_STRING}" =~ ^[1-9][0-9]*$ ]]; then
    check_pass "the v1 reset left one catalog bookkeeping row and a reseeded directory (${V1_SEEDED_USER_COUNT_STRING} accounts, read out of band)"
else
    check_fail "the v1 reset left ${V1_BOOKKEEPING_COUNT_STRING:-<no answer>} bookkeeping row(s) and ${V1_SEEDED_USER_COUNT_STRING:-<no answer>} account(s)"
fi

run_in_dev_capture "${V1_EXAMPLE_DIRECTORY_STRING}" "go run . db:journal:status 2>/dev/null | sed 's/\x1b\[[0-9;]*m//g'"
if grep -q '0 pending' <<<"${RUN_IN_DEV_OUTPUT_STRING}" \
    && grep -q '20260907000002' <<<"${RUN_IN_DEV_OUTPUT_STRING}"; then
    check_pass "the v1 reset applied the journal set again over a bookkeeping it had just dropped"
else
    check_fail "the v1 journal set is not applied after the reset (${RUN_IN_DEV_OUTPUT_STRING:-<empty>})"
fi

check_section_end "V1 DATABASE RESET" "${TAG_VALIDATE}" "e2e"

# ---------------------------------------------------------------------------------------------------
# V1 DEBUG COMMANDS — the dev-registered family answers from the v1 example
# ---------------------------------------------------------------------------------------------------

check_section_start "V1 DEBUG COMMANDS" "${TAG_VALIDATE}" "e2e"

run_in_dev_capture "${V1_EXAMPLE_DIRECTORY_STRING}" "go run . debug:parameters --format json 2>/dev/null"
V1_SECRETS_JSON_STRING="$(printf '%s' "${RUN_IN_DEV_OUTPUT_STRING}" | tr -d ' \n\t')"

V1_API_TOKEN_ENTRY_STRING="$(printf '%s' "${V1_SECRETS_JSON_STRING}" | grep -o '"name":"APP_API_TOKEN"[^}]*' | head -1 || true)"
if grep -q '"value":"\*\*\*\*\*\*\*\*"' <<<"${V1_API_TOKEN_ENTRY_STRING}" && grep -q '"isSecret":true' <<<"${V1_API_TOKEN_ENTRY_STRING}"; then
    check_pass "APP_API_TOKEN is marked secret and its value is redacted"
else
    check_fail "APP_API_TOKEN is not redacted: ${V1_API_TOKEN_ENTRY_STRING:-<entry missing>}"
fi

# a negative over an ABSENT entry proves nothing: the entry has to exist before its content is inspected
if [[ "" = "${V1_API_TOKEN_ENTRY_STRING}" ]]; then
    check_fail "the APP_API_TOKEN entry is missing from debug:parameters, so nothing was inspected for a raw credential"
elif grep -q 'example-api-token' <<<"${V1_API_TOKEN_ENTRY_STRING}"; then
    check_fail "the APP_API_TOKEN entry leaks the raw credential: ${V1_API_TOKEN_ENTRY_STRING}"
else
    check_pass "the APP_API_TOKEN entry carries no raw credential"
fi

run_in_dev_capture "${V1_EXAMPLE_DIRECTORY_STRING}" "go run . debug:version 2>/dev/null | sed 's/\x1b\[[0-9;]*m//g'"
if grep -q 'MELODY: v' <<<"${RUN_IN_DEV_OUTPUT_STRING}"; then
    check_pass "v1 debug:version reports the framework version"
else
    check_fail "v1 debug:version did not report the framework version (${RUN_IN_DEV_OUTPUT_STRING:-<empty>})"
fi

run_in_dev_capture "${V1_EXAMPLE_DIRECTORY_STRING}" "go run . debug:events --format=json 2>/dev/null"
V1_EVENTS_JSON_STRING="$(printf '%s' "${RUN_IN_DEV_OUTPUT_STRING}" | tr -d ' \n\t')"
if grep -q '"command":"debug:events"' <<<"${V1_EVENTS_JSON_STRING}"; then
    check_pass "v1 debug:events answers its json envelope"
else
    check_fail "v1 debug:events did not answer its envelope (${V1_EVENTS_JSON_STRING:-<empty>})"
fi

run_in_dev_capture "${V1_EXAMPLE_DIRECTORY_STRING}" "go run . debug:middleware 2>/dev/null | sed 's/\x1b\[[0-9;]*m//g'"
if grep -q 'static' <<<"${RUN_IN_DEV_OUTPUT_STRING}"; then
    check_pass "v1 debug:middleware lists the static middleware of the example's pipeline"
else
    check_fail "v1 debug:middleware did not list the pipeline (${RUN_IN_DEV_OUTPUT_STRING:-<empty>})"
fi

run_in_dev_capture "${V1_EXAMPLE_DIRECTORY_STRING}" "go run . debug:container --limit=0 2>/dev/null | sed 's/\x1b\[[0-9;]*m//g'"
V1_CONTAINER_OUTPUT_STRING="${RUN_IN_DEV_OUTPUT_STRING}"
if grep -q 'service.example.product.repository' <<<"${V1_CONTAINER_OUTPUT_STRING}"; then
    check_pass "v1 debug:container lists the example's registered services"
else
    check_fail "v1 debug:container did not list the example services (${V1_CONTAINER_OUTPUT_STRING:-<empty>})"
fi

# the scoped registration is the console-visible half of the request-scoped attribution: debug:container
# renders scoped definitions in a block of their own, so the name appearing here proves the example's
# RegisterScopedServices hook ran and the definition reached the container
if grep -q 'app.example.change.attribution' <<<"${V1_CONTAINER_OUTPUT_STRING}"; then
    check_pass "v1 debug:container lists the request-scoped change attribution"
else
    check_fail "v1 debug:container does not list the scoped change attribution (${V1_CONTAINER_OUTPUT_STRING:-<empty>})"
fi

check_section_end "V1 DEBUG COMMANDS" "${TAG_VALIDATE}" "e2e"

# ---------------------------------------------------------------------------------------------------
# V1 COMMAND OUTPUT ENVELOPE — the example's own commands render through cli/output
# ---------------------------------------------------------------------------------------------------

check_section_start "V1 COMMAND OUTPUT ENVELOPE" "${TAG_VALIDATE}" "e2e"

run_in_dev_capture "${V1_EXAMPLE_DIRECTORY_STRING}" "go run . product:list --format=json 2>/dev/null"
V1_PRODUCT_JSON_STRING="$(printf '%s' "${RUN_IN_DEV_OUTPUT_STRING}" | tr -d ' \n\t')"

if grep -q '"command":"product:list"' <<<"${V1_PRODUCT_JSON_STRING}"; then
    check_pass "v1 product:list --format=json answers one envelope naming the command"
else
    check_fail "v1 product:list --format=json did not answer its envelope (${V1_PRODUCT_JSON_STRING:-<empty>})"
fi

if grep -q '"prod-1"' <<<"${V1_PRODUCT_JSON_STRING}"; then
    check_pass "the v1 product envelope carries the seeded catalogue"
else
    check_fail "the v1 product envelope does not carry the seeded catalogue (${V1_PRODUCT_JSON_STRING:-<empty>})"
fi

run_in_dev_capture "${V1_EXAMPLE_DIRECTORY_STRING}" "go run . catalog:journal --limit=1 --format=json 2>/dev/null"
V1_JOURNAL_JSON_STRING="$(printf '%s' "${RUN_IN_DEV_OUTPUT_STRING}" | tr -d ' \n\t')"

if grep -q '"limit":1' <<<"${V1_JOURNAL_JSON_STRING}"; then
    check_pass "v1 catalog:journal honours the standard --limit and echoes it in the payload"
else
    check_fail "v1 catalog:journal did not echo the standard limit (${V1_JOURNAL_JSON_STRING:-<empty>})"
fi

run_in_dev_capture "${V1_EXAMPLE_DIRECTORY_STRING}" "go run . catalog:report:refresh 2>/dev/null | sed 's/\x1b\[[0-9;]*m//g'"
if grep -q 'RECORDED_AT' <<<"${RUN_IN_DEV_OUTPUT_STRING}"; then
    check_pass "v1 catalog:report:refresh renders the reading through the framework table"
else
    check_fail "v1 catalog:report:refresh did not render the framework table (${RUN_IN_DEV_OUTPUT_STRING:-<empty>})"
fi

check_section_end "V1 COMMAND OUTPUT ENVELOPE" "${TAG_VALIDATE}" "e2e"

# ---------------------------------------------------------------------------------------------------

finish_checks "stack v1" "${EXPECTED_CHECK_COUNT_INTEGER}"
