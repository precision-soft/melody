#!/usr/bin/env bash

# Stack-level e2e checks of the second major: the wiring its example application carries over its own migration
# set, driven through the dev container against the compose stack. Each major has its own script
# (stack-v1.sh … stack-v4.sh), its own cached unit in all.sh and its own declared check count.
#
#   ./dc up:all            # bring the backends up first
#   .dev/e2e/stack-v2.sh   # every check
#
# Checks:
#   - V2 CRON RUNNER     the same for the v2 example, which registers the cron module since the tier-one lot
#   - V2 MIGRATIONS      the db:* family over the v2 example's own one-migration schema, journal included:
#                        this major keeps the journal beside the catalogue instead of in a second database
#   - V2 DATABASE RESET  example:db:reset over this major's single database, journal included
#   - V2 DEBUG           the dev-registered debug commands answer from the v2 example, one check short of
#                        its v1 sibling: the scoped registration is wiring this example does not carry yet
#   - V2 ENVELOPE        the v2 example commands render through the cli/output envelope, as v1's do
#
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
EXPECTED_CHECK_COUNT_INTEGER=23
readonly EXPECTED_CHECK_COUNT_INTEGER

info "stack checks drive the v2 example application: $(e2e_example_directory 2) (the same four as v1, over a one-migration schema that carries the journal)"

# ---------------------------------------------------------------------------------------------------
# The V2 sections: the same four wirings, driven against the v2 example, which carries them since the
# tier-one lot. The fifth V1 section has no counterpart here — the journal migrations are a second
# database on postgres, and this major keeps its journal in the one mysql database beside the catalogue.
# ---------------------------------------------------------------------------------------------------

V2_EXAMPLE_DIRECTORY_STRING="$(e2e_example_directory 2)"

# ---------------------------------------------------------------------------------------------------
# V2 CRON IN-PROCESS RUNNER — the module-registered runner boots from the shared Configuration
# ---------------------------------------------------------------------------------------------------

check_section_start "V2 CRON IN-PROCESS RUNNER" "${TAG_VALIDATE}" "e2e"

# the same proof shape as the V1 section above: a clean exit alone would also pass with a runner that
# never parsed the Configuration, and the v2 schedule carries a user on two of its three entries, which
# the runner reports with a warning at every Run (written to var/log/dev.log). Whether an entry fires
# depends on the wall minute, so firing itself is not asserted here
run_in_dev_capture "${V2_EXAMPLE_DIRECTORY_STRING}" "BEFORE_COUNT=\$(grep -c 'cron runner ignores EntryConfig.User' var/log/dev.log 2>/dev/null || true); go run . melody:cron:run --once >/dev/null 2>&1; echo status=\$?; AFTER_COUNT=\$(grep -c 'cron runner ignores EntryConfig.User' var/log/dev.log 2>/dev/null || true); echo \"user_warning_before=\${BEFORE_COUNT:-0}\"; echo \"user_warning_after=\${AFTER_COUNT:-0}\""
V2_RUNNER_ONCE_STRING="${RUN_IN_DEV_OUTPUT_STRING}"

if grep -q 'status=0' <<<"${V2_RUNNER_ONCE_STRING}"; then
    check_pass "v2 melody:cron:run --once evaluated the schedule in-process and exited cleanly"
else
    check_fail "v2 melody:cron:run --once did not exit cleanly (${V2_RUNNER_ONCE_STRING:-<empty>})"
fi

V2_RUNNER_WARNING_BEFORE_INTEGER="$(printf '%s' "${V2_RUNNER_ONCE_STRING}" | grep -o 'user_warning_before=[0-9]*' | head -1 | cut -d= -f2 || true)"
V2_RUNNER_WARNING_AFTER_INTEGER="$(printf '%s' "${V2_RUNNER_ONCE_STRING}" | grep -o 'user_warning_after=[0-9]*' | head -1 | cut -d= -f2 || true)"

if [[ "${V2_RUNNER_WARNING_AFTER_INTEGER:-0}" -gt "${V2_RUNNER_WARNING_BEFORE_INTEGER:-0}" ]]; then
    check_pass "the v2 runner resolved the shared Configuration (it reported the user-carrying entries, ${V2_RUNNER_WARNING_BEFORE_INTEGER:-0} -> ${V2_RUNNER_WARNING_AFTER_INTEGER:-0})"
else
    check_fail "the v2 runner did not report a user-carrying entry (${V2_RUNNER_WARNING_BEFORE_INTEGER:-0} -> ${V2_RUNNER_WARNING_AFTER_INTEGER:-0}), so nothing proves it parsed the Configuration"
fi

# the entry count in the envelope is deterministic whatever the wall minute: configured counts entries,
# not dispatches, and the v2 example schedules exactly three commands
run_in_dev_capture "${V2_EXAMPLE_DIRECTORY_STRING}" "go run . melody:cron:run --once --format=json 2>/dev/null"
V2_RUNNER_JSON_STRING="$(printf '%s' "${RUN_IN_DEV_OUTPUT_STRING}" | tr -d ' \n\t')"

if grep -q '"configured":3' <<<"${V2_RUNNER_JSON_STRING}"; then
    check_pass "the v2 runner's json envelope counts the three configured entries"
else
    check_fail "the v2 runner's json envelope does not count the three configured entries: ${V2_RUNNER_JSON_STRING:-<empty>}"
fi

check_section_end "V2 CRON IN-PROCESS RUNNER" "${TAG_VALIDATE}" "e2e"

# ---------------------------------------------------------------------------------------------------
# V2 DATABASE MIGRATIONS — the db:* family runs the same set the providers apply at first resolution
# ---------------------------------------------------------------------------------------------------

check_section_start "V2 DATABASE MIGRATIONS" "${TAG_VALIDATE}" "e2e"

# THIS SECTION EMPTIES LIVE TABLES MID-FLIGHT: the rollback drops all six tables of the v2 example's own
# melody_example_v2 database, the journal among them, because this major keeps the journal beside the
# catalogue in one set instead of a context of its own. Every later step exists to put the state back —
# the second migrate restores the schema, and the two resolutions after it reseed the catalogue and the
# user directory — so the section must run to its end whatever the intermediate verdicts, which check_fail
# already guarantees. The journal is append-only with no seeds, so an empty journal IS its restored state.
# The dev-supervised v2 application keeps working through it: its resolved repositories hold only the
# *bun.DB handle
run_in_dev_capture "${V2_EXAMPLE_DIRECTORY_STRING}" "go run . db:init >/dev/null 2>&1; echo status=\$?"
if grep -q 'status=0' <<<"${RUN_IN_DEV_OUTPUT_STRING}"; then
    check_pass "v2 db:init is idempotent over the existing bookkeeping tables"
else
    check_fail "v2 db:init failed (${RUN_IN_DEV_OUTPUT_STRING:-<empty>})"
fi

run_in_dev_capture "${V2_EXAMPLE_DIRECTORY_STRING}" "go run . db:migrate >/dev/null 2>&1; echo status=\$?"
if grep -q 'status=0' <<<"${RUN_IN_DEV_OUTPUT_STRING}"; then
    check_pass "v2 db:migrate answers success over the set the providers already applied"
else
    check_fail "v2 db:migrate failed (${RUN_IN_DEV_OUTPUT_STRING:-<empty>})"
fi

run_in_dev_capture "${V2_EXAMPLE_DIRECTORY_STRING}" "go run . db:status 2>/dev/null | sed 's/\x1b\[[0-9;]*m//g'"
V2_STATUS_OUTPUT_STRING="${RUN_IN_DEV_OUTPUT_STRING}"

if grep -q '0 pending' <<<"${V2_STATUS_OUTPUT_STRING}" && grep -q '20260907000001' <<<"${V2_STATUS_OUTPUT_STRING}"; then
    check_pass "v2 db:status reports the applied set by name with nothing pending"
else
    check_fail "v2 db:status does not report the applied set (${V2_STATUS_OUTPUT_STRING:-<empty>})"
fi

run_in_dev_capture "${V2_EXAMPLE_DIRECTORY_STRING}" "go run . db:rollback 2>/dev/null | sed 's/\x1b\[[0-9;]*m//g'"
if grep -qi 'rolled back' <<<"${RUN_IN_DEV_OUTPUT_STRING}"; then
    check_pass "v2 db:rollback reverted the last group (the six live tables are dropped until the next step)"
else
    check_fail "v2 db:rollback did not report the reverted group (${RUN_IN_DEV_OUTPUT_STRING:-<empty>})"
fi

run_in_dev_capture "${V2_EXAMPLE_DIRECTORY_STRING}" "go run . db:migrate 2>/dev/null | sed 's/\x1b\[[0-9;]*m//g'"
if grep -q 'applied 1 migration' <<<"${RUN_IN_DEV_OUTPUT_STRING}"; then
    check_pass "v2 db:migrate re-applied the schema the rollback reverted"
else
    check_fail "v2 db:migrate did not re-apply the reverted group (${RUN_IN_DEV_OUTPUT_STRING:-<empty>})"
fi

# the session index the sign-in doors keep each account under its cap with is part of the one schema step:
# read out of band, with the key that cascades an account's delete, since a table the migration declared
# but MySQL refused (a foreign key over another collation) would surface only as a 500 at the next sign-in
V2_SESSION_INDEX_STRING="$(e2e_mysql_scalar "melody_example_v2" "SELECT COUNT(*) FROM information_schema.referential_constraints WHERE constraint_schema = 'melody_example_v2' AND table_name = 'melody_example_v2_user_session' AND referenced_table_name = 'melody_example_v2_user' AND delete_rule = 'CASCADE'")"
if [[ "1" = "${V2_SESSION_INDEX_STRING}" ]]; then
    check_pass "the v2 session index is back with the schema, its rows cascading with their account (read out of band)"
else
    check_fail "the v2 session index or its cascading key is missing after the migrate (${V2_SESSION_INDEX_STRING:-<no answer>})"
fi

# a fresh process resolves the product provider, which runs the same migration set programmatically and
# then reseeds the empty catalogue — the first-request tolerance the migration switch had to preserve,
# and the step that restores three of the four seeded tables
run_in_dev_capture "${V2_EXAMPLE_DIRECTORY_STRING}" "go run . product:list 2>/dev/null | sed 's/\x1b\[[0-9;]*m//g'"
if grep -q 'prod-1' <<<"${RUN_IN_DEV_OUTPUT_STRING}"; then
    check_pass "a fresh v2 resolution migrated and reseeded the emptied catalogue (prod-1 is back)"
else
    check_fail "the fresh v2 resolution did not restore the catalogue (${RUN_IN_DEV_OUTPUT_STRING:-<empty>})"
fi

# the user table has no command of its own; resolving the user repository by name through debug:container
# is the one deterministic door that reseeds it, which the login flow of the dev-supervised app needs;
# the seeded rows are read back out of band, because a resolution that succeeds without reseeding
# exits 0 all the same and the failure would surface only as login failures in the next run
run_in_dev_capture "${V2_EXAMPLE_DIRECTORY_STRING}" "go run . debug:container service.example.user.repository >/dev/null 2>&1; echo status=\$?"
V2_USER_ROW_COUNT_STRING="$(e2e_mysql_scalar "melody_example_v2" "SELECT COUNT(*) FROM melody_example_v2_user")"
if grep -q 'status=0' <<<"${RUN_IN_DEV_OUTPUT_STRING}" && [[ "${V2_USER_ROW_COUNT_STRING}" =~ ^[1-9][0-9]*$ ]]; then
    check_pass "resolving the v2 user repository reseeded the user directory (rows read out of band)"
else
    check_fail "the v2 user repository resolution did not restore the directory (status ${RUN_IN_DEV_OUTPUT_STRING:-<empty>}, rows ${V2_USER_ROW_COUNT_STRING:-<no answer>})"
fi

check_section_end "V2 DATABASE MIGRATIONS" "${TAG_VALIDATE}" "e2e"

# ---------------------------------------------------------------------------------------------------
# V2 DATABASE RESET — example:db:reset restores this example's one database
# ---------------------------------------------------------------------------------------------------

check_section_start "V2 DATABASE RESET" "${TAG_VALIDATE}" "e2e"

# THIS SECTION DESTROYS LIVE DATA and leaves the database in the state a fresh volume holds. This major
# keeps the journal beside the catalogue, so one set and one reset cover the whole schema.

run_in_dev_capture "${V2_EXAMPLE_DIRECTORY_STRING}" "go run . example:db:reset 2>&1 | sed 's/\x1b\[[0-9;]*m//g'"
if grep -q 'nothing was touched' <<<"${RUN_IN_DEV_OUTPUT_STRING}" \
    && grep -q 'melody_example_v2_catalog_journal' <<<"${RUN_IN_DEV_OUTPUT_STRING}"; then
    check_pass "v2 example:db:reset without --force names the set and drops nothing"
else
    check_fail "the v2 reset refusal did not hold (${RUN_IN_DEV_OUTPUT_STRING:-<empty>})"
fi

# the run reports each step as it completes, names the database it ran on — host, port and schema — and
# clears the cache last, the half of "the state a fresh volume holds" the database cannot carry
run_in_dev_capture "${V2_EXAMPLE_DIRECTORY_STRING}" "go run . example:db:reset --force 2>&1 | sed 's/\x1b\[[0-9;]*m//g'"
V2_BOOKKEEPING_COUNT_STRING="$(e2e_mysql_scalar "melody_example_v2" "SELECT COUNT(*) FROM bun_migrations")"
V2_SEEDED_USER_COUNT_STRING="$(e2e_mysql_scalar "melody_example_v2" "SELECT COUNT(*) FROM melody_example_v2_user")"
if grep -q 'database reset: the schema was dropped and recreated on mysql:3306/melody_example_v2' <<<"${RUN_IN_DEV_OUTPUT_STRING}" \
    && grep -q 'cache cleared: the shared cache' <<<"${RUN_IN_DEV_OUTPUT_STRING}" \
    && [[ "1" = "${V2_BOOKKEEPING_COUNT_STRING}" ]] \
    && [[ "${V2_SEEDED_USER_COUNT_STRING}" =~ ^[1-9][0-9]*$ ]]; then
    check_pass "the v2 reset left one bookkeeping row and a reseeded directory (${V2_SEEDED_USER_COUNT_STRING} accounts, read out of band)"
else
    check_fail "the v2 reset left ${V2_BOOKKEEPING_COUNT_STRING:-<no answer>} bookkeeping row(s) and ${V2_SEEDED_USER_COUNT_STRING:-<no answer>} account(s)"
fi

check_section_end "V2 DATABASE RESET" "${TAG_VALIDATE}" "e2e"

# ---------------------------------------------------------------------------------------------------
# V2 DEBUG COMMANDS — the dev-registered family answers from the v2 example
# ---------------------------------------------------------------------------------------------------

check_section_start "V2 DEBUG COMMANDS" "${TAG_VALIDATE}" "e2e"

run_in_dev_capture "${V2_EXAMPLE_DIRECTORY_STRING}" "go run . debug:parameters --format json 2>/dev/null"
V2_SECRETS_JSON_STRING="$(printf '%s' "${RUN_IN_DEV_OUTPUT_STRING}" | tr -d ' \n\t')"

V2_API_TOKEN_ENTRY_STRING="$(printf '%s' "${V2_SECRETS_JSON_STRING}" | grep -o '"name":"APP_API_TOKEN"[^}]*' | head -1 || true)"
if grep -q '"value":"\*\*\*\*\*\*\*\*"' <<<"${V2_API_TOKEN_ENTRY_STRING}" && grep -q '"isSecret":true' <<<"${V2_API_TOKEN_ENTRY_STRING}"; then
    check_pass "v2 APP_API_TOKEN is marked secret and its value is redacted"
else
    check_fail "v2 APP_API_TOKEN is not redacted: ${V2_API_TOKEN_ENTRY_STRING:-<entry missing>}"
fi

# a negative over an ABSENT entry proves nothing: the entry has to exist before its content is inspected
if [[ "" = "${V2_API_TOKEN_ENTRY_STRING}" ]]; then
    check_fail "the v2 APP_API_TOKEN entry is missing from debug:parameters, so nothing was inspected for a raw credential"
elif grep -q 'example-api-token' <<<"${V2_API_TOKEN_ENTRY_STRING}"; then
    check_fail "the v2 APP_API_TOKEN entry leaks the raw credential: ${V2_API_TOKEN_ENTRY_STRING}"
else
    check_pass "the v2 APP_API_TOKEN entry carries no raw credential"
fi

run_in_dev_capture "${V2_EXAMPLE_DIRECTORY_STRING}" "go run . debug:version 2>/dev/null | sed 's/\x1b\[[0-9;]*m//g'"
if grep -q 'MELODY: v' <<<"${RUN_IN_DEV_OUTPUT_STRING}"; then
    check_pass "v2 debug:version reports the framework version"
else
    check_fail "v2 debug:version did not report the framework version (${RUN_IN_DEV_OUTPUT_STRING:-<empty>})"
fi

run_in_dev_capture "${V2_EXAMPLE_DIRECTORY_STRING}" "go run . debug:events --format=json 2>/dev/null"
V2_EVENTS_JSON_STRING="$(printf '%s' "${RUN_IN_DEV_OUTPUT_STRING}" | tr -d ' \n\t')"
if grep -q '"command":"debug:events"' <<<"${V2_EVENTS_JSON_STRING}"; then
    check_pass "v2 debug:events answers its json envelope"
else
    check_fail "v2 debug:events did not answer its envelope (${V2_EVENTS_JSON_STRING:-<empty>})"
fi

run_in_dev_capture "${V2_EXAMPLE_DIRECTORY_STRING}" "go run . debug:middleware 2>/dev/null | sed 's/\x1b\[[0-9;]*m//g'"
if grep -q 'static' <<<"${RUN_IN_DEV_OUTPUT_STRING}"; then
    check_pass "v2 debug:middleware lists the static middleware of the example's pipeline"
else
    check_fail "v2 debug:middleware did not list the pipeline (${RUN_IN_DEV_OUTPUT_STRING:-<empty>})"
fi

# the v1 sibling asserts one check more here — the request-scoped registration debug:container renders in
# a block of its own. This major's example declares no scoped service yet, so the probe would have nothing
# to look for; it arrives with the scoped wiring, not before it
run_in_dev_capture "${V2_EXAMPLE_DIRECTORY_STRING}" "go run . debug:container --limit=0 2>/dev/null | sed 's/\x1b\[[0-9;]*m//g'"
V2_CONTAINER_OUTPUT_STRING="${RUN_IN_DEV_OUTPUT_STRING}"
if grep -q 'service.example.product.repository' <<<"${V2_CONTAINER_OUTPUT_STRING}"; then
    check_pass "v2 debug:container lists the example's registered services"
else
    check_fail "v2 debug:container did not list the example services (${V2_CONTAINER_OUTPUT_STRING:-<empty>})"
fi

check_section_end "V2 DEBUG COMMANDS" "${TAG_VALIDATE}" "e2e"

# ---------------------------------------------------------------------------------------------------
# V2 COMMAND OUTPUT ENVELOPE — the example's own commands render through cli/output
# ---------------------------------------------------------------------------------------------------

check_section_start "V2 COMMAND OUTPUT ENVELOPE" "${TAG_VALIDATE}" "e2e"

run_in_dev_capture "${V2_EXAMPLE_DIRECTORY_STRING}" "go run . product:list --format=json 2>/dev/null"
V2_PRODUCT_JSON_STRING="$(printf '%s' "${RUN_IN_DEV_OUTPUT_STRING}" | tr -d ' \n\t')"

if grep -q '"command":"product:list"' <<<"${V2_PRODUCT_JSON_STRING}"; then
    check_pass "v2 product:list --format=json answers one envelope naming the command"
else
    check_fail "v2 product:list --format=json did not answer its envelope (${V2_PRODUCT_JSON_STRING:-<empty>})"
fi

if grep -q '"prod-1"' <<<"${V2_PRODUCT_JSON_STRING}"; then
    check_pass "the v2 product envelope carries the seeded catalogue"
else
    check_fail "the v2 product envelope does not carry the seeded catalogue (${V2_PRODUCT_JSON_STRING:-<empty>})"
fi

run_in_dev_capture "${V2_EXAMPLE_DIRECTORY_STRING}" "go run . catalog:journal --limit=1 --format=json 2>/dev/null"
V2_JOURNAL_JSON_STRING="$(printf '%s' "${RUN_IN_DEV_OUTPUT_STRING}" | tr -d ' \n\t')"

if grep -q '"limit":1' <<<"${V2_JOURNAL_JSON_STRING}"; then
    check_pass "v2 catalog:journal honours the standard --limit and echoes it in the payload"
else
    check_fail "v2 catalog:journal did not echo the standard limit (${V2_JOURNAL_JSON_STRING:-<empty>})"
fi

run_in_dev_capture "${V2_EXAMPLE_DIRECTORY_STRING}" "go run . catalog:report:refresh 2>/dev/null | sed 's/\x1b\[[0-9;]*m//g'"
if grep -q 'RECORDED_AT' <<<"${RUN_IN_DEV_OUTPUT_STRING}"; then
    check_pass "v2 catalog:report:refresh renders the reading through the framework table"
else
    check_fail "v2 catalog:report:refresh did not render the framework table (${RUN_IN_DEV_OUTPUT_STRING:-<empty>})"
fi

check_section_end "V2 COMMAND OUTPUT ENVELOPE" "${TAG_VALIDATE}" "e2e"
# ---------------------------------------------------------------------------------------------------

# ---------------------------------------------------------------------------------------------------

finish_checks "stack v2" "${EXPECTED_CHECK_COUNT_INTEGER}"
